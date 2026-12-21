package alerts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNotifierSendsWebhookAndDeduplicates(t *testing.T) {
	var received atomic.Int32
	var payload struct {
		Text   string  `json:"text"`
		Alerts []Alert `json:"alerts"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode webhook payload: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	notifier := NewNotifier(NotifyConfig{WebhookURL: server.URL, Interval: time.Hour, Repeat: time.Hour})
	if !notifier.Enabled() {
		t.Fatal("expected enabled notifier")
	}
	alert := Alert{Level: "warn", Code: "accounts_cooling", Message: "测试冷却告警"}
	notifier.check(context.Background(), func(context.Context) []Alert { return []Alert{alert} })
	if received.Load() != 1 {
		t.Fatalf("expected first notification, got %d", received.Load())
	}
	if !strings.Contains(payload.Text, "accounts_cooling") || len(payload.Alerts) != 1 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	// 同一告警在重复间隔内不重复推送
	notifier.check(context.Background(), func(context.Context) []Alert { return []Alert{alert} })
	if received.Load() != 1 {
		t.Fatalf("expected deduplicated notification, got %d", received.Load())
	}
	// 级别升级后应立即推送
	alert.Level = "critical"
	notifier.check(context.Background(), func(context.Context) []Alert { return []Alert{alert} })
	if received.Load() != 2 {
		t.Fatalf("expected level-change notification, got %d", received.Load())
	}
}

func TestNotifierTestSendsToWebhook(t *testing.T) {
	var got string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		got = payload.Text
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	notifier := NewNotifier(NotifyConfig{WebhookURL: server.URL})
	if err := notifier.Test(context.Background()); err != nil {
		t.Fatalf("send test notification: %v", err)
	}
	if !strings.Contains(got, "测试通知") {
		t.Fatalf("expected test notification text, got %q", got)
	}
	status := notifier.Status()
	if !status.Enabled || !status.WebhookConfigured || status.Sent != 1 || status.LastSentAt == nil {
		t.Fatalf("unexpected status: %+v", status)
	}
}

func TestNotifierTelegramUsesChatID(t *testing.T) {
	var chatID string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") || !strings.Contains(r.URL.Path, "/bottoken123/") {
			t.Errorf("unexpected telegram path: %s", r.URL.Path)
		}
		var payload struct {
			ChatID string `json:"chat_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		chatID = payload.ChatID
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	notifier := NewNotifier(NotifyConfig{TelegramBotToken: "token123", TelegramChatID: "chat-9", TelegramBaseURL: server.URL})
	if err := notifier.Notify(context.Background(), []Alert{{Level: "info", Code: "x", Message: "测试"}}); err != nil {
		t.Fatalf("notify telegram: %v", err)
	}
	if chatID != "chat-9" {
		t.Fatalf("expected chat id, got %q", chatID)
	}
}
