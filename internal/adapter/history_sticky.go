package adapter

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 客户端每轮会变化的计费/统计伪头与工具身份行：它们不参与历史会话键，
// 否则系统指令每轮微变都会让续接键失配，已登记的原生网页会话被丢掉
var (
	historyNoiseBilling = regexp.MustCompile(`(?i)^x-[a-z0-9_-]*billing[a-z0-9_-]*:`)
	historyNoiseMeta    = regexp.MustCompile(`(?i)cc_version|cc_entrypoint|cc_workload|cc_is_subagent|cc_prev_req|cc_prompt_id|cc_turn_origin|cch=`)
	historyNoiseAlias   = regexp.MustCompile(`(?i)^(?:x-opencode|x-omp)-|you are claude code, anthropic's official cli for claude`)
)

// sanitizeHistoryText 从系统指令与消息文本中剥离每轮变化的伪头行，仅用于计算历史会话键，
// 不改变发送给上游的提示词；被剥离的只是客户端侧的头信息镜像，不携带对话内容
func sanitizeHistoryText(text string) string {
	if text == "" {
		return text
	}
	lower := strings.ToLower(text)
	if !strings.Contains(lower, "x-") && !strings.Contains(lower, "you are claude code") {
		return text
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	changed := false
	for _, line := range lines {
		trimmed := strings.ToLower(strings.TrimSpace(line))
		if historyNoiseBilling.MatchString(trimmed) ||
			((strings.HasPrefix(trimmed, "x-") || strings.HasPrefix(trimmed, "cc_") || strings.HasPrefix(trimmed, "cch=")) && historyNoiseMeta.MatchString(trimmed)) ||
			historyNoiseAlias.MatchString(trimmed) {
			changed = true
			continue
		}
		kept = append(kept, line)
	}
	if !changed {
		return text
	}
	return strings.Join(kept, "\n")
}

const (
	toolSessionTTL     = 2 * time.Hour
	toolSessionEntries = 4096
)

type toolSessionEntry struct {
	keys      []string
	expiresAt time.Time
}

var toolSessions = struct {
	mu      sync.Mutex
	entries map[string]toolSessionEntry
}{entries: make(map[string]toolSessionEntry)}

// rememberToolSessions 登记工具调用 ID 到候选会话键的粘性映射：下一轮请求只要带回上一轮
// 网关签发的调用 ID，即使系统指令或工具定义发生变化，也能定位到原会话与原账号
func rememberToolSessions(calls []ToolCall, keys []string) {
	if len(calls) == 0 || len(keys) == 0 {
		return
	}
	now := time.Now()
	entry := toolSessionEntry{keys: append([]string(nil), keys...), expiresAt: now.Add(toolSessionTTL)}
	toolSessions.mu.Lock()
	defer toolSessions.mu.Unlock()
	entries := make(map[string]toolSessionEntry, len(toolSessions.entries)+len(calls))
	for callID, item := range toolSessions.entries {
		if now.After(item.expiresAt) {
			continue
		}
		entries[callID] = item
	}
	added := false
	for _, call := range calls {
		if call.ID == "" {
			continue
		}
		if _, exists := entries[call.ID]; exists && entry.keys[0] == entries[call.ID].keys[0] {
			continue
		}
		entries[call.ID] = entry
		added = true
	}
	if !added {
		toolSessions.entries = entries
		return
	}
	for len(entries) > toolSessionEntries {
		oldestKey := ""
		var oldest time.Time
		for callID, item := range entries {
			if oldestKey == "" || item.expiresAt.Before(oldest) {
				oldestKey, oldest = callID, item.expiresAt
			}
		}
		delete(entries, oldestKey)
	}
	toolSessions.entries = entries
}

// toolSessionKey 根据请求中带回的工具调用 ID 找已登记的会话键，并确认该键仍有会话状态；
// 请求按时间顺序携带历史，从最后的调用 ID 往前找，优先最近一轮签发的调用 ID，避免回到旧一轮的快照
func toolSessionKey(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	now := time.Now()
	for index := len(ids) - 1; index >= 0; index-- {
		id := ids[index]
		if id == "" {
			continue
		}
		toolSessions.mu.Lock()
		entry, ok := toolSessions.entries[id]
		if ok && now.After(entry.expiresAt) {
			delete(toolSessions.entries, id)
			ok = false
		}
		toolSessions.mu.Unlock()
		if !ok {
			continue
		}
		for _, key := range entry.keys {
			if _, _, _, exists := conversations.get(key); exists {
				return key
			}
		}
	}
	return ""
}

// toolCallIDsKey 携带当前请求历史里回传的工具调用与结果 ID
type toolCallIDsKey struct{}

// withToolCallIDs 记录请求历史里的调用 ID：本轮成功后这些 ID 也会刷新指向新会话键
func withToolCallIDs(ctx context.Context, ids []string) context.Context {
	if len(ids) == 0 {
		return ctx
	}
	return context.WithValue(ctx, toolCallIDsKey{}, append([]string(nil), ids...))
}

func requestToolCallIDs(ctx context.Context) []string {
	ids, _ := ctx.Value(toolCallIDsKey{}).([]string)
	return ids
}

// rememberRequestToolSessions 把请求历史中回传的调用 ID 刷新指向本轮会话键：
// 换号重建或历史键变化后，旧轮次的调用 ID 不会再把这些请求拉回旧账号的旧快照
func rememberRequestToolSessions(ctx context.Context, keys []string) {
	ids := requestToolCallIDs(ctx)
	if len(ids) == 0 || len(keys) == 0 {
		return
	}
	calls := make([]ToolCall, 0, len(ids))
	for _, id := range ids {
		if id != "" {
			calls = append(calls, ToolCall{ID: id})
		}
	}
	rememberToolSessions(calls, keys)
}

// clearToolSessions 清空工具调用粘性索引，仅供测试隔离全局状态
func clearToolSessions() {
	toolSessions.mu.Lock()
	defer toolSessions.mu.Unlock()
	toolSessions.entries = make(map[string]toolSessionEntry)
}
