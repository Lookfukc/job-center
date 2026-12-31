package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// 多个中心实例同时写库时，数据库会使其中一方退让重试：MySQL 报死锁（1213）或等锁超时（1205），
// PostgreSQL 报死锁（40P01）或并发更新冲突（40001），SQLite 报数据库被占用。此类错误不属于故障，退让的一方稍后重试即可。
var contentionMarks = []string{
	"Deadlock found", "Lock wait timeout", // MySQL
	"deadlock detected", "could not serialize access", "deadlock_detail", // PostgreSQL
	"database is locked", "database table is locked", "SQLITE_BUSY", "SQLITE_LOCKED", // SQLite
}

// Contentious 判断 err 是否为数据库要求当前一方退让的错误（死锁、等锁超时）。
func Contentious(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	msg := err.Error()
	for _, mark := range contentionMarks {
		if strings.Contains(msg, mark) {
			return true
		}
	}
	return false
}

// RetryContention 执行 fn；数据库要求当前一方退让时稍后重试，最多 3 次。其它错误直接返回。
// fn 中的写入须可整体重试（单条语句或一个事务）。
func RetryContention(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if err = fn(); err == nil || !Contentious(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt+1) * 20 * time.Millisecond):
		}
	}
	return err
}
