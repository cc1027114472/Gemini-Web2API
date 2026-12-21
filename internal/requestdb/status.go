package requestdb

import (
	"context"
	"errors"
	"time"
)

// StatusCounts 统计指定时间之后各 HTTP 状态码的请求数量
func (store *Store) StatusCounts(ctx context.Context, from time.Time) (map[int]int, error) {
	store.flush()
	rows, err := store.reads.QueryContext(ctx, `SELECT status, COUNT(*) FROM requests WHERE time >= ? GROUP BY status`, from.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[int]int)
	for rows.Next() {
		var status, count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		counts[status] = count
	}
	return counts, rows.Err()
}
