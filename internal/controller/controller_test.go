package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crawlsync/internal/fetcher"
	"crawlsync/internal/state"
	"crawlsync/internal/urlmanager"
)

func boolPtr(v bool) *bool {
	return &v
}

func durationPtr(d time.Duration) *time.Duration {
	return &d
}

func intPtr(v int) *int {
	return &v
}

func TestController_CompleteGraphCrawl(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	var requestCounts sync.Map
	var totalRequests int64

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&totalRequests, 1)
		val, _ := requestCounts.LoadOrStore(r.URL.Path, new(int64))
		counter := val.(*int64)
		atomic.AddInt64(counter, 1)

		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprint(w, `
				<html><body>
					<h1>Home</h1>
					<a href="/page1">Page 1</a>
					<a href="/page2">Page 2</a>
				</body></html>`)
		case "/page1":
			_, _ = fmt.Fprint(w, `
				<html><body>
					<h1>Page 1</h1>
					<a href="/page3">Page 3</a>
					<a href="/page2">Page 2 duplicate</a>
				</body></html>`)
		case "/page2":
			_, _ = fmt.Fprint(w, `
				<html><body>
					<h1>Page 2</h1>
					<a href="/page1">Page 1 cycle</a>
					<a href="/page3">Page 3 duplicate</a>
				</body></html>`)
		case "/page3":
			_, _ = fmt.Fprint(w, `
				<html><body>
					<h1>Page 3</h1>
					<a href="/">Back to Home</a>
				</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        4,
		MaxPages:           10,
		MaxDepth:           5,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0, // Disabled periodic for this test
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = ctrl.Run(ctx)
	if err != nil {
		t.Fatalf("Controller run failed: %v", err)
	}

	stats := mgr.GetStats()

	// 1. Assert exactly 4 pages discovered and completed (/, /page1, /page2, /page3)
	if stats.Completed != 4 {
		t.Errorf("expected 4 completed pages, got %d", stats.Completed)
	}
	if stats.Pending != 0 {
		t.Errorf("expected 0 pending pages, got %d", stats.Pending)
	}
	if stats.InProgress != 0 {
		t.Errorf("expected 0 in_progress pages, got %d", stats.InProgress)
	}
	if stats.Failed != 0 {
		t.Errorf("expected 0 failed pages, got %d", stats.Failed)
	}

	// 2. Assert NO duplicate fetches: every page must be requested exactly once
	expectedPaths := []string{"/", "/page1", "/page2", "/page3"}
	for _, p := range expectedPaths {
		val, ok := requestCounts.Load(p)
		if !ok {
			t.Errorf("path %s was never requested", p)
			continue
		}
		count := atomic.LoadInt64(val.(*int64))
		if count != 1 {
			t.Errorf("path %s was requested %d times, expected exactly 1 (duplicate fetch detected!)", p, count)
		}
	}

	// 3. Assert all downloaded HTML files were saved in valid 1-level shard dirs
	htmlCount, err := countShardedHTMLFiles(cfg.StorageDir)
	if err != nil {
		t.Fatalf("failed walking storage dir: %v", err)
	}
	if htmlCount != 4 {
		t.Errorf("expected 4 saved HTML files in %s, found %d", cfg.StorageDir, htmlCount)
	}

	// 4. Assert final completion checkpoint was written
	cpPath := filepath.Join(cfg.CheckpointDir, state.CheckpointFileName)
	cp, err := state.Load(cpPath)
	if err != nil {
		t.Fatalf("failed to load final checkpoint: %v", err)
	}
	if cp.Stats.Completed != 4 {
		t.Errorf("checkpoint Completed = %d, want 4", cp.Stats.Completed)
	}
}

// TestController_MaxPages_SeedOnly tests that setting MaxPages = 1 crawls only the seed URL
// and stops, confirming that the seed URL counts toward MaxPages.
func TestController_MaxPages_SeedOnly(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_seedonly_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	requestedPages := make(map[string]int)
	var mu sync.Mutex

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requestedPages[r.URL.Path]++
		mu.Unlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `
			<html><body>
				<a href="/child1">Child 1</a>
				<a href="/child2">Child 2</a>
			</body></html>`)
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        3,
		MaxPages:           1, // Only allow 1 page (seed URL)
		MaxDepth:           5,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
		RespectRobots:      boolPtr(false), // Isolate page-cap assertion from /robots.txt pre-fetch
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = ctrl.Run(ctx)
	if err != nil {
		t.Fatalf("Controller run failed: %v", err)
	}

	stats := mgr.GetStats()
	if stats.TotalDiscovered != 1 {
		t.Errorf("TotalDiscovered = %d, expected 1 when MaxPages = 1", stats.TotalDiscovered)
	}
	if stats.Completed != 1 {
		t.Errorf("Completed = %d, expected 1", stats.Completed)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requestedPages) != 1 || requestedPages["/"] != 1 {
		t.Errorf("expected only root URL to be requested, got: %v", requestedPages)
	}
}

// TestController_MaxPages_Duplicates ensures duplicate links encountered across pages
// do NOT consume page capacity.
func TestController_MaxPages_Duplicates(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_duplicates_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprint(w, `
				<html><body>
					<a href="/page1">1</a>
					<a href="/page1/">1 trailing slash duplicate</a>
					<a href="/page1#anchor">1 fragment duplicate</a>
					<a href="/page2">2</a>
				</body></html>`)
		case "/page1":
			_, _ = fmt.Fprint(w, `
				<html><body>
					<a href="/page2">2 duplicate</a>
					<a href="/page2/">2 trailing duplicate</a>
					<a href="/page3">3</a>
				</body></html>`)
		default:
			_, _ = fmt.Fprint(w, `<html><body>Leaf</body></html>`)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           3,
		MaxDepth:           5,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err = ctrl.Run(ctx)
	if err != nil {
		t.Fatalf("Controller run failed: %v", err)
	}

	stats := mgr.GetStats()
	if stats.TotalDiscovered > 3 {
		t.Errorf("TotalDiscovered = %d exceeded MaxPages limit of 3 due to duplicates", stats.TotalDiscovered)
	}
}

// TestController_ActiveDownloadCancellation verifies that canceling the context while
// workers are actively downloading terminates cleanly, resets all worker monitor states to IDLE,
// ensures unfinished URLs are NOT marked completed, and creates a final shutdown checkpoint.
func TestController_ActiveDownloadCancellation(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_actcancel_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	fetchStarted := make(chan struct{})
	var once sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(fetchStarted)
		})
		<-r.Context().Done()
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html><body>Slow Response</body></html>")
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        4,
		MaxPages:           10,
		MaxDepth:           2,
		RequestTimeout:     5 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	runErrChan := make(chan error, 1)
	go func() {
		runErrChan <- ctrl.Run(ctx)
	}()

	select {
	case <-fetchStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for worker to begin download")
	}

	cancel()

	select {
	case err := <-runErrChan:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("controller failed to terminate within deadline after cancellation")
	}

	states := ctrl.GetWorkerStates()
	for _, w := range states {
		if w.State != WorkerStateIdle {
			t.Errorf("worker %d remained in state %s after cancellation", w.ID, w.State)
		}
	}

	stats := mgr.GetStats()
	if stats.Completed != 0 {
		t.Errorf("expected 0 completed pages on canceled download, got %d", stats.Completed)
	}

	// Verify final checkpoint was written on shutdown
	cpPath := filepath.Join(cfg.CheckpointDir, state.CheckpointFileName)
	cp, err := state.Load(cpPath)
	if err != nil {
		t.Fatalf("failed loading final shutdown checkpoint: %v", err)
	}
	if cp.Stats.Completed != 0 {
		t.Errorf("checkpoint completed = %d, want 0", cp.Stats.Completed)
	}
}

// TestController_PeriodicCheckpointing tests that a ticker automatically creates checkpoints.
func TestController_PeriodicCheckpointing(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_periodic_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond) // Slow enough to trigger periodic ticker
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/" {
			_, _ = fmt.Fprint(w, `<html><body><a href="/p1">1</a><a href="/p2">2</a></body></html>`)
		} else {
			_, _ = fmt.Fprint(w, `<html><body>Leaf</body></html>`)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           3,
		MaxDepth:           2,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 20 * time.Millisecond, // Fast interval to ensure periodic fires
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := ctrl.Run(ctx); err != nil {
		t.Fatalf("Controller run failed: %v", err)
	}

	cpPath := filepath.Join(cfg.CheckpointDir, state.CheckpointFileName)
	cp, err := state.Load(cpPath)
	if err != nil {
		t.Fatalf("failed loading periodic checkpoint: %v", err)
	}

	if cp.Sequence < 1 {
		t.Errorf("expected sequence >= 1, got %d", cp.Sequence)
	}
	if cp.Version != state.SchemaVersion {
		t.Errorf("version = %d, want %d", cp.Version, state.SchemaVersion)
	}
}

// TestWorker_MalformedHTMLNonFatal verifies that non-fatal parse errors on invalid HTML
// do not invalidate the successfully saved page.
func TestWorker_MalformedHTMLNonFatal(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_malformed_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><head><title>Broken<body><a href="/valid">Link</a><<<>>>bad tag`)
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        1,
		MaxPages:           2,
		MaxDepth:           1,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err = ctrl.Run(ctx)
	if err != nil {
		t.Fatalf("Controller run failed on malformed HTML: %v", err)
	}

	stats := mgr.GetStats()
	if stats.Completed < 1 {
		t.Errorf("expected at least 1 completed page despite malformed HTML, got %d", stats.Completed)
	}
}

// TestWorker_PageReplacement_PreservesExistingOnFailure tests that atomic page file replacement
// preserves the existing destination file if committing the new file fails.
func TestWorker_PageReplacement_PreservesExistingOnFailure(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_atomic_replace_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	targetFile := filepath.Join(tempDir, "existing_page.html")
	originalContent := "<html><body>Original Valid Content</body></html>"
	if err := os.WriteFile(targetFile, []byte(originalContent), 0644); err != nil {
		t.Fatalf("failed writing original file: %v", err)
	}

	// Case 1: Failed replacement when tmpPath does not exist
	nonExistentTmp := filepath.Join(tempDir, "does_not_exist.tmp")
	err = state.CommitFileWithBackup(nonExistentTmp, targetFile, "")
	if err == nil {
		t.Fatal("expected error when replacing with non-existent tmpPath, got nil")
	}

	// Verify original file survived intact with identical content
	data, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("failed reading targetFile after failed replacement: %v", err)
	}
	if string(data) != originalContent {
		t.Fatalf("original file altered on failure! Got %q, want %q", string(data), originalContent)
	}

	// Case 2: Successful replacement with valid tmpPath
	validTmp := filepath.Join(tempDir, "valid_new.tmp")
	newContent := "<html><body>New Updated Content</body></html>"
	if err := os.WriteFile(validTmp, []byte(newContent), 0644); err != nil {
		t.Fatalf("failed writing valid tmp: %v", err)
	}

	if err := state.CommitFileWithBackup(validTmp, targetFile, ""); err != nil {
		t.Fatalf("expected successful replacement, got: %v", err)
	}

	data, err = os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("failed reading targetFile after successful replacement: %v", err)
	}
	if string(data) != newContent {
		t.Fatalf("file content mismatch after replacement: got %q, want %q", string(data), newContent)
	}
}

// TestController_ShutdownResultDraining verifies that:
// 1. A successful worker result buffered in resultsChan immediately before cancellation
//    is drained and processed before the shutdown checkpoint.
// 2. The resulting URL is marked completed in the checkpoint.
// 3. An interrupted worker remains in_progress.
// 4. Newly discovered links are preserved in the checkpoint as pending.
func TestController_ShutdownResultDraining(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_drain_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	slowStarted := make(chan struct{})
	var slowOnce sync.Once
	fastDone := make(chan struct{})
	var fastOnce sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			// Seed page links to /fast and /slow
			_, _ = fmt.Fprint(w, `<html><body><a href="/fast">Fast</a><a href="/slow">Slow</a></body></html>`)
		case "/fast":
			// Fast page downloads quickly and saves to disk
			_, _ = fmt.Fprint(w, `<html><body><h1>Fast page</h1></body></html>`)
			fastOnce.Do(func() { close(fastDone) })
		case "/slow":
			// Slow page signals start and waits until interrupted by cancellation
			slowOnce.Do(func() { close(slowStarted) })
			<-r.Context().Done()
			_, _ = fmt.Fprint(w, `<html><body>Slow</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           10,
		MaxDepth:           3,
		RequestTimeout:     5 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	runErrChan := make(chan error, 1)
	go func() {
		runErrChan <- ctrl.Run(ctx)
	}()

	// Wait for /slow to start downloading
	select {
	case <-slowStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for /slow to start")
	}

	// Wait until /fast has completed its network download and final .html disk save (ignoring .tmp staging files)
	fastFileSaved := false
	for i := 0; i < 100; i++ {
		htmlCount, walkErr := countShardedHTMLFiles(cfg.StorageDir)
		if walkErr != nil {
			t.Fatalf("failed walking storage dir: %v", walkErr)
		}
		// StorageDir contains root (/) and /fast once /fast is atomically committed
		if htmlCount >= 2 {
			fastFileSaved = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !fastFileSaved {
		t.Fatal("timed out waiting for /fast to be saved to disk")
	}
	// Allow worker to finish ExtractLinks and push CrawlResult into buffered resultsChan before cancel()
	time.Sleep(25 * time.Millisecond)

	// Trigger cancellation while /fast result is buffered/processed and /slow is downloading
	cancel()

	select {
	case err := <-runErrChan:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled, got: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("controller failed to terminate cleanly on cancellation")
	}

	// Load shutdown checkpoint and verify statuses
	cpPath := filepath.Join(cfg.CheckpointDir, state.CheckpointFileName)
	cp, err := state.Load(cpPath)
	if err != nil {
		t.Fatalf("failed loading shutdown checkpoint: %v", err)
	}

	urlStatuses := make(map[string]urlmanager.URLStatus)
	for _, u := range cp.URLs {
		urlStatuses[u.Normalized] = u.Status
	}

	fastNorm, _ := urlmanager.NormalizeURL(ts.URL + "/fast")
	slowNorm, _ := urlmanager.NormalizeURL(ts.URL + "/slow")

	// 1. /fast must be marked completed in the checkpoint
	if status, ok := urlStatuses[fastNorm]; !ok || status != urlmanager.StatusCompleted {
		t.Errorf("expected /fast to be 'completed' in checkpoint, got %s (exists=%t)", status, ok)
	}

	// 2. /slow must remain in_progress (interrupted worker)
	if status, ok := urlStatuses[slowNorm]; !ok || status != urlmanager.StatusInProgress {
		t.Errorf("expected /slow to be 'in_progress' in checkpoint, got %s (exists=%t)", status, ok)
	}
}

// TestController_HandleCrawlResult_DrainPolicy verifies that draining a successful CrawlResult:
// 1. Marks the URL completed with metadata.
// 2. Records discovered child links as 'pending' in URLManager.
// 3. Does not dispatch jobs to pendingJobs slice when allowNewPending is false.
// 4. Preserves in_progress status on interrupted errors.
func TestController_HandleCrawlResult_DrainPolicy(t *testing.T) {
	mgr := urlmanager.NewManager()
	ctrl, err := NewController(Config{
		StartURL: "https://example.com/",
		MaxPages: 10,
		MaxDepth: 3,
	}, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	// Schedule parent and interrupted URLs
	_, parentNorm, _ := mgr.TrySchedule("https://example.com/parent", 1)
	_ = mgr.MarkInProgress(parentNorm)
	_, interruptedNorm, _ := mgr.TrySchedule("https://example.com/interrupted", 1)
	_ = mgr.MarkInProgress(interruptedNorm)

	frontier := NewHostFrontier(0, false, 1)

	// 1. Process successful result in shutdown/drain mode (allowNewPending = false)
	successRes := CrawlResult{
		URL:             parentNorm,
		Depth:           1,
		StatusCode:      200,
		Size:            2048,
		Duration:        100 * time.Millisecond,
		SavedPath:       "data/pages/parent.html",
		DiscoveredLinks: []string{"https://example.com/child_from_drain"},
		Error:           nil,
	}
	ctrl.handleCrawlResult(successRes, frontier, false)

	// Parent must be completed with metadata
	item, ok := mgr.GetStatus(parentNorm)
	if !ok || item.Status != urlmanager.StatusCompleted {
		t.Errorf("expected parent to be completed, got %v", item)
	}
	if item.Size != 2048 || item.SavedPath != "data/pages/parent.html" {
		t.Errorf("parent metadata mismatch: %+v", item)
	}

	// Child must be scheduled as pending in URLManager
	childNorm, _ := urlmanager.NormalizeURL("https://example.com/child_from_drain")
	childItem, ok := mgr.GetStatus(childNorm)
	if !ok || childItem.Status != urlmanager.StatusPending {
		t.Errorf("expected child to be pending in URLManager, got %v", childItem)
	}

	// But HostFrontier must NOT have been enqueued into (no new jobs during shutdown)
	if frontier.Len() != 0 {
		t.Errorf("expected frontier to be empty when allowNewPending is false, got %d", frontier.Len())
	}

	// 2. Process interrupted result
	interruptedRes := CrawlResult{
		URL:   interruptedNorm,
		Depth: 1,
		Error: context.Canceled,
	}
	ctrl.handleCrawlResult(interruptedRes, frontier, false)

	// Interrupted URL must remain in_progress
	itemInterrupted, ok := mgr.GetStatus(interruptedNorm)
	if !ok || itemInterrupted.Status != urlmanager.StatusInProgress {
		t.Errorf("expected interrupted URL to remain in_progress, got %v", itemInterrupted)
	}
}


// TestController_Pause_ActiveDownloads verifies Test A:
// Requesting pause while workers are active allows in-flight jobs to finish,
// but prevents any further jobs from being dispatched.
func TestController_Pause_ActiveDownloads(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_pause_active_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	slowStarted := make(chan struct{})
	var slowOnce sync.Once
	childRequested := int64(0)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprint(w, `<html><body><a href="/slow">Slow</a></body></html>`)
		case "/slow":
			slowOnce.Do(func() { close(slowStarted) })
			time.Sleep(30 * time.Millisecond)
			_, _ = fmt.Fprint(w, `<html><body><a href="/child">Child</a></body></html>`)
		case "/child":
			atomic.AddInt64(&childRequested, 1)
			_, _ = fmt.Fprint(w, `<html><body>Child page</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           10,
		MaxDepth:           3,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	// Wait until /slow download begins
	select {
	case <-slowStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /slow to start")
	}

	// Request pause while /slow is in-flight
	if err := ctrl.Pause(); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}

	if !ctrl.IsPaused() {
		t.Error("expected ctrl.IsPaused() to be true")
	}

	// Wait deterministically for /slow to finish and report its result
	slowNorm, _ := urlmanager.NormalizeURL(ts.URL + "/slow")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if item, ok := mgr.GetStatus(slowNorm); ok && item.Status == urlmanager.StatusCompleted {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Verify /slow was allowed to finish successfully
	itemSlow, ok := mgr.GetStatus(slowNorm)
	if !ok || itemSlow.Status != urlmanager.StatusCompleted {
		t.Errorf("expected /slow to be completed, got status=%v (ok=%t)", itemSlow, ok)
	}

	// Verify /child was NOT dispatched while paused
	if count := atomic.LoadInt64(&childRequested); count != 0 {
		t.Errorf("expected 0 requests to /child while paused, got %d", count)
	}

	// Verify /child was registered as pending in URLManager
	childNorm, _ := urlmanager.NormalizeURL(ts.URL + "/child")
	itemChild, ok := mgr.GetStatus(childNorm)
	if !ok || itemChild.Status != urlmanager.StatusPending {
		t.Errorf("expected /child to be pending in URLManager, got status=%v (ok=%t)", itemChild, ok)
	}

	// Clean stop
	_ = ctrl.Stop()
	<-runDone
}

// TestController_ResultsArrivingWhilePaused verifies Test B:
// Results from active workers arriving while paused are properly processed,
// updating statistics, and newly discovered links remain pending in queue.
func TestController_ResultsArrivingWhilePaused(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_pause_results_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	downloadStarted := make(chan struct{})
	var once sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/inflight" {
			once.Do(func() { close(downloadStarted) })
			time.Sleep(30 * time.Millisecond)
			_, _ = fmt.Fprint(w, `<html><body><a href="/discovered">New Link</a></body></html>`)
		} else {
			_, _ = fmt.Fprint(w, `<html><body><a href="/inflight">Start</a></body></html>`)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           10,
		MaxDepth:           3,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	select {
	case <-downloadStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /inflight to start")
	}

	// Pause while /inflight is active
	_ = ctrl.Pause()

	// Wait deterministically for /inflight to complete
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.GetStats().InProgress == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Verify stats: 1 in-flight finished and completed, 1 discovered pending
	stats := ctrl.GetStats()
	if stats.InProgress != 0 {
		t.Errorf("expected 0 in_progress after in-flight finished, got %d", stats.InProgress)
	}
	if stats.Pending < 1 {
		t.Errorf("expected at least 1 pending URL, got %d", stats.Pending)
	}

	_ = ctrl.Stop()
	<-runDone
}

// TestController_Resume verifies Test C:
// Resuming a paused crawler dispatches pending URLs and completes the crawl graph.
func TestController_Resume(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_resume_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	p1Done := make(chan struct{})
	var once sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a></body></html>`)
		case "/p1":
			once.Do(func() { close(p1Done) })
			time.Sleep(50 * time.Millisecond)
			_, _ = fmt.Fprint(w, `<html><body><a href="/p2">P2</a></body></html>`)
		case "/p2":
			_, _ = fmt.Fprint(w, `<html><body><a href="/p3">P3</a></body></html>`)
		case "/p3":
			_, _ = fmt.Fprint(w, `<html><body>Done</body></html>`)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           5,
		MaxDepth:           4,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	select {
	case <-p1Done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /p1")
	}

	// Pause
	if err := ctrl.Pause(); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	if !ctrl.IsPaused() {
		t.Fatal("expected controller to be paused")
	}

	// Resume
	if err := ctrl.Resume(); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	if ctrl.IsPaused() {
		t.Fatal("expected controller to no longer be paused")
	}

	// Crawl should now run to completion naturally
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run finished with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("crawl did not complete after resume")
	}

	stats := ctrl.GetStats()
	if stats.Completed != 4 {
		t.Errorf("expected 4 completed pages (/, /p1, /p2, /p3), got %d", stats.Completed)
	}
	if stats.Pending != 0 {
		t.Errorf("expected 0 pending pages after completion, got %d", stats.Pending)
	}
}

// TestController_DoublePause verifies Test D:
// Calling Pause repeatedly is idempotent and does not deadlock.
func TestController_DoublePause(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_double_pause_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		time.Sleep(100 * time.Millisecond)
		_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a></body></html>`)
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           5,
		MaxDepth:           2,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	time.Sleep(30 * time.Millisecond)

	// First pause
	if err := ctrl.Pause(); err != nil {
		t.Errorf("first Pause error: %v", err)
	}
	// Second pause (idempotent)
	if err := ctrl.Pause(); err != nil {
		t.Errorf("second Pause error: %v", err)
	}

	if !ctrl.IsPaused() {
		t.Error("expected controller to be paused")
	}

	_ = ctrl.Stop()
	<-runDone
}

// TestController_DoubleResume verifies Test E:
// Calling Resume repeatedly is idempotent and does not break normal operation.
func TestController_DoubleResume(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_double_resume_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<html><body>Hello</body></html>`)
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           1,
		MaxDepth:           1,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	// Resume while already running (idempotent no-op)
	if err := ctrl.Resume(); err != nil {
		t.Errorf("Resume while running error: %v", err)
	}
	if err := ctrl.Resume(); err != nil {
		t.Errorf("Second Resume while running error: %v", err)
	}

	select {
	case err := <-runDone:
		if err != nil {
			t.Errorf("Run error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("crawl timed out")
	}
}

// TestController_StopWhilePaused verifies Test F:
// Stopping a paused crawler executes full graceful shutdown, drains results, and creates final checkpoint.
func TestController_StopWhilePaused(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_stop_paused_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	p1Started := make(chan struct{})
	var once sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/p1" {
			once.Do(func() { close(p1Started) })
			time.Sleep(100 * time.Millisecond)
			_, _ = fmt.Fprint(w, `<html><body><a href="/child">Child</a></body></html>`)
		} else {
			_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a></body></html>`)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           5,
		MaxDepth:           3,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	select {
	case <-p1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /p1")
	}

	// Pause while /p1 is downloading
	_ = ctrl.Pause()
	if !ctrl.IsPaused() {
		t.Fatal("expected controller to be paused")
	}

	// Now stop while paused
	if err := ctrl.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	select {
	case err := <-runDone:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected context.Canceled, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("controller did not terminate cleanly on Stop")
	}

	if !ctrl.IsStopped() {
		t.Error("expected ctrl.IsStopped() to be true")
	}

	// Verify final checkpoint was written
	cpPath := filepath.Join(cfg.CheckpointDir, state.CheckpointFileName)
	cp, err := state.Load(cpPath)
	if err != nil {
		t.Fatalf("failed loading shutdown checkpoint: %v", err)
	}

	// /p1 was interrupted mid-flight by Stop() cancellation and must remain in_progress in the shutdown checkpoint
	p1Norm, _ := urlmanager.NormalizeURL(ts.URL + "/p1")
	foundP1 := false
	for _, u := range cp.URLs {
		if u.Normalized == p1Norm {
			foundP1 = true
			if u.Status != urlmanager.StatusInProgress {
				t.Errorf("expected /p1 to be in_progress in shutdown checkpoint, got %s", u.Status)
			}
		}
	}
	if !foundP1 {
		t.Errorf("/p1 not found in checkpoint URLs: %+v", cp.URLs)
	}
}

// TestController_CheckpointWhilePaused verifies Test G:
// Checkpoint captures updated statistics and URL statuses after in-flight workers finish while paused.
func TestController_CheckpointWhilePaused(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_checkpoint_paused_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	fetchStarted := make(chan struct{})
	var once sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/p1" {
			once.Do(func() { close(fetchStarted) })
			time.Sleep(30 * time.Millisecond)
			_, _ = fmt.Fprint(w, `<html><body>Done P1</body></html>`)
		} else {
			_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a></body></html>`)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           5,
		MaxDepth:           2,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	select {
	case <-fetchStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /p1")
	}

	_ = ctrl.Pause()

	// Wait deterministically for /p1 to complete while paused
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.GetStats().InProgress == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Trigger manual checkpoint while paused
	cp, err := ctrl.CreateCheckpoint()
	if err != nil {
		t.Fatalf("CreateCheckpoint while paused failed: %v", err)
	}

	if cp.Stats.Completed != 2 { // root and /p1
		t.Errorf("expected 2 completed in checkpoint while paused, got %d", cp.Stats.Completed)
	}
	if cp.Stats.InProgress != 0 {
		t.Errorf("expected 0 in_progress in checkpoint while paused, got %d", cp.Stats.InProgress)
	}

	_ = ctrl.Stop()
	<-runDone
}

// TestController_ControlRequestsAfterShutdown verifies Test H:
// Calling Pause, Resume, or Stop after the controller has terminated does not hang or deadlock.
func TestController_ControlRequestsAfterShutdown(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_after_shutdown_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<html><body>Hello</body></html>`)
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        1,
		MaxPages:           1,
		MaxDepth:           1,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := ctrl.Run(ctx); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	if !ctrl.IsStopped() {
		t.Fatal("expected controller to be stopped after Run returns")
	}

	// All of these calls must return immediately without blocking
	done := make(chan struct{})
	go func() {
		_ = ctrl.Pause()
		_ = ctrl.Resume()
		_ = ctrl.Stop()
		close(done)
	}()

	select {
	case <-done:
		// Succeeded immediately
	case <-time.After(1 * time.Second):
		t.Fatal("control calls hung after controller stopped")
	}
}

// TestController_ConcurrentRunRejected verifies that Run() can execute at most once per Controller instance,
// rejecting concurrent and subsequent calls with ErrAlreadyStarted.
func TestController_ConcurrentRunRejected(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_concurrent_run_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	fetchStarted := make(chan struct{})
	var once sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(fetchStarted) })
		<-r.Context().Done()
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, `<html><body>Hello</body></html>`)
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        2,
		MaxPages:           5,
		MaxDepth:           2,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	const numAttempts = 5
	errs := make(chan error, numAttempts)
	var wg sync.WaitGroup

	for i := 0; i < numAttempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- ctrl.Run(ctx)
		}()
	}

	// Wait until the single running controller begins fetching
	select {
	case <-fetchStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for running controller to begin fetch")
	}

	// Stop the running instance
	_ = ctrl.Stop()
	wg.Wait()
	close(errs)

	runningCount := 0
	rejectedCount := 0

	for err := range errs {
		if errors.Is(err, ErrAlreadyStarted) {
			rejectedCount++
		} else if err == nil || errors.Is(err, context.Canceled) {
			runningCount++
		} else {
			t.Errorf("unexpected error from Run: %v", err)
		}
	}

	if runningCount != 1 {
		t.Errorf("expected exactly 1 execution of Run() to start, got %d", runningCount)
	}
	if rejectedCount != numAttempts-1 {
		t.Errorf("expected %d calls to be rejected with ErrAlreadyStarted, got %d", numAttempts-1, rejectedCount)
	}

	// Verify sequential Run() call after termination is also rejected
	if err := ctrl.Run(ctx); !errors.Is(err, ErrAlreadyStarted) {
		t.Errorf("expected sequential Run() to return ErrAlreadyStarted, got: %v", err)
	}
}

// TestController_PausedWithPendingWorkAndZeroInFlight verifies Section 5 pause semantics:
// When paused with Pending URLs > 0 and InProgress == 0, the controller:
// 1. Remains alive without natural termination.
// 2. Does not busy-loop.
// 3. Preserves pending jobs.
// 4. Dispatches pending jobs on Resume and cleanly terminates on Stop.
func TestController_PausedWithPendingWorkAndZeroInFlight(t *testing.T) {
	t.Run("Resume completes remaining work", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "crawlsync_paused_pending_resume_*")
		if err != nil {
			t.Fatalf("failed to create temp dir: %v", err)
		}
		defer os.RemoveAll(tempDir)

		p1Started := make(chan struct{})
		p1Release := make(chan struct{})
		var p1Once sync.Once

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			switch r.URL.Path {
			case "/":
				// Root discovers /p1 only
				_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a></body></html>`)
			case "/p1":
				p1Once.Do(func() { close(p1Started) })
				<-p1Release // Hold until paused
				// /p1 discovers /p2 while finishing under pause
				_, _ = fmt.Fprint(w, `<html><body><a href="/p2">P2</a></body></html>`)
			case "/p2":
				_, _ = fmt.Fprint(w, `<html><body>Page 2</body></html>`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:           ts.URL + "/",
			WorkerCount:        1, // Single worker ensures sequential dispatch
			MaxPages:           5,
			MaxDepth:           2,
			RequestTimeout:     5 * time.Second,
			StorageDir:         filepath.Join(tempDir, "pages"),
			CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
			CheckpointInterval: 0,
			SameDomainOnly:     true,
			AllowLocal:         true,
		}

		ctrl, err := NewController(cfg, nil)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		runDone := make(chan error, 1)
		go func() {
			runDone <- ctrl.Run(ctx)
		}()

		// Wait until /p1 is being fetched
		select {
		case <-p1Started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for /p1 to start")
		}

		// Pause while /p1 is downloading
		if err := ctrl.Pause(); err != nil {
			t.Fatalf("Pause failed: %v", err)
		}
		if !ctrl.IsPaused() {
			t.Fatal("expected controller to be paused")
		}

		// Release /p1 to finish downloading while paused
		close(p1Release)

		// Wait until in_progress drops to 0 (worker finished /p1 and reported result)
		deadline := time.Now().Add(3 * time.Second)
		for {
			stats := ctrl.GetStats()
			if stats.InProgress == 0 && stats.Completed == 2 { // root and /p1 completed
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for /p1 to finish; stats: %+v", ctrl.GetStats())
			}
			time.Sleep(10 * time.Millisecond)
		}

		// State verification: Paused, InProgress == 0, Pending == 1 (/p2)
		stats := ctrl.GetStats()
		if !ctrl.IsPaused() {
			t.Errorf("expected controller to be paused")
		}
		if stats.InProgress != 0 {
			t.Errorf("expected InProgress == 0, got %d", stats.InProgress)
		}
		if stats.Pending != 1 {
			t.Errorf("expected Pending == 1, got %d", stats.Pending)
		}

		// Verify controller remains alive and does NOT terminate naturally
		select {
		case err := <-runDone:
			t.Fatalf("controller terminated prematurely while paused with pending work: %v", err)
		case <-time.After(150 * time.Millisecond):
			// Expected: controller remains alive, blocked waiting on select, no busy loop
		}

		// Verify pending jobs remain intact in URL manager
		statsAfterWait := ctrl.GetStats()
		if statsAfterWait.Pending != 1 || statsAfterWait.Completed != 2 {
			t.Errorf("state corrupted while waiting: %+v", statsAfterWait)
		}

		// Resume: dispatches /p2 and crawl completes naturally
		if err := ctrl.Resume(); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}

		select {
		case err := <-runDone:
			if err != nil {
				t.Errorf("controller returned error after resume: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for crawl to complete after resume")
		}

		finalStats := ctrl.GetStats()
		if finalStats.Completed != 3 { // root, /p1, /p2
			t.Errorf("expected 3 completed pages, got %d", finalStats.Completed)
		}
		if finalStats.Pending != 0 || finalStats.InProgress != 0 {
			t.Errorf("expected 0 pending and 0 in_progress at end, got pending=%d, in_progress=%d",
				finalStats.Pending, finalStats.InProgress)
		}
	})

	t.Run("Stop terminates cleanly and preserves pending in checkpoint", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "crawlsync_paused_pending_stop_*")
		if err != nil {
			t.Fatalf("failed to create temp dir: %v", err)
		}
		defer os.RemoveAll(tempDir)

		p1Started := make(chan struct{})
		p1Release := make(chan struct{})
		var p1Once sync.Once

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			switch r.URL.Path {
			case "/":
				_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a></body></html>`)
			case "/p1":
				p1Once.Do(func() { close(p1Started) })
				<-p1Release
				_, _ = fmt.Fprint(w, `<html><body><a href="/p2">P2</a></body></html>`)
			case "/p2":
				_, _ = fmt.Fprint(w, `<html><body>Page 2</body></html>`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:           ts.URL + "/",
			WorkerCount:        1,
			MaxPages:           5,
			MaxDepth:           2,
			RequestTimeout:     5 * time.Second,
			StorageDir:         filepath.Join(tempDir, "pages"),
			CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
			CheckpointInterval: 0,
			SameDomainOnly:     true,
			AllowLocal:         true,
		}

		ctrl, err := NewController(cfg, nil)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		runDone := make(chan error, 1)
		go func() {
			runDone <- ctrl.Run(ctx)
		}()

		select {
		case <-p1Started:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for /p1")
		}

		_ = ctrl.Pause()
		close(p1Release)

		// Wait for /p1 to finish: InProgress == 0, Pending == 1 (/p2)
		deadline := time.Now().Add(3 * time.Second)
		for {
			stats := ctrl.GetStats()
			if stats.InProgress == 0 && stats.Completed == 2 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for /p1 to finish; stats: %+v", ctrl.GetStats())
			}
			time.Sleep(10 * time.Millisecond)
		}

		// Stop from this state
		if err := ctrl.Stop(); err != nil {
			t.Fatalf("Stop failed: %v", err)
		}

		select {
		case err := <-runDone:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("expected context.Canceled on Stop, got: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("controller did not stop cleanly")
		}

		// Verify shutdown checkpoint preserved /p2 as pending
		cpPath := filepath.Join(cfg.CheckpointDir, state.CheckpointFileName)
		cp, err := state.Load(cpPath)
		if err != nil {
			t.Fatalf("failed loading checkpoint: %v", err)
		}
		if cp.Stats.Pending < 1 {
			t.Errorf("expected pending >= 1 in shutdown checkpoint, got %d", cp.Stats.Pending)
		}
		if cp.Stats.Completed != 2 {
			t.Errorf("expected 2 completed in shutdown checkpoint, got %d", cp.Stats.Completed)
		}
	})
}

// TestController_ConcurrentControlRequests verifies thread-safety, race freedom, and
// absence of deadlocks under chaotic concurrent Pause, Resume, and inspection calls.
func TestController_ConcurrentControlRequests(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_concurrent_ctrl_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		time.Sleep(5 * time.Millisecond)
		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprint(w, `<html><body><a href="/p1">1</a><a href="/p2">2</a><a href="/p3">3</a></body></html>`)
		default:
			_, _ = fmt.Fprint(w, `<html><body>Page</body></html>`)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        3,
		MaxPages:           10,
		MaxDepth:           2,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	const numGoroutines = 8
	const opsPerGoroutine = 12
	var wg sync.WaitGroup

	for g := 0; g < numGoroutines; g++ {
		wg.Add(1)
		goroutineID := g
		go func() {
			defer wg.Done()
			for i := 0; i < opsPerGoroutine; i++ {
				switch (goroutineID + i) % 4 {
				case 0:
					_ = ctrl.Pause()
				case 1:
					_ = ctrl.Resume()
				case 2:
					_ = ctrl.State()
					_ = ctrl.IsPaused()
					_ = ctrl.IsRunning()
				case 3:
					_ = ctrl.GetStats()
					_ = ctrl.GetWorkerStates()
				}
				time.Sleep(2 * time.Millisecond)
			}
		}()
	}

	wg.Wait()

	// Ensure crawler is resumed so it can conclude or stop cleanly
	_ = ctrl.Resume()

	select {
	case err := <-runDone:
		if err != nil {
			t.Errorf("crawl finished with error: %v", err)
		}
	case <-time.After(3 * time.Second):
		_ = ctrl.Stop()
		<-runDone
	}

	// Verify consistent state
	st := ctrl.State()
	if st != StateStopped {
		t.Errorf("expected controller to be stopped, got: %s", st)
	}

	// Verify no URL was duplicate-scheduled in URL manager
	urls := ctrl.GetURLManager().Snapshot().URLs
	seen := make(map[string]bool)
	for _, u := range urls {
		if seen[u.Normalized] {
			t.Errorf("duplicate URL found in URL manager: %s", u.Normalized)
		}
		seen[u.Normalized] = true
	}
}

// TestController_PeriodicCheckpointWhilePaused verifies that periodic checkpointing
// continues operating while the controller is paused:
// 1. Controller remains paused.
// 2. Ticker continues firing and sequence advances.
// 3. Worker results that finish while paused are reflected in snapshots.
// 4. Pending URLs remain pending.
func TestController_PeriodicCheckpointWhilePaused(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "crawlsync_periodic_paused_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	p1Started := make(chan struct{})
	var p1Once sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			// Seed page links to /p1 only
			_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a></body></html>`)
		case "/p1":
			p1Once.Do(func() { close(p1Started) })
			// Brief delay to ensure pause takes effect while /p1 is downloading
			time.Sleep(30 * time.Millisecond)
			// /p1 discovers /p2 while finishing under pause
			_, _ = fmt.Fprint(w, `<html><body><a href="/p2">P2</a></body></html>`)
		case "/p2":
			_, _ = fmt.Fprint(w, `<html><body>Page 2</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        1,
		MaxPages:           10,
		MaxDepth:           2,
		RequestTimeout:     2 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 25 * time.Millisecond, // Fast periodic ticker
		SameDomainOnly:     true,
		AllowLocal:         true,
	}

	ctrl, err := NewController(cfg, nil)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	// Wait until /p1 fetch starts
	select {
	case <-p1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for /p1 to start")
	}

	// Pause immediately while /p1 is downloading
	if err := ctrl.Pause(); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}

	if !ctrl.IsPaused() {
		t.Fatal("expected controller to be paused")
	}

	// Wait until periodic ticker fires and advances checkpoint sequence while paused
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ctrl.CheckpointManager().SaveCount() >= 2 && ctrl.GetStats().Completed >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if ctrl.CheckpointManager().SaveCount() < 2 {
		t.Fatalf("failed to observe periodic checkpoint saveCount >= 2 while paused; got %d",
			ctrl.CheckpointManager().SaveCount())
	}

	// Verifications while still paused:
	// 1. Controller remained paused throughout
	if !ctrl.IsPaused() {
		t.Errorf("expected controller to remain paused")
	}

	// 2. Stop controller cleanly
	_ = ctrl.Stop()
	<-runDone

	// 3. Inspect final saved checkpoint from disk
	cpPath := filepath.Join(cfg.CheckpointDir, state.CheckpointFileName)
	cp, err := state.Load(cpPath)
	if err != nil {
		t.Fatalf("failed loading checkpoint from disk: %v", err)
	}

	// 4. Verify sequence advanced
	if cp.Sequence < 2 {
		t.Errorf("expected sequence >= 2, got %d", cp.Sequence)
	}

	// 5. Worker result for /p1 was processed and reflected in checkpoint
	if cp.Stats.Completed != 2 { // root and /p1
		t.Errorf("expected 2 completed in periodic checkpoint, got %d", cp.Stats.Completed)
	}

	// 6. /p2 remains pending
	if cp.Stats.Pending < 1 {
		t.Errorf("expected at least 1 pending URL in checkpoint, got %d", cp.Stats.Pending)
	}
}

func TestController_MaxDepthModes(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/":
			fmt.Fprint(w, `<a href="/d1">d1</a>`)
		case "/d1":
			fmt.Fprint(w, `<a href="/d2">d2</a>`)
		case "/d2":
			fmt.Fprint(w, `<a href="/d3">d3</a>`)
		case "/d3":
			fmt.Fprint(w, `<p>leaf</p>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tests := []struct {
		name           string
		maxDepth       int
		wantDiscovered int
		wantCompleted  int
	}{
		{name: "SeedOnly_Zero", maxDepth: 0, wantDiscovered: 1, wantCompleted: 1},
		{name: "Unlimited_MinusOne", maxDepth: -1, wantDiscovered: 4, wantCompleted: 4},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir, err := os.MkdirTemp("", "crawlsync_maxdepth_*")
			if err != nil {
				t.Fatalf("failed to create temp dir: %v", err)
			}
			defer os.RemoveAll(tempDir)

			cfg := Config{
				StartURL:           ts.URL + "/",
				WorkerCount:        2,
				MaxPages:           10,
				MaxDepth:           tc.maxDepth,
				RequestTimeout:     2 * time.Second,
				StorageDir:         filepath.Join(tempDir, "pages"),
				CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
				CheckpointInterval: 0,
				SameDomainOnly:     true,
				AllowLocal:         true,
			}

			ctrl, err := NewController(cfg, nil)
			if err != nil {
				t.Fatalf("NewController failed: %v", err)
			}
			if err := ctrl.Run(context.Background()); err != nil {
				t.Fatalf("ctrl.Run failed: %v", err)
			}

			stats := ctrl.GetStats()
			if stats.TotalDiscovered != tc.wantDiscovered || stats.Completed != tc.wantCompleted {
				t.Errorf("maxDepth=%d: got discovered=%d completed=%d, want discovered=%d completed=%d",
					tc.maxDepth, stats.TotalDiscovered, stats.Completed, tc.wantDiscovered, tc.wantCompleted)
			}
		})
	}
}

func TestController_RobotsCompliance(t *testing.T) {
	t.Run("DefaultBlocked", func(t *testing.T) {
		tempDir := t.TempDir()

		var robotsHits atomic.Int64
		var blockedHits atomic.Int64
		var allowedHits atomic.Int64

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/robots.txt":
				robotsHits.Add(1)
				w.Header().Set("Content-Type", "text/plain")
				_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /blocked.html\nCrawl-delay: 2\n")
			case "/":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = fmt.Fprint(w, `<html><body><a href="/allowed.html">Allowed</a><a href="/blocked.html">Blocked</a></body></html>`)
			case "/allowed.html":
				allowedHits.Add(1)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = fmt.Fprint(w, `<html><body>Allowed</body></html>`)
			case "/blocked.html":
				blockedHits.Add(1)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = fmt.Fprint(w, `<html><body>Blocked</body></html>`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:       ts.URL + "/",
			WorkerCount:    2,
			MaxPages:       10,
			MaxDepth:       2,
			RequestTimeout: 2 * time.Second,
			StorageDir:     filepath.Join(tempDir, "pages"),
			CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
			SameDomainOnly: true,
			AllowLocal:     true,
			// RespectRobots intentionally left nil to verify default true
		}

		if !cfg.EffectiveRespectRobots() {
			t.Fatal("expected EffectiveRespectRobots() to default to true when nil")
		}

		mgr := urlmanager.NewManager()
		ctrl, err := NewController(cfg, mgr)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := ctrl.Run(ctx); err != nil {
			t.Fatalf("ctrl.Run failed: %v", err)
		}

		stats := mgr.GetStats()
		if stats.TotalDiscovered != 3 || stats.Completed != 2 || stats.Failed != 1 || stats.RobotsBlocked != 1 {
			t.Errorf("unexpected stats: %+v (want TotalDiscovered=3, Completed=2, Failed=1, RobotsBlocked=1)", stats)
		}
		if got := blockedHits.Load(); got != 0 {
			t.Errorf("expected 0 origin requests to /blocked.html, got %d", got)
		}
		if got := allowedHits.Load(); got != 1 {
			t.Errorf("expected 1 origin request to /allowed.html, got %d", got)
		}
		if got := robotsHits.Load(); got != 1 {
			t.Errorf("expected singleflight-coalesced 1 request to /robots.txt, got %d", got)
		}

		blockedNorm, _ := urlmanager.NormalizeURL(ts.URL + "/blocked.html")
		item, ok := mgr.GetStatus(blockedNorm)
		if !ok {
			t.Fatalf("expected /blocked.html in URLManager")
		}
		if item.Status != urlmanager.StatusFailed {
			t.Errorf("blocked URL status = %s, want %s", item.Status, urlmanager.StatusFailed)
		}
		if item.StatusCode != 0 {
			t.Errorf("blocked URL status_code = %d, want 0", item.StatusCode)
		}
		if !strings.HasPrefix(item.ErrorMessage, urlmanager.RobotsBlockedErrorPrefix) {
			t.Errorf("blocked URL error = %q, want prefix %q", item.ErrorMessage, urlmanager.RobotsBlockedErrorPrefix)
		}

		htmlCount, err := countShardedHTMLFiles(cfg.StorageDir)
		if err != nil {
			t.Fatalf("failed walking storage dir: %v", err)
		}
		if htmlCount != 2 {
			t.Errorf("expected 2 saved files (/ and /allowed.html), got %d", htmlCount)
		}

		cp, err := state.Load(filepath.Join(cfg.CheckpointDir, state.CheckpointFileName))
		if err != nil {
			t.Fatalf("failed loading checkpoint: %v", err)
		}
		if cp.Config.RespectRobots == nil || !*cp.Config.RespectRobots {
			t.Errorf("checkpoint Config.RespectRobots = %v, want *true", cp.Config.RespectRobots)
		}
		if cp.Stats.RobotsBlocked != 1 || cp.Stats.Failed != 1 {
			t.Errorf("checkpoint stats mismatch: %+v", cp.Stats)
		}
	})

	t.Run("ExplicitOptOut", func(t *testing.T) {
		tempDir := t.TempDir()

		var robotsHits atomic.Int64
		var blockedHits atomic.Int64

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/robots.txt":
				robotsHits.Add(1)
				w.Header().Set("Content-Type", "text/plain")
				_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /blocked.html\n")
			case "/":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = fmt.Fprint(w, `<html><body><a href="/blocked.html">Blocked</a></body></html>`)
			case "/blocked.html":
				blockedHits.Add(1)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = fmt.Fprint(w, `<html><body>Fetched via opt-out</body></html>`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:       ts.URL + "/",
			WorkerCount:    2,
			MaxPages:       10,
			MaxDepth:       2,
			RequestTimeout: 2 * time.Second,
			StorageDir:     filepath.Join(tempDir, "pages"),
			CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
			SameDomainOnly: true,
			AllowLocal:     true,
			RespectRobots:  boolPtr(false),
		}

		if cfg.EffectiveRespectRobots() {
			t.Fatal("expected EffectiveRespectRobots() to be false when RespectRobots=&false")
		}

		mgr := urlmanager.NewManager()
		ctrl, err := NewController(cfg, mgr)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := ctrl.Run(ctx); err != nil {
			t.Fatalf("ctrl.Run failed: %v", err)
		}

		stats := mgr.GetStats()
		if stats.Completed != 2 || stats.Failed != 0 || stats.RobotsBlocked != 0 {
			t.Errorf("unexpected stats: %+v (want Completed=2, Failed=0, RobotsBlocked=0)", stats)
		}
		if got := robotsHits.Load(); got != 0 {
			t.Errorf("expected 0 /robots.txt requests on opt-out, got %d", got)
		}
		if got := blockedHits.Load(); got != 1 {
			t.Errorf("expected 1 request to /blocked.html on opt-out, got %d", got)
		}

		cp, err := state.Load(filepath.Join(cfg.CheckpointDir, state.CheckpointFileName))
		if err != nil {
			t.Fatalf("failed loading checkpoint: %v", err)
		}
		if cp.Config.RespectRobots == nil || *cp.Config.RespectRobots {
			t.Errorf("checkpoint Config.RespectRobots = %v, want *false", cp.Config.RespectRobots)
		}
	})

	t.Run("FiveXXFailClosed", func(t *testing.T) {
		tempDir := t.TempDir()

		var rootHits atomic.Int64

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/robots.txt":
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = fmt.Fprint(w, "upstream unavailable")
			case "/":
				rootHits.Add(1)
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = fmt.Fprint(w, `<html><body>Home</body></html>`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:       ts.URL + "/",
			WorkerCount:    2,
			MaxPages:       10,
			MaxDepth:       2,
			RequestTimeout: 2 * time.Second,
			StorageDir:     filepath.Join(tempDir, "pages"),
			CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
			SameDomainOnly: true,
			AllowLocal:     true,
		}

		mgr := urlmanager.NewManager()
		ctrl, err := NewController(cfg, mgr)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := ctrl.Run(ctx); err != nil {
			t.Fatalf("ctrl.Run failed: %v", err)
		}

		stats := mgr.GetStats()
		if stats.Completed != 0 || stats.Failed != 1 || stats.RobotsBlocked != 1 {
			t.Errorf("unexpected stats on 503 robots.txt: %+v (want Completed=0, Failed=1, RobotsBlocked=1)", stats)
		}
		if got := rootHits.Load(); got != 0 {
			t.Errorf("expected 0 requests to / when robots.txt returned 503, got %d", got)
		}
	})

	t.Run("CrawlDelayPropagation", func(t *testing.T) {
		cases := []struct {
			name      string
			directive string
			wantDelay time.Duration
		}{
			{
				name:      "CappedAt30s",
				directive: "Crawl-delay: 120",
				wantDelay: 30 * time.Second,
			},
			{
				name:      "Fractional500ms",
				directive: "Crawl-delay: 0.5",
				wantDelay: 500 * time.Millisecond,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var blockedHits atomic.Int64
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/robots.txt":
						w.Header().Set("Content-Type", "text/plain")
						_, _ = fmt.Fprintf(w, "User-agent: *\nDisallow: /blocked\n%s\n", tc.directive)
					case "/":
						w.Header().Set("Content-Type", "text/html; charset=utf-8")
						_, _ = fmt.Fprint(w, `<html><body>OK</body></html>`)
					case "/blocked":
						blockedHits.Add(1)
						w.Header().Set("Content-Type", "text/html; charset=utf-8")
						_, _ = fmt.Fprint(w, `<html><body>Blocked</body></html>`)
					default:
						http.NotFound(w, r)
					}
				}))
				defer ts.Close()

				f := fetcher.New(fetcher.Config{
					Timeout:        2 * time.Second,
					AllowLocal:     true,
					SameDomainOnly: true,
				})
				rc := fetcher.NewRobotsCache(fetcher.RobotsConfig{
					Timeout:    2 * time.Second,
					AllowLocal: true,
					Transport:  f.Transport(),
				})
				defer rc.Close()

				wp := NewWorkerPool(1, f, t.TempDir(), true)
				wp.SetRobotsPolicy(rc, true)

				start := time.Now()
				res := wp.processJob(context.Background(), 1, Job{URL: ts.URL + "/", Depth: 0})
				elapsed := time.Since(start)

				if res.Error != nil {
					t.Fatalf("processJob(/) error = %v", res.Error)
				}
				if res.StatusCode != http.StatusOK {
					t.Errorf("StatusCode = %d, want 200", res.StatusCode)
				}
				if res.CrawlDelay != tc.wantDelay {
					t.Errorf("CrawlDelay = %v, want %v", res.CrawlDelay, tc.wantDelay)
				}
				if elapsed >= 500*time.Millisecond {
					t.Errorf("worker slept on CrawlDelay: processJob took %v (want < 500ms)", elapsed)
				}

				blockedStart := time.Now()
				blockedRes := wp.processJob(context.Background(), 1, Job{URL: ts.URL + "/blocked", Depth: 1})
				blockedElapsed := time.Since(blockedStart)

				if blockedRes.Error == nil || !strings.HasPrefix(blockedRes.Error.Error(), urlmanager.RobotsBlockedErrorPrefix) {
					t.Fatalf("blocked processJob error = %v, want prefix %q", blockedRes.Error, urlmanager.RobotsBlockedErrorPrefix)
				}
				if blockedRes.StatusCode != 0 || blockedRes.SavedPath != "" {
					t.Errorf("expected StatusCode=0 and SavedPath=\"\" on disallow, got code=%d path=%q", blockedRes.StatusCode, blockedRes.SavedPath)
				}
				if blockedRes.CrawlDelay != tc.wantDelay {
					t.Errorf("blocked CrawlDelay = %v, want %v", blockedRes.CrawlDelay, tc.wantDelay)
				}
				if blockedElapsed >= 500*time.Millisecond {
					t.Errorf("worker slept on blocked CrawlDelay: took %v (want < 500ms)", blockedElapsed)
				}
				if got := blockedHits.Load(); got != 0 {
					t.Errorf("expected 0 origin fetches for /blocked, got %d", got)
				}
			})
		}
	})
}

func TestController_RobotsCancellationPreservesInProgress(t *testing.T) {
	tempDir := t.TempDir()

	robotsStarted := make(chan struct{})
	var robotsOnce sync.Once
	var rootHits atomic.Int64

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robotsOnce.Do(func() { close(robotsStarted) })
			<-r.Context().Done()
			return
		}
		rootHits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><body>Home</body></html>`)
	}))
	defer ts.Close()

	cfg := Config{
		StartURL:       ts.URL + "/",
		WorkerCount:    2,
		MaxPages:       5,
		MaxDepth:       2,
		RequestTimeout: 5 * time.Second,
		StorageDir:     filepath.Join(tempDir, "pages"),
		CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
		SameDomainOnly: true,
		AllowLocal:     true,
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runErrChan := make(chan error, 1)
	go func() {
		runErrChan <- ctrl.Run(ctx)
	}()

	select {
	case <-robotsStarted:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timed out waiting for /robots.txt fetch to start")
	}

	cancelStart := time.Now()
	cancel()

	select {
	case runErr := <-runErrChan:
		if !errors.Is(runErr, context.Canceled) {
			t.Errorf("expected context.Canceled, got %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("controller did not abort hung /robots.txt fetch before RequestTimeout")
	}

	if shutdownElapsed := time.Since(cancelStart); shutdownElapsed >= time.Second {
		t.Errorf("shutdown took %v, expected immediate cancellation well under RequestTimeout (5s)", shutdownElapsed)
	}

	if got := rootHits.Load(); got != 0 {
		t.Errorf("expected 0 requests to / while /robots.txt hung, got %d", got)
	}

	stats := mgr.GetStats()
	if stats.InProgress != 1 || stats.RobotsBlocked != 0 || stats.Failed != 0 || stats.Completed != 0 {
		t.Errorf("unexpected stats after /robots.txt cancellation: %+v (want InProgress=1, RobotsBlocked=0, Failed=0, Completed=0)", stats)
	}

	cp, err := state.Load(filepath.Join(cfg.CheckpointDir, state.CheckpointFileName))
	if err != nil {
		t.Fatalf("failed loading shutdown checkpoint: %v", err)
	}
	if cp.Stats.InProgress != 1 || cp.Stats.RobotsBlocked != 0 || cp.Stats.Failed != 0 {
		t.Errorf("unexpected checkpoint stats after /robots.txt cancellation: %+v", cp.Stats)
	}
}

func TestController_ConfigEffectiveDefaults(t *testing.T) {
	if got := (Config{}).EffectiveDomainDelay(); got != DefaultDomainDelay {
		t.Errorf("nil DomainDelay EffectiveDomainDelay() = %v, want %v", got, DefaultDomainDelay)
	}
	if got := (Config{DomainDelay: durationPtr(-10 * time.Millisecond)}).EffectiveDomainDelay(); got != 0 {
		t.Errorf("negative DomainDelay EffectiveDomainDelay() = %v, want 0", got)
	}
	if got := (Config{DomainDelay: durationPtr(0)}).EffectiveDomainDelay(); got != 0 {
		t.Errorf("zero DomainDelay EffectiveDomainDelay() = %v, want 0", got)
	}
	if got := (Config{DomainDelay: durationPtr(250 * time.Millisecond)}).EffectiveDomainDelay(); got != 250*time.Millisecond {
		t.Errorf("positive DomainDelay EffectiveDomainDelay() = %v, want 250ms", got)
	}

	if got := (Config{}).EffectiveMaxRetries(); got != DefaultMaxRetries {
		t.Errorf("nil MaxRetries EffectiveMaxRetries() = %d, want %d", got, DefaultMaxRetries)
	}
	if got := (Config{MaxRetries: intPtr(-2)}).EffectiveMaxRetries(); got != 0 {
		t.Errorf("negative MaxRetries EffectiveMaxRetries() = %d, want 0", got)
	}
	if got := (Config{MaxRetries: intPtr(0)}).EffectiveMaxRetries(); got != 0 {
		t.Errorf("zero MaxRetries EffectiveMaxRetries() = %d, want 0", got)
	}
	if got := (Config{MaxRetries: intPtr(5)}).EffectiveMaxRetries(); got != 5 {
		t.Errorf("positive MaxRetries EffectiveMaxRetries() = %d, want 5", got)
	}
}

func TestController_RatePacingAndCrawlDelay(t *testing.T) {
	t.Run("UserDelayAndBurst", func(t *testing.T) {
		tempDir := t.TempDir()

		var reqCount atomic.Int64
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqCount.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.URL.Path == "/" {
				_, _ = fmt.Fprint(w, `<html><body><a href="/p1">1</a><a href="/p2">2</a><a href="/p3">3</a><a href="/p4">4</a></body></html>`)
				return
			}
			_, _ = fmt.Fprint(w, `<html><body>Page</body></html>`)
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:       ts.URL + "/",
			WorkerCount:    4,
			MaxPages:       10,
			MaxDepth:       2,
			RequestTimeout: 2 * time.Second,
			StorageDir:     filepath.Join(tempDir, "pages"),
			CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
			SameDomainOnly: true,
			AllowLocal:     true,
			RespectRobots:  boolPtr(false),
			DomainDelay:    durationPtr(120 * time.Millisecond),
		}

		mgr := urlmanager.NewManager()
		ctrl, err := NewController(cfg, mgr)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := ctrl.Run(ctx); err != nil {
			t.Fatalf("ctrl.Run failed: %v", err)
		}
		elapsed := time.Since(start)

		stats := mgr.GetStats()
		if stats.Completed != 5 || stats.Failed != 0 || stats.Pending != 0 {
			t.Fatalf("unexpected stats: %+v (want Completed=5, Failed=0, Pending=0)", stats)
		}
		if got := reqCount.Load(); got != 5 {
			t.Errorf("total requests = %d, want 5", got)
		}
		// WorkerCount=4 -> burst=3; 4th and 5th requests require >= 2 * 120ms spacing.
		if elapsed < 200*time.Millisecond {
			t.Errorf("elapsed = %v, expected >= 200ms with DomainDelay=120ms and burst=3 across 5 requests", elapsed)
		}
	})

	t.Run("CrawlDelayCompositionVsIgnoreRobots", func(t *testing.T) {
		runCase := func(t *testing.T, respectRobots bool, domainDelay time.Duration) time.Duration {
			t.Helper()
			tempDir := t.TempDir()

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/robots.txt":
					w.Header().Set("Content-Type", "text/plain")
					_, _ = fmt.Fprint(w, "User-agent: *\nCrawl-delay: 1\n")
				case "/":
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					_, _ = fmt.Fprint(w, `<html><body><a href="/p1">1</a><a href="/p2">2</a><a href="/p3">3</a></body></html>`)
				default:
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					_, _ = fmt.Fprint(w, `<html><body>Page</body></html>`)
				}
			}))
			defer ts.Close()

			cfg := Config{
				StartURL:       ts.URL + "/",
				WorkerCount:    2,
				MaxPages:       10,
				MaxDepth:       2,
				RequestTimeout: 2 * time.Second,
				StorageDir:     filepath.Join(tempDir, "pages"),
				CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
				SameDomainOnly: true,
				AllowLocal:     true,
				RespectRobots:  boolPtr(respectRobots),
				DomainDelay:    durationPtr(domainDelay),
			}

			mgr := urlmanager.NewManager()
			ctrl, err := NewController(cfg, mgr)
			if err != nil {
				t.Fatalf("NewController failed: %v", err)
			}

			start := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			if err := ctrl.Run(ctx); err != nil {
				t.Fatalf("ctrl.Run failed: %v", err)
			}
			elapsed := time.Since(start)

			stats := mgr.GetStats()
			if stats.Completed != 4 || stats.Failed != 0 {
				t.Fatalf("unexpected stats: %+v (want Completed=4, Failed=0)", stats)
			}
			return elapsed
		}

		respectElapsed := runCase(t, true, 100*time.Millisecond)
		if respectElapsed < 900*time.Millisecond {
			t.Errorf("RespectRobots=true with Crawl-delay=1s took %v, expected >= 900ms", respectElapsed)
		}

		ignoreElapsed := runCase(t, false, 0)
		// Well below the 1s crawl delay, but roomy enough for slow CI runners under -race.
		if ignoreElapsed >= 900*time.Millisecond {
			t.Errorf("RespectRobots=false with DomainDelay=0 took %v, expected < 900ms", ignoreElapsed)
		}
	})
}

func TestController_NonBlockingMultiDomain(t *testing.T) {
	tempDir := t.TempDir()

	var fastBCompleted atomic.Int64
	fastBDone := make(chan struct{})
	var fastBOnce sync.Once

	tsB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><body>Fast B</body></html>`)
		if strings.HasPrefix(r.URL.Path, "/fast-b") {
			if fastBCompleted.Add(1) == 3 {
				fastBOnce.Do(func() { close(fastBDone) })
			}
		}
	}))
	defer tsB.Close()

	var slowAHits atomic.Int64
	var tsAURL string
	tsA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprintf(w, `<html><body>
				<a href="%s/slow-a">Slow A</a>
				<a href="%s/fast-b1">Fast B1</a>
				<a href="%s/fast-b2">Fast B2</a>
				<a href="%s/fast-b3">Fast B3</a>
			</body></html>`, tsAURL, tsB.URL, tsB.URL, tsB.URL)
		case "/slow-a":
			hit := slowAHits.Add(1)
			if hit == 1 {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = fmt.Fprint(w, "slow down")
				return
			}
			_, _ = fmt.Fprint(w, `<html><body>Recovered A</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tsA.Close()
	tsAURL = tsA.URL

	cfg := Config{
		StartURL:       tsA.URL + "/",
		WorkerCount:    4,
		MaxPages:       10,
		MaxDepth:       2,
		RequestTimeout: 2 * time.Second,
		StorageDir:     filepath.Join(tempDir, "pages"),
		CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
		SameDomainOnly: false,
		AllowLocal:     true,
		RespectRobots:  boolPtr(false),
		DomainDelay:    durationPtr(50 * time.Millisecond),
		MaxRetries:     intPtr(1),
	}

	mgr := urlmanager.NewManager()
	ctrl, err := NewController(cfg, mgr)
	if err != nil {
		t.Fatalf("NewController failed: %v", err)
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	runDone := make(chan error, 1)
	go func() {
		runDone <- ctrl.Run(ctx)
	}()

	select {
	case <-fastBDone:
		fastElapsed := time.Since(start)
		if fastElapsed >= 600*time.Millisecond {
			t.Errorf("tsB fast-b1..b3 took %v, expected < 600ms without blocking on tsA cooldown", fastElapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tsB fast-b1..b3 while tsA cooled down")
	}

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("ctrl.Run failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for multi-domain crawl completion")
	}

	totalElapsed := time.Since(start)
	if totalElapsed < 1700*time.Millisecond {
		t.Errorf("total elapsed = %v, expected Retry-After: 2 wait on tsA/slow-a", totalElapsed)
	}
	if got := slowAHits.Load(); got != 2 {
		t.Errorf("tsA/slow-a hits = %d, want 2", got)
	}

	stats := mgr.GetStats()
	if stats.Completed != 5 || stats.Failed != 0 || stats.Retrying != 0 {
		t.Errorf("unexpected final stats: %+v (want Completed=5, Failed=0, Retrying=0)", stats)
	}
}

func TestController_RetryBackoffAndPauseFreeze(t *testing.T) {
	t.Run("TimeoutAndTransient503Recovery", func(t *testing.T) {
		tempDir := t.TempDir()

		var flakyHits atomic.Int64
		var slowOnceHits atomic.Int64

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			switch r.URL.Path {
			case "/":
				_, _ = fmt.Fprint(w, `<html><body><a href="/flaky">Flaky</a><a href="/slow-once">Slow</a></body></html>`)
			case "/flaky":
				if flakyHits.Add(1) <= 2 {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = fmt.Fprint(w, "unavailable")
					return
				}
				_, _ = fmt.Fprint(w, `<html><body>Flaky recovered</body></html>`)
			case "/slow-once":
				if slowOnceHits.Add(1) == 1 {
					select {
					case <-time.After(150 * time.Millisecond):
					case <-r.Context().Done():
					}
					return
				}
				time.Sleep(5 * time.Millisecond)
				_, _ = fmt.Fprint(w, `<html><body>Slow recovered</body></html>`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:       ts.URL + "/",
			WorkerCount:    2,
			MaxPages:       10,
			MaxDepth:       2,
			RequestTimeout: 60 * time.Millisecond,
			StorageDir:     filepath.Join(tempDir, "pages"),
			CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
			SameDomainOnly: true,
			AllowLocal:     true,
			RespectRobots:  boolPtr(false),
			DomainDelay:    durationPtr(0),
			MaxRetries:     intPtr(3),
		}

		mgr := urlmanager.NewManager()
		ctrl, err := NewController(cfg, mgr)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()

		if err := ctrl.Run(ctx); err != nil {
			t.Fatalf("ctrl.Run failed: %v", err)
		}

		stats := mgr.GetStats()
		if stats.Completed != 3 || stats.Retrying != 0 || stats.Failed != 0 {
			t.Fatalf("unexpected stats: %+v (want Completed=3, Retrying=0, Failed=0)", stats)
		}

		flakyNorm, _ := urlmanager.NormalizeURL(ts.URL + "/flaky")
		flakyItem, ok := mgr.GetStatus(flakyNorm)
		if !ok || flakyItem.Status != urlmanager.StatusCompleted || flakyItem.ErrorMessage != "" || flakyItem.RetryCount != 2 {
			t.Errorf("/flaky item = %+v, want StatusCompleted, empty ErrorMessage, RetryCount=2", flakyItem)
		}

		slowNorm, _ := urlmanager.NormalizeURL(ts.URL + "/slow-once")
		slowItem, ok := mgr.GetStatus(slowNorm)
		if !ok || slowItem.Status != urlmanager.StatusCompleted || slowItem.ErrorMessage != "" || slowItem.RetryCount != 1 {
			t.Errorf("/slow-once item = %+v, want StatusCompleted, empty ErrorMessage, RetryCount=1", slowItem)
		}
	})

	t.Run("RetryAfter60sThresholdAnd429HostCooldown", func(t *testing.T) {
		t.Run("RetryAfter61FailsImmediately", func(t *testing.T) {
			tempDir := t.TempDir()
			var ra61Hits atomic.Int64

			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					_, _ = fmt.Fprint(w, `<html><body><a href="/ra61">RA61</a></body></html>`)
					return
				}
				ra61Hits.Add(1)
				w.Header().Set("Retry-After", "61")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = fmt.Fprint(w, "too long")
			}))
			defer ts.Close()

			cfg := Config{
				StartURL:       ts.URL + "/",
				WorkerCount:    1,
				MaxPages:       5,
				MaxDepth:       2,
				RequestTimeout: 2 * time.Second,
				StorageDir:     filepath.Join(tempDir, "pages"),
				CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
				SameDomainOnly: true,
				AllowLocal:     true,
				RespectRobots:  boolPtr(false),
				DomainDelay:    durationPtr(0),
				MaxRetries:     intPtr(3),
			}

			mgr := urlmanager.NewManager()
			ctrl, err := NewController(cfg, mgr)
			if err != nil {
				t.Fatalf("NewController failed: %v", err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			if err := ctrl.Run(ctx); err != nil {
				t.Fatalf("ctrl.Run failed: %v", err)
			}

			if got := ra61Hits.Load(); got != 1 {
				t.Errorf("/ra61 hits = %d, want 1 (no retry)", got)
			}
			raNorm, _ := urlmanager.NormalizeURL(ts.URL + "/ra61")
			item, ok := mgr.GetStatus(raNorm)
			if !ok || item.Status != urlmanager.StatusFailed {
				t.Fatalf("/ra61 status = %+v, want StatusFailed", item)
			}
			if !strings.Contains(item.ErrorMessage, "Retry-After exceeds max backoff") && !strings.Contains(item.ErrorMessage, "exceeds max backoff") {
				t.Errorf("/ra61 ErrorMessage = %q, want max backoff explanation", item.ErrorMessage)
			}
		})

		for _, maxRetries := range []int{1, 0} {
			name := fmt.Sprintf("HostCooldown_MaxRetries_%d", maxRetries)
			t.Run(name, func(t *testing.T) {
				tempDir := t.TempDir()
				var mu sync.Mutex
				var first429Time time.Time
				var siblingTime time.Time
				var firstHits atomic.Int64

				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					switch r.URL.Path {
					case "/":
						_, _ = fmt.Fprint(w, `<html><body><a href="/429-first">First</a><a href="/sibling">Sibling</a></body></html>`)
					case "/429-first":
						if firstHits.Add(1) == 1 {
							mu.Lock()
							first429Time = time.Now()
							mu.Unlock()
							w.Header().Set("Retry-After", "1")
							w.WriteHeader(http.StatusTooManyRequests)
							_, _ = fmt.Fprint(w, "rate limited")
							return
						}
						_, _ = fmt.Fprint(w, `<html><body>Recovered</body></html>`)
					case "/sibling":
						mu.Lock()
						siblingTime = time.Now()
						mu.Unlock()
						_, _ = fmt.Fprint(w, `<html><body>Sibling</body></html>`)
					default:
						http.NotFound(w, r)
					}
				}))
				defer ts.Close()

				cfg := Config{
					StartURL:       ts.URL + "/",
					WorkerCount:    1,
					MaxPages:       10,
					MaxDepth:       2,
					RequestTimeout: 2 * time.Second,
					StorageDir:     filepath.Join(tempDir, "pages"),
					CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
					SameDomainOnly: true,
					AllowLocal:     true,
					RespectRobots:  boolPtr(false),
					DomainDelay:    durationPtr(0),
					MaxRetries:     intPtr(maxRetries),
				}

				mgr := urlmanager.NewManager()
				ctrl, err := NewController(cfg, mgr)
				if err != nil {
					t.Fatalf("NewController failed: %v", err)
				}

				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()

				if err := ctrl.Run(ctx); err != nil {
					t.Fatalf("ctrl.Run failed: %v", err)
				}

				mu.Lock()
				gap := siblingTime.Sub(first429Time)
				mu.Unlock()

				if gap < 850*time.Millisecond {
					t.Errorf("sibling fired %v after 429 Retry-After:1 (want >= 850ms host-wide cooldown)", gap)
				}

				stats := mgr.GetStats()
				if maxRetries == 0 {
					if stats.Completed != 2 || stats.Failed != 1 {
						t.Errorf("maxRetries=0 stats = %+v, want Completed=2, Failed=1", stats)
					}
				} else {
					if stats.Completed != 3 || stats.Failed != 0 {
						t.Errorf("maxRetries=1 stats = %+v, want Completed=3, Failed=0", stats)
					}
				}
			})
		}
	})

	t.Run("PauseFreezesRemainingBackoff", func(t *testing.T) {
		tempDir := t.TempDir()

		var mu sync.Mutex
		var attemptTimes []time.Time

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			attempt := len(attemptTimes) + 1
			attemptTimes = append(attemptTimes, time.Now())
			mu.Unlock()

			if attempt == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = fmt.Fprint(w, "slow down")
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<html><body>Recovered after pause</body></html>`)
		}))
		defer ts.Close()

		cfg := Config{
			StartURL:       ts.URL + "/",
			WorkerCount:    1,
			MaxPages:       5,
			MaxDepth:       1,
			RequestTimeout: 2 * time.Second,
			StorageDir:     filepath.Join(tempDir, "pages"),
			CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
			SameDomainOnly: true,
			AllowLocal:     true,
			RespectRobots:  boolPtr(false),
			DomainDelay:    durationPtr(0),
			MaxRetries:     intPtr(2),
		}

		mgr := urlmanager.NewManager()
		ctrl, err := NewController(cfg, mgr)
		if err != nil {
			t.Fatalf("NewController failed: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()

		runDone := make(chan error, 1)
		go func() {
			runDone <- ctrl.Run(ctx)
		}()

		// Wait until attempt 1 enters StatusRetrying
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if ctrl.GetStats().Retrying == 1 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if ctrl.GetStats().Retrying != 1 {
			t.Fatalf("expected Retrying == 1 after initial 429, got %+v", ctrl.GetStats())
		}

		if err := ctrl.Pause(); err != nil {
			t.Fatalf("Pause failed: %v", err)
		}

		// Sleep longer than Retry-After: 1 while paused
		time.Sleep(1100 * time.Millisecond)

		mu.Lock()
		hitsDuringPause := len(attemptTimes)
		mu.Unlock()
		if hitsDuringPause != 1 {
			t.Fatalf("expected no retry during pause (hits=%d, want 1)", hitsDuringPause)
		}

		cp, err := ctrl.CreateCheckpoint()
		if err != nil {
			t.Fatalf("CreateCheckpoint while paused failed: %v", err)
		}
		if cp.Stats.Retrying != 1 {
			t.Errorf("paused checkpoint Stats.Retrying = %d, want 1", cp.Stats.Retrying)
		}
		if len(cp.URLs) != 1 || cp.URLs[0].NextRetryAt == nil {
			t.Fatalf("expected NextRetryAt in paused checkpoint, got %+v", cp.URLs)
		}
		if !cp.URLs[0].NextRetryAt.After(time.Now().Add(500 * time.Millisecond)) {
			t.Errorf("expected paused checkpoint NextRetryAt to be shifted forward, got %v (now=%v)", cp.URLs[0].NextRetryAt, time.Now())
		}

		resumeAt := time.Now()
		if err := ctrl.Resume(); err != nil {
			t.Fatalf("Resume failed: %v", err)
		}

		select {
		case err := <-runDone:
			if err != nil {
				t.Fatalf("ctrl.Run failed after resume: %v", err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("timed out waiting for retry completion after resume")
		}

		mu.Lock()
		defer mu.Unlock()
		if len(attemptTimes) != 2 {
			t.Fatalf("expected 2 total attempts, got %d", len(attemptTimes))
		}
		postResumeWait := attemptTimes[1].Sub(resumeAt)
		totalWall := attemptTimes[1].Sub(attemptTimes[0])
		if postResumeWait < 750*time.Millisecond {
			t.Errorf("post-resume wait = %v, expected remaining ~900ms+ (>= 750ms) frozen across pause", postResumeWait)
		}
		if totalWall < 1800*time.Millisecond {
			t.Errorf("total wall time between attempt 1 and 2 = %v, expected >= 1.8s", totalWall)
		}

		stats := mgr.GetStats()
		if stats.Completed != 1 || stats.Retrying != 0 || stats.Failed != 0 {
			t.Errorf("final stats = %+v, want Completed=1, Retrying=0, Failed=0", stats)
		}
	})
}

func countShardedHTMLFiles(storageDir string) (int, error) {
	count := 0
	err := filepath.WalkDir(storageDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d == nil || d.IsDir() {
			return nil
		}
		if filepath.Ext(d.Name()) != ".html" {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("saved html entry %q is not a regular file", path)
		}
		rel, relErr := filepath.Rel(storageDir, path)
		if relErr != nil {
			return relErr
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 2 || !urlmanager.IsValidShardDir(parts[0]) {
			return fmt.Errorf("saved html file %q is not inside a valid 1-level [0-9a-f]{2} shard directory", rel)
		}
		count++
		return nil
	})
	return count, err
}

type fakeFrontier struct {
	mu             sync.Mutex
	queue          []Job
	enqueuedCount  int
	confirmedCount int
}

var _ Frontier = (*fakeFrontier)(nil)

func newFakeFrontier() *fakeFrontier {
	return &fakeFrontier{}
}

func (f *fakeFrontier) Len() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queue)
}

func (f *fakeFrontier) Enqueue(job Job, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queue = append(f.queue, job)
	f.enqueuedCount++
}

func (f *fakeFrontier) ScheduleRetry(job Job, nextRetryAt, now time.Time) {
	f.Enqueue(job, now)
}

func (f *fakeFrontier) ObserveCrawlDelay(hostKey string, crawlDelay time.Duration, now time.Time) {}

func (f *fakeFrontier) SetHostCooldown(hostKey string, until, now time.Time) {}

func (f *fakeFrontier) PeekReady(now time.Time) (job Job, hostKey string, fromRetry bool, ok bool, wakeAt time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) == 0 {
		return Job{}, "", false, false, time.Time{}
	}
	return f.queue[0], normalizeHostKey(f.queue[0].URL), false, true, time.Time{}
}

func (f *fakeFrontier) ConfirmDispatched(hostKey string, fromRetry bool, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) > 0 {
		f.queue = f.queue[1:]
		f.confirmedCount++
	}
}

func (f *fakeFrontier) ShiftBackoffs(delta time.Duration, now time.Time) {}

type fakeURLStore struct {
	mu               sync.Mutex
	items            map[string]*urlmanager.URLItem
	stats            urlmanager.Stats
	getStatsCalls    int
	tryScheduleCalls int
}

var _ URLStore = (*fakeURLStore)(nil)

func newFakeURLStore() *fakeURLStore {
	return &fakeURLStore{
		items: make(map[string]*urlmanager.URLItem),
	}
}

func (s *fakeURLStore) TrySchedule(rawURL string, depth int) (bool, string, error) {
	norm, err := urlmanager.NormalizeURL(rawURL)
	if err != nil {
		return false, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tryScheduleCalls++
	if _, exists := s.items[norm]; exists {
		return false, norm, nil
	}
	s.items[norm] = &urlmanager.URLItem{
		URL:        rawURL,
		Normalized: norm,
		Status:     urlmanager.StatusPending,
		Depth:      depth,
	}
	s.stats.TotalDiscovered++
	s.stats.Pending++
	return true, norm, nil
}

func (s *fakeURLStore) MarkInProgress(normURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[normURL]
	if !ok {
		return fmt.Errorf("url not found: %s", normURL)
	}
	if item.Status == urlmanager.StatusPending {
		s.stats.Pending--
	}
	item.Status = urlmanager.StatusInProgress
	s.stats.InProgress++
	return nil
}

func (s *fakeURLStore) MarkCompletedWithMetadata(normURL string, statusCode int, size int64, duration time.Duration, savedPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[normURL]
	if !ok {
		return fmt.Errorf("url not found: %s", normURL)
	}
	if item.Status == urlmanager.StatusInProgress {
		s.stats.InProgress--
	}
	item.Status = urlmanager.StatusCompleted
	item.StatusCode = statusCode
	item.Size = size
	item.SavedPath = savedPath
	s.stats.Completed++
	return nil
}

func (s *fakeURLStore) MarkFailed(normURL string, statusCode int, err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[normURL]
	if !ok {
		return fmt.Errorf("url not found: %s", normURL)
	}
	if item.Status == urlmanager.StatusInProgress {
		s.stats.InProgress--
	}
	item.Status = urlmanager.StatusFailed
	item.StatusCode = statusCode
	s.stats.Failed++
	return nil
}

func (s *fakeURLStore) MarkRetrying(normURL string, statusCode int, err error, retryCount int, nextRetryAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[normURL]
	if !ok {
		return fmt.Errorf("url not found: %s", normURL)
	}
	if item.Status == urlmanager.StatusInProgress {
		s.stats.InProgress--
	}
	item.Status = urlmanager.StatusRetrying
	item.RetryCount = retryCount
	s.stats.Retrying++
	return nil
}

func (s *fakeURLStore) GetStats() urlmanager.Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getStatsCalls++
	return s.stats
}

func (s *fakeURLStore) Snapshot() urlmanager.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	urls := make([]urlmanager.URLItem, 0, len(s.items))
	for _, it := range s.items {
		urls = append(urls, *it)
	}
	return urlmanager.Snapshot{
		Stats:      s.stats,
		URLs:       urls,
		CapturedAt: time.Now(),
	}
}

func (s *fakeURLStore) GetPendingItems() []urlmanager.URLItem { return nil }

func (s *fakeURLStore) GetRetryingItems() []urlmanager.URLItem { return nil }

func (s *fakeURLStore) ShiftRetryingNextRetryAt(delta time.Duration) {}

type fakeSessionStore struct {
	mu        sync.Mutex
	saveCount int64
	saves     int
}

var _ SessionStore = (*fakeSessionStore)(nil)

func (s *fakeSessionStore) Save(sessionID string, cfg state.CheckpointConfig, snap urlmanager.Snapshot, elapsed ...time.Duration) (*state.Checkpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveCount++
	s.saves++
	return &state.Checkpoint{
		Version:   state.SchemaVersion,
		SessionID: sessionID,
		Sequence:  s.saveCount,
		Config:    cfg,
		Stats:     snap.Stats,
		URLs:      snap.URLs,
	}, nil
}

func (s *fakeSessionStore) SaveCount() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveCount
}

func (s *fakeSessionStore) SetSaveCount(seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveCount = seq
}

type fakePageStore struct {
	mu        sync.Mutex
	saved     map[string][]byte
	saveCalls int
}

var _ PageStore = (*fakePageStore)(nil)

func newFakePageStore() *fakePageStore {
	return &fakePageStore{saved: make(map[string][]byte)}
}

func (s *fakePageStore) Save(pageURL string, body []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveCalls++
	key := "fake://" + pageURL
	cp := make([]byte, len(body))
	copy(cp, body)
	s.saved[key] = cp
	return key, nil
}

func (s *fakePageStore) Read(savedPath string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.saved[savedPath]
	if !ok {
		return nil, os.ErrNotExist
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}

func (s *fakePageStore) Validate(savedPath string) (string, error) {
	return savedPath, nil
}

func TestController_WithDepsAndPageStore(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<html><body>Hello DI</body></html>`)
	}))
	defer ts.Close()

	tempDir := t.TempDir()
	fFrontier := newFakeFrontier()
	fURL := newFakeURLStore()
	fSess := &fakeSessionStore{}
	fPage := newFakePageStore()

	cfg := Config{
		StartURL:       ts.URL + "/",
		WorkerCount:    1,
		MaxPages:       1,
		MaxDepth:       0,
		RequestTimeout: 2 * time.Second,
		StorageDir:     filepath.Join(tempDir, "pages"),
		CheckpointDir:  filepath.Join(tempDir, "checkpoints"),
		SameDomainOnly: true,
		AllowLocal:     true,
		RespectRobots:  boolPtr(false),
	}

	ctrl, err := NewControllerWithDeps(cfg, Deps{
		URLStore:     fURL,
		SessionStore: fSess,
		PageStore:    fPage,
		FrontierFactory: func(userDelay time.Duration, respectRobots bool, workerCount int) Frontier {
			return fFrontier
		},
	})
	if err != nil {
		t.Fatalf("NewControllerWithDeps failed: %v", err)
	}

	if ctrl.GetURLStore() != fURL {
		t.Errorf("GetURLStore() did not return injected fake URLStore")
	}
	if ctrl.GetURLManager() != nil {
		t.Errorf("expected GetURLManager() == nil for non-default URLStore, got %v", ctrl.GetURLManager())
	}
	if ctrl.CheckpointManager() != nil {
		t.Errorf("expected CheckpointManager() == nil for non-default SessionStore, got %v", ctrl.CheckpointManager())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ctrl.Run(ctx); err != nil {
		t.Fatalf("ctrl.Run failed: %v", err)
	}

	fURL.mu.Lock()
	urlStats := fURL.stats
	fURL.mu.Unlock()
	if urlStats.TotalDiscovered != 1 || urlStats.Completed != 1 {
		t.Errorf("unexpected fake URLStore stats: %+v (want TotalDiscovered=1, Completed=1)", urlStats)
	}

	fFrontier.mu.Lock()
	enq, conf := fFrontier.enqueuedCount, fFrontier.confirmedCount
	fFrontier.mu.Unlock()
	if enq != 1 || conf != 1 {
		t.Errorf("fake Frontier enqueued=%d confirmed=%d, want 1 and 1", enq, conf)
	}

	fPage.mu.Lock()
	pageSaves := fPage.saveCalls
	fPage.mu.Unlock()
	if pageSaves != 1 {
		t.Errorf("fake PageStore saveCalls=%d, want 1", pageSaves)
	}

	fSess.mu.Lock()
	sessSaves := fSess.saves
	fSess.mu.Unlock()
	if sessSaves < 1 || fSess.SaveCount() < 1 {
		t.Errorf("expected fake SessionStore.Save to be called at least once, got saves=%d count=%d", sessSaves, fSess.SaveCount())
	}

	// Verify typed-nil (*urlmanager.Manager)(nil) passed to NewController creates a working default manager.
	var typedNil *urlmanager.Manager
	ctrlDefault, err := NewController(cfg, typedNil)
	if err != nil {
		t.Fatalf("NewController(cfg, typedNil) failed: %v", err)
	}
	if ctrlDefault.GetURLManager() == nil {
		t.Fatalf("expected non-nil default GetURLManager() when typed-nil manager passed")
	}
	if got := ctrlDefault.GetStats(); got.TotalDiscovered != 0 {
		t.Errorf("expected empty default manager stats, got %+v", got)
	}

	// Verify WorkerPool.SetPageStore(nil) restores default LocalPageStore.
	fallbackDir := filepath.Join(tempDir, "fallback_pages")
	wp := NewWorkerPool(1, nil, fallbackDir, true)
	wp.SetPageStore(fPage)
	if _, err := wp.savePageToDisk(ts.URL+"/custom", []byte("<html>custom</html>")); err != nil {
		t.Fatalf("savePageToDisk with fake store failed: %v", err)
	}
	fPage.mu.Lock()
	pageSavesAfter := fPage.saveCalls
	fPage.mu.Unlock()
	if pageSavesAfter != 2 {
		t.Errorf("expected fake PageStore saveCalls=2 after SetPageStore(fPage), got %d", pageSavesAfter)
	}

	wp.SetPageStore(nil)
	savedPath, err := wp.savePageToDisk(ts.URL+"/fallback", []byte("<html>fallback</html>"))
	if err != nil {
		t.Fatalf("savePageToDisk after SetPageStore(nil) failed: %v", err)
	}
	if _, err := os.Stat(savedPath); err != nil {
		t.Fatalf("expected fallback page file %q to exist: %v", savedPath, err)
	}
	fallbackCount, err := countShardedHTMLFiles(fallbackDir)
	if err != nil {
		t.Fatalf("countShardedHTMLFiles(fallbackDir) failed: %v", err)
	}
	if fallbackCount != 1 {
		t.Errorf("expected 1 sharded HTML file in fallbackDir, got %d", fallbackCount)
	}
}

func TestController_ScheduleDiscoveredLinks_MaxPagesNoLoopScan(t *testing.T) {
	fURL := newFakeURLStore()
	fFrontier := newFakeFrontier()

	ctrl, err := NewControllerWithDeps(Config{
		StartURL: "https://example.com/",
		MaxPages: 3,
		MaxDepth: 5,
	}, Deps{
		URLStore: fURL,
		FrontierFactory: func(userDelay time.Duration, respectRobots bool, workerCount int) Frontier {
			return fFrontier
		},
	})
	if err != nil {
		t.Fatalf("NewControllerWithDeps failed: %v", err)
	}

	if _, _, err := fURL.TrySchedule("https://example.com/", 0); err != nil {
		t.Fatalf("seed TrySchedule failed: %v", err)
	}
	fURL.mu.Lock()
	fURL.getStatsCalls = 0
	fURL.tryScheduleCalls = 0
	fURL.mu.Unlock()

	links := []string{
		"https://example.com/a",
		"https://example.com/a/",
		"https://example.com/a#frag",
		"https://example.com/b",
		"https://example.com/c",
		"https://example.com/d",
	}

	ctrl.scheduleDiscoveredLinks(fFrontier, links, 1, true, time.Now())

	fURL.mu.Lock()
	statsCalls := fURL.getStatsCalls
	schedCalls := fURL.tryScheduleCalls
	totalDiscovered := fURL.stats.TotalDiscovered
	fURL.mu.Unlock()

	if statsCalls > 1 {
		t.Errorf("expected GetStats() to be called at most once per batch, got %d", statsCalls)
	}
	if totalDiscovered != 3 {
		t.Errorf("TotalDiscovered = %d, want 3", totalDiscovered)
	}
	if schedCalls != 4 {
		t.Errorf("TrySchedule calls = %d, want 4 (stopped immediately once MaxPages=3 reached)", schedCalls)
	}

	fFrontier.mu.Lock()
	enqueued := fFrontier.enqueuedCount
	fFrontier.mu.Unlock()
	if enqueued != 2 {
		t.Errorf("enqueued = %d, want 2 unique URLs (/a and /b)", enqueued)
	}
}
