package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/claude"
	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
	"github.com/gin-gonic/gin"
)

func newTestGinContext() *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	return c
}

func TestAutoStickySessionClassification(t *testing.T) {
	cases := []struct {
		name             string
		sessionKey       string
		fullHistory      bool
		hasTools         bool
		explicitThinking bool
		want             bool
	}{
		{"单轮无状态 API", "", false, false, false, false},
		{"显式会话", "conv_1", false, false, false, true},
		{"多轮历史", "", true, false, false, true},
		{"带工具", "", false, true, false, true},
		{"显式思考", "", false, false, true, true},
	}
	for _, tc := range cases {
		if got := autoStickySession(tc.sessionKey, tc.fullHistory, tc.hasTools, tc.explicitThinking); got != tc.want {
			t.Fatalf("%s: 期望 %v，实际 %v", tc.name, tc.want, got)
		}
	}
}

func TestHistoryKeysIgnoreDynamicPseudoHeaders(t *testing.T) {
	reply := historyTurn{Role: "assistant"}
	base := []historyTurn{{Role: "system", Text: "规则\nx-anthropic-billing-header: abc\ncc_version: 1.0.0\ncch=deadbeef;cc_entrypoint=cli\n真实指令"}}
	dynamic := []historyTurn{{Role: "system", Text: "规则\nx-anthropic-billing-header: xyz\ncc_version: 2.0.0\ncch=1234;cc_entrypoint=sdk\n真实指令"}}
	first := historyKeys("", ToolBridge{}, base, reply)[0]
	second := historyKeys("", ToolBridge{}, dynamic, reply)[0]
	if first != second {
		t.Fatalf("动态伪头不应改变历史会话键：%s != %s", first, second)
	}
	if got := historyKeys("x-anthropic-billing-header: abc", ToolBridge{}, base, reply)[0]; got != first {
		t.Fatalf("system 参数里的动态伪头同样不应改变会话键")
	}
	changed := []historyTurn{{Role: "system", Text: "规则\nx-anthropic-billing-header: abc\ncc_version: 1.0.0\ncch=deadbeef;cc_entrypoint=cli\n真实指令改"}}
	if historyKeys("", ToolBridge{}, changed, reply)[0] == first {
		t.Fatalf("真实指令变化时应得到不同的会话键")
	}
}

func TestToolSessionKeyMapsCallToConversation(t *testing.T) {
	clearToolSessions()
	defer clearToolSessions()
	conversations.mu.Lock()
	conversations.states["sess_a"] = conversationEntry{snapshot: gemini.NewConversationState().Snapshot(), accountID: "acct_a", expiresAt: time.Now().Add(time.Minute)}
	conversations.mu.Unlock()
	defer conversations.drop("sess_a")
	rememberToolSessions([]ToolCall{{ID: "call_resp_1_1"}, {ID: "call_resp_1_2"}}, []string{"sess_a", "sess_b"})
	if got := toolSessionKey([]string{"call_unknown_1", "call_resp_1_2"}); got != "sess_a" {
		t.Fatalf("工具调用 ID 应定位到已登记会话键 sess_a，实际 %q", got)
	}
	if got := toolSessionKey([]string{"call_unknown_1"}); got != "" {
		t.Fatalf("未知调用 ID 应返回空，实际 %q", got)
	}
	if got := toolSessionKey(nil); got != "" {
		t.Fatalf("空调用列表应返回空，实际 %q", got)
	}

	rememberToolSessions([]ToolCall{{ID: "call_resp_2_1"}}, []string{"sess_new"})
	conversations.mu.Lock()
	conversations.states["sess_new"] = conversationEntry{snapshot: gemini.NewConversationState().Snapshot(), accountID: "acct_a", expiresAt: time.Now().Add(time.Minute)}
	conversations.mu.Unlock()
	defer conversations.drop("sess_new")
	if got := toolSessionKey([]string{"call_resp_1_1", "call_resp_2_1"}); got != "sess_new" {
		t.Fatalf("应优先最新一轮的调用 ID，实际 %q", got)
	}
}

func TestClaudeSessionKeyFromMetadata(t *testing.T) {
	cases := map[string]string{
		`{"user_id":"user_abc_account_def__session_11111111-2222-3333-4444-555555555555"}`: "claude_session_11111111-2222-3333-4444-555555555555",
		`{"user_id":"user_abc_account_def"}`:                                               "",
		`{"user_id":"user_abc_account_def__session_"}`:                                     "",
		`{}`:       "",
		`not-json`: "",
	}
	for raw, want := range cases {
		if got := claudeSessionKey(json.RawMessage(raw)); got != want {
			t.Fatalf("metadata %s: 期望 %q，实际 %q", raw, want, got)
		}
	}
}

func TestRebuildPromptsExcludeHistoricalThinking(t *testing.T) {
	c := newTestGinContext()
	chat := ChatRequest{Messages: []ChatMessage{
		{Role: "user", Content: json.RawMessage(`"第一轮"`)},
		{Role: "assistant", Content: json.RawMessage(`"回复"`), ReasoningContent: "O思考"},
		{Role: "user", Content: json.RawMessage(`"继续"`)},
	}}
	openaiPrompt, _, err := buildOpenAIChatPrompt(c, nil, chat, false, ToolBridge{})
	if err != nil {
		t.Fatalf("构建 OpenAI 重建提示词失败：%v", err)
	}
	if strings.Contains(openaiPrompt, "O思考") || strings.Contains(openaiPrompt, "<thought>") {
		t.Fatalf("OpenAI 重建不应带入历史思考：%s", openaiPrompt)
	}
	if !strings.Contains(openaiPrompt, "回复") || !strings.Contains(openaiPrompt, "继续") {
		t.Fatalf("OpenAI 重建应保留可见历史：%s", openaiPrompt)
	}
	claudeRequest := claude.ClaudeRequest{Messages: []claude.Message{
		{Role: "user", Content: json.RawMessage(`"第一轮"`)},
		{Role: "assistant", Content: json.RawMessage(`[{"type":"thinking","thinking":"C思考","signature":"sig"},{"type":"text","text":"答案"}]`)},
		{Role: "user", Content: json.RawMessage(`"继续"`)},
	}}
	claudePrompt, _, err := buildClaudePrompt(c, nil, claudeRequest, false, ToolBridge{})
	if err != nil {
		t.Fatalf("构建 Claude 重建提示词失败：%v", err)
	}
	if strings.Contains(claudePrompt, "C思考") || strings.Contains(claudePrompt, "<thought>") {
		t.Fatalf("Claude 重建不应带入历史思考：%s", claudePrompt)
	}
	if !strings.Contains(claudePrompt, "答案") || !strings.Contains(claudePrompt, "继续") {
		t.Fatalf("Claude 重建应保留可见历史：%s", claudePrompt)
	}
	geminiRequest := GeminiGenerateContentRequest{Contents: []GeminiContent{
		{Role: "user", Parts: []GeminiPart{{Text: "第一轮"}}},
		{Role: "model", Parts: []GeminiPart{{Text: "G思考", Thought: true}, {Text: "答案"}}},
		{Role: "user", Parts: []GeminiPart{{Text: "继续"}}},
	}}
	geminiPrompt, _, err := buildGeminiPrompt(c, nil, geminiRequest, false, ToolBridge{})
	if err != nil {
		t.Fatalf("构建 Gemini 重建提示词失败：%v", err)
	}
	if strings.Contains(geminiPrompt, "G思考") || strings.Contains(geminiPrompt, "<thought>") {
		t.Fatalf("Gemini 重建不应带入历史思考：%s", geminiPrompt)
	}
	if !strings.Contains(geminiPrompt, "答案") || !strings.Contains(geminiPrompt, "继续") {
		t.Fatalf("Gemini 重建应保留可见历史：%s", geminiPrompt)
	}
}

func TestGeminiResponseSignaturePlacement(t *testing.T) {
	acc := NewEventAccumulator()
	acc.Candidates[0] = &CandidateOutput{Text: "正文", Thought: "思考"}
	acc.Usage = &gemini.Usage{PromptTokens: 1, CompletionTokens: 1}
	result := generationResult{ResponseID: "resp_sig", Accumulator: acc}

	withThoughts, err := buildGeminiResponse(result, ToolBridge{}, true)
	if err != nil {
		t.Fatalf("构建 Gemini 响应失败：%v", err)
	}
	parts := withThoughts["candidates"].([]gin.H)[0]["content"].(gin.H)["parts"].([]gin.H)
	if len(parts) != 2 {
		t.Fatalf("应包含思考与正文两个部件，实际 %d", len(parts))
	}
	if parts[0]["thought"] != true || parts[0]["thoughtSignature"] == nil {
		t.Fatalf("无工具调用时签名应挂在思考部件上：%#v", parts)
	}
	if parts[1]["thoughtSignature"] != nil {
		t.Fatalf("正文部件不应挂签名：%#v", parts[1])
	}

	withoutThoughts, err := buildGeminiResponse(result, ToolBridge{}, false)
	if err != nil {
		t.Fatalf("构建 Gemini 响应失败：%v", err)
	}
	plain := withoutThoughts["candidates"].([]gin.H)[0]["content"].(gin.H)["parts"].([]gin.H)
	if len(plain) != 1 || plain[0]["thoughtSignature"] == nil {
		t.Fatalf("没有思考部件时签名应回退到最后一个正文部件：%#v", plain)
	}
}

func TestFullHistoryAndRebuildContext(t *testing.T) {
	ctx := context.Background()
	if requestHasFullHistory(ctx) || sessionRebuildAllowed(ctx) || requestAccountAffinity(ctx) != "" || requestIsStickySession(ctx) || requestStickyAffinity(ctx) {
		t.Fatalf("默认上下文不应带标记")
	}
	if requestHasFullHistory(withFullHistory(ctx, false)) {
		t.Fatalf("非完整历史不应设置标记")
	}
	ctx = withFullHistory(ctx, true)
	if !requestHasFullHistory(ctx) {
		t.Fatalf("完整历史标记应生效")
	}
	ctx = withSessionRebuild(ctx, true)
	if !sessionRebuildAllowed(ctx) {
		t.Fatalf("换号重建标记应生效")
	}
	ctx = withAccountAffinity(ctx, "claude_session_abc")
	if got := requestAccountAffinity(ctx); got != "claude_session_abc" {
		t.Fatalf("账号亲和键应生效，实际 %q", got)
	}
	ctx = withStickySession(ctx, true)
	if !requestIsStickySession(ctx) {
		t.Fatalf("粘性会话标记应生效")
	}
	ctx = withStickyAffinity(ctx)
	if !requestStickyAffinity(ctx) {
		t.Fatalf("强亲和标记应生效")
	}
}

func TestHistoryFullDetectionRequiresUserAndAssistant(t *testing.T) {
	if chatMessagesHaveFullHistory([]ChatMessage{{Role: "system", Content: json.RawMessage(`"s"`)}, {Role: "user", Content: json.RawMessage(`"问题"`)}}) {
		t.Fatalf("只有 system+user 不应视为完整历史")
	}
	if chatMessagesHaveFullHistory([]ChatMessage{{Role: "tool", ToolCallID: "call_1", Content: json.RawMessage(`"结果"`)}}) {
		t.Fatalf("只有工具结果不应视为完整历史")
	}
	if !chatMessagesHaveFullHistory([]ChatMessage{
		{Role: "system", Content: json.RawMessage(`"s"`)},
		{Role: "user", Content: json.RawMessage(`"问题"`)},
		{Role: "assistant", ToolCalls: []OpenAIToolCall{{ID: "call_1"}}},
		{Role: "tool", ToolCallID: "call_1", Content: json.RawMessage(`"结果"`)},
		{Role: "user", Content: json.RawMessage(`"继续"`)},
	}) {
		t.Fatalf("带 user、assistant 与工具结果的历史应视为完整历史")
	}
	if claudeMessagesHaveFullHistory([]claude.Message{{Role: "user", Content: json.RawMessage(`"问题"`)}}) {
		t.Fatalf("Claude 只有 user 不应视为完整历史")
	}
	if !claudeMessagesHaveFullHistory([]claude.Message{{Role: "user", Content: json.RawMessage(`"问题"`)}, {Role: "assistant", Content: json.RawMessage(`"答案"`)}, {Role: "user", Content: json.RawMessage(`"继续"`)}}) {
		t.Fatalf("Claude 带 assistant 的历史应视为完整历史")
	}
	if geminiContentsHaveFullHistory([]GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "问题"}}}}) {
		t.Fatalf("Gemini 只有 user 不应视为完整历史")
	}
	if !geminiContentsHaveFullHistory([]GeminiContent{{Role: "user", Parts: []GeminiPart{{Text: "问题"}}}, {Role: "model", Parts: []GeminiPart{{Text: "答案"}}}, {Role: "user", Parts: []GeminiPart{{Text: "继续"}}}}) {
		t.Fatalf("Gemini 带 model 的历史应视为完整历史")
	}
	if responsesInputHasFullHistory(json.RawMessage(`"你好"`), nil) {
		t.Fatalf("字符串输入不应视为完整历史")
	}
	outputs := json.RawMessage(`[{"type":"function_call_output","call_id":"call_1","output":"ok"},{"type":"function_call_output","call_id":"call_2","output":"ok"}]`)
	if responsesInputHasFullHistory(outputs, nil) {
		t.Fatalf("只回传工具结果不应视为完整历史")
	}
	fullInput := json.RawMessage(`[{"type":"message","role":"user","content":"问题"},{"type":"message","role":"assistant","content":"答案"},{"type":"message","role":"user","content":"继续"}]`)
	if !responsesInputHasFullHistory(fullInput, nil) {
		t.Fatalf("带 assistant 的 Responses 输入应视为完整历史")
	}
}

func TestRememberRequestToolSessionsRefreshesToNewKey(t *testing.T) {
	clearToolSessions()
	defer clearToolSessions()
	conversations.mu.Lock()
	conversations.states["sess_old"] = conversationEntry{snapshot: gemini.NewConversationState().Snapshot(), accountID: "acct_a", expiresAt: time.Now().Add(time.Minute)}
	conversations.states["sess_new"] = conversationEntry{snapshot: gemini.NewConversationState().Snapshot(), accountID: "acct_b", expiresAt: time.Now().Add(time.Minute)}
	conversations.mu.Unlock()
	defer conversations.drop("sess_old")
	defer conversations.drop("sess_new")

	rememberToolSessions([]ToolCall{{ID: "call_resp_old_1"}}, []string{"sess_old"})
	if got := toolSessionKey([]string{"call_resp_old_1"}); got != "sess_old" {
		t.Fatalf("初始映射应指向旧键，实际 %q", got)
	}
	ctx := withToolCallIDs(context.Background(), []string{"call_resp_old_1"})
	rememberRequestToolSessions(ctx, []string{"sess_new"})
	if got := toolSessionKey([]string{"call_resp_old_1"}); got != "sess_new" {
		t.Fatalf("重建后旧调用 ID 应刷新指向新键，实际 %q", got)
	}
}

func TestTailKeySurvivesPrefixChangeAndLocksAccount(t *testing.T) {
	user := historyTurn{Role: "user", Text: "最近的问题"}
	assistant := historyTurn{Role: "assistant", Text: "最近的回答"}
	key := tailHistoryKey(user, assistant)
	if !strings.HasPrefix(key, tailKeyPrefix) {
		t.Fatalf("尾部指纹键前缀不对：%q", key)
	}
	fullA := historyKeys("系统 A", ToolBridge{}, []historyTurn{user}, assistant)[0]
	fullB := historyKeys("系统 B", ToolBridge{}, []historyTurn{user}, assistant)[0]
	if fullA == fullB {
		t.Fatalf("系统指令变化应使完整前缀键失配")
	}
	if key != tailHistoryKey(user, assistant) {
		t.Fatalf("尾部指纹不应受系统指令影响")
	}
	conversations.mu.Lock()
	conversations.states[key] = conversationEntry{snapshot: gemini.NewConversationState().Snapshot(), accountID: "acct_tail", expiresAt: time.Now().Add(time.Minute)}
	conversations.mu.Unlock()
	defer conversations.drop(key)
	turns := []historyTurn{{Role: "system", Text: "系统 B"}, user, assistant, {Role: "user", Text: "继续"}}
	if got := requestTailKey(turns); got != key {
		t.Fatalf("完整前缀失配但最近问答未变时应定位到尾部指纹键，期望 %q，实际 %q", key, got)
	}
	if got := requestTailKey([]historyTurn{{Role: "user", Text: "全新问题"}}); got != "" {
		t.Fatalf("没有已登记问答时不应命中，实际 %q", got)
	}
}

func TestLimitRebuildTurnsDropsOldHistory(t *testing.T) {
	turns := []transcriptTurn{
		{Role: "system", Text: "系统规则"},
		{Role: "user", Text: "很早的问题"},
		{Role: "assistant", Text: "很早的回答" + strings.Repeat("旧", 4000)},
		{Role: "user", Text: "最近的问题"},
		{Role: "assistant", Text: "最近的回答"},
		{Role: "user", Text: "当前问题"},
	}
	got := limitRebuildTurns(slices.Clone(turns), "", 250)
	if len(got) == 0 || got[len(got)-1].Text != "当前问题" {
		t.Fatalf("裁剪不应删除当前用户问题：%#v", got)
	}
	for _, turn := range got {
		if strings.Contains(turn.Text, "很早的问题") || strings.Contains(turn.Text, "很早的回答") {
			t.Fatalf("超预算时应优先整轮丢弃最旧历史：%s", turn.Text)
		}
	}
	if got := limitRebuildTurns(nil, "", 250); got != nil {
		t.Fatalf("空历史应保持为空")
	}
	if got := limitRebuildTurns(slices.Clone(turns), "", 0); len(got) != len(turns) {
		t.Fatalf("预算为 0 时不应裁剪")
	}
}

func TestWaitJitterAndTemporaryPromotion(t *testing.T) {
	previousJitter := stickyJitterEnabled()
	defer SetStickyJitter(previousJitter)
	const cid = "cid_jitter_test"
	const tempCID = "cid_temp_promote_test"
	defer func() {
		conversations.mu.Lock()
		delete(conversations.lastRequests, cid)
		conversations.mu.Unlock()
		conversations.retainTemporary(tempCID)
	}()

	SetStickyJitter(false)
	conversations.mu.Lock()
	conversations.lastRequests[cid] = time.Now()
	conversations.mu.Unlock()
	if err := conversations.waitJitter(context.Background(), cid); err != nil {
		t.Fatalf("关闭抖动时不应等待：%v", err)
	}

	SetStickyJitter(true)
	// 很久之前已有请求时无需等待
	conversations.mu.Lock()
	conversations.lastRequests[cid] = time.Now().Add(-time.Hour)
	conversations.mu.Unlock()
	if err := conversations.waitJitter(context.Background(), cid); err != nil {
		t.Fatalf("超过窗口时不应等待：%v", err)
	}
	// 刚结束的请求在取消后的等待应快速返回上下文取消
	conversations.mu.Lock()
	conversations.lastRequests[cid] = time.Now()
	conversations.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := conversations.waitJitter(ctx, cid); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("短取消窗口内抖动应返回 DeadlineExceeded，实际 %v", err)
	}

	snapshot := gemini.ConversationSnapshot{CID: tempCID}
	conversations.markTemporary(snapshot, "acct_temp")
	if !conversations.isTemporary(tempCID) {
		t.Fatalf("临时会话登记失败")
	}
	conversations.retainTemporary(tempCID)
	if conversations.isTemporary(tempCID) {
		t.Fatalf("已被续接的临时会话应转为正式会话")
	}
}
