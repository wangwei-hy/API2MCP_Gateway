// 实现 ports.ExecutionEventSink：把领域执行事件映射为 v0.1 十个结构化日志字段
// 与 v0.2 四个可选字段（test/server_id/server_name/warning，CR-V02-0004）。
// ts 由 Emit 时的统一时钟生成，started_at 来自事件入口时间；所有字符串值经统一脱敏，
// 写失败只降级返回，不影响业务调用结果。

// Package logging adapts one domain execution event into the stable structured
// log record defined by log-fields-v0.1.md §2 and log-fields-v0.2.md §2.
//
// It is the only package that generates ts and maps domain.ExecutionEvent to
// the frozen field set. The v0.1 ten fields are always mapped; the four v0.2
// optional fields (test, server_id, server_name, warning) are emitted only when
// non-zero, so a v0.1 event keeps its exact ten-field line. Every string value
// is passed through platform/redact before it is written, including at debug
// level and for test events, and no request or response payload is ever
// emitted. Write failures degrade to an error for the caller; they never panic
// and never fail the business call.
package logging

import (
	"context"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
	platformlog "github.com/api2mcp/gateway/internal/platform/logging"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

// correlationUnavailable is the fixed, non-empty placeholder written when an
// ExecutionEvent carries an empty correlation ID. log-fields-v0.1.md §4
// forbids emitting an empty identifier; this adapter keeps the record (so the
// degraded event is still observable) and marks the degradation instead of
// dropping the event.
const correlationUnavailable = "correlation-unavailable"

// Sink implements ports.ExecutionEventSink.
//
// All configuration is immutable after construction. JSONWriter serializes
// whole records under its own mutex, so concurrent Emit calls are safe and
// lines never interleave. Sink holds no mutable state and there is no package
// level mutable state in this package.
type Sink struct {
	writer *platformlog.JSONWriter
	clock  platformlog.Clock
	level  platformlog.Level
}

var _ ports.ExecutionEventSink = (*Sink)(nil)

// NewSink assembles an execution-event sink.
//
// A nil writer is an assembly error (Internal/INTERNAL). A level outside
// debug/info/warn/error is also an assembly error. A nil clock defaults to
// logging.SystemClock{} so production callers do not have to provide one;
// tests inject a deterministic clock instead. Assembly errors never echo a
// sensitive value.
func NewSink(w *platformlog.JSONWriter, clock platformlog.Clock, level platformlog.Level) (*Sink, error) {
	if w == nil {
		return nil, internalError("logging sink: nil JSON writer")
	}
	if level < platformlog.LevelDebug || level > platformlog.LevelError {
		return nil, internalError("logging sink: invalid log level")
	}
	if clock == nil {
		clock = platformlog.SystemClock{}
	}
	return &Sink{writer: w, clock: clock, level: level}, nil
}

// Emit writes one execution event as a single JSON line.
//
// ctx is deliberately ignored: the write is an in-memory, non-blocking
// operation with no downstream I/O to cancel, and a cancelled context must
// never turn a log write into a business failure. No context.Background() is
// substituted, so the caller's cancellation semantics are untouched.
//
// The mapping is authoritative in log-fields-v0.1.md §2 plus the v0.2
// additions in log-fields-v0.2.md §2 (CR-V02-0004): ts and level are generated
// here, started_at comes from the event, tool and error_category are optional,
// upstream_status appears only when greater than zero, and test/server_id/
// server_name/warning appear only when non-zero. A negative duration_ms or a
// failure without error_category is rejected before any bytes are written, so
// a malformed record is never emitted. All string values go through
// redact.Value, including at debug level and for test events.
func (s *Sink) Emit(ctx context.Context, e domain.ExecutionEvent) error {
	_ = ctx

	if s == nil || s.writer == nil || s.clock == nil {
		return internalError("logging sink: not initialized")
	}
	if e.DurationMS < 0 {
		return internalError("logging sink: negative duration_ms")
	}
	if e.ResultStatus == domain.ResultFailure && e.ErrorCategory == "" {
		return internalError("logging sink: failure event missing error_category")
	}

	correlationID := e.CorrelationID
	if correlationID == "" {
		correlationID = correlationUnavailable
	}

	fields := map[string]any{
		"ts":             redact.Value("ts", s.clock.Now().UTC().Format(time.RFC3339Nano)),
		"level":          redact.Value("level", s.level.String()),
		"correlation_id": redact.Value("correlation_id", correlationID),
		"phase":          redact.Value("phase", string(e.Phase)),
		"started_at":     redact.Value("started_at", e.StartedAt.UTC().Format(time.RFC3339Nano)),
		"duration_ms":    e.DurationMS,
		"result_status":  redact.Value("result_status", string(e.ResultStatus)),
	}
	if e.Tool != "" {
		fields["tool"] = redact.Value("tool", e.Tool)
	}
	if e.ErrorCategory != "" {
		fields["error_category"] = redact.Value("error_category", string(e.ErrorCategory))
	}
	if e.UpstreamStatus > 0 {
		fields["upstream_status"] = e.UpstreamStatus
	}
	// v0.2 optional fields (CR-V02-0004): zero values are omitted so the v0.1
	// ten-field line remains byte-identical.
	if e.Test {
		fields["test"] = true
	}
	if e.ServerID != "" {
		fields["server_id"] = redact.Value("server_id", e.ServerID)
	}
	if e.ServerName != "" {
		fields["server_name"] = redact.Value("server_name", e.ServerName)
	}
	if e.Warning != "" {
		fields["warning"] = redact.Value("warning", e.Warning)
	}

	if err := s.writer.Write(fields); err != nil {
		// The underlying message is redacted before it is attached so a
		// write failure can never leak a credential-shaped value.
		return internalError("logging sink: write execution event: " + redact.Error(err.Error()))
	}
	return nil
}

// internalError builds the Internal/INTERNAL error used for assembly and
// degraded-write failures. Every message is passed through the shared
// redactor so the error text is safe to log or return.
func internalError(message string) error {
	return &domain.GatewayError{
		Category: domain.CategoryInternal,
		Code:     domain.CodeInternal,
		Message:  redact.Error(message),
	}
}
