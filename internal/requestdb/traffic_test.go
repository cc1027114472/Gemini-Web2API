package requestdb

import (
	"context"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
)

// trafficSpec 是流量日志测试数据的请求规格；时间按切片顺序递增，查询结果因此可按完成时间倒序断言
type trafficSpec struct {
	id             string
	protocol       string
	method         string
	path           string
	model          string
	providerModel  string
	account        string
	state          string
	status         int
	responseSource string
	errorText      string
}

// trafficFixture 是流量日志测试共用的 10 条记录：6 条成功、4 条错误，覆盖搜索列、账号、来源与四个 quick 分类
var trafficFixture = []trafficSpec{
	{id: "req-chat-path", protocol: "responses", method: "POST", path: "/v1/chat/completions", model: "gemma-4-chat", providerModel: "provider-chat-gemma", account: "acc-1", state: logging.StateCompleted, status: 200, responseSource: "remote"},
	{id: "req-chat-protocol", protocol: "completions", method: "POST", path: "/v1/text", model: "gemma-4-chat", providerModel: "provider-chat-gemma", account: "acc-2", state: logging.StateCompleted, status: 200, responseSource: "remote"},
	{id: "req-gemini-model", protocol: "generate", method: "POST", path: "/v1beta/models/gemini-4:generateContent", model: "gemini-4-hydrogen", providerModel: "provider-gemini-hydrogen", account: "acc-2", state: logging.StateCompleted, status: 200, responseSource: "remote"},
	{id: "req-gemini-live", protocol: "live", method: "POST", path: "/v1/live", model: "veo-4", providerModel: "provider-veo", account: "acc-3", state: logging.StateCompleted, status: 200, responseSource: "remote"},
	{id: "req-claude-messages", protocol: "messages", method: "POST", path: "/v1/messages", model: "claude-sonnet-4", providerModel: "provider-claude-sonnet", account: "acc-1", state: logging.StateFailed, status: 429, responseSource: "remote", errorText: "upstream rate limited"},
	{id: "req-claude-provider", protocol: "generate", method: "POST", path: "/v1/generate", model: "sonnet-4", providerModel: "provider-claude", account: "acc-3", state: logging.StateCompleted, status: 200, responseSource: "local"},
	{id: "req-images", protocol: "images", method: "POST", path: "/v1/images/generations", model: "imagen-4", providerModel: "provider-imagen", account: "acc-2", state: logging.StateFailed, status: 400, responseSource: "local", errorText: "invalid prompt 100%"},
	{id: "req-error-state", protocol: "responses", method: "POST", path: "/v1/responses", model: "gemma-4-chat", providerModel: "provider-chat-gemma", account: "acc-3", state: logging.StateFailed, status: 200, responseSource: "local", errorText: "stream ended early"},
	{id: "req-low-status", protocol: "health", method: "GET", path: "/v1/health", state: logging.StateCompleted, status: 199, responseSource: "local", errorText: "early abort"},
	{id: "req-ok-idle", protocol: "health", method: "GET", path: "/v1/health", state: logging.StateCompleted, status: 200, responseSource: "local"},
}

// trafficFixtureIDs 返回测试数据中全部请求 ID，按写入顺序（由旧到新）排列
func trafficFixtureIDs() []string {
	ids := make([]string, len(trafficFixture))
	for index, spec := range trafficFixture {
		ids[index] = spec.id
	}
	return ids
}

// openTrafficStore 在临时目录打开账本并在测试结束时关闭
func openTrafficStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return store, context.Background()
}

// seedTrafficFixture 通过 Store.Record 写入流量日志测试数据并等待落盘，返回最早一条的开始时间
func seedTrafficFixture(t *testing.T, store *Store) time.Time {
	t.Helper()
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	for index, spec := range trafficFixture {
		store.Record(logging.RequestInfo{
			ID: spec.id, State: spec.state, Protocol: spec.protocol, Method: spec.method, Path: spec.path,
			Model: spec.model, ProviderModel: spec.providerModel, Account: spec.account, Status: spec.status,
			ResponseSource: spec.responseSource, Error: spec.errorText,
			StartedAt: base.Add(time.Duration(index) * time.Second), DurationMS: 100,
		}, nil)
	}
	store.flush()
	return base
}

// trafficIDs 返回一页流量日志中的请求 ID
func trafficIDs(page TrafficLogPage) []string {
	ids := make([]string, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

// assertTrafficIDs 忽略顺序比较一页流量日志的 ID 集合，并核对筛选后的总数
func assertTrafficIDs(t *testing.T, page TrafficLogPage, want ...string) {
	t.Helper()
	got := trafficIDs(page)
	gotSorted := slices.Clone(got)
	wantSorted := slices.Clone(want)
	slices.Sort(gotSorted)
	slices.Sort(wantSorted)
	if !slices.Equal(gotSorted, wantSorted) {
		t.Fatalf("流量日志 ID = %v, 期望 %v", gotSorted, wantSorted)
	}
	if page.Total != len(want) {
		t.Fatalf("Total = %d, 期望 %d", page.Total, len(want))
	}
}

func TestTrafficLogsSearch(t *testing.T) {
	store, ctx := openTrafficStore(t)
	seedTrafficFixture(t, store)

	cases := []struct {
		name   string
		search string
		want   []string
	}{
		{"按 path 命中", "completions", []string{"req-chat-path"}},
		{"按 method 命中", "GET", []string{"req-low-status", "req-ok-idle"}},
		{"按 model 命中", "gemini-4-hydrogen", []string{"req-gemini-model"}},
		{"按 model 命中多条", "gemma-4-chat", []string{"req-chat-path", "req-chat-protocol", "req-error-state"}},
		{"按 provider_model 命中", "provider-veo", []string{"req-gemini-live"}},
		{"按 status 命中", "429", []string{"req-claude-messages"}},
		{"按 account 命中", "acc-1", []string{"req-chat-path", "req-claude-messages"}},
		{"按 id 命中", "req-images", []string{"req-images"}},
		{"按 error 命中", "rate limited", []string{"req-claude-messages"}},
		{"LIKE 百分号按字面匹配", "%", []string{"req-images"}},
		{"LIKE 下划线按字面匹配", "_", nil},
		{"无命中", "no-such-traffic", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, err := store.TrafficLogs(ctx, TrafficLogQuery{Search: tc.search})
			if err != nil {
				t.Fatalf("TrafficLogs(q=%q): %v", tc.search, err)
			}
			assertTrafficIDs(t, page, tc.want...)
		})
	}
}

func TestTrafficLogsAccountAndSourceFilters(t *testing.T) {
	store, ctx := openTrafficStore(t)
	seedTrafficFixture(t, store)

	accounts := []struct {
		account string
		want    []string
	}{
		{"acc-1", []string{"req-chat-path", "req-claude-messages"}},
		{"acc-2", []string{"req-chat-protocol", "req-gemini-model", "req-images"}},
		{"acc-3", []string{"req-gemini-live", "req-claude-provider", "req-error-state"}},
		{"acc-missing", nil},
		{"", trafficFixtureIDs()},
	}
	for _, tc := range accounts {
		t.Run("account="+tc.account, func(t *testing.T) {
			page, err := store.TrafficLogs(ctx, TrafficLogQuery{Account: tc.account})
			if err != nil {
				t.Fatalf("TrafficLogs(account=%q): %v", tc.account, err)
			}
			assertTrafficIDs(t, page, tc.want...)
		})
	}

	sources := []struct {
		source string
		want   []string
	}{
		{"remote", []string{"req-chat-path", "req-chat-protocol", "req-gemini-model", "req-gemini-live", "req-claude-messages"}},
		{"local", []string{"req-claude-provider", "req-images", "req-error-state", "req-low-status", "req-ok-idle"}},
		{"", trafficFixtureIDs()},
	}
	for _, tc := range sources {
		t.Run("source="+tc.source, func(t *testing.T) {
			page, err := store.TrafficLogs(ctx, TrafficLogQuery{Source: tc.source})
			if err != nil {
				t.Fatalf("TrafficLogs(source=%q): %v", tc.source, err)
			}
			assertTrafficIDs(t, page, tc.want...)
		})
	}

	t.Run("账号与来源组合筛选", func(t *testing.T) {
		page, err := store.TrafficLogs(ctx, TrafficLogQuery{Account: "acc-3", Source: "local"})
		if err != nil {
			t.Fatalf("TrafficLogs: %v", err)
		}
		assertTrafficIDs(t, page, "req-claude-provider", "req-error-state")
	})
	t.Run("账号与 quick 组合筛选", func(t *testing.T) {
		page, err := store.TrafficLogs(ctx, TrafficLogQuery{Account: "acc-3", Quick: "gemini"})
		if err != nil {
			t.Fatalf("TrafficLogs: %v", err)
		}
		assertTrafficIDs(t, page, "req-gemini-live")
	})
}

func TestTrafficLogsQuickFilters(t *testing.T) {
	store, ctx := openTrafficStore(t)
	seedTrafficFixture(t, store)

	cases := []struct {
		quick string
		want  []string
	}{
		{"chat", []string{"req-chat-path", "req-chat-protocol"}},
		{"gemini", []string{"req-gemini-model", "req-gemini-live"}},
		{"claude", []string{"req-claude-messages", "req-claude-provider"}},
		{"images", []string{"req-images"}},
		{"", trafficFixtureIDs()},
	}
	for _, tc := range cases {
		t.Run("quick="+tc.quick, func(t *testing.T) {
			page, err := store.TrafficLogs(ctx, TrafficLogQuery{Quick: tc.quick})
			if err != nil {
				t.Fatalf("TrafficLogs(quick=%q): %v", tc.quick, err)
			}
			assertTrafficIDs(t, page, tc.want...)
		})
	}
}

func TestTrafficLogsErrorsOnly(t *testing.T) {
	store, ctx := openTrafficStore(t)
	seedTrafficFixture(t, store)

	t.Run("仅错误包含状态码与失败状态", func(t *testing.T) {
		page, err := store.TrafficLogs(ctx, TrafficLogQuery{ErrorsOnly: true})
		if err != nil {
			t.Fatalf("TrafficLogs: %v", err)
		}
		// 429/400/500 状态码错误、status=200 但 state=failed、status=199 三项分支都应命中
		assertTrafficIDs(t, page, "req-claude-messages", "req-images", "req-error-state", "req-low-status")
		if page.SuccessCount != 0 || page.ErrorCount != 4 {
			t.Fatalf("SuccessCount/ErrorCount = (%d, %d), 期望 (0, 4)", page.SuccessCount, page.ErrorCount)
		}
	})
	t.Run("非仅错误返回全部并统计正常与错误", func(t *testing.T) {
		page, err := store.TrafficLogs(ctx, TrafficLogQuery{ErrorsOnly: false})
		if err != nil {
			t.Fatalf("TrafficLogs: %v", err)
		}
		assertTrafficIDs(t, page, trafficFixtureIDs()...)
		if page.SuccessCount != 6 || page.ErrorCount != 4 {
			t.Fatalf("SuccessCount/ErrorCount = (%d, %d), 期望 (6, 4)", page.SuccessCount, page.ErrorCount)
		}
	})
	t.Run("仅错误与账号组合", func(t *testing.T) {
		page, err := store.TrafficLogs(ctx, TrafficLogQuery{ErrorsOnly: true, Account: "acc-3"})
		if err != nil {
			t.Fatalf("TrafficLogs: %v", err)
		}
		assertTrafficIDs(t, page, "req-error-state")
	})
	t.Run("仅错误与来源组合", func(t *testing.T) {
		page, err := store.TrafficLogs(ctx, TrafficLogQuery{ErrorsOnly: true, Source: "remote"})
		if err != nil {
			t.Fatalf("TrafficLogs: %v", err)
		}
		assertTrafficIDs(t, page, "req-claude-messages")
	})
	t.Run("仅错误与 quick 组合", func(t *testing.T) {
		page, err := store.TrafficLogs(ctx, TrafficLogQuery{ErrorsOnly: true, Quick: "chat"})
		if err != nil {
			t.Fatalf("TrafficLogs: %v", err)
		}
		assertTrafficIDs(t, page)
	})
}

func TestTrafficLogsPaginationAndCounts(t *testing.T) {
	store, ctx := openTrafficStore(t)
	seedTrafficFixture(t, store)

	allDesc := []string{
		"req-ok-idle", "req-low-status", "req-error-state", "req-images", "req-claude-provider",
		"req-claude-messages", "req-gemini-live", "req-gemini-model", "req-chat-protocol", "req-chat-path",
	}
	cases := []struct {
		name           string
		query          TrafficLogQuery
		wantIDs        []string
		wantPage       int
		wantPageSize   int
		wantTotal      int
		wantTotalPages int
		wantSuccess    int
		wantError      int
	}{
		{"第一页", TrafficLogQuery{Page: 1, PageSize: 3}, allDesc[0:3], 1, 3, 10, 4, 6, 4},
		{"第二页", TrafficLogQuery{Page: 2, PageSize: 3}, allDesc[3:6], 2, 3, 10, 4, 6, 4},
		{"第三页", TrafficLogQuery{Page: 3, PageSize: 3}, allDesc[6:9], 3, 3, 10, 4, 6, 4},
		{"最后一页不满", TrafficLogQuery{Page: 4, PageSize: 3}, allDesc[9:10], 4, 3, 10, 4, 6, 4},
		{"超出总页数", TrafficLogQuery{Page: 5, PageSize: 3}, nil, 5, 3, 10, 4, 6, 4},
		{"页码小于一归一到第一页", TrafficLogQuery{Page: 0, PageSize: 3}, allDesc[0:3], 1, 3, 10, 4, 6, 4},
		{"默认分页", TrafficLogQuery{}, allDesc, 1, 50, 10, 1, 6, 4},
		{"每页超过上限被裁剪", TrafficLogQuery{Page: 1, PageSize: 501}, allDesc, 1, 500, 10, 1, 6, 4},
		{"筛选后分页第一页", TrafficLogQuery{Account: "acc-2", Page: 1, PageSize: 2}, []string{"req-images", "req-gemini-model"}, 1, 2, 3, 2, 2, 1},
		{"筛选后分页第二页", TrafficLogQuery{Account: "acc-2", Page: 2, PageSize: 2}, []string{"req-chat-protocol"}, 2, 2, 3, 2, 2, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			page, err := store.TrafficLogs(ctx, tc.query)
			if err != nil {
				t.Fatalf("TrafficLogs: %v", err)
			}
			if got := trafficIDs(page); !slices.Equal(got, tc.wantIDs) {
				t.Fatalf("本页 ID = %v, 期望 %v", got, tc.wantIDs)
			}
			if page.Page != tc.wantPage || page.PageSize != tc.wantPageSize {
				t.Fatalf("分页 = (%d, %d), 期望 (%d, %d)", page.Page, page.PageSize, tc.wantPage, tc.wantPageSize)
			}
			if page.Total != tc.wantTotal || page.TotalPages != tc.wantTotalPages {
				t.Fatalf("Total/TotalPages = (%d, %d), 期望 (%d, %d)", page.Total, page.TotalPages, tc.wantTotal, tc.wantTotalPages)
			}
			if page.SuccessCount != tc.wantSuccess || page.ErrorCount != tc.wantError {
				t.Fatalf("SuccessCount/ErrorCount = (%d, %d), 期望 (%d, %d)", page.SuccessCount, page.ErrorCount, tc.wantSuccess, tc.wantError)
			}
		})
	}
}

func TestClearTrafficLogsHidesOldRecordsAndKeepsLedger(t *testing.T) {
	store, ctx := openTrafficStore(t)
	now := time.Now().UTC()
	oldBase := now.Add(-3 * time.Hour).Truncate(time.Second)

	store.Record(logging.RequestInfo{
		ID: "old-ok", State: logging.StateCompleted, Protocol: "chat", Method: "POST",
		Path: "/v1/chat/completions", Model: "gemini-4-hydrogen", Account: "acc-old",
		Status: 200, ResponseSource: "remote", StartedAt: oldBase, DurationMS: 100,
	}, nil)
	store.Record(logging.RequestInfo{
		ID: "old-error", State: logging.StateFailed, Protocol: "chat", Method: "POST",
		Path: "/v1/chat/completions", Model: "gemini-4-hydrogen", Account: "acc-old",
		Status: 500, ResponseSource: "local", Error: "old failure", StartedAt: oldBase.Add(time.Second), DurationMS: 100,
	}, nil)
	store.flush()

	before, err := store.TrafficLogs(ctx, TrafficLogQuery{})
	if err != nil {
		t.Fatalf("清空前 TrafficLogs: %v", err)
	}
	assertTrafficIDs(t, before, "old-ok", "old-error")
	if before.SuccessCount != 1 || before.ErrorCount != 1 {
		t.Fatalf("清空前 SuccessCount/ErrorCount = (%d, %d), 期望 (1, 1)", before.SuccessCount, before.ErrorCount)
	}

	clearedAt, err := store.ClearTrafficLogs(ctx)
	if err != nil {
		t.Fatalf("ClearTrafficLogs: %v", err)
	}
	if clearedAt < now.UnixMilli() || clearedAt > time.Now().UnixMilli()+1000 {
		t.Fatalf("水位线 = %d, 应接近当前时间", clearedAt)
	}

	hidden, err := store.TrafficLogs(ctx, TrafficLogQuery{})
	if err != nil {
		t.Fatalf("清空后 TrafficLogs: %v", err)
	}
	assertTrafficIDs(t, hidden)
	if hidden.SuccessCount != 0 || hidden.ErrorCount != 0 {
		t.Fatalf("清空后 SuccessCount/ErrorCount = (%d, %d), 期望 (0, 0)", hidden.SuccessCount, hidden.ErrorCount)
	}
	if hidden.TotalPages != 1 {
		t.Fatalf("清空后 TotalPages = %d, 期望 1", hidden.TotalPages)
	}

	// 新记录完成时间晚于水位线，应正常显示
	newBase := time.UnixMilli(clearedAt).UTC().Add(2 * time.Second)
	store.Record(logging.RequestInfo{
		ID: "new-ok", State: logging.StateCompleted, Protocol: "chat", Method: "POST",
		Path: "/v1/chat/completions", Model: "gemini-4-hydrogen", Account: "acc-new",
		Status: 200, ResponseSource: "remote", StartedAt: newBase, DurationMS: 100,
	}, nil)
	store.Record(logging.RequestInfo{
		ID: "new-error", State: logging.StateFailed, Protocol: "chat", Method: "POST",
		Path: "/v1/chat/completions", Model: "gemini-4-hydrogen", Account: "acc-new",
		Status: 502, ResponseSource: "local", Error: "new failure", StartedAt: newBase.Add(time.Second), DurationMS: 100,
	}, nil)
	store.flush()

	after, err := store.TrafficLogs(ctx, TrafficLogQuery{})
	if err != nil {
		t.Fatalf("新记录写入后 TrafficLogs: %v", err)
	}
	assertTrafficIDs(t, after, "new-ok", "new-error")
	if after.SuccessCount != 1 || after.ErrorCount != 1 {
		t.Fatalf("新记录写入后 SuccessCount/ErrorCount = (%d, %d), 期望 (1, 1)", after.SuccessCount, after.ErrorCount)
	}

	// 用量账本不因清空流量日志而删除：旧记录仍可通过请求记录接口读到
	ledger, err := store.Records(ctx, UsageRecordQuery{
		From: oldBase.Add(-time.Hour), To: time.Now().Add(time.Hour), Limit: 50,
	})
	if err != nil {
		t.Fatalf("Records: %v", err)
	}
	ledgerIDs := make([]string, 0, len(ledger.Items))
	for _, item := range ledger.Items {
		ledgerIDs = append(ledgerIDs, item.ID)
	}
	wantLedger := []string{"old-ok", "old-error", "new-ok", "new-error"}
	slices.Sort(ledgerIDs)
	slices.Sort(wantLedger)
	if !slices.Equal(ledgerIDs, wantLedger) {
		t.Fatalf("账本 ID = %v, 期望 %v", ledgerIDs, wantLedger)
	}
	for _, id := range []string{"old-ok", "old-error"} {
		if _, ok, err := store.Request(ctx, id); err != nil || !ok {
			t.Fatalf("清空后账本记录 %s 应仍存在: ok=%v err=%v", id, ok, err)
		}
	}
}

func TestTrafficLogPersistsMethodSourceAndPeak(t *testing.T) {
	store, ctx := openTrafficStore(t)
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

	cases := []struct {
		name       string
		id         string
		state      string
		status     int
		account    string
		provider   string
		source     string
		peak       int
		wantSource string
		wantPeak   int
	}{
		{"失败记录保存峰值并按状态回填为本地", "rec-fail", logging.StateFailed, 500, "acc-1", "provider-1", "", 7, "local", 7},
		{"成功记录不保存峰值并按账号回填为远端", "rec-ok", logging.StateCompleted, 200, "acc-1", "provider-1", "", 9, "remote", 0},
		{"无账号与模型的成功记录回填为本地且不保存峰值", "rec-local-ok", logging.StateCompleted, 200, "", "", "", 5, "local", 0},
		{"显式来源优先于回填", "rec-explicit", logging.StateFailed, 503, "acc-1", "provider-1", "remote", 3, "remote", 3},
		{"状态码 400 即使未标记失败也保存峰值", "rec-400", logging.StateCompleted, 400, "acc-1", "provider-1", "", 2, "local", 2},
		{"状态 200 但标记失败时保存峰值并回填远端", "rec-failed-200", logging.StateFailed, 200, "acc-1", "provider-1", "", 6, "remote", 6},
	}
	for index, tc := range cases {
		store.Record(logging.RequestInfo{
			ID: tc.id, State: tc.state, Protocol: "chat", Method: "PUT", Path: "/v1/test", Model: "m",
			ProviderModel: tc.provider, Account: tc.account, Status: tc.status, ResponseSource: tc.source,
			InFlightPeak: tc.peak, StartedAt: base.Add(time.Duration(index) * time.Second), DurationMS: 10,
		}, nil)
	}
	store.flush()

	for _, tc := range cases {
		record, ok, err := store.Request(ctx, tc.id)
		if err != nil || !ok {
			t.Fatalf("Request(%s): ok=%v err=%v", tc.id, ok, err)
		}
		if record.Method != "PUT" {
			t.Errorf("%s Method = %q, 期望 PUT", tc.id, record.Method)
		}
		if record.ResponseSource != tc.wantSource {
			t.Errorf("%s ResponseSource = %q, 期望 %q", tc.id, record.ResponseSource, tc.wantSource)
		}
		if record.InFlightPeak != tc.wantPeak {
			t.Errorf("%s InFlightPeak = %d, 期望 %d", tc.id, record.InFlightPeak, tc.wantPeak)
		}
	}
}

func TestTrafficLogFromLoggingRequestFinish(t *testing.T) {
	store, ctx := openTrafficStore(t)

	okRequest, _ := logging.NewRequest(context.Background(), "POST", "/v1/chat/completions", "127.0.0.1")
	okRequest.Begin("chat", "gemini-4-hydrogen", false, 1, 0)
	okRequest.AccountReady("acc-live", "gemini-4-hydrogen")
	okRequest.ObserveInFlight(7)
	okInfo := okRequest.Finish(200, false)
	if okInfo.State != logging.StateCompleted || okInfo.Status != 200 || okInfo.ResponseSource != "remote" || okInfo.InFlightPeak != 7 {
		t.Fatalf("成功请求完成信息 = %+v", okInfo)
	}

	failRequest, _ := logging.NewRequest(context.Background(), "PUT", "/v1/messages", "127.0.0.1")
	failRequest.Begin("messages", "claude-sonnet-4", false, 1, 0)
	failRequest.ObserveInFlight(4)
	failRequest.Fail(500, "upstream error")
	failInfo := failRequest.Finish(500, false)
	if failInfo.State != logging.StateFailed || failInfo.Status != 500 || failInfo.ResponseSource != "local" || failInfo.InFlightPeak != 4 {
		t.Fatalf("失败请求完成信息 = %+v", failInfo)
	}

	store.Record(okInfo, nil)
	store.Record(failInfo, nil)
	store.flush()

	okRecord, ok, err := store.Request(ctx, okInfo.ID)
	if err != nil || !ok {
		t.Fatalf("Request(成功): ok=%v err=%v", ok, err)
	}
	if okRecord.Method != "POST" || okRecord.ResponseSource != "remote" || okRecord.InFlightPeak != 0 {
		t.Errorf("成功记录 = method %q, source %q, peak %d, 期望 POST/remote/0", okRecord.Method, okRecord.ResponseSource, okRecord.InFlightPeak)
	}
	failRecord, ok, err := store.Request(ctx, failInfo.ID)
	if err != nil || !ok {
		t.Fatalf("Request(失败): ok=%v err=%v", ok, err)
	}
	if failRecord.Method != "PUT" || failRecord.ResponseSource != "local" || failRecord.InFlightPeak != 4 {
		t.Errorf("失败记录 = method %q, source %q, peak %d, 期望 PUT/local/4", failRecord.Method, failRecord.ResponseSource, failRecord.InFlightPeak)
	}
}

func TestOpenBackfillsMissingResponseSource(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "traffic_backfill.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	legacy := []struct {
		id       string
		status   int
		account  string
		provider string
		want     string
	}{
		{"legacy-remote", 200, "acc-1", "provider-1", "remote"},
		{"legacy-provider-remote", 200, "", "provider-2", "remote"},
		{"legacy-local-empty", 200, "", "", "local"},
		{"legacy-local-fail", 500, "acc-1", "provider-1", "local"},
		{"legacy-redirect", 302, "acc-2", "provider-2", "remote"},
		{"legacy-redirect-empty", 302, "", "", "local"},
		{"legacy-local-199", 199, "acc-1", "provider-1", "local"},
	}
	for index, item := range legacy {
		store.Record(logging.RequestInfo{
			ID: item.id, State: logging.StateCompleted, Protocol: "chat", Method: "POST", Path: "/v1/test",
			Model: "m", ProviderModel: item.provider, Account: item.account, Status: item.status,
			ResponseSource: "", StartedAt: base.Add(time.Duration(index) * time.Second), DurationMS: 10,
		}, nil)
	}
	store.flush()
	// 模拟旧版本写入的记录缺少 response_source，确认打开账本时按最终规则回填
	if _, err := store.db.Exec("UPDATE requests SET response_source = ''"); err != nil {
		t.Fatalf("清空 response_source: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("重新 Open: %v", err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	for _, item := range legacy {
		record, ok, err := reopened.Request(context.Background(), item.id)
		if err != nil || !ok {
			t.Fatalf("Request(%s): ok=%v err=%v", item.id, ok, err)
		}
		if record.ResponseSource != item.want {
			t.Errorf("%s ResponseSource = %q, 期望 %q", item.id, record.ResponseSource, item.want)
		}
	}
}

func TestParseTrafficLogQuery(t *testing.T) {
	valid := []struct {
		name   string
		values url.Values
		want   TrafficLogQuery
	}{
		{"默认值", url.Values{}, TrafficLogQuery{Page: 1, PageSize: 50}},
		{
			"完整参数",
			url.Values{"q": {"  errors  "}, "account": {"  acc-1  "}, "source": {"remote"}, "quick": {"claude"}, "errors": {"true"}, "page": {"3"}, "size": {"200"}},
			TrafficLogQuery{Search: "errors", Account: "acc-1", Source: "remote", Quick: "claude", ErrorsOnly: true, Page: 3, PageSize: 200},
		},
		{
			"all 与空白归一化",
			url.Values{"q": {" "}, "account": {" all "}, "source": {"all"}, "quick": {"all"}, "errors": {" false "}, "page": {" 1 "}, "size": {" 1 "}},
			TrafficLogQuery{Page: 1, PageSize: 1},
		},
		{"边界值", url.Values{"page": {"1"}, "size": {"500"}}, TrafficLogQuery{Page: 1, PageSize: 500}},
		{"布尔 1", url.Values{"errors": {"1"}}, TrafficLogQuery{ErrorsOnly: true, Page: 1, PageSize: 50}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTrafficLogQuery(tc.values)
			if err != nil {
				t.Fatalf("parseTrafficLogQuery: %v", err)
			}
			if got != tc.want {
				t.Fatalf("查询 = %+v, 期望 %+v", got, tc.want)
			}
		})
	}

	invalid := []struct {
		name    string
		values  url.Values
		wantSub string
	}{
		{"非法 source", url.Values{"source": {"proxy"}}, "source"},
		{"非法 quick", url.Values{"quick": {"video"}}, "quick"},
		{"非法 errors", url.Values{"errors": {"maybe"}}, "errors"},
		{"page 为 0", url.Values{"page": {"0"}}, "page"},
		{"page 为负", url.Values{"page": {"-1"}}, "page"},
		{"page 非数字", url.Values{"page": {"abc"}}, "page"},
		{"size 为 0", url.Values{"size": {"0"}}, "size"},
		{"size 超过上限", url.Values{"size": {"501"}}, "size"},
		{"size 非数字", url.Values{"size": {"abc"}}, "size"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTrafficLogQuery(tc.values)
			if err == nil {
				t.Fatalf("parseTrafficLogQuery = %+v, 期望错误", got)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("错误 = %q, 应包含 %q", err.Error(), tc.wantSub)
			}
			if got != (TrafficLogQuery{}) {
				t.Fatalf("非法参数返回查询 = %+v, 期望零值", got)
			}
		})
	}
}
