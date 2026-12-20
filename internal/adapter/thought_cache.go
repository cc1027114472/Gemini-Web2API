package adapter

import (
	"container/list"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
)

// 换号重建网页会话时带入历史思考的轮数上限与每轮长度上限：只带最近几轮，过长截断，
// 避免旧会话的思考全部塞给新账号而撑爆输入窗口
const (
	thoughtRebuildTurns = 3
	thoughtRebuildRunes = 8000
	thoughtCacheEntries = 2048
	thoughtCacheTTL     = 2 * time.Hour
)

type thoughtEntry struct {
	key       string
	thought   string
	expiresAt time.Time
}

// thoughtCache 是按响应 ID 登记本轮思考的有界 LRU 缓存：客户端下一轮常把思考剥离
// （OpenAI 只回传 tool_calls，Gemini/Claude 丢弃 thought 块），换号重建时按工具调用 ID
// 反推响应 ID 取回同轮思考，与思考原文一对一绑定、不跨轮猜测；思考不参与历史会话键
type thoughtCache struct {
	mu      sync.Mutex
	order   *list.List
	entries map[string]*list.Element
	limit   int
	ttl     time.Duration
}

var thoughts = newThoughtCache(thoughtCacheEntries, thoughtCacheTTL)

func newThoughtCache(limit int, ttl time.Duration) *thoughtCache {
	return &thoughtCache{order: list.New(), entries: make(map[string]*list.Element), limit: limit, ttl: ttl}
}

func (c *thoughtCache) put(key, thought string) {
	if key == "" || thought == "" || c.limit <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := thoughtEntry{key: key, thought: thought, expiresAt: time.Now().Add(c.ttl)}
	if element, ok := c.entries[key]; ok {
		element.Value = entry
		c.order.MoveToFront(element)
		return
	}
	c.entries[key] = c.order.PushFront(entry)
	for c.order.Len() > c.limit {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		item := oldest.Value.(thoughtEntry)
		delete(c.entries, item.key)
		c.order.Remove(oldest)
	}
}

func (c *thoughtCache) get(key string) string {
	if key == "" {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		return ""
	}
	entry := element.Value.(thoughtEntry)
	if time.Now().After(entry.expiresAt) {
		delete(c.entries, key)
		c.order.Remove(element)
		return ""
	}
	c.order.MoveToFront(element)
	return entry.thought
}

// clear 清空缓存，仅供测试隔离全局状态
func (c *thoughtCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.order.Init()
	c.entries = make(map[string]*list.Element)
}

const thoughtResponseKeyPrefix = "response:"

// rememberThought 登记本轮回答的思考：按网关签发的响应 ID 登记，工具调用 ID
// （assignToolCallIDs 生成的 call_<responseID>_<序号>）可反推响应 ID 取回同轮思考
func rememberThought(result generationResult) {
	if result.Accumulator == nil || result.ResponseID == "" {
		return
	}
	thought := strings.TrimSpace(result.Accumulator.Primary().Thought)
	if thought == "" {
		return
	}
	thoughts.put(thoughtResponseKeyPrefix+result.ResponseID, thought)
}

// thoughtByCallID 根据工具调用 ID 取回同轮思考：先查按调用 ID 直接登记的条目，
// 再从 call_<responseID>_<序号> 反推响应 ID 取同轮思考
func thoughtByCallID(id string) string {
	if id == "" {
		return ""
	}
	if thought := thoughts.get("call:" + id); thought != "" {
		return thought
	}
	if responseID, ok := responseIDFromCallID(id); ok {
		return thoughts.get(thoughtResponseKeyPrefix + responseID)
	}
	return ""
}

const callIDPrefix = "call_"

// responseIDFromCallID 从 assignToolCallIDs 生成的调用 ID 反推响应 ID
func responseIDFromCallID(id string) (string, bool) {
	if !strings.HasPrefix(id, callIDPrefix) {
		return "", false
	}
	rest := strings.TrimPrefix(id, callIDPrefix)
	index := strings.LastIndex(rest, "_")
	if index <= 0 || index == len(rest)-1 {
		return "", false
	}
	for _, r := range rest[index+1:] {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return rest[:index], true
}

// rebuildThoughtBlock 把历史思考包裹为换号重建转录中的 <thought> 块，过长截断
func rebuildThoughtBlock(thought string) string {
	trimmed := strings.TrimSpace(thought)
	if trimmed == "" {
		return ""
	}
	if runes := []rune(trimmed); len(runes) > thoughtRebuildRunes {
		trimmed = string(runes[:thoughtRebuildRunes]) + "\n…"
	}
	return "<thought>\n" + trimmed + "\n</thought>"
}

// rebuildThoughtsForTurn 返回一轮 assistant 消息在换号重建时带入的思考：
// 优先取请求里客户端回传的思考原文，没有时按该轮工具调用 ID 从缓存取回同轮思考
func rebuildThoughtsForTurn(inline string, callIDs []string) string {
	if block := rebuildThoughtBlock(inline); block != "" {
		return block
	}
	for _, id := range callIDs {
		if block := rebuildThoughtBlock(thoughtByCallID(id)); block != "" {
			return block
		}
	}
	return ""
}

// thoughtEchoGuard 约束网页模型不要把转录里的历史思考块当成回答格式复述出来
const thoughtEchoGuard = "前文助手消息中形如 <thought>…</thought> 的内容是服务补充的历史内部思考，仅供理解上下文，不属于对话正文；回答中不要输出 <thought> 或 </thought> 标签，也不要复述这些内部思考。"

// withThoughtEchoGuard 在注入了历史思考的提示词末尾追加不复述思考块的约束
func withThoughtEchoGuard(suffix string, injected bool) string {
	if !injected {
		return suffix
	}
	if strings.TrimSpace(suffix) == "" {
		return "\n\n" + thoughtEchoGuard
	}
	return suffix + "\n\n" + thoughtEchoGuard
}

const (
	thoughtOpenTag  = "<thought>"
	thoughtCloseTag = "</thought>"
)

// stripLeadingThoughtEcho 去掉正文开头模仿历史思考格式输出的 <thought>…</thought> 块：
// 开头若只出现可能是 <thought> 前缀的部分文本，或思考块尚未闭合，pending 为 true，
// 调用方应扣住后续内容不发出；已确定不是回显或已剥完回显时返回清理后的正文
func stripLeadingThoughtEcho(text string) (cleaned string, pending bool) {
	rest := text
	stripped := false
	for {
		trimmed := strings.TrimLeftFunc(rest, unicode.IsSpace)
		if trimmed == "" {
			return "", true
		}
		if !strings.HasPrefix(trimmed, thoughtOpenTag) {
			if strings.HasPrefix(thoughtOpenTag, trimmed) {
				return "", true
			}
			if stripped {
				// 剥离过回显块后，去掉块后用于分隔的空行，正文从实际内容开始
				return trimmed, false
			}
			return rest, false
		}
		end := strings.Index(trimmed, thoughtCloseTag)
		if end < 0 {
			return "", true
		}
		rest = trimmed[end+len(thoughtCloseTag):]
		stripped = true
	}
}

// thoughtEchoFilter 在流式输出中扣住并剥离正文开头回显的历史思考块：
// 暂扣期间保留候选累计原文，避免丢失“仍在 <thought> 块内”的上下文
type thoughtEchoFilter struct {
	forwarded string
	pending   bool
}

// apply 用累计正文更新过滤状态并返回应转发的正文事件；ok 为 false 表示该片段暂不发送
func (f *thoughtEchoFilter) apply(candidate *CandidateOutput, event gemini.Event) (gemini.Event, bool) {
	cleaned, pending := stripLeadingThoughtEcho(candidate.Text)
	if pending {
		f.pending = true
		return gemini.Event{}, false
	}
	f.pending = false
	candidate.Text = cleaned
	if strings.HasPrefix(cleaned, f.forwarded) {
		delta := cleaned[len(f.forwarded):]
		f.forwarded = cleaned
		if delta == "" {
			return gemini.Event{}, false
		}
		return gemini.Event{Kind: gemini.EventText, Candidate: event.Candidate, Operation: gemini.SnapshotAppend, Delta: delta}, true
	}
	f.forwarded = cleaned
	return gemini.Event{Kind: gemini.EventText, Candidate: event.Candidate, Operation: gemini.SnapshotReplace, Snapshot: cleaned}, true
}

// finish 在流结束时处理仍未闭合的开头回显块：整体丢弃，避免残留到最终响应
func (f *thoughtEchoFilter) finish(candidate *CandidateOutput) {
	if f.pending {
		candidate.Text = ""
		f.pending = false
	}
}
