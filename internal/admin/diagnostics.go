// Package admin 提供管理端接口：状态与事件流、账号、模型、请求、日志、用量与设置
package admin

import (
	"fmt"
	"net/http"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/adapter"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/gin-gonic/gin"
)

// diagnosticAlert 是诊断包与面板告警栏共用的一条告警
type diagnosticAlert struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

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

// diagnosticBundle 是脱敏诊断包：只包含运行状态、聚合指标、配置开关与脱敏后的最近失败摘要，
// 不包含 API Key、Cookie、密码、代理地址、账号邮箱或原始请求正文
type diagnosticBundle struct {
	GeneratedAt    time.Time            `json:"generated_at"`
	Runtime        diagnosticRuntime    `json:"runtime"`
	Service        diagnosticService    `json:"service"`
	Pool           diagnosticPool       `json:"pool"`
	Sessions       adapter.SessionStats `json:"sessions"`
	Config         diagnosticConfig     `json:"config"`
	Alerts         []diagnosticAlert    `json:"alerts"`
	RecentFailures []diagnosticFailure  `json:"recent_failures"`
	Redaction      []string             `json:"redaction"`
}

var (
	diagnosticQuery  = regexp.MustCompile(`(?i)\b(key|token|password|passwd|cookie|authorization|account)=([^&\s]+)`)
	diagnosticBearer = regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-]+`)
	diagnosticToken  = regexp.MustCompile(`(?i)\b(?:sk|adm|AIza)[A-Za-z0-9_\-\.]{8,}`)
	diagnosticEmail  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
)

// redactDiagnostic 把错误文本中的邮箱、令牌与查询参数替换为占位符并限制长度
func redactDiagnostic(text string) string {
	text = diagnosticQuery.ReplaceAllString(text, "$1=<redacted>")
	text = diagnosticBearer.ReplaceAllString(text, "Bearer <redacted>")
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
	blocked := 0
	for _, session := range inventory.Sessions {
		if session.Blocked {
			blocked++
		}
	}
	alerts := make([]diagnosticAlert, 0)
	if !pool.Ready() {
		alerts = append(alerts, diagnosticAlert{Level: "critical", Code: "no_ready_account", Message: "没有可调度的账号或访客会话"})
	}
	if pool.Available == 0 && pool.CoolingDown > 0 {
		alerts = append(alerts, diagnosticAlert{Level: "critical", Code: "all_accounts_cooling", Message: fmt.Sprintf("全部 %d 个账号处于冷却，当前无可用账号", pool.CoolingDown)})
	} else if pool.CoolingDown > 0 {
		alerts = append(alerts, diagnosticAlert{Level: "warn", Code: "accounts_cooling", Message: fmt.Sprintf("%d 个账号冷却中，池内仍可用 %d 个", pool.CoolingDown, pool.Available)})
	}
	if pool.AuthRequired > 0 {
		alerts = append(alerts, diagnosticAlert{Level: "warn", Code: "accounts_auth_required", Message: fmt.Sprintf("%d 个账号需要重新登录", pool.AuthRequired)})
	}
	if pool.Unavailable > 0 {
		alerts = append(alerts, diagnosticAlert{Level: "warn", Code: "accounts_unavailable", Message: fmt.Sprintf("%d 个账号当前不可用", pool.Unavailable)})
	}
	if blocked > 0 {
		alerts = append(alerts, diagnosticAlert{Level: "warn", Code: "session_bindings_blocked", Message: fmt.Sprintf("%d 个自动会话因绑定账号不可调度而阻塞", blocked)})
	}
	if stats := inventory.Stats; stats.WaitTimeouts > 0 {
		rate := 0.0
		if total := stats.StickyRequests + stats.AffinityRequests; total > 0 {
			rate = float64(stats.WaitTimeouts) / float64(total) * 100
		}
		level := "info"
		if stats.WaitTimeouts >= 3 && rate >= 10 {
			level = "warn"
		}
		alerts = append(alerts, diagnosticAlert{Level: level, Code: "session_wait_timeouts", Message: fmt.Sprintf("绑定等待超时换号 %d 次（占粘性/亲和请求 %.1f%%）", stats.WaitTimeouts, rate)})
	}
	recent := logging.RecentRequests()
	failures := make([]diagnosticFailure, 0)
	failedCount := 0
	for _, item := range recent {
		if item.State != logging.StateFailed {
			continue
		}
		failedCount++
		if len(failures) >= 5 {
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
	if len(recent) >= 5 && failedCount*100/len(recent) >= 30 {
		alerts = append(alerts, diagnosticAlert{Level: "warn", Code: "recent_failure_rate", Message: fmt.Sprintf("最近 %d 个请求中失败 %d 个", len(recent), failedCount)})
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
		Alerts: alerts, RecentFailures: failures,
		Redaction: []string{
			"不包含 API Key、Cookie、密码、代理地址、账号邮箱与请求正文",
			"最近失败摘要已屏蔽邮箱、Bearer 令牌、sk-/adm-/AIza 前缀密钥与 key/token/password/cookie/account 参数",
		},
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, bundle)
}
