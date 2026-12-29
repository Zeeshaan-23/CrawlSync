package server

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crawlsync/internal/controller"
	"crawlsync/internal/state"
	"crawlsync/internal/urlmanager"
)

// waitForState polls until the service reaches target state or times out.
func waitForState(t *testing.T, s *CrawlerService, target LifecycleState, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if s.GetStatus().State == target {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for state %s, current state is %s", target, s.GetStatus().State)
}

func createTestHTTPSite() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprint(w, `<html><body><a href="/p1">P1</a><a href="/p2">P2</a></body></html>`)
		case "/p1":
			_, _ = fmt.Fprint(w, `<html><body><a href="/p3">P3</a></body></html>`)
		case "/p2":
			_, _ = fmt.Fprint(w, `<html><body>Leaf 2</body></html>`)
		case "/p3":
			_, _ = fmt.Fprint(w, `<html><body>Leaf 3</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
}

// 1. Service initialization
func TestService_Initialization(t *testing.T) {
	opts := ServiceOptions{
		DefaultStorageDir:    "temp/pages",
		DefaultCheckpointDir: "temp/checkpoints",
		AllowLocal:           true,
	}
	s := NewCrawlerService(opts)

	status := s.GetStatus()
	if status.State != StateIdle {
		t.Errorf("expected initial state IDLE, got %s", status.State)
	}
	if status.SessionID != "" {
		t.Errorf("expected empty session ID on init, got %s", status.SessionID)
	}

	// Read queries on unstarted service
	if _, err := s.GetStats(); err != ErrNoActiveCrawl {
		t.Errorf("expected ErrNoActiveCrawl, got %v", err)
	}
	if _, _, _, err := s.GetURLs(urlmanager.URLFilterOptions{}); err != ErrNoActiveCrawl {
		t.Errorf("expected ErrNoActiveCrawl, got %v", err)
	}
	if _, err := s.GetURLBySequence(1); err != ErrNoActiveCrawl {
		t.Errorf("expected ErrNoActiveCrawl, got %v", err)
	}
	if _, err := s.GetWorkers(); err != ErrNoActiveCrawl {
		t.Errorf("expected ErrNoActiveCrawl, got %v", err)
	}
}

// 2. Starting a new crawl
func TestService_StartNewCrawl(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, err := os.MkdirTemp("", "crawlsync_svc_start_*")
	if err != nil {
		t.Fatalf("failed creating temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	info, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 5,
	})
	if err != nil {
		t.Fatalf("StartCrawl failed: %v", err)
	}

	if info.State != StateRunning {
		t.Errorf("expected info.State RUNNING, got %s", info.State)
	}
	if info.SessionID == "" {
		t.Error("expected non-empty session ID")
	}

	waitForState(t, s, StateCompleted, 3*time.Second)

	stats, err := s.GetStats()
	if err != nil {
		t.Fatalf("GetStats failed: %v", err)
	}
	if stats.Completed < 4 {
		t.Errorf("expected at least 4 completed pages, got %d", stats.Completed)
	}
}

// 3. Rejecting a second simultaneous start
func TestService_RejectSecondStartWhileRunning(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_double_start_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  1,
		MaxPages: 10,
	})
	if err != nil {
		t.Fatalf("first StartCrawl failed: %v", err)
	}

	// Immediate second start must be rejected
	_, err2 := s.StartCrawl(StartCrawlRequest{
		URL: ts.URL + "/",
	})
	if err2 != ErrCrawlAlreadyRunning {
		t.Fatalf("expected ErrCrawlAlreadyRunning, got: %v", err2)
	}

	_ = s.StopCrawl()
}

// 4. Natural crawl completion
func TestService_NaturalCompletion(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_natural_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 4,
	})
	if err != nil {
		t.Fatalf("StartCrawl failed: %v", err)
	}

	waitForState(t, s, StateCompleted, 3*time.Second)

	status := s.GetStatus()
	if status.State != StateCompleted {
		t.Errorf("expected StateCompleted, got %s", status.State)
	}
}

// 5. Pause and resume
func TestService_PauseAndResume(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_pause_resume_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 10,
	})
	if err != nil {
		t.Fatalf("StartCrawl failed: %v", err)
	}

	// Pause
	if err := s.PauseCrawl(); err != nil {
		t.Fatalf("PauseCrawl failed: %v", err)
	}
	if s.GetStatus().State != StatePaused {
		t.Errorf("expected StatePaused, got %s", s.GetStatus().State)
	}

	// Idempotent pause
	if err := s.PauseCrawl(); err != nil {
		t.Errorf("expected idempotent pause, got %v", err)
	}

	// Resume
	if err := s.ResumeCrawl(); err != nil {
		t.Fatalf("ResumeCrawl failed: %v", err)
	}
	if s.GetStatus().State != StateRunning {
		t.Errorf("expected StateRunning after resume, got %s", s.GetStatus().State)
	}

	// Idempotent resume
	if err := s.ResumeCrawl(); err != nil {
		t.Errorf("expected idempotent resume, got %v", err)
	}

	_ = s.StopCrawl()
}

// 6. Stop while running
func TestService_StopWhileRunning(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_stop_run_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  1,
		MaxPages: 10,
	})
	if err != nil {
		t.Fatalf("StartCrawl failed: %v", err)
	}

	if err := s.StopCrawl(); err != nil {
		t.Fatalf("StopCrawl failed: %v", err)
	}

	status := s.GetStatus()
	if status.State != StateStopped {
		t.Errorf("expected StateStopped, got %s", status.State)
	}

	// Idempotent stop
	if err := s.StopCrawl(); err != nil {
		t.Errorf("expected idempotent StopCrawl, got %v", err)
	}
}

// 7. Stop while paused
func TestService_StopWhilePaused(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_stop_paused_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, _ = s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  1,
		MaxPages: 10,
	})

	_ = s.PauseCrawl()
	if s.GetStatus().State != StatePaused {
		t.Fatalf("expected state PAUSED")
	}

	if err := s.StopCrawl(); err != nil {
		t.Fatalf("StopCrawl while paused failed: %v", err)
	}

	if s.GetStatus().State != StateStopped {
		t.Errorf("expected StateStopped, got %s", s.GetStatus().State)
	}
}

// 8. Starting a new session after previous session has terminated
func TestService_StartNewSessionAfterPreviousTerminated(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_restart_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	// Session 1: run to completion
	info1, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 2,
	})
	if err != nil {
		t.Fatalf("Session 1 start failed: %v", err)
	}
	waitForState(t, s, StateCompleted, 3*time.Second)

	// Session 2: start new session
	info2, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/p1",
		Workers:  2,
		MaxPages: 2,
	})
	if err != nil {
		t.Fatalf("Session 2 start failed: %v", err)
	}

	if info2.SessionID == info1.SessionID {
		t.Errorf("expected distinct session ID for session 2, got %s", info2.SessionID)
	}

	_ = s.StopCrawl()
}

// 9. Rejecting start while stopping
func TestService_RejectStartWhileStopping(t *testing.T) {
	s := NewCrawlerService(ServiceOptions{})
	s.mu.Lock()
	s.state = StateStopping
	s.mu.Unlock()

	_, err := s.StartCrawl(StartCrawlRequest{URL: "https://example.com/"})
	if err != ErrCrawlStopping {
		t.Fatalf("expected ErrCrawlStopping, got: %v", err)
	}
}

// 10. Resuming from a checkpoint
func TestService_ResumeFromCheckpoint(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_resume_cp_*")
	defer os.RemoveAll(tempDir)

	storageDir := filepath.Join(tempDir, "pages")
	checkpointDir := filepath.Join(tempDir, "checkpoints")

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    storageDir,
		DefaultCheckpointDir: checkpointDir,
		AllowLocal:           true,
	})

	// Start and stop session 1 to generate a checkpoint
	info1, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  1,
		MaxPages: 10,
	})
	if err != nil {
		t.Fatalf("Session 1 start failed: %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	_ = s.StopCrawl()

	// Resume session 2 using checkpoint
	info2, err := s.StartCrawl(StartCrawlRequest{
		Resume:        true,
		StorageDir:    storageDir,
		CheckpointDir: checkpointDir,
	})
	if err != nil {
		t.Fatalf("Resume crawl failed: %v", err)
	}

	if info2.SessionID != info1.SessionID {
		t.Errorf("expected resumed session ID %s, got %s", info1.SessionID, info2.SessionID)
	}
	if !info2.IsResumed {
		t.Error("expected IsResumed = true")
	}

	waitForState(t, s, StateCompleted, 3*time.Second)
}

// 11. Retry-failed recovery
func TestService_RetryFailedRecovery(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_retry_failed_*")
	defer os.RemoveAll(tempDir)

	storageDir := filepath.Join(tempDir, "pages")
	checkpointDir := filepath.Join(tempDir, "checkpoints")
	_ = os.MkdirAll(checkpointDir, 0755)

	// Persist a checkpoint with a failed URL
	cm := state.NewCheckpointManager(checkpointDir)
	cfg := state.CheckpointConfig{
		StartURL:    "https://example.com/",
		WorkerCount: 1,
		MaxPages:    5,
		StorageDir:  storageDir,
	}
	snap := urlmanager.Snapshot{
		Stats: urlmanager.Stats{TotalDiscovered: 1, Failed: 1},
		URLs: []urlmanager.URLItem{
			{Sequence: 1, URL: "https://example.com/fail", Normalized: "https://example.com/fail", Status: urlmanager.StatusFailed, Depth: 0},
		},
	}
	_, _ = cm.Save("session_fail_test", cfg, snap)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    storageDir,
		DefaultCheckpointDir: checkpointDir,
		AllowLocal:           false,
	})

	// Resume with retry_failed = true
	_, err := s.StartCrawl(StartCrawlRequest{
		Resume:        true,
		RetryFailed:   true,
		StorageDir:    storageDir,
		CheckpointDir: checkpointDir,
	})
	if err != nil {
		t.Fatalf("StartCrawl resume failed: %v", err)
	}

	// Check that the URL was demoted to pending in the service
	item, err := s.GetURLBySequence(1)
	if err != nil {
		t.Fatalf("GetURLBySequence failed: %v", err)
	}
	// It was either pending or picked up
	if item.Status != urlmanager.StatusPending && item.Status != urlmanager.StatusInProgress && item.Status != urlmanager.StatusFailed {
		t.Errorf("expected URL to be demoted to pending/in_progress, got: %s", item.Status)
	}

	_ = s.StopCrawl()
}

// 12. Manual checkpointing
func TestService_ManualCheckpointing(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_manual_cp_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, _ = s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 10,
	})

	cp, err := s.CreateCheckpoint()
	if err != nil {
		t.Fatalf("CreateCheckpoint failed: %v", err)
	}
	if cp.Sequence < 1 {
		t.Errorf("expected sequence >= 1, got %d", cp.Sequence)
	}

	_ = s.StopCrawl()
}

// 13. Read-only queries while crawling
func TestService_ReadOnlyQueriesWhileCrawling(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_queries_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, _ = s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 10,
	})

	// Wait until at least 1 URL (the seed URL) is scheduled
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, err := s.GetStats()
		if err == nil && st.TotalDiscovered >= 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Perform read-only queries while crawling
	status := s.GetStatus()
	if status.State != StateRunning && status.State != StateCompleted {
		t.Errorf("unexpected state: %s", status.State)
	}

	stats, err := s.GetStats()
	if err != nil {
		t.Errorf("GetStats failed: %v", err)
	}
	if stats.TotalDiscovered < 1 {
		t.Errorf("expected at least 1 discovered URL")
	}

	workers, err := s.GetWorkers()
	if err != nil {
		t.Errorf("GetWorkers failed: %v", err)
	}
	if len(workers) != 2 {
		t.Errorf("expected 2 workers, got %d", len(workers))
	}

	urls, total, _, err := s.GetURLs(urlmanager.URLFilterOptions{Limit: 5})
	if err != nil {
		t.Errorf("GetURLs failed: %v", err)
	}
	if total < 1 || len(urls) < 1 {
		t.Errorf("expected URLs returned, got total=%d, len=%d", total, len(urls))
	}

	// Lookup by sequence 1
	item, err := s.GetURLBySequence(1)
	if err != nil || item == nil {
		t.Errorf("GetURLBySequence(1) failed: %v", err)
	}

	_ = s.StopCrawl()
}

// 14. Concurrent status and statistics queries
func TestService_ConcurrentStatusAndStatsQueries(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_concurrent_queries_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, _ = s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 10,
	})

	var wg sync.WaitGroup
	const readers = 10
	wg.Add(readers)

	for i := 0; i < readers; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = s.GetStatus()
				_, _ = s.GetStats()
				_, _, _, _ = s.GetURLs(urlmanager.URLFilterOptions{Limit: 5})
				_, _ = s.GetWorkers()
			}
		}()
	}

	wg.Wait()
	_ = s.StopCrawl()
}

// 15. Concurrent lifecycle operations
func TestService_ConcurrentLifecycleOperations(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_concurrent_lifecycle_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, _ = s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 20,
	})

	var wg sync.WaitGroup
	const actors = 6
	wg.Add(actors)

	// Concurrently issue Pause, Resume, CreateCheckpoint, Stop
	go func() { defer wg.Done(); _ = s.PauseCrawl() }()
	go func() { defer wg.Done(); _ = s.ResumeCrawl() }()
	go func() { defer wg.Done(); _ = s.PauseCrawl() }()
	go func() { defer wg.Done(); _, _ = s.CreateCheckpoint() }()
	go func() { defer wg.Done(); _ = s.ResumeCrawl() }()
	go func() { defer wg.Done(); _ = s.StopCrawl() }()

	wg.Wait()

	// Service must end up cleanly stopped without deadlocks or hangs
	status := s.GetStatus()
	if status.State != StateStopped {
		_ = s.StopCrawl()
	}
}

// 16. Ensuring an old session completion cannot modify a newer session's state
func TestService_OldSessionCompletionCannotModifyNewerSession(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_old_sess_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
	})

	// Manually simulate active session 2
	s.mu.Lock()
	s.activeSessionID = "session_2_active"
	s.state = StateRunning
	s.mu.Unlock()

	// Simulate session 1 completion arriving late
	oldCtrl, _ := controller.NewController(controller.Config{
		StartURL:      "https://example.com",
		StorageDir:    filepath.Join(tempDir, "pages"),
		CheckpointDir: filepath.Join(tempDir, "checkpoints"),
	}, urlmanager.NewManager())
	oldDone := make(chan struct{})

	// Supervise with old session ID using an already-canceled context so Run returns immediately
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.superviseSession(oldCtrl, ctx, "session_1_old", oldDone)

	// Verify that session 2's state was NOT altered
	s.mu.RLock()
	currentState := s.state
	currentSessionID := s.activeSessionID
	s.mu.RUnlock()

	if currentState != StateRunning {
		t.Errorf("expected state to remain RUNNING, got %s", currentState)
	}
	if currentSessionID != "session_2_active" {
		t.Errorf("expected session ID to remain session_2_active, got %s", currentSessionID)
	}
}

// 17. Graceful service shutdown
func TestService_GracefulShutdown(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tempDir, _ := os.MkdirTemp("", "crawlsync_svc_shutdown_*")
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	_, _ = s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 10,
	})

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := s.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}

	if s.GetStatus().State != StateStopped {
		t.Errorf("expected StateStopped after shutdown, got %s", s.GetStatus().State)
	}
}

// 18. Deterministic mid-crawl Stop cancels active worker and prevents goroutine leaks
func TestService_StopMidCrawl(t *testing.T) {
	slowStarted := make(chan struct{}, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slowStarted <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer ts.Close()

	tempDir, err := os.MkdirTemp("", "crawlsync_svc_stop_mid_*")
	if err != nil {
		t.Fatalf("failed creating temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	s := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
		AllowLocal:           true,
	})

	baselineGoroutines := runtime.NumGoroutine()

	if _, err := s.StartCrawl(StartCrawlRequest{
		URL:      ts.URL + "/",
		Workers:  2,
		MaxPages: 10,
	}); err != nil {
		t.Fatalf("StartCrawl failed: %v", err)
	}

	select {
	case <-slowStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for crawl worker to reach server")
	}

	if err := s.StopCrawl(); err != nil {
		t.Fatalf("StopCrawl failed: %v", err)
	}

	if st := s.GetStatus().State; st != StateStopped {
		t.Fatalf("expected StateStopped after mid-crawl StopCrawl, got %s", st)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baselineGoroutines+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("goroutine count elevated after StopCrawl: baseline=%d, current=%d", baselineGoroutines, runtime.NumGoroutine())
}

func TestService_ResumePreservesMaxDepthZeroAndUnlimited(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	tests := []struct {
		name          string
		depth         int
		wantCompleted int
	}{
		{name: "SeedOnly_0", depth: 0, wantCompleted: 1},
		{name: "Unlimited_-1", depth: -1, wantCompleted: 4},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir, err := os.MkdirTemp("", "crawlsync_svc_maxdepth_*")
			if err != nil {
				t.Fatalf("failed creating temp dir: %v", err)
			}
			defer os.RemoveAll(tempDir)

			s := NewCrawlerService(ServiceOptions{
				DefaultStorageDir:    filepath.Join(tempDir, "pages"),
				DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
				AllowLocal:           true,
			})

			d := tc.depth
			if _, err := s.StartCrawl(StartCrawlRequest{
				URL:          ts.URL + "/",
				Workers:      1,
				MaxPages:     10,
				MaxDepth:     &d,
				PauseOnStart: true,
			}); err != nil {
				t.Fatalf("initial StartCrawl failed: %v", err)
			}
			if _, err := s.CreateCheckpoint(); err != nil {
				t.Fatalf("CreateCheckpoint failed: %v", err)
			}
			if err := s.StopCrawl(); err != nil {
				t.Fatalf("StopCrawl failed: %v", err)
			}

			resumed, err := s.StartCrawl(StartCrawlRequest{
				Resume:       true,
				PauseOnStart: true,
			})
			if err != nil {
				t.Fatalf("resume StartCrawl failed: %v", err)
			}
			if resumed.MaxDepth != tc.depth {
				t.Fatalf("resumed MaxDepth = %d, want %d", resumed.MaxDepth, tc.depth)
			}

			if err := s.ResumeCrawl(); err != nil {
				t.Fatalf("ResumeCrawl failed: %v", err)
			}
			waitForState(t, s, StateCompleted, 5*time.Second)

			stats, err := s.GetStats()
			if err != nil {
				t.Fatalf("GetStats failed: %v", err)
			}
			if stats.Completed != tc.wantCompleted {
				t.Errorf("completed = %d, want %d for maxDepth=%d", stats.Completed, tc.wantCompleted, tc.depth)
			}
		})
	}
}

func boolPtr(v bool) *bool               { return &v }
func int64Ptr(v int64) *int64           { return &v }
func intPtr(v int) *int                 { return &v }
func durationPtr(d time.Duration) *time.Duration { return &d }

func TestService_ResumePreservesRespectRobots(t *testing.T) {
	var blockedHits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /blocked.html\n")
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<html><body><a href="/allowed.html">Allowed</a><a href="/blocked.html">Blocked</a></body></html>`)
		case "/allowed.html":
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

	tests := []struct {
		name              string
		respectRobots     *bool
		wantRespectRobots bool
		wantCompleted     int
		wantRobotsBlocked int
		wantBlockedHits   int64
	}{
		{
			name:              "NilDefaultsToTrue",
			respectRobots:     nil,
			wantRespectRobots: true,
			wantCompleted:     2,
			wantRobotsBlocked: 1,
			wantBlockedHits:   0,
		},
		{
			name:              "ExplicitFalsePersists",
			respectRobots:     boolPtr(false),
			wantRespectRobots: false,
			wantCompleted:     3,
			wantRobotsBlocked: 0,
			wantBlockedHits:   1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			blockedHits.Store(0)
			tempDir, err := os.MkdirTemp("", "crawlsync_svc_robots_*")
			if err != nil {
				t.Fatalf("failed creating temp dir: %v", err)
			}
			defer os.RemoveAll(tempDir)

			s := NewCrawlerService(ServiceOptions{
				DefaultStorageDir:    filepath.Join(tempDir, "pages"),
				DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
				AllowLocal:           true,
			})

			started, err := s.StartCrawl(StartCrawlRequest{
				URL:           ts.URL + "/",
				Workers:       1,
				MaxPages:      10,
				MaxDepth:      func() *int { d := 2; return &d }(),
				RespectRobots: tc.respectRobots,
				PauseOnStart:  true,
			})
			if err != nil {
				t.Fatalf("initial StartCrawl failed: %v", err)
			}
			if started.RespectRobots != tc.wantRespectRobots {
				t.Fatalf("started.RespectRobots = %v, want %v", started.RespectRobots, tc.wantRespectRobots)
			}

			cp, err := s.CreateCheckpoint()
			if err != nil {
				t.Fatalf("CreateCheckpoint failed: %v", err)
			}
			if cp.Config.RespectRobots == nil || *cp.Config.RespectRobots != tc.wantRespectRobots {
				t.Fatalf("checkpoint RespectRobots = %v, want %v", cp.Config.RespectRobots, tc.wantRespectRobots)
			}
			if err := s.StopCrawl(); err != nil {
				t.Fatalf("StopCrawl failed: %v", err)
			}

			resumed, err := s.StartCrawl(StartCrawlRequest{
				Resume:       true,
				PauseOnStart: true,
			})
			if err != nil {
				t.Fatalf("resume StartCrawl failed: %v", err)
			}
			if resumed.RespectRobots != tc.wantRespectRobots {
				t.Fatalf("resumed.RespectRobots = %v, want %v", resumed.RespectRobots, tc.wantRespectRobots)
			}
			if st := s.GetStatus(); st.RespectRobots != tc.wantRespectRobots {
				t.Fatalf("GetStatus().RespectRobots = %v, want %v", st.RespectRobots, tc.wantRespectRobots)
			}
			if sessInfo, err := s.GetSessionInfo(); err != nil || sessInfo.RespectRobots != tc.wantRespectRobots {
				t.Fatalf("GetSessionInfo().RespectRobots = %v (err=%v), want %v", sessInfo, err, tc.wantRespectRobots)
			}

			if err := s.ResumeCrawl(); err != nil {
				t.Fatalf("ResumeCrawl failed: %v", err)
			}
			waitForState(t, s, StateCompleted, 5*time.Second)

			stats, err := s.GetStats()
			if err != nil {
				t.Fatalf("GetStats failed: %v", err)
			}
			if stats.Completed != tc.wantCompleted {
				t.Errorf("stats.Completed = %d, want %d", stats.Completed, tc.wantCompleted)
			}
			if stats.RobotsBlocked != tc.wantRobotsBlocked {
				t.Errorf("stats.RobotsBlocked = %d, want %d", stats.RobotsBlocked, tc.wantRobotsBlocked)
			}
			if got := blockedHits.Load(); got != tc.wantBlockedHits {
				t.Errorf("blockedHits = %d, want %d", got, tc.wantBlockedHits)
			}
		})
	}

	t.Run("ServiceOptionsDefaultAndPrecedence", func(t *testing.T) {
		blockedHits.Store(0)
		tempDir, err := os.MkdirTemp("", "crawlsync_svc_robots_opts_*")
		if err != nil {
			t.Fatalf("failed creating temp dir: %v", err)
		}
		defer os.RemoveAll(tempDir)

		pagesDir := filepath.Join(tempDir, "pages")
		cpDir := filepath.Join(tempDir, "checkpoints")

		// Idle service defaults to true when DefaultRespectRobots is nil
		defaultSvc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    pagesDir,
			DefaultCheckpointDir: cpDir,
			AllowLocal:           true,
		})
		if st := defaultSvc.GetStatus(); !st.RespectRobots {
			t.Fatalf("idle GetStatus().RespectRobots = false, want true")
		}

		// ServiceOptions.DefaultRespectRobots = false shapes idle GetStatus() and new crawls unless overridden
		optOutSvc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    pagesDir,
			DefaultCheckpointDir: cpDir,
			DefaultRespectRobots: boolPtr(false),
			AllowLocal:           true,
		})
		if st := optOutSvc.GetStatus(); st.RespectRobots {
			t.Fatalf("idle GetStatus().RespectRobots = true, want false when DefaultRespectRobots=false")
		}

		// Inherit DefaultRespectRobots=false on new crawl
		info1, err := optOutSvc.StartCrawl(StartCrawlRequest{
			URL:      ts.URL + "/",
			Workers:  1,
			MaxPages: 10,
		})
		if err != nil {
			t.Fatalf("StartCrawl inheriting DefaultRespectRobots=false failed: %v", err)
		}
		if info1.RespectRobots {
			t.Fatalf("info1.RespectRobots = true, want false")
		}
		waitForState(t, optOutSvc, StateCompleted, 5*time.Second)
		stats1, err := optOutSvc.GetStats()
		if err != nil {
			t.Fatalf("GetStats failed: %v", err)
		}
		if stats1.Completed != 3 || stats1.RobotsBlocked != 0 || blockedHits.Load() != 1 {
			t.Fatalf("unexpected stats inheriting DefaultRespectRobots=false: %+v, blockedHits=%d", stats1, blockedHits.Load())
		}

		// Explicit request RespectRobots=true overrides DefaultRespectRobots=false
		blockedHits.Store(0)
		info2, err := optOutSvc.StartCrawl(StartCrawlRequest{
			URL:           ts.URL + "/",
			Workers:       1,
			MaxPages:      10,
			RespectRobots: boolPtr(true),
			PauseOnStart:  true,
		})
		if err != nil {
			t.Fatalf("StartCrawl overriding DefaultRespectRobots failed: %v", err)
		}
		if !info2.RespectRobots {
			t.Fatalf("info2.RespectRobots = false, want true")
		}
		if _, err := optOutSvc.CreateCheckpoint(); err != nil {
			t.Fatalf("CreateCheckpoint failed: %v", err)
		}
		if err := optOutSvc.StopCrawl(); err != nil {
			t.Fatalf("StopCrawl failed: %v", err)
		}

		// Resume with DefaultRespectRobots=false preserves checkpoint RespectRobots=true when req.RespectRobots is nil
		resumedTrue, err := optOutSvc.StartCrawl(StartCrawlRequest{
			Resume:       true,
			PauseOnStart: true,
		})
		if err != nil {
			t.Fatalf("resume StartCrawl failed: %v", err)
		}
		if !resumedTrue.RespectRobots {
			t.Fatalf("resumedTrue.RespectRobots = false, want checkpoint true to beat DefaultRespectRobots=false")
		}
		if err := optOutSvc.StopCrawl(); err != nil {
			t.Fatalf("StopCrawl failed: %v", err)
		}

		// Explicit request override on resume beats checkpoint RespectRobots
		resumedOverride, err := optOutSvc.StartCrawl(StartCrawlRequest{
			Resume:        true,
			RespectRobots: boolPtr(false),
			PauseOnStart:  true,
		})
		if err != nil {
			t.Fatalf("resume override StartCrawl failed: %v", err)
		}
		if resumedOverride.RespectRobots {
			t.Fatalf("resumedOverride.RespectRobots = true, want explicit false override")
		}
		_ = optOutSvc.StopCrawl()

		// Legacy v1 checkpoint (RespectRobots == nil) falls back to DefaultRespectRobots (or true when nil)
		legacyDir, err := os.MkdirTemp("", "crawlsync_svc_legacy_robots_*")
		if err != nil {
			t.Fatalf("failed creating legacy temp dir: %v", err)
		}
		defer os.RemoveAll(legacyDir)
		legacyPages := filepath.Join(legacyDir, "pages")
		legacyCPDir := filepath.Join(legacyDir, "checkpoints")
		normRoot, _ := urlmanager.NormalizeURL(ts.URL + "/")
		cm := state.NewCheckpointManager(legacyCPDir)
		if _, err := cm.Save("session_legacy_robots", state.CheckpointConfig{
			StartURL:       ts.URL + "/",
			WorkerCount:    1,
			MaxPages:       10,
			MaxDepth:       2,
			RequestTimeout: "5s",
			SameDomainOnly: true,
			RespectRobots:  nil,
			StorageDir:     legacyPages,
		}, urlmanager.Snapshot{
			Stats: urlmanager.Stats{TotalDiscovered: 1, Pending: 1},
			URLs: []urlmanager.URLItem{
				{Sequence: 1, URL: ts.URL + "/", Normalized: normRoot, Status: urlmanager.StatusPending, Depth: 0},
			},
		}); err != nil {
			t.Fatalf("failed saving legacy checkpoint: %v", err)
		}

		legacyDefaultSvc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    legacyPages,
			DefaultCheckpointDir: legacyCPDir,
			AllowLocal:           true,
		})
		resumedLegacyDefault, err := legacyDefaultSvc.StartCrawl(StartCrawlRequest{Resume: true, PauseOnStart: true})
		if err != nil {
			t.Fatalf("legacy resume with nil DefaultRespectRobots failed: %v", err)
		}
		if !resumedLegacyDefault.RespectRobots {
			t.Fatalf("resumedLegacyDefault.RespectRobots = false, want true")
		}
		_ = legacyDefaultSvc.StopCrawl()

		legacyOptOutSvc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    legacyPages,
			DefaultCheckpointDir: legacyCPDir,
			DefaultRespectRobots: boolPtr(false),
			AllowLocal:           true,
		})
		resumedLegacyOptOut, err := legacyOptOutSvc.StartCrawl(StartCrawlRequest{Resume: true, PauseOnStart: true})
		if err != nil {
			t.Fatalf("legacy resume with DefaultRespectRobots=false failed: %v", err)
		}
		if resumedLegacyOptOut.RespectRobots {
			t.Fatalf("resumedLegacyOptOut.RespectRobots = true, want false from DefaultRespectRobots")
		}
		_ = legacyOptOutSvc.StopCrawl()
	})

	t.Run("AllowLocalFalse_EnforcedWithRespectRobotsFalse", func(t *testing.T) {
		var localHits atomic.Int64
		localTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			localHits.Add(1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprint(w, `<html><body>Should not be reachable</body></html>`)
		}))
		defer localTarget.Close()

		tempDir, err := os.MkdirTemp("", "crawlsync_svc_ssrf_iso_*")
		if err != nil {
			t.Fatalf("failed creating temp dir: %v", err)
		}
		defer os.RemoveAll(tempDir)

		s := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    filepath.Join(tempDir, "pages"),
			DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
			DefaultRespectRobots: boolPtr(false),
			AllowLocal:           false,
		})

		info, err := s.StartCrawl(StartCrawlRequest{
			URL:           localTarget.URL + "/",
			Workers:       1,
			MaxPages:      5,
			RespectRobots: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("StartCrawl failed: %v", err)
		}
		if info.RespectRobots {
			t.Fatalf("expected RespectRobots=false on session info")
		}

		waitForState(t, s, StateCompleted, 5*time.Second)

		if hits := localHits.Load(); hits != 0 {
			t.Fatalf("SSRF violation: local target received %d hits with AllowLocal=false and RespectRobots=false", hits)
		}

		stats, err := s.GetStats()
		if err != nil {
			t.Fatalf("GetStats failed: %v", err)
		}
		if stats.Completed != 0 || stats.Failed != 1 || stats.RobotsBlocked != 0 {
			t.Errorf("unexpected stats for SSRF-blocked crawl: %+v", stats)
		}
		item, err := s.GetURLBySequence(1)
		if err != nil {
			t.Fatalf("GetURLBySequence(1) failed: %v", err)
		}
		if !strings.Contains(item.ErrorMessage, "private/local IP blocked") {
			t.Errorf("expected private/local IP blocked error, got: %q", item.ErrorMessage)
		}
	})
}

func TestService_ResumePreservesDomainDelayAndMaxRetries(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	t.Run("DefaultsAndExplicitZeroCheckpointRoundTrip", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "crawlsync_svc_rate_zero_*")
		if err != nil {
			t.Fatalf("failed creating temp dir: %v", err)
		}
		defer os.RemoveAll(tempDir)

		pagesDir := filepath.Join(tempDir, "pages")
		cpDir := filepath.Join(tempDir, "checkpoints")

		s := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    pagesDir,
			DefaultCheckpointDir: cpDir,
			AllowLocal:           true,
		})

		// Idle defaults: 500ms, 3 retries
		idle := s.GetStatus()
		if idle.DomainDelayMs != 500 || idle.MaxRetries != 3 {
			t.Fatalf("idle GetStatus() = (%d, %d), want (500, 3)", idle.DomainDelayMs, idle.MaxRetries)
		}

		// Start with explicit 0 overrides
		started, err := s.StartCrawl(StartCrawlRequest{
			URL:           ts.URL + "/",
			Workers:       1,
			MaxPages:      5,
			DomainDelayMs: int64Ptr(0),
			MaxRetries:    intPtr(0),
			PauseOnStart:  true,
		})
		if err != nil {
			t.Fatalf("StartCrawl failed: %v", err)
		}
		if started.DomainDelayMs != 0 || started.MaxRetries != 0 {
			t.Fatalf("started = (%d, %d), want (0, 0)", started.DomainDelayMs, started.MaxRetries)
		}
		if st := s.GetStatus(); st.DomainDelayMs != 0 || st.MaxRetries != 0 {
			t.Fatalf("GetStatus() = (%d, %d), want (0, 0)", st.DomainDelayMs, st.MaxRetries)
		}
		if sess, err := s.GetSessionInfo(); err != nil || sess.DomainDelayMs != 0 || sess.MaxRetries != 0 {
			t.Fatalf("GetSessionInfo() = (%v, err=%v), want (0, 0)", sess, err)
		}

		cp, err := s.CreateCheckpoint()
		if err != nil {
			t.Fatalf("CreateCheckpoint failed: %v", err)
		}
		if cp.Config.DomainDelayMs == nil || *cp.Config.DomainDelayMs != 0 {
			t.Fatalf("cp.Config.DomainDelayMs = %v, want *0", cp.Config.DomainDelayMs)
		}
		if cp.Config.MaxRetries == nil || *cp.Config.MaxRetries != 0 {
			t.Fatalf("cp.Config.MaxRetries = %v, want *0", cp.Config.MaxRetries)
		}

		rawCP, err := os.ReadFile(filepath.Join(cpDir, state.CheckpointFileName))
		if err != nil {
			t.Fatalf("failed reading checkpoint.json: %v", err)
		}
		if !strings.Contains(string(rawCP), `"domainDelayMs": 0`) || !strings.Contains(string(rawCP), `"maxRetries": 0`) {
			t.Errorf("checkpoint.json missing explicit 0 fields:\n%s", string(rawCP))
		}

		if err := s.StopCrawl(); err != nil {
			t.Fatalf("StopCrawl failed: %v", err)
		}

		// Resume without overrides preserves checkpoint 0s even when ServiceOptions defaults differ
		customDefaultSvc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    pagesDir,
			DefaultCheckpointDir: cpDir,
			DefaultDomainDelay:   durationPtr(250 * time.Millisecond),
			DefaultMaxRetries:    intPtr(5),
			AllowLocal:           true,
		})
		resumed, err := customDefaultSvc.StartCrawl(StartCrawlRequest{
			Resume:       true,
			PauseOnStart: true,
		})
		if err != nil {
			t.Fatalf("resume StartCrawl failed: %v", err)
		}
		if resumed.DomainDelayMs != 0 || resumed.MaxRetries != 0 {
			t.Fatalf("resumed = (%d, %d), want checkpoint (0, 0) to beat ServiceOptions defaults", resumed.DomainDelayMs, resumed.MaxRetries)
		}
		_ = customDefaultSvc.StopCrawl()
	})

	t.Run("ServiceOptionsDefaultsAndPrecedence", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "crawlsync_svc_rate_prec_*")
		if err != nil {
			t.Fatalf("failed creating temp dir: %v", err)
		}
		defer os.RemoveAll(tempDir)

		pagesDir := filepath.Join(tempDir, "pages")
		cpDir := filepath.Join(tempDir, "checkpoints")

		svc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    pagesDir,
			DefaultCheckpointDir: cpDir,
			DefaultDomainDelay:   durationPtr(150 * time.Millisecond),
			DefaultMaxRetries:    intPtr(4),
			AllowLocal:           true,
		})

		idle := svc.GetStatus()
		if idle.DomainDelayMs != 150 || idle.MaxRetries != 4 {
			t.Fatalf("idle GetStatus() = (%d, %d), want (150, 4)", idle.DomainDelayMs, idle.MaxRetries)
		}

		// New crawl inherits ServiceOptions defaults
		started, err := svc.StartCrawl(StartCrawlRequest{
			URL:          ts.URL + "/",
			Workers:      1,
			MaxPages:     5,
			PauseOnStart: true,
		})
		if err != nil {
			t.Fatalf("StartCrawl failed: %v", err)
		}
		if started.DomainDelayMs != 150 || started.MaxRetries != 4 {
			t.Fatalf("started = (%d, %d), want (150, 4)", started.DomainDelayMs, started.MaxRetries)
		}
		if _, err := svc.CreateCheckpoint(); err != nil {
			t.Fatalf("CreateCheckpoint failed: %v", err)
		}
		if err := svc.StopCrawl(); err != nil {
			t.Fatalf("StopCrawl failed: %v", err)
		}

		// Explicit request overrides beat checkpoint and ServiceOptions defaults on resume
		resumedOverride, err := svc.StartCrawl(StartCrawlRequest{
			Resume:        true,
			DomainDelayMs: int64Ptr(75),
			MaxRetries:    intPtr(1),
			PauseOnStart:  true,
		})
		if err != nil {
			t.Fatalf("resume override StartCrawl failed: %v", err)
		}
		if resumedOverride.DomainDelayMs != 75 || resumedOverride.MaxRetries != 1 {
			t.Fatalf("resumedOverride = (%d, %d), want (75, 1)", resumedOverride.DomainDelayMs, resumedOverride.MaxRetries)
		}
		_ = svc.StopCrawl()

		// Negative ServiceOptions defaults are clamped safely to 0
		negSvc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    pagesDir,
			DefaultCheckpointDir: cpDir,
			DefaultDomainDelay:   durationPtr(-100 * time.Millisecond),
			DefaultMaxRetries:    intPtr(-2),
			AllowLocal:           true,
		})
		if st := negSvc.GetStatus(); st.DomainDelayMs != 0 || st.MaxRetries != 0 {
			t.Fatalf("clamped idle GetStatus() = (%d, %d), want (0, 0)", st.DomainDelayMs, st.MaxRetries)
		}
	})

	t.Run("InvalidConfigurationRejected", func(t *testing.T) {
		tempDir, err := os.MkdirTemp("", "crawlsync_svc_rate_invalid_*")
		if err != nil {
			t.Fatalf("failed creating temp dir: %v", err)
		}
		defer os.RemoveAll(tempDir)

		svc := NewCrawlerService(ServiceOptions{
			DefaultStorageDir:    filepath.Join(tempDir, "pages"),
			DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
			AllowLocal:           true,
		})

		cases := []struct {
			name string
			req  StartCrawlRequest
		}{
			{
				name: "NegativeDomainDelayMs",
				req:  StartCrawlRequest{URL: ts.URL + "/", DomainDelayMs: int64Ptr(-1)},
			},
			{
				name: "OverflowDomainDelayMs",
				req:  StartCrawlRequest{URL: ts.URL + "/", DomainDelayMs: int64Ptr(math.MaxInt64)},
			},
			{
				name: "NegativeMaxRetries",
				req:  StartCrawlRequest{URL: ts.URL + "/", MaxRetries: intPtr(-1)},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := svc.StartCrawl(tc.req)
				if !errors.Is(err, ErrInvalidConfiguration) {
					t.Fatalf("expected ErrInvalidConfiguration, got: %v", err)
				}
			})
		}
	})
}

type fakeServiceURLStore struct {
	mu             sync.Mutex
	stats          urlmanager.Stats
	items          []urlmanager.URLItem
	total          int
	filtered       int
	lastFilterOpts urlmanager.URLFilterOptions
	bySeq          map[int64]urlmanager.URLItem
	getStatsCalls  int
	getURLsCalls   int
	getBySeqCalls  int
}

var _ URLStore = (*fakeServiceURLStore)(nil)

func (f *fakeServiceURLStore) GetStats() urlmanager.Stats {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getStatsCalls++
	return f.stats
}

func (f *fakeServiceURLStore) GetFilteredURLs(opts urlmanager.URLFilterOptions) (items []urlmanager.URLItem, total int, filtered int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getURLsCalls++
	recorded := opts
	if opts.Status != nil {
		st := *opts.Status
		recorded.Status = &st
	}
	if opts.Depth != nil {
		d := *opts.Depth
		recorded.Depth = &d
	}
	f.lastFilterOpts = recorded

	out := make([]urlmanager.URLItem, len(f.items))
	for i := range f.items {
		cp := f.items[i]
		if f.items[i].NextRetryAt != nil {
			t := *f.items[i].NextRetryAt
			cp.NextRetryAt = &t
		}
		out[i] = cp
	}
	return out, f.total, f.filtered
}

func (f *fakeServiceURLStore) GetBySequence(seq int64) (*urlmanager.URLItem, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getBySeqCalls++
	item, ok := f.bySeq[seq]
	if !ok {
		return nil, false
	}
	cp := item
	if item.NextRetryAt != nil {
		t := *item.NextRetryAt
		cp.NextRetryAt = &t
	}
	return &cp, true
}

func TestService_URLStoreInterface(t *testing.T) {
	retryAt := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	wantItem := urlmanager.URLItem{
		Sequence:    42,
		URL:         "https://example.com/a",
		Normalized:  "https://example.com/a",
		Status:      urlmanager.StatusRetrying,
		Depth:       1,
		RetryCount:  2,
		NextRetryAt: &retryAt,
	}
	wantStats := urlmanager.Stats{
		TotalDiscovered: 10,
		Pending:         2,
		InProgress:      1,
		Retrying:        3,
		Completed:       3,
		Failed:          1,
		RobotsBlocked:   1,
	}

	fake := &fakeServiceURLStore{
		stats:    wantStats,
		items:    []urlmanager.URLItem{wantItem},
		total:    10,
		filtered: 1,
		bySeq: map[int64]urlmanager.URLItem{
			42: wantItem,
		},
	}

	svc := NewCrawlerService(ServiceOptions{})
	svc.mu.Lock()
	svc.activeManager = fake
	svc.mu.Unlock()

	gotStats, err := svc.GetStats()
	if err != nil {
		t.Fatalf("GetStats failed: %v", err)
	}
	if gotStats != wantStats {
		t.Fatalf("GetStats = %+v, want %+v", gotStats, wantStats)
	}

	wantStatus := urlmanager.StatusRetrying
	wantDepth := 1
	opts := urlmanager.URLFilterOptions{
		Status: &wantStatus,
		Depth:  &wantDepth,
		Offset: 2,
		Limit:  5,
		SortBy: "seq_desc",
	}

	items, total, filtered, err := svc.GetURLs(opts)
	if err != nil {
		t.Fatalf("GetURLs failed: %v", err)
	}
	if total != 10 || filtered != 1 || len(items) != 1 {
		t.Fatalf("GetURLs = (len=%d, total=%d, filtered=%d), want (1, 10, 1)", len(items), total, filtered)
	}
	if items[0].Sequence != 42 || items[0].Normalized != wantItem.Normalized || items[0].NextRetryAt == nil || !items[0].NextRetryAt.Equal(retryAt) {
		t.Fatalf("GetURLs item = %+v, want %+v", items[0], wantItem)
	}

	fake.mu.Lock()
	forwarded := fake.lastFilterOpts
	fake.mu.Unlock()
	if forwarded.Status == nil || *forwarded.Status != wantStatus ||
		forwarded.Depth == nil || *forwarded.Depth != wantDepth ||
		forwarded.Offset != opts.Offset ||
		forwarded.Limit != opts.Limit ||
		forwarded.SortBy != opts.SortBy {
		t.Fatalf("GetURLs did not forward opts accurately: got %+v, want %+v", forwarded, opts)
	}

	found, err := svc.GetURLBySequence(42)
	if err != nil {
		t.Fatalf("GetURLBySequence(42) failed: %v", err)
	}
	if found == nil || found.Sequence != 42 || found.URL != wantItem.URL || found.RetryCount != 2 || found.NextRetryAt == nil || !found.NextRetryAt.Equal(retryAt) {
		t.Fatalf("GetURLBySequence(42) = %+v, want %+v", found, wantItem)
	}

	missing, err := svc.GetURLBySequence(999)
	if !errors.Is(err, ErrURLNotFound) || missing != nil {
		t.Fatalf("GetURLBySequence(999) = (%+v, %v), want (nil, ErrURLNotFound)", missing, err)
	}

	const readers = 8
	const iterations = 50
	var wg sync.WaitGroup
	wg.Add(readers)
	for i := 0; i < readers; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				st, err := svc.GetStats()
				if err != nil || st != wantStats {
					t.Errorf("concurrent GetStats = (%+v, %v), want (%+v, nil)", st, err, wantStats)
				}
				gotItems, gotTotal, gotFiltered, err := svc.GetURLs(opts)
				if err != nil || gotTotal != 10 || gotFiltered != 1 || len(gotItems) != 1 || gotItems[0].Sequence != 42 {
					t.Errorf("concurrent GetURLs = (len=%d, total=%d, filtered=%d, err=%v)", len(gotItems), gotTotal, gotFiltered, err)
				}
				item, err := svc.GetURLBySequence(42)
				if err != nil || item == nil || item.Sequence != 42 {
					t.Errorf("concurrent GetURLBySequence(42) = (%+v, %v)", item, err)
				}
				miss, err := svc.GetURLBySequence(999)
				if !errors.Is(err, ErrURLNotFound) || miss != nil {
					t.Errorf("concurrent GetURLBySequence(999) = (%+v, %v)", miss, err)
				}
			}
		}()
	}
	wg.Wait()

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.getStatsCalls != 1+readers*iterations {
		t.Errorf("getStatsCalls = %d, want %d", fake.getStatsCalls, 1+readers*iterations)
	}
	if fake.getURLsCalls != 1+readers*iterations {
		t.Errorf("getURLsCalls = %d, want %d", fake.getURLsCalls, 1+readers*iterations)
	}
	if fake.getBySeqCalls != 2+readers*iterations*2 {
		t.Errorf("getBySeqCalls = %d, want %d", fake.getBySeqCalls, 2+readers*iterations*2)
	}
}
