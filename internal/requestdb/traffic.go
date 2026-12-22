package requestdb

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// trafficClearedKey 是流量日志清空水位线的 meta 键，值为毫秒时间戳；清空只影响流量日志视图，不删除用量账本
const trafficClearedKey = "traffic_cleared_at"

// trafficErrorCondition 是流量日志中错误记录的判定，包含失败状态
const trafficErrorCondition = `(r.status < 200 OR r.status >= 400 OR r.state = 'failed')`

// TrafficLogQuery 选择流量日志的搜索、筛选与分页
type TrafficLogQuery struct {
	Search     string
	Account    string
	Source     string // remote | local | ""（全部）
	Quick      string // chat | gemini | claude | images | ""
	ErrorsOnly bool
	Page       int
	PageSize   int
}

// TrafficLogPage 是一页流量日志及其筛选后的统计
type TrafficLogPage struct {
	Items        []UsageRecord `json:"items"`
	Page         int           `json:"page"`
	PageSize     int           `json:"page_size"`
	Total        int           `json:"total"`
	TotalPages   int           `json:"total_pages"`
	SuccessCount int           `json:"success_count"`
	ErrorCount   int           `json:"error_count"`
}

// TrafficLogs 按完成时间倒序返回一页流量日志、筛选后的总数与正常/错误计数
func (store *Store) TrafficLogs(ctx context.Context, query TrafficLogQuery) (TrafficLogPage, error) {
	store.flush()
	page := TrafficLogPage{Page: max(query.Page, 1), PageSize: query.PageSize, Items: []UsageRecord{}}
	if page.PageSize <= 0 {
		page.PageSize = 50
	}
	if page.PageSize > 500 {
		page.PageSize = 500
	}
	clearedAt, err := store.trafficClearedAt(ctx)
	if err != nil {
		return page, err
	}
	clause, args := trafficFilter(query, clearedAt)
	if err := store.reads.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN `+trafficErrorCondition+` THEN 1 ELSE 0 END), 0) FROM requests r`+clause, args...).Scan(&page.Total, &page.ErrorCount); err != nil {
		return page, err
	}
	page.SuccessCount = page.Total - page.ErrorCount
	page.TotalPages = max(1, int(math.Ceil(float64(page.Total)/float64(page.PageSize))))
	offset := (page.Page - 1) * page.PageSize
	itemArgs := append(append([]any{}, args...), page.PageSize, offset)
	rows, err := store.reads.QueryContext(ctx, `SELECT `+recordColumns+` FROM requests r LEFT JOIN api_keys k ON k.id = r.api_key`+clause+` ORDER BY r.time DESC, r.id DESC LIMIT ? OFFSET ?`, itemArgs...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		record, err := scanRecord(rows)
		if err != nil {
			return page, err
		}
		page.Items = append(page.Items, record)
	}
	return page, rows.Err()
}

// trafficFilter 返回流量日志列表与计数共用的 WHERE 子句和参数
func trafficFilter(query TrafficLogQuery, clearedAt int64) (string, []any) {
	clause := " WHERE r.time < ?"
	args := []any{time.Now().Add(time.Minute).UnixMilli()}
	if clearedAt > 0 {
		clause += " AND r.time > ?"
		args = append(args, clearedAt)
	}
	if query.Account != "" {
		clause += " AND r.account = ?"
		args = append(args, query.Account)
	}
	if query.Source == "remote" || query.Source == "local" {
		clause += " AND r.response_source = ?"
		args = append(args, query.Source)
	}
	if query.ErrorsOnly {
		clause += " AND " + trafficErrorCondition
	}
	switch query.Quick {
	case "chat":
		clause += ` AND (r.path LIKE ? ESCAPE '\' OR r.protocol IN ('chat', 'completions'))`
		args = append(args, "%completions%")
	case "gemini":
		clause += ` AND (r.path LIKE ? ESCAPE '\' OR r.model LIKE ? ESCAPE '\' OR r.provider_model LIKE ? ESCAPE '\' OR r.protocol IN ('gemini', 'live'))`
		pattern := "%gemini%"
		args = append(args, pattern, pattern, pattern)
	case "claude":
		clause += ` AND (r.path LIKE ? ESCAPE '\' OR r.model LIKE ? ESCAPE '\' OR r.provider_model LIKE ? ESCAPE '\' OR r.protocol = 'messages')`
		pattern := "%claude%"
		args = append(args, pattern, pattern, pattern)
	case "images":
		clause += ` AND (r.path LIKE ? ESCAPE '\' OR r.protocol = 'images')`
		args = append(args, "%images%")
	}
	if query.Search != "" {
		pattern := "%" + likeEscaper.Replace(query.Search) + "%"
		columns := []string{"r.path", "r.method", "r.model", "r.provider_model", "CAST(r.status AS TEXT)", "r.account", "r.id", "r.error"}
		conditions := make([]string, len(columns))
		for index, column := range columns {
			conditions[index] = column + ` LIKE ? ESCAPE '\'`
			args = append(args, pattern)
		}
		clause += " AND (" + strings.Join(conditions, " OR ") + ")"
	}
	return clause, args
}

// ClearTrafficLogs 记录流量日志清空水位线，只隐藏当前流量日志，不删除用量账本
func (store *Store) ClearTrafficLogs(ctx context.Context) (int64, error) {
	store.flush()
	clearedAt := time.Now().UnixMilli()
	_, err := store.db.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, trafficClearedKey, strconv.FormatInt(clearedAt, 10))
	return clearedAt, err
}

// trafficClearedAt 读取流量日志清空水位线，未清空时为 0
func (store *Store) trafficClearedAt(ctx context.Context) (int64, error) {
	var raw string
	err := store.reads.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, trafficClearedKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	clearedAt, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, nil
	}
	return clearedAt, nil
}
