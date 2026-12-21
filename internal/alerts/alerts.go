// Package alerts 统一评估运行告警并按配置推送到 Webhook 或 Telegram
package alerts

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/adapter"
	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/Mag1cFall/Gemini-Web2API/internal/requestdb"
)

// Alert 是一条运行告警
type Alert struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Options 是告警判定阈值
type Options struct {
	MinAvailable    int           `json:"min_available"`
	RateLimitWindow time.Duration `json:"-"`
	RateLimitCount  int           `json:"rate_limit_count"`
	FailureRate     float64       `json:"failure_rate"`
	RebuildRate     float64       `json:"rebuild_rate"`
}

// DefaultOptions 返回默认告警阈值
func DefaultOptions() Options {
	return Options{
		MinAvailable:    2,
		RateLimitWindow: 5 * time.Minute,
		RateLimitCount:  5,
		FailureRate:     0.3,
		RebuildRate:     0.2,
	}
}

// LoadOptions 从环境变量读取告警阈值，未设置或无效时使用默认值
func LoadOptions() Options {
	options := DefaultOptions()
	if value, ok := envInt("ALERT_MIN_AVAILABLE"); ok {
		options.MinAvailable = max(0, value)
	}
	if value, ok := envInt("ALERT_RATE_LIMIT_THRESHOLD"); ok {
		options.RateLimitCount = max(1, value)
	}
	if value, ok := envSeconds("ALERT_RATE_LIMIT_WINDOW"); ok {
		options.RateLimitWindow = value
	}
	if value, ok := envFloat("ALERT_FAILURE_RATE"); ok {
		options.FailureRate = value
	}
	if value, ok := envFloat("ALERT_REBUILD_RATE"); ok {
		options.RebuildRate = value
	}
	return options
}

// Evaluate 根据账号池、会话指标、最近失败与账本状态生成当前告警
func Evaluate(ctx context.Context, accountPool *balancer.AccountPool, store *requestdb.Store, now time.Time, options Options) []Alert {
	result := make([]Alert, 0)
	if accountPool == nil {
		return result
	}
	pool := accountPool.Status()
	inventory := adapter.SessionInventory(accountPool)
	blocked := 0
	for _, session := range inventory.Sessions {
		if session.Blocked {
			blocked++
		}
	}
	if !pool.Ready() {
		result = append(result, Alert{Level: "critical", Code: "no_ready_account", Message: "没有可调度的账号或访客会话"})
	}
	if pool.Available == 0 && pool.CoolingDown > 0 {
		result = append(result, Alert{Level: "critical", Code: "all_accounts_cooling", Message: fmt.Sprintf("全部 %d 个账号处于冷却，当前无可用账号", pool.CoolingDown)})
	} else if pool.CoolingDown > 0 {
		result = append(result, Alert{Level: "warn", Code: "accounts_cooling", Message: fmt.Sprintf("%d 个账号冷却中，池内仍可用 %d 个", pool.CoolingDown, pool.Available)})
	}
	if pool.AuthRequired > 0 {
		result = append(result, Alert{Level: "warn", Code: "accounts_auth_required", Message: fmt.Sprintf("%d 个账号需要重新登录", pool.AuthRequired)})
	}
	if pool.Unavailable > 0 {
		result = append(result, Alert{Level: "warn", Code: "accounts_unavailable", Message: fmt.Sprintf("%d 个账号当前不可用", pool.Unavailable)})
	}
	if options.MinAvailable > 0 && pool.Available > 0 && pool.Available < options.MinAvailable {
		result = append(result, Alert{Level: "warn", Code: "available_accounts_low", Message: fmt.Sprintf("当前可用账号仅 %d 个，低于阈值 %d 个", pool.Available, options.MinAvailable)})
	}
	if blocked > 0 {
		result = append(result, Alert{Level: "warn", Code: "session_bindings_blocked", Message: fmt.Sprintf("%d 个自动会话因绑定账号不可调度而阻塞", blocked)})
	}
	stats := inventory.Stats
	if stats.WaitTimeouts > 0 {
		rate := 0.0
		if total := stats.StickyRequests + stats.AffinityRequests; total > 0 {
			rate = float64(stats.WaitTimeouts) / float64(total) * 100
		}
		level := "info"
		if stats.WaitTimeouts >= 3 && rate >= 10 {
			level = "warn"
		}
		result = append(result, Alert{Level: level, Code: "session_wait_timeouts", Message: fmt.Sprintf("绑定等待超时换号 %d 次（占粘性/亲和请求 %.1f%%）", stats.WaitTimeouts, rate)})
	}
	if total := stats.StickyRequests + stats.AffinityRequests; total >= 5 && options.RebuildRate > 0 {
		rate := float64(stats.RebuildRequests) / float64(total)
		if rate >= options.RebuildRate {
			result = append(result, Alert{Level: "warn", Code: "session_rebuild_rate_high", Message: fmt.Sprintf("自动会话重建率 %.1f%%（%d/%d），高于阈值 %.1f%%", rate*100, stats.RebuildRequests, total, options.RebuildRate*100)})
		}
	}
	if store != nil && options.RateLimitWindow > 0 {
		if counts, err := store.StatusCounts(ctx, now.Add(-options.RateLimitWindow)); err == nil {
			rateLimited := counts[429] + counts[503]
			if rateLimited >= options.RateLimitCount {
				level := "warn"
				if rateLimited >= options.RateLimitCount*2 {
					level = "critical"
				}
				result = append(result, Alert{Level: level, Code: "rate_limit_surge", Message: fmt.Sprintf("最近 %s 内 429/503 共 %d 次（429: %d，503: %d）", options.RateLimitWindow, rateLimited, counts[429], counts[503])})
			}
		}
	}
	recent := logging.RecentRequests()
	failedCount := 0
	for _, item := range recent {
		if item.State == logging.StateFailed {
			failedCount++
		}
	}
	if len(recent) >= 5 && options.FailureRate > 0 && float64(failedCount)/float64(len(recent)) >= options.FailureRate {
		result = append(result, Alert{Level: "warn", Code: "recent_failure_rate", Message: fmt.Sprintf("最近 %d 个请求中失败 %d 个", len(recent), failedCount)})
	}
	return result
}

func envInt(name string) (int, bool) {
	value, err := strconv.Atoi(os.Getenv(name))
	return value, err == nil
}

func envFloat(name string) (float64, bool) {
	value, err := strconv.ParseFloat(os.Getenv(name), 64)
	return value, err == nil
}

func envSeconds(name string) (time.Duration, bool) {
	raw := os.Getenv(name)
	if raw == "" {
		return 0, false
	}
	if value, err := time.ParseDuration(raw); err == nil {
		return value, value > 0
	}
	if seconds, err := strconv.Atoi(raw); err == nil {
		return time.Duration(seconds) * time.Second, seconds > 0
	}
	return 0, false
}
