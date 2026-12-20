package adapter

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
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

func TestThoughtCacheEvictsLeastRecentlyUsed(t *testing.T) {
	cache := newThoughtCache(2, time.Hour)
	cache.put("a", "1")
	cache.put("b", "2")
	if got := cache.get("a"); got != "1" {
		t.Fatalf("读取 a 期望 1，实际 %q", got)
	}
	cache.put("c", "3")
	if got := cache.get("b"); got != "" {
		t.Fatalf("最近最少使用的 b 应被淘汰，实际 %q", got)
	}
	if got := cache.get("a"); got != "1" {
		t.Fatalf("读取 a 期望 1，实际 %q", got)
	}
	cache.put("a", "new")
	if got := cache.get("a"); got != "new" {
		t.Fatalf("覆盖 a 期望 new，实际 %q", got)
	}

	expired := newThoughtCache(4, time.Millisecond)
	expired.put("x", "y")
	time.Sleep(3 * time.Millisecond)
	if got := expired.get("x"); got != "" {
		t.Fatalf("过期条目应返回空，实际 %q", got)
	}
}

func TestRememberThoughtLookupByCallID(t *testing.T) {
	thoughts.clear()
	defer thoughts.clear()
	acc := NewEventAccumulator()
	acc.Candidates[0] = &CandidateOutput{Text: "答案", Thought: " 旧思考 "}
	rememberThought(generationResult{ResponseID: "resp_1700000", Accumulator: acc})

	if got := thoughtByCallID("call_resp_1700000_1"); got != "旧思考" {
		t.Fatalf("按调用 ID 取回同轮思考期望 旧思考，实际 %q", got)
	}
	if got := thoughtByCallID("call_resp_1700000_12"); got != "旧思考" {
		t.Fatalf("多位序号应能反推响应 ID，实际 %q", got)
	}
	if got := thoughtByCallID("call_other_1"); got != "" {
		t.Fatalf("未登记的响应不应命中，实际 %q", got)
	}
	if got := thoughtByCallID(""); got != "" {
		t.Fatalf("空调用 ID 应返回空，实际 %q", got)
	}
	thoughts.put("call:call_direct_1", "直接登记")
	if got := thoughtByCallID("call_direct_1"); got != "直接登记" {
		t.Fatalf("按调用 ID 直接登记应命中，实际 %q", got)
	}
	if id, ok := responseIDFromCallID("call_resp_1_2"); !ok || id != "resp_1" {
		t.Fatalf("反推响应 ID 期望 resp_1，实际 %q %v", id, ok)
	}
	if _, ok := responseIDFromCallID("call_resp_1_x"); ok {
		t.Fatalf("非数字序号不应反推成功")
	}
	if _, ok := responseIDFromCallID("chatcmpl_1"); ok {
		t.Fatalf("非 call_ 前缀不应反推成功")
	}
}

func TestRebuildThoughtBlockTruncates(t *testing.T) {
	if got := rebuildThoughtBlock("   "); got != "" {
		t.Fatalf("空白思考应返回空，实际 %q", got)
	}
	long := strings.Repeat("思", thoughtRebuildRunes+10)
	got := rebuildThoughtBlock(long)
	if !strings.HasPrefix(got, "<thought>\n") || !strings.HasSuffix(got, "\n</thought>") {
		t.Fatalf("思考块包裹格式不对：%q", got)
	}
	if strings.Contains(got, strings.Repeat("思", thoughtRebuildRunes+1)) {
		t.Fatalf("超长思考应截断到 %d 字", thoughtRebuildRunes)
	}
	if !strings.Contains(got, "…") {
		t.Fatalf("截断后应有省略号")
	}
}

func TestRebuildThoughtsForTurnPrefersInlineThenCache(t *testing.T) {
	thoughts.clear()
	defer thoughts.clear()
	acc := NewEventAccumulator()
	acc.Candidates[0] = &CandidateOutput{Thought: "缓存思考"}
	rememberThought(generationResult{ResponseID: "resp_9", Accumulator: acc})

	if got := rebuildThoughtsForTurn("请求里的思考", []string{"call_resp_9_1"}); got != "<thought>\n请求里的思考\n</thought>" {
		t.Fatalf("应优先用请求回传的思考，实际 %q", got)
	}
	if got := rebuildThoughtsForTurn("", []string{"", "call_resp_9_1"}); got != "<thought>\n缓存思考\n</thought>" {
		t.Fatalf("应按调用 ID 从缓存取回同轮思考，实际 %q", got)
	}
	if got := rebuildThoughtsForTurn("", []string{"call_unknown_1"}); got != "" {
		t.Fatalf("未命中时应返回空，实际 %q", got)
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
	// 直接登记内存状态，避免测试环境未配置账本库时触发落盘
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

	// 历史里同时有新旧调用 ID 时应取最新一轮的会话键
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

func TestBuildOpenAIChatPromptInjectsThoughtOnRebuild(t *testing.T) {
	thoughts.clear()
	defer thoughts.clear()
	acc := NewEventAccumulator()
	acc.Candidates[0] = &CandidateOutput{Thought: "旧思考"}
	rememberThought(generationResult{ResponseID: "resp_777", Accumulator: acc})

	request := ChatRequest{Messages: []ChatMessage{
		{Role: "user", Content: json.RawMessage(`"第一轮"`)},
		{Role: "assistant", ToolCalls: []OpenAIToolCall{{ID: "call_resp_777_1", Type: "function", Function: OpenAIFunction{Name: "lookup", Arguments: `{"q":"x"}`}}}},
		{Role: "tool", ToolCallID: "call_resp_777_1", Content: json.RawMessage(`"结果"`)},
		{Role: "user", Content: json.RawMessage(`"继续"`)},
	}}
	c := newTestGinContext()
	prompt, _, err := buildOpenAIChatPrompt(c, nil, request, false, ToolBridge{})
	if err != nil {
		t.Fatalf("构建重建提示词失败：%v", err)
	}
	if !strings.Contains(prompt, "<thought>\n旧思考\n</thought>") {
		t.Fatalf("换号重建应把同轮思考降级拼入助手转录块：%s", prompt)
	}
	continuation, _, err := buildOpenAIChatPrompt(c, nil, request, true, ToolBridge{})
	if err != nil {
		t.Fatalf("构建续接提示词失败：%v", err)
	}
	if strings.Contains(continuation, "<thought>") || strings.Contains(continuation, "第一轮") {
		t.Fatalf("同号续接不应带入思考且只发增量：%q", continuation)
	}
}

func TestBuildOpenAIChatPromptLimitsThoughtTurns(t *testing.T) {
	c := newTestGinContext()
	messages := []ChatMessage{{Role: "user", Content: json.RawMessage(`"开始"`)}}
	for i := 0; i < 4; i++ {
		messages = append(messages,
			ChatMessage{Role: "assistant", Content: json.RawMessage(`"回复` + strconv.Itoa(i) + `"`), ReasoningContent: "思考" + strconv.Itoa(i)},
			ChatMessage{Role: "user", Content: json.RawMessage(`"继续` + strconv.Itoa(i) + `"`)},
		)
	}
	prompt, _, err := buildOpenAIChatPrompt(c, nil, ChatRequest{Messages: messages}, false, ToolBridge{})
	if err != nil {
		t.Fatalf("构建提示词失败：%v", err)
	}
	if strings.Contains(prompt, "思考0") {
		t.Fatalf("超过最近 %d 轮的思考不应带入", thoughtRebuildTurns)
	}
	for _, want := range []string{"思考1", "思考2", "思考3"} {
		if !strings.Contains(prompt, "<thought>\n"+want+"\n</thought>") {
			t.Fatalf("最近几轮的思考 %s 应被带入：%s", want, prompt)
		}
	}
}

func TestBuildClaudePromptInjectsThinkingOnRebuild(t *testing.T) {
	c := newTestGinContext()
	request := claude.ClaudeRequest{Messages: []claude.Message{
		{Role: "user", Content: json.RawMessage(`"第一轮"`)},
		{Role: "assistant", Content: json.RawMessage(`[{"type":"thinking","thinking":"C思考","signature":"sig"},{"type":"text","text":"答案"}]`)},
		{Role: "user", Content: json.RawMessage(`"继续"`)},
	}}
	prompt, _, err := buildClaudePrompt(c, nil, request, false, ToolBridge{})
	if err != nil {
		t.Fatalf("构建 Claude 重建提示词失败：%v", err)
	}
	if !strings.Contains(prompt, "<thought>\nC思考\n</thought>") {
		t.Fatalf("换号重建应带入 Claude 历史思考：%s", prompt)
	}
	continuation, _, err := buildClaudePrompt(c, nil, request, true, ToolBridge{})
	if err != nil {
		t.Fatalf("构建 Claude 续接提示词失败：%v", err)
	}
	if strings.Contains(continuation, "<thought>") {
		t.Fatalf("同号续接不应带入思考：%s", continuation)
	}
}

func TestBuildGeminiPromptInjectsThoughtOnRebuild(t *testing.T) {
	c := newTestGinContext()
	request := GeminiGenerateContentRequest{Contents: []GeminiContent{
		{Role: "user", Parts: []GeminiPart{{Text: "第一轮"}}},
		{Role: "model", Parts: []GeminiPart{{Text: "G思考", Thought: true}, {Text: "答案"}}},
		{Role: "user", Parts: []GeminiPart{{Text: "继续"}}},
	}}
	prompt, _, err := buildGeminiPrompt(c, nil, request, false, ToolBridge{})
	if err != nil {
		t.Fatalf("构建 Gemini 重建提示词失败：%v", err)
	}
	if !strings.Contains(prompt, "<thought>\nG思考\n</thought>") {
		t.Fatalf("换号重建应带入 Gemini 历史思考：%s", prompt)
	}
	continuation, _, err := buildGeminiPrompt(c, nil, request, true, ToolBridge{})
	if err != nil {
		t.Fatalf("构建 Gemini 续接提示词失败：%v", err)
	}
	if strings.Contains(continuation, "<thought>") || strings.TrimSpace(continuation) != "继续" {
		t.Fatalf("同号续接不应带入思考且只发增量：%q", continuation)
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
	if requestHasFullHistory(ctx) || sessionRebuildAllowed(ctx) || requestAccountAffinity(ctx) != "" {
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

func TestStripLeadingThoughtEcho(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		pending bool
	}{
		{"正常正文", "你好", "你好", false},
		{"普通正文保留前导空白", "  你好", "  你好", false},
		{"单个回显块", "<thought>旧思考</thought>\n\n你好", "你好", false},
		{"连续回显块", "<thought>a</thought><thought>b</thought>你好", "你好", false},
		{"回显块后仅空白", "<thought>a</thought>\n\n", "", true},
		{"部分开头", "<thou", "", true},
		{"未闭合", "<thought>未闭合", "", true},
		{"仅空白", "   ", "", true},
		{"其他尖括号标签", "<thinking>x</thinking>你好", "<thinking>x</thinking>你好", false},
		{"块前空白一并去掉", "  <thought>x</thought>\n你好", "你好", false},
	}
	for _, tc := range cases {
		got, pending := stripLeadingThoughtEcho(tc.in)
		if got != tc.want || pending != tc.pending {
			t.Fatalf("%s: 输入 %q 期望 (%q,%v)，实际 (%q,%v)", tc.name, tc.in, tc.want, tc.pending, got, pending)
		}
	}
}

func TestThoughtEchoFilterStreamsChunks(t *testing.T) {
	acc := NewEventAccumulator()
	var filter thoughtEchoFilter
	var forwarded []gemini.Event
	feed := func(delta string) {
		event := gemini.Event{Kind: gemini.EventText, Operation: gemini.SnapshotAppend, Delta: delta}
		if err := acc.Apply(event); err != nil {
			t.Fatalf("应用事件失败：%v", err)
		}
		if out, ok := filter.apply(acc.candidate(0), event); ok {
			forwarded = append(forwarded, out)
		}
	}
	for _, chunk := range []string{"<thought>", "内部", "思考", "</thought>", "\n\n", "你", "好"} {
		feed(chunk)
	}
	if got := acc.Primary().Text; got != "你好" {
		t.Fatalf("过滤后正文期望 你好，实际 %q", got)
	}
	if len(forwarded) != 2 || forwarded[0].Delta != "你" || forwarded[1].Delta != "好" {
		t.Fatalf("过滤后只应转发剥离回显后的增量，实际 %#v", forwarded)
	}
	for _, event := range forwarded {
		if strings.Contains(event.Delta, "<thought>") || strings.Contains(event.Delta, "内部") {
			t.Fatalf("回显内容不应被转发：%#v", event)
		}
	}
	filter.finish(acc.candidate(0))
	if got := acc.Primary().Text; got != "你好" {
		t.Fatalf("收尾不应改变正常正文，实际 %q", got)
	}
}

func TestThoughtEchoFilterDropsUnclosedBlockAtEnd(t *testing.T) {
	acc := NewEventAccumulator()
	var filter thoughtEchoFilter
	event := gemini.Event{Kind: gemini.EventText, Operation: gemini.SnapshotAppend, Delta: "<thought>未闭合的回显"}
	if err := acc.Apply(event); err != nil {
		t.Fatalf("应用事件失败：%v", err)
	}
	if _, ok := filter.apply(acc.candidate(0), event); ok {
		t.Fatalf("未闭合回显不应被转发")
	}
	filter.finish(acc.candidate(0))
	if got := acc.Primary().Text; got != "" {
		t.Fatalf("收尾应丢弃未闭合回显，实际 %q", got)
	}
}

func TestThoughtEchoFilterKeepsNormalText(t *testing.T) {
	acc := NewEventAccumulator()
	var filter thoughtEchoFilter
	event := gemini.Event{Kind: gemini.EventText, Operation: gemini.SnapshotAppend, Delta: "正常回答"}
	if err := acc.Apply(event); err != nil {
		t.Fatalf("应用事件失败：%v", err)
	}
	out, ok := filter.apply(acc.candidate(0), event)
	if !ok || out.Delta != "正常回答" {
		t.Fatalf("普通回答应原样转发，实际 %#v ok=%v", out, ok)
	}
	if got := acc.Primary().Text; got != "正常回答" {
		t.Fatalf("普通回答不应被改动，实际 %q", got)
	}
}

func TestThoughtEchoGuard(t *testing.T) {
	if got := withThoughtEchoGuard("协议", false); got != "协议" {
		t.Fatalf("未注入思考时不应追加约束，实际 %q", got)
	}
	got := withThoughtEchoGuard("协议", true)
	if !strings.Contains(got, thoughtEchoGuard) || !strings.HasPrefix(got, "协议") {
		t.Fatalf("注入思考后应追加不复述约束：%q", got)
	}
	if !strings.Contains(withThoughtEchoGuard("", true), thoughtEchoGuard) {
		t.Fatalf("空后缀也应追加约束")
	}
}

func TestPromptBuildersAppendThoughtEchoGuard(t *testing.T) {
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
	if !strings.Contains(openaiPrompt, thoughtEchoGuard) {
		t.Fatalf("OpenAI 重建提示词应追加不复述约束：%s", openaiPrompt)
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
	if !strings.Contains(claudePrompt, thoughtEchoGuard) {
		t.Fatalf("Claude 重建提示词应追加不复述约束：%s", claudePrompt)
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
	if !strings.Contains(geminiPrompt, thoughtEchoGuard) {
		t.Fatalf("Gemini 重建提示词应追加不复述约束：%s", geminiPrompt)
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
