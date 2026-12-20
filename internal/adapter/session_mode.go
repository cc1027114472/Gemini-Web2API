package adapter

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/tokencount"
)

// 自动会话模式下的默认参数：绑定账号短暂繁忙或短冷却时先等待，超时后才换号重建；
// 工具循环的连续请求加入轻微随机间隔，避免毫秒级机器连击。
const (
	defaultStickyWaitTimeout = 20 * time.Second
	defaultRebuildMaxTokens  = 60000
	stickyJitterMin          = 300 * time.Millisecond
	stickyJitterMax          = 1200 * time.Millisecond
)

var (
	stickyWaitTimeout atomic.Int64
	stickyJitter      atomic.Bool
	rebuildMaxTokens  atomic.Int64
)

func init() {
	stickyWaitTimeout.Store(int64(defaultStickyWaitTimeout))
	stickyJitter.Store(true)
	rebuildMaxTokens.Store(defaultRebuildMaxTokens)
}

// SetStickyWaitTimeout 设置绑定账号繁忙或短冷却时的最长等待时间；不大于 0 时立即换号
func SetStickyWaitTimeout(timeout time.Duration) {
	if timeout < 0 {
		timeout = 0
	}
	stickyWaitTimeout.Store(int64(timeout))
}

// SetStickyJitter 设置同会话续接请求之间的轻量随机间隔
func SetStickyJitter(enabled bool) {
	stickyJitter.Store(enabled)
}

// SetRebuildMaxTokens 设置换号重建时单次提示词的安全 token 预算；不大于 0 时不裁剪
func SetRebuildMaxTokens(tokens int) {
	if tokens < 0 {
		tokens = 0
	}
	rebuildMaxTokens.Store(int64(tokens))
}

func stickyWaitDuration() time.Duration {
	return time.Duration(stickyWaitTimeout.Load())
}

func stickyJitterEnabled() bool {
	return stickyJitter.Load()
}

func rebuildTokenBudget() int {
	return int(rebuildMaxTokens.Load())
}

// autoStickySession 判定请求是否进入编程/多轮粘性会话：带显式会话标识、有历史、带工具或显式要求思考都锁定原账号，
// 否则视为无状态单轮 API 请求，按普通轮询选号并只在内存保留短期快照以便下一轮升级为粘性
func autoStickySession(sessionKey string, fullHistory bool, hasTools bool, explicitThinking bool) bool {
	return sessionKey != "" || fullHistory || hasTools || explicitThinking
}

// stickySessionKey 标记本轮请求属于编程/多轮会话，需要账号粘性与网页会话续接，而不是普通 API 单轮请求
type stickySessionKey struct{}

func withStickySession(ctx context.Context, sticky bool) context.Context {
	if !sticky {
		return context.WithValue(ctx, stickySessionKey{}, false)
	}
	return context.WithValue(ctx, stickySessionKey{}, true)
}

func requestIsStickySession(ctx context.Context) bool {
	value, _ := ctx.Value(stickySessionKey{}).(bool)
	return value
}

// stickyAffinityKey 标记账号亲和必须保持：绑定账号忙或短冷却时先等待，不可用时才换号重建
type stickyAffinityKey struct{}

func withStickyAffinity(ctx context.Context) context.Context {
	return context.WithValue(ctx, stickyAffinityKey{}, true)
}

func requestStickyAffinity(ctx context.Context) bool {
	value, _ := ctx.Value(stickyAffinityKey{}).(bool)
	return value
}

// limitRebuildTurns 在换号重建时把完整历史裁剪到安全预算内：先整轮丢弃最旧的对话轮次，
// 仍然超出预算时再把较大的旧轮次（通常是早期工具结果）首尾保留、中间折叠，保留最近的用户请求不受影响
func limitRebuildTurns(turns []transcriptTurn, suffix string, limit int) []transcriptTurn {
	if limit <= 0 || len(turns) == 0 {
		return turns
	}
	tokens := tokencount.Content(renderTranscript(turns, suffix))
	start := 0
	for start < len(turns) && turns[start].Role == "system" {
		start++
	}
	for tokens > limit {
		end := start + 1
		for end < len(turns) && turns[end].Role != "user" {
			end++
		}
		if end >= len(turns) {
			break
		}
		for _, turn := range clientTurns(turns[start:end]) {
			tokens -= tokencount.Text(transcriptBlock(turn))
		}
		turns = slices.Delete(turns, start, end)
	}
	for tokens > limit {
		index, largest := -1, 0
		for i := start; i < len(turns)-1; i++ {
			if turns[i].Role == "system" {
				continue
			}
			size := tokencount.Text(transcriptBlock(turns[i]))
			if size > largest {
				index, largest = i, size
			}
		}
		if index < 0 || largest < 400 {
			break
		}
		folded := foldMiddleText(turns[index].Text)
		if folded == turns[index].Text {
			break
		}
		turns[index].Text = folded
		tokens = tokencount.Content(renderTranscript(turns, suffix))
	}
	return turns
}

// foldMiddleText 把过长文本折成前后各一半，避免单个历史工具结果撑爆重建提示词
func foldMiddleText(text string) string {
	runes := []rune(text)
	if len(runes) < 200 {
		return text
	}
	half := len(runes) / 2
	const marker = "\n[...已折叠...]\n"
	return string(runes[:half]) + marker + string(runes[len(runes)-half:])
}

// withLockedAccount 按候选会话键查找仍有效的账号绑定，并标记为强亲和：命中时本轮请求必须先留在原账号，
// 原账号繁忙或短冷却时等待，不能立即换号；候选键优先最近一轮工具调用对应键，其次尾部指纹键
func withLockedAccount(ctx context.Context, pool *balancer.AccountPool, keys ...string) context.Context {
	for _, key := range keys {
		if key != "" && pool.SessionBound(key) {
			return withStickyAffinity(withAccountAffinity(ctx, key))
		}
	}
	return ctx
}
