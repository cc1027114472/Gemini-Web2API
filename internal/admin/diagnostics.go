// Package admin 提供管理端接口：状态与事件流、账号、模型、请求、日志、用量与设置
package admin

import (
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/adapter"
	"github.com/Mag1cFall/Gemini-Web2API/internal/alerts"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/Mag1cFall/Gemini-Web2API/internal/requestdb"
	"github.com/gin-gonic/gin"
)

// diagnosticAlert 是诊断包与面板告警栏共用的一条告警
type diagnosticAlert = alerts.Alert

type diagnosticRuntime struct {
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	NumCPU    int    `json:"num_cpu"`
}

type diagnosticService struct {
	Ready          bool   `json:"ready"`
	Version        string `json:"version"`
	UptimeSeconds  int64  `json:"uptime_seconds"`
	ActiveRequests int    `json:"active_requests"`
	ListenAddress  string `json:"listen_address"`
}

type diagnosticPool struct {
	Total        int  `json:"total"`
	Available    int  `json:"available"`
	CoolingDown  int  `json:"cooling_down"`
	Initializing int  `json:"initializing"`
	AuthRequired int  `json:"auth_required"`
	Unavailable  int  `json:"unavailable"`
	Disabled     int  `json:"disabled"`
	GuestReady   bool `json:"guest_ready"`
	Models       int  `json:"models"`
}

type diagnosticConfig struct {
	ContinueSession       bool     `json:"continue_session"`
	StickyWaitTimeout     string   `json:"sticky_wait_timeout"`
	StickyJitter          bool     `json:"sticky_jitter"`
	RebuildMaxTokens      int      `json:"rebuild_max_tokens"`
	SessionTTL            string   `json:"session_ttl"`
	AccountCooldown       string   `json:"account_cooldown"`
	PerAccountConcurrency int      `json:"per_account_concurrency"`
	RoutingStrategy       string   `json:"routing_strategy"`
	SaveHistory           bool     `json:"save_history"`
	Keepalive             bool     `json:"nonstream_keepalive"`
	FakeStream            bool     `json:"fake_stream"`
	FirstEventHedge       string   `json:"first_event_hedge"`
	FirstEventTimeout     string   `json:"first_event_timeout"`
	LogLevel              string   `json:"log_level"`
	LogFormat             string   `json:"log_format"`
	RequestBodyLog        bool     `json:"request_body_log"`
	AdminAuthEnabled      bool     `json:"admin_auth_enabled"`
	RestartRequired       bool     `json:"restart_required"`
	InvalidKeys           []string `json:"invalid_keys,omitempty"`
}

type diagnosticFailure struct {
	At                   time.Time `json:"at"`
	Model                string    `json:"model,omitempty"`
	Protocol             string    `json:"protocol,omitempty"`
	Status               int       `json:"status,omitempty"`
	Error                string    `json:"error,omitempty"`
	SessionMode          string    `json:"session_mode,omitempty"`
	SessionBasis         string    `json:"session_basis,omitempty"`
	SessionWaitTimedOut  bool      `json:"session_wait_timed_out,omitempty"`
	SessionRebuildReason string    `json:"session_rebuild_reason,omitempty"`
}

// diagnosticLog 是脱敏后的最近日志摘要
type diagnosticLog struct {
	At        time.Time `json:"at"`
	Level     string    `json:"level"`
	Source    string    `json:"source,omitempty"`
	RequestID string    `json:"request_id,omitempty"`
	Text      string    `json:"text"`
}

// diagnosticAttempt 是请求链路中一次未成功的上游尝试摘要
type diagnosticAttempt struct {
	Account    string `json:"account,omitempty"`
	Status     int    `json:"status,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Hedge      bool   `json:"hedge,omitempty"`
	Superseded bool   `json:"superseded,omitempty"`
}

// diagnosticTrace 是最近请求的脱敏链路摘要
type diagnosticTrace struct {
	ID                   string              `json:"id"`
	At                   time.Time           `json:"at"`
	Model                string              `json:"model,omitempty"`
	Protocol             string              `json:"protocol,omitempty"`
	State                string              `json:"state"`
	Status               int                 `json:"status,omitempty"`
	DurationMS           int64               `json:"duration_ms,omitempty"`
	FirstEventMS         int64               `json:"first_event_ms,omitempty"`
	ToolCalls            int                 `json:"tool_calls,omitempty"`
	FinishReason         string              `json:"finish_reason,omitempty"`
	Error                string              `json:"error,omitempty"`
	SessionMode          string              `json:"session_mode,omitempty"`
	SessionBasis         string              `json:"session_basis,omitempty"`
	SessionWaitMS        int64               `json:"session_wait_ms,omitempty"`
	SessionWaitTimedOut  bool                `json:"session_wait_timed_out,omitempty"`
	SessionRebuilt       bool                `json:"session_rebuilt,omitempty"`
	SessionRebuildCount  int                 `json:"session_rebuild_count,omitempty"`
	SessionRebuildReason string              `json:"session_rebuild_reason,omitempty"`
	SessionSwitched      bool                `json:"session_account_switched,omitempty"`
	SessionRetryCount    int                 `json:"session_retry_count,omitempty"`
	SessionTrimmedTokens int                 `json:"session_trimmed_tokens,omitempty"`
	SessionTempPromoted  bool                `json:"session_temp_promoted,omitempty"`
	Attempts             []diagnosticAttempt `json:"attempts,omitempty"`
}

// diagnosticBundle 是脱敏诊断包：包含运行状态、聚合指标、配置开关、告警规则、
// 脱敏最近日志、最近失败与请求链路摘要，不包含 API Key、Cookie、密码、代理地址、账号邮箱或原始请求正文
type diagnosticBundle struct {
	GeneratedAt    time.Time                  `json:"generated_at"`
	Runtime        diagnosticRuntime          `json:"runtime"`
	Service        diagnosticService          `json:"service"`
	Pool           diagnosticPool             `json:"pool"`
	Sessions       adapter.SessionStats       `json:"sessions"`
	Config         diagnosticConfig           `json:"config"`
	AlertRules     alerts.Options             `json:"alert_rules"`
	Alerts         []diagnosticAlert          `json:"alerts"`
	Notifications  *alerts.NotificationStatus `json:"notifications,omitempty"`
	RecentFailures []diagnosticFailure        `json:"recent_failures"`
	RecentLogs     []diagnosticLog            `json:"recent_logs"`
	RecentTraces   []diagnosticTrace          `json:"recent_traces"`
	Redaction      []string                   `json:"redaction"`
}

var (
	diagnosticQuery  = regexp.MustCompile(`(?i)\b(api[_-]?key|key|token|password|passwd|cookie|authorization|account)=([^&\s]+)`)
	diagnosticBearer = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]+`)
	diagnosticURL    = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^:@/\s]+):([^@/\s]*)@`)
	diagnosticToken  = regexp.MustCompile(`(?i)\b(?:sk|adm|AIza)[A-Za-z0-9_\-\.]{8,}`)
	diagnosticEmail  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

// redactDiagnostic 把错误文本中的邮箱、令牌与查询参数替换为占位符并限制长度
func redactDiagnostic(text string) string {
	text = diagnosticQuery.ReplaceAllString(text, "$1=<redacted>")
	text = diagnosticBearer.ReplaceAllString(text, "Bearer <redacted>")
	text = diagnosticURL.ReplaceAllString(text, "$1<redacted>@")
	text = diagnosticToken.ReplaceAllString(text, "<redacted>")
	text = diagnosticEmail.ReplaceAllString(text, "<email>")
	runes := []rune(text)
	if len(runes) > 240 {
		text = string(runes[:240]) + "…"
	}
	return strings.TrimSpace(text)
}

// diagnostics 返回脱敏诊断包，供面板复制或下载后排查问题
func (h *handler) diagnostics(c *gin.Context) {
	started := h.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	pool := h.Pool.Status()
	view := h.Settings.View()
	inventory := adapter.SessionInventory(h.Pool)
	alertRules := alerts.LoadOptions()
	activeAlerts := alerts.Evaluate(c.Request.Context(), h.Pool, h.Store, time.Now(), alertRules)
	recent := logging.RecentRequests()
	failures := make([]diagnosticFailure, 0)
	for _, item := range recent {
		if item.State != logging.StateFailed || len(failures) >= 5 {
			continue
		}
		message := item.Error
		if message == "" && len(item.Attempts) > 0 {
			message = item.Attempts[len(item.Attempts)-1].Error
		}
		failures = append(failures, diagnosticFailure{
			At: item.StartedAt, Model: item.Model, Protocol: item.Protocol, Status: item.Status,
			Error: redactDiagnostic(message), SessionMode: item.SessionMode, SessionBasis: item.SessionBasis,
			SessionWaitTimedOut: item.SessionWaitTimedOut, SessionRebuildReason: item.SessionRebuildReason,
		})
	}
	recentLogs := make([]diagnosticLog, 0)
	recentTraces := make([]diagnosticTrace, 0)
	if h.Store != nil {
		now := time.Now()
		if page, err := h.Store.Logs(c.Request.Context(), requestdb.LogQuery{From: now.Add(-24 * time.Hour), To: now.Add(time.Minute), Limit: 20}); err == nil {
			for _, entry := range page.Items {
				requestID := ""
				if entry.Request != nil {
					requestID = entry.Request.ID
				}
				recentLogs = append(recentLogs, diagnosticLog{At: entry.Time, Level: entry.Level, Source: entry.Source, RequestID: requestID, Text: redactDiagnostic(entry.Event.Text())})
			}
		}
	}
	for _, item := range recent {
		if len(recentTraces) >= 5 {
			break
		}
		trace := diagnosticTrace{
			ID: item.ID, At: item.StartedAt, Model: item.Model, Protocol: item.Protocol, State: item.State,
			Status: item.Status, DurationMS: item.DurationMS, FirstEventMS: item.FirstEventMS, ToolCalls: item.ToolCalls,
			FinishReason: item.FinishReason, Error: redactDiagnostic(item.Error),
			SessionMode: item.SessionMode, SessionBasis: item.SessionBasis, SessionWaitMS: item.SessionWaitMS,
			SessionWaitTimedOut: item.SessionWaitTimedOut, SessionRebuilt: item.SessionRebuilt,
			SessionRebuildCount: item.SessionRebuildCount, SessionRebuildReason: item.SessionRebuildReason,
			SessionSwitched: item.SessionSwitched, SessionRetryCount: item.SessionRetryCount,
			SessionTrimmedTokens: item.SessionTrimmedTokens, SessionTempPromoted: item.SessionTempPromoted,
		}
		for _, attempt := range item.Attempts {
			trace.Attempts = append(trace.Attempts, diagnosticAttempt{
				Account: redactDiagnostic(attempt.Account), Status: attempt.Status, Error: redactDiagnostic(attempt.Error),
				DurationMS: attempt.DurationMS, Hedge: attempt.Hedge, Superseded: attempt.Superseded,
			})
		}
		recentTraces = append(recentTraces, trace)
	}
	invalid := make([]string, 0, len(view.Invalid))
	for _, item := range view.Invalid {
		invalid = append(invalid, item.Key)
	}
	bundle := diagnosticBundle{
		GeneratedAt: time.Now().UTC(),
		Runtime: diagnosticRuntime{
			GoVersion: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, NumCPU: runtime.NumCPU(),
		},
		Service: diagnosticService{
			Ready: pool.Ready(), Version: h.Version, UptimeSeconds: int64(time.Since(started).Seconds()),
			ActiveRequests: logging.ActiveCount(), ListenAddress: h.ListenAddr,
		},
		Pool: diagnosticPool{
			Total: pool.Total, Available: pool.Available, CoolingDown: pool.CoolingDown, Initializing: pool.Initializing,
			AuthRequired: pool.AuthRequired, Unavailable: pool.Unavailable, Disabled: pool.Disabled,
			GuestReady: pool.Guest != nil && pool.Guest.State == "ready", Models: len(h.Pool.ModelAccounts()),
		},
		Sessions: inventory.Stats,
		Config: diagnosticConfig{
			ContinueSession: view.ContinueSession, StickyWaitTimeout: view.StickyWaitTimeout, StickyJitter: view.StickyJitter,
			RebuildMaxTokens: view.RebuildMaxTokens, SessionTTL: view.SessionTTL, AccountCooldown: view.AccountCooldown,
			PerAccountConcurrency: view.Concurrency, RoutingStrategy: view.RoutingStrategy, SaveHistory: view.SaveHistory,
			Keepalive: view.Keepalive, FakeStream: view.FakeStream, FirstEventHedge: view.FirstEventHedge,
			FirstEventTimeout: view.FirstEventTimeout, LogLevel: view.LogLevel, LogFormat: view.LogFormat,
			RequestBodyLog: view.RequestBodyLog, AdminAuthEnabled: view.AdminAuthEnabled, RestartRequired: view.RestartRequired,
			InvalidKeys: invalid,
		},
		AlertRules: alertRules, Alerts: activeAlerts, RecentFailures: failures,
		RecentLogs: recentLogs, RecentTraces: recentTraces,
		Redaction: []string{
			"不包含 API Key、Cookie、密码、代理地址、账号邮箱与请求正文",
			"最近失败、最近日志与请求链路摘要已屏蔽邮箱、Bearer 令牌、sk-/adm-/AIza 前缀密钥与 key/token/password/cookie/account 参数",
		},
	}
	if h.Notifier != nil {
		status := h.Notifier.Status()
		bundle.Notifications = &status
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, bundle)
}
