package admin

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/Mag1cFall/Gemini-Web2API/internal/requestdb"
	"github.com/gin-gonic/gin"
)

func TestMountRegistersTraceAndAlertRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	pool := balancer.NewAccountPool(2*time.Minute, 30*time.Minute)
	Mount(router, Deps{
		Pool:     pool,
		Settings: NewSettings("", config.Load(), nil),
		Version:  "test",
	})
	found := map[string]bool{}
	for _, item := range router.Routes() {
		found[item.Method+" "+item.Path] = true
	}
	for _, want := range []string{"GET /api/requests/:id", "GET /api/alerts", "POST /api/alerts/test"} {
		if !found[want] {
			t.Fatalf("missing route %s", want)
		}
	}
}

func TestRequestInfoFromRecordKeepsRouteDiagnostics(t *testing.T) {
	finished := time.Now().UTC().Truncate(time.Millisecond)
	record := requestdb.UsageRecord{
		ID: "req-1", State: logging.StateCompleted, Protocol: "openai", Path: "/v1/chat/completions",
		Model: "gemini-4-hydrogen", Account: "acc-1", Status: 200, Time: finished, DurationMS: 1500,
		InputTokens: 10, ReasoningTokens: 2, ReplyTokens: 30, TotalTokens: 42, ToolCalls: 1,
		SessionMode: "sticky", SessionBasis: "session,tools", SessionWaitMS: 80, SessionWaitTimedOut: true,
		SessionRebuilt: true, SessionRebuildCount: 2, SessionRebuildReason: "history",
		SessionSwitched: true, SessionRetryCount: 1, SessionTrimmedTokens: 20, SessionTempPromoted: true,
		Attempts: []logging.Attempt{{Account: "acc-1", Status: 429, Error: "quota", DurationMS: 100}},
	}
	info := requestInfoFromRecord(record)
	if info.ID != "req-1" || !info.SessionTempPromoted || !info.SessionRebuilt || !info.SessionSwitched {
		t.Fatalf("unexpected trace info: %+v", info)
	}
	if info.SessionMode != "sticky" || info.SessionRetryCount != 1 || info.SessionTrimmedTokens != 20 {
		t.Fatalf("session route fields lost: %+v", info)
	}
	if info.Usage == nil || info.Usage.TotalTokens != 42 || info.Usage.OutputTokens != 32 {
		t.Fatalf("usage conversion wrong: %+v", info.Usage)
	}
	if !info.StartedAt.Equal(finished.Add(-1500 * time.Millisecond)) {
		t.Fatalf("started_at should be derived from finished time, got %v", info.StartedAt)
	}
	if len(info.Attempts) != 1 || info.Attempts[0].Status != 429 {
		t.Fatalf("attempts lost: %+v", info.Attempts)
	}
}

func TestRequestTraceNotFound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &handler{Deps: Deps{}}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Params = gin.Params{{Key: "id", Value: "missing-id"}}
	c.Request = httptest.NewRequest("GET", "/api/requests/missing-id", nil)
	h.requestTrace(c)
	if recorder.Code != 404 {
		t.Fatalf("expected 404, got %d: %s", recorder.Code, recorder.Body.String())
	}
}
