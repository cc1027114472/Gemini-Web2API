package adapter

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestCodeFenceRequested 验证只有显式开启时才追加围栏指令，避免影响普通调用
func TestCodeFenceRequested(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := map[string]bool{
		"":       false,
		"0":      false,
		"off":    false,
		"1":      true,
		"true":   true,
		"ON":     true,
		"yes":    true,
		"fence":  true,
		"random": false,
	}
	for value, want := range cases {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1beta/models/x:generateContent", nil)
		if value != "" {
			c.Request.Header.Set("X-Gemini-Web2API-Code-Fence", value)
		}
		if got := codeFenceRequested(c); got != want {
			t.Fatalf("请求头 %q: 期望 %v，实际 %v", value, want, got)
		}
	}
}

// TestCodeFenceInstructionMentionsFence 验证指令确实要求使用围栏，避免文案被改坏后静默失效
func TestCodeFenceInstructionMentionsFence(t *testing.T) {
	if !strings.Contains(codeFenceInstruction, "围栏") {
		t.Fatalf("围栏指令缺少关键词：%s", codeFenceInstruction)
	}
}
