package urlmanager

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestURLManager_BasicTransitions(t *testing.T) {
	mgr := NewManager()

	sched, norm, err := mgr.TrySchedule("https://example.com/page1", 0)
	if err != nil || !sched {
		t.Fatalf("expected successful schedule, got sched=%t err=%v", sched, err)
	}

	item, exists := mgr.GetStatus(norm)
	if !exists || item.Status != StatusPending {
		t.Fatalf("expected StatusPending, got exists=%t item=%+v", exists, item)
	}
	if item.Sequence != 1 {
		t.Fatalf("expected sequence 1 for first item, got %d", item.Sequence)
	}

	// Try duplicate
	schedDup, _, err := mgr.TrySchedule("https://example.com/page1#section", 0)
	if err != nil || schedDup {
		t.Fatalf("expected duplicate to not be scheduled, got schedDup=%t err=%v", schedDup, err)
	}

	// Second unique URL should get sequence 2
	sched2, norm2, err := mgr.TrySchedule("https://example.com/page2", 1)
	if err != nil || !sched2 {
		t.Fatalf("expected page2 to schedule, got %v", err)
	}
	item2, _ := mgr.GetStatus(norm2)
	if item2.Sequence != 2 {
		t.Fatalf("expected sequence 2 for second unique item, got %d", item2.Sequence)
	}

	// Mark in progress
	if err := mgr.MarkInProgress(norm); err != nil {
		t.Fatalf("MarkInProgress failed: %v", err)
	}
	item, _ = mgr.GetStatus(norm)
	if item.Status != StatusInProgress {
		t.Fatalf("expected StatusInProgress, got %s", item.Status)
	}

	// Mark completed with metadata
	if err := mgr.MarkCompletedWithMetadata(norm, 200, 1024, 150*time.Millisecond, "data/pages/page1.html"); err != nil {
		t.Fatalf("MarkCompleted failed: %v", err)
	}
	item, _ = mgr.GetStatus(norm)
	if item.Status != StatusCompleted || item.StatusCode != 200 {
		t.Fatalf("expected StatusCompleted with 200, got %+v", item)
	}
	if item.Size != 1024 || item.DurationMs != 150 || item.SavedPath != "data/pages/page1.html" {
		t.Fatalf("metadata mismatch: %+v", item)
	}

	// Check stats
	stats := mgr.GetStats()
	if stats.TotalDiscovered != 2 || stats.Completed != 1 || stats.Pending != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestURLManager_SnapshotConsistencyAndIndependence(t *testing.T) {
	mgr := NewManager()

	_, norm1, _ := mgr.TrySchedule("https://example.com/a", 0)
	_, norm2, _ := mgr.TrySchedule("https://example.com/b", 1)
	_, _, _ = mgr.TrySchedule("https://example.com/c", 1)

	_ = mgr.MarkInProgress(norm1)
	_ = mgr.MarkCompletedWithMetadata(norm1, 200, 500, 50*time.Millisecond, "a.html")
	_ = mgr.MarkInProgress(norm2)

	// Take snapshot
	snap := mgr.Snapshot()

	// 1. Verify snapshot counts
	if snap.Stats.TotalDiscovered != 3 {
		t.Errorf("Stats.TotalDiscovered = %d, want 3", snap.Stats.TotalDiscovered)
	}
	if snap.Stats.Completed != 1 || snap.Stats.InProgress != 1 || snap.Stats.Pending != 1 {
		t.Errorf("Stats breakdown mismatch: %+v", snap.Stats)
	}
	if len(snap.URLs) != 3 {
		t.Fatalf("URLs length = %d, want 3", len(snap.URLs))
	}
	if snap.LastSequence != 3 {
		t.Errorf("LastSequence = %d, want 3", snap.LastSequence)
	}

	// 2. Verify deterministic sequence order
	for i := 0; i < len(snap.URLs); i++ {
		expectedSeq := int64(i + 1)
		if snap.URLs[i].Sequence != expectedSeq {
			t.Errorf("URLs[%d].Sequence = %d, want %d", i, snap.URLs[i].Sequence, expectedSeq)
		}
	}

	// 3. Verify deep copy independence: Mutating snapshot must NOT affect original manager
	snap.URLs[0].Status = StatusFailed
	snap.URLs[0].ErrorMessage = "tampered"

	origItem, exists := mgr.GetStatus(norm1)
	if !exists {
		t.Fatal("norm1 missing from manager")
	}
	if origItem.Status != StatusCompleted || origItem.ErrorMessage != "" {
		t.Errorf("Snapshot mutation leaked into original URLManager: %+v", origItem)
	}

	// 4. Mutating manager after snapshot must not alter the captured snapshot
	_ = mgr.MarkCompleted(norm2, 200)
	if snap.Stats.Completed != 1 {
		t.Errorf("Manager mutation leaked into previously captured snapshot stats")
	}
	if snap.URLs[1].Status != StatusInProgress {
		t.Errorf("Manager mutation leaked into previously captured snapshot URLs")
	}
}

// TestURLManager_ConcurrentTrySchedule tests mutual exclusion under heavy concurrent contention.
// Verifies no race conditions, exactly 1 winner per unique URL, and sequence numbers remain dense and unique.
func TestURLManager_ConcurrentTrySchedule(t *testing.T) {
	mgr := NewManager()

	const numGoroutines = 50
	const numUniqueURLs = 10
	const attemptsPerGoroutine = 40

	var scheduledCounts [numUniqueURLs]int64
	var totalSuccessfulSchedules int64

	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	startBarrier := make(chan struct{})

	for i := 0; i < numGoroutines; i++ {
		go func(workerID int) {
			defer wg.Done()
			<-startBarrier

			for j := 0; j < attemptsPerGoroutine; j++ {
				urlIndex := (workerID + j) % numUniqueURLs
				testURL := fmt.Sprintf("HTTP://Example.COM/page%d#fragment-%d", urlIndex, j)

				scheduled, _, err := mgr.TrySchedule(testURL, 1)
				if err != nil {
					t.Errorf("TrySchedule unexpected error: %v", err)
					return
				}

				if scheduled {
					atomic.AddInt64(&scheduledCounts[urlIndex], 1)
					atomic.AddInt64(&totalSuccessfulSchedules, 1)
				}
			}
		}(i)
	}

	close(startBarrier)
	wg.Wait()

	for i := 0; i < numUniqueURLs; i++ {
		wins := atomic.LoadInt64(&scheduledCounts[i])
		if wins != 1 {
			t.Fatalf("URL index %d was scheduled %d times, expected exactly 1", i, wins)
		}
	}

	if totalSuccessfulSchedules != numUniqueURLs {
		t.Fatalf("Total successful schedules = %d, expected %d", totalSuccessfulSchedules, numUniqueURLs)
	}

	snap := mgr.Snapshot()
	if snap.Stats.TotalDiscovered != numUniqueURLs {
		t.Fatalf("Snapshot TotalDiscovered = %d, expected %d", snap.Stats.TotalDiscovered, numUniqueURLs)
	}
	if snap.LastSequence != numUniqueURLs {
		t.Fatalf("Snapshot LastSequence = %d, expected %d", snap.LastSequence, numUniqueURLs)
	}

	// Verify all sequence numbers from 1 to numUniqueURLs are present and distinct
	seenSeqs := make(map[int64]bool)
	for _, u := range snap.URLs {
		if u.Sequence < 1 || u.Sequence > numUniqueURLs {
			t.Errorf("Unexpected sequence %d", u.Sequence)
		}
		if seenSeqs[u.Sequence] {
			t.Errorf("Duplicate sequence %d encountered", u.Sequence)
		}
		seenSeqs[u.Sequence] = true
	}
}

// TestURLManager_DeterministicDuplicateTargetConcurrency verifies that when multiple concurrent
// goroutines race to schedule the exact same normalized URL (with various raw syntaxes), exactly
// one goroutine succeeds, zero duplicates are created, and no sequence gaps occur.
func TestURLManager_DeterministicDuplicateTargetConcurrency(t *testing.T) {
	mgr := NewManager()

	const numGoroutines = 100
	var successfulSchedules int64
	var failedSchedules int64

	var wg sync.WaitGroup
	wg.Add(numGoroutines)

	startBarrier := make(chan struct{})

	// Syntactic variants of the exact same target URL
	variants := []string{
		"http://127.0.0.1:9000/shared.html",
		"HTTP://127.0.0.1:9000/shared.html",
		"http://127.0.0.1:9000/shared.html#section1",
		"http://127.0.0.1:9000/shared.html#header",
		"http://127.0.0.1:9000/./shared.html",
		"http://127.0.0.1:9000/docs/../shared.html",
	}

	for i := 0; i < numGoroutines; i++ {
		go func(idx int) {
			defer wg.Done()
			<-startBarrier

			rawURL := variants[idx%len(variants)]
			scheduled, _, err := mgr.TrySchedule(rawURL, 1)
			if err != nil {
				t.Errorf("unexpected TrySchedule error: %v", err)
				return
			}

			if scheduled {
				atomic.AddInt64(&successfulSchedules, 1)
			} else {
				atomic.AddInt64(&failedSchedules, 1)
			}
		}(i)
	}

	close(startBarrier)
	wg.Wait()

	if successfulSchedules != 1 {
		t.Fatalf("expected exactly 1 successful schedule, got %d", successfulSchedules)
	}
	if failedSchedules != numGoroutines-1 {
		t.Fatalf("expected %d failed schedules (duplicates), got %d", numGoroutines-1, failedSchedules)
	}

	snap := mgr.Snapshot()
	if snap.Stats.TotalDiscovered != 1 {
		t.Fatalf("expected 1 discovered URL, got %d", snap.Stats.TotalDiscovered)
	}
	if len(snap.URLs) != 1 {
		t.Fatalf("expected 1 URL record in snapshot, got %d", len(snap.URLs))
	}
	if snap.URLs[0].Sequence != 1 {
		t.Fatalf("expected sequence 1, got %d", snap.URLs[0].Sequence)
	}
	if snap.URLs[0].Normalized != "http://127.0.0.1:9000/shared.html" {
		t.Fatalf("expected normalized URL http://127.0.0.1:9000/shared.html, got %s", snap.URLs[0].Normalized)
	}
}

func TestRestore_BackslashSavedPath(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_restore_bs_*")
	if err != nil {
		t.Fatalf("failed creating temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	realFile := filepath.Join(tempDir, "page.html")
	if err := os.WriteFile(realFile, []byte("<html>ok</html>"), 0644); err != nil {
		t.Fatalf("failed writing page file: %v", err)
	}

	backslashPath := strings.ReplaceAll(realFile, "/", "\\")
	mgr := NewManager()
	records := []URLItem{
		{
			Sequence:   1,
			URL:        "https://example.com/",
			Normalized: "https://example.com/",
			Status:     StatusCompleted,
			SavedPath:  backslashPath,
		},
	}

	if err := mgr.Restore(records, RestoreOptions{StorageDir: tempDir}); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	got, ok := mgr.GetStatus("https://example.com/")
	if !ok {
		t.Fatal("expected restored URL record to exist")
	}
	if got.Status != StatusCompleted {
		t.Fatalf("expected StatusCompleted for backslash SavedPath %q, got %s", backslashPath, got.Status)
	}
}

func TestURLManager_RobotsBlockedStatsAndRestore(t *testing.T) {
	mgr := NewManager()

	_, pendingURL, err := mgr.TrySchedule("https://example.com/pending", 1)
	if err != nil {
		t.Fatalf("TrySchedule pending failed: %v", err)
	}
	_ = pendingURL

	_, inProgURL, err := mgr.TrySchedule("https://example.com/in-progress", 1)
	if err != nil {
		t.Fatalf("TrySchedule in-progress failed: %v", err)
	}
	if err := mgr.MarkInProgress(inProgURL); err != nil {
		t.Fatalf("MarkInProgress failed: %v", err)
	}

	_, completedURL, err := mgr.TrySchedule("https://example.com/ok", 0)
	if err != nil {
		t.Fatalf("TrySchedule completed failed: %v", err)
	}
	if err := mgr.MarkCompleted(completedURL, 200); err != nil {
		t.Fatalf("MarkCompleted failed: %v", err)
	}

	_, blocked1, err := mgr.TrySchedule("https://example.com/admin", 1)
	if err != nil {
		t.Fatalf("TrySchedule blocked1 failed: %v", err)
	}
	if err := mgr.MarkFailed(blocked1, 0, fmt.Errorf("%s: rule /admin", RobotsBlockedErrorPrefix)); err != nil {
		t.Fatalf("MarkFailed blocked1 failed: %v", err)
	}

	_, blocked2, err := mgr.TrySchedule("https://example.com/private", 1)
	if err != nil {
		t.Fatalf("TrySchedule blocked2 failed: %v", err)
	}
	if err := mgr.MarkFailed(blocked2, 0, fmt.Errorf("%s: robots.txt HTTP 503", RobotsBlockedErrorPrefix)); err != nil {
		t.Fatalf("MarkFailed blocked2 failed: %v", err)
	}

	_, notFoundURL, err := mgr.TrySchedule("https://example.com/missing", 1)
	if err != nil {
		t.Fatalf("TrySchedule missing failed: %v", err)
	}
	if err := mgr.MarkFailed(notFoundURL, 404, errors.New("HTTP status 404")); err != nil {
		t.Fatalf("MarkFailed notFound failed: %v", err)
	}

	stats := mgr.GetStats()
	snap := mgr.Snapshot()

	if stats != snap.Stats {
		t.Fatalf("GetStats() = %+v, Snapshot().Stats = %+v; want identical counts", stats, snap.Stats)
	}
	if stats.Failed != 3 {
		t.Errorf("Failed = %d, want 3", stats.Failed)
	}
	if stats.RobotsBlocked != 2 {
		t.Errorf("RobotsBlocked = %d, want 2", stats.RobotsBlocked)
	}
	sum := stats.Pending + stats.InProgress + stats.Completed + stats.Failed
	if stats.TotalDiscovered != 6 || stats.TotalDiscovered != sum {
		t.Errorf("TotalDiscovered = %d (sum=%d), want 6 and equality with status sum (%+v)", stats.TotalDiscovered, sum, stats)
	}

	rawJSON, err := json.Marshal(stats)
	if err != nil {
		t.Fatalf("json.Marshal(stats) failed: %v", err)
	}
	if !strings.Contains(string(rawJSON), `"robots_blocked":2`) {
		t.Errorf("marshaled stats JSON %s missing expected robots_blocked count", string(rawJSON))
	}

	// Restore with RetryFailed: false preserves StatusFailed and RobotsBlocked == 2.
	restoredKeep := NewManager()
	if err := restoredKeep.Restore(snap.URLs, RestoreOptions{RetryFailed: false}); err != nil {
		t.Fatalf("Restore(RetryFailed=false) failed: %v", err)
	}
	keepStats := restoredKeep.GetStats()
	keepSnap := restoredKeep.Snapshot().Stats
	if keepStats != keepSnap {
		t.Fatalf("restoredKeep GetStats() = %+v, Snapshot().Stats = %+v; want identical", keepStats, keepSnap)
	}
	if keepStats.Failed != 3 || keepStats.RobotsBlocked != 2 {
		t.Errorf("Restore(RetryFailed=false) stats = %+v, want Failed=3 RobotsBlocked=2", keepStats)
	}
	for _, u := range []string{blocked1, blocked2} {
		item, ok := restoredKeep.GetStatus(u)
		if !ok || item.Status != StatusFailed || !strings.HasPrefix(item.ErrorMessage, RobotsBlockedErrorPrefix) {
			t.Errorf("expected %s to remain StatusFailed with robots prefix, got ok=%t item=%+v", u, ok, item)
		}
	}

	// Restore with RetryFailed: true demotes failed URLs to StatusPending, clears ErrorMessage, and resets RobotsBlocked == 0.
	restoredRetry := NewManager()
	if err := restoredRetry.Restore(snap.URLs, RestoreOptions{RetryFailed: true}); err != nil {
		t.Fatalf("Restore(RetryFailed=true) failed: %v", err)
	}
	retryStats := restoredRetry.GetStats()
	retrySnap := restoredRetry.Snapshot().Stats
	if retryStats != retrySnap {
		t.Fatalf("restoredRetry GetStats() = %+v, Snapshot().Stats = %+v; want identical", retryStats, retrySnap)
	}
	if retryStats.Failed != 0 || retryStats.RobotsBlocked != 0 || retryStats.Pending != 5 || retryStats.Completed != 1 {
		t.Errorf("Restore(RetryFailed=true) stats = %+v, want Pending=5 Completed=1 Failed=0 RobotsBlocked=0", retryStats)
	}
	for _, u := range []string{blocked1, blocked2, notFoundURL} {
		item, ok := restoredRetry.GetStatus(u)
		if !ok || item.Status != StatusPending || item.ErrorMessage != "" || item.StatusCode != 0 {
			t.Errorf("expected %s to be demoted to pending with cleared ErrorMessage, got ok=%t item=%+v", u, ok, item)
		}
	}
}

func TestURLManager_RetryingLifecycleAndIsolation(t *testing.T) {
	mgr := NewManager()

	_, retryURL, err := mgr.TrySchedule("https://example.com/retry", 1)
	if err != nil {
		t.Fatalf("TrySchedule retry failed: %v", err)
	}
	_, pendingURL, err := mgr.TrySchedule("https://example.com/pending", 1)
	if err != nil {
		t.Fatalf("TrySchedule pending failed: %v", err)
	}
	_, failedURL, err := mgr.TrySchedule("https://example.com/failed", 1)
	if err != nil {
		t.Fatalf("TrySchedule failed failed: %v", err)
	}
	_ = pendingURL

	// Non-existent URL check
	if err := mgr.MarkRetrying("https://example.com/missing", 503, errors.New("503"), 1, time.Now().Add(2*time.Second)); err == nil {
		t.Fatal("expected MarkRetrying on unknown URL to return error")
	}

	// Mark retrying with non-UTC timestamp to verify UTC normalization and cloning
	loc := time.FixedZone("UTC+5", 5*3600)
	baseRetryAt := time.Date(2026, 12, 17, 15, 0, 0, 0, loc)
	if err := mgr.MarkRetrying(retryURL, 503, errors.New("retryable HTTP status 503"), 2, baseRetryAt); err != nil {
		t.Fatalf("MarkRetrying failed: %v", err)
	}

	stats := mgr.GetStats()
	snap := mgr.Snapshot()
	if stats != snap.Stats {
		t.Fatalf("GetStats() = %+v, Snapshot().Stats = %+v; want equal", stats, snap.Stats)
	}
	if stats.Retrying != 1 {
		t.Fatalf("Stats.Retrying = %d, want 1", stats.Retrying)
	}
	sum := stats.Pending + stats.InProgress + stats.Retrying + stats.Completed + stats.Failed
	if stats.TotalDiscovered != 3 || stats.TotalDiscovered != sum {
		t.Fatalf("TotalDiscovered = %d (sum=%d), stats=%+v", stats.TotalDiscovered, sum, stats)
	}

	// Verify MarkRetrying fields
	got, ok := mgr.GetStatus(retryURL)
	if !ok {
		t.Fatal("expected retryURL to exist")
	}
	if got.Status != StatusRetrying || got.StatusCode != 503 || got.RetryCount != 2 || got.ErrorMessage != "retryable HTTP status 503" {
		t.Fatalf("unexpected retrying item: %+v", got)
	}
	if got.NextRetryAt == nil || !got.NextRetryAt.Equal(baseRetryAt.UTC()) || got.NextRetryAt.Location() != time.UTC {
		t.Fatalf("NextRetryAt = %v, want UTC %v", got.NextRetryAt, baseRetryAt.UTC())
	}

	// Verify deep-copy isolation across every getter
	mutatedTime := baseRetryAt.UTC().Add(99 * time.Hour)

	fromStatus, _ := mgr.GetStatus(retryURL)
	*fromStatus.NextRetryAt = mutatedTime

	fromSnap := mgr.Snapshot()
	for i := range fromSnap.URLs {
		if fromSnap.URLs[i].Normalized == retryURL {
			*fromSnap.URLs[i].NextRetryAt = mutatedTime
		}
	}

	fromAll := mgr.GetAllItems()
	for i := range fromAll {
		if fromAll[i].Normalized == retryURL {
			*fromAll[i].NextRetryAt = mutatedTime
		}
	}

	fromRetrying := mgr.GetRetryingItems()
	if len(fromRetrying) != 1 || fromRetrying[0].Normalized != retryURL {
		t.Fatalf("GetRetryingItems() = %+v, want 1 retrying item", fromRetrying)
	}
	*fromRetrying[0].NextRetryAt = mutatedTime

	fromSeq, ok := mgr.GetBySequence(got.Sequence)
	if !ok || fromSeq.NextRetryAt == nil {
		t.Fatal("GetBySequence missing retrying item")
	}
	*fromSeq.NextRetryAt = mutatedTime

	retryingStatus := StatusRetrying
	fromFiltered, _, filteredCount := mgr.GetFilteredURLs(URLFilterOptions{Status: &retryingStatus})
	if filteredCount != 1 || len(fromFiltered) != 1 || fromFiltered[0].NextRetryAt == nil {
		t.Fatalf("GetFilteredURLs(StatusRetrying) = %+v (filtered=%d), want 1 item", fromFiltered, filteredCount)
	}
	*fromFiltered[0].NextRetryAt = mutatedTime

	// Confirm internal NextRetryAt remained completely untouched
	checkItem, _ := mgr.GetStatus(retryURL)
	if checkItem.NextRetryAt == nil || !checkItem.NextRetryAt.Equal(baseRetryAt.UTC()) {
		t.Fatalf("NextRetryAt mutated via returned copy! got=%v want=%v", checkItem.NextRetryAt, baseRetryAt.UTC())
	}

	// ShiftRetryingNextRetryAt: <= 0 is a no-op; > 0 shifts only StatusRetrying items
	mgr.ShiftRetryingNextRetryAt(0)
	mgr.ShiftRetryingNextRetryAt(-3 * time.Second)
	checkItem, _ = mgr.GetStatus(retryURL)
	if !checkItem.NextRetryAt.Equal(baseRetryAt.UTC()) {
		t.Fatalf("ShiftRetryingNextRetryAt(<=0) altered NextRetryAt: %v", checkItem.NextRetryAt)
	}

	mgr.ShiftRetryingNextRetryAt(5 * time.Second)
	checkItem, _ = mgr.GetStatus(retryURL)
	wantShifted := baseRetryAt.UTC().Add(5 * time.Second)
	if !checkItem.NextRetryAt.Equal(wantShifted) {
		t.Fatalf("ShiftRetryingNextRetryAt(+5s) = %v, want %v", checkItem.NextRetryAt, wantShifted)
	}

	// Concurrent readers + shifters under -race
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if id%2 == 0 {
					mgr.ShiftRetryingNextRetryAt(time.Millisecond)
				}
				if it, exists := mgr.GetStatus(retryURL); exists && it.NextRetryAt != nil {
					t2 := it.NextRetryAt.Add(time.Hour)
					*it.NextRetryAt = t2
				}
				for _, it := range mgr.GetRetryingItems() {
					if it.NextRetryAt != nil {
						*it.NextRetryAt = time.Unix(0, 0)
					}
				}
				_ = mgr.Snapshot()
				_ = mgr.GetAllItems()
				_, _ = mgr.GetBySequence(1)
				_, _, _ = mgr.GetFilteredURLs(URLFilterOptions{Status: &retryingStatus})
			}
		}(g)
	}
	wg.Wait()

	// MarkInProgress clears NextRetryAt
	if err := mgr.MarkInProgress(retryURL); err != nil {
		t.Fatalf("MarkInProgress failed: %v", err)
	}
	checkItem, _ = mgr.GetStatus(retryURL)
	if checkItem.Status != StatusInProgress || checkItem.NextRetryAt != nil {
		t.Fatalf("expected MarkInProgress to clear NextRetryAt, got %+v", checkItem)
	}

	// Re-mark retrying then complete -> MarkCompletedWithMetadata clears ErrorMessage and NextRetryAt
	if err := mgr.MarkRetrying(retryURL, 429, errors.New("retryable HTTP status 429"), 3, baseRetryAt); err != nil {
		t.Fatalf("MarkRetrying failed: %v", err)
	}
	if err := mgr.MarkCompletedWithMetadata(retryURL, 200, 512, 20*time.Millisecond, "retry.html"); err != nil {
		t.Fatalf("MarkCompletedWithMetadata failed: %v", err)
	}
	checkItem, _ = mgr.GetStatus(retryURL)
	if checkItem.Status != StatusCompleted || checkItem.StatusCode != 200 || checkItem.ErrorMessage != "" || checkItem.NextRetryAt != nil {
		t.Fatalf("expected MarkCompletedWithMetadata to clear ErrorMessage and NextRetryAt, got %+v", checkItem)
	}

	// MarkFailed clears NextRetryAt
	if err := mgr.MarkRetrying(failedURL, 502, errors.New("retryable HTTP status 502"), 3, baseRetryAt); err != nil {
		t.Fatalf("MarkRetrying failedURL failed: %v", err)
	}
	if err := mgr.MarkFailed(failedURL, 502, errors.New("max retries exceeded")); err != nil {
		t.Fatalf("MarkFailed failed: %v", err)
	}
	failedItem, _ := mgr.GetStatus(failedURL)
	if failedItem.Status != StatusFailed || failedItem.NextRetryAt != nil || failedItem.RetryCount != 3 {
		t.Fatalf("expected MarkFailed to clear NextRetryAt while keeping RetryCount=3, got %+v", failedItem)
	}

	// Restore preserves StatusRetrying (with RetryCount & cloned NextRetryAt) and resets RetryCount on RetryFailed
	retryAtCopy := baseRetryAt.UTC()
	failedAtCopy := baseRetryAt.UTC().Add(10 * time.Second)
	records := []URLItem{
		{
			Sequence:     1,
			URL:          "https://example.com/r",
			Normalized:   "https://example.com/r",
			Status:       StatusRetrying,
			Depth:        1,
			StatusCode:   503,
			ErrorMessage: "retryable HTTP status 503",
			RetryCount:   2,
			NextRetryAt:  &retryAtCopy,
		},
		{
			Sequence:     2,
			URL:          "https://example.com/f",
			Normalized:   "https://example.com/f",
			Status:       StatusFailed,
			Depth:        1,
			StatusCode:   500,
			ErrorMessage: "retryable HTTP status 500",
			RetryCount:   3,
			NextRetryAt:  &failedAtCopy,
		},
	}

	// 1) RetryFailed: false preserves both StatusRetrying and StatusFailed RetryCount
	restoredNoRetry := NewManager()
	if err := restoredNoRetry.Restore(records, RestoreOptions{RetryFailed: false}); err != nil {
		t.Fatalf("Restore(RetryFailed=false) failed: %v", err)
	}
	// Mutate caller's pointer after Restore to confirm Restore cloned it
	retryAtCopy = retryAtCopy.Add(24 * time.Hour)
	rItem, _ := restoredNoRetry.GetStatus("https://example.com/r")
	if rItem.Status != StatusRetrying || rItem.RetryCount != 2 || rItem.NextRetryAt == nil || !rItem.NextRetryAt.Equal(baseRetryAt.UTC()) {
		t.Fatalf("Restore(RetryFailed=false) retrying mismatch: %+v", rItem)
	}
	fItem, _ := restoredNoRetry.GetStatus("https://example.com/f")
	if fItem.Status != StatusFailed || fItem.RetryCount != 3 {
		t.Fatalf("Restore(RetryFailed=false) failed mismatch: %+v", fItem)
	}

	// 2) RetryFailed: true preserves StatusRetrying AND resets demoted StatusFailed RetryCount=0 & NextRetryAt=nil
	retryAtCopy = baseRetryAt.UTC()
	restoredWithRetry := NewManager()
	if err := restoredWithRetry.Restore(records, RestoreOptions{RetryFailed: true}); err != nil {
		t.Fatalf("Restore(RetryFailed=true) failed: %v", err)
	}
	// Idempotent second call
	if err := restoredWithRetry.Restore(records, RestoreOptions{RetryFailed: true}); err != nil {
		t.Fatalf("second Restore(RetryFailed=true) failed: %v", err)
	}
	rItem2, _ := restoredWithRetry.GetStatus("https://example.com/r")
	if rItem2.Status != StatusRetrying || rItem2.RetryCount != 2 || rItem2.NextRetryAt == nil || !rItem2.NextRetryAt.Equal(baseRetryAt.UTC()) {
		t.Fatalf("Restore(RetryFailed=true) retrying mismatch: %+v", rItem2)
	}
	fItem2, _ := restoredWithRetry.GetStatus("https://example.com/f")
	if fItem2.Status != StatusPending || fItem2.RetryCount != 0 || fItem2.NextRetryAt != nil || fItem2.ErrorMessage != "" || fItem2.StatusCode != 0 {
		t.Fatalf("Restore(RetryFailed=true) demoted failed item mismatch: %+v", fItem2)
	}
}

func scanStatsOracle(m *Manager) Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var oracle Stats
	oracle.TotalDiscovered = len(m.urls)
	for _, item := range m.urls {
		tallyItemStatus(&oracle, item)
	}
	return oracle
}

func assertStatsParity(t *testing.T, step string, m *Manager) {
	t.Helper()
	want := scanStatsOracle(m)
	got := m.GetStats()
	if got != want {
		t.Fatalf("%s: GetStats() = %+v, oracle = %+v", step, got, want)
	}
	snap := m.Snapshot()
	if snap.Stats != want {
		t.Fatalf("%s: Snapshot().Stats = %+v, oracle = %+v", step, snap.Stats, want)
	}
	statusSum := got.Pending + got.InProgress + got.Retrying + got.Completed + got.Failed
	if got.TotalDiscovered != statusSum {
		t.Fatalf("%s: TotalDiscovered=%d != status sum=%d (%+v)", step, got.TotalDiscovered, statusSum, got)
	}
	if got.RobotsBlocked < 0 || got.RobotsBlocked > got.Failed {
		t.Fatalf("%s: invalid RobotsBlocked=%d (Failed=%d)", step, got.RobotsBlocked, got.Failed)
	}
}

func TestURLManager_IncrementalStatsParity(t *testing.T) {
	mgr := NewManager()
	assertStatsParity(t, "initial", mgr)

	_, u1, err := mgr.TrySchedule("https://example.com/1", 0)
	if err != nil {
		t.Fatalf("TrySchedule u1 failed: %v", err)
	}
	assertStatsParity(t, "schedule u1", mgr)

	// Duplicate must not alter counters
	schedDup, _, err := mgr.TrySchedule("https://example.com/1#frag", 0)
	if err != nil || schedDup {
		t.Fatalf("expected duplicate u1 to be ignored, got sched=%t err=%v", schedDup, err)
	}
	assertStatsParity(t, "duplicate u1", mgr)

	_, u2, _ := mgr.TrySchedule("https://example.com/2", 1)
	_, u3, _ := mgr.TrySchedule("https://example.com/3", 1)
	_, u4, _ := mgr.TrySchedule("https://example.com/4", 1)
	assertStatsParity(t, "schedule u2-u4", mgr)

	if err := mgr.MarkInProgress(u1); err != nil {
		t.Fatalf("MarkInProgress u1 failed: %v", err)
	}
	assertStatsParity(t, "u1 in_progress", mgr)

	if err := mgr.MarkCompletedWithMetadata(u1, 200, 128, 10*time.Millisecond, "u1.html"); err != nil {
		t.Fatalf("MarkCompletedWithMetadata u1 failed: %v", err)
	}
	assertStatsParity(t, "u1 completed", mgr)

	// Mark u2 failed with robots prefix
	if err := mgr.MarkFailed(u2, 0, fmt.Errorf("%s: rule /2", RobotsBlockedErrorPrefix)); err != nil {
		t.Fatalf("MarkFailed u2 robots failed: %v", err)
	}
	assertStatsParity(t, "u2 failed robots", mgr)
	if got := mgr.GetStats(); got.RobotsBlocked != 1 {
		t.Fatalf("expected RobotsBlocked=1, got %+v", got)
	}

	// MarkFailed with err == nil preserves RobotsBlockedErrorPrefix and must keep RobotsBlocked == 1
	if err := mgr.MarkFailed(u2, 403, nil); err != nil {
		t.Fatalf("MarkFailed u2 nil err failed: %v", err)
	}
	assertStatsParity(t, "u2 failed nil err preserves robots", mgr)
	if got := mgr.GetStats(); got.RobotsBlocked != 1 || got.Failed != 1 {
		t.Fatalf("expected Failed=1 RobotsBlocked=1 after err==nil, got %+v", got)
	}

	// Overwriting robots error with non-robots error must decrement RobotsBlocked
	if err := mgr.MarkFailed(u2, 404, errors.New("HTTP 404")); err != nil {
		t.Fatalf("MarkFailed u2 non-robots failed: %v", err)
	}
	assertStatsParity(t, "u2 failed overwrite non-robots", mgr)
	if got := mgr.GetStats(); got.RobotsBlocked != 0 || got.Failed != 1 {
		t.Fatalf("expected Failed=1 RobotsBlocked=0 after overwrite, got %+v", got)
	}

	// MarkRetrying then MarkFailed with nil err (non-robots)
	if err := mgr.MarkRetrying(u3, 503, errors.New("HTTP 503"), 1, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("MarkRetrying u3 failed: %v", err)
	}
	assertStatsParity(t, "u3 retrying", mgr)

	// MarkRetrying with robots error cleared via MarkCompletedWithMetadata
	if err := mgr.MarkFailed(u4, 0, fmt.Errorf("%s: disallow", RobotsBlockedErrorPrefix)); err != nil {
		t.Fatalf("MarkFailed u4 robots failed: %v", err)
	}
	assertStatsParity(t, "u4 failed robots", mgr)
	if err := mgr.MarkRetrying(u4, 503, nil, 1, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("MarkRetrying u4 nil err failed: %v", err)
	}
	assertStatsParity(t, "u4 retrying cleared error", mgr)
	if got := mgr.GetStats(); got.RobotsBlocked != 0 || got.Retrying != 2 {
		t.Fatalf("expected Retrying=2 RobotsBlocked=0, got %+v", got)
	}

	// Restore parity: in_progress demotion, missing/valid completed, RetryFailed, and duplicate Normalized cleanup
	storageDir := t.TempDir()
	validFile := filepath.Join(storageDir, "ok.html")
	if err := os.WriteFile(validFile, []byte("<html>ok</html>"), 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	now := time.Now().UTC()
	nextRetry := now.Add(5 * time.Second)
	records := []URLItem{
		{Sequence: 1, URL: "https://example.com/inprog", Normalized: "https://example.com/inprog", Status: StatusInProgress},
		{Sequence: 2, URL: "https://example.com/missing", Normalized: "https://example.com/missing", Status: StatusCompleted, SavedPath: filepath.Join(storageDir, "nope.html")},
		{Sequence: 3, URL: "https://example.com/ok", Normalized: "https://example.com/ok", Status: StatusCompleted, SavedPath: validFile},
		{Sequence: 4, URL: "https://example.com/retry", Normalized: "https://example.com/retry", Status: StatusRetrying, RetryCount: 1, NextRetryAt: &nextRetry},
		// Duplicate Normalized: first is robots-blocked failed, second overwrites as pending
		{Sequence: 5, URL: "https://example.com/dup", Normalized: "https://example.com/dup", Status: StatusFailed, ErrorMessage: RobotsBlockedErrorPrefix + ": first"},
		{Sequence: 6, URL: "https://example.com/dup", Normalized: "https://example.com/dup", Status: StatusPending},
		// Preserved robots-blocked failed record
		{Sequence: 7, URL: "https://example.com/rob", Normalized: "https://example.com/rob", Status: StatusFailed, ErrorMessage: RobotsBlockedErrorPrefix + ": rule"},
	}

	restoredKeep := NewManager()
	if err := restoredKeep.Restore(records, RestoreOptions{StorageDir: storageDir, RetryFailed: false}); err != nil {
		t.Fatalf("Restore(RetryFailed=false) failed: %v", err)
	}
	assertStatsParity(t, "restore RetryFailed=false", restoredKeep)
	wantKeep := Stats{TotalDiscovered: 6, Pending: 3, Completed: 1, Retrying: 1, Failed: 1, RobotsBlocked: 1}
	if got := restoredKeep.GetStats(); got != wantKeep {
		t.Fatalf("Restore(RetryFailed=false) stats = %+v, want %+v", got, wantKeep)
	}

	restoredRetry := NewManager()
	if err := restoredRetry.Restore(records, RestoreOptions{StorageDir: storageDir, RetryFailed: true}); err != nil {
		t.Fatalf("Restore(RetryFailed=true) failed: %v", err)
	}
	assertStatsParity(t, "restore RetryFailed=true", restoredRetry)
	wantRetry := Stats{TotalDiscovered: 6, Pending: 4, Completed: 1, Retrying: 1, Failed: 0, RobotsBlocked: 0}
	if got := restoredRetry.GetStats(); got != wantRetry {
		t.Fatalf("Restore(RetryFailed=true) stats = %+v, want %+v", got, wantRetry)
	}
}

func TestURLManager_BySequenceIndex(t *testing.T) {
	mgr := NewManager()

	// Non-positive and missing sequence lookups
	for _, seq := range []int64{-10, -1, 0, 1, 999} {
		if item, ok := mgr.GetBySequence(seq); ok || item != nil {
			t.Fatalf("GetBySequence(%d) = (%+v, %t), want (nil, false)", seq, item, ok)
		}
	}

	// Contiguous scheduled items
	_, u1, _ := mgr.TrySchedule("https://example.com/a", 0)
	_, u2, _ := mgr.TrySchedule("https://example.com/b", 1)
	item1, ok := mgr.GetBySequence(1)
	if !ok || item1.Normalized != u1 || item1.Sequence != 1 {
		t.Fatalf("GetBySequence(1) = (%+v, %t), want %s", item1, ok, u1)
	}
	item2, ok := mgr.GetBySequence(2)
	if !ok || item2.Normalized != u2 || item2.Sequence != 2 {
		t.Fatalf("GetBySequence(2) = (%+v, %t), want %s", item2, ok, u2)
	}

	// Restore with sparse/high sequence ID, seq <= 0, and duplicate Normalized cleanup
	const highSeq int64 = 1_000_000_000
	baseRetry := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	records := []URLItem{
		{Sequence: 0, URL: "https://example.com/zero", Normalized: "https://example.com/zero", Status: StatusPending},
		{Sequence: -5, URL: "https://example.com/neg", Normalized: "https://example.com/neg", Status: StatusPending},
		{Sequence: 10, URL: "https://example.com/dup", Normalized: "https://example.com/dup", Status: StatusPending},
		{Sequence: 20, URL: "https://example.com/dup", Normalized: "https://example.com/dup", Status: StatusRetrying, NextRetryAt: &baseRetry},
		{Sequence: highSeq, URL: "https://example.com/high", Normalized: "https://example.com/high", Status: StatusPending},
	}
	if err := mgr.Restore(records, RestoreOptions{}); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	if item, ok := mgr.GetBySequence(0); ok || item != nil {
		t.Fatalf("expected seq 0 skipped, got (%+v, %t)", item, ok)
	}
	if item, ok := mgr.GetBySequence(-5); ok || item != nil {
		t.Fatalf("expected seq -5 skipped, got (%+v, %t)", item, ok)
	}
	// Stale seq 10 removed when duplicate Normalized replaced by seq 20
	if item, ok := mgr.GetBySequence(10); ok || item != nil {
		t.Fatalf("expected stale seq 10 removed on duplicate Normalized, got (%+v, %t)", item, ok)
	}
	dupItem, ok := mgr.GetBySequence(20)
	if !ok || dupItem.Normalized != "https://example.com/dup" || dupItem.NextRetryAt == nil {
		t.Fatalf("GetBySequence(20) = (%+v, %t), unexpected", dupItem, ok)
	}
	// Deep-copy isolation of NextRetryAt
	*dupItem.NextRetryAt = baseRetry.Add(48 * time.Hour)
	dupCheck, _ := mgr.GetBySequence(20)
	if !dupCheck.NextRetryAt.Equal(baseRetry) {
		t.Fatalf("mutating GetBySequence copy leaked into manager: got %v want %v", dupCheck.NextRetryAt, baseRetry)
	}

	highItem, ok := mgr.GetBySequence(highSeq)
	if !ok || highItem.Normalized != "https://example.com/high" {
		t.Fatalf("GetBySequence(%d) = (%+v, %t), want high", highSeq, highItem, ok)
	}
	// Next scheduled URL uses highSeq + 1
	_, uNew, err := mgr.TrySchedule("https://example.com/after-high", 1)
	if err != nil {
		t.Fatalf("TrySchedule after-high failed: %v", err)
	}
	afterHigh, ok := mgr.GetBySequence(highSeq + 1)
	if !ok || afterHigh.Normalized != uNew {
		t.Fatalf("GetBySequence(%d) = (%+v, %t), want %s", highSeq+1, afterHigh, ok, uNew)
	}

	// Concurrent reads/writes under -race
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				if id%2 == 0 {
					_, _, _ = mgr.TrySchedule(fmt.Sprintf("https://example.com/c/%d/%d", id, i), 1)
					mgr.ShiftRetryingNextRetryAt(time.Millisecond)
				} else {
					_, _ = mgr.GetBySequence(20)
					_, _ = mgr.GetBySequence(highSeq)
					_, _ = mgr.GetBySequence(int64(i%5 - 1))
					_ = mgr.GetStats()
				}
			}
		}(g)
	}
	wg.Wait()
	assertStatsParity(t, "after concurrent bySeq stress", mgr)
}

func newBenchManager(n int) *Manager {
	mgr := NewManager()
	records := make([]URLItem, n)
	for i := 0; i < n; i++ {
		u := fmt.Sprintf("https://example.com/page/%d", i)
		records[i] = URLItem{
			Sequence:   int64(i + 1),
			URL:        u,
			Normalized: u,
			Status:     StatusPending,
			Depth:      1,
		}
	}
	_ = mgr.Restore(records, RestoreOptions{})
	return mgr
}

func BenchmarkGetStats(b *testing.B) {
	mgr := newBenchManager(10000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = mgr.GetStats()
	}
}

func BenchmarkGetBySequence(b *testing.B) {
	const count = 10000
	mgr := newBenchManager(count)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = mgr.GetBySequence(int64((i % count) + 1))
	}
}

func TestValidateSavedPath_ShardedAndSecurity(t *testing.T) {
	t.Run("IsValidShardDir", func(t *testing.T) {
		valid := []string{"00", "09", "9a", "af", "ff", "a1", "0f", "7c"}
		for _, s := range valid {
			if !IsValidShardDir(s) {
				t.Errorf("IsValidShardDir(%q) = false, want true", s)
			}
		}
		invalid := []string{"", "a", "abc", "AA", "A0", "0F", "gg", "g0", "a ", " a", "a/", "/a", `a\`, "..", "."}
		for _, s := range invalid {
			if IsValidShardDir(s) {
				t.Errorf("IsValidShardDir(%q) = true, want false", s)
			}
		}
	})

	storageDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.html")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0644); err != nil {
		t.Fatalf("WriteFile outsideFile failed: %v", err)
	}

	t.Run("ValidLayouts", func(t *testing.T) {
		nonExistentStorage := filepath.Join(storageDir, "does-not-exist-yet")
		validCases := []struct {
			name    string
			storage string
			saved   string
		}{
			{"FlatLegacy", storageDir, filepath.Join(storageDir, "page.html")},
			{"DotDotPrefixFilename", storageDir, filepath.Join(storageDir, "..page.html")},
			{"ShardDepth1", storageDir, filepath.Join(storageDir, "a1", "page.html")},
			{"ShardDepth1Backslash", storageDir, strings.ReplaceAll(filepath.Join(storageDir, "0f", "page.html"), "/", `\`)},
			{"ShardDotDotPrefixFilename", storageDir, filepath.Join(storageDir, "ff", "..hidden.html")},
			{"NonExistentStorageFlat", nonExistentStorage, filepath.Join(nonExistentStorage, "page.html")},
			{"NonExistentStorageShard", nonExistentStorage, filepath.Join(nonExistentStorage, "ab", "page.html")},
		}
		for _, tc := range validCases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := ValidateSavedPath(tc.storage, tc.saved)
				if err != nil {
					t.Fatalf("ValidateSavedPath(%q, %q) unexpected error: %v", tc.storage, tc.saved, err)
				}
				if got == "" {
					t.Fatalf("ValidateSavedPath(%q, %q) returned empty path", tc.storage, tc.saved)
				}
			})
		}
	})

	t.Run("RejectedLayouts", func(t *testing.T) {
		invalidCases := []struct {
			name  string
			saved string
		}{
			{"Empty", ""},
			{"WhitespaceOnly", "   \t  "},
			{"TrailingForwardSlashShard", filepath.Join(storageDir, "ab") + "/"},
			{"TrailingBackslashShard", filepath.Join(storageDir, "ab") + `\`},
			{"TrailingForwardSlashFile", filepath.Join(storageDir, "page.html") + "/"},
			{"UppercaseShard", filepath.Join(storageDir, "AA", "page.html")},
			{"NonHexShard", filepath.Join(storageDir, "gg", "page.html")},
			{"ShortShard", filepath.Join(storageDir, "a", "page.html")},
			{"LongShard", filepath.Join(storageDir, "abc", "page.html")},
			{"Depth2", filepath.Join(storageDir, "ab", "cd", "page.html")},
			{"ParentTraversal", filepath.Join(storageDir, "..", "secret.html")},
			{"WindowsTraversal", storageDir + `\..\..\windows\system.ini`},
			{"AbsoluteEscape", outsideFile},
			{"StorageDirItself", storageDir},
		}
		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ValidateSavedPath(storageDir, tc.saved)
				if err == nil {
					t.Fatalf("ValidateSavedPath(%q, %q) expected error, got nil", storageDir, tc.saved)
				}
				if !strings.Contains(err.Error(), "security violation:") {
					t.Fatalf("ValidateSavedPath(%q, %q) error %q missing 'security violation:'", storageDir, tc.saved, err.Error())
				}
			})
		}
	})

	t.Run("SymlinkRejections", func(t *testing.T) {
		// Symlinked shard directory pointing outside storage
		shardLink := filepath.Join(storageDir, "ab")
		if err := os.Symlink(outsideDir, shardLink); err != nil {
			t.Skipf("os.Symlink not permitted in this environment (%v); skipping symlink subtests", err)
		}
		if _, err := ValidateSavedPath(storageDir, filepath.Join(shardLink, "secret.html")); err == nil {
			t.Fatal("expected symlinked shard dir to be rejected")
		} else if !strings.Contains(err.Error(), "security violation:") || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("unexpected error for symlinked shard dir: %v", err)
		}

		// Symlinked target file inside valid shard pointing outside storage
		validShard := filepath.Join(storageDir, "cd")
		if err := os.MkdirAll(validShard, 0755); err != nil {
			t.Fatalf("MkdirAll failed: %v", err)
		}
		fileLink := filepath.Join(validShard, "page.html")
		if err := os.Symlink(outsideFile, fileLink); err != nil {
			t.Fatalf("os.Symlink fileLink failed: %v", err)
		}
		if _, err := ValidateSavedPath(storageDir, fileLink); err == nil {
			t.Fatal("expected symlinked file inside shard to be rejected")
		} else if !strings.Contains(err.Error(), "security violation:") || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("unexpected error for symlinked file: %v", err)
		}

		// Dangling symlink shard directory
		danglingShard := filepath.Join(storageDir, "ef")
		if err := os.Symlink(filepath.Join(outsideDir, "missing-dir"), danglingShard); err != nil {
			t.Fatalf("os.Symlink danglingShard failed: %v", err)
		}
		if _, err := ValidateSavedPath(storageDir, filepath.Join(danglingShard, "page.html")); err == nil {
			t.Fatal("expected dangling shard symlink to be rejected")
		} else if !strings.Contains(err.Error(), "security violation:") || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("unexpected error for dangling shard symlink: %v", err)
		}

		// Dangling symlink target file inside valid shard
		danglingFile := filepath.Join(validShard, "dangling.html")
		if err := os.Symlink(filepath.Join(outsideDir, "missing.html"), danglingFile); err != nil {
			t.Fatalf("os.Symlink danglingFile failed: %v", err)
		}
		if _, err := ValidateSavedPath(storageDir, danglingFile); err == nil {
			t.Fatal("expected dangling file symlink to be rejected")
		} else if !strings.Contains(err.Error(), "security violation:") || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("unexpected error for dangling file symlink: %v", err)
		}
	})
}

func TestURLManager_MarkPending(t *testing.T) {
	mgr := NewManager()

	_, inProgURL, err := mgr.TrySchedule("https://example.com/in-progress", 0)
	if err != nil {
		t.Fatalf("TrySchedule inProgURL failed: %v", err)
	}
	_, retryingURL, err := mgr.TrySchedule("https://example.com/retrying", 1)
	if err != nil {
		t.Fatalf("TrySchedule retryingURL failed: %v", err)
	}
	_, robotsURL, err := mgr.TrySchedule("https://example.com/robots", 1)
	if err != nil {
		t.Fatalf("TrySchedule robotsURL failed: %v", err)
	}
	assertStatsParity(t, "initial schedule", mgr)

	// 1. in_progress -> pending
	if err := mgr.MarkInProgress(inProgURL); err != nil {
		t.Fatalf("MarkInProgress failed: %v", err)
	}
	beforeInProg := time.Now()
	if err := mgr.MarkPending(inProgURL); err != nil {
		t.Fatalf("MarkPending(inProgURL) failed: %v", err)
	}
	gotInProg, ok := mgr.GetStatus(inProgURL)
	if !ok {
		t.Fatal("inProgURL missing after MarkPending")
	}
	if gotInProg.Status != StatusPending || gotInProg.NextRetryAt != nil {
		t.Fatalf("inProgURL mismatch: %+v", gotInProg)
	}
	if gotInProg.UpdatedAt.Before(beforeInProg) {
		t.Fatalf("expected UpdatedAt >= %v, got %v", beforeInProg, gotInProg.UpdatedAt)
	}
	assertStatsParity(t, "in_progress -> pending", mgr)
	if s := mgr.GetStats(); s.InProgress != 0 || s.Pending != 3 {
		t.Fatalf("unexpected stats after in_progress -> pending: %+v", s)
	}

	// 2. retrying -> pending preserves RetryCount and ErrorMessage, clears NextRetryAt
	retryErr := errors.New("retryable HTTP status 503")
	retryAt := time.Now().UTC().Add(30 * time.Second)
	if err := mgr.MarkRetrying(retryingURL, 503, retryErr, 2, retryAt); err != nil {
		t.Fatalf("MarkRetrying failed: %v", err)
	}
	assertStatsParity(t, "before retrying -> pending", mgr)
	if err := mgr.MarkPending(retryingURL); err != nil {
		t.Fatalf("MarkPending(retryingURL) failed: %v", err)
	}
	gotRetry, ok := mgr.GetStatus(retryingURL)
	if !ok {
		t.Fatal("retryingURL missing after MarkPending")
	}
	if gotRetry.Status != StatusPending || gotRetry.NextRetryAt != nil || gotRetry.RetryCount != 2 || gotRetry.ErrorMessage != retryErr.Error() {
		t.Fatalf("retryingURL mismatch after MarkPending: %+v", gotRetry)
	}
	assertStatsParity(t, "retrying -> pending", mgr)
	if s := mgr.GetStats(); s.Retrying != 0 || s.Pending != 3 {
		t.Fatalf("unexpected stats after retrying -> pending: %+v", s)
	}

	// 3. unknown URL returns error without altering Stats
	statsBeforeMissing := mgr.GetStats()
	if err := mgr.MarkPending("https://example.com/unknown"); err == nil || !strings.Contains(err.Error(), "url not found") {
		t.Fatalf("expected url not found error, got %v", err)
	}
	if got := mgr.GetStats(); got != statsBeforeMissing {
		t.Fatalf("stats changed on missing URL: got %+v want %+v", got, statsBeforeMissing)
	}
	assertStatsParity(t, "after unknown URL error", mgr)

	// 4. robots-blocked failed -> pending decrements RobotsBlocked and Failed cleanly
	robotsErr := fmt.Errorf("%s: disallow /robots", RobotsBlockedErrorPrefix)
	if err := mgr.MarkFailed(robotsURL, 0, robotsErr); err != nil {
		t.Fatalf("MarkFailed(robotsURL) failed: %v", err)
	}
	if s := mgr.GetStats(); s.Failed != 1 || s.RobotsBlocked != 1 {
		t.Fatalf("expected Failed=1 RobotsBlocked=1 before MarkPending, got %+v", s)
	}
	if err := mgr.MarkPending(robotsURL); err != nil {
		t.Fatalf("MarkPending(robotsURL) failed: %v", err)
	}
	gotRobots, ok := mgr.GetStatus(robotsURL)
	if !ok {
		t.Fatal("robotsURL missing after MarkPending")
	}
	if gotRobots.Status != StatusPending || gotRobots.NextRetryAt != nil || gotRobots.ErrorMessage != robotsErr.Error() {
		t.Fatalf("robotsURL mismatch after MarkPending: %+v", gotRobots)
	}
	assertStatsParity(t, "robots failed -> pending", mgr)
	if s := mgr.GetStats(); s.Failed != 0 || s.RobotsBlocked != 0 || s.Pending != 3 {
		t.Fatalf("expected Failed=0 RobotsBlocked=0 Pending=3 after MarkPending, got %+v", s)
	}
}
