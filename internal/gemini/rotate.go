package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	http "github.com/bogdanfinn/fhttp"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/Mag1cFall/Gemini-Web2API/internal/logging"
)

const (
	// endpointRotateCookies 是轮换页脚本调用的 Cookie 轮换接口
	endpointRotateCookies = "https://accounts.google.com/RotateCookies"
	// endpointRotateCookiesPage 是官网首页嵌入的 Cookie 轮换页
	endpointRotateCookiesPage = "https://accounts.google.com/RotateCookiesPage?og_pid=658&rot=3&origin=https%3A%2F%2Fgemini.google.com&exp_id=0"
	// defaultRotationInterval 是取得轮换页参数前使用的轮换间隔
	defaultRotationInterval = 600 * time.Second
	// minRotationInterval 是轮换页接受的最短轮换间隔
	minRotationInterval = 60 * time.Second
	// endpointListAccounts 是 Chrome 浏览器进程读取 Cookie 中账号登录态的接口
	endpointListAccounts = "https://accounts.google.com/ListAccounts?gpsia=1&source=ChromiumBrowser&json=standard&laf=b64bin"
)

// rotationInitPattern 匹配轮换页脚本的 init(会话值, og_pid, 字段 3, 字段 4, 间隔秒数)
var rotationInitPattern = regexp.MustCompile(`init\('(-?\d+)',\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)\s*\)`)

// rotationPageHeaderOrder 是 Chrome 稳定版加载轮换页 iframe 的请求头顺序
var rotationPageHeaderOrder = []string{
	"sec-ch-ua", "sec-ch-ua-mobile", "sec-ch-ua-full-version", "sec-ch-ua-arch",
	"sec-ch-ua-platform", "sec-ch-ua-platform-version", "sec-ch-ua-model", "sec-ch-ua-bitness",
	"sec-ch-ua-wow64", "sec-ch-ua-full-version-list", "sec-ch-ua-form-factors",
	"upgrade-insecure-requests", "user-agent", "accept",
	"x-browser-channel", "x-browser-year", "x-browser-validation", "x-browser-copyright", "x-client-data", "x-sec-ch-ua-not-a-border",
	"sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest", "referer",
	"accept-encoding", "accept-language", "cookie", "priority",
}

// rotateHeaderOrder 是 Chrome 稳定版轮换页 RotateCookies 请求的请求头顺序
var rotateHeaderOrder = []string{
	"content-length", "pragma", "cache-control", "sec-ch-ua-full-version-list", "sec-ch-ua-platform",
	"sec-ch-ua", "sec-ch-ua-bitness", "sec-ch-ua-model", "sec-ch-ua-mobile", "sec-ch-ua-form-factors",
	"sec-ch-ua-wow64", "sec-ch-ua-arch", "sec-ch-ua-full-version", "user-agent", "content-type",
	"sec-ch-ua-platform-version", "accept", "origin",
	"x-browser-channel", "x-browser-year", "x-browser-validation", "x-browser-copyright", "x-client-data", "x-sec-ch-ua-not-a-border",
	"sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest", "referer",
	"accept-encoding", "accept-language", "cookie", "priority",
}

// listAccountsHeaderOrder 是 Chrome 稳定版浏览器进程 ListAccounts 请求的请求头顺序
var listAccountsHeaderOrder = []string{
	"content-length", "origin", "content-type", "sec-fetch-site", "sec-fetch-mode", "sec-fetch-dest",
	"user-agent", "accept-encoding", "accept-language", "cookie", "priority",
}

// cookieRotation 是轮换页 init 给出的 RotateCookies 正文与当前轮换间隔
type cookieRotation struct {
	body     string
	interval time.Duration
}

// CookieRotator 以官网轮换页的方式为一个账号轮换 Cookie，同一时间只由一个调用方使用
type CookieRotator struct {
	client       *Client
	rotation     *cookieRotation
	nextRotateAt time.Time
}

// NewCookieRotator 创建账号的 Cookie 轮换器
func NewCookieRotator(client *Client) *CookieRotator {
	return &CookieRotator{client: client}
}

// Rotate 对齐真实挂机浏览器标签页：按服务端间隔仅轮换 __Secure-1PSIDTS 并经 ListAccounts 确认会话有效，不再定期整页重读 /app 或查额度；仅在会话失效且账号带续签材料时续签并重读首页参数
func (r *CookieRotator) Rotate(ctx context.Context) (time.Duration, error) {
	return r.rotateSession(ctx)
}

// rotateSession 在账号请求槽内按各自到期时间刷新设备绑定 Cookie 与轮换页 Cookie，仅在会话失效续签后重读首页参数，返回下次等待时间
func (r *CookieRotator) rotateSession(ctx context.Context) (time.Duration, error) {
	c := r.client
	release, err := c.AcquireRequest(ctx)
	if err != nil {
		return r.interval(), err
	}
	defer release()

	var boundWait time.Duration
	if c.rotateBound != nil {
		if boundWait, err = c.rotateBound(ctx, c.cookieSnapshot, c.sendBound); err != nil {
			return max(boundWait, minRotationInterval), err
		}
	}
	now := time.Now()
	if !r.nextRotateAt.IsZero() && now.Before(r.nextRotateAt) {
		wait := r.nextRotateAt.Sub(now)
		if boundWait > 0 && boundWait < wait {
			wait = boundWait
		}
		return max(wait, minRotationInterval), nil
	}

	version := c.cookieVersion.Load()
	err = r.rotate(ctx)
	if err == nil {
		wait := r.scheduleNext(time.Now(), boundWait)
		listed, signedIn, err := c.listAccountsSignedIn(ctx)
		if err != nil {
			return wait, err
		}
		if signedIn || !listed {
			return wait, nil
		}
		if c.refresh == nil {
			return wait, retryableProtocolError(ErrSignedOut.Error(), ErrSignedOut)
		}
	} else if !isAuthenticationError(err) || c.refresh == nil {
		return r.scheduleNext(time.Now(), boundWait), err
	}
	if err := c.refreshCookies(ctx, version); err != nil {
		return r.scheduleNext(time.Now(), boundWait), err
	}
	r.rotation = nil
	return r.scheduleNext(time.Now(), boundWait), c.reload(ctx)
}

// scheduleNext 返回下次轮换前的等待时间：设备绑定 Cookie 先于轮换页间隔到期时记下轮换页的到期时间并返回绑定 Cookie 的等待时间
func (r *CookieRotator) scheduleNext(now time.Time, boundWait time.Duration) time.Duration {
	interval := r.interval()
	if boundWait > 0 && boundWait < interval {
		r.nextRotateAt = now.Add(interval)
		return max(boundWait, minRotationInterval)
	}
	r.nextRotateAt = time.Time{}
	return interval
}

// reload 重读首页、模型目录与偏好，让目录、偏好与上下文窗口跟上账号变化；不再自动查询用量，用量改为仅手动获取
func (c *Client) reload(ctx context.Context) error {
	return c.init(ctx, false)
}

// lazyRotateInterval 与 lazyBootstrapInterval 是按需懒刷新的阈值：平时不跑后台保活，仅在真正收到业务请求且距上次刷新超时后才模拟打开页面刷新
const (
	lazyRotateInterval    = 15 * time.Minute
	lazyBootstrapInterval = 6 * time.Hour
)

// rotateCookiesOnce 在不占用请求槽的情况下执行一次轻量 RotateCookies，用于按需懒刷新与 401/403 恢复；若缓存的轮换页参数已过期则自动清空并重拉一次轮换页
func (c *Client) rotateCookiesOnce(ctx context.Context) error {
	c.lazyRotMu.Lock()
	defer c.lazyRotMu.Unlock()
	hadCached := c.lazyRotation != nil
	body, err := c.sendLazyRotateLocked(ctx)
	if err != nil {
		c.lazyRotation = nil
		if hadCached && !errors.Is(err, ErrTransport) && ctx.Err() == nil {
			body, err = c.sendLazyRotateLocked(ctx)
			if err != nil {
				c.lazyRotation = nil
				return err
			}
		} else {
			return err
		}
	}
	if interval, ok := rotationInterval(body); ok && c.lazyRotation != nil {
		c.lazyRotation.interval = interval
	}
	c.lastRotateAt.Store(time.Now().UnixNano())
	return nil
}

func (c *Client) sendLazyRotateLocked(ctx context.Context) ([]byte, error) {
	if c.lazyRotation == nil {
		rotation, err := c.loadRotationPage(ctx)
		if err != nil {
			return nil, err
		}
		c.lazyRotation = &rotation
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointRotateCookies, strings.NewReader(c.lazyRotation.body))
	if err != nil {
		return nil, err
	}
	c.applyChromeHeaders(req, true)
	req.Header.Set("pragma", "no-cache")
	req.Header.Set("cache-control", "no-cache")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "*/*")
	req.Header.Set("origin", "https://accounts.google.com")
	req.Header.Set("sec-fetch-site", "same-origin")
	req.Header.Set("sec-fetch-mode", "same-origin")
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("referer", endpointRotateCookiesPage)
	req.Header.Set("accept-encoding", "gzip, deflate, br, zstd")
	req.Header.Set("priority", "u=1, i")
	req.Header[http.HeaderOrderKey] = rotateHeaderOrder
	req.Header[http.PHeaderOrderKey] = pseudoHeaderOrder
	return c.doRotationRequest(req, "刷新登录 Cookie")
}

// ensureFreshSession 在处理真实业务请求前按需懒刷新：平时 0 后台请求，只有距离上次 RotateCookies 超 15 分钟或首页 bootstrap 超 6 小时才更新
func (c *Client) ensureFreshSession(ctx context.Context) error {
	bootNano := c.bootstrapAt.Load()
	if bootNano == 0 {
		return nil
	}
	needInit := time.Since(time.Unix(0, bootNano)) > lazyBootstrapInterval
	lastRot := c.lastRotateAt.Load()
	needRotate := lastRot > 0 && time.Since(time.Unix(0, lastRot)) > lazyRotateInterval
	if !needRotate && !needInit {
		return nil
	}
	if err := c.refreshSlot.Acquire(ctx, 1); err != nil {
		return err
	}
	defer c.refreshSlot.Release(1)
	if bootNano = c.bootstrapAt.Load(); bootNano > 0 && time.Since(time.Unix(0, bootNano)) > lazyBootstrapInterval {
		needInit = true
	} else {
		needInit = false
	}
	if lastRot = c.lastRotateAt.Load(); lastRot > 0 && time.Since(time.Unix(0, lastRot)) > lazyRotateInterval {
		if err := c.rotateCookiesOnce(ctx); err != nil {
			if IsAuthenticationError(err) {
				// 1PSIDTS 可能已过时，转交 init(ctx, false) 确认主 Cookie 是否真正失效
				needInit = true
			} else {
				logging.Debug(c.accountID, "按需 RotateCookies 失败，暂沿用现有会话", "错误", err)
			}
		}
	}
	if needInit {
		if err := c.init(ctx, false); err != nil {
			return err
		}
		c.ObserveCatalog()
		c.cookieVersion.Add(1)
	}
	return nil
}

// recoverSession 在业务请求遇到 401/403 时做一次真死号确认与恢复：有续签材料的走 OAuth 续签，纯 Cookie 号先尝试 RotateCookies 再重拉首页；若仍失败则确认主 Cookie 真已过期
func (c *Client) recoverSession(ctx context.Context, version uint64) error {
	if c.refresh != nil {
		if err := c.refreshCookies(ctx, version); err != nil {
			return err
		}
		if err := c.init(ctx, false); err != nil {
			return err
		}
		c.ObserveCatalog()
		return nil
	}
	if err := c.refreshSlot.Acquire(ctx, 1); err != nil {
		return err
	}
	defer c.refreshSlot.Release(1)
	if c.cookieVersion.Load() != version {
		return nil
	}
	if err := c.rotateCookiesOnce(ctx); err != nil && !IsAuthenticationError(err) {
		logging.Debug(c.accountID, "会话恢复时 RotateCookies 失败，继续重拉首页确认", "错误", err)
	}
	if err := c.init(ctx, false); err != nil {
		return err
	}
	c.ObserveCatalog()
	c.cookieVersion.Add(1)
	return nil
}

// interval 返回当前轮换间隔，尚未取得轮换页参数时为默认间隔
func (r *CookieRotator) interval() time.Duration {
	if r.rotation == nil {
		return defaultRotationInterval
	}
	return r.rotation.interval
}

// rotate 在首次轮换或续签后先加载轮换页，再发送 RotateCookies 并按响应更新间隔
func (r *CookieRotator) rotate(ctx context.Context) error {
	c := r.client
	if r.rotation == nil {
		rotation, err := c.loadRotationPage(ctx)
		if err != nil {
			return err
		}
		r.rotation = &rotation
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointRotateCookies, strings.NewReader(r.rotation.body))
	if err != nil {
		return err
	}
	c.applyChromeHeaders(req, true)
	req.Header.Set("pragma", "no-cache")
	req.Header.Set("cache-control", "no-cache")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "*/*")
	req.Header.Set("origin", "https://accounts.google.com")
	req.Header.Set("sec-fetch-site", "same-origin")
	req.Header.Set("sec-fetch-mode", "same-origin")
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("referer", endpointRotateCookiesPage)
	req.Header.Set("accept-encoding", "gzip, deflate, br, zstd")
	req.Header.Set("priority", "u=1, i")
	req.Header[http.HeaderOrderKey] = rotateHeaderOrder
	req.Header[http.PHeaderOrderKey] = pseudoHeaderOrder
	body, err := c.doRotationRequest(req, "刷新登录 Cookie")
	if err != nil {
		return err
	}
	if interval, ok := rotationInterval(body); ok {
		r.rotation.interval = interval
	}
	return nil
}

// loadRotationPage 以 iframe 导航加载轮换页，读取 init 参数
func (c *Client) loadRotationPage(ctx context.Context) (cookieRotation, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpointRotateCookiesPage, nil)
	if err != nil {
		return cookieRotation{}, err
	}
	c.applyChromeHeaders(req, true)
	req.Header.Set("upgrade-insecure-requests", "1")
	req.Header.Set("accept", c.chromeBuild().accept)
	req.Header.Set("sec-fetch-site", "same-site")
	req.Header.Set("sec-fetch-mode", "navigate")
	req.Header.Set("sec-fetch-dest", "iframe")
	req.Header.Set("referer", "https://gemini.google.com/")
	req.Header.Set("accept-encoding", "gzip, deflate, br, zstd")
	req.Header.Set("priority", "u=0, i")
	req.Header[http.HeaderOrderKey] = rotationPageHeaderOrder
	req.Header[http.PHeaderOrderKey] = pseudoHeaderOrder
	body, err := c.doRotationRequest(req, "打开 Cookie 刷新页")
	if err != nil {
		return cookieRotation{}, err
	}
	match := rotationInitPattern.FindSubmatch(body)
	if match == nil {
		return cookieRotation{}, retryableProtocolError("Cookie 刷新页缺少初始化参数", nil)
	}
	fields := make([]any, 4)
	fields[1] = string(match[1])
	for index, slot := range []int{0, 2, 3} {
		value, _ := strconv.ParseFloat(string(match[index+2]), 64)
		if value != 0 {
			fields[slot] = int64(value)
		}
	}
	for len(fields) > 0 && fields[len(fields)-1] == nil {
		fields = fields[:len(fields)-1]
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return cookieRotation{}, err
	}
	seconds, _ := strconv.ParseFloat(string(match[5]), 64)
	return cookieRotation{body: string(encoded), interval: max(time.Duration(seconds)*time.Second, minRotationInterval)}, nil
}

// doRotationRequest 发送轮换或 ListAccounts 请求、吸收响应 Cookie，返回 HTTP 200 的正文
func (c *Client) doRotationRequest(req *http.Request, operation string) ([]byte, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, transportProtocolError(operation, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, transportProtocolError(operation, err)
	}
	if err := c.absorbResponseCookies(req.URL, resp); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseStatusError(resp, operation)
	}
	return body, nil
}

// sendBound 以账号的客户端发出设备绑定会话刷新请求并写回响应 Cookie，返回状态码与响应头；重定向到人机验证页时返回 ErrCaptcha
func (c *Client) sendBound(req *http.Request) (int, http.Header, error) {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, transportProtocolError("刷新设备绑定会话", err)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return 0, nil, transportProtocolError("刷新设备绑定会话", err)
	}
	if err := c.absorbResponseCookies(req.URL, resp); err != nil {
		return resp.StatusCode, resp.Header, err
	}
	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest {
		if statusErr := responseStatusError(resp, "刷新设备绑定会话"); errors.Is(statusErr, ErrCaptcha) {
			return resp.StatusCode, resp.Header, statusErr
		}
	}
	return resp.StatusCode, resp.Header, nil
}

// listAccountsSignedIn 以 Chrome 浏览器进程的方式请求 ListAccounts，返回是否列出账号与 Cookie 中目标账号的会话是否有效
func (c *Client) listAccountsSignedIn(ctx context.Context) (bool, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointListAccounts, strings.NewReader(" "))
	if err != nil {
		return false, false, err
	}
	req.Header.Set("origin", "https://www.google.com")
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	req.Header.Set("sec-fetch-site", "none")
	req.Header.Set("sec-fetch-mode", "no-cors")
	req.Header.Set("sec-fetch-dest", "empty")
	req.Header.Set("user-agent", ChromeUserAgent(c.chromeBuild().major))
	req.Header.Set("accept-encoding", "gzip, deflate, br, zstd")
	req.Header.Set("accept-language", c.language)
	req.Header.Set("priority", "u=4, i")
	req.Header[http.HeaderOrderKey] = listAccountsHeaderOrder
	req.Header[http.PHeaderOrderKey] = pseudoHeaderOrder
	body, err := c.doRotationRequest(req, "读取 Cookie 中的账号列表")
	if err != nil {
		return false, false, err
	}
	return parseListAccounts(body, c.authUser)
}

// parseListAccounts 解析 b64bin 格式的 ListAccounts 响应，返回是否列出账号与第 index 个账号的会话是否有效：9 号字段为 1 且 14 号字段不为 1 时有效
func parseListAccounts(body []byte, index int) (bool, bool, error) {
	data, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(body)))
	if err != nil {
		return false, false, fmt.Errorf("解析 Cookie 中的账号列表: %w", err)
	}
	var account []byte
	position := 0
	for len(data) > 0 {
		number, kind, size := protowire.ConsumeTag(data)
		if size < 0 {
			return false, false, fmt.Errorf("解析 Cookie 中的账号列表: %w", protowire.ParseError(size))
		}
		data = data[size:]
		size = protowire.ConsumeFieldValue(number, kind, data)
		if size < 0 {
			return false, false, fmt.Errorf("解析 Cookie 中的账号列表: %w", protowire.ParseError(size))
		}
		if number == 1 && kind == protowire.BytesType {
			if position == index {
				account, _ = protowire.ConsumeBytes(data)
				break
			}
			position++
		}
		data = data[size:]
	}
	if account == nil {
		return position > 0, false, nil
	}
	fields, err := protoFields(account)
	if err != nil {
		return false, false, fmt.Errorf("解析 Cookie 中的账号: %w", err)
	}
	return true, fields[9] == uint64(1) && fields[14] != uint64(1), nil
}

// protoFields 返回 protobuf 消息每个字段号的首个值，变长整数为 uint64，长度分隔字段为原始字节
func protoFields(data []byte) (map[protowire.Number]any, error) {
	fields := map[protowire.Number]any{}
	for len(data) > 0 {
		number, kind, size := protowire.ConsumeTag(data)
		if size < 0 {
			return nil, protowire.ParseError(size)
		}
		data = data[size:]
		size = protowire.ConsumeFieldValue(number, kind, data)
		if size < 0 {
			return nil, protowire.ParseError(size)
		}
		if _, seen := fields[number]; !seen {
			switch kind {
			case protowire.VarintType:
				fields[number], _ = protowire.ConsumeVarint(data)
			case protowire.BytesType:
				fields[number], _ = protowire.ConsumeBytes(data)
			}
		}
		data = data[size:]
	}
	return fields, nil
}

// rotationInterval 读取 RotateCookies 响应中的 identity.hfcr 秒数
func rotationInterval(body []byte) (time.Duration, bool) {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte(")]}'")))
	var entries [][]any
	if err := json.Unmarshal(body, &entries); err != nil {
		return 0, false
	}
	for _, entry := range entries {
		if len(entry) == 2 && entry[0] == "identity.hfcr" {
			if seconds, ok := entry[1].(float64); ok {
				return max(time.Duration(seconds)*time.Second, minRotationInterval), true
			}
		}
	}
	return 0, false
}
