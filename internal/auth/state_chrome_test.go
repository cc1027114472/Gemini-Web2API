package auth

import (
	"path/filepath"
	"testing"

	"github.com/Mag1cFall/Gemini-Web2API/internal/gemini"
)

// newTestFile 创建一个含最小 Cookie 的认证状态文件，metadata 由调用方填写
func newTestFile(t *testing.T, dir string, metadata Metadata) *File {
	t.Helper()
	path := filepath.Join(dir, metadata.ID, "storage-state.json")
	file, err := New(path, StorageState{
		Cookies:  []StateCookie{{Name: "SAPISID", Value: "x", Domain: ".google.com", Path: "/"}},
		Metadata: metadata,
	})
	if err != nil {
		t.Fatalf("创建状态文件: %v", err)
	}
	return file
}

// TestAccountChromeOverride 确认导入端指定的 Chrome 主版本被账号采用
func TestAccountChromeOverride(t *testing.T) {
	file := newTestFile(t, t.TempDir(), Metadata{ID: "test-account", Chrome: 158})
	if got := file.Account().Source.Chrome; got != 158 {
		t.Fatalf("Chrome = %d, 期望 158", got)
	}
}

// TestAccountChromeOutOfPool 确认版本池外的版本被对齐到最接近的池内构建
func TestAccountChromeOutOfPool(t *testing.T) {
	file := newTestFile(t, t.TempDir(), Metadata{ID: "test-account", Chrome: 999})
	got := file.Account().Source.Chrome
	if got == 0 || got == 999 {
		t.Fatalf("Chrome = %d, 期望对齐到版本池内的版本", got)
	}
	if newest := gemini.ChromeVersion(""); got != newest {
		t.Fatalf("Chrome = %d, 期望池内最新版本 %d", got, newest)
	}
}

// TestAccountChromeDefault 确认未指定版本时按账号 ID 自动选择
func TestAccountChromeDefault(t *testing.T) {
	file := newTestFile(t, t.TempDir(), Metadata{ID: "default-account"})
	if got, want := file.Account().Source.Chrome, gemini.ChromeVersion("default-account"); got != want {
		t.Fatalf("Chrome = %d, 期望 %d", got, want)
	}
}
