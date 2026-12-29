package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// 几份中心同时写库时，数据库会让其中的一方退让重来：MySQL 报死锁（1213）或等锁超时（1205），
// PostgreSQL 报死锁（40P01）或并发更新冲突（40001），SQLite 报库被占用。都不是错，退让的那一方隔一会儿再做一遍就行。
var contentionMarks = []string{
	"Deadlock found", "Lock wait timeout", // MySQL
	"deadlock detected", "could not serialize access", "deadlock_detail", // PostgreSQL
	"database is locked", "database table is locked", "SQLITE_BUSY", "SQLITE_LOCKED", // SQLite
}

// Contentious 说明 err 是不是数据库让这一方退让了（死锁、等锁超时）。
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

// RetryContention 做 fn；数据库让这一方退让了就隔一会儿再做一遍，最多 3 次。别的错原样返回。
// fn 里的那一次写要能整个重来（一句写，或者一个事务）。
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
