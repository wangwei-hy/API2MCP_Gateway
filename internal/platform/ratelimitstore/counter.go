// Package ratelimitstore 实现进程内线程安全固定窗口计数器
// （rate-limit-v0.3.md §2，V3A-05 通用窗口公式、V3A2-02 先判定后推进）。
//
// 语义冻结：
//   - window_seconds > 0；now 取自注入时钟的 UTC Unix 秒；
//   - window_start = floor(now_unix / window_seconds) * window_seconds；
//   - retry_after = max(1, ceil(window_start + window_seconds - now_unix))，
//     恒在 [1, window_seconds]；
//   - count = 当前窗口内已放行次数；达到 limit 后同一窗口内任何请求 429 且
//     **不推进 count**；
//   - 判定与推进在同一临界区完成，N 并发在 limit=L 下放行数恰为 min(L,N)。
//
// 本包不记录 subject_key 原文（审计只写 sha256 前 12 位摘要）。
package ratelimitstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
)

// ErrInvalidWindow is returned when window_seconds is not positive.
var ErrInvalidWindow = errors.New("ratelimitstore: window must be greater than zero")

// Result reports one fixed-window decision (alias of the ports type).
type Result = ports.RateLimitResult

// Clock is the injected time source.
type Clock interface {
	Now() time.Time
}

// Counter is the process-local fixed-window counter store.
type Counter struct {
	now   func() time.Time
	mu    sync.Mutex
	state map[string]windowState
}

type windowState struct {
	windowStart int64
	count       int
}

// New returns a Counter using now for the current UTC time.
func New(now func() time.Time) *Counter {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Counter{now: now, state: map[string]windowState{}}
}

// Allow performs the atomic decide-then-advance check.
func (c *Counter) Allow(ctx context.Context, key string, limit int, window time.Duration) (Result, error) {
	if window <= 0 {
		return Result{}, ErrInvalidWindow
	}
	windowSeconds := int64(window / time.Second)
	if windowSeconds <= 0 {
		return Result{}, ErrInvalidWindow
	}
	if limit < 0 {
		limit = 0
	}
	nowUnix := c.now().UTC().Unix()
	windowStart := floorDiv(nowUnix, windowSeconds) * windowSeconds
	windowEnd := windowStart + windowSeconds

	res := Result{
		Limit:       limit,
		WindowStart: time.Unix(windowStart, 0).UTC(),
		WindowEnd:   time.Unix(windowEnd, 0).UTC(),
		RetryAfter:  retryAfter(windowStart, windowSeconds, nowUnix),
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.state[key]
	if st.windowStart != windowStart {
		st = windowState{windowStart: windowStart, count: 0}
	}
	if st.count >= limit {
		// Reject without advancing the count.
		st.count = limit
		c.state[key] = st
		res.Allowed = false
		res.Count = st.count
		return res, nil
	}
	st.count++
	c.state[key] = st
	res.Allowed = true
	res.Count = st.count
	return res, nil
}

// Count returns the current count for key in the given window, for tests.
func (c *Counter) Count(key string) (int, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, ok := c.state[key]
	return st.count, ok
}

// Purge drops entries whose window is strictly before windowStartUnix. It
// bounds memory growth; callers may run it periodically.
func (c *Counter) Purge(beforeUnix int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, st := range c.state {
		if st.windowStart < beforeUnix {
			delete(c.state, k)
		}
	}
}

// SubjectSummary is the audit-safe subject key summary
// hex(sha256(subject_key))[:12] (rate-limit-v0.3.md §4).
func SubjectSummary(subjectKey string) string {
	sum := sha256.Sum256([]byte(subjectKey))
	return hex.EncodeToString(sum[:])[:12]
}

func retryAfter(windowStart, windowSeconds, nowUnix int64) time.Duration {
	remain := windowStart + windowSeconds - nowUnix
	if remain < 1 {
		remain = 1
	}
	if remain > windowSeconds {
		remain = windowSeconds
	}
	return time.Duration(remain) * time.Second
}

// floorDiv returns floor(a/b) for positive b, including negative a.
func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// _ is the compile-time assertion that Counter implements ports.RateLimitCounter.
var _ ports.RateLimitCounter = (*Counter)(nil)
