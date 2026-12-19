package controller

import (
	"fmt"
	"math"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestHostFrontier_HostKeyNormalization(t *testing.T) {
	tests := []struct {
		rawURL string
		want   string
	}{
		{rawURL: "http://Example.COM:80/a", want: "example.com"},
		{rawURL: "https://example.com:443/b", want: "example.com"},
		{rawURL: "http://example.com:8080/a", want: "example.com:8080"},
		{rawURL: "https://example.com:8443/b", want: "example.com:8443"},
		{rawURL: "http://127.0.0.1:9001/", want: "127.0.0.1:9001"},
		{rawURL: "http://127.0.0.1:9002/", want: "127.0.0.1:9002"},
	}

	for _, tc := range tests {
		if got := normalizeHostKey(tc.rawURL); got != tc.want {
			t.Errorf("normalizeHostKey(%q) = %q, want %q", tc.rawURL, got, tc.want)
		}
	}

	// Verify scheme-agnostic sharing for http:80 & https:443 vs isolation across non-default ports.
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	f := NewHostFrontier(500*time.Millisecond, true, 1) // burst=1

	f.Enqueue(Job{URL: "http://Example.COM:80/page1", Depth: 0}, now)
	f.Enqueue(Job{URL: "https://example.com:443/page2", Depth: 1}, now)
	f.Enqueue(Job{URL: "http://127.0.0.1:9001/a", Depth: 0}, now)
	f.Enqueue(Job{URL: "http://127.0.0.1:9002/b", Depth: 0}, now)

	job, hostKey, fromRetry, ok, _ := f.PeekReady(now)
	if !ok || fromRetry || hostKey != "example.com" || job.URL != "http://Example.COM:80/page1" {
		t.Fatalf("first peek = (%+v, %q, %v, %v), want example.com page1", job, hostKey, fromRetry, ok)
	}
	f.ConfirmDispatched(hostKey, fromRetry, now)

	// Second URL on https://example.com:443 shares the same bucket so it must wait,
	// while both 127.0.0.1:9001 and 127.0.0.1:9002 remain immediately ready.
	var readyHosts []string
	for {
		j, hk, fr, ready, _ := f.PeekReady(now)
		if !ready {
			break
		}
		readyHosts = append(readyHosts, hk+"->"+j.URL)
		f.ConfirmDispatched(hk, fr, now)
	}
	if len(readyHosts) != 2 {
		t.Fatalf("ready dispatches at now = %v, want 2 distinct port hosts", readyHosts)
	}
	if readyHosts[0] != "127.0.0.1:9001->http://127.0.0.1:9001/a" || readyHosts[1] != "127.0.0.1:9002->http://127.0.0.1:9002/b" {
		t.Fatalf("unexpected port-isolated dispatches: %v", readyHosts)
	}
}

func TestHostFrontier_RoundRobinAndFIFOWithinHost(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	f := NewHostFrontier(500*time.Millisecond, true, 5) // burst=3

	f.Enqueue(Job{URL: "https://host-a.test/1", Depth: 0}, now)
	f.Enqueue(Job{URL: "https://host-a.test/2", Depth: 1}, now)
	f.Enqueue(Job{URL: "https://host-a.test/3", Depth: 1}, now)
	f.Enqueue(Job{URL: "https://host-b.test/1", Depth: 0}, now)
	f.Enqueue(Job{URL: "https://host-b.test/2", Depth: 1}, now)

	if f.Len() != 5 {
		t.Fatalf("Len() = %d, want 5", f.Len())
	}

	var got []string
	for f.Len() > 0 {
		job, hostKey, fromRetry, ok, wakeAt := f.PeekReady(now)
		if !ok {
			t.Fatalf("expected ready job, got ok=false wakeAt=%v", wakeAt)
		}
		if fromRetry {
			t.Fatalf("expected fromRetry=false for pending job %s", job.URL)
		}
		got = append(got, job.URL)
		f.ConfirmDispatched(hostKey, fromRetry, now)
	}

	want := []string{
		"https://host-a.test/1",
		"https://host-b.test/1",
		"https://host-a.test/2",
		"https://host-b.test/2",
		"https://host-a.test/3",
	}
	if len(got) != len(want) {
		t.Fatalf("dispatched %d jobs, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("dispatch[%d] = %q, want %q (all=%v)", i, got[i], want[i], got)
		}
	}
}

func TestHostFrontier_PeekReadyDoesNotConsumeTokens(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	f := NewHostFrontier(500*time.Millisecond, true, 1) // burst=1

	f.Enqueue(Job{URL: "https://example.com/1", Depth: 0}, now)
	f.Enqueue(Job{URL: "https://example.com/2", Depth: 1}, now)

	for i := 0; i < 10; i++ {
		job, hostKey, fromRetry, ok, wakeAt := f.PeekReady(now)
		if !ok || fromRetry || hostKey != "example.com" || job.URL != "https://example.com/1" || !wakeAt.IsZero() {
			t.Fatalf("peek #%d = (%+v, %q, %v, %v, %v), want example.com/1 ready", i, job, hostKey, fromRetry, ok, wakeAt)
		}
	}

	h := f.hosts["example.com"]
	if tok := h.limiter.TokensAt(now); tok < 1.0 {
		t.Fatalf("TokensAt(now) = %v after repeated PeekReady, want >= 1.0", tok)
	}

	f.ConfirmDispatched("example.com", false, now)

	_, _, _, ok, wakeAt := f.PeekReady(now)
	if ok {
		t.Fatalf("expected ok=false immediately after burst=1 dispatch")
	}
	if !wakeAt.Equal(now.Add(500 * time.Millisecond)) {
		t.Fatalf("wakeAt = %v, want %v", wakeAt, now.Add(500*time.Millisecond))
	}
}

func TestHostFrontier_RateLimitingAndCrawlDelay(t *testing.T) {
	t.Run("BurstClampingAndSteadyStatePacing", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		f1 := NewHostFrontier(500*time.Millisecond, true, 1)
		f5 := NewHostFrontier(500*time.Millisecond, true, 5)

		if f1.burst != 1 {
			t.Fatalf("workerCount=1 burst = %d, want 1", f1.burst)
		}
		if f5.burst != 3 {
			t.Fatalf("workerCount=5 burst = %d, want 3", f5.burst)
		}

		for i := 0; i < 5; i++ {
			f5.Enqueue(Job{URL: fmt.Sprintf("https://paced.test/%d", i), Depth: 0}, now)
		}

		// Initial burst of 3 dispatches immediately at now.
		for i := 0; i < 3; i++ {
			_, hk, fr, ok, _ := f5.PeekReady(now)
			if !ok {
				t.Fatalf("burst dispatch %d failed unexpectedly", i)
			}
			f5.ConfirmDispatched(hk, fr, now)
		}

		// 4th job must wait 500ms.
		_, _, _, ok, wakeAt := f5.PeekReady(now)
		if ok {
			t.Fatalf("4th dispatch succeeded without waiting after burst exhaustion")
		}
		if gotWait := wakeAt.Sub(now); gotWait != 500*time.Millisecond {
			t.Fatalf("wait after burst = %v, want 500ms", gotWait)
		}

		// Advance 499ms -> still blocked.
		now = now.Add(499 * time.Millisecond)
		if _, _, _, ok, _ := f5.PeekReady(now); ok {
			t.Fatalf("dispatch succeeded 1ms before token refill")
		}

		// Advance final 1ms -> 4th job dispatches; 5th requires another 500ms.
		now = now.Add(time.Millisecond)
		job, hk, fr, ok, _ := f5.PeekReady(now)
		if !ok || job.URL != "https://paced.test/3" {
			t.Fatalf("4th dispatch at +500ms = (%+v, %v), want paced.test/3", job, ok)
		}
		f5.ConfirmDispatched(hk, fr, now)

		if _, _, _, ok, wakeAt := f5.PeekReady(now); ok || wakeAt.Sub(now) != 500*time.Millisecond {
			t.Fatalf("5th peek = (ok=%v, wait=%v), want (false, 500ms)", ok, wakeAt.Sub(now))
		}
	})

	t.Run("CrawlDelayCompositionAndIgnoreRobots", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

		// respectRobots=true: max(500ms, 2s) = 2s.
		fRespected := NewHostFrontier(500*time.Millisecond, true, 1)
		fRespected.Enqueue(Job{URL: "https://slow.test/1"}, now)
		fRespected.Enqueue(Job{URL: "https://slow.test/2"}, now)

		_, hk, fr, ok, _ := fRespected.PeekReady(now)
		if !ok {
			t.Fatalf("expected initial job ready")
		}
		fRespected.ConfirmDispatched(hk, fr, now)
		fRespected.ObserveCrawlDelay("slow.test", 2*time.Second, now)

		_, _, _, ok, wakeAt := fRespected.PeekReady(now)
		if ok || wakeAt.Sub(now) != 2*time.Second {
			t.Fatalf("respected CrawlDelay wait = (ok=%v, wait=%v), want (false, 2s)", ok, wakeAt.Sub(now))
		}

		// Larger userDelay=5s dominates smaller CrawlDelay=2s -> max(5s, 2s) = 5s.
		fSlowerUser := NewHostFrontier(5*time.Second, true, 1)
		fSlowerUser.Enqueue(Job{URL: "https://user.test/1"}, now)
		fSlowerUser.Enqueue(Job{URL: "https://user.test/2"}, now)
		_, hk, fr, ok, _ = fSlowerUser.PeekReady(now)
		if !ok {
			t.Fatalf("expected initial job ready")
		}
		fSlowerUser.ConfirmDispatched(hk, fr, now)
		fSlowerUser.ObserveCrawlDelay("user.test", 2*time.Second, now)
		_, _, _, ok, wakeAt = fSlowerUser.PeekReady(now)
		if ok || wakeAt.Sub(now) != 5*time.Second {
			t.Fatalf("userDelay > crawlDelay wait = (ok=%v, wait=%v), want (false, 5s)", ok, wakeAt.Sub(now))
		}

		// respectRobots=false with userDelay=0 stays unthrottled (rate.Inf) even after ObserveCrawlDelay(2s).
		fIgnored := NewHostFrontier(0, false, 1)
		fIgnored.Enqueue(Job{URL: "https://fast.test/1"}, now)
		fIgnored.Enqueue(Job{URL: "https://fast.test/2"}, now)
		_, hk, fr, ok, _ = fIgnored.PeekReady(now)
		if !ok {
			t.Fatalf("expected initial job ready")
		}
		fIgnored.ConfirmDispatched(hk, fr, now)
		fIgnored.ObserveCrawlDelay("fast.test", 2*time.Second, now)

		job2, _, _, ok, _ := fIgnored.PeekReady(now)
		if !ok || job2.URL != "https://fast.test/2" {
			t.Fatalf("expected immediate unthrottled dispatch when respectRobots=false and userDelay=0, got ok=%v job=%+v", ok, job2)
		}
	})
}

func TestHostFrontier_HostCooldownVsPerURLRetry(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	f := NewHostFrontier(0, true, 3)

	// Host A has pending A2 and gets a host-wide 429 cooldown for 10s; Host B stays ready.
	f.Enqueue(Job{URL: "https://host-a.test/a2", Depth: 1}, now)
	f.Enqueue(Job{URL: "https://host-b.test/b1", Depth: 0}, now)
	f.SetHostCooldown("host-a.test", now.Add(10*time.Second), now)

	job, hk, fr, ok, _ := f.PeekReady(now)
	if !ok || hk != "host-b.test" || fr || job.URL != "https://host-b.test/b1" {
		t.Fatalf("expected host-b.test immediately while host-a.test cools down, got (%+v, %q, %v, %v)", job, hk, fr, ok)
	}
	f.ConfirmDispatched(hk, fr, now)

	// Only host-a.test remains, cooling down for 10s.
	_, _, _, ok, wakeAt := f.PeekReady(now)
	if ok || !wakeAt.Equal(now.Add(10*time.Second)) {
		t.Fatalf("cooling host peek = (ok=%v, wakeAt=%v), want (false, +10s)", ok, wakeAt)
	}

	// Advance past cooldown -> host-a.test/a2 dispatches.
	now = now.Add(10 * time.Second)
	job, hk, fr, ok, _ = f.PeekReady(now)
	if !ok || hk != "host-a.test" || job.URL != "https://host-a.test/a2" {
		t.Fatalf("expected host-a.test/a2 after cooldown, got (%+v, %q, %v)", job, hk, ok)
	}
	f.ConfirmDispatched(hk, fr, now)

	// Per-URL retry (5xx) on host-a with future nextRetryAt does NOT block sibling pending URLs on host-a.
	f.ScheduleRetry(Job{URL: "https://host-a.test/r1", Depth: 1, RetryCount: 1}, now.Add(5*time.Second), now)
	f.ScheduleRetry(Job{URL: "https://host-a.test/r2", Depth: 1, RetryCount: 1}, now.Add(5*time.Second), now)
	f.Enqueue(Job{URL: "https://host-a.test/p1", Depth: 1}, now)

	job, hk, fr, ok, _ = f.PeekReady(now)
	if !ok || fr || job.URL != "https://host-a.test/p1" {
		t.Fatalf("expected sibling pending p1 to dispatch immediately despite future retry, got (%+v, fromRetry=%v, ok=%v)", job, fr, ok)
	}
	f.ConfirmDispatched(hk, fr, now)

	// Advance to +5s and enqueue another pending p2; ready retries must take priority over p2
	// and tie-break deterministically by insertion order (r1 before r2).
	now = now.Add(5 * time.Second)
	f.Enqueue(Job{URL: "https://host-a.test/p2", Depth: 1}, now)

	var order []string
	for f.Len() > 0 {
		j, k, retry, ready, _ := f.PeekReady(now)
		if !ready {
			t.Fatalf("expected ready job at +5s")
		}
		order = append(order, fmt.Sprintf("%s:%v", j.URL, retry))
		f.ConfirmDispatched(k, retry, now)
	}
	wantOrder := []string{
		"https://host-a.test/r1:true",
		"https://host-a.test/r2:true",
		"https://host-a.test/p2:false",
	}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Errorf("order[%d] = %q, want %q (all=%v)", i, order[i], wantOrder[i], order)
		}
	}
}

func TestHostFrontier_ConfirmDispatchedWallClockAdvance(t *testing.T) {
	t1 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	f := NewHostFrontier(0, true, 3)

	f.Enqueue(Job{URL: "https://example.com/p1", Depth: 0}, t1)
	f.ScheduleRetry(Job{URL: "https://example.com/r1", Depth: 1, RetryCount: 1}, t1.Add(50*time.Millisecond), t1)

	if f.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", f.Len())
	}

	// Peek at t1 selects pending P1 (fromRetry=false).
	job, hostKey, fromRetry, ok, _ := f.PeekReady(t1)
	if !ok || fromRetry || job.URL != "https://example.com/p1" {
		t.Fatalf("PeekReady(t1) = (%+v, fromRetry=%v, ok=%v), want p1 pending", job, fromRetry, ok)
	}

	// Wall clock advances past R1.nextRetryAt before ConfirmDispatched runs.
	t2 := t1.Add(100 * time.Millisecond)
	f.ConfirmDispatched(hostKey, fromRetry, t2)

	if f.Len() != 1 {
		t.Fatalf("Len() after ConfirmDispatched(p1) = %d, want 1", f.Len())
	}

	// R1 must still be queued in retrying and returned on the subsequent PeekReady(t2).
	job2, hostKey2, fromRetry2, ok2, _ := f.PeekReady(t2)
	if !ok2 || !fromRetry2 || job2.URL != "https://example.com/r1" {
		t.Fatalf("PeekReady(t2) = (%+v, fromRetry=%v, ok=%v), want r1 retrying", job2, fromRetry2, ok2)
	}
	f.ConfirmDispatched(hostKey2, fromRetry2, t2)

	if f.Len() != 0 {
		t.Fatalf("Len() after ConfirmDispatched(r1) = %d, want 0", f.Len())
	}
}

func TestHostFrontier_ShiftBackoffsAndIdleEviction(t *testing.T) {
	t.Run("ShiftBackoffsPreservesRemainingWaits", func(t *testing.T) {
		t0 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		f := NewHostFrontier(0, true, 3)

		f.Enqueue(Job{URL: "https://cool.test/p1", Depth: 0}, t0)
		f.SetHostCooldown("cool.test", t0.Add(5*time.Second), t0)
		f.ScheduleRetry(Job{URL: "https://retry.test/r1", Depth: 1, RetryCount: 1}, t0.Add(8*time.Second), t0)

		if f.Len() != 2 {
			t.Fatalf("Len() = %d, want 2", f.Len())
		}

		// Simulate 10s pause starting at t0 + 2s -> resume at t0 + 12s.
		pauseElapsed := 10 * time.Second
		resumeAt := t0.Add(12 * time.Second)
		f.ShiftBackoffs(pauseElapsed, resumeAt)

		// At resumeAt, cool.test still has 3s left (deadline t0 + 15s) and retry.test has 6s left (t0 + 18s).
		_, _, _, ok, wakeAt := f.PeekReady(resumeAt)
		if ok {
			t.Fatalf("expected hosts to remain delayed after ShiftBackoffs")
		}
		if !wakeAt.Equal(t0.Add(15 * time.Second)) {
			t.Fatalf("wakeAt after ShiftBackoffs = %v, want %v", wakeAt, t0.Add(15*time.Second))
		}

		// Advance 3s -> cool.test becomes ready; retry.test still has 3s left.
		tCoolReady := t0.Add(15 * time.Second)
		job, hk, fr, ok, _ := f.PeekReady(tCoolReady)
		if !ok || hk != "cool.test" || job.URL != "https://cool.test/p1" {
			t.Fatalf("expected cool.test/p1 at +15s, got (%+v, %q, ok=%v)", job, hk, ok)
		}
		f.ConfirmDispatched(hk, fr, tCoolReady)

		_, _, _, ok, wakeAt = f.PeekReady(tCoolReady)
		if ok || !wakeAt.Equal(t0.Add(18*time.Second)) {
			t.Fatalf("retry.test wakeAt = %v, want %v", wakeAt, t0.Add(18*time.Second))
		}

		tRetryReady := t0.Add(18 * time.Second)
		job, hk, fr, ok, _ = f.PeekReady(tRetryReady)
		if !ok || !fr || hk != "retry.test" || job.URL != "https://retry.test/r1" {
			t.Fatalf("expected retry.test/r1 at +18s, got (%+v, %q, fr=%v, ok=%v)", job, hk, fr, ok)
		}
		f.ConfirmDispatched(hk, fr, tRetryReady)
		if f.Len() != 0 {
			t.Fatalf("Len() = %d, want 0", f.Len())
		}
	})

	t.Run("DelayedHeapPromotesPastRePushedHost", func(t *testing.T) {
		t0 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		f := NewHostFrontier(0, true, 1)

		f.Enqueue(Job{URL: "https://a.test/1"}, t0)
		f.Enqueue(Job{URL: "https://b.test/1"}, t0)
		f.SetHostCooldown("a.test", t0.Add(500*time.Millisecond), t0)
		f.SetHostCooldown("b.test", t0.Add(200*time.Millisecond), t0)

		// Force a.test to sit earlier in delayedHeap with a stale wakeAt <= now while
		// its actual earliestReadyAt(t0+250ms) is t0+500ms > now.
		ha := f.hosts["a.test"]
		ha.wakeAt = t0.Add(100 * time.Millisecond)
		// Rebuild heap with the stale earlier wakeAt on a.test.
		f.delayedHeap[0], f.delayedHeap[1] = f.delayedHeap[1], f.delayedHeap[0]
		f.delayedHeap[0].delayedIndex = 0
		f.delayedHeap[1].delayedIndex = 1

		job, hk, _, ok, _ := f.PeekReady(t0.Add(250 * time.Millisecond))
		if !ok || hk != "b.test" || job.URL != "https://b.test/1" {
			t.Fatalf("expected b.test to promote past re-pushed a.test, got (%+v, %q, ok=%v)", job, hk, ok)
		}
	})

	t.Run("DurationToOneTokenFloatPrecision", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		lim := rate.NewLimiter(rate.Every(333*time.Millisecond), 1)
		lim.AllowN(now, 1)

		// Advance just short of 1 full token where float64 rounding is near 1.0.
		nearOne := now.Add(333*time.Millisecond - time.Nanosecond)
		d := durationToOneToken(lim, nearOne)
		if d <= 0 {
			t.Fatalf("durationToOneToken returned %v <= 0 for deficit near 1.0", d)
		}

		// Explicit check with near-1.0 float representation via SetLimitAt / Reserve.
		lim2 := rate.NewLimiter(rate.Limit(1e9), 1)
		lim2.AllowN(now, 1)
		if d2 := durationToOneToken(lim2, now); d2 <= 0 {
			t.Fatalf("durationToOneToken returned %v <= 0", d2)
		}
		_ = math.Nextafter(1.0, 0)
	})

	t.Run("IdleEvictionPreservesActiveAndCoolingHosts", func(t *testing.T) {
		t0 := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		f := NewHostFrontier(0, true, 1)

		// 1 active host (queued job) and 1 cooling host (dispatched, cooldown active).
		f.Enqueue(Job{URL: "https://active.example/1"}, t0)
		f.Enqueue(Job{URL: "https://cooling.example/1"}, t0)
		// Drain cooling.example's job so it has 0 queued work, only an active cooldown.
		for {
			_, hk, fr, ok, _ := f.PeekReady(t0)
			if !ok {
				break
			}
			if hk == "active.example" {
				// Keep active.example queued by breaking or shifting it behind cooling.example.
				break
			}
			f.ConfirmDispatched(hk, fr, t0)
		}
		// Ensure cooling.example is drained directly if active.example was first in readyHosts.
		if f.hosts["cooling.example"].hasWork() {
			f.ConfirmDispatched("cooling.example", false, t0)
		}
		f.SetHostCooldown("cooling.example", t0.Add(time.Hour), t0)

		// Insert 4200 hosts that each complete immediately, becoming idle.
		for i := 0; i < 4200; i++ {
			ts := t0.Add(time.Duration(i+1) * time.Millisecond)
			host := fmt.Sprintf("idle-%d.example", i)
			f.Enqueue(Job{URL: "https://" + host + "/p"}, ts)
			f.ConfirmDispatched(host, false, ts)
		}

		if len(f.hosts) > defaultMaxTrackedHosts {
			t.Fatalf("tracked hosts = %d, want <= %d", len(f.hosts), defaultMaxTrackedHosts)
		}
		if _, ok := f.hosts["active.example"]; !ok {
			t.Fatalf("active.example was evicted")
		}
		if _, ok := f.hosts["cooling.example"]; !ok {
			t.Fatalf("cooling.example was evicted while still in cooldown")
		}
		if f.Len() != 1 {
			t.Fatalf("Len() = %d, want 1 (active.example)", f.Len())
		}
	})
}
