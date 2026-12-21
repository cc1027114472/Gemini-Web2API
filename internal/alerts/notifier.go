package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// NotifyConfig 是告警通知渠道与去重节奏
type NotifyConfig struct {
	WebhookURL       string
	TelegramBotToken string
	TelegramChatID   string
	Interval         time.Duration
	Repeat           time.Duration
	// TelegramBaseURL 仅用于测试替换 Telegram API 地址
	TelegramBaseURL string
}

// LoadNotifyConfig 从环境变量读取告警通知配置
func LoadNotifyConfig() NotifyConfig {
	config := NotifyConfig{
		WebhookURL:       strings.TrimSpace(os.Getenv("ALERT_WEBHOOK_URL")),
		TelegramBotToken: strings.TrimSpace(os.Getenv("ALERT_TELEGRAM_BOT_TOKEN")),
		TelegramChatID:   strings.TrimSpace(os.Getenv("ALERT_TELEGRAM_CHAT_ID")),
		Interval:         30 * time.Second,
		Repeat:           30 * time.Minute,
		TelegramBaseURL:  "https://api.telegram.org",
	}
	if value, ok := envSeconds("ALERT_INTERVAL"); ok {
		config.Interval = max(5*time.Second, value)
	}
	if value, ok := envSeconds("ALERT_REPEAT"); ok {
		config.Repeat = max(time.Minute, value)
	}
	return config
}

// NotificationStatus 是诊断包中展示的通知渠道状态
type NotificationStatus struct {
	Enabled            bool       `json:"enabled"`
	WebhookConfigured  bool       `json:"webhook_configured"`
	TelegramConfigured bool       `json:"telegram_configured"`
	IntervalSeconds    int        `json:"interval_seconds,omitempty"`
	RepeatSeconds      int        `json:"repeat_seconds,omitempty"`
	LastSentAt         *time.Time `json:"last_sent_at,omitempty"`
	LastError          string     `json:"last_error,omitempty"`
	Sent               int        `json:"sent"`
	LastAlerts         []Alert    `json:"last_alerts,omitempty"`
}

// Notifier 把新出现或升级的告警推送到 Webhook 与 Telegram，并按冷却时间重复提醒
type Notifier struct {
	config  NotifyConfig
	client  *http.Client
	mu      sync.Mutex
	last    map[string]time.Time
	level   map[string]string
	sent    int
	lastAt  time.Time
	lastErr string
	lastMsg []Alert
}

// NewNotifier 创建告警通知器
func NewNotifier(config NotifyConfig) *Notifier {
	if config.TelegramBaseURL == "" {
		config.TelegramBaseURL = "https://api.telegram.org"
	}
	return &Notifier{
		config: config,
		client: &http.Client{Timeout: 10 * time.Second},
		last:   make(map[string]time.Time),
		level:  make(map[string]string),
	}
}

// Enabled 报告是否配置了至少一个通知渠道
func (n *Notifier) Enabled() bool {
	return n != nil && (n.config.WebhookURL != "" || n.config.TelegramBotToken != "" && n.config.TelegramChatID != "")
}

// Status 返回通知器当前配置与最近推送结果
func (n *Notifier) Status() NotificationStatus {
	if n == nil {
		return NotificationStatus{}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	status := NotificationStatus{
		Enabled:            n.Enabled(),
		WebhookConfigured:  n.config.WebhookURL != "",
		TelegramConfigured: n.config.TelegramBotToken != "" && n.config.TelegramChatID != "",
		IntervalSeconds:    int(n.config.Interval / time.Second),
		RepeatSeconds:      int(n.config.Repeat / time.Second),
		LastError:          n.lastErr,
		Sent:               n.sent,
	}
	if !n.lastAt.IsZero() {
		at := n.lastAt
		status.LastSentAt = &at
	}
	if len(n.lastMsg) > 0 {
		status.LastAlerts = append([]Alert(nil), n.lastMsg...)
	}
	return status
}

// Run 定时评估并推送告警，直到 ctx 结束；未配置通知渠道时直接返回
func (n *Notifier) Run(ctx context.Context, evaluate func(context.Context) []Alert) {
	if !n.Enabled() {
		return
	}
	interval := n.config.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n.check(ctx, evaluate)
		}
	}
}

// check 评估当前告警并只为新出现、级别变化或超过重复间隔的告警发送通知
func (n *Notifier) check(ctx context.Context, evaluate func(context.Context) []Alert) {
	if n == nil || evaluate == nil {
		return
	}
	current := make(map[string]Alert)
	for _, alert := range evaluate(ctx) {
		if alert.Level == "info" {
			continue
		}
		current[alert.Code] = alert
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	for code := range n.last {
		if _, ok := current[code]; !ok {
			delete(n.last, code)
			delete(n.level, code)
		}
	}
	pending := make([]Alert, 0)
	for code, alert := range current {
		last, seen := n.last[code]
		if !seen || n.level[code] != alert.Level || now.Sub(last) >= n.repeat() {
			pending = append(pending, alert)
		}
	}
	if len(pending) == 0 {
		return
	}
	sort.Slice(pending, func(i, j int) bool { return pending[i].Code < pending[j].Code })
	if err := n.sendLocked(ctx, pending); err != nil {
		n.lastErr = err.Error()
		return
	}
	for _, alert := range pending {
		n.last[alert.Code] = now
		n.level[alert.Code] = alert.Level
	}
	n.sent++
	n.lastAt = now
	n.lastErr = ""
	n.lastMsg = append([]Alert(nil), pending...)
}

func (n *Notifier) repeat() time.Duration {
	if n.config.Repeat <= 0 {
		return 30 * time.Minute
	}
	return n.config.Repeat
}

// Notify 立即发送给定告警，供测试通知接口与内部定时推送使用
func (n *Notifier) Notify(ctx context.Context, alerts []Alert) error {
	if n == nil {
		return errors.New("通知器未启用")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.sendLocked(ctx, alerts); err != nil {
		n.lastErr = err.Error()
		return err
	}
	n.sent++
	n.lastAt = time.Now()
	n.lastErr = ""
	n.lastMsg = append([]Alert(nil), alerts...)
	return nil
}

// Test 向已配置的渠道发送一条测试通知
func (n *Notifier) Test(ctx context.Context) error {
	if !n.Enabled() {
		return errors.New("尚未配置 Webhook 或 Telegram 通知渠道")
	}
	return n.Notify(ctx, []Alert{{Level: "info", Code: "test_notification", Message: "这是一条来自 Gemini-Web2API 的测试通知，说明告警推送渠道可正常送达。"}})
}

// sendLocked 发送通知到已配置的全部渠道；调用方需持有 n.mu
func (n *Notifier) sendLocked(ctx context.Context, alerts []Alert) error {
	text := formatMessage(alerts)
	var errs []error
	if n.config.WebhookURL != "" {
		payload := map[string]any{
			"text":         text,
			"alerts":       alerts,
			"generated_at": time.Now().UTC(),
			"source":       "gemini-web2api",
		}
		body, err := json.Marshal(payload)
		if err != nil {
			errs = append(errs, err)
		} else if err := n.postJSON(ctx, n.config.WebhookURL, body, ""); err != nil {
			errs = append(errs, fmt.Errorf("Webhook: %w", err))
		}
	}
	if n.config.TelegramBotToken != "" && n.config.TelegramChatID != "" {
		payload := map[string]any{
			"chat_id":                  n.config.TelegramChatID,
			"text":                     text,
			"disable_web_page_preview": true,
		}
		body, err := json.Marshal(payload)
		if err != nil {
			errs = append(errs, err)
		} else {
			url := strings.TrimRight(n.config.TelegramBaseURL, "/") + "/bot" + n.config.TelegramBotToken + "/sendMessage"
			if err := n.postJSON(ctx, url, body, n.config.TelegramBotToken); err != nil {
				errs = append(errs, fmt.Errorf("Telegram: %w", err))
			}
		}
	}
	return errors.Join(errs...)
}

func (n *Notifier) postJSON(ctx context.Context, url string, body []byte, secret string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := n.client.Do(req)
	if err != nil {
		return errors.New(redactNotify(err.Error(), secret))
	}
	defer resp.Body.Close()
	response, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(string(response))
		if len(message) > 160 {
			message = message[:160] + "…"
		}
		if message != "" {
			return errors.New(redactNotify(fmt.Sprintf("HTTP %d %s", resp.StatusCode, message), secret))
		}
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func formatMessage(alerts []Alert) string {
	var builder strings.Builder
	builder.WriteString("[Gemini-Web2API] 告警通知\n")
	for _, alert := range alerts {
		level := map[string]string{"critical": "严重", "warn": "警告", "info": "提示"}[alert.Level]
		if level == "" {
			level = alert.Level
		}
		fmt.Fprintf(&builder, "[%s] %s：%s\n", level, alert.Code, alert.Message)
	}
	builder.WriteString("时间：" + time.Now().Format("2006-01-02 15:04:05"))
	text := builder.String()
	runes := []rune(text)
	if len(runes) > 3800 {
		return string(runes[:3800]) + "…"
	}
	return text
}

func redactNotify(text string, secret string) string {
	if secret != "" {
		text = strings.ReplaceAll(text, secret, "<redacted>")
	}
	runes := []rune(text)
	if len(runes) > 240 {
		return string(runes[:240]) + "…"
	}
	return text
}
