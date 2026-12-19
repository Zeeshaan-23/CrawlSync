package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"crawlsync/internal/fetcher"
)

func TestBackoff_FullJitterBounds(t *testing.T) {
	t.Run("DeterministicBoundariesAndCap", func(t *testing.T) {
		expectedMaxWindow := func(attempt int) time.Duration {
			if attempt < 0 {
				attempt = 0
			}
			w := DefaultBackoffBase
			for i := 0; i < attempt; i++ {
				if w >= DefaultBackoffMax/2 {
					return DefaultBackoffMax
				}
				w *= 2
			}
			if w > DefaultBackoffMax {
				return DefaultBackoffMax
			}
			return w
		}

		attempts := []int{-5, -1, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 62, 1000}
		for _, attempt := range attempts {
			wantCap := expectedMaxWindow(attempt)

			minPolicy := BackoffPolicy{
				Base:       DefaultBackoffBase,
				Max:        DefaultBackoffMax,
				RandInt64N: func(n int64) int64 { return 0 },
			}
			if got := minPolicy.FullJitter(attempt); got != 0 {
				t.Fatalf("attempt=%d min FullJitter = %v, want 0", attempt, got)
			}

			midPolicy := BackoffPolicy{
				Base:       DefaultBackoffBase,
				Max:        DefaultBackoffMax,
				RandInt64N: func(n int64) int64 { return n / 2 },
			}
			midGot := midPolicy.FullJitter(attempt)
			if midGot < 0 || midGot > wantCap {
				t.Fatalf("attempt=%d mid FullJitter = %v, out of [0, %v]", attempt, midGot, wantCap)
			}
			if wantCap > 0 && midGot == 0 {
				t.Fatalf("attempt=%d mid FullJitter = 0, want > 0", attempt)
			}

			maxPolicy := BackoffPolicy{
				Base:       DefaultBackoffBase,
				Max:        DefaultBackoffMax,
				RandInt64N: func(n int64) int64 { return n - 1 },
			}
			if got := maxPolicy.FullJitter(attempt); got != wantCap {
				t.Fatalf("attempt=%d max FullJitter = %v, want %v", attempt, got, wantCap)
			}
		}
	})

	t.Run("ExactWindowProgression", func(t *testing.T) {
		cases := []struct {
			attempt int
			wantCap time.Duration
		}{
			{attempt: -1, wantCap: 1 * time.Second},
			{attempt: 0, wantCap: 1 * time.Second},
			{attempt: 1, wantCap: 2 * time.Second},
			{attempt: 2, wantCap: 4 * time.Second},
			{attempt: 3, wantCap: 8 * time.Second},
			{attempt: 4, wantCap: 16 * time.Second},
			{attempt: 5, wantCap: 32 * time.Second},
			{attempt: 6, wantCap: 60 * time.Second},
			{attempt: 10, wantCap: 60 * time.Second},
			{attempt: 62, wantCap: 60 * time.Second},
			{attempt: 1000, wantCap: 60 * time.Second},
		}

		policy := BackoffPolicy{
			Base:       DefaultBackoffBase,
			Max:        DefaultBackoffMax,
			RandInt64N: func(n int64) int64 { return n - 1 },
		}
		for _, tc := range cases {
			if got := policy.FullJitter(tc.attempt); got != tc.wantCap {
				t.Errorf("attempt=%d FullJitter(max) = %v, want %v", tc.attempt, got, tc.wantCap)
			}
		}
	})

	t.Run("DefaultPolicyBounds", func(t *testing.T) {
		policy := DefaultBackoffPolicy()
		for i := 0; i < 50; i++ {
			d := policy.FullJitter(2)
			if d < 0 || d > 4*time.Second {
				t.Fatalf("DefaultBackoffPolicy().FullJitter(2) = %v, want in [0, 4s]", d)
			}
		}
	})
}

func TestBackoff_RetryAfterThreshold(t *testing.T) {
	policy := DefaultBackoffPolicy()

	tests := []struct {
		name string
		d    time.Duration
		want bool
	}{
		{name: "zero", d: 0, want: false},
		{name: "under cap", d: 30 * time.Second, want: false},
		{name: "exact cap 60s", d: 60 * time.Second, want: false},
		{name: "just over cap 60s+1ns", d: 60*time.Second + time.Nanosecond, want: true},
		{name: "over cap 61s", d: 61 * time.Second, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := policy.ExceedsMax(tc.d); got != tc.want {
				t.Errorf("ExceedsMax(%v) = %v, want %v", tc.d, got, tc.want)
			}
		})
	}
}

func TestBackoff_WorkerMetadataForwarding(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer ts.Close()

	f := fetcher.New(fetcher.Config{
		Timeout:    2 * time.Second,
		AllowLocal: true,
	})
	wp := NewWorkerPool(1, f, t.TempDir(), true)

	start := time.Now()
	res := wp.processJob(context.Background(), 1, Job{
		URL:        ts.URL + "/limited",
		Depth:      1,
		RetryCount: 2,
	})
	elapsed := time.Since(start)

	if res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("StatusCode = %d, want 429", res.StatusCode)
	}
	if res.RetryCount != 2 {
		t.Errorf("RetryCount = %d, want 2", res.RetryCount)
	}
	if !res.Retryable {
		t.Errorf("Retryable = false, want true")
	}
	if !res.HasRetryAfter {
		t.Errorf("HasRetryAfter = false, want true")
	}
	if res.RetryAfter != 5*time.Second {
		t.Errorf("RetryAfter = %v, want 5s", res.RetryAfter)
	}
	if elapsed >= 2*time.Second {
		t.Errorf("processJob took %v, expected non-blocking return without sleeping on Retry-After", elapsed)
	}
}
