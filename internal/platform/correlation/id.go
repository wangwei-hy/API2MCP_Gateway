// 128-bit 随机关联 ID 生成与 context typed key 辅助；失败时提供非空 fallback 标识。
// 生产链路当前通过 ExecutionEvent 字段显式透传同一 ID（详见 final-report/F-02 观察项）。

// Package correlation generates and propagates the per-invocation correlation
// ID required by ADR-0009 and log-fields-v0.1.md §4.
//
// One tools/call invocation gets one 128-bit random ID, written into the
// context with a private typed key and reused by every phase. IDs are never
// empty: if random generation fails the caller degrades to FallbackID, which
// is non-empty but explicitly not a 128-bit random identifier.
package correlation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"time"
)

// idBytes is the number of random bytes in an ID: 16 bytes = 128 bits, rendered
// as 32 lower-case hexadecimal characters.
const idBytes = 16

// contextKey is a private, typed key so a plain string key (for example
// "correlation_id") used elsewhere can never collide with or shadow the ID.
type contextKey struct{}

var correlationKey contextKey

// Supplier implements ports.CorrelationSupplier using crypto/rand. It is a
// zero-value type, safe for concurrent use and holds no mutable state.
type Supplier struct{}

// NewID returns a 128-bit random ID as 32 lower-case hexadecimal characters.
// Random source errors are returned unchanged so the caller can fall back.
func (Supplier) NewID() (string, error) {
	var raw [idBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// WithID returns a context carrying id. An empty id is never stored and is
// treated as "no correlation ID"; a nil context is replaced with
// context.Background so callers cannot panic.
func WithID(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, correlationKey, id)
}

// IDFromContext returns the correlation ID stored in ctx. It reports false
// when ctx is nil, the key is absent, or the stored value is not a non-empty
// string.
func IDFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	id, ok := ctx.Value(correlationKey).(string)
	if !ok || id == "" {
		return "", false
	}
	return id, true
}

// fallbackCounter makes fallback IDs unique when several calls happen within
// the same clock tick. It is the only mutable state in the package and is
// accessed atomically.
var fallbackCounter atomic.Uint64

// FallbackID returns a non-empty degraded identifier for use only when
// NewID fails (CORRELATION_FALLBACK). It is derived from the current UTC time
// and an atomic counter, so it is unique per process invocation but is NOT a
// 128-bit random ID and must not be used when randomness is available. The
// prefix makes the degraded origin visible in logs.
func FallbackID() string {
	now := uint64(time.Now().UTC().UnixNano())
	count := fallbackCounter.Add(1)
	return fmt.Sprintf("fallback-%016x-%016x", now, count)
}
