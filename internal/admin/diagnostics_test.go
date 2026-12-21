package admin

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
	"github.com/gin-gonic/gin"
)

func TestRedactDiagnosticMasksSecrets(t *testing.T) {
	input := "upstream failed for alice@example.com Authorization: Bearer abc.def-123 key=sk-secret123456789 api_key=customsecret account=acc-123 cookie=abc=def proxy=http://user:pass@proxy.example:8080"
	got := redactDiagnostic(input)
	for _, leak := range []string{"alice@example.com", "abc.def-123", "sk-secret123456789", "customsecret", "acc-123", "abc=def", "user:pass"} {
		if strings.Contains(got, leak) {
			t.Fatalf("redacted text still contains %q: %s", leak, got)
		}
	}
	if !strings.Contains(got, "<email>") || !strings.Contains(got, "<redacted>") {
		t.Fatalf("expected redaction markers, got %s", got)
	}
}

func TestDiagnosticsReturnsRedactedBundle(t *testing.T) {
	pool := balancer.NewAccountPool(2*time.Minute, 30*time.Minute)
	settings := NewSettings("", config.Load(), nil)
	h := &handler{Deps: Deps{
		Pool: pool, Settings: settings, Version: "test", StartedAt: time.Now(), ListenAddr: "127.0.0.1:8007",
	}}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("GET", "/api/diagnostics", nil)
	h.diagnostics(c)
	if recorder.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", recorder.Code, recorder.Body.String())
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(recorder.Body.Bytes(), &raw); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	for _, key := range []string{"generated_at", "runtime", "service", "pool", "sessions", "config", "alert_rules", "alerts", "recent_failures", "recent_logs", "recent_traces", "redaction"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("missing bundle field %q", key)
		}
	}
	body := recorder.Body.String()
	for _, secret := range []string{"proxy_api_key", "admin_password", "proxy\"", "admin_username"} {
		if strings.Contains(body, secret) {
			t.Fatalf("bundle leaks %q: %s", secret, body)
		}
	}
	var bundle diagnosticBundle
	if err := json.Unmarshal(recorder.Body.Bytes(), &bundle); err != nil {
		t.Fatalf("decode bundle: %v", err)
	}
	if len(bundle.Alerts) == 0 || bundle.Alerts[0].Code != "no_ready_account" {
		t.Fatalf("expected no_ready_account alert on empty pool, got %+v", bundle.Alerts)
	}
	if bundle.Runtime.GoVersion == "" {
		t.Fatal("expected go version in runtime section")
	}
}
