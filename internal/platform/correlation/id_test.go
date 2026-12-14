package correlation_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/platform/correlation"
)

var _ ports.CorrelationSupplier = correlation.Supplier{}

func TestNewIDFormatAndLength(t *testing.T) {
	t.Parallel()

	const count = 1000
	supplier := correlation.Supplier{}
	seen := make(map[string]struct{}, count)
	for i := 0; i < count; i++ {
		id, err := supplier.NewID()
		if err != nil {
			t.Fatalf("NewID returned unexpected error: %v", err)
		}
		if len(id) != 32 {
			t.Fatalf("NewID length = %d (%q), want 32 hex characters", len(id), id)
		}
		for _, r := range id {
			if !isLowerHex(r) {
				t.Fatalf("NewID = %q contains non lower-case hex character %q", id, r)
			}
		}
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("NewID produced duplicate %q within %d calls", id, count)
		}
		seen[id] = struct{}{}
	}
}

func TestContextRoundTrip(t *testing.T) {
	t.Parallel()

	const id = "0123456789abcdef0123456789abcdef"
	ctx := correlation.WithID(context.Background(), id)

	got, ok := correlation.IDFromContext(ctx)
	if !ok || got != id {
		t.Fatalf("IDFromContext = (%q, %v), want (%q, true)", got, ok, id)
	}

	replaced := correlation.WithID(ctx, "fedcba9876543210fedcba9876543210")
	got, ok = correlation.IDFromContext(replaced)
	if !ok || got != "fedcba9876543210fedcba9876543210" {
		t.Fatalf("replaced ID = (%q, %v), want the newer ID", got, ok)
	}
	if original, _ := correlation.IDFromContext(ctx); original != id {
		t.Fatalf("parent context changed: %q, want %q", original, id)
	}
}

func TestContextMissingValues(t *testing.T) {
	t.Parallel()

	if id, ok := correlation.IDFromContext(context.Background()); ok || id != "" {
		t.Fatalf("empty context = (%q, %v), want (\"\", false)", id, ok)
	}
	if id, ok := correlation.IDFromContext(nil); ok || id != "" {
		t.Fatalf("nil context = (%q, %v), want (\"\", false)", id, ok)
	}

	// A plain string key must not be mistaken for the typed key.
	ctx := context.WithValue(context.Background(), "correlation_id", "attacker-controlled")
	if id, ok := correlation.IDFromContext(ctx); ok || id != "" {
		t.Fatalf("string-keyed context = (%q, %v), want (\"\", false)", id, ok)
	}

	// An empty ID is never written.
	background := context.Background()
	if got := correlation.WithID(background, ""); got != background {
		t.Fatal("WithID with an empty ID must return the input context unchanged")
	}
	if id, ok := correlation.IDFromContext(correlation.WithID(background, "")); ok || id != "" {
		t.Fatalf("empty-ID context = (%q, %v), want (\"\", false)", id, ok)
	}
}

func TestNilContextWithIDDoesNotPanic(t *testing.T) {
	t.Parallel()

	// Passing nil explicitly verifies the documented nil-safety guarantee.
	ctx := correlation.WithID(nil, "0123456789abcdef0123456789abcdef")
	got, ok := correlation.IDFromContext(ctx)
	if !ok || got != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("IDFromContext = (%q, %v), want the supplied ID", got, ok)
	}
}

func TestFallbackIDIsNonEmptyAndDistinct(t *testing.T) {
	t.Parallel()

	first := correlation.FallbackID()
	second := correlation.FallbackID()
	if first == "" || second == "" {
		t.Fatal("FallbackID must never return an empty string")
	}
	if !strings.HasPrefix(first, "fallback-") {
		t.Fatalf("FallbackID = %q, want it to be visibly marked as a fallback", first)
	}
	if first == second {
		t.Fatalf("FallbackID returned the same value twice: %q", first)
	}
}

func TestFallbackIDIsConcurrentlyUnique(t *testing.T) {
	t.Parallel()

	const goroutines = 500
	ids := make([]string, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ids[index] = correlation.FallbackID()
		}(i)
	}
	wg.Wait()

	seen := make(map[string]struct{}, goroutines)
	for _, id := range ids {
		if id == "" {
			t.Fatal("FallbackID returned an empty string")
		}
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("FallbackID returned duplicate %q under concurrency", id)
		}
		seen[id] = struct{}{}
	}
}

func isLowerHex(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')
}
