// 结构化日志基座：级别、统一时钟与 JSON writer；供 adapter/logging 补充 ts 字段。
// 日志级别来自配置，所有输出最终由 platform/redact 处理。

// Package logging provides the low-level logging infrastructure for the
// gateway: a log level type, a clock abstraction and a concurrency-safe JSON
// line writer.
//
// It deliberately does not know about the ten execution-log fields, phases or
// redaction policy. Mapping domain.ExecutionEvent to those fields, generating
// ts, applying redaction and degrading on write errors belong to the logging
// adapter (REQ-0107 / adapter/logging).
package logging

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Level is a log severity. The zero value is LevelDebug, matching iota order.
type Level int

const (
	// LevelDebug is the most verbose level. It is still redacted by callers.
	LevelDebug Level = iota
	// LevelInfo is the default level.
	LevelInfo
	// LevelWarn reports recoverable problems.
	LevelWarn
	// LevelError reports failures.
	LevelError
)

// ErrInvalidLevel is returned by ParseLevel for anything outside the four
// contract values. The offending input is deliberately not echoed, because it
// could itself contain a credential-shaped string.
var ErrInvalidLevel = errors.New("logging: invalid log level (want debug, info, warn or error)")

// ParseLevel parses a configuration log level. Matching is case-insensitive
// and ignores surrounding whitespace; no other spellings are accepted. On
// error it returns LevelInfo together with ErrInvalidLevel.
func ParseLevel(value string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug":
		return LevelDebug, nil
	case "info":
		return LevelInfo, nil
	case "warn":
		return LevelWarn, nil
	case "error":
		return LevelError, nil
	default:
		return LevelInfo, ErrInvalidLevel
	}
}

// String returns the stable lower-case name of the level. An out-of-range
// value renders as "unknown" instead of panicking.
func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "debug"
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "unknown"
	}
}

// Clock supplies the current time. It lets tests make timestamps
// deterministic without changing production behavior.
type Clock interface {
	Now() time.Time
}

// SystemClock is the production Clock backed by time.Now.
type SystemClock struct{}

// Now returns the current local time, exactly as time.Now does.
func (SystemClock) Now() time.Time {
	return time.Now()
}

// FuncClock adapts a function to Clock. A nil FuncClock returns the zero time
// rather than panicking, so a misconfigured test clock cannot crash a process.
type FuncClock func() time.Time

// Now calls the underlying function.
func (f FuncClock) Now() time.Time {
	if f == nil {
		return time.Time{}
	}
	return f()
}

var (
	_ Clock = SystemClock{}
	_ Clock = FuncClock(nil)
)

// JSONWriter writes one JSON object per line to an io.Writer. A single mutex
// serializes whole records, so concurrent callers never interleave bytes and
// every line is independently parseable.
//
// It writes exactly the map it is given; it does not add ts, level,
// correlation_id or any other business field, and it does not redact. Callers
// must redact values before calling Write.
type JSONWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// NewJSONWriter wraps w. A nil w is allowed; Write then returns an error
// instead of panicking, which lets callers construct the writer first and
// validate later.
func NewJSONWriter(w io.Writer) *JSONWriter {
	return &JSONWriter{w: w}
}

// Write marshals fields as a single JSON object, appends a newline and writes
// it as one locked operation. Map keys are emitted in sorted order by
// encoding/json, so output is deterministic. A nil map is written as "{}".
//
// Marshal and write failures are returned to the caller; Write never panics.
// A short write is reported as io.ErrShortWrite. A writer that fails after
// accepting bytes may leave a partial final line; the caller treats the sink
// as degraded from then on.
func (j *JSONWriter) Write(fields map[string]any) error {
	if j == nil {
		return errors.New("logging: nil JSONWriter")
	}
	j.mu.Lock()
	defer j.mu.Unlock()

	if j.w == nil {
		return errors.New("logging: nil output writer")
	}
	if fields == nil {
		fields = map[string]any{}
	}

	record, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("logging: marshal JSON record: %w", err)
	}
	line := make([]byte, 0, len(record)+1)
	line = append(line, record...)
	line = append(line, '\n')

	written, err := j.w.Write(line)
	if err != nil {
		return fmt.Errorf("logging: write JSON record: %w", err)
	}
	if written != len(line) {
		return fmt.Errorf("logging: write JSON record: %w", io.ErrShortWrite)
	}
	return nil
}
