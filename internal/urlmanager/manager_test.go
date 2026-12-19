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
