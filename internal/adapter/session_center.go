package adapter

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
)

// sessionBasisInput 保存请求进入自动会话判定时的输入，供路由诊断说明判定依据
type sessionBasisInput struct {
	sessionKey       string
	fullHistory      bool
	hasTools         bool
	explicitThinking bool
}

type sessionBasisKey struct{}

// withAutoSession 按自动会话规则写入粘性标记，并保存判定依据供请求详情解释路由
func withAutoSession(ctx context.Context, sessionKey string, fullHistory bool, hasTools bool, explicitThinking bool) context.Context {
	ctx = withStickySession(ctx, autoStickySession(sessionKey, fullHistory, hasTools, explicitThinking))
	return context.WithValue(ctx, sessionBasisKey{}, sessionBasisInput{
		sessionKey: sessionKey, fullHistory: fullHistory, hasTools: hasTools, explicitThinking: explicitThinking,
	})
}

// sessionRouteClassification 返回请求的路由模式与判定依据：模式为 sticky、affinity 或 stateless
func sessionRouteClassification(ctx context.Context, sessionKey string, hasTools bool) (string, string) {
	input, _ := ctx.Value(sessionBasisKey{}).(sessionBasisInput)
	tokens := make([]string, 0, 5)
	add := func(token string) {
		if token != "" && !slices.Contains(tokens, token) {
			tokens = append(tokens, token)
		}
	}
	mode := "stateless"
	switch {
	case requestIsStickySession(ctx) && continueSession.Load():
		mode = "sticky"
	case requestStickyAffinity(ctx) || requestAccountAffinity(ctx) != "":
		mode = "affinity"
	}
	if !continueSession.Load() {
		add("continue_disabled")
	}
	if input.sessionKey != "" {
		if isHistoryKey(input.sessionKey) {
			add("history")
		} else {
			add("session")
		}
	}
	if sessionKey != "" {
		if isHistoryKey(sessionKey) {
			add("history")
		} else if input.sessionKey == "" {
			add("session")
		}
	}
	if input.fullHistory || requestHasFullHistory(ctx) {
		add("history")
	}
	if input.hasTools || hasTools {
		add("tools")
	}
	if input.explicitThinking {
		add("thinking")
	}
	if requestStickyAffinity(ctx) || requestAccountAffinity(ctx) != "" {
		add("affinity")
	}
	if len(tokens) == 0 || (len(tokens) == 1 && tokens[0] == "continue_disabled") {
		add("single_turn")
	}
	return mode, strings.Join(tokens, ",")
}

// sessionCenterMetrics 汇总自动会话路由指标，随进程启动重新计数
type sessionCenterMetrics struct {
	since              time.Time
	stickyRequests     atomic.Int64
	affinityRequests   atomic.Int64
	statelessRequests  atomic.Int64
	rebuildRequests    atomic.Int64
	rebuildEvents      atomic.Int64
	waitTimeouts       atomic.Int64
	waitCount          atomic.Int64
	waitTotalMS        atomic.Int64
	sameAccountRetries atomic.Int64
	accountSwitches    atomic.Int64
}

var sessionMetrics = sessionCenterMetrics{since: time.Now()}

func (m *sessionCenterMetrics) recordRoute(mode string) {
	switch mode {
	case "sticky":
		m.stickyRequests.Add(1)
	case "affinity":
		m.affinityRequests.Add(1)
	default:
		m.statelessRequests.Add(1)
	}
}

func (m *sessionCenterMetrics) recordRebuild(once *bool) {
	m.rebuildEvents.Add(1)
	if !*once {
		*once = true
		m.rebuildRequests.Add(1)
	}
}

func (m *sessionCenterMetrics) recordRetry() {
	m.sameAccountRetries.Add(1)
}

func (m *sessionCenterMetrics) recordSwitch() {
	m.accountSwitches.Add(1)
}

func (m *sessionCenterMetrics) recordWait(milliseconds int64, timedOut bool) {
	m.waitCount.Add(1)
	m.waitTotalMS.Add(max(0, milliseconds))
	if timedOut {
		m.waitTimeouts.Add(1)
	}
}

func (m *sessionCenterMetrics) recordWaitTimeout() {
	m.waitTimeouts.Add(1)
}

// SessionStats 是会话中心顶部的运行指标
type SessionStats struct {
	Active             int       `json:"active"`
	Temporary          int       `json:"temporary"`
	StickyRequests     int64     `json:"sticky_requests"`
	AffinityRequests   int64     `json:"affinity_requests"`
	StatelessRequests  int64     `json:"stateless_requests"`
	RebuildRequests    int64     `json:"rebuild_requests"`
	RebuildEvents      int64     `json:"rebuild_events"`
	WaitTimeouts       int64     `json:"wait_timeouts"`
	WaitCount          int64     `json:"wait_count"`
	WaitTotalMS        int64     `json:"wait_total_ms"`
	AverageWaitMS      int64     `json:"average_wait_ms"`
	SameAccountRetries int64     `json:"same_account_retries"`
	AccountSwitches    int64     `json:"account_switches"`
	Since              time.Time `json:"since"`
}

// SessionInfo 是会话中心展示的一个网页会话
type SessionInfo struct {
	CID           string    `json:"cid"`
	ResponseID    string    `json:"response_id,omitempty"`
	Account       string    `json:"account"`
	Model         string    `json:"model,omitempty"`
	Turns         int       `json:"turns"`
	ContextTokens int       `json:"context_tokens"`
	Temporary     bool      `json:"temporary"`
	Active        bool      `json:"active"`
	Bound         bool      `json:"bound"`
	Blocked       bool      `json:"blocked"`
	RetryAfterMS  int64     `json:"retry_after_ms,omitempty"`
	LastUsed      time.Time `json:"last_used"`
	ExpiresAt     time.Time `json:"expires_at"`
	Keys          int       `json:"keys"`
}

// SessionSnapshot 是 GET /api/sessions 的响应
type SessionSnapshot struct {
	Sessions []SessionInfo `json:"sessions"`
	Stats    SessionStats  `json:"stats"`
	Now      time.Time     `json:"now"`
}

// SessionInventory 返回当前内存中的网页会话与自动会话运行指标
func SessionInventory(pool *balancer.AccountPool) SessionSnapshot {
	now := time.Now()
	conversations.mu.Lock()
	groups := make(map[string]SessionInfo)
	keysByCID := make(map[string][]string)
	for key, entry := range conversations.states {
		if now.After(entry.expiresAt) || entry.snapshot.CID == "" {
			continue
		}
		cid := entry.snapshot.CID
		keysByCID[cid] = append(keysByCID[cid], key)
		current, exists := groups[cid]
		if !exists || entry.lastUsed.After(current.LastUsed) {
			_, temporary := conversations.temporary[cid]
			groups[cid] = SessionInfo{
				CID: cid, ResponseID: entry.snapshot.RID, Account: entry.accountID, Model: entry.model,
				Turns: entry.snapshot.Turns, ContextTokens: entry.contextTokens, Temporary: temporary,
				Active: conversations.active[cid] > 0, LastUsed: entry.lastUsed, ExpiresAt: entry.expiresAt,
			}
		} else if temporary, ok := conversations.temporary[cid]; ok && temporary.accountID != "" && current.Account == "" {
			current.Account = temporary.accountID
			groups[cid] = current
		}
	}
	conversations.mu.Unlock()

	sessions := make([]SessionInfo, 0, len(groups))
	temporaryCount := 0
	for cid, info := range groups {
		keys := keysByCID[cid]
		info.Keys = len(keys)
		if info.Temporary {
			temporaryCount++
		}
		if pool != nil {
			for _, key := range keys {
				if !pool.SessionBound(key) {
					continue
				}
				info.Bound = true
				wait, boundID, blocked := pool.SessionRetryAfter(key, info.Model)
				if blocked && boundID != "" {
					info.Blocked = true
					info.RetryAfterMS = max(info.RetryAfterMS, max(0, wait.Milliseconds()))
				}
			}
			if !info.Bound && pool.SessionBound(cid) {
				info.Bound = true
				wait, boundID, blocked := pool.SessionRetryAfter(cid, info.Model)
				if blocked && boundID != "" {
					info.Blocked = true
					info.RetryAfterMS = max(info.RetryAfterMS, max(0, wait.Milliseconds()))
				}
			}
		}
		if info.LastUsed.IsZero() {
			info.LastUsed = now
		}
		sessions = append(sessions, info)
	}
	slices.SortFunc(sessions, func(a, b SessionInfo) int {
		if !a.LastUsed.Equal(b.LastUsed) {
			if a.LastUsed.After(b.LastUsed) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.CID, b.CID)
	})
	average := int64(0)
	if count := sessionMetrics.waitCount.Load(); count > 0 {
		average = sessionMetrics.waitTotalMS.Load() / count
	}
	stats := SessionStats{
		Active: len(sessions), Temporary: temporaryCount,
		StickyRequests: sessionMetrics.stickyRequests.Load(), AffinityRequests: sessionMetrics.affinityRequests.Load(),
		StatelessRequests: sessionMetrics.statelessRequests.Load(), RebuildRequests: sessionMetrics.rebuildRequests.Load(),
		RebuildEvents: sessionMetrics.rebuildEvents.Load(), WaitTimeouts: sessionMetrics.waitTimeouts.Load(),
		WaitCount: sessionMetrics.waitCount.Load(), WaitTotalMS: sessionMetrics.waitTotalMS.Load(), AverageWaitMS: average,
		SameAccountRetries: sessionMetrics.sameAccountRetries.Load(), AccountSwitches: sessionMetrics.accountSwitches.Load(),
		Since: sessionMetrics.since,
	}
	return SessionSnapshot{Sessions: sessions, Stats: stats, Now: now}
}

// dropSession 删除一个网页会话的内存状态与持久化记录，返回解除的会话键数量；clearBindings 为真时同时解除账号绑定，
// 为假时保留账号绑定让下一轮在原账号按完整历史重建网页会话；临时会话仍交由清理任务删除网页历史
func dropSession(pool *balancer.AccountPool, cid string, clearBindings bool) int {
	if cid == "" {
		return 0
	}
	conversations.mu.Lock()
	keys := make([]string, 0, 8)
	for key, entry := range conversations.states {
		if key == cid || entry.snapshot.CID == cid {
			keys = append(keys, key)
			delete(conversations.states, key)
		}
	}
	delete(conversations.lastRequests, cid)
	store := conversations.store
	conversations.mu.Unlock()
	if clearBindings && pool != nil {
		for _, key := range keys {
			pool.ClearSession(key)
		}
		pool.ClearSession(cid)
	}
	if store != nil && len(keys) > 0 {
		go func() {
			if err := store.DeleteSessions(context.Background(), keys); err != nil {
				logging.Warn(logging.SourceService, "删除会话记录失败", "会话", cid, "错误", err)
			}
		}()
	}
	return len(keys)
}

// ReleaseSession 释放一个网页会话的内存状态、账号绑定与持久化记录，返回解除的会话键数量
func ReleaseSession(pool *balancer.AccountPool, cid string) int {
	return dropSession(pool, cid, true)
}

// RebuildSession 丢弃一个网页会话的游标状态与持久化记录但保留账号绑定，让下一轮请求在原账号按完整历史重建网页会话
func RebuildSession(cid string) int {
	return dropSession(nil, cid, false)
}
