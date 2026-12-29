// Package clock 提供 ports.Clock 的生产实现：系统 UTC 时钟（G-08、
// config-logging-v0.3.md §1.2）。
//
// 所有时间相关判定都必须通过注入的 Clock.Now() 读取，禁止在业务路径直接调用
// time.Now()；测试注入确定性假时钟，避免 time.Sleep 等待会话/锁定/过期。
package clock

import (
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
)

// System is the production ports.Clock returning UTC time.
type System struct{}

// Now returns time.Now in UTC.
func (System) Now() time.Time {
	return time.Now().UTC()
}

// Fixed is a deterministic clock that advances only when explicitly told to.
// It is used by tests and never in production wiring.
type Fixed struct {
	t time.Time
}

// NewFixed returns a Fixed clock pinned at t (converted to UTC).
func NewFixed(t time.Time) *Fixed {
	return &Fixed{t: t.UTC()}
}

// Now returns the pinned time.
func (f *Fixed) Now() time.Time {
	if f == nil {
		return time.Time{}
	}
	return f.t
}

// Advance moves the clock forward by d.
func (f *Fixed) Advance(d time.Duration) {
	if f == nil {
		return
	}
	f.t = f.t.Add(d)
}

var (
	_ ports.Clock = System{}
	_ ports.Clock = (*Fixed)(nil)
)
