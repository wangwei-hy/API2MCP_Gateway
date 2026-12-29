package clock_test

import (
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/platform/clock"
)

func TestSystemClockIsUTC(t *testing.T) {
	var c ports.Clock = clock.System{}
	now := c.Now()
	if now.Location() != time.UTC {
		t.Fatalf("System.Now location = %v, want UTC", now.Location())
	}
}

func TestFixedClockAdvancesDeterministically(t *testing.T) {
	start := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	f := clock.NewFixed(start)
	if f.Now() != start {
		t.Fatalf("Now = %v, want %v", f.Now(), start)
	}
	f.Advance(8 * time.Hour)
	if want := start.Add(8 * time.Hour); f.Now() != want {
		t.Fatalf("after advance Now = %v, want %v", f.Now(), want)
	}
	var nilClock *clock.Fixed
	if !nilClock.Now().IsZero() {
		t.Fatal("nil Fixed.Now must return the zero time, not panic")
	}
}
