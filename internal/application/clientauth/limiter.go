// 进程内 Client 认证失败限速器：键 (source_ip, key_prefix)，无前缀时退化为
// source_ip（rate-limit-v0.3.md §2.6、DD-v0.3.md §3.2、T-V03-10）。
//
// 与 Tool 限流（application/ratelimit）完全独立：本限速器只统计认证失败，超限
// 统一 401 AUTH_INVALID_CREDENTIAL + AUTHRATE_LIMITED 审计。

package clientauth

import (
	"context"
	"sync"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
)

// defaultLimiter is the in-process failure limiter.
type defaultLimiter struct {
	clock     ports.Clock
	threshold int
	window    time.Duration
	backoff   time.Duration

	mu    sync.Mutex
	state map[string]limiterEntry
}

type limiterEntry struct {
	windowStart time.Time
	count       int
	until       time.Time
}

// NewFailureLimiter builds a (source_ip, key_prefix)-keyed failure limiter.
func NewFailureLimiter(clock ports.Clock, threshold int, window, backoff time.Duration) FailureLimiter {
	if clock == nil {
		clock = systemClock{}
	}
	if threshold <= 0 {
		threshold = 20
	}
	if window <= 0 {
		window = 5 * time.Minute
	}
	if backoff <= 0 {
		backoff = 15 * time.Minute
	}
	return &defaultLimiter{clock: clock, threshold: threshold, window: window, backoff: backoff, state: map[string]limiterEntry{}}
}

func (l *defaultLimiter) key(sourceIP, keyPrefix string) string {
	if keyPrefix == "" {
		return sourceIP
	}
	return sourceIP + "|" + keyPrefix
}

func (l *defaultLimiter) Allow(ctx context.Context, sourceIP, keyPrefix string) (bool, time.Duration, error) {
	now := l.clock.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.state[l.key(sourceIP, keyPrefix)]
	if ok && now.Before(e.until) {
		return false, e.until.Sub(now), nil
	}
	return true, 0, nil
}

func (l *defaultLimiter) RecordFailure(ctx context.Context, sourceIP, keyPrefix string) error {
	now := l.clock.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	k := l.key(sourceIP, keyPrefix)
	e, ok := l.state[k]
	if !ok || now.Sub(e.windowStart) >= l.window {
		e = limiterEntry{windowStart: now}
	}
	e.count++
	if e.count >= l.threshold {
		e.until = now.Add(l.backoff)
		e.count = 0
		e.windowStart = now
	}
	l.state[k] = e
	return nil
}

func (l *defaultLimiter) Reset(ctx context.Context, sourceIP, keyPrefix string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.state, l.key(sourceIP, keyPrefix))
	return nil
}

var _ FailureLimiter = (*defaultLimiter)(nil)
