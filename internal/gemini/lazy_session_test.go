package gemini

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	http "github.com/bogdanfinn/fhttp"
	tls_client "github.com/bogdanfinn/tls-client"
)

type lazySessionStub struct {
	tls_client.HttpClient
	mu                 sync.Mutex
	signedIn           bool
	rotateSucceeds     bool
	failFirstRotate    bool
	failFirstChannel   bool
	failFirstUsageAuth bool
	rotatePageCalls    int
	rotatePostCalls    int
	appNavCalls        int
}

func (s *lazySessionStub) Do(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		_, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	host := req.URL.Hostname()
	status := http.StatusOK
	hdr := make(http.Header)
	respBody := ""

	switch {
	case host == "accounts.google.com" && req.URL.Path == "/RotateCookiesPage":
		s.rotatePageCalls++
		if s.rotateSucceeds {
			respBody = `<script>init('123456789', 658, 0, 0, 600)</script>`
		} else {
			status = http.StatusUnauthorized
		}
	case host == "accounts.google.com" && req.URL.Path == "/RotateCookies":
		s.rotatePostCalls++
		if s.failFirstRotate {
			s.failFirstRotate = false
			status = http.StatusUnauthorized
		} else if s.rotateSucceeds {
			s.signedIn = true
			hdr.Add("Set-Cookie", "__Secure-1PSIDTS=fresh_ts; Path=/; Domain=.google.com; Secure; HttpOnly")
			respBody = `["identity.hfcr", 600]`
		} else {
			status = http.StatusUnauthorized
		}
	case host == "gemini.google.com" && req.URL.Path == "/app":
		s.appNavCalls++
		snl := ""
		if s.signedIn {
			snl = `"SNlM0e":"AT_FRESH",`
		}
		respBody = `window.WIZ_global_data = {` + snl + `"cfb2h":"boq_gemini-web-uiserver_20261208.07_p0","FdrFJe":"123456","TuX5cc":"zh-TW","h1eoVe":"https://push.clients6.google.com/upload/","qKIAYe":"feeds/test","Ylro7b":"pctx","45725082":15552000,"d2zJAe":"AIzaSyTestKey","PI9WOb":"CAMS_SERVER"};`
	case strings.Contains(req.URL.Path, "/batchexecute"):
		rpc := req.URL.Query().Get("rpcids")
		switch rpc {
		case "otAQ7b":
			row := make([]any, 18)
			row[0], row[4], row[11], row[17] = "cf41b0e0dd7d53e5", 2, "4 Hydrogen", 1
			cat := make([]any, 18)
			cat[0], cat[15], cat[16] = 1, []any{row}, []any{8}
			enc, _ := json.Marshal(cat)
			frame, _ := json.Marshal([]any{[]any{"wrb.fr", "otAQ7b", string(enc)}})
			respBody = ")]}'\n\n" + string(frame) + "\n"
		case "ESY5D":
			frame, _ := json.Marshal([]any{[]any{"wrb.fr", "ESY5D", "[[null,true]]"}})
			respBody = ")]}'\n\n" + string(frame) + "\n"
		case "jSf9Qc":
			if s.failFirstUsageAuth {
				s.failFirstUsageAuth = false
				respBody = "accounts.google.com/ServiceLogin"
			} else {
				respBody = ")]}'\n\n120\n[[\"wrb.fr\",\"jSf9Qc\",\"[2,[[null,0.25,1,[[4102444800,0]]]]]\",null,null,null,\"generic\"]]\n"
			}
		default:
			frame, _ := json.Marshal([]any{[]any{"wrb.fr", rpc, "[]"}})
			respBody = ")]}'\n\n" + string(frame) + "\n"
		}
	case host == "geminiweb-pa.clients6.google.com":
		q := req.URL.Query()
		if s.failFirstChannel {
			s.failFirstChannel = false
			status = http.StatusUnauthorized
			break
		}
		switch {
		case q.Has("CVER"):
			hdr.Set("X-HTTP-Session-Id", "gsess-1")
			respBody = "51\n[[0,[\"c\",\"sid-1\",\"\",8,14,30000]]]\n"
		case q.Get("TYPE") == "terminate":
			status = http.StatusOK
		case q.Get("TYPE") == "xmlhttp":
			root := make([]any, 43)
			root[1] = []any{"c_cid1", "r_rid1"}
			root[4] = []any{[]any{"rc_1", []any{"OK"}, nil, nil, nil, nil, nil, nil, []any{2}}}
			root[39] = "cf41b0e0dd7d53e5"
			root[42] = "4 Hydrogen"
			item := []any{nil, nil, nil, []any{nil, nil, nil, root}}
			msg := []any{nil, []any{nil, nil, nil, nil, nil, nil, []any{item}}}
			frame1, _ := json.Marshal([]any{[]any{1, []any{msg}}, []any{2, []any{[]any{nil, nil, nil, []any{}}}}})
			respBody = strconvItoa(len(frame1)) + "\n" + string(frame1) + "\n"
		default:
			respBody = "8\n[1,1,0]\n"
		}
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(respBody)),
		Request:    req,
	}, nil
}

// TestLazySessionLifecycleAndPureCookieRecovery 验证纯 Cookie 号：
// 1) 启动时旧 1PSIDTS 未登录可经一次 RotateCookies 自动恢复，不查用量且从模型目录推导层级；
// 2) 闲置未超 15 分钟发请求不触发额外 RotateCookies，超 15 分钟才懒刷新，且缓存轮换页令牌失效时自动重置重试；
// 3) 业务请求与手动查用量遇到 401/未登录时自动执行一次会话恢复，真死号则准确返回认证错误。
func TestLazySessionLifecycleAndPureCookieRecovery(t *testing.T) {
	ctx := context.Background()
	client, err := NewClient(AccountSource{
		ID:               "pure-cookie-acct",
		DisableTelemetry: true,
		Cookies: []Cookie{
			{Name: "__Secure-1PSID", Value: "long_lived", Domain: ".google.com", Path: "/", Secure: true},
			{Name: "__Secure-1PSIDTS", Value: "stale_ts", Domain: ".google.com", Path: "/", Secure: true},
		},
	}, "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()

	stub := &lazySessionStub{
		HttpClient:     client.httpClient,
		signedIn:       false, // 模拟磁盘旧 1PSIDTS 已过时，首次 /app 无 SNlM0e
		rotateSucceeds: true,  // 主 Cookie 仍有效，RotateCookies 可换出新 1PSIDTS
	}
	client.httpClient = stub

	// 1. 启动 Init 经 RotateCookies 恢复成功，且不自动调 FetchUsage
	if err := client.Init(ctx); err != nil {
		t.Fatalf("Init with stale 1PSIDTS failed: %v", err)
	}
	if client.CachedUsage() != nil {
		t.Fatalf("CachedUsage should be nil without manual FetchUsage, got %+v", client.CachedUsage())
	}
	if client.Tier() != "pro" {
		t.Fatalf("Tier() = %q, want pro from otAQ7b catalog", client.Tier())
	}
	if stub.rotatePostCalls != 1 || stub.appNavCalls != 2 {
		t.Fatalf("startup calls: rotate=%d app=%d, want 1 and 2", stub.rotatePostCalls, stub.appNavCalls)
	}

	// 2. 15 分钟内不触发任何懒刷新请求
	if err := client.ensureFreshSession(ctx); err != nil {
		t.Fatalf("ensureFreshSession within 15m failed: %v", err)
	}
	if stub.rotatePostCalls != 1 || stub.appNavCalls != 2 {
		t.Fatalf("unexpected background/lazy calls within 15m: rotate=%d app=%d", stub.rotatePostCalls, stub.appNavCalls)
	}

	// 3. 超过 15 分钟触发懒 RotateCookies，且轮换页缓存令牌首次失效时自动清空并重拉 RotateCookiesPage 重试成功
	client.lastRotateAt.Store(time.Now().Add(-20 * time.Minute).UnixNano())
	stub.failFirstRotate = true
	if err := client.ensureFreshSession(ctx); err != nil {
		t.Fatalf("ensureFreshSession after 20m failed: %v", err)
	}
	if stub.rotatePageCalls != 2 || stub.rotatePostCalls != 3 || stub.appNavCalls != 2 {
		t.Fatalf("after stale lazyRotation retry: page=%d post=%d app=%d, want 2, 3, 2", stub.rotatePageCalls, stub.rotatePostCalls, stub.appNavCalls)
	}

	// 4. 业务流请求首次遇到 401 时自动恢复并正常输出文本
	stub.failFirstChannel = true
	var gotText strings.Builder
	err = client.Stream(ctx, GenerateRequest{
		Prompt:       "hi",
		Conversation: NewConversationState(),
	}, func(ev Event) error {
		if ev.Kind == EventText {
			gotText.WriteString(ev.Delta)
		}
		return nil
	})
	if err != nil || gotText.String() != "OK" {
		t.Fatalf("Stream 401 recovery: err=%v text=%q, want nil and OK", err, gotText.String())
	}

	// 5. 手动查用量遇到未登录重定向时自动恢复并返回用量
	stub.failFirstUsageAuth = true
	usage, err := client.FetchUsage(ctx)
	if err != nil || usage.Tier != "pro" {
		t.Fatalf("manual FetchUsage recovery: err=%v tier=%q, want nil and pro", err, usage.Tier)
	}

	// 6. 主 Cookie 真正彻底过期时，恢复失败并准确报告 IsAuthenticationError，供账号池标记需重登
	stub.signedIn = false
	stub.rotateSucceeds = false
	stub.failFirstChannel = true
	err = client.Stream(ctx, GenerateRequest{
		Prompt:       "hi",
		Conversation: NewConversationState(),
	}, func(Event) error { return nil })
	if !IsAuthenticationError(err) {
		t.Fatalf("truly dead cookie err = %v, want IsAuthenticationError == true", err)
	}
}
