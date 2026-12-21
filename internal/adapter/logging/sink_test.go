package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/domain"
	platformlog "github.com/api2mcp/gateway/internal/platform/logging"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

const testCorrelationID = "0123456789abcdef0123456789abcdef"

var (
	testClockTS   = time.Date(2026, 12, 3, 10, 2, 3, 123456789, time.UTC)
	testStartedAt = time.Date(2026, 12, 3, 10, 0, 0, 58_000_000, time.UTC)
)

func TestEmitMapsTenFields(t *testing.T) {
	t.Parallel()

	startedAt := mustParseTime(t, "2026-12-03T10:00:00.058Z")
	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)

	event := domain.ExecutionEvent{
		CorrelationID:  testCorrelationID,
		Phase:          domain.PhaseUpstream,
		Tool:           "getPetById",
		StartedAt:      startedAt,
		DurationMS:     42,
		ResultStatus:   domain.ResultFailure,
		ErrorCategory:  domain.CategoryUpstream,
		UpstreamStatus: 502,
	}
	if err := sink.Emit(context.Background(), event); err != nil {
		t.Fatalf("Emit returned unexpected error: %v", err)
	}

	lines := recordLines(t, buffer.String())
	if len(lines) != 1 {
		t.Fatalf("output has %d lines, want 1: %q", len(lines), buffer.String())
	}
	record := decodeRecord(t, lines[0])

	assertExactKeys(t, record,
		"ts", "level", "correlation_id", "phase", "tool", "started_at",
		"duration_ms", "result_status", "error_category", "upstream_status",
	)

	if got := record["ts"]; got != "2026-12-03T10:02:03.123456789Z" {
		t.Fatalf("ts = %v, want clock-generated timestamp", got)
	}
	if got := record["level"]; got != "info" {
		t.Fatalf("level = %v, want info", got)
	}
	if got := record["correlation_id"]; got != testCorrelationID {
		t.Fatalf("correlation_id = %v, want %q", got, testCorrelationID)
	}
	if got := record["phase"]; got != "upstream" {
		t.Fatalf("phase = %v, want upstream", got)
	}
	if got := record["tool"]; got != "getPetById" {
		t.Fatalf("tool = %v, want getPetById", got)
	}
	if got := record["started_at"]; got != "2026-12-03T10:00:00.058Z" {
		t.Fatalf("started_at = %v, want event supplied timestamp", got)
	}
	if got := jsonNumber(t, record, "duration_ms"); got != "42" {
		t.Fatalf("duration_ms = %s, want 42", got)
	}
	if got := record["result_status"]; got != "failure" {
		t.Fatalf("result_status = %v, want failure", got)
	}
	if got := record["error_category"]; got != "Upstream" {
		t.Fatalf("error_category = %v, want Upstream", got)
	}
	if got := jsonNumber(t, record, "upstream_status"); got != "502" {
		t.Fatalf("upstream_status = %s, want 502", got)
	}

	// ts and started_at have different sources: Emit's clock versus the
	// event. Both must parse as RFC3339 and remain distinct.
	ts, err := time.Parse(time.RFC3339Nano, record["ts"].(string))
	if err != nil {
		t.Fatalf("ts is not RFC3339: %v", err)
	}
	started, err := time.Parse(time.RFC3339Nano, record["started_at"].(string))
	if err != nil {
		t.Fatalf("started_at is not RFC3339: %v", err)
	}
	if ts.Equal(started) {
		t.Fatalf("ts = started_at = %v; they must come from different sources", ts)
	}
	if !ts.Equal(testClockTS) {
		t.Fatalf("ts = %v, want injected clock %v", ts, testClockTS)
	}
	if !started.Equal(startedAt) {
		t.Fatalf("started_at = %v, want event value %v", started, startedAt)
	}
}

func TestEmitSerializesZeroStartedAtWithoutPanic(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.ExecutionEvent{
		CorrelationID: testCorrelationID,
		Phase:         domain.PhaseMCP,
		StartedAt:     time.Time{},
		ResultStatus:  domain.ResultSuccess,
	}
	if err := sink.Emit(context.Background(), event); err != nil {
		t.Fatalf("Emit returned unexpected error: %v", err)
	}

	record := decodeRecord(t, singleLine(t, buffer.String()))
	if got := record["started_at"]; got != "0001-01-01T00:00:00Z" {
		t.Fatalf("started_at = %v, want serialized zero time", got)
	}
}

func TestEmitOptionalFieldsFollowContract(t *testing.T) {
	t.Parallel()

	startedAt := mustParseTime(t, "2026-12-03T10:01:00Z")
	tests := []struct {
		name           string
		event          domain.ExecutionEvent
		wantTool       bool
		wantError      bool
		wantUpstream   bool
		wantFieldCount int
	}{
		{
			name: "success without optional fields",
			event: domain.ExecutionEvent{
				CorrelationID: testCorrelationID,
				Phase:         domain.PhaseResult,
				StartedAt:     startedAt,
				DurationMS:    1,
				ResultStatus:  domain.ResultSuccess,
			},
			wantFieldCount: 7,
		},
		{
			name: "failure with category and no upstream request",
			event: domain.ExecutionEvent{
				CorrelationID: testCorrelationID,
				Phase:         domain.PhaseValidation,
				Tool:          "getPetById",
				StartedAt:     startedAt,
				DurationMS:    1,
				ResultStatus:  domain.ResultFailure,
				ErrorCategory: domain.CategoryValidation,
			},
			wantTool:       true,
			wantError:      true,
			wantFieldCount: 9,
		},
		{
			name: "zero upstream status is omitted",
			event: domain.ExecutionEvent{
				CorrelationID:  testCorrelationID,
				Phase:          domain.PhaseUpstream,
				Tool:           "getPetById",
				StartedAt:      startedAt,
				DurationMS:     2,
				ResultStatus:   domain.ResultSuccess,
				UpstreamStatus: 0,
			},
			wantTool:       true,
			wantFieldCount: 8,
		},
		{
			name: "negative upstream status is omitted",
			event: domain.ExecutionEvent{
				CorrelationID:  testCorrelationID,
				Phase:          domain.PhaseUpstream,
				StartedAt:      startedAt,
				DurationMS:     2,
				ResultStatus:   domain.ResultSuccess,
				UpstreamStatus: -1,
			},
			wantFieldCount: 7,
		},
		{
			name: "positive upstream status is present",
			event: domain.ExecutionEvent{
				CorrelationID:  testCorrelationID,
				Phase:          domain.PhaseUpstream,
				Tool:           "getPetById",
				StartedAt:      startedAt,
				DurationMS:     3,
				ResultStatus:   domain.ResultSuccess,
				UpstreamStatus: 204,
			},
			wantTool:       true,
			wantUpstream:   true,
			wantFieldCount: 9,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
			if err := sink.Emit(context.Background(), tt.event); err != nil {
				t.Fatalf("Emit returned unexpected error: %v", err)
			}
			record := decodeRecord(t, singleLine(t, buffer.String()))
			if len(record) != tt.wantFieldCount {
				t.Fatalf("field count = %d, want %d: %v", len(record), tt.wantFieldCount, record)
			}
			if _, ok := record["tool"]; ok != tt.wantTool {
				t.Fatalf("tool presence = %v, want %v", ok, tt.wantTool)
			}
			if _, ok := record["error_category"]; ok != tt.wantError {
				t.Fatalf("error_category presence = %v, want %v", ok, tt.wantError)
			}
			if _, ok := record["upstream_status"]; ok != tt.wantUpstream {
				t.Fatalf("upstream_status presence = %v, want %v", ok, tt.wantUpstream)
			}
		})
	}
}

func TestEmitUsesConfiguredLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		level platformlog.Level
		want  string
	}{
		{platformlog.LevelDebug, "debug"},
		{platformlog.LevelInfo, "info"},
		{platformlog.LevelWarn, "warn"},
		{platformlog.LevelError, "error"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()

			sink, buffer := newTestSink(t, testClockTS, tt.level)
			if err := sink.Emit(context.Background(), validSuccessEvent()); err != nil {
				t.Fatalf("Emit returned unexpected error: %v", err)
			}
			record := decodeRecord(t, singleLine(t, buffer.String()))
			if got := record["level"]; got != tt.want {
				t.Fatalf("level = %v, want %q", got, tt.want)
			}
		})
	}
}

func TestNewSinkRejectsNilWriterAndInvalidLevel(t *testing.T) {
	t.Parallel()

	clock := fixedClock(testClockTS)

	_, err := NewSink(nil, clock, platformlog.LevelInfo)
	assertInternalError(t, err)
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("assembly error must not echo sensitive values: %v", err)
	}

	for _, level := range []platformlog.Level{-1, 4, 99} {
		level := level
		t.Run(fmt.Sprintf("invalid-level-%d", int(level)), func(t *testing.T) {
			t.Parallel()

			var buffer bytes.Buffer
			_, err := NewSink(platformlog.NewJSONWriter(&buffer), clock, level)
			assertInternalError(t, err)
			if buffer.Len() != 0 {
				t.Fatalf("invalid level wrote output: %q", buffer.String())
			}
		})
	}

	for _, level := range []platformlog.Level{
		platformlog.LevelDebug,
		platformlog.LevelInfo,
		platformlog.LevelWarn,
		platformlog.LevelError,
	} {
		level := level
		t.Run(fmt.Sprintf("valid-level-%d", int(level)), func(t *testing.T) {
			t.Parallel()

			var buffer bytes.Buffer
			sink, err := NewSink(platformlog.NewJSONWriter(&buffer), clock, level)
			if err != nil {
				t.Fatalf("NewSink(level=%d) returned unexpected error: %v", int(level), err)
			}
			if sink == nil {
				t.Fatal("NewSink returned a nil Sink without an error")
			}
		})
	}
}

func TestNewSinkDefaultsNilClockToSystemClock(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	sink, err := NewSink(platformlog.NewJSONWriter(&buffer), nil, platformlog.LevelInfo)
	if err != nil {
		t.Fatalf("NewSink with nil clock returned unexpected error: %v", err)
	}
	if err := sink.Emit(context.Background(), validSuccessEvent()); err != nil {
		t.Fatalf("Emit returned unexpected error: %v", err)
	}

	record := decodeRecord(t, singleLine(t, buffer.String()))
	ts, ok := record["ts"].(string)
	if !ok || ts == "" {
		t.Fatalf("ts = %v, want a non-empty string", record["ts"])
	}
	parsed, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t.Fatalf("system clock ts is not RFC3339: %v", err)
	}
	if parsed.IsZero() || parsed.Year() < 2000 {
		t.Fatalf("system clock ts = %v, want current time", parsed)
	}
}

func TestNilOrZeroSinkEmitReturnsError(t *testing.T) {
	t.Parallel()

	var nilSink *Sink
	assertInternalError(t, nilSink.Emit(context.Background(), validSuccessEvent()))

	var zero Sink
	assertInternalError(t, zero.Emit(context.Background(), validSuccessEvent()))
}

func TestEmitCorrelationIDIsStableAndNeverEmpty(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := validSuccessEvent()
	event.CorrelationID = testCorrelationID
	for i := 0; i < 3; i++ {
		if err := sink.Emit(context.Background(), event); err != nil {
			t.Fatalf("Emit %d returned unexpected error: %v", i, err)
		}
	}

	lines := recordLines(t, buffer.String())
	if len(lines) != 3 {
		t.Fatalf("output has %d lines, want 3", len(lines))
	}
	for i, line := range lines {
		record := decodeRecord(t, line)
		if got := record["correlation_id"]; got != testCorrelationID {
			t.Fatalf("line %d correlation_id = %v, want %q", i, got, testCorrelationID)
		}
	}

	var fallbackBuffer bytes.Buffer
	fallbackSink, err := NewSink(platformlog.NewJSONWriter(&fallbackBuffer), fixedClock(testClockTS), platformlog.LevelInfo)
	if err != nil {
		t.Fatalf("NewSink returned unexpected error: %v", err)
	}
	emptyIDEvent := validSuccessEvent()
	emptyIDEvent.CorrelationID = ""
	if err := fallbackSink.Emit(context.Background(), emptyIDEvent); err != nil {
		t.Fatalf("Emit with empty correlation ID returned unexpected error: %v", err)
	}
	record := decodeRecord(t, singleLine(t, fallbackBuffer.String()))
	got, ok := record["correlation_id"].(string)
	if !ok {
		t.Fatalf("correlation_id = %v, want a string", record["correlation_id"])
	}
	if got == "" {
		t.Fatal("empty correlation ID produced an empty output ID")
	}
	if got != correlationUnavailable {
		t.Fatalf("correlation_id = %q, want fallback %q", got, correlationUnavailable)
	}
}

func TestEmitRedactsAllStringFieldsAtEveryLevel(t *testing.T) {
	t.Parallel()

	levels := []struct {
		name  string
		level platformlog.Level
		want  string
	}{
		{"debug", platformlog.LevelDebug, "debug"},
		{"info", platformlog.LevelInfo, "info"},
		{"warn", platformlog.LevelWarn, "warn"},
		{"error", platformlog.LevelError, "error"},
	}
	for _, level := range levels {
		level := level
		t.Run(level.name, func(t *testing.T) {
			t.Parallel()

			sink, buffer := newTestSink(t, testClockTS, level.level)
			event := domain.ExecutionEvent{
				CorrelationID: "Bearer SECRET_CORR_0107",
				Phase:         domain.PhaseValidation,
				Tool:          "getPetById Bearer abc SECRET_TOKEN_0107",
				StartedAt:     mustParseTime(t, "2026-12-03T10:01:30.5Z"),
				DurationMS:    5,
				ResultStatus:  domain.ResultFailure,
				ErrorCategory: domain.ErrorCategory("SECRET_KEY_0107"),
			}
			if err := sink.Emit(context.Background(), event); err != nil {
				t.Fatalf("Emit returned unexpected error: %v", err)
			}

			output := buffer.String()
			for _, forbidden := range []string{
				"SECRET_CORR_0107",
				"SECRET_TOKEN_0107",
				"SECRET_KEY_0107",
				"Bearer abc",
			} {
				if strings.Contains(output, forbidden) {
					t.Fatalf("%s output leaked %q: %s", level.name, forbidden, output)
				}
			}

			record := decodeRecord(t, singleLine(t, output))
			if got := record["level"]; got != level.want {
				t.Fatalf("level = %v, want %q", got, level.want)
			}
			tool, ok := record["tool"].(string)
			if !ok || !strings.Contains(tool, "getPetById") {
				t.Fatalf("tool = %v, want retained locating information", record["tool"])
			}
			if strings.Contains(tool, "SECRET_TOKEN_0107") || strings.Contains(tool, "Bearer abc") {
				t.Fatalf("tool = %q still contains a credential", tool)
			}
			errorCategory, ok := record["error_category"].(string)
			if !ok || errorCategory != redact.Placeholder {
				t.Fatalf("error_category = %v, want %q", record["error_category"], redact.Placeholder)
			}
			correlation, ok := record["correlation_id"].(string)
			if !ok || correlation == "" {
				t.Fatalf("correlation_id = %v, want a non-empty string", record["correlation_id"])
			}
			if strings.Contains(correlation, "SECRET_CORR_0107") {
				t.Fatalf("correlation_id = %q still contains a credential", correlation)
			}

			// Redacting already-redacted output must be a no-op.
			if got := redact.Value("tool", tool); got != tool {
				t.Fatalf("redaction is not idempotent for tool: %q -> %q", tool, got)
			}
		})
	}
}

func TestEmitRedactionIsIdempotentForPreRedactedValues(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.ExecutionEvent{
		CorrelationID: "Bearer " + redact.Placeholder,
		Phase:         domain.PhaseResult,
		Tool:          "getPetById Bearer " + redact.Placeholder,
		StartedAt:     mustParseTime(t, "2026-12-03T10:01:00Z"),
		DurationMS:    1,
		ResultStatus:  domain.ResultFailure,
		ErrorCategory: domain.ErrorCategory(redact.Placeholder),
	}
	if err := sink.Emit(context.Background(), event); err != nil {
		t.Fatalf("Emit returned unexpected error: %v", err)
	}

	record := decodeRecord(t, singleLine(t, buffer.String()))
	if got := record["correlation_id"]; got != event.CorrelationID {
		t.Fatalf("correlation_id = %v, want %q", got, event.CorrelationID)
	}
	if got := record["tool"]; got != event.Tool {
		t.Fatalf("tool = %v, want %q", got, event.Tool)
	}
	if got := record["error_category"]; got != string(event.ErrorCategory) {
		t.Fatalf("error_category = %v, want %q", got, event.ErrorCategory)
	}
}

func TestEmitRejectsMalformedEventsWithoutWriting(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		event domain.ExecutionEvent
	}{
		{
			name: "failure without error_category",
			event: domain.ExecutionEvent{
				CorrelationID: testCorrelationID,
				Phase:         domain.PhaseValidation,
				StartedAt:     mustParseTime(t, "2026-12-03T10:01:00Z"),
				DurationMS:    1,
				ResultStatus:  domain.ResultFailure,
			},
		},
		{
			name: "negative duration on success",
			event: domain.ExecutionEvent{
				CorrelationID: testCorrelationID,
				Phase:         domain.PhaseResult,
				StartedAt:     mustParseTime(t, "2026-12-03T10:01:00Z"),
				DurationMS:    -1,
				ResultStatus:  domain.ResultSuccess,
			},
		},
		{
			name: "negative duration on failure",
			event: domain.ExecutionEvent{
				CorrelationID: testCorrelationID,
				Phase:         domain.PhaseUpstream,
				StartedAt:     mustParseTime(t, "2026-12-03T10:01:00Z"),
				DurationMS:    -5,
				ResultStatus:  domain.ResultFailure,
				ErrorCategory: domain.CategoryUpstream,
			},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
			assertInternalError(t, sink.Emit(context.Background(), tt.event))
			if buffer.Len() != 0 {
				t.Fatalf("malformed event wrote output: %q", buffer.String())
			}
		})
	}
}

func TestEmitDegradesOnWriteFailureWithoutPanic(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("synthetic disk failure Bearer SECRET_TOKEN_0107")
	sink, err := NewSink(platformlog.NewJSONWriter(errWriter{err: sentinel}), fixedClock(testClockTS), platformlog.LevelInfo)
	if err != nil {
		t.Fatalf("NewSink returned unexpected error: %v", err)
	}

	err = sink.Emit(context.Background(), validSuccessEvent())
	assertInternalError(t, err)
	if strings.Contains(err.Error(), "SECRET_TOKEN_0107") {
		t.Fatalf("degraded write error leaked a credential: %v", err)
	}
	if !strings.Contains(err.Error(), redact.Placeholder) {
		t.Fatalf("degraded write error = %v, want redacted cause", err)
	}
}

func TestSinkRemainsUsableAfterTransientWriteFailure(t *testing.T) {
	t.Parallel()

	writer := &failOnceWriter{err: errors.New("transient failure Bearer SECRET_TOKEN_0107")}
	sink, err := NewSink(platformlog.NewJSONWriter(writer), fixedClock(testClockTS), platformlog.LevelInfo)
	if err != nil {
		t.Fatalf("NewSink returned unexpected error: %v", err)
	}

	assertInternalError(t, sink.Emit(context.Background(), validSuccessEvent()))
	if writer.buffer.Len() != 0 {
		t.Fatalf("failed write produced output: %q", writer.buffer.String())
	}
	if err := sink.Emit(context.Background(), validSuccessEvent()); err != nil {
		t.Fatalf("second Emit returned unexpected error: %v", err)
	}

	lines := recordLines(t, writer.buffer.String())
	if len(lines) != 1 {
		t.Fatalf("successful write produced %d lines, want 1", len(lines))
	}
	record := decodeRecord(t, lines[0])
	if got := record["correlation_id"]; got != testCorrelationID {
		t.Fatalf("correlation_id = %v, want %q", got, testCorrelationID)
	}
}

func TestEmitIgnoresCanceledContext(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := sink.Emit(ctx, validSuccessEvent()); err != nil {
		t.Fatalf("Emit with canceled context returned unexpected error: %v", err)
	}
	if got := len(recordLines(t, buffer.String())); got != 1 {
		t.Fatalf("canceled context produced %d lines, want 1", got)
	}
}

func TestEmitConcurrentWritesDoNotInterleave(t *testing.T) {
	t.Parallel()

	const goroutines = 20
	const perGoroutine = 10
	const records = goroutines * perGoroutine

	var buffer bytes.Buffer
	sink, err := NewSink(platformlog.NewJSONWriter(&buffer), fixedClock(testClockTS), platformlog.LevelInfo)
	if err != nil {
		t.Fatalf("NewSink returned unexpected error: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, records)
	for worker := 0; worker < goroutines; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for seq := 0; seq < perGoroutine; seq++ {
				event := validSuccessEvent()
				event.CorrelationID = fmt.Sprintf("%032x", worker*perGoroutine+seq)
				event.DurationMS = int64(seq)
				if err := sink.Emit(context.Background(), event); err != nil {
					errs <- err
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Emit returned error: %v", err)
	}

	lines := recordLines(t, buffer.String())
	if len(lines) != records {
		t.Fatalf("output has %d lines, want %d", len(lines), records)
	}
	seen := make(map[string]struct{}, records)
	for i, line := range lines {
		record := decodeRecord(t, line)
		id, ok := record["correlation_id"].(string)
		if !ok || id == "" {
			t.Fatalf("line %d correlation_id = %v, want a non-empty string", i, record["correlation_id"])
		}
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("duplicate correlation ID %q", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != records {
		t.Fatalf("decoded %d unique records, want %d", len(seen), records)
	}
}

func TestGoldenLogRedaction(t *testing.T) {
	t.Parallel()

	path := filepath.Join("..", "..", "..", "testdata", "golden", "log-redaction.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading golden file: %v", err)
	}

	var golden goldenLogFile
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("parsing golden file: %v", err)
	}
	if len(golden.Cases) < 4 {
		t.Fatalf("golden has %d cases, want at least 4", len(golden.Cases))
	}
	if len(golden.ForbiddenSubstrings) == 0 {
		t.Fatal("golden must list forbidden substrings so the zero-hit assertion is explicit")
	}
	clockTS := mustParseTime(t, golden.ClockTS)

	for _, tc := range golden.Cases {
		tc := tc
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			level, err := platformlog.ParseLevel(tc.Level)
			if err != nil {
				t.Fatalf("invalid golden level %q: %v", tc.Level, err)
			}
			startedAt := mustParseTime(t, tc.Event.StartedAt)

			var buffer bytes.Buffer
			sink, err := NewSink(
				platformlog.NewJSONWriter(&buffer),
				platformlog.FuncClock(func() time.Time { return clockTS }),
				level,
			)
			if err != nil {
				t.Fatalf("NewSink returned unexpected error: %v", err)
			}

			event := domain.ExecutionEvent{
				CorrelationID:  tc.Event.CorrelationID,
				Phase:          domain.ExecutionPhase(tc.Event.Phase),
				Tool:           tc.Event.Tool,
				StartedAt:      startedAt,
				DurationMS:     tc.Event.DurationMS,
				ResultStatus:   domain.ResultStatus(tc.Event.ResultStatus),
				ErrorCategory:  domain.ErrorCategory(tc.Event.ErrorCategory),
				UpstreamStatus: tc.Event.UpstreamStatus,
			}
			if err := sink.Emit(context.Background(), event); err != nil {
				t.Fatalf("Emit returned unexpected error: %v", err)
			}

			got := buffer.String()
			if got != tc.Expected {
				t.Fatalf("golden mismatch for %s:\n got: %q\nwant: %q", tc.Name, got, tc.Expected)
			}
			if !strings.Contains(tc.Expected, `"started_at":"`) {
				t.Fatalf("golden case %s is missing started_at", tc.Name)
			}
			if !strings.Contains(got, `"started_at":"`) {
				t.Fatalf("output for %s is missing started_at", tc.Name)
			}
			for _, forbidden := range golden.ForbiddenSubstrings {
				if strings.Contains(got, forbidden) {
					t.Fatalf("golden case %s leaked %q: %s", tc.Name, forbidden, got)
				}
				if strings.Contains(tc.Expected, forbidden) {
					t.Fatalf("golden expectation for %s contains forbidden %q", tc.Name, forbidden)
				}
			}

			record := decodeRecord(t, strings.TrimSuffix(got, "\n"))
			wantTS := clockTS.UTC().Format(time.RFC3339Nano)
			if record["ts"] != wantTS {
				t.Fatalf("ts = %v, want clock-generated %q", record["ts"], wantTS)
			}
		})
	}
}

func TestEmitMapsAllTwelveDomainFields(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.ExecutionEvent{
		CorrelationID:  testCorrelationID,
		Phase:          domain.PhaseUpstream,
		Tool:           "getPetById",
		StartedAt:      mustParseTime(t, "2026-12-03T10:00:00.058Z"),
		DurationMS:     42,
		ResultStatus:   domain.ResultFailure,
		ErrorCategory:  domain.CategoryUpstream,
		UpstreamStatus: 502,
		Test:           true,
		ServerID:       "srv-1",
		ServerName:     "sales-mcp",
		Warning:        "NON_LOOPBACK_NO_AUTH",
	}
	if err := sink.Emit(context.Background(), event); err != nil {
		t.Fatalf("Emit returned unexpected error: %v", err)
	}

	record := decodeRecord(t, singleLine(t, buffer.String()))
	assertExactKeys(t, record,
		"ts", "level", "correlation_id", "phase", "tool", "started_at",
		"duration_ms", "result_status", "error_category", "upstream_status",
		"test", "server_id", "server_name", "warning",
	)
	if record["test"] != true {
		t.Fatalf("test = %v, want true", record["test"])
	}
	if got := record["server_id"]; got != "srv-1" {
		t.Fatalf("server_id = %v, want srv-1", got)
	}
	if got := record["server_name"]; got != "sales-mcp" {
		t.Fatalf("server_name = %v, want sales-mcp", got)
	}
	if got := record["warning"]; got != "NON_LOOPBACK_NO_AUTH" {
		t.Fatalf("warning = %v, want NON_LOOPBACK_NO_AUTH", got)
	}
}

func TestEmitOmitsZeroV02OptionalFields(t *testing.T) {
	t.Parallel()

	sink, buffer := newTestSink(t, testClockTS, platformlog.LevelInfo)
	event := domain.ExecutionEvent{
		CorrelationID:  testCorrelationID,
		Phase:          domain.PhaseUpstream,
		Tool:           "getPetById",
		StartedAt:      testStartedAt,
		DurationMS:     42,
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: 200,
	}
	if err := sink.Emit(context.Background(), event); err != nil {
		t.Fatalf("Emit returned unexpected error: %v", err)
	}

	record := decodeRecord(t, singleLine(t, buffer.String()))
	assertExactKeys(t, record,
		"ts", "level", "correlation_id", "phase", "tool", "started_at",
		"duration_ms", "result_status", "upstream_status",
	)
	for _, key := range []string{"test", "server_id", "server_name", "warning"} {
		if _, present := record[key]; present {
			t.Fatalf("zero-value v0.2 field %q must be omitted: %v", key, record)
		}
	}
}

func TestGoldenLogV02Fields(t *testing.T) {
	t.Parallel()

	const (
		testUpstreamLine = "{\"correlation_id\":\"0123456789abcdef0123456789abcdef\",\"duration_ms\":42,\"level\":\"info\",\"phase\":\"upstream\",\"result_status\":\"success\",\"server_id\":\"srv-1\",\"server_name\":\"sales-mcp\",\"started_at\":\"2026-12-15T10:00:00.058Z\",\"test\":true,\"tool\":\"getPet\",\"ts\":\"2026-12-03T10:02:03.123456789Z\",\"upstream_status\":200}\n"
		warningLine      = "{\"correlation_id\":\"warning-000000000000000000000000\",\"duration_ms\":0,\"level\":\"warn\",\"phase\":\"mcp\",\"result_status\":\"success\",\"started_at\":\"2026-12-15T09:00:00Z\",\"ts\":\"2026-12-03T10:02:03.123456789Z\",\"warning\":\"NON_LOOPBACK_NO_AUTH\"}\n"
	)

	tests := []struct {
		name    string
		level   platformlog.Level
		event   domain.ExecutionEvent
		expects string
	}{
		{
			name:  "test upstream success with server dimension",
			level: platformlog.LevelInfo,
			event: domain.ExecutionEvent{
				CorrelationID:  testCorrelationID,
				Phase:          domain.PhaseUpstream,
				Tool:           "getPet",
				StartedAt:      mustParseTime(t, "2026-12-15T10:00:00.058Z"),
				DurationMS:     42,
				ResultStatus:   domain.ResultSuccess,
				UpstreamStatus: 200,
				Test:           true,
				ServerID:       "srv-1",
				ServerName:     "sales-mcp",
			},
			expects: testUpstreamLine,
		},
		{
			name:  "non-loopback warning",
			level: platformlog.LevelWarn,
			event: domain.ExecutionEvent{
				CorrelationID: "warning-000000000000000000000000",
				Phase:         domain.PhaseMCP,
				StartedAt:     mustParseTime(t, "2026-12-15T09:00:00Z"),
				DurationMS:    0,
				ResultStatus:  domain.ResultSuccess,
				Warning:       "NON_LOOPBACK_NO_AUTH",
			},
			expects: warningLine,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sink, buffer := newTestSink(t, testClockTS, tt.level)
			if err := sink.Emit(context.Background(), tt.event); err != nil {
				t.Fatalf("Emit returned unexpected error: %v", err)
			}
			if got := buffer.String(); got != tt.expects {
				t.Fatalf("golden mismatch:\n got: %q\nwant: %q", got, tt.expects)
			}
		})
	}
}

func TestEmitV02StringFieldsAreRedactedAtEveryLevel(t *testing.T) {
	t.Parallel()

	levels := []platformlog.Level{
		platformlog.LevelDebug,
		platformlog.LevelInfo,
		platformlog.LevelWarn,
		platformlog.LevelError,
	}
	for _, level := range levels {
		level := level
		t.Run(level.String(), func(t *testing.T) {
			t.Parallel()

			sink, buffer := newTestSink(t, testClockTS, level)
			event := domain.ExecutionEvent{
				CorrelationID: testCorrelationID,
				Phase:         domain.PhaseUpstream,
				Tool:          "getPet",
				StartedAt:     testStartedAt,
				DurationMS:    1,
				ResultStatus:  domain.ResultSuccess,
				Test:          true,
				ServerID:      "Bearer SECRET_SERVER_ID_0107",
				ServerName:    "Bearer SECRET_SERVER_NAME_0107",
				Warning:       "Bearer SECRET_WARNING_0107",
			}
			if err := sink.Emit(context.Background(), event); err != nil {
				t.Fatalf("Emit returned unexpected error: %v", err)
			}

			output := buffer.String()
			for _, forbidden := range []string{
				"SECRET_SERVER_ID_0107",
				"SECRET_SERVER_NAME_0107",
				"SECRET_WARNING_0107",
			} {
				if strings.Contains(output, forbidden) {
					t.Fatalf("%s output leaked %q: %s", level.String(), forbidden, output)
				}
			}

			record := decodeRecord(t, singleLine(t, output))
			if record["test"] != true {
				t.Fatalf("test = %v, want true", record["test"])
			}
			for _, key := range []string{"server_id", "server_name", "warning"} {
				value, ok := record[key].(string)
				if !ok || value == "" {
					t.Fatalf("%s = %v, want a non-empty string", key, record[key])
				}
				if strings.Contains(value, "SECRET_") {
					t.Fatalf("%s = %q still contains a credential", key, value)
				}
			}
		})
	}
}

// ---- helpers -------------------------------------------------------------

func validSuccessEvent() domain.ExecutionEvent {
	return domain.ExecutionEvent{
		CorrelationID:  testCorrelationID,
		Phase:          domain.PhaseUpstream,
		Tool:           "getPetById",
		StartedAt:      testStartedAt,
		DurationMS:     42,
		ResultStatus:   domain.ResultSuccess,
		UpstreamStatus: 200,
	}
}

func newTestSink(t *testing.T, clockTS time.Time, level platformlog.Level) (*Sink, *bytes.Buffer) {
	t.Helper()

	var buffer bytes.Buffer
	sink, err := NewSink(platformlog.NewJSONWriter(&buffer), fixedClock(clockTS), level)
	if err != nil {
		t.Fatalf("NewSink returned unexpected error: %v", err)
	}
	return sink, &buffer
}

func fixedClock(ts time.Time) platformlog.Clock {
	return platformlog.FuncClock(func() time.Time { return ts })
}

func decodeRecord(t *testing.T, line string) map[string]any {
	t.Helper()

	decoder := json.NewDecoder(strings.NewReader(line))
	decoder.UseNumber()
	var record map[string]any
	if err := decoder.Decode(&record); err != nil {
		t.Fatalf("line is not a valid JSON object: %v (%q)", err, line)
	}
	return record
}

func recordLines(t *testing.T, output string) []string {
	t.Helper()

	if !strings.HasSuffix(output, "\n") {
		t.Fatalf("output does not end with a newline: %q", output)
	}
	trimmed := strings.TrimSuffix(output, "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

func singleLine(t *testing.T, output string) string {
	t.Helper()

	lines := recordLines(t, output)
	if len(lines) != 1 {
		t.Fatalf("output has %d lines, want 1: %q", len(lines), output)
	}
	return lines[0]
}

func jsonNumber(t *testing.T, record map[string]any, key string) string {
	t.Helper()

	value, ok := record[key].(json.Number)
	if !ok {
		t.Fatalf("%s = %v (%T), want a JSON number", key, record[key], record[key])
	}
	return value.String()
}

func assertExactKeys(t *testing.T, record map[string]any, want ...string) {
	t.Helper()

	if len(record) != len(want) {
		t.Fatalf("record has %d fields, want %d: %v", len(record), len(want), record)
	}
	for _, key := range want {
		if _, ok := record[key]; !ok {
			t.Fatalf("record is missing field %q: %v", key, record)
		}
	}
}

func assertInternalError(t *testing.T, err error) {
	t.Helper()

	if err == nil {
		t.Fatal("expected an Internal/INTERNAL error, got nil")
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("error = %v (%T), want *domain.GatewayError", err, err)
	}
	if gatewayErr.Category != domain.CategoryInternal {
		t.Fatalf("error category = %q, want %q", gatewayErr.Category, domain.CategoryInternal)
	}
	if gatewayErr.Code != domain.CodeInternal {
		t.Fatalf("error code = %q, want %q", gatewayErr.Code, domain.CodeInternal)
	}
}

func mustParseTime(t *testing.T, value string) time.Time {
	t.Helper()

	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("parsing time %q: %v", value, err)
	}
	return parsed
}

// errWriter always fails, matching the degraded-writer case required by
// T-0107. It returns an error whose text contains a sentinel so the test can
// prove the sink redacts the cause before surfacing it.
type errWriter struct {
	err error
}

func (w errWriter) Write([]byte) (int, error) {
	return 0, w.err
}

// failOnceWriter fails the first write and accepts later writes, proving a
// sink can continue after a transient degraded write.
type failOnceWriter struct {
	calls  int
	err    error
	buffer bytes.Buffer
}

func (w *failOnceWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		return 0, w.err
	}
	return w.buffer.Write(p)
}

// goldenLogFile is the on-disk shape of testdata/golden/log-redaction.json.
type goldenLogFile struct {
	Description         string          `json:"description"`
	ClockTS             string          `json:"clock_ts"`
	ForbiddenSubstrings []string        `json:"forbidden_substrings"`
	Cases               []goldenLogCase `json:"cases"`
}

type goldenLogCase struct {
	Name     string         `json:"name"`
	Level    string         `json:"level"`
	Event    goldenLogEvent `json:"event"`
	Expected string         `json:"expected"`
}

type goldenLogEvent struct {
	CorrelationID  string `json:"correlation_id"`
	Phase          string `json:"phase"`
	Tool           string `json:"tool"`
	StartedAt      string `json:"started_at"`
	DurationMS     int64  `json:"duration_ms"`
	ResultStatus   string `json:"result_status"`
	ErrorCategory  string `json:"error_category"`
	UpstreamStatus int    `json:"upstream_status"`
}
