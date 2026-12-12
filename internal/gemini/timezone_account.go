package gemini

import (
	"strings"
	"time"
)

// resolveTimezone 校验账号绑定的 IANA 时区名，返回规范化后的时区名与解析结果；
// 为空或无法加载时两者皆为零值，表示沿用本机时区，绝不写死 UTC
func resolveTimezone(name string) (string, *time.Location) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	location, err := time.LoadLocation(name)
	if err != nil {
		return "", nil
	}
	return name, location
}

// zoneNameOrDefault 返回可写入客户端扩展头的时区名，空值时回退本机时区
func zoneNameOrDefault(tz string) string {
	if strings.TrimSpace(tz) == "" {
		return hostTimezone
	}
	return tz
}

// zoneName 返回写入客户端扩展头第 27 槽与计时槽末尾的 IANA 时区名
func (c *Client) zoneName() string {
	if c.timezone != "" {
		return c.timezone
	}
	return hostTimezone
}

// Timezone 返回账号实际生效的 IANA 时区名（未绑定时为本机时区）
func (c *Client) Timezone() string {
	return c.zoneName()
}

// zone 返回计算时区偏移量使用的时区，账号未绑定时取本机时区
func (c *Client) zone() *time.Location {
	if c.timezoneLoc != nil {
		return c.timezoneLoc
	}
	return time.Local
}
