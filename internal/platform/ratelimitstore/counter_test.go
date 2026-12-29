package ratelimitstore

import (
	"context"
	"sync"
	"testing"
	"time"
)

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func TestWindowFormulaAndRetryAfter(t *testing.T) {
	// 2026-12-22T00:00:00Z = 1797811200 (divisible by 60).
	base := time.Unix(1797811200, 0).UTC()
	cases := []struct {
		name      string
		offset    time.Duration
		wantStart int64
		wantRetry time.Duration
		wantAllow bool
		advance   int64
	}{
		{name: "window start", offset: 0, wantStart: 1797811200, wantRetry: 60 * time.Second, wantAllow: true},
		{name: "mid window", offset: 15 * time.Second, wantStart: 1797811200, wantRetry: 45 * time.Second, wantAllow: true},
		{name: "last second", offset: 59 * time.Second, wantStart: 1797811200, wantRetry: 1 * time.Second, wantAllow: true},
		{name: "next window", offset: 60 * time.Second, wantStart: 1797811260, wantRetry: 60 * time.Second, wantAllow: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := base.Add(tc.offset)
			counter := New(fixedClock(now))
			res, err := counter.Allow(context.Background(), "k", 10, time.Minute)
			if err != nil {
				t.Fatalf("Allow: %v", err)
			}
			if !res.Allowed {
				t.Fatal("first request must be allowed")
			}
			if res.WindowStart.Unix() != tc.wantStart {
				t.Fatalf("window_start = %d, want %d", res.WindowStart.Unix(), tc.wantStart)
			}
			if res.RetryAfter != tc.wantRetry {
				t.Fatalf("retry_after = %s, want %s", res.RetryAfter, tc.wantRetry)
			}
			if res.RetryAfter < time.Second || res.RetryAfter > time.Minute {
				t.Fatalf("retry_after %s outside [1s,60s]", res.RetryAfter)
			}
			if res.Count != 1 {
				t.Fatalf("count = %d, want 1", res.Count)
			}
		})
	}
}

func TestDecideThenAdvanceAndRejectDoesNotAdvance(t *testing.T) {
	now := time.Unix(1797811200, 0).UTC()
	counter := New(fixedClock(now))
	for i := 1; i <= 3; i++ {
		res, err := counter.Allow(context.Background(), "k", 3, time.Minute)
		if err != nil || !res.Allowed || res.Count != i {
			t.Fatalf("request %d = (%+v,%v)", i, res, err)
		}
	}
	for i := 0; i < 5; i++ {
		res, err := counter.Allow(context.Background(), "k", 3, time.Minute)
		if err != nil {
			t.Fatalf("Allow: %v", err)
		}
		if res.Allowed {
			t.Fatalf("request beyond limit %d must be rejected", i)
		}
		if res.Count != 3 {
			t.Fatalf("rejected request advanced count to %d, want 3", res.Count)
		}
	}
	if got, _ := counter.Count("k"); got != 3 {
		t.Fatalf("stored count = %d, want 3", got)
	}
}

func TestWindowResetAndKeyIsolation(t *testing.T) {
	now := time.Unix(1797811200, 0).UTC()
	clock := now
	counter := New(func() time.Time { return clock })
	for i := 0; i < 2; i++ {
		if res, _ := counter.Allow(context.Background(), "a", 2, time.Minute); !res.Allowed {
			t.Fatal("key a must be allowed within limit")
		}
	}
	if res, _ := counter.Allow(context.Background(), "a", 2, time.Minute); res.Allowed {
		t.Fatal("key a must be rejected at limit")
	}
	// Another key is independent.
	if res, _ := counter.Allow(context.Background(), "b", 2, time.Minute); !res.Allowed {
		t.Fatal("key b must not be affected by key a")
	}
	// Advancing to the next window resets the count.
	clock = now.Add(60 * time.Second)
	res, err := counter.Allow(context.Background(), "a", 2, time.Minute)
	if err != nil || !res.Allowed || res.Count != 1 {
		t.Fatalf("after window reset = (%+v,%v)", res, err)
	}
}

func TestConcurrentBoundIsMinOfLimitAndN(t *testing.T) {
	const (
		limit      = 3
		goroutines = 50
	)
	now := time.Unix(1797811200, 0).UTC()
	counter := New(fixedClock(now))
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		allowed int
	)
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := counter.Allow(context.Background(), "k", limit, time.Minute)
			if err != nil {
				return
			}
			if res.Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != limit {
		t.Fatalf("allowed = %d, want %d (min(limit, N))", allowed, limit)
	}
}

func TestInvalidWindowAndSubjectSummary(t *testing.T) {
	counter := New(nil)
	if _, err := counter.Allow(context.Background(), "k", 1, 0); err == nil {
		t.Fatal("zero window must be rejected")
	}
	if _, err := counter.Allow(context.Background(), "k", 1, 500*time.Millisecond); err == nil {
		t.Fatal("sub-second window must be rejected")
	}
	// limit=0 always rejects.
	if res, err := counter.Allow(context.Background(), "k", 0, time.Minute); err != nil || res.Allowed {
		t.Fatalf("limit=0 = (%+v,%v), want rejected", res, err)
	}
	if got := SubjectSummary("client-1:tool-1"); len(got) != 12 {
		t.Fatalf("SubjectSummary length = %d, want 12", len(got))
	}
	if SubjectSummary("a") == SubjectSummary("b") {
		t.Fatal("different subjects must not share a summary")
	}
	// Purge drops old windows.
	counter2 := New(fixedClock(time.Unix(0, 0).UTC()))
	_, _ = counter2.Allow(context.Background(), "old", 1, time.Minute)
	counter2.Purge(1)
	if _, ok := counter2.Count("old"); ok {
		t.Fatal("Purge must drop entries older than the cutoff")
	}
}
