package balancer

import (
	"context"
	"testing"
	"time"
)

// TestCapacityTier 验证慢启动容量梯队根据成功次数与保留时长变化
func TestCapacityTier(t *testing.T) {
	now := time.Now()
	entry := &accountEntry{}
	if got := entry.capacityTier(now); got != CapacityTierCold {
		t.Fatalf("无成功记录时梯队 = %q, 期望 %q", got, CapacityTierCold)
	}
	entry.warmSuccesses, entry.warmLastActive = 1, now
	if got := entry.capacityTier(now); got != CapacityTierWarming {
		t.Fatalf("1 次成功时梯队 = %q, 期望 %q", got, CapacityTierWarming)
	}
	entry.warmSuccesses = 2
	if got := entry.capacityTier(now); got != CapacityTierSweetSpot {
		t.Fatalf("2 次成功时梯队 = %q, 期望 %q", got, CapacityTierSweetSpot)
	}
	if got := entry.capacityTier(now.Add(warmthRetention + time.Second)); got != CapacityTierCold {
		t.Fatalf("超过保留时长后梯队 = %q, 期望 %q", got, CapacityTierCold)
	}
}

// TestWarmupSuccessAndForbiddenUsage 验证请求成功会推进梯队，受限账号的自动刷新被跳过
func TestWarmupSuccessAndForbiddenUsage(t *testing.T) {
	pool := NewAccountPool(time.Minute, time.Minute)
	for _, id := range []string{"warm", "forbidden"} {
		pool.Register(id, AccountInfo{}, false)
		pool.MarkReady(id)
	}
	statusOf := func(id string) AccountStatus {
		for _, status := range pool.Status().Accounts {
			if status.AccountID == id {
				return status
			}
		}
		t.Fatalf("账号 %q 不在状态列表中", id)
		return AccountStatus{}
	}
	if got := statusOf("warm").CapacityTier; got != CapacityTierCold {
		t.Fatalf("初始梯队 = %q, 期望 %q", got, CapacityTierCold)
	}
	pool.ReportSuccess("warm", "m")
	if got := statusOf("warm").CapacityTier; got != CapacityTierWarming {
		t.Fatalf("首次成功后梯队 = %q, 期望 %q", got, CapacityTierWarming)
	}
	pool.ReportSuccess("warm", "m")
	if got := statusOf("warm").CapacityTier; got != CapacityTierSweetSpot {
		t.Fatalf("第二次成功后梯队 = %q, 期望 %q", got, CapacityTierSweetSpot)
	}

	pool.SetForbidden("forbidden", true, "quota 403")
	status := statusOf("forbidden")
	if !status.Forbidden || status.ForbiddenReason != "quota 403" {
		t.Fatalf("受限状态 = %v (%q), 期望 true 与 quota 403", status.Forbidden, status.ForbiddenReason)
	}
	usage := pool.Usage(context.Background(), false)
	for _, account := range usage.Accounts {
		if account.AccountID != "forbidden" {
			continue
		}
		if !account.Skipped || account.SkipReason != "forbidden" {
			t.Fatalf("用量跳过状态 = %v (%q), 期望 true 与 forbidden", account.Skipped, account.SkipReason)
		}
		return
	}
	t.Fatal("用量列表缺少受限账号")
}
