// 进程内登录失败限速器：账号机制与 IP 机制双独立计数（REQ-0301 FR-0301-8、
// admin-api-v0.3.md §2、DD-v0.3.md §3.1、T-V03-08）。
//
// 冻结语义：
//   - 账号：窗口内 ≥N 次失败 → 锁定 T（默认 5 次 / 5 分钟 → 15 分钟）；
//   - IP：窗口内 ≥M 次失败 → 退避 T（默认 20 次 / 5 分钟 → 15 分钟）；
//   - 被拒期间统一 401 AUTH_INVALID_CREDENTIAL + Retry-After，不泄露账号是否存在；
//   - 时间全部来自注入的 Clock；进程重启可重置（FR-0301-8 已说明）；
//   - 内存有界：过期条目在访问时清理。
//
// 本文件属 internal/application/adminauth，供 adminauth 与 clientauth 复用同一
// 计数形状（clientauth 使用自己的实例与键）。

package adminauth

import (
	"context"
	"sync"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
)

// failureWindow is one fixed-window failure counter.
type failureWindow struct {
	windowStart time.Time
	count       int
	lockedUntil time.Time
}

// FailureLimiter implements ports.LoginRateLimiter with one account mechanism
// and one IP mechanism. It is safe for concurrent use.
type FailureLimiter struct {
	clock ports.Clock

	accountThreshold int
	accountWindow    time.Duration
	accountLock      time.Duration

	ipThreshold int
	ipWindow    time.Duration
	ipBackoff   time.Duration

	mu         sync.Mutex
	accounts   map[string]failureWindow
	ips        map[string]failureWindow
	lastReason string
}

// FailureLimiterOptions configures both mechanisms.
type FailureLimiterOptions struct {
	Clock            ports.Clock
	AccountThreshold int
	AccountWindow    time.Duration
	AccountLock      time.Duration
	IPThreshold      int
	IPWindow         time.Duration
	IPBackoff        time.Duration
}

// NewFailureLimiter builds a limiter with the given mechanisms. Zero values fall
// back to the frozen defaults.
func NewFailureLimiter(opts FailureLimiterOptions) *FailureLimiter {
	if opts.Clock == nil {
		opts.Clock = systemClock{}
	}
	if opts.AccountThreshold <= 0 {
		opts.AccountThreshold = 5
	}
	if opts.AccountWindow <= 0 {
		opts.AccountWindow = 5 * time.Minute
	}
	if opts.AccountLock <= 0 {
		opts.AccountLock = 15 * time.Minute
	}
	if opts.IPThreshold <= 0 {
		opts.IPThreshold = 20
	}
	if opts.IPWindow <= 0 {
		opts.IPWindow = 5 * time.Minute
	}
	if opts.IPBackoff <= 0 {
		opts.IPBackoff = 15 * time.Minute
	}
	return &FailureLimiter{
		clock:            opts.Clock,
		accountThreshold: opts.AccountThreshold,
		accountWindow:    opts.AccountWindow,
		accountLock:      opts.AccountLock,
		ipThreshold:      opts.IPThreshold,
		ipWindow:         opts.IPWindow,
		ipBackoff:        opts.IPBackoff,
		accounts:         map[string]failureWindow{},
		ips:              map[string]failureWindow{},
	}
}

// Allow reports whether a login attempt may proceed.
//
// When it returns false, RetryAfter is positive. The second mechanism (IP) is
// reported through the returned reason string out-of-band by ReasonOf.
func (l *FailureLimiter) Allow(ctx context.Context, username, sourceIP string) (bool, time.Duration, error) {
	now := l.clock.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()

	if retry, blocked := l.blocked(l.accounts, username, now); blocked {
		l.lastReason = "account"
		return false, retry, nil
	}
	if retry, blocked := l.blocked(l.ips, sourceIP, now); blocked {
		l.lastReason = "ip"
		return false, retry, nil
	}
	l.lastReason = ""
	return true, 0, nil
}

// ReasonOf returns the mechanism that caused the last denial ("account", "ip"
// or ""). It is used for the audit reason_detail.
func (l *FailureLimiter) ReasonOf() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastReason
}

// RecordFailure increments both counters and applies the lock when a threshold
// is reached.
func (l *FailureLimiter) RecordFailure(ctx context.Context, username, sourceIP string) error {
	now := l.clock.Now().UTC()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bump(l.accounts, username, now, l.accountThreshold, l.accountWindow, l.accountLock)
	l.bump(l.ips, sourceIP, now, l.ipThreshold, l.ipWindow, l.ipBackoff)
	return nil
}

// Reset clears both counters for the account and IP after a successful login.
func (l *FailureLimiter) Reset(ctx context.Context, username, sourceIP string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.accounts, username)
	delete(l.ips, sourceIP)
	return nil
}

func (l *FailureLimiter) blocked(state map[string]failureWindow, key string, now time.Time) (time.Duration, bool) {
	if key == "" {
		return 0, false
	}
	entry, ok := state[key]
	if !ok {
		return 0, false
	}
	if now.Before(entry.lockedUntil) {
		return entry.lockedUntil.Sub(now), true
	}
	return 0, false
}

func (l *FailureLimiter) bump(state map[string]failureWindow, key string, now time.Time, threshold int, window, lock time.Duration) {
	if key == "" {
		return
	}
	entry, ok := state[key]
	if !ok || now.Sub(entry.windowStart) >= window {
		entry = failureWindow{windowStart: now, count: 0}
	}
	entry.count++
	if entry.count >= threshold {
		entry.lockedUntil = now.Add(lock)
		entry.count = 0
		entry.windowStart = now
	}
	state[key] = entry
	// Bounded memory: drop wholly-expired entries opportunistically.
	if len(state) > 4096 {
		for k, v := range state {
			if now.Sub(v.windowStart) >= window && now.After(v.lockedUntil) {
				delete(state, k)
			}
		}
	}
}

var _ ports.LoginRateLimiter = (*FailureLimiter)(nil)
