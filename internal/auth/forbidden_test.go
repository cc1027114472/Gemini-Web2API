package auth

import "testing"

// TestSetForbiddenPersists 验证无权限标记与原因写回认证文件并在重新加载后保留，清除时同时清空原因
func TestSetForbiddenPersists(t *testing.T) {
	file := newTestFile(t, t.TempDir(), Metadata{ID: "forbidden-account"})
	if err := file.Write(); err != nil {
		t.Fatalf("写入状态文件: %v", err)
	}
	if err := file.SetForbidden(true, " 403 Forbidden "); err != nil {
		t.Fatalf("记录受限状态: %v", err)
	}
	reloaded, err := Load(file.Path())
	if err != nil {
		t.Fatalf("重新加载状态文件: %v", err)
	}
	account := reloaded.Account()
	if !account.Forbidden || account.ForbiddenReason != "403 Forbidden" {
		t.Fatalf("受限状态 = %v (%q)", account.Forbidden, account.ForbiddenReason)
	}
	if err := file.SetForbidden(false, "ignored"); err != nil {
		t.Fatalf("清除受限状态: %v", err)
	}
	reloaded, err = Load(file.Path())
	if err != nil {
		t.Fatalf("再次加载状态文件: %v", err)
	}
	account = reloaded.Account()
	if account.Forbidden || account.ForbiddenReason != "" {
		t.Fatalf("清除后受限状态 = %v (%q)", account.Forbidden, account.ForbiddenReason)
	}
}
