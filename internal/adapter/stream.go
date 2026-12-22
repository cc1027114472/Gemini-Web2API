package adapter

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/config"
	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/Mag1cFall/Gemini-Web2API/internal/tokencount"
)

// generationMedia 是请求对生成媒体的要求
type generationMedia struct {
	// requireImage 表示请求必须返回生成图片
	requireImage bool
	// aspectRatio 为生成媒体的宽高比
	aspectRatio string
	// imageCount 为 Create image 一次生成的张数
	imageCount int
}

type generationResult struct {
	Accumulator    *EventAccumulator
	Client         *gemini.Client
	ConversationID string
	ResponseID     string
	Model          string
	ProviderModel  string
	// StopSequence 是截断正文的停止序列
	StopSequence string
	// Truncated 表示输出达到请求的输出上限后被截断
	Truncated bool
	// FirstEventTokens 是首个上游内容分块已包含的输出 token 数，用于扣除首块后计算平均速度
	FirstEventTokens int
}

type adapterEmitError struct{ err error }

func (e adapterEmitError) Error() string { return e.err.Error() }
func (e adapterEmitError) Unwrap() error { return e.err }

type accountContextError struct {
	err *gemini.ProtocolError
	// tokens 是新会话尝试需要的输入 token 数，续接已有会话时为 0
	tokens int
}

func (e *accountContextError) Error() string { return e.err.Error() }
func (e *accountContextError) Unwrap() error { return e.err }

// outputMismatchError 是回答不符合请求要求的输出形式时的可重试错误，validation 表示结构化输出没有通过解析或校验，correction 表示回答声称工具不可用、重新生成时附带纠正说明
type outputMismatchError struct {
	err        *gemini.ProtocolError
	validation bool
	correction bool
}

// correctableKey 是请求上下文中报告本次回答能否作废并带纠正说明重新生成的函数
type correctableKey struct{}

// toolOpeningHoldBytes 是带工具的回答开头扣住正文的字节数，期间没有出现声称或拒答的谓语才开始实时输出
const toolOpeningHoldBytes = 600

func (e *outputMismatchError) Error() string { return e.err.Error() }
func (e *outputMismatchError) Unwrap() error { return e.err }

// errSnapshotDiverged 是上游改写了已发给客户端的内容且找不到继续输出的位置时的错误
var errSnapshotDiverged = &gemini.ProtocolError{HTTPStatus: 502, Message: "Gemini Web 改写了已发出的内容"}

type streamProjection struct {
	bridge        ToolBridge
	bufferText    bool
	bufferThought bool
	// gateCalls 表示正文扣到结束时仍实时输出调用块之前的部分
	gateCalls bool
	// heldText 是已到达但可能属于调用块开头的正文尾部
	heldText string
	// holdOpening 表示正文开头仍扣住，用于在发出前识别声称工具不可用的回答
	holdOpening bool
	// quotaClaim 表示扣住的开头已出现额度声称，之后扣到回答结束
	quotaClaim     bool
	includeThought bool
	// sentText 是已发出的正文
	sentText strings.Builder
	// sentThought 是已发出的思考
	sentThought strings.Builder
	// textRunes 是已发出的正文在当前正文快照中的 rune 位置
	textRunes int
	// textRewritten 表示上游改写过已发出的正文
	textRewritten bool
	visibleOutput bool
}

func newStreamProjection(bridge ToolBridge, includeThought bool) *streamProjection {
	disallowHostedTools := bridge.disallowsHostedTools()
	holdAll := len(bridge.JSONSchema) > 0 || len(bridge.Enum) > 0 || bridge.WebSearch || bridge.RequireImageGeneration || bridge.RequireCodeExecution || bridge.RequireHostedTool || disallowHostedTools || fakeStream.Load()
	return &streamProjection{
		bridge:         bridge,
		bufferText:     len(bridge.Definitions) > 0 || holdAll,
		bufferThought:  bridge.RequireImageGeneration || disallowHostedTools || fakeStream.Load(),
		gateCalls:      len(bridge.Definitions) > 0 && !holdAll,
		holdOpening:    len(bridge.Definitions) > 0 && !holdAll,
		includeThought: includeThought,
	}
}

func (p *streamProjection) project(event gemini.Event, emit func(gemini.Event) error) error {
	if usageOnly(event) && !p.visibleOutput {
		*p = *newStreamProjection(p.bridge, p.includeThought)
		return nil
	}
	if event.Candidate != 0 {
		return nil
	}
	if event.Kind == gemini.EventCode || event.Kind == gemini.EventMedia {
		p.bufferText = true
		p.gateCalls = false
		return nil
	}
	if event.Kind != gemini.EventText && event.Kind != gemini.EventThought {
		return nil
	}
	if event.Kind == gemini.EventThought && !p.includeThought {
		return nil
	}
	if event.Operation != gemini.SnapshotAppend {
		var aligned bool
		if event, aligned = p.realign(event); !aligned {
			return errSnapshotDiverged
		}
	}
	if event.Kind == gemini.EventText && p.gateCalls {
		safe, held, call := splitCallGate(p.sentText.String(), p.heldText+event.Delta)
		p.gateCalls = !call
		if opening := safe + held; p.holdOpening && !call && (p.quotaClaim || len(opening) < toolOpeningHoldBytes || p.excuseOpening(opening)) {
			p.heldText = opening
			return nil
		}
		p.holdOpening = false
		p.heldText = held
		if safe == "" {
			return nil
		}
		event.Delta = safe
		return p.send(event, emit)
	}
	buffered := p.bufferText
	if event.Kind == gemini.EventThought {
		buffered = p.bufferThought
	}
	if event.Kind == gemini.EventText && p.sentText.Len() == 0 {
		event.Delta = p.heldText + event.Delta
		if strings.TrimSpace(event.Delta) == "" {
			p.heldText = event.Delta
			return nil
		}
		p.heldText = ""
	}
	if buffered || event.Delta == "" {
		return nil
	}
	return p.send(event, emit)
}

// excuseOpening 报告扣住的正文开头是否出现额度声称或不超过 toolRefusalMaxRunes 个字符的拒答谓语，出现额度声称时记入 quotaClaim
func (p *streamProjection) excuseOpening(opening string) bool {
	p.quotaClaim = matches(toolQuotaClaims, opening)
	return p.quotaClaim || toolRefusalOpening(opening)
}

// keepSentText 在上游改写过已发出内容时把最终正文换成客户端收到的内容加上尚未发出的部分
func (p *streamProjection) keepSentText(output *CandidateOutput) {
	if !p.textRewritten {
		return
	}
	text := []rune(output.Text)
	output.Text = p.sentText.String() + string(text[min(p.textRunes, len(text)):])
}

// send 发出一段增量并记录已发出的内容
func (p *streamProjection) send(event gemini.Event, emit func(gemini.Event) error) error {
	if err := emit(event); err != nil {
		return err
	}
	if event.Kind == gemini.EventThought {
		p.sentThought.WriteString(event.Delta)
	} else {
		p.sentText.WriteString(event.Delta)
		p.textRunes += len([]rune(event.Delta))
	}
	p.visibleOutput = true
	return nil
}

// realign 把改写快照的事件换算成已发出内容之后的追加，并把发出位置移到已发出内容在新快照中的结尾，已发出内容保持客户端收到的原文，找不到结尾时 aligned 为 false
func (p *streamProjection) realign(event gemini.Event) (result gemini.Event, aligned bool) {
	sent := p.sentText.String()
	if event.Kind == gemini.EventThought {
		sent = p.sentThought.String()
	}
	snapshot := []rune(event.Snapshot)
	position, aligned := alignedLength([]rune(sent), snapshot)
	if !aligned {
		return event, false
	}
	if event.Kind == gemini.EventText {
		p.textRunes, p.heldText = position, ""
		p.textRewritten = p.textRewritten || !strings.HasPrefix(event.Snapshot, sent)
	}
	event.Delta = string(snapshot[position:])
	event.Operation = gemini.SnapshotAppend
	return event, true
}

const (
	// alignWindow 是重新定位时比较的已发出内容末尾的最大 rune 数
	alignWindow = 200
	// alignMinimum 是认定为同一段内容的最短末尾 rune 数
	alignMinimum = 8
)

// alignedLength 返回已发出内容的结尾在新快照中的 rune 位置：已发出内容仍是快照前缀时为其长度，否则取其末尾在快照中最接近原位置的匹配，没有匹配时 aligned 为 false
func alignedLength(sent, snapshot []rune) (position int, aligned bool) {
	prefix := 0
	for prefix < len(sent) && prefix < len(snapshot) && sent[prefix] == snapshot[prefix] {
		prefix++
	}
	if prefix == len(sent) {
		return prefix, true
	}
	text, expected := string(snapshot), len(string(sent))
	distance := func(end int) int { return max(end-expected, expected-end) }
	for size := min(len(sent), alignWindow); size >= alignMinimum; size-- {
		tail := string(sent[len(sent)-size:])
		best := -1
		for offset := 0; ; {
			index := strings.Index(text[offset:], tail)
			if index < 0 {
				break
			}
			if end := offset + index + len(tail); best < 0 || distance(end) < distance(best) {
				best = end
			}
			offset += index + 1
		}
		if best >= 0 {
			return utf8.RuneCountInString(text[:best]), true
		}
	}
	return 0, false
}

// assistantTurnStart 是转录末尾留出的助手轮开头
const assistantTurnStart = "<|im_start|>assistant\n"

// correctedPrompt 把纠正说明作为系统块写在提示词末尾的助手轮之前，单条消息的提示词接在末尾
func correctedPrompt(prompt, correction string) string {
	if body, transcript := strings.CutSuffix(prompt, assistantTurnStart); transcript {
		return body + "<|im_start|>system\n" + correction + "\n<|im_end|>\n" + assistantTurnStart
	}
	return prompt + "\n\n" + correction
}

// partialCallPattern 匹配正文末尾可能是调用块开头前缀的部分
var partialCallPattern = regexp.MustCompile(`\\?\[\s*(?:C(?:a(?:l(?:l\s*(?:\\?(?::[^\]\r\n\\]*\\?)?)?)?)?)?)?$|\\$`)

// splitCallGate 把 sent 之后待输出的正文分为可以输出的部分与暂扣的尾部：代码以外出现调用块开头时从调用块起全部暂扣，前面有未闭合的反引号串时所在行写完才报告 call，其余情况立即报告；否则暂扣可能是调用块开头前缀的尾部与末尾空白
func splitCallGate(sent, text string) (safe string, held string, call bool) {
	cut := len(text)
	if callStartPattern.MatchString(text) {
		all := sent + text
		if location := firstCallStart(all); location != nil {
			_, unclosed := codeSpanAt(all, location[0])
			cut, call = max(location[0]-len(sent), 0), !unclosed || strings.Contains(all[location[1]:], "\n")
		}
	}
	if location := partialCallPattern.FindStringIndex(text); location != nil && !call && location[0] < cut {
		cut = location[0]
	}
	cut = len(strings.TrimRightFunc(text[:cut], unicode.IsSpace))
	return text[:cut], text[cut:], call
}

// sessionPolicy 是带会话键的请求在会话未登记或无法续接时的处理方式
type sessionPolicy int

const (
	// sessionCreate 在会话键未登记时新建会话并登记到该键
	sessionCreate sessionPolicy = iota
	// sessionContinue 只续接已登记的会话
	sessionContinue
	// sessionRebuild 续接已登记的会话，会话未登记或无法续接时在首个可见输出前以重建的完整历史新建会话
	sessionRebuild
)

// previousResponsePolicy 返回只有会话标识的请求的处理方式：带 previous_response_id 时只续接已登记的会话
func previousResponsePolicy(previousResponseID string) sessionPolicy {
	if previousResponseID != "" {
		return sessionContinue
	}
	return sessionCreate
}

func runGeneration(
	ctx context.Context,
	pool *balancer.AccountPool,
	sessionKey string,
	policy sessionPolicy,
	modelName string,
	responseID string,
	media generationMedia,
	thinkingLevel gemini.ThinkingLevel,
	bridge ToolBridge,
	prepare func(*gemini.Client, bool) (string, []gemini.FileData, error),
	onEvent func(gemini.Event) error,
	projection *streamProjection,
) (generationResult, string, error) {
	trace := logging.FromContext(ctx)
	result, accountID, err := runGenerationAttempts(ctx, pool, sessionKey, policy, modelName, responseID, media, thinkingLevel, bridge, prepare, onEvent, projection)
	err = accountSessionError(cancelledError(ctx, err))
	if err != nil {
		trace.SetFailureSource(gemini.FailureSource(err))
		trace.Fail(upstreamStatus(err), err.Error())
		return result, accountID, err
	}
	trace.SetUsage(result.Accumulator.Usage.PromptTokens, result.Accumulator.Usage.ThoughtTokens, result.Accumulator.Usage.CompletionTokens)
	trace.SetAfterFirstTokens(max(0, result.Accumulator.Usage.ThoughtTokens+result.Accumulator.Usage.CompletionTokens-result.FirstEventTokens))
	trace.SetResult(result.ProviderModel, result.Accumulator.Session.CID, string(result.Accumulator.FinishReason))
	if len(bridge.Definitions) > 0 {
		if _, calls, err := bridge.truncated(result.Truncated).Parse(result.Accumulator.Primary().Text); err == nil {
			trace.SetToolCalls(len(calls))
		}
	}
	return result, accountID, nil
}

// fullHistoryKey 标记请求体是否带有完整历史
type fullHistoryKey struct{}

// withFullHistory 标记请求体带有完整历史：显式会话的绑定账号冷却或失效时允许按完整历史重建网页会话
func withFullHistory(ctx context.Context, ok bool) context.Context {
	if !ok {
		return ctx
	}
	return context.WithValue(ctx, fullHistoryKey{}, true)
}

func requestHasFullHistory(ctx context.Context) bool {
	value, _ := ctx.Value(fullHistoryKey{}).(bool)
	return value
}

// sessionRebuildKey 标记本轮允许换号重建网页会话
type sessionRebuildKey struct{}

func withSessionRebuild(ctx context.Context, allowed bool) context.Context {
	return context.WithValue(ctx, sessionRebuildKey{}, allowed)
}

func sessionRebuildAllowed(ctx context.Context) bool {
	value, _ := ctx.Value(sessionRebuildKey{}).(bool)
	return value
}

// accountAffinityKey 携带只用于账号亲和（优先同一账号）而不决定网页游标续接的会话标识
type accountAffinityKey struct{}

// withAccountAffinity 记录账号亲和键：同一终端会话（含并发的子请求）在账号空闲时优先落到同一账号，
// 但不会共享或覆盖彼此的网页会话游标；绑定账号不可用或繁忙时退化为普通选号
func withAccountAffinity(ctx context.Context, key string) context.Context {
	if key == "" {
		return ctx
	}
	return context.WithValue(ctx, accountAffinityKey{}, key)
}

func requestAccountAffinity(ctx context.Context) string {
	value, _ := ctx.Value(accountAffinityKey{}).(string)
	return value
}

// cancelledError 在管理端取消请求时把失败换成 499 取消错误，其余错误原样返回
func cancelledError(ctx context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(ctx), logging.ErrCancelled) {
		return &gemini.ProtocolError{HTTPStatus: logging.StatusClientClosed, Message: logging.ErrCancelled.Error()}
	}
	return err
}

// accountSessionError 把账号会话失效与续签失败改为写明账号原因的 503，客户端凭据错误只由本服务 API key 校验返回 401
func accountSessionError(err error) error {
	if !errors.Is(err, gemini.ErrSignedOut) {
		return err
	}
	return &gemini.ProtocolError{HTTPStatus: http.StatusServiceUnavailable, Message: "Gemini 账号会话失效：" + err.Error(), Retryable: true, Cause: err}
}

func runGenerationAttempts(
	ctx context.Context,
	pool *balancer.AccountPool,
	sessionKey string,
	policy sessionPolicy,
	modelName string,
	responseID string,
	media generationMedia,
	thinkingLevel gemini.ThinkingLevel,
	bridge ToolBridge,
	prepare func(*gemini.Client, bool) (string, []gemini.FileData, error),
	onEvent func(gemini.Event) error,
	projection *streamProjection,
) (generationResult, string, error) {
	trace := logging.FromContext(ctx)
	trace.SetResponseID(responseID)
	visibleOutput := func() bool { return projection != nil && projection.visibleOutput }
	requestedModel := config.MapModel(modelName)
	if err := modelKnown(ctx, pool, modelName); err != nil {
		return generationResult{}, "", err
	}
	// 显式会话（conversation_id、previous_response_id 等）在请求体带完整历史时也允许换号重建：
	// 绑定账号冷却或失效后不再直接报 503/409，而用可见历史在新账号新建网页会话并改绑会话键
	rebuildable := policy == sessionRebuild || isHistoryKey(sessionKey) || (sessionKey != "" && requestHasFullHistory(ctx))
	ctx = withSessionRebuild(ctx, rebuildable)
	sticky := requestIsStickySession(ctx) || requestStickyAffinity(ctx) || isHistoryKey(sessionKey) || sessionKey != ""
	if _, _, _, exists := conversations.get(sessionKey); policy == sessionRebuild && !exists && !(sessionKey != "" && pool.SessionBound(sessionKey)) {
		sessionKey = ""
	}
	routeMode, routeBasis := sessionRouteClassification(ctx, sessionKey, len(bridge.Definitions) > 0)
	trace.SetSessionRoute(routeMode, routeBasis)
	sessionMetrics.recordRoute(routeMode)
	rebuildRecorded := false
	markRebuild := func(reason string) {
		trace.AddSessionRebuild(reason)
		sessionMetrics.recordRebuild(&rebuildRecorded)
	}
	switchRecorded, firstAccount := false, ""
	markAccount := func(accountID string) {
		if accountID == "" {
			return
		}
		if firstAccount == "" {
			firstAccount = accountID
			return
		}
		if accountID != firstAccount && !switchRecorded {
			switchRecorded = true
			trace.MarkSessionSwitched()
			sessionMetrics.recordSwitch()
		}
	}
	releaseSession := func() {}
	if policy == sessionCreate && sessionKey != "" {
		var err error
		releaseSession, err = conversations.acquire(ctx, sessionKey)
		if err != nil {
			return generationResult{}, "", err
		}
	}
	defer releaseSession()
	newSession := policy == sessionCreate || sessionKey == ""
	if policy == sessionCreate && sessionKey != "" {
		_, _, _, exists := conversations.get(sessionKey)
		newSession = !exists
	}

	excludedAccountIDs := make(map[string]struct{})
	// promptTokens 是新会话尝试因窗口不足失败时需要的输入 token 数，之后选号跳过上下文窗口装不下它的账号
	var promptTokens atomic.Int64
	ctx = balancer.ContextWithPromptTokens(ctx, &promptTokens)
	regenerated, regenerating := 0, false
	// 声称工具不可用的回答只在首个可见输出前、还能在新会话重新生成时作废
	ctx = context.WithValue(ctx, correctableKey{}, func() bool {
		return !visibleOutput() && regenerated < regenerations && (sessionKey == "" || newSession || rebuildable)
	})
	availableAccounts := pool.Size()
	if availableAccounts == 0 {
		return generationResult{}, "", noAccountError(ctx, pool, modelName)
	}
	requestAttempts := 1
	if sessionKey == "" || newSession {
		requestAttempts = accountAttempts(availableAccounts)
	}
	usedRequestAttempts := 0
	// switches 是非额度失败后已换账号的次数，quotaSwitchCount 是额度失败后已换账号的次数，pinned 是非额度换号次数用尽后同号重新生成的账号
	switches, quotaSwitchCount, pinned := 0, 0, ""
	// affinityKey 只决定新会话优先选哪个账号，不参与网页会话游标续接；affinityBlocked 表示本次请求已放弃亲和
	affinityKey := requestAccountAffinity(ctx)
	affinitySticky := requestStickyAffinity(ctx)
	affinityBlocked := false
	sameAccountRetries := 0
	nonQuotaSwitchExhausted := func() bool {
		limit := accountSwitches.Load()
		return limit >= 0 && switches >= int(limit)
	}
	quotaSwitchExhausted := func() bool {
		limit := quotaSwitches.Load()
		return limit >= 0 && quotaSwitchCount >= int(limit)
	}
	// avoid 在非额度失败后排除失败的账号；换号次数用尽时改为只在该账号上重新生成
	avoid := func(accountID string) {
		if nonQuotaSwitchExhausted() {
			pinned = accountID
			return
		}
		switches++
		excludedAccountIDs[accountID] = struct{}{}
	}
	// fallbackBound 处理绑定账号等待超时或明确不可用：显式会话保留会话键并改绑到新账号重建，
	// 历史键与尾部指纹则放弃旧绑定重新选号；没有完整历史可重建时返回 false 由调用方报 503
	fallbackBound := func(boundID, key, reason string) bool {
		trace.Progress("WARN", boundID, reason, "会话", cmp.Or(sessionKey, key))
		if sessionKey == "" {
			if affinityKey != "" && key == affinityKey {
				affinityBlocked = true
			}
			return true
		}
		if !rebuildable && !newSession {
			return false
		}
		markRebuild(reason)
		if isHistoryKey(sessionKey) {
			pool.ClearSession(sessionKey)
			conversations.drop(sessionKey)
			sessionKey = ""
			newSession = true
			requestAttempts = accountAttempts(availableAccounts)
			return true
		}
		// 显式会话键保留：丢弃原账号绑定与会话状态，本轮在新账号按完整历史重建，成功后改绑到新账号
		pool.ClearSession(sessionKey)
		conversations.drop(sessionKey)
		newSession = true
		requestAttempts = accountAttempts(availableAccounts)
		return true
	}
	lastAccountID := ""
	lastFailedAt := time.Time{}
	lastFailedAccount := ""
	var lastErr error
	// recoverAccounts 在账号都因频率限制不可用且一分钟内恢复时等待恢复并重新选号，首个可见输出之后不等待
	recoverAccounts := func() bool {
		if visibleOutput() || regenerated >= regenerations || !awaitAccountRecovery(ctx, pool, requestedModel) {
			return false
		}
		regenerated++
		usedRequestAttempts = 0
		clear(excludedAccountIDs)
		return true
	}
	// attemptsLeft 判断还能继续选号，账号都已试过且最后的错误是频率限制且未达额度换号上限时先等待恢复
	attemptsLeft := func() bool {
		if len(excludedAccountIDs) < availableAccounts || regenerating {
			return true
		}
		return upstreamStatus(lastErr) == http.StatusTooManyRequests && !quotaSwitchExhausted() && recoverAccounts()
	}
	// retryPending 表示上一次尝试失败后要换号重试，取得下一个账号时才写入重试日志
	retryPending := false
	for attemptsLeft() {
		selectionKey := sessionKey
		if newSession {
			if selectionKey != "" && pool.SessionBound(selectionKey) {
				// 原会话键仍绑定账号：保留原账号锁，本轮在它上面按完整历史重建网页会话
			} else {
				selectionKey = ""
				// 强亲和锁定原账号；普通亲和只在账号空闲时优先落到同一账号
				if affinityKey != "" && !affinityBlocked && (affinitySticky || pool.SessionIdle(affinityKey, requestedModel)) {
					selectionKey = affinityKey
				}
			}
		}
		trace.SetStage("等待账号")
		excluded := excludedAccountIDs
		if pinned != "" {
			excluded = pool.OtherAccounts(pinned)
		}
		if _, excludedLast := excluded[lastFailedAccount]; !lastFailedAt.IsZero() && excludedLast && len(excludedAccountIDs) < availableAccounts {
			if err := waitSwitchInterval(ctx, lastFailedAt, lastFailedAccount, ""); err != nil {
				return generationResult{}, lastAccountID, err
			}
		}
		waitLimit := stickyWaitDuration()
		waitBound := sticky && selectionKey != "" && pool.SessionBound(selectionKey)
		if waitBound {
			if wait, boundID, blocked := pool.SessionRetryAfter(selectionKey, requestedModel); blocked && boundID != "" && (waitLimit <= 0 || wait <= 0 || wait > waitLimit) {
				if sessionKey == "" && affinityKey != "" && selectionKey == affinityKey {
					affinityBlocked = true
					trace.Progress("WARN", boundID, "亲和账号不可用，改走普通选号", "会话", selectionKey)
					continue
				}
				trace.AddSessionWait(0, true)
				sessionMetrics.recordWaitTimeout()
				if fallbackBound(boundID, selectionKey, "绑定账号暂不可用，换号重建网页会话") {
					continue
				}
				return generationResult{}, boundID, &gemini.ProtocolError{HTTPStatus: 503, Message: fmt.Sprintf("The Gemini Web account that holds this conversation is unavailable (%s) and the conversation has no saved history to continue on another account", pool.PublicAccountReason(ctx, boundID, requestedModel))}
			}
		}
		acquireCtx := ctx
		var cancelAcquire context.CancelFunc
		if waitBound {
			// waitLimit 为 0 时也立即超时，表示绑定账号正忙或冷却时不等待，直接换号重建
			acquireCtx, cancelAcquire = context.WithTimeout(ctx, max(waitLimit, 0))
		}
		acquireStarted := time.Now()
		client, accountID, releaseRequest, err := pool.AcquireForModel(acquireCtx, selectionKey, requestedModel, excluded)
		waitedMS := time.Since(acquireStarted).Milliseconds()
		timedOut := cancelAcquire != nil && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil
		if cancelAcquire != nil {
			cancelAcquire()
		}
		if waitBound {
			trace.AddSessionWait(waitedMS, timedOut)
			sessionMetrics.recordWait(waitedMS, timedOut)
		}
		if err != nil {
			if timedOut && waitBound {
				boundID := accountID
				if _, waitAccountID, _ := pool.SessionRetryAfter(selectionKey, requestedModel); waitAccountID != "" {
					boundID = cmp.Or(boundID, waitAccountID)
				}
				if sessionKey == "" && affinityKey != "" && selectionKey == affinityKey {
					affinityBlocked = true
					trace.Progress("WARN", boundID, "等待亲和账号超时，改走普通选号", "会话", selectionKey)
					continue
				}
				if fallbackBound(boundID, selectionKey, "等待绑定账号超时，换号重建网页会话") {
					continue
				}
				return generationResult{}, boundID, &gemini.ProtocolError{HTTPStatus: 503, Message: fmt.Sprintf("The Gemini Web account that holds this conversation is unavailable (%s) and the conversation has no saved history to continue on another account", pool.PublicAccountReason(ctx, boundID, requestedModel))}
			}
			return generationResult{}, accountID, err
		}
		if client == nil && regenerating {
			regenerating = false
			clear(excludedAccountIDs)
			continue
		}
		attemptRegenerating := regenerating
		regenerating = false
		if client == nil {
			if affinityKey != "" && selectionKey == affinityKey && accountID != "" {
				// 亲和账号刚不可调度：本次请求改走普通选号，不消耗换号次数，也不移动亲和绑定
				affinityBlocked = true
				continue
			}
			if sessionKey != "" && accountID != "" && pool.SessionBound(sessionKey) {
				if fallbackBound(accountID, selectionKey, "绑定账号暂不可用，换号重建网页会话") {
					continue
				}
				return generationResult{}, accountID, &gemini.ProtocolError{HTTPStatus: 503, Message: fmt.Sprintf("The Gemini Web account that holds this conversation is unavailable (%s) and the conversation has no saved history to continue on another account", pool.PublicAccountReason(ctx, accountID, requestedModel))}
			}
			if (lastErr == nil || upstreamStatus(lastErr) == http.StatusTooManyRequests && !quotaSwitchExhausted()) && recoverAccounts() {
				continue
			}
			if lastErr != nil {
				return generationResult{}, lastAccountID, lastErr
			}
			return generationResult{}, accountID, noAccountError(ctx, pool, requestedModel)
		}
		markAccount(accountID)
		if err := waitSwitchInterval(ctx, lastFailedAt, lastFailedAccount, accountID); err != nil {
			releaseRequest()
			return generationResult{}, lastAccountID, err
		}
		if retryPending {
			trace.RetryLastAttempt()
			retryPending = false
		}
		if projection != nil && !projection.visibleOutput {
			*projection = *newStreamProjection(projection.bridge, projection.includeThought)
		}
		attemptSessionKey, attemptNewSession := sessionKey, newSession
		run := func(ctx context.Context, client *gemini.Client, accountID string, emit func(gemini.Event) error) (generationResult, error) {
			return runGenerationWithClient(ctx, pool, client, accountID, attemptSessionKey, attemptNewSession, requestedModel, responseID, media, thinkingLevel, bridge, prepare, emit)
		}
		var target *hedgeTarget
		if delay, ok := hedgeDelay(requestedModel); ok && (newSession || rebuildable) {
			hedgeSessionKey := ""
			if newSession {
				hedgeSessionKey = sessionKey
			}
			target = &hedgeTarget{delay: delay, excluded: excludedAccountIDs, run: func(ctx context.Context, client *gemini.Client, accountID string, emit func(gemini.Event) error) (generationResult, error) {
				return runGenerationWithClient(ctx, pool, client, accountID, hedgeSessionKey, true, requestedModel, responseID, media, thinkingLevel, bridge, prepare, emit)
			}}
		}
		trace.MarkRemote()
		trace.ObserveInFlight(client.Pending())
		result, winnerID, err := raceFirstEvent(ctx, pool, requestedModel, client, accountID, releaseRequest, run, onEvent, target)
		accountID = winnerID
		if err == nil {
			markAccount(accountID)
			result.Model = cmp.Or(result.Model, requestedModel)
			if affinityKey != "" && (!newSession || selectionKey == affinityKey || !pool.SessionBound(affinityKey) || affinitySticky) {
				pool.BindSession(affinityKey, accountID)
			}
			if projection != nil {
				projection.keepSentText(result.Accumulator.candidate(0))
			}
			return result, accountID, nil
		}
		if lastErr == nil || !isAccountContextError(err) {
			lastErr, lastAccountID = err, accountID
		}
		lastFailedAt, lastFailedAccount = time.Now(), accountID
		if tokens := accountContextTokens(err); tokens > int(promptTokens.Load()) {
			promptTokens.Store(int64(tokens))
			trace.Progress("WARN", accountID, "排除上下文窗口装不下请求的账号", "所需 tokens", tokens)
		}
		if ctx.Err() != nil {
			return generationResult{}, accountID, err
		}
		var mismatch *outputMismatchError
		if errors.As(err, &mismatch) && mismatch.correction {
			bridge.Corrected = true
		}
		if errors.Is(err, gemini.ErrConversationLost) && rebuildable && !newSession && !visibleOutput() {
			trace.AttemptFailed(accountID, upstreamStatus(err), err)
			retryPending = true
			if sticky && sessionKey != "" && (isHistoryKey(sessionKey) || pool.SessionBound(sessionKey)) {
				// 网页游标失效但账号仍健康：丢弃旧快照，保留会话键与账号绑定，在原账号按完整历史重建
				conversations.drop(sessionKey)
				newSession = true
				requestAttempts = accountAttempts(availableAccounts)
				markRebuild("网页会话丢失，原账号重建")
				trace.Progress("WARN", accountID, "网页会话丢失，在原账号重建", "会话", sessionKey)
				continue
			}
			if isHistoryKey(sessionKey) {
				sessionKey, newSession, requestAttempts = "", true, accountAttempts(availableAccounts)
				markRebuild("网页会话丢失，换号重建")
			} else {
				// 显式会话键保留：网页会话丢失后按完整历史重建并改绑到新账号
				pool.ClearSession(sessionKey)
				conversations.drop(sessionKey)
				newSession = true
				requestAttempts = accountAttempts(availableAccounts)
				markRebuild("网页会话丢失，换号重建")
			}
			continue
		}
		if errors.Is(err, gemini.ErrGuestAttachments) && !pool.RetryAfter(ctx, requestedModel).IsZero() && (sessionKey == "" || newSession || rebuildable) {
			retrying := recoverAccounts()
			trace.AttemptFailed(accountID, upstreamStatus(err), err)
			retryPending = retrying
			if !retrying {
				return generationResult{}, accountID, noAccountError(ctx, pool, requestedModel)
			}
			if sessionKey != "" && !newSession && !isHistoryKey(sessionKey) {
				// 显式会话键保留：换号重建并改绑，避免显式会话键指向旧账号
				pool.ClearSession(sessionKey)
				conversations.drop(sessionKey)
				newSession = true
				requestAttempts = accountAttempts(availableAccounts)
				markRebuild("访客附件不可用，换号重建")
			} else {
				if sessionKey != "" {
					markRebuild("访客附件不可用，换号重建")
				}
				sessionKey, newSession, requestAttempts = "", true, accountAttempts(availableAccounts)
			}
			continue
		}
		if sticky && (sessionKey != "" || affinitySticky) && retryableAccountError(err) && !isAccountContextError(err) && !errors.Is(err, gemini.ErrGuestAttachments) && !visibleOutput() && sameAccountRetries < regenerations {
			isQuota := quotaSwitchError(err)
			// 绑定账号暂时失败（额度冷却、网络抖动等）时先在原账号重建等待其恢复；超时或明确不可用后才换号
			if !(isQuota && quotaSwitchExhausted()) && !(!isQuota && !gemini.TransientError(err) && !isOutputMismatchError(err) && nonQuotaSwitchExhausted()) {
				trace.AttemptFailed(accountID, upstreamStatus(err), err)
				retryPending = true
				if sessionKey != "" {
					conversations.drop(sessionKey)
					markRebuild("账号暂时失败，原账号重建")
				}
				newSession = true
				requestAttempts = accountAttempts(availableAccounts)
				sameAccountRetries++
				trace.AddSessionRetry()
				sessionMetrics.recordRetry()
				if sessionKey != "" {
					trace.Progress("WARN", accountID, "账号暂时失败，在原账号重建网页会话", "原因", err.Error())
				} else {
					trace.Progress("WARN", accountID, "亲和账号暂时失败，在原账号重试", "原因", err.Error())
				}
				continue
			}
		}
		if rebuildable && sessionKey != "" && !newSession && (isAccountContextError(err) || errors.Is(err, gemini.ErrGuestAttachments) || retryableAccountError(err) && !visibleOutput()) {
			transient := gemini.TransientError(err) || isOutputMismatchError(err)
			isQuota := quotaSwitchError(err)
			if isQuota && quotaSwitchExhausted() || !isAccountContextError(err) && !errors.Is(err, gemini.ErrGuestAttachments) && !isQuota && !transient && nonQuotaSwitchExhausted() {
				trace.AttemptFailed(accountID, upstreamStatus(err), err)
				return generationResult{}, accountID, err
			}
			trace.AttemptFailed(accountID, upstreamStatus(err), err)
			retryPending = true
			rebuildReason := "账号暂时不可用，换号重建"
			switch {
			case isAccountContextError(err) || errors.Is(err, gemini.ErrGuestAttachments):
				excludedAccountIDs[accountID] = struct{}{}
				rebuildReason = "账号上下文异常，换号重建"
			case isQuota:
				quotaSwitchCount++
				excludedAccountIDs[accountID] = struct{}{}
				rebuildReason = "账号额度不足，换号重建"
			default:
				avoid(accountID)
			}
			markRebuild(rebuildReason)
			if transient && !visibleOutput() && regenerated < regenerations {
				regenerated++
				regenerating = true
			}
			if isHistoryKey(sessionKey) {
				sessionKey, newSession, requestAttempts = "", true, accountAttempts(availableAccounts)
			} else {
				// 显式会话键保留：原账号不可用后按完整历史重建并改绑到新账号
				pool.ClearSession(sessionKey)
				conversations.drop(sessionKey)
				newSession = true
				requestAttempts = accountAttempts(availableAccounts)
			}
			continue
		}
		if affinitySticky && sessionKey == "" && sameAccountRetries >= regenerations {
			// 强亲和账号连续重试仍失败，放弃亲和改走普通选号，成功后改绑会话亲和
			affinityBlocked = true
		}
		if isAccountContextError(err) {
			if sessionKey != "" && !newSession {
				return generationResult{}, accountID, err
			}
			trace.AttemptFailed(accountID, upstreamStatus(err), err)
			retryPending = true
			excludedAccountIDs[accountID] = struct{}{}
			regenerating = attemptRegenerating
			continue
		}
		if (gemini.TransientError(err) || isOutputMismatchError(err)) && (sessionKey == "" || newSession) && regenerated < regenerations && !visibleOutput() {
			regenerated++
			trace.AttemptFailed(accountID, upstreamStatus(err), err)
			retryPending = true
			avoid(accountID)
			regenerating = true
			continue
		}
		isQuota := quotaSwitchError(err)
		limitHit := false
		if isQuota {
			limitHit = quotaSwitchExhausted()
		} else {
			usedRequestAttempts++
			limitHit = usedRequestAttempts >= requestAttempts || nonQuotaSwitchExhausted()
		}
		if (sessionKey != "" && !newSession) || limitHit || !retryableAccountError(err) || visibleOutput() {
			retrying := upstreamStatus(err) == http.StatusTooManyRequests && !limitHit && retryableAccountError(err) && recoverAccounts()
			trace.AttemptFailed(accountID, upstreamStatus(err), err)
			retryPending = retrying
			if retrying {
				continue
			}
			return generationResult{}, accountID, err
		}
		if isQuota {
			quotaSwitchCount++
		} else {
			switches++
		}
		trace.AttemptFailed(accountID, upstreamStatus(err), err)
		retryPending = true
		excludedAccountIDs[accountID] = struct{}{}
	}
	return generationResult{}, lastAccountID, lastErr
}

// accountSwitches 是非额度失败时一个请求最多换账号的次数，小于 0 时每个可用账号各试一次
var accountSwitches atomic.Int64

// quotaSwitches 是额度用尽时一个请求最多换账号的次数，小于 0 时不限制
var quotaSwitches atomic.Int64

// accountSwitchInterval 是同一请求内换到另一个账号前的最短等待间隔（纳秒），0 表示不等待
var accountSwitchInterval atomic.Int64

func init() {
	accountSwitches.Store(-1)
	quotaSwitches.Store(-1)
}

// SetAccountSwitches 设置非额度失败时一个请求最多换账号的次数，小于 0 时每个可用账号各试一次，下一个请求生效
func SetAccountSwitches(limit int) {
	accountSwitches.Store(int64(limit))
}

// SetQuotaSwitches 设置额度用尽时一个请求最多换账号的次数，小于 0 时不限制，下一个请求生效
func SetQuotaSwitches(limit int) {
	quotaSwitches.Store(int64(limit))
}

// SetAccountSwitchInterval 设置同一请求内换到另一个账号前的最短等待间隔，0 表示关闭，下一个请求生效
func SetAccountSwitchInterval(interval time.Duration) {
	accountSwitchInterval.Store(int64(max(interval, 0)))
}

// waitSwitchInterval 在同一请求内换到另一个账号前从上次失败起等满 ACCOUNT_SWITCH_INTERVAL，同号重生成或未开启时不等待，ctx 结束立即返回
func waitSwitchInterval(ctx context.Context, failedAt time.Time, failedAccount, nextAccount string) error {
	interval := time.Duration(accountSwitchInterval.Load())
	if interval <= 0 || failedAt.IsZero() || nextAccount == failedAccount {
		return nil
	}
	wait := time.Until(failedAt.Add(interval))
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// accountAttempts 返回非额度失败时新会话请求最多尝试的账号数
func accountAttempts(available int) int {
	if limit := accountSwitches.Load(); limit >= 0 {
		return min(available, int(limit)+1)
	}
	return available
}

// awaitAccountRecovery 在账号全部冷却且最早的账号在 modelRecoveryWindow 内恢复时等到恢复，返回是否等待完成
func awaitAccountRecovery(ctx context.Context, pool *balancer.AccountPool, modelID string) bool {
	recoverAt := pool.RetryAfter(ctx, modelID)
	wait := time.Until(recoverAt)
	if recoverAt.IsZero() || wait > modelRecoveryWindow {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(wait):
		return true
	}
}

// regenerations 是首个可见输出之前生成流中断、5xx、固定失败文字或输出不符合请求要求时重新生成的次数上限，优先换用其他账号，没有其他账号时回到失败的账号
const regenerations = 3

func runGenerationWithClient(
	ctx context.Context,
	pool *balancer.AccountPool,
	client *gemini.Client,
	accountID string,
	sessionKey string,
	allowNewSession bool,
	requestedModel string,
	responseID string,
	media generationMedia,
	thinkingLevel gemini.ThinkingLevel,
	bridge ToolBridge,
	prepare func(*gemini.Client, bool) (string, []gemini.FileData, error),
	onEvent func(gemini.Event) error,
) (generationResult, error) {
	trace := logging.FromContext(ctx)
	trace.AccountReady(accountID, requestedModel)

	model, err := client.ResolveModel(requestedModel)
	if err != nil {
		return generationResult{}, &gemini.ProtocolError{HTTPStatus: 404, Message: err.Error()}
	}
	var conversation *gemini.ConversationState
	continuation := false
	branch := false
	contextTokens := 0
	existingCID := ""
	if sessionKey != "" {
		var boundAccountID string
		var ok bool
		conversation, boundAccountID, contextTokens, ok = conversations.get(sessionKey)
		rebuild := sessionRebuildAllowed(ctx)
		if !ok {
			if !allowNewSession && !rebuild {
				pool.ClearSession(sessionKey)
				return generationResult{}, &gemini.ProtocolError{HTTPStatus: 400, Message: fmt.Sprintf("未知会话标识 %q", sessionKey)}
			}
			// 显式会话在请求带完整历史时允许在本轮新建网页会话，成功后重新登记并改绑会话键
			allowNewSession = true
			conversation = gemini.NewConversationState()
			boundAccountID = accountID
		} else {
			continuation = true
			snapshot := conversation.Snapshot()
			existingCID = snapshot.CID
			branch = !conversations.isLatest(snapshot)
		}
		if boundAccountID != accountID {
			if !rebuild {
				return generationResult{}, &gemini.ProtocolError{HTTPStatus: 409, Message: "会话绑定账号已变化，请开始新会话"}
			}
			// 换号降级：丢弃原账号的会话状态与绑定，本轮按完整可见历史在新账号新建网页会话，成功后改绑到新账号
			pool.ClearSession(sessionKey)
			conversations.drop(sessionKey)
			allowNewSession = true
			conversation = gemini.NewConversationState()
			boundAccountID = accountID
			continuation = false
			existingCID = ""
			branch = false
			contextTokens = 0
		}
	}
	defer conversations.hold(existingCID)()
	if continuation && existingCID != "" {
		// 同一网页会话的连续续接请求之间加入轻量随机间隔；已被多轮续接的临时会话转为正式会话
		if err := conversations.waitJitter(ctx, existingCID); err != nil {
			return generationResult{}, err
		}
		promoted := conversations.isTemporary(existingCID)
		conversations.retainTemporary(existingCID)
		if promoted {
			trace.MarkSessionTempPromoted()
		}
	}
	prompt, files, err := prepare(client, continuation)
	trace.SetMedia(len(files))
	if err != nil {
		var protocolErr *gemini.ProtocolError
		if errors.As(err, &protocolErr) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return generationResult{}, err
		}
		return generationResult{}, &gemini.ProtocolError{HTTPStatus: 400, Message: err.Error()}
	}
	if bridge.Corrected {
		prompt = correctedPrompt(prompt, bridge.toolCorrection())
	}
	promptTokens := contextTokens + tokencount.Content(prompt) + mediaTokens(files)
	if contextWindow := client.ContextWindow(); contextWindow > 0 && promptTokens > contextWindow {
		contextErr := &accountContextError{err: &gemini.ProtocolError{
			HTTPStatus: 413,
			Message:    fmt.Sprintf("账号上下文窗口为 %d tokens，当前请求需要 %d tokens", contextWindow, promptTokens),
		}}
		if !continuation {
			contextErr.tokens = promptTokens
		}
		return generationResult{}, contextErr
	}
	feature := gemini.Feature(0)
	if media.requireImage {
		feature = gemini.FeatureImage
	}
	accumulator := NewEventAccumulator()
	cutter := newStopCutter(bridge.Stop)
	limit := newOutputLimit(bridge.MaxTokens)
	if cutter != nil {
		cutter.toolCalls = len(bridge.Definitions) > 0
	}
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	if onEvent != nil {
		if err := onEvent(gemini.Event{Kind: gemini.EventMetadata, Usage: &gemini.Usage{PromptTokens: promptTokens, TotalTokens: promptTokens}}); err != nil {
			return generationResult{}, adapterEmitError{err: err}
		}
	}
	firstEventSeen := false
	firstEventTokens := 0
	handle := func(event gemini.Event) error {
		if cutter != nil && cutter.matched != "" || limit != nil && limit.hit {
			return nil
		}
		isContent := false
		switch event.Kind {
		case gemini.EventText, gemini.EventThought, gemini.EventCode, gemini.EventMedia, gemini.EventImageProgress:
			if event.Candidate == 0 {
				isContent = true
				trace.UpstreamEvent(string(event.Kind))
			}
		}
		if event.Kind == gemini.EventMetadata && event.Metadata != nil {
			metadata := *event.Metadata
			metadata.ModelName = actualProviderModel(client, model, event.Metadata)
			event.Metadata = &metadata
		}
		if err := accumulator.Apply(event); err != nil {
			return err
		}
		if isContent && !firstEventSeen {
			firstEventSeen = true
			firstUsage := estimatedUsage(accumulator, 0)
			firstEventTokens = firstUsage.ThoughtTokens + firstUsage.CompletionTokens
		}
		if limit != nil {
			var hit bool
			if event, hit = limit.apply(accumulator, event); hit {
				stopStream()
			}
		}
		if cutter != nil && event.Kind == gemini.EventText && event.Candidate == 0 {
			delta, hit := cutter.cut(accumulator.Primary().Text)
			if hit {
				stopStream()
			}
			if event.Operation == gemini.SnapshotAppend {
				if delta == "" {
					return nil
				}
				event = gemini.Event{Kind: gemini.EventText, Operation: gemini.SnapshotAppend, Delta: delta}
			} else {
				event.Snapshot = cutter.text[:cutter.sent]
			}
		}
		if onEvent != nil {
			if err := onEvent(event); err != nil {
				return adapterEmitError{err: err}
			}
		}
		return nil
	}
	var createdSessions []gemini.ConversationSnapshot
	err = client.Stream(streamCtx, gemini.GenerateRequest{
		Prompt:        prompt,
		Model:         model.ID,
		ThinkingLevel: thinkingLevel,
		Feature:       feature,
		AspectRatio:   media.aspectRatio,
		ImageCount:    media.imageCount,
		Files:         files,
		Conversation:  conversation,
		Branch:        branch,
		ClientTools:   len(bridge.Definitions) > 0,
		OnSession: func(snapshot gemini.ConversationSnapshot) {
			if snapshot.CID != "" {
				createdSessions = append(createdSessions, snapshot)
			}
		},
	}, handle)
	if len(createdSessions) == 0 && accumulator.Session.CID != "" {
		createdSessions = append(createdSessions, accumulator.Session)
	}
	deleteLevel := thinkingLevel
	if deleteLevel == 0 && len(model.ThinkingLevels) > 0 {
		deleteLevel = model.ThinkingLevels[0]
	}
	for _, snapshot := range createdSessions {
		if snapshot.CID == "" {
			continue
		}
		if !conversations.isTemporary(snapshot.CID) {
			// 编程/多轮会话保留网页对话；只有无状态单轮请求才标记为临时对话以便稍后清理
			if snapshot.CID == existingCID || !client.TemporaryChats() || requestIsStickySession(ctx) {
				continue
			}
		}
		if snapshot.ModelMode == 0 {
			snapshot.ModelMode = model.Mode
		}
		conversations.markTemporaryChat(snapshot, accountID, model.Variant, deleteLevel)
	}
	if (cutter != nil && cutter.matched != "" || limit != nil && limit.hit) && errors.Is(err, context.Canceled) && ctx.Err() == nil {
		err = nil
	}
	if err == nil && cutter != nil {
		if cutter.matched != "" {
			accumulator.candidate(0).Text = cutter.text[:cutter.cutAt]
			accumulator.FinishReason = gemini.FinishStop
		} else if rest := cutter.rest(); rest != "" && onEvent != nil {
			if err := onEvent(gemini.Event{Kind: gemini.EventText, Operation: gemini.SnapshotAppend, Delta: rest}); err != nil {
				return generationResult{}, adapterEmitError{err: err}
			}
		}
	}
	if err != nil && len(bridge.Definitions) > 0 && ctx.Err() == nil && callsComplete(accumulator.Primary().Text) {
		if _, calls, parseErr := bridge.Parse(accumulator.Primary().Text); parseErr == nil && len(calls) > 0 {
			trace.AttemptFailed(accountID, upstreamStatus(err), err)
			trace.Progress("WARN", accountID, "回答写完函数调用后上游出错，按已收到的调用正常结束", "原因", err.Error())
			accumulator.FinishReason, err = gemini.FinishStop, nil
		}
	}
	if err != nil {
		if usage := estimatedUsage(accumulator, promptTokens); usage.CompletionTokens+usage.ThoughtTokens > 0 {
			trace.AddAttemptUsage(usage.PromptTokens, usage.ThoughtTokens, usage.CompletionTokens)
		}
		return generationResult{}, err
	}
	if media.requireImage {
		generatedImage := false
		for _, media := range accumulator.Primary().Media {
			if media.Type == gemini.MediaGeneratedImage {
				generatedImage = true
				break
			}
		}
		if !generatedImage {
			message := "Gemini Web 未返回生成图片"
			if text := strings.TrimSpace(accumulator.Primary().Text); text != "" {
				message += "：" + text
			}
			return generationResult{}, &outputMismatchError{err: &gemini.ProtocolError{HTTPStatus: 502, Message: message, Retryable: true}}
		}
	}
	primary := accumulator.Primary()
	truncated := limit != nil && limit.hit
	if truncated && len(bridge.Definitions) > 0 {
		accumulator.candidate(0).Text = dropUnfinishedCalls(primary.Text)
		primary = accumulator.Primary()
	}
	if strings.TrimSpace(primary.Text) == "" && len(primary.Codes) == 0 && len(primary.Media) == 0 && (cutter == nil || cutter.matched == "") && !truncated {
		return generationResult{}, &outputMismatchError{err: &gemini.ProtocolError{HTTPStatus: 502, Message: "Gemini Web 完成了回答但没有正文、代码、媒体或工具调用", Retryable: true}}
	}
	if (len(bridge.Definitions) > 0 || len(bridge.JSONSchema) > 0 || len(bridge.Enum) > 0) && !truncated {
		_, calls, err := bridge.Parse(primary.Text)
		if err != nil && !errors.Is(err, errMissingRequiredCall) {
			return generationResult{}, &outputMismatchError{err: &gemini.ProtocolError{HTTPStatus: 502, Message: err.Error(), Retryable: true}, validation: len(bridge.Definitions) == 0}
		}
		correctable, _ := ctx.Value(correctableKey{}).(func() bool)
		if len(bridge.Definitions) > 0 && len(calls) == 0 && !strings.EqualFold(strings.TrimSpace(bridge.Choice), "none") && correctable != nil && correctable() && misreportsTools(primary.Text) {
			return generationResult{}, &outputMismatchError{err: &gemini.ProtocolError{HTTPStatus: 502, Message: "回答声称工具调用次数用尽或无法使用工具", Retryable: true}, correction: true}
		}
		if err != nil {
			return generationResult{}, &outputMismatchError{err: &gemini.ProtocolError{HTTPStatus: 502, Message: err.Error(), Retryable: true}}
		}
	}
	if accumulator.Usage == nil {
		accumulator.Usage = estimatedUsage(accumulator, promptTokens)
	}
	nextContextTokens := accumulator.Usage.PromptTokens + accumulator.Usage.CompletionTokens + 1

	if conversation == nil && accumulator.Session.CID != "" {
		session := accumulator.Session
		session.ModelMode = model.Mode
		conversation = gemini.NewConversationStateFrom(session)
	}
	if conversation != nil {
		snapshot := conversation.Snapshot()
		if accumulator.Session.CID != "" {
			conversation.Update(accumulator.Session)
			snapshot = conversation.Snapshot()
		}
		if continueSession.Load() && !client.Guest() {
			keys := []string{responseID, snapshot.CID}
			remember := allowNewSession && sessionKey != "" && !isHistoryKey(sessionKey)
			if remember {
				keys = append(keys, sessionKey)
			}
			conversations.put(conversation, accountID, nextContextTokens, model.ID, keys...)
			pool.BindSession(responseID, accountID)
			pool.BindSession(snapshot.CID, accountID)
			if remember {
				pool.BindSession(sessionKey, accountID)
			}
			// 显式会话键的调用 ID 粘性索引：下一轮带回调用 ID 时即使系统指令或工具定义变化也能定位到原会话
			if sessionKey != "" && !isHistoryKey(sessionKey) {
				if len(bridge.Definitions) > 0 {
					if _, calls, parseErr := bridge.truncated(limit != nil && limit.hit).Parse(accumulator.Primary().Text); parseErr == nil && len(calls) > 0 {
						rememberToolSessions(assignToolCallIDs(calls, responseID), []string{sessionKey})
					}
				}
				rememberRequestToolSessions(ctx, []string{sessionKey})
			}
		}
		accumulator.Session = snapshot
	}

	providerModel := actualProviderModel(client, model, accumulator.Metadata)
	for _, media := range accumulator.Primary().Media {
		if media.Type == gemini.MediaGeneratedImage && media.Generator != "" {
			providerModel = media.Generator
			break
		}
	}
	if len(bridge.SearchDomains) > 0 || len(bridge.SearchBlocked) > 0 {
		for _, candidate := range accumulator.Candidates {
			candidate.Citations = slices.DeleteFunc(candidate.Citations, func(citation gemini.Citation) bool {
				return !domainsPermit(citation.URL, bridge.SearchDomains, bridge.SearchBlocked)
			})
		}
	}
	result := generationResult{
		Model:         model.ID,
		Accumulator:   accumulator,
		Client:        client,
		ResponseID:    responseID,
		ProviderModel: providerModel,
	}
	if continueSession.Load() && !client.Guest() {
		result.ConversationID = accumulator.Session.CID
		conversations.markRequest(result.ConversationID)
	}
	if cutter != nil {
		result.StopSequence = cutter.matched
	}
	result.Truncated = truncated
	result.FirstEventTokens = firstEventTokens
	return result, nil
}

// estimatedUsage 按已收到的正文、代码与思考的本地计数估算用量，生成图片按 Gemini API 图片模型的输出 token 数计入回答
func estimatedUsage(accumulator *EventAccumulator, promptTokens int) *gemini.Usage {
	primary := accumulator.Primary()
	completionTokens := tokencount.Text(primary.Text)
	for _, code := range primary.Codes {
		completionTokens += tokencount.Text(code.Content)
	}
	for _, media := range primary.Media {
		switch media.Type {
		case gemini.MediaGeneratedImage:
			completionTokens += generatedImageTokens(media.Width, media.Height)
		case gemini.MediaGeneratedVideo:
			completionTokens += generatedVideoTokens(media.Width, media.Height)
		}
	}
	thoughtTokens := tokencount.Text(primary.Thought)
	return &gemini.Usage{
		PromptTokens: promptTokens, CompletionTokens: completionTokens, ThoughtTokens: thoughtTokens,
		TotalTokens: promptTokens + completionTokens + thoughtTokens,
	}
}

// generatedImageTokens 返回一张生成图片按 Gemini 3.1 Flash Image 计的输出 token 数：长边不超过 512、1024、2048 像素分别为 747、1120、1680，更大为 2520，尺寸未知时按 1024
func generatedImageTokens(width, height int) int {
	switch side := max(width, height); {
	case side == 0 || side > 512 && side <= 1024:
		return 1120
	case side <= 512:
		return 747
	case side <= 2048:
		return 1680
	}
	return 2520
}

// videoSegmentSeconds 是 Create video 每次生成的视频时长
const videoSegmentSeconds = 10

// generatedVideoTokens 返回一段生成视频按 Gemini Omni 1.2 Flash 计的输出 token 数：短边不超过 360、720、1080 像素时每秒分别为 1931、5792、8688，更大为 17376，尺寸未知时按 720
func generatedVideoTokens(width, height int) int {
	perSecond := 17376
	switch side := min(width, height); {
	case side == 0 || side > 360 && side <= 720:
		perSecond = 5792
	case side <= 360:
		perSecond = 1931
	case side <= 1080:
		perSecond = 8688
	}
	return perSecond * videoSegmentSeconds
}

func retryableAccountError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var emitErr adapterEmitError
	if errors.As(err, &emitErr) {
		return false
	}
	var protocolErr *gemini.ProtocolError
	if errors.As(err, &protocolErr) {
		return protocolErr.Retryable
	}
	return true
}

func isOutputMismatchError(err error) bool {
	var mismatch *outputMismatchError
	return errors.As(err, &mismatch) || errors.Is(err, gemini.ErrUpstreamFailureText)
}

func isAccountContextError(err error) bool {
	var contextErr *accountContextError
	return errors.As(err, &contextErr)
}

// accountContextTokens 返回新会话尝试因账号上下文窗口不足失败时需要的输入 token 数，其余错误为 0
func accountContextTokens(err error) int {
	var contextErr *accountContextError
	if errors.As(err, &contextErr) {
		return contextErr.tokens
	}
	return 0
}

// publicModelID 返回响应中的模型 ID：别名取映射目标，改名前的旧 ID 取当前 ID，gemini-default 在各就绪账号（没有账号时为访客会话）的默认模型相同时取该模型
func publicModelID(pool *balancer.AccountPool, requested string) string {
	id := gemini.CanonicalModelID(config.MapModel(requested))
	if id != gemini.DefaultModelID {
		return id
	}
	accounts := pool.CatalogAccounts()
	if slices.ContainsFunc(accounts, func(account balancer.CatalogAccount) bool { return account.Ready && !account.Guest }) {
		accounts = slices.DeleteFunc(accounts, func(account balancer.CatalogAccount) bool { return account.Guest })
	}
	resolved := ""
	for _, account := range accounts {
		if !account.Ready {
			continue
		}
		model, err := account.Client.ResolveModel(id)
		if err != nil {
			continue
		}
		if resolved != "" && resolved != model.ID {
			return id
		}
		resolved = model.ID
	}
	return cmp.Or(resolved, id)
}

// actualProviderModel 返回上游实际回答的模型 ID：变体模型通过核对时取该变体的型号，其余按上游给出的模型名与 hash 在账号目录中查找
func actualProviderModel(client *gemini.Client, requested gemini.Model, metadata *gemini.EventMetadataData) string {
	requestedModel := requested.ID
	if metadata == nil {
		return requestedModel
	}
	if requested.Variant != "" && requested.ServedBy(*metadata) {
		if model, err := client.ResolveModel(requested.Variant); err == nil {
			return model.ID
		}
	}
	for _, value := range []string{metadata.ModelName, metadata.ModelHash} {
		if value == "" {
			continue
		}
		if model, err := client.ResolveModel(value); err == nil {
			return model.ID
		}
	}
	if metadata.ModelName != "" {
		return metadata.ModelName
	}
	if metadata.ModelHash != "" {
		return metadata.ModelHash
	}
	return requestedModel
}

// quotaSwitchError 判断错误是否属于额度用尽或频率限制，换号次数受 MAX_QUOTA_SWITCHES 控制
func quotaSwitchError(err error) bool {
	return upstreamStatus(err) == http.StatusTooManyRequests || usageLimitError(err)
}

// usageLimitError 判断错误是否为官网用量上限 1037 或用量用满后的模型降级，此时先读取账号用量再按其重置时刻冷却
func usageLimitError(err error) bool {
	var protocolErr *gemini.ProtocolError
	return errors.As(err, &protocolErr) && protocolErr.Code == 1037 || errors.Is(err, gemini.ErrModelMismatch)
}
