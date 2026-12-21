package adapter

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/Mag1cFall/Gemini-Web2API/internal/requestdb"
	"golang.org/x/sync/semaphore"
)

// conversationRegistry 保存不可变响应快照和线性会话锁，配置账本库后会话写入 sessions 表并在重启后恢复
type conversationRegistry struct {
	states map[string]conversationEntry
	locks  map[string]*conversationLock
	ttl    time.Duration
	lastGC time.Time
	store  *requestdb.Store
	// temporary 为不写入网页历史的账号以普通会话发送的会话，键为 CID，不再被续接后从网页历史删除
	temporary map[string]temporaryChat
	// active 记录正在处理中的 CID 引用计数，定时清理跳过进行中的会话
	active map[string]int
	// lastRequests 记录同一 CID 最近一次请求结束时间，用于给连续续接请求加入轻量随机间隔
	lastRequests map[string]time.Time
	mu           sync.Mutex
}

// temporaryChat 是待删除的网页会话所属账号、模型信息与最近一次生成结束的时间
type temporaryChat struct {
	accountID string
	mode      int
	variant   string
	level     gemini.ThinkingLevel
	touched   time.Time
	retries   int
}

type conversationEntry struct {
	snapshot      gemini.ConversationSnapshot
	accountID     string
	contextTokens int
	expiresAt     time.Time
	model         string
	lastUsed      time.Time
}

type conversationLock struct {
	slot *semaphore.Weighted
	refs int
}

var conversations = conversationRegistry{
	states:       make(map[string]conversationEntry),
	locks:        make(map[string]*conversationLock),
	ttl:          30 * time.Minute,
	temporary:    make(map[string]temporaryChat),
	active:       make(map[string]int),
	lastRequests: make(map[string]time.Time),
}

// continueSession 是设置页的续接官网会话开关，关闭时每个请求新建网页会话
var continueSession atomic.Bool

// SetContinueSession 设置续接官网会话开关
func SetContinueSession(enabled bool) {
	continueSession.Store(enabled)
}

// ConfigureSessionTTL 设置显式会话状态的有效期
func ConfigureSessionTTL(ttl time.Duration) {
	conversations.mu.Lock()
	defer conversations.mu.Unlock()
	conversations.ttl = ttl
}

func (r *conversationRegistry) get(key string) (*gemini.ConversationState, string, int, bool) {
	if key == "" {
		return nil, "", 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.states[key]
	if !ok || time.Now().After(entry.expiresAt) {
		delete(r.states, key)
		return nil, "", 0, false
	}
	entry.expiresAt = time.Now().Add(r.ttl)
	entry.lastUsed = time.Now()
	r.states[key] = entry
	return gemini.NewConversationStateFrom(entry.snapshot), entry.accountID, entry.contextTokens, true
}

// isLatest 判断快照是否为其网页会话中最新一轮的回答
func (r *conversationRegistry) isLatest(snapshot gemini.ConversationSnapshot) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	latest, ok := r.states[snapshot.CID]
	return !ok || latest.snapshot.RCID == snapshot.RCID
}

func (r *conversationRegistry) put(state *gemini.ConversationState, accountID string, contextTokens int, model string, keys ...string) {
	r.mu.Lock()
	now := time.Now()
	r.cleanupLocked(now)
	entry := conversationEntry{
		snapshot: state.Snapshot(), accountID: accountID, contextTokens: contextTokens, expiresAt: now.Add(r.ttl), model: model, lastUsed: now,
	}
	for _, key := range keys {
		if key != "" {
			r.states[key] = entry
		}
	}
	store := r.store
	_, temporary := r.temporary[entry.snapshot.CID]
	r.mu.Unlock()
	if temporary {
		return
	}
	sessions := make([]requestdb.StoredSession, 0, len(keys))
	for _, key := range keys {
		if key != "" {
			sessions = append(sessions, requestdb.StoredSession{
				Key: key, CID: entry.snapshot.CID, RID: entry.snapshot.RID, RCID: entry.snapshot.RCID, Token: entry.snapshot.Token,
				ModelMode: entry.snapshot.ModelMode, Turns: entry.snapshot.Turns, Account: accountID, ContextTokens: contextTokens, ExpiresAt: entry.expiresAt, Model: model,
			})
		}
	}
	store.SaveSessions(sessions)
}

// drop 丢弃会话键对应的内存状态，用于显式会话在绑定账号不可用或变化后按完整历史重建网页会话；
// 持久化账本里的旧记录会被新会话覆盖，重启后即便恢复旧记录也会再次触发重建并改绑
func (r *conversationRegistry) drop(key string) {
	if key == "" {
		return
	}
	r.mu.Lock()
	delete(r.states, key)
	r.mu.Unlock()
}

// markTemporary 登记一个结束生成后需要从网页历史删除的会话
func (r *conversationRegistry) markTemporary(snapshot gemini.ConversationSnapshot, accountID string) {
	r.markTemporaryChat(snapshot, accountID, "", 0)
}

// markTemporaryChat 登记一个结束生成后需要从网页历史删除的会话，同一 CID 再次登记时保留已有的非零模型信息
func (r *conversationRegistry) markTemporaryChat(snapshot gemini.ConversationSnapshot, accountID string, variant string, level gemini.ThinkingLevel) {
	if snapshot.CID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.temporary[snapshot.CID]
	mode := snapshot.ModelMode
	if mode == 0 {
		mode = existing.mode
	}
	if variant == "" {
		variant = existing.variant
	}
	if level == 0 {
		level = existing.level
	}
	r.temporary[snapshot.CID] = temporaryChat{
		accountID: accountID,
		mode:      mode,
		variant:   variant,
		level:     level,
		touched:   time.Now(),
	}
}

// retainTemporary 把已被多轮续接的临时会话转为正式会话：不再从网页历史删除，并按普通会话持久化
func (r *conversationRegistry) retainTemporary(cid string) {
	if cid == "" {
		return
	}
	r.mu.Lock()
	delete(r.temporary, cid)
	r.mu.Unlock()
}

// markRequest 记录同一 CID 最近一次请求结束时间
func (r *conversationRegistry) markRequest(cid string) {
	if cid == "" {
		return
	}
	r.mu.Lock()
	if r.lastRequests == nil {
		r.lastRequests = make(map[string]time.Time)
	}
	r.lastRequests[cid] = time.Now()
	r.mu.Unlock()
}

// waitJitter 在同 CID 连续续接请求间隔不足 300–1200ms 内的随机值时短暂等待，模拟正常对话节奏
func (r *conversationRegistry) waitJitter(ctx context.Context, cid string) error {
	if !stickyJitterEnabled() || cid == "" {
		return nil
	}
	r.mu.Lock()
	last := r.lastRequests[cid]
	r.mu.Unlock()
	if last.IsZero() {
		return nil
	}
	window := int64(stickyJitterMax - stickyJitterMin)
	target := stickyJitterMin + time.Duration(rand.Int64N(window+1))
	wait := target - time.Since(last)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// isTemporary 报告会话是否已登记为待删除的临时普通会话
func (r *conversationRegistry) isTemporary(cid string) bool {
	if cid == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.temporary[cid]
	return ok
}

// hold 标记 CID 正有生成请求使用，返回的释放函数在请求退出时递减引用计数
func (r *conversationRegistry) hold(cid string) func() {
	if cid == "" {
		return func() {}
	}
	r.mu.Lock()
	if r.active == nil {
		r.active = make(map[string]int)
	}
	r.active[cid]++
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		if r.active[cid] <= 1 {
			delete(r.active, cid)
		} else {
			r.active[cid]--
		}
		r.mu.Unlock()
	}
}

// takeTemporary 取出不再被续接的待删除会话：生成结束超过一分钟、没有进行中的请求且没有未过期的续接条目指向它，all 为真时取出全部
func (r *conversationRegistry) takeTemporary(now time.Time, all bool) map[string]temporaryChat {
	r.mu.Lock()
	defer r.mu.Unlock()
	live := make(map[string]bool)
	for _, entry := range r.states {
		if now.Before(entry.expiresAt) {
			live[entry.snapshot.CID] = true
		}
	}
	taken := make(map[string]temporaryChat)
	for cid, chat := range r.temporary {
		if all || !live[cid] && r.active[cid] == 0 && now.Sub(chat.touched) > time.Minute {
			taken[cid] = chat
			delete(r.temporary, cid)
		}
	}
	return taken
}

// deleteChats 按官网侧栏删除流程从各会话所属账号的网页历史中删除会话（GzXR5e、qWymEb 及关联异步任务的 Q4Gw3c），非退出清理遇临时错误时最多重试三次
func deleteChats(ctx context.Context, pool *balancer.AccountPool, chats map[string]temporaryChat, retryOnFailure bool) {
	for cid, chat := range chats {
		client := pool.Client(chat.accountID)
		if client == nil {
			continue
		}
		if err := client.DeleteConversation(ctx, cid, chat.mode, chat.variant, chat.level); err != nil {
			logging.Warn(chat.accountID, "删除网页会话失败", "会话", cid, "错误", err)
			if retryOnFailure && ctx.Err() == nil && chat.retries < 3 {
				conversations.mu.Lock()
				if _, exists := conversations.temporary[cid]; !exists {
					chat.retries++
					chat.touched = time.Now()
					conversations.temporary[cid] = chat
				}
				conversations.mu.Unlock()
			}
			continue
		}
		logging.Info(chat.accountID, "已删除网页会话", "会话", cid)
	}
}

// CleanupTemporaryChats 每分钟从网页历史删除不再被续接的临时会话，直到 ctx 结束
func CleanupTemporaryChats(ctx context.Context, pool *balancer.AccountPool) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			deleteChats(ctx, pool, conversations.takeTemporary(now, false), true)
		}
	}
}

// DeleteTemporaryChats 从网页历史删除全部临时会话，服务停止时调用
func DeleteTemporaryChats(ctx context.Context, pool *balancer.AccountPool) {
	deleteChats(ctx, pool, conversations.takeTemporary(time.Now(), true), false)
}

// configureCooldownStore 让账号与模型冷却写入账本库，并恢复上次运行保存的未结束冷却
func configureCooldownStore(pool *balancer.AccountPool, store *requestdb.Store) {
	stored, err := store.Cooldowns(context.Background(), time.Now())
	if err != nil {
		logging.Warn(logging.SourceService, "读取冷却失败", "错误", err)
	}
	cooldowns := make([]balancer.Cooldown, 0, len(stored))
	for _, value := range stored {
		cooldowns = append(cooldowns, balancer.Cooldown{Account: value.Account, Model: value.Model, Until: value.Until, Reason: value.Reason})
	}
	pool.RestoreCooldowns(cooldowns)
	pool.OnCooldownChange(func(cooldowns []balancer.Cooldown) {
		values := make([]requestdb.StoredCooldown, 0, len(cooldowns))
		for _, value := range cooldowns {
			values = append(values, requestdb.StoredCooldown{Account: value.Account, Model: value.Model, Until: value.Until, Reason: value.Reason})
		}
		if err := store.SaveCooldowns(context.Background(), values); err != nil {
			logging.Warn(logging.SourceService, "保存冷却失败", "错误", err)
		}
	})
	if len(cooldowns) > 0 {
		logging.Info(logging.SourceService, "恢复冷却", "数量", len(cooldowns))
	}
}

// configureSessionStore 让会话登记写入账本库，并恢复上次运行保存的未过期会话
func configureSessionStore(pool *balancer.AccountPool, store *requestdb.Store) {
	conversations.mu.Lock()
	conversations.store = store
	conversations.mu.Unlock()
	if !continueSession.Load() {
		return
	}
	sessions, err := store.Sessions(context.Background(), time.Now())
	if err != nil {
		logging.Warn(logging.SourceService, "读取会话失败", "错误", err)
		return
	}
	conversations.mu.Lock()
	for _, session := range sessions {
		conversations.states[session.Key] = conversationEntry{
			snapshot: gemini.ConversationSnapshot{
				CID: session.CID, RID: session.RID, RCID: session.RCID, Token: session.Token, ModelMode: session.ModelMode, Turns: session.Turns,
			},
			accountID: session.Account, contextTokens: session.ContextTokens, expiresAt: session.ExpiresAt,
			model: session.Model, lastUsed: time.Now(),
		}
	}
	conversations.mu.Unlock()
	if len(sessions) > 0 {
		logging.Info(logging.SourceService, "恢复会话", "数量", len(sessions))
		go bindRestoredSessions(pool, sessions)
	}
}

// bindRestoredSessions 在所属账号的客户端创建后把恢复的会话绑定回该账号，会话到期后不再等待
func bindRestoredSessions(pool *balancer.AccountPool, sessions []requestdb.StoredSession) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for len(sessions) > 0 {
		now := time.Now()
		pending := sessions[:0]
		for _, session := range sessions {
			switch {
			case now.After(session.ExpiresAt):
			case pool.Client(session.Account) != nil:
				pool.BindSession(session.Key, session.Account)
			default:
				pending = append(pending, session)
			}
		}
		sessions = pending
		if len(sessions) > 0 {
			<-ticker.C
		}
	}
}

// acquire 在请求生命周期内取得线性会话的独占权
func (r *conversationRegistry) acquire(ctx context.Context, key string) (func(), error) {
	if key == "" {
		return func() {}, nil
	}

	r.mu.Lock()
	lock := r.locks[key]
	if lock == nil {
		lock = &conversationLock{slot: semaphore.NewWeighted(1)}
		r.locks[key] = lock
	}
	lock.refs++
	r.mu.Unlock()

	releaseReference := func() {
		r.mu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(r.locks, key)
		}
		r.mu.Unlock()
	}
	if err := lock.slot.Acquire(ctx, 1); err != nil {
		releaseReference()
		return nil, err
	}
	return func() {
		lock.slot.Release(1)
		releaseReference()
	}, nil
}

func (r *conversationRegistry) cleanupLocked(now time.Time) {
	if !r.lastGC.IsZero() && now.Sub(r.lastGC) < time.Minute {
		return
	}
	for key, entry := range r.states {
		if now.After(entry.expiresAt) {
			delete(r.states, key)
		}
	}
	for cid, at := range r.lastRequests {
		if now.Sub(at) > time.Hour {
			delete(r.lastRequests, cid)
		}
	}
	r.lastGC = now
	if store := r.store; store != nil {
		go func() {
			if err := store.PruneSessions(context.Background(), now); err != nil {
				logging.Warn(logging.SourceService, "清理会话失败", "错误", err)
			}
		}()
	}
}

// continuationInputError 返回续接官网会话开关关闭时请求所带扩展续接输入的错误，fields 依次为输入名称与值，开关打开或输入都为空时为 nil
func continuationInputError(fields ...string) error {
	if continueSession.Load() {
		return nil
	}
	for index := 0; index+1 < len(fields); index += 2 {
		if fields[index+1] != "" {
			return fmt.Errorf("%s 需要续接官网会话：在设置中打开“续接官网会话”（GEMINI_CONTINUE_SESSION=true），或每轮发送完整对话", fields[index])
		}
	}
	return nil
}

// conversationKey 返回请求续接的网页会话键，续接官网会话开关关闭时为空
func conversationKey(previousResponseID string, conversationID string, headerValue string) string {
	if !continueSession.Load() {
		return ""
	}
	if previousResponseID != "" {
		return previousResponseID
	}
	if conversationID != "" {
		return conversationID
	}
	return headerValue
}
