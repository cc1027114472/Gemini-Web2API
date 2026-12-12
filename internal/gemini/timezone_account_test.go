package gemini

import (
	"strings"
	"testing"
	"time"
)

// newTimezoneClient 构造只带时区的最小客户端，避免依赖网络与 Cookie
func newTimezoneClient(t *testing.T, zone string) *Client {
	t.Helper()
	name, location := resolveTimezone(zone)
	if zone != "" && name == "" {
		t.Fatalf("时区 %q 无法解析", zone)
	}
	return &Client{timezone: name, timezoneLoc: location}
}

// TestZoneNameFallsBackToHost 校验账号未绑定时区时沿用本机时区
func TestZoneNameFallsBackToHost(t *testing.T) {
	client := newTimezoneClient(t, "")
	if got := client.zoneName(); got != hostTimezone {
		t.Fatalf("未绑定账号应回退本机时区 %q，实际 %q", hostTimezone, got)
	}
	if client.zone() != time.Local {
		t.Fatalf("未绑定账号应使用本机时区位置")
	}
}

// TestZoneNameUsesAccountTimezone 校验账号绑定时区后被写入请求头
func TestZoneNameUsesAccountTimezone(t *testing.T) {
	client := newTimezoneClient(t, "America/New_York")
	if got := client.zoneName(); got != "America/New_York" {
		t.Fatalf("账号时区应为 America/New_York，实际 %q", got)
	}
	header := buildGenericHeader([]int{1}, "en-US,en;q=0.9", "client", "build", 0, "", 0, client.zoneName())
	if !strings.Contains(header, "America/New_York") {
		t.Fatalf("请求头第 27 槽未写入账号时区: %s", header)
	}
	if hostTimezone != "America/New_York" && strings.Contains(header, hostTimezone) {
		t.Fatalf("请求头仍携带本机时区 %q: %s", hostTimezone, header)
	}
	timing := requestTiming(12.5, time.Now(), client.zoneName())
	if len(timing) != 3 || timing[2] != "America/New_York" {
		t.Fatalf("计时槽末尾时区不正确: %v", timing)
	}
}

// TestClearcutOffsetFollowsAccountTimezone 校验遥测偏移量与账号时区一致（含夏令时）
func TestClearcutOffsetFollowsAccountTimezone(t *testing.T) {
	client := newTimezoneClient(t, "America/New_York")
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	if got := client.clearcutTZOffsetSeconds(winter); got != 18000 {
		t.Fatalf("纽约冬令时应为 18000 秒，实际 %d", got)
	}
	if got := client.clearcutTZOffsetSeconds(summer); got != 14400 {
		t.Fatalf("纽约夏令时应为 14400 秒，实际 %d", got)
	}
	losAngeles := newTimezoneClient(t, "America/Los_Angeles")
	if got := losAngeles.clearcutTZOffsetSeconds(winter); got != 28800 {
		t.Fatalf("洛杉矶冬令时应为 28800 秒，实际 %d", got)
	}
}

// TestResolveTimezoneRejectsInvalid 校验非法时区名不会被写进头部
func TestResolveTimezoneRejectsInvalid(t *testing.T) {
	if name, location := resolveTimezone("Not/AZone"); name != "" || location != nil {
		t.Fatalf("非法时区应被拒绝，实际 %q %v", name, location)
	}
}
