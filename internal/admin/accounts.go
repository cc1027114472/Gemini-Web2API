package admin

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
	"github.com/Mag1cFall/Gemini-Web2API/internal/chromeauth"
	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
	"github.com/gin-gonic/gin"
)

const (
	// browserSnapshotLifetime 是浏览器发现结果在服务端保留 Cookie 快照的有效期
	browserSnapshotLifetime = 10 * time.Minute
	// browserSnapshotLimit 是服务端同时保留的浏览器 Cookie 快照上限
	browserSnapshotLimit = 16
)

type browserSnapshot struct {
	cookies string
	expires time.Time
}

// browserSnapshots 在服务端短期保存浏览器读取到的 Google 域 Cookie，避免 Cookie 往返管理页
type browserSnapshots struct {
	mu      sync.Mutex
	entries map[string]browserSnapshot
}

// put 保存一份浏览器 Cookie 快照并返回随机引用令牌，同时清理已过期或超出上限的旧条目
func (store *browserSnapshots) put(cookies string, now time.Time) string {
	token := rand.Text()
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.entries == nil {
		store.entries = make(map[string]browserSnapshot)
	}
	for key, entry := range store.entries {
		if !now.Before(entry.expires) {
			delete(store.entries, key)
		}
	}
	for len(store.entries) >= browserSnapshotLimit {
		var oldestKey string
		var oldest time.Time
		for key, entry := range store.entries {
			if oldestKey == "" || entry.expires.Before(oldest) {
				oldestKey, oldest = key, entry.expires
			}
		}
		delete(store.entries, oldestKey)
	}
	store.entries[token] = browserSnapshot{cookies: cookies, expires: now.Add(browserSnapshotLifetime)}
	return token
}

// get 按引用令牌取出未过期的浏览器 Cookie 快照
func (store *browserSnapshots) get(token string, now time.Time) (string, bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	entry, ok := store.entries[token]
	if !ok {
		return "", false
	}
	if !now.Before(entry.expires) {
		delete(store.entries, token)
		return "", false
	}
	return entry.cookies, true
}

// accountView 是管理端返回的账号状态与首页读取的登录邮箱
type accountView struct {
	balancer.AccountStatus
	// Email 是首页 oPEP7c 给出的登录邮箱，账号尚未初始化时为空
	Email string `json:"email,omitempty"`
	// Abuse 是最近一次初始化读取的账号异常状态，尚未读取时为空
	Abuse *gemini.AbuseStatus `json:"abuse,omitempty"`
	// FixedProxyID 是账号固定代理命中代理池条目时的唯一标识，不在代理池中时为空
	FixedProxyID string `json:"fixed_proxy_id,omitempty"`
	// ProxyDisabled 表示账号不参与 API 调度，与 Antigravity-Manager 的反代禁用语义对齐
	ProxyDisabled bool `json:"proxy_disabled"`
}

// accountViews 返回全部账号的管理端状态
func (h *handler) accountViews() []accountView {
	return h.accountViewsFrom(h.Pool.Status())
}

func (h *handler) accountViewsFrom(pool balancer.PoolStatus) []accountView {
	accounts := pool.Accounts
	views := make([]accountView, len(accounts))
	for index, account := range accounts {
		views[index].AccountStatus = account
		views[index].ProxyDisabled = !account.Enabled
		var abuse *gemini.AbuseStatus
		if client := h.Pool.Client(account.AccountID); client != nil {
			views[index].Email = client.Email()
			abuse = client.AbuseStatus()
			views[index].Abuse = abuse
		}
		if account.Restricted || account.Forbidden || (abuse != nil && abuse.Restricted) {
			views[index].Forbidden = true
			views[index].ForbiddenReason = forbiddenReason(account.ForbiddenReason, account.LastError, abuse)
		}
		if h.Accounts != nil && account.FixedProxy != "" {
			views[index].FixedProxyID = h.Accounts.PoolProxyID(account.FixedProxy)
		}
	}
	return views
}

// forbiddenReason 生成账号受限原因，优先使用持久化原因，其次最近错误，最后使用 Google 异常状态码
func forbiddenReason(existing, lastError string, abuse *gemini.AbuseStatus) string {
	if strings.TrimSpace(existing) != "" {
		return existing
	}
	if strings.TrimSpace(lastError) != "" {
		return lastError
	}
	if abuse != nil && abuse.Restricted {
		if abuse.Code != 0 {
			return fmt.Sprintf("Google 账号受限（状态码 %d）", abuse.Code)
		}
		return "Google 账号受限"
	}
	return "账号当前不可用或无权限"
}

// usageSkipReason 返回单账号用量刷新被跳过的原因，空字符串表示可以刷新
func usageSkipReason(view accountView) string {
	if !view.Enabled {
		return "账号已停用"
	}
	if view.Forbidden {
		return "账号无权限，已跳过自动刷新"
	}
	switch view.State {
	case balancer.StateInitializing:
		return "账号初始化中"
	case balancer.StateAuthRequired:
		return "账号需要重新登录"
	case balancer.StateUnavailable:
		return "账号当前不可用"
	}
	return ""
}

// account 返回单个账号的状态
func (h *handler) account(id string) (accountView, bool) {
	for _, account := range h.accountViews() {
		if account.AccountID == id {
			return account, true
		}
	}
	return accountView{}, false
}

// respondAccount 返回账号最新状态，操作失败时返回 400 与原因
func (h *handler) respondAccount(c *gin.Context, id string, err error) {
	if err != nil {
		writeError(c, http.StatusBadRequest, "account_operation_failed", err.Error())
		return
	}
	account, ok := h.account(id)
	if !ok {
		writeError(c, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	c.JSON(http.StatusOK, gin.H{"account": account})
}

func (h *handler) updateAccount(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.account(id); !ok {
		writeError(c, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	var input struct {
		Enabled        *bool   `json:"enabled"`
		Proxy          *string `json:"proxy"`
		Timezone       *string `json:"timezone"`
		CustomLabel    *string `json:"custom_label"`
		MaxConcurrency *int    `json:"max_concurrency"`
	}
	if !bindJSON(c, &input) {
		return
	}
	var err error
	if input.Proxy != nil {
		err = h.Accounts.SetProxy(id, strings.TrimSpace(*input.Proxy))
	}
	if err == nil && input.Timezone != nil {
		err = h.Accounts.SetTimezone(id, strings.TrimSpace(*input.Timezone))
	}
	if err == nil && input.CustomLabel != nil {
		err = h.Accounts.SetCustomLabel(id, *input.CustomLabel)
	}
	if err == nil && input.MaxConcurrency != nil {
		err = h.Accounts.SetMaxConcurrency(id, *input.MaxConcurrency)
	}
	if err == nil && input.Enabled != nil {
		err = h.Accounts.SetEnabled(id, *input.Enabled)
	}
	h.respondAccount(c, id, err)
}

func (h *handler) reorderAccounts(c *gin.Context) {
	var input struct {
		AccountIDs []string `json:"account_ids"`
	}
	if !bindJSON(c, &input) {
		return
	}
	if err := h.Accounts.Reorder(input.AccountIDs); err != nil {
		writeError(c, http.StatusBadRequest, "account_operation_failed", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"accounts": h.accountViews()})
}

// updateAccountCookie 用粘贴的新 Cookie 就地更新指定账号的登录凭据，按原账号邮箱在多账号 Cookie 中核对会话并沿用原代理与停用状态
func (h *handler) updateAccountCookie(c *gin.Context) {
	id := c.Param("id")
	acc, ok := h.account(id)
	if !ok {
		writeError(c, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	var input struct {
		Cookies string `json:"cookies"`
	}
	if !bindJSON(c, &input) {
		return
	}
	cookies := strings.TrimSpace(input.Cookies)
	if cookies == "" {
		writeError(c, http.StatusBadRequest, "invalid_request", "cookies 不能为空")
		return
	}
	_, err := h.Accounts.UpdateAccountCookie(c.Request.Context(), id, acc.Email, cookies)
	h.respondAccount(c, id, err)
}

// exportAccountState 返回账号当前认证状态，供本地控制台在打开环境前回填最新会话而不需要 SSH
func (h *handler) exportAccountState(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.account(id); !ok {
		writeError(c, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	data, err := h.Accounts.ExportState(id)
	if err != nil {
		writeError(c, http.StatusNotFound, "account_not_found", logging.SanitizeError(err.Error()))
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", data)
}

func (h *handler) deleteAccount(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.account(id); !ok {
		writeError(c, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	if err := h.Accounts.Remove(id); err != nil {
		writeError(c, http.StatusInternalServerError, "account_operation_failed", err.Error())
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *handler) verifyAccount(c *gin.Context) {
	id := c.Param("id")
	if _, ok := h.account(id); !ok {
		writeError(c, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	h.respondAccount(c, id, h.Accounts.Verify(id))
}

// refreshUsage 重新读取一个账号的官网用量，账号停用、受限或尚未登录时返回 409
func (h *handler) refreshUsage(c *gin.Context) {
	id := c.Param("id")
	view, ok := h.account(id)
	if !ok {
		writeError(c, http.StatusNotFound, "account_not_found", "账号不存在")
		return
	}
	if reason := usageSkipReason(view); reason != "" {
		writeError(c, http.StatusConflict, "usage_skipped", reason)
		return
	}
	client := h.Pool.Client(id)
	if client == nil {
		writeError(c, http.StatusConflict, "account_not_ready", "账号未就绪")
		return
	}
	usage, err := client.FetchUsage(c.Request.Context())
	if err != nil {
		if errors.Is(err, gemini.ErrUsageUnavailable) {
			c.JSON(http.StatusOK, gin.H{"usage": nil})
			return
		}
		if gemini.IsForbiddenError(err) {
			reason := logging.SanitizeError(err.Error())
			if h.Accounts != nil {
				if setErr := h.Accounts.SetForbidden(id, true, reason); setErr != nil {
					logging.Warn(id, "保存账号无权限状态失败", "错误", setErr)
				}
			}
			writeError(c, http.StatusConflict, "usage_skipped", "账号无权限，已跳过自动刷新")
			return
		}
		writeError(c, http.StatusBadGateway, "usage_failed", logging.SanitizeError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{"usage": usage})
}

// refreshAccountsUsage 批量刷新指定账号的官网用量，account_ids 为空时刷新全部可刷新账号
func (h *handler) refreshAccountsUsage(c *gin.Context) {
	var input struct {
		AccountIDs []string `json:"account_ids"`
	}
	if !bindJSON(c, &input) {
		return
	}
	usage := h.Pool.RefreshUsage(c.Request.Context(), input.AccountIDs)
	h.recordForbidden(usage)
	c.JSON(http.StatusOK, usage)
}

// recordForbidden 把批量用量刷新中确认无权限的账号持久化为受限，后续自动刷新会跳过
func (h *handler) recordForbidden(usage balancer.PoolUsageStatus) {
	if h.Accounts == nil {
		return
	}
	for _, item := range usage.Accounts {
		if !item.Skipped || strings.TrimSpace(item.Error) == "" || (item.SkipReason != "forbidden" && item.SkipReason != "restricted") {
			continue
		}
		reason := strings.TrimSpace(item.Error)
		if err := h.Accounts.SetForbidden(item.AccountID, true, reason); err != nil {
			logging.Warn(item.AccountID, "保存账号无权限状态失败", "错误", err)
		}
	}
}

// exportedAccount 是批量导出的单个账号认证状态
type exportedAccount struct {
	AccountID string          `json:"account_id"`
	Email     string          `json:"email,omitempty"`
	State     json.RawMessage `json:"state"`
}

// exportAccounts 批量导出账号认证状态，account_ids 为空时导出全部账号
func (h *handler) exportAccounts(c *gin.Context) {
	var input struct {
		AccountIDs []string `json:"account_ids"`
	}
	if !bindJSON(c, &input) {
		return
	}
	views := h.accountViews()
	viewsByID := make(map[string]accountView, len(views))
	for _, view := range views {
		viewsByID[view.AccountID] = view
	}
	ids := input.AccountIDs
	if len(ids) == 0 {
		ids = make([]string, 0, len(views))
		for _, view := range views {
			ids = append(ids, view.AccountID)
		}
	}
	items := make([]exportedAccount, 0, len(ids))
	for _, id := range ids {
		view, ok := viewsByID[id]
		if !ok {
			continue
		}
		data, err := h.Accounts.ExportState(id)
		if err != nil {
			continue
		}
		items = append(items, exportedAccount{AccountID: id, Email: view.Email, State: json.RawMessage(data)})
	}
	c.JSON(http.StatusOK, gin.H{"accounts": items})
}

// chromeProfile 是本机 Chrome 中可导入的账号
type chromeProfile struct {
	ID          string `json:"id"`
	Profile     string `json:"profile"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Importable  bool   `json:"importable"`
	Imported    bool   `json:"imported"`
	Reason      string `json:"reason,omitempty"`
}

func (h *handler) chromeProfiles(c *gin.Context) {
	if !chromeauth.Supported {
		c.JSON(http.StatusOK, gin.H{"supported": false, "profiles": []chromeProfile{}})
		return
	}
	discovered, err := h.Accounts.ChromeAccounts()
	if err != nil {
		writeError(c, http.StatusInternalServerError, "chrome_unavailable", err.Error())
		return
	}
	profiles := make([]chromeProfile, 0, len(discovered))
	for _, account := range discovered {
		profiles = append(profiles, chromeProfile{
			ID: chromeauth.AccountID(account.Email), Profile: account.Profile, DisplayName: account.DisplayName,
			Email: account.Email, Importable: account.Importable, Imported: account.Imported, Reason: account.Reason,
		})
	}
	c.JSON(http.StatusOK, gin.H{"supported": true, "profiles": profiles})
}

// importChrome 在后台任务中逐个导入选中的本机 Chrome 账号，返回 202 与任务
func (h *handler) importChrome(c *gin.Context) {
	var input struct {
		Emails []string `json:"emails"`
		Proxy  string   `json:"proxy"`
	}
	if !bindJSON(c, &input) {
		return
	}
	if len(input.Emails) == 0 {
		writeError(c, http.StatusBadRequest, "invalid_request", "emails 不能为空")
		return
	}
	importAccount := h.Accounts.ChromeImporter(strings.TrimSpace(input.Proxy))
	task := h.tasks.start(c.Request.Context(), "chrome", input.Emails, func(ctx context.Context, index int) error {
		return importAccount(ctx, input.Emails[index])
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

// browserAddresses 扫描本机开启远程调试端口的浏览器地址
func (h *handler) browserAddresses(c *gin.Context) {
	addresses, err := h.Accounts.DebugBrowsers(c.Request.Context())
	if err != nil {
		writeError(c, http.StatusInternalServerError, "browser_scan_failed", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"addresses": nonNil(addresses)})
}

// discoverBrowser 经远程调试地址读取浏览器 Google 域 Cookie 并识别已登录账号，仅返回账号、浏览器信息与短期引用令牌
func (h *handler) discoverBrowser(c *gin.Context) {
	var input struct {
		Address string `json:"address"`
		Proxy   string `json:"proxy"`
	}
	if !bindJSON(c, &input) {
		return
	}
	address := strings.TrimSpace(input.Address)
	if address == "" {
		writeError(c, http.StatusBadRequest, "invalid_request", "address 不能为空")
		return
	}
	result, err := h.Accounts.DiscoverBrowser(c.Request.Context(), address, strings.TrimSpace(input.Proxy))
	if err != nil {
		writeError(c, http.StatusBadRequest, "browser_discover_failed", err.Error())
		return
	}
	token := h.snapshots.put(result.Cookies, time.Now())
	c.JSON(http.StatusOK, gin.H{
		"token":        token,
		"product":      result.Product,
		"device_bound": result.DeviceBound,
		"accounts":     result.Accounts,
	})
}

// cookieImportAccount 是浏览器导入与 Cookie 导入共用的目标账号项
type cookieImportAccount struct {
	Email    string `json:"email"`
	AuthUser int    `json:"auth_user"`
	// Timezone 是该账号绑定的 IANA 时区名，空值表示沿用本机时区
	Timezone string `json:"timezone,omitempty"`
	// ChromeMajor 是导入端浏览器的 Chrome 主版本，用于对齐账号的 UA 与 TLS 指纹，0 表示自动
	ChromeMajor int `json:"chrome_major,omitempty"`
}

// startCookieImportTask 启动批量 Cookie 导入任务并返回 202，浏览器导入与 Cookie 导入共用该入口
func (h *handler) startCookieImportTask(c *gin.Context, kind string, cookies string, proxy string, accounts []cookieImportAccount) {
	labels := make([]string, len(accounts))
	for index, account := range accounts {
		labels[index] = account.Email
	}
	proxy = strings.TrimSpace(proxy)
	task := h.tasks.start(c.Request.Context(), kind, labels, func(ctx context.Context, index int) error {
		account := accounts[index]
		_, err := h.Accounts.ImportCookie(ctx, cookies, account.Email, proxy, account.AuthUser, account.Timezone, account.ChromeMajor)
		return err
	})
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

// importBrowser 在后台任务中逐个导入从远程调试浏览器选中的账号，凭短期引用令牌取回服务端快照或按调试地址直接读取，返回 202 与任务
func (h *handler) importBrowser(c *gin.Context) {
	var input struct {
		Token    string                `json:"token"`
		Address  string                `json:"address"`
		Proxy    string                `json:"proxy"`
		Accounts []cookieImportAccount `json:"accounts"`
	}
	if !bindJSON(c, &input) {
		return
	}
	if len(input.Accounts) == 0 {
		writeError(c, http.StatusBadRequest, "invalid_request", "accounts 不能为空")
		return
	}
	var cookies string
	token := strings.TrimSpace(input.Token)
	switch {
	case token != "":
		var ok bool
		cookies, ok = h.snapshots.get(token, time.Now())
		if !ok {
			writeError(c, http.StatusBadRequest, "browser_snapshot_expired", "浏览器读取结果已过期，请重新读取账号")
			return
		}
	case strings.TrimSpace(input.Address) != "":
		browser, err := chromeauth.ReadBrowserCookies(c.Request.Context(), strings.TrimSpace(input.Address))
		if err != nil {
			writeError(c, http.StatusBadRequest, "browser_discover_failed", err.Error())
			return
		}
		cookies = browser.Cookies
	default:
		writeError(c, http.StatusBadRequest, "invalid_request", "token 或 address 不能为空")
		return
	}
	h.startCookieImportTask(c, "browser", cookies, input.Proxy, input.Accounts)
}

// discoverCookie 识别 Cookie 中各会话登录的账号
func (h *handler) discoverCookie(c *gin.Context) {
	var input struct {
		Cookies string `json:"cookies"`
		Proxy   string `json:"proxy"`
	}
	if !bindJSON(c, &input) {
		return
	}
	found, err := h.Accounts.DiscoverCookie(c.Request.Context(), input.Cookies, strings.TrimSpace(input.Proxy))
	if err != nil {
		writeError(c, http.StatusBadRequest, "cookie_discover_failed", err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"accounts": found, "device_bound": chromeauth.HasDeviceBoundCookie(input.Cookies)})
}

// importCookie 在后台任务中逐个导入 Cookie 中选中会话的账号，账号 ID 取自邮箱，返回 202 与任务
func (h *handler) importCookie(c *gin.Context) {
	var input struct {
		Cookies  string                `json:"cookies"`
		Proxy    string                `json:"proxy"`
		Accounts []cookieImportAccount `json:"accounts"`
	}
	if !bindJSON(c, &input) {
		return
	}
	if len(input.Accounts) == 0 {
		writeError(c, http.StatusBadRequest, "invalid_request", "accounts 不能为空")
		return
	}
	h.startCookieImportTask(c, "cookie", input.Cookies, input.Proxy, input.Accounts)
}
