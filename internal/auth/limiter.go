package auth

import (
	"sync"
	"time"
)

// 登录失败次数的限制：同一个地址对同一个账号，在 failWindow 内最多失败 maxFailures 次，
// 之后一直拒绝，直到这 failWindow 过完。
const (
	maxFailures = 5
	failWindow  = 10 * time.Minute
	// maxTracked 是最多记住多少个「地址+账号」。超过就整体清空：被刷接口时内存不会被撑爆。
	maxTracked = 10000
)

// failureLimiter 记着各个「地址+账号」最近的失败情况。只在进程内存里：中心跑着多个实例时各记各的，最多放宽几倍。
type failureLimiter struct {
	mu    sync.Mutex
	fails map[string]*failures
}

type failures struct {
	count int
	since time.Time // 这一轮第一次失败的时刻
}

// blocked 说明这个「地址+账号」现在是不是被拒绝登录。
func (l *failureLimiter) blocked(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.fails[key]
	if f == nil {
		return false
	}
	if now.Sub(f.since) >= failWindow {
		delete(l.fails, key) // 这一波已经过完，重新开始记
		return false
	}
	return f.count >= maxFailures
}

// record 记一次失败。
func (l *failureLimiter) record(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := l.fails[key]
	if f != nil && now.Sub(f.since) >= failWindow {
		f = nil
	}
	if f == nil {
		if l.fails == nil || len(l.fails) >= maxTracked {
			l.fails = map[string]*failures{}
		}
		f = &failures{since: now}
		l.fails[key] = f
	}
	f.count++
}

// clear 登录成功后清掉失败记录。
func (l *failureLimiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, key)
}
