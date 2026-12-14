package logging_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/platform/logging"
)

func TestParseLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		input   string
		want    logging.Level
		wantErr bool
	}{
		{"debug", logging.LevelDebug, false},
		{"info", logging.LevelInfo, false},
		{"warn", logging.LevelWarn, false},
		{"error", logging.LevelError, false},
		{"DEBUG", logging.LevelDebug, false},
		{" Info ", logging.LevelInfo, false},
		{"Warn", logging.LevelWarn, false},
		{"", logging.LevelInfo, true},
		{"trace", logging.LevelInfo, true},
		{"warning", logging.LevelInfo, true},
		{"fatal", logging.LevelInfo, true},
		{"SECRET_TOKEN_0101", logging.LevelInfo, true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()
			got, err := logging.ParseLevel(tt.input)
			if tt.wantErr {
				if !errors.Is(err, logging.ErrInvalidLevel) {
					t.Fatalf("ParseLevel(%q) error = %v, want ErrInvalidLevel", tt.input, err)
				}
				if strings.Contains(err.Error(), tt.input) && tt.input != "" {
					t.Fatalf("ParseLevel error must not echo the input: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseLevel(%q) returned unexpected error: %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("ParseLevel(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestLevelString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		level logging.Level
		want  string
	}{
		{logging.LevelDebug, "debug"},
		{logging.LevelInfo, "info"},
		{logging.LevelWarn, "warn"},
		{logging.LevelError, "error"},
		{logging.Level(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.level.String(); got != tt.want {
			t.Fatalf("Level(%d).String() = %q, want %q", int(tt.level), got, tt.want)
		}
	}
}

func TestFuncClock(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	clock := logging.FuncClock(func() time.Time { return fixed })
	if got := clock.Now(); !got.Equal(fixed) {
		t.Fatalf("FuncClock.Now() = %v, want %v", got, fixed)
	}

	var nilClock logging.FuncClock
	if got := nilClock.Now(); !got.IsZero() {
		t.Fatalf("nil FuncClock.Now() = %v, want zero time", got)
	}
}

func TestSystemClock(t *testing.T) {
	t.Parallel()

	before := time.Now()
	got := logging.SystemClock{}.Now()
	after := time.Now()
	if got.Before(before) || got.After(after) {
		t.Fatalf("SystemClock.Now() = %v, want between %v and %v", got, before, after)
	}
}

func TestJSONWriterSingleRecord(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	writer := logging.NewJSONWriter(&buffer)
	if err := writer.Write(map[string]any{"b": 2, "a": 1}); err != nil {
		t.Fatalf("Write returned unexpected error: %v", err)
	}

	want := "{\"a\":1,\"b\":2}\n"
	if buffer.String() != want {
		t.Fatalf("output = %q, want %q", buffer.String(), want)
	}
	assertValidJSONLines(t, buffer.String(), 1)
}

func TestJSONWriterNilMapWritesEmptyObject(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	writer := logging.NewJSONWriter(&buffer)
	if err := writer.Write(nil); err != nil {
		t.Fatalf("Write(nil) returned unexpected error: %v", err)
	}
	if buffer.String() != "{}\n" {
		t.Fatalf("output = %q, want %q", buffer.String(), "{}\n")
	}
}

func TestJSONWriterMultipleRecords(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	writer := logging.NewJSONWriter(&buffer)
	for i := 0; i < 3; i++ {
		if err := writer.Write(map[string]any{"line": i}); err != nil {
			t.Fatalf("Write record %d returned unexpected error: %v", i, err)
		}
	}
	assertValidJSONLines(t, buffer.String(), 3)
}

func TestJSONWriterConcurrentWritesProduceValidLines(t *testing.T) {
	t.Parallel()

	const goroutines = 16
	const perGoroutine = 50
	const records = goroutines * perGoroutine

	var buffer bytes.Buffer
	writer := logging.NewJSONWriter(&buffer)

	var wg sync.WaitGroup
	errs := make(chan error, records)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				err := writer.Write(map[string]any{
					"worker": worker,
					"seq":    i,
					"note":   strings.Repeat("x", 32),
				})
				if err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Write returned error: %v", err)
	}

	assertValidJSONLines(t, buffer.String(), records)

	// Every (worker, seq) pair must appear exactly once, proving whole-record
	// serialization rather than byte interleaving.
	type pair struct{ worker, seq int }
	seen := make(map[pair]struct{}, records)
	scanner := bufio.NewScanner(strings.NewReader(buffer.String()))
	for scanner.Scan() {
		var decoded map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &decoded); err != nil {
			t.Fatalf("concurrent output line is not valid JSON: %v", err)
		}
		key := pair{worker: int(decoded["worker"].(float64)), seq: int(decoded["seq"].(float64))}
		if _, duplicate := seen[key]; duplicate {
			t.Fatalf("duplicate record %+v", key)
		}
		seen[key] = struct{}{}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scanning output: %v", err)
	}
	if len(seen) != records {
		t.Fatalf("decoded %d unique records, want %d", len(seen), records)
	}
}

func TestJSONWriterReturnsWriteError(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("disk full")
	writer := logging.NewJSONWriter(failingWriter{err: sentinel})
	err := writer.Write(map[string]any{"a": 1})
	if err == nil {
		t.Fatal("Write returned nil error for a failing writer")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want it to wrap %v", err, sentinel)
	}
}

func TestJSONWriterReportsShortWrite(t *testing.T) {
	t.Parallel()

	writer := logging.NewJSONWriter(shortWriter{})
	err := writer.Write(map[string]any{"a": 1})
	if !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("error = %v, want io.ErrShortWrite", err)
	}
}

func TestJSONWriterReturnsMarshalErrorWithoutPanic(t *testing.T) {
	t.Parallel()

	var buffer bytes.Buffer
	writer := logging.NewJSONWriter(&buffer)
	err := writer.Write(map[string]any{"unsupported": make(chan int)})
	if err == nil {
		t.Fatal("Write returned nil error for an unsupported value")
	}
	if buffer.Len() != 0 {
		t.Fatalf("marshal failure wrote partial output: %q", buffer.String())
	}
}

func TestJSONWriterNilTargetsReturnErrors(t *testing.T) {
	t.Parallel()

	if err := logging.NewJSONWriter(nil).Write(map[string]any{"a": 1}); err == nil {
		t.Fatal("Write returned nil error for a nil output writer")
	}

	var nilWriter *logging.JSONWriter
	if err := nilWriter.Write(map[string]any{"a": 1}); err == nil {
		t.Fatal("Write on a nil *JSONWriter returned nil error")
	}
}

func assertValidJSONLines(t *testing.T, output string, want int) {
	t.Helper()
	if !strings.HasSuffix(output, "\n") {
		t.Fatalf("output does not end with a newline: %q", output)
	}
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	if len(lines) != want {
		t.Fatalf("output has %d lines, want %d: %q", len(lines), want, output)
	}
	for i, line := range lines {
		if line == "" {
			t.Fatalf("line %d is empty", i)
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(line), &decoded); err != nil {
			t.Fatalf("line %d is not a valid JSON object: %v (%q)", i, err, line)
		}
	}
}

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}
