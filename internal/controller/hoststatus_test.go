package controller

import (
	"reflect"
	"testing"
	"time"
)

func TestHostFrontier_HostStatuses(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	f := NewHostFrontier(500*time.Millisecond, true, 1) // burst=1

	enqueue := func(url string) { f.Enqueue(Job{URL: url}, now) }
	enqueue("http://pacing.test/1")
	enqueue("http://pacing.test/2")
	enqueue("http://pacing.test/3")
	enqueue("http://pacing.test/4")
	f.ObserveCrawlDelay("pacing.test", 2*time.Second, now)
	f.ConfirmDispatched("pacing.test", false, now)

	enqueue("http://cooling.test/1")
	enqueue("http://cooling.test/2")
	f.SetHostCooldown("cooling.test", now.Add(30*time.Second), now)

	enqueue("http://ready.test/1")
	f.ScheduleRetry(Job{URL: "http://retry.test/1", RetryCount: 1}, now.Add(4*time.Second), now)

	enqueue("http://zidle.test/1")
	f.ConfirmDispatched("zidle.test", false, now)

	want := []HostStatus{
		{Host: "pacing.test", State: HostStatePacing, DelayMs: 2000, CrawlDelayMs: 2000, WaitMs: 2000, Pending: 3},
		{Host: "cooling.test", State: HostStateCooldown, DelayMs: 500, WaitMs: 30000, Pending: 2},
		{Host: "ready.test", State: HostStateReady, DelayMs: 500, Pending: 1},
		{Host: "retry.test", State: HostStateRetryWait, DelayMs: 500, WaitMs: 4000, Retrying: 1},
		{Host: "zidle.test", State: HostStateIdle, DelayMs: 500},
	}
	got, total := f.HostStatuses(now, 20)
	if total != 5 || !reflect.DeepEqual(got, want) {
		t.Fatalf("total=%d\n got %+v\nwant %+v", total, got, want)
	}

	// Reading the status twice must not consume tokens or change what is dispatched next.
	if again, _ := f.HostStatuses(now, 20); !reflect.DeepEqual(again, want) {
		t.Fatalf("second read differs: %+v", again)
	}
	if _, host, _, ok, _ := f.PeekReady(now); !ok || host != "ready.test" {
		t.Fatalf("PeekReady = %q, %v; want ready.test", host, ok)
	}

	limited, total := f.HostStatuses(now, 2)
	if total != 5 || len(limited) != 2 || limited[0].Host != "pacing.test" {
		t.Fatalf("limit not applied: total=%d got %+v", total, limited)
	}
}
