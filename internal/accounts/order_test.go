package accounts

import (
	"slices"
	"testing"
	"time"

	"github.com/Mag1cFall/Gemini-Web2API/internal/balancer"
)

// TestReorderPersistsOrder 验证排序会重排未列出的账号并写入数据目录的账号顺序文件
func TestReorderPersistsOrder(t *testing.T) {
	dataDir := t.TempDir()
	manager := &Manager{
		pool:     balancer.NewAccountPool(time.Minute, time.Minute),
		accounts: map[string]*managed{},
		order:    []string{"a", "b", "c"},
		settings: Settings{DataDir: dataDir},
	}
	if err := manager.Reorder([]string{"c"}); err != nil {
		t.Fatalf("重排账号: %v", err)
	}
	want := []string{"c", "a", "b"}
	if !slices.Equal(manager.order, want) {
		t.Fatalf("内存顺序 = %v, 期望 %v", manager.order, want)
	}
	if got := manager.loadOrder(); !slices.Equal(got, want) {
		t.Fatalf("持久化顺序 = %v, 期望 %v", got, want)
	}
}
