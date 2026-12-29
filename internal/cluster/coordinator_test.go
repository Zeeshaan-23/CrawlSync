package cluster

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

	"crawlsync/internal/controller"
	"crawlsync/internal/fetcher"
	"crawlsync/internal/urlmanager"
)

func boolPtr(v bool) *bool               { return &v }
func durPtr(d time.Duration) *time.Duration { return &d }
func intPtr(v int) *int                  { return &v }

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(start time.Time) *fakeClock {
	return &fakeClock{now: start}
}

func (fc *fakeClock) Now() time.Time {
	fc.mu.Lock()
	defer fc.mu.Unlock()
	return fc.now
}

func (fc *fakeClock) Advance(d time.Duration) {
	fc.mu.Lock()
	fc.now = fc.now.Add(d)
	fc.mu.Unlock()
}

type spyPageStore struct {
	mu        sync.Mutex
	calls     int
	savedURLs []string
	onSave    func(pageURL string, body []byte) (string, error)
}

func (s *spyPageStore) Save(pageURL string, body []byte) (string, error) {
	if s.onSave != nil {
		path, err := s.onSave(pageURL, body)
		s.mu.Lock()
		s.calls++
		s.savedURLs = append(s.savedURLs, pageURL)
		s.mu.Unlock()
		return path, err
	}
	s.mu.Lock()
	s.calls++
	s.savedURLs = append(s.savedURLs, pageURL)
	s.mu.Unlock()
	return filepath.Join("spy", "page.html"), nil
}

func (s *spyPageStore) Read(savedPath string) ([]byte, error) {
	return nil, errors.New("not implemented")
}

func (s *spyPageStore) Validate(savedPath string) (string, error) {
	return savedPath, nil
}

func (s *spyPageStore) CallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func startTestSession(t *testing.T, coord *Coordinator, cfg controller.Config, mgr *urlmanager.Manager) (*SessionRunner, context.CancelFunc, <-chan error) {
	t.Helper()
	runner, err := coord.AttachSession(cfg, mgr)
	if err != nil {
		t.Fatalf("AttachSession failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runner.Run(ctx)
	}()
	return runner, cancel, done
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, desc)
}

func TestCoordinator_RegisterAndHeartbeat(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:          10 * time.Second,
		HeartbeatInterval: 3 * time.Second,
		ReaperInterval:    50 * time.Millisecond,
		NowFunc:           clk.Now,
		AllowLocal:        true,
	})

	if _, err := coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "bad id", Concurrency: 2}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for bad worker_id, got %v", err)
	}
	if _, err := coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 0}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for concurrency 0, got %v", err)
	}
	if _, err := coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 65}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for concurrency 65, got %v", err)
	}
	if _, err := coord.Heartbeat("missing-w", HeartbeatRequest{}); !errors.Is(err, ErrWorkerNotFound) {
		t.Fatalf("expected ErrWorkerNotFound, got %v", err)
	}

	reg, err := coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "worker-1", Concurrency: 4})
	if err != nil {
		t.Fatalf("RegisterWorker failed: %v", err)
	}
	if reg.LeaseTTLMs != 10000 || reg.HeartbeatIntervalMs != 3000 {
		t.Fatalf("unexpected register timings: %+v", reg)
	}

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	runner, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:      "http://example.com/",
		MaxPages:      10,
		MaxDepth:      1,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed enqueued", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "worker-1", MaxTasks: 1})
	if err != nil || len(claim.Tasks) != 1 {
		t.Fatalf("expected 1 leased task, got %d (err=%v)", len(claim.Tasks), err)
	}

	// Renew while active (before expiry).
	clk.Advance(5 * time.Second)
	hb, err := coord.Heartbeat("worker-1", HeartbeatRequest{LeaseIDs: []string{claim.Tasks[0].LeaseID}})
	if err != nil {
		t.Fatalf("Heartbeat failed: %v", err)
	}
	if hb.RenewedLeases != 1 {
		t.Fatalf("expected RenewedLeases=1, got %d", hb.RenewedLeases)
	}
	if hb.SessionID != runner.SessionID() {
		t.Fatalf("expected SessionID %q, got %q", runner.SessionID(), hb.SessionID)
	}

	// Advance past renewed expiry; Heartbeat must NOT resurrect expired lease.
	clk.Advance(11 * time.Second)
	hb2, err := coord.Heartbeat("worker-1", HeartbeatRequest{LeaseIDs: []string{claim.Tasks[0].LeaseID}})
	if err != nil {
		t.Fatalf("second Heartbeat failed: %v", err)
	}
	if hb2.RenewedLeases != 0 {
		t.Fatalf("expired lease must not be resurrected; got RenewedLeases=%d", hb2.RenewedLeases)
	}
}

func TestCoordinator_ClaimFrontierAndRobots(t *testing.T) {
	var robotsHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robotsHits.Add(1)
			time.Sleep(50 * time.Millisecond)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nCrawl-delay: 1\nDisallow: /private\n"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>ok</body></html>"))
	}))
	defer srv.Close()

	clk := newFakeClock(time.Now())
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       30 * time.Second,
		ReaperInterval: 5 * time.Second,
		NowFunc:        clk.Now,
		AllowLocal:     true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 4})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w2", Concurrency: 4})

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	_, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:       srv.URL + "/private",
		MaxPages:       10,
		MaxDepth:       1,
		StorageDir:     filepath.Join(dir, "pages"),
		CheckpointDir:  filepath.Join(dir, "cp"),
		SameDomainOnly: true,
		AllowLocal:     true,
		RespectRobots:  boolPtr(true),
		DomainDelay:    durPtr(0),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	// Enqueue an additional allowed URL under coordinator lock so both workers contend on /robots.txt.
	allowedURL := srv.URL + "/allowed"
	coord.mu.Lock()
	if ok, norm, err := coord.urlStore.TrySchedule(allowedURL, 0); err == nil && ok {
		coord.frontier.Enqueue(controller.Job{URL: norm, Depth: 0}, clk.Now())
	}
	coord.mu.Unlock()

	var wg sync.WaitGroup
	var mu sync.Mutex
	var claimed []LeasedTask
	for _, wid := range []string{"w1", "w2"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			resp, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: id, MaxTasks: 2})
			if err != nil {
				t.Errorf("ClaimTasks(%s) failed: %v", id, err)
				return
			}
			mu.Lock()
			claimed = append(claimed, resp.Tasks...)
			mu.Unlock()
		}(wid)
	}
	wg.Wait()

	if hits := robotsHits.Load(); hits != 1 {
		t.Fatalf("expected exactly 1 /robots.txt fetch due to singleflight, got %d", hits)
	}

	privateItem, ok := mgr.GetStatus(srv.URL + "/private")
	if !ok || privateItem.Status != urlmanager.StatusFailed {
		t.Fatalf("expected /private to be marked failed, got %+v (ok=%v)", privateItem, ok)
	}
	if !strings.HasPrefix(privateItem.ErrorMessage, urlmanager.RobotsBlockedErrorPrefix) {
		t.Fatalf("expected robots block prefix, got %q", privateItem.ErrorMessage)
	}

	// Verify Crawl-delay pacing: enqueue another allowed URL immediately and confirm PollAfterMs > 0.
	secondAllowed := srv.URL + "/allowed2"
	coord.mu.Lock()
	if ok, norm, err := coord.urlStore.TrySchedule(secondAllowed, 0); err == nil && ok {
		coord.frontier.Enqueue(controller.Job{URL: norm, Depth: 0}, clk.Now())
	}
	coord.mu.Unlock()

	paceResp, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil {
		t.Fatalf("pacing ClaimTasks failed: %v", err)
	}
	if len(claimed) == 1 && len(paceResp.Tasks) == 0 && paceResp.PollAfterMs <= 0 {
		t.Fatalf("expected PollAfterMs > 0 during Crawl-delay pacing, got %+v", paceResp)
	}
}

func TestCoordinator_AckFencingPersistenceAndLinks(t *testing.T) {
	clk := newFakeClock(time.Now())
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       10 * time.Second,
		ReaperInterval: 5 * time.Second,
		NowFunc:        clk.Now,
		AllowLocal:     false,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 2})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w2", Concurrency: 2})

	dir := t.TempDir()
	pagesDir := filepath.Join(dir, "pages")
	mgr := urlmanager.NewManager()
	runner, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:       "http://example.com/",
		MaxPages:       3,
		MaxDepth:       1,
		StorageDir:     pagesDir,
		CheckpointDir:  filepath.Join(dir, "cp"),
		SameDomainOnly: true,
		AllowLocal:     false,
		RespectRobots:  boolPtr(false),
		DomainDelay:    durPtr(0),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(claim.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d (err=%v)", len(claim.Tasks), err)
	}
	task := claim.Tasks[0]

	// Oversized body, too many links, and overlong link must be rejected.
	if _, err := coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
		WorkerID:  "w1",
		SessionID: task.SessionID,
		Outcome:   OutcomeCompleted,
		Body:      make([]byte, fetcher.DefaultMaxBodySize+1),
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for oversized body, got %v", err)
	}
	tooManyLinks := make([]string, MaxAckLinks+1)
	if _, err := coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
		WorkerID:  "w1",
		SessionID: task.SessionID,
		Outcome:   OutcomeCompleted,
		Links:     tooManyLinks,
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for too many links, got %v", err)
	}
	if _, err := coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
		WorkerID:  "w1",
		SessionID: task.SessionID,
		Outcome:   OutcomeCompleted,
		Links:     []string{"http://example.com/" + strings.Repeat("x", MaxLinkLength)},
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for overlong link, got %v", err)
	}

	// Fencing checks: wrong worker, wrong session, unknown lease.
	if _, err := coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
		WorkerID:  "w2",
		SessionID: task.SessionID,
		Outcome:   OutcomeCompleted,
	}); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict for wrong worker, got %v", err)
	}
	if _, err := coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
		WorkerID:  "w1",
		SessionID: "wrong-session",
		Outcome:   OutcomeCompleted,
	}); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict for wrong session, got %v", err)
	}
	if _, err := coord.AckTask(context.Background(), "nonexistent", TaskAckRequest{
		WorkerID:  "w1",
		SessionID: runner.SessionID(),
		Outcome:   OutcomeCompleted,
	}); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict for nonexistent lease, got %v", err)
	}

	// Valid ACK persists body strictly via pageStore.Save and filters links by SameDomainOnly, SSRF, scheme, and MaxPages (3).
	html := []byte("<html><body>hello coordinator</body></html>")
	ackResp, err := coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
		WorkerID:    "w1",
		SessionID:   task.SessionID,
		Outcome:     OutcomeCompleted,
		StatusCode:  200,
		DurationMs:  42,
		ContentType: "text/html",
		Body:        html,
		Links: []string{
			"http://other.com/blocked",
			"http://127.0.0.1/ssrf",
			"http://169.254.169.254/latest/meta-data",
			"javascript:alert(1)",
			"http://example.com/p1",
			"http://example.com/p2",
			"http://example.com/p3-over-maxpages",
		},
	})
	if err != nil {
		t.Fatalf("valid AckTask failed: %v", err)
	}
	if ackResp.AcceptedLinks != 2 {
		t.Fatalf("expected 2 accepted links (capped by MaxPages=3), got %d", ackResp.AcceptedLinks)
	}

	// Duplicate ACK must fail with ErrLeaseConflict.
	if _, err := coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
		WorkerID:  "w1",
		SessionID: task.SessionID,
		Outcome:   OutcomeCompleted,
		Body:      html,
	}); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict on duplicate ACK, got %v", err)
	}

	seedItem, ok := mgr.GetStatus("http://example.com/")
	if !ok || seedItem.Status != urlmanager.StatusCompleted || seedItem.SavedPath == "" {
		t.Fatalf("expected seed completed with SavedPath, got %+v", seedItem)
	}
	savedBytes, err := os.ReadFile(seedItem.SavedPath)
	if err != nil || string(savedBytes) != string(html) {
		t.Fatalf("saved HTML mismatch: err=%v got=%q", err, string(savedBytes))
	}
}

func TestCoordinator_NackShutdownAndRetry(t *testing.T) {
	clk := newFakeClock(time.Now())
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       30 * time.Second,
		ReaperInterval: 5 * time.Second,
		NowFunc:        clk.Now,
		AllowLocal:     true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 2})

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	_, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:      "http://example.com/",
		MaxPages:      10,
		MaxDepth:      1,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
		MaxRetries:    intPtr(1),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	// 1. worker_shutdown NACK must requeue without incrementing RetryCount or reclaimed_leases.
	c1, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(c1.Tasks) != 1 {
		t.Fatalf("claim 1 failed: %v len=%d", err, len(c1.Tasks))
	}
	if _, err := coord.NackTask(context.Background(), c1.Tasks[0].LeaseID, TaskNackRequest{
		WorkerID:  "w1",
		SessionID: c1.Tasks[0].SessionID,
		Reason:    ReasonWorkerShutdown,
	}); err != nil {
		t.Fatalf("shutdown NACK failed: %v", err)
	}
	item, _ := mgr.GetStatus("http://example.com/")
	if item.Status != urlmanager.StatusPending || item.RetryCount != 0 {
		t.Fatalf("expected pending with RetryCount=0 after shutdown NACK, got %+v", item)
	}
	if st := coord.ClusterStatus(); st.ReclaimedLeases != 0 {
		t.Fatalf("expected ReclaimedLeases=0 after shutdown NACK, got %d", st.ReclaimedLeases)
	}

	// 2. retryable_error with Retry-After within cap schedules retrying + cooldown.
	c2, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(c2.Tasks) != 1 {
		t.Fatalf("claim 2 failed: %v len=%d", err, len(c2.Tasks))
	}
	resp, err := coord.NackTask(context.Background(), c2.Tasks[0].LeaseID, TaskNackRequest{
		WorkerID:      "w1",
		SessionID:     c2.Tasks[0].SessionID,
		Reason:        ReasonRetryableError,
		StatusCode:    http.StatusTooManyRequests,
		Error:         "rate limited",
		RetryAfterMs:  2000,
		HasRetryAfter: true,
	})
	if err != nil || resp.Status != "retrying" {
		t.Fatalf("expected retrying NACK, got resp=%+v err=%v", resp, err)
	}

	// 3. Advance clock and claim retry; Retry-After > MaxBackoff (60s) must fail immediately.
	clk.Advance(3 * time.Second)
	c3, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(c3.Tasks) != 1 {
		t.Fatalf("claim 3 failed: %v len=%d", err, len(c3.Tasks))
	}
	resp3, err := coord.NackTask(context.Background(), c3.Tasks[0].LeaseID, TaskNackRequest{
		WorkerID:      "w1",
		SessionID:     c3.Tasks[0].SessionID,
		Reason:        ReasonRetryableError,
		StatusCode:    http.StatusServiceUnavailable,
		Error:         "maintenance",
		RetryAfterMs:  120000,
		HasRetryAfter: true,
	})
	if err != nil || resp3.Status != "failed" {
		t.Fatalf("expected failed when Retry-After exceeds max backoff, got resp=%+v err=%v", resp3, err)
	}
	item, _ = mgr.GetStatus("http://example.com/")
	if item.Status != urlmanager.StatusFailed {
		t.Fatalf("expected StatusFailed, got %+v", item)
	}
}

func TestCoordinator_ReaperBoundedReclaims(t *testing.T) {
	clk := newFakeClock(time.Now())
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:         5 * time.Second,
		ReaperInterval:   1 * time.Hour, // Drive deterministically via reapExpired()
		MaxLeaseReclaims: DefaultMaxLeaseReclaims,
		NowFunc:          clk.Now,
		AllowLocal:       true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 1})

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	_, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:      "http://example.com/poison",
		MaxPages:      5,
		MaxDepth:      0,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	// Attempts 1..3 expire and reclaim back to pending.
	for attempt := 1; attempt <= DefaultMaxLeaseReclaims; attempt++ {
		c, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
		if err != nil || len(c.Tasks) != 1 {
			t.Fatalf("attempt %d claim failed: %v len=%d", attempt, err, len(c.Tasks))
		}
		clk.Advance(6 * time.Second)
		if n := coord.reapExpired(); n != 1 {
			t.Fatalf("attempt %d expected 1 reclaimed lease, got %d", attempt, n)
		}
		item, _ := mgr.GetStatus("http://example.com/poison")
		if item.Status != urlmanager.StatusPending {
			t.Fatalf("attempt %d expected StatusPending, got %+v", attempt, item)
		}
	}

	// Attempt 4 exceeds DefaultMaxLeaseReclaims -> transitions to StatusFailed.
	c, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(c.Tasks) != 1 {
		t.Fatalf("final claim failed: %v len=%d", err, len(c.Tasks))
	}
	clk.Advance(6 * time.Second)
	if n := coord.reapExpired(); n != 1 {
		t.Fatalf("expected final reclaim=1, got %d", n)
	}
	item, _ := mgr.GetStatus("http://example.com/poison")
	if item.Status != urlmanager.StatusFailed {
		t.Fatalf("expected poisoned URL to be marked failed after exceeding max reclaims, got %+v", item)
	}
	if st := coord.ClusterStatus(); st.ReclaimedLeases != int64(DefaultMaxLeaseReclaims+1) {
		t.Fatalf("expected ReclaimedLeases=%d, got %d", DefaultMaxLeaseReclaims+1, st.ReclaimedLeases)
	}
}

func TestCoordinator_InFlightOpsAndPauseResumeStop(t *testing.T) {
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       30 * time.Second,
		ReaperInterval: 50 * time.Millisecond,
		AllowLocal:     true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 2})

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	runner, err := coord.AttachSession(controller.Config{
		StartURL:      "http://example.com/",
		MaxPages:      5,
		MaxDepth:      0,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	if err != nil {
		t.Fatalf("AttachSession failed: %v", err)
	}

	saveStarted := make(chan struct{})
	releaseSave := make(chan struct{})
	coord.mu.Lock()
	coord.pageStore = &spyPageStore{
		onSave: func(pageURL string, body []byte) (string, error) {
			close(saveStarted)
			<-releaseSave
			return filepath.Join(dir, "pages", "index.html"), nil
		},
	}
	coord.mu.Unlock()

	runDone := make(chan error, 1)
	go func() {
		runDone <- runner.Run(context.Background())
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(claim.Tasks) != 1 {
		t.Fatalf("claim failed: %v len=%d", err, len(claim.Tasks))
	}

	// Start ACK which blocks inside pageStore.Save off-lock.
	ackDone := make(chan error, 1)
	go func() {
		_, aErr := coord.AckTask(context.Background(), claim.Tasks[0].LeaseID, TaskAckRequest{
			WorkerID:   "w1",
			SessionID:  claim.Tasks[0].SessionID,
			Outcome:    OutcomeCompleted,
			StatusCode: 200,
			Body:       []byte("<html>ok</html>"),
		})
		ackDone <- aErr
	}()

	<-saveStarted
	// ClusterStatus must still be callable without deadlocking while pageStore.Save runs.
	_ = coord.ClusterStatus()

	// SessionRunner.Run must NOT complete while inFlightOps > 0.
	select {
	case err := <-runDone:
		t.Fatalf("Run exited prematurely while pageStore.Save was in flight (err=%v)", err)
	case <-time.After(80 * time.Millisecond):
	}

	close(releaseSave)
	if err := <-ackDone; err != nil {
		t.Fatalf("AckTask failed: %v", err)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not complete after final pageStore.Save finished")
	}

	// Stop() invalidates session generation and leaves leased URL in_progress.
	mgr2 := urlmanager.NewManager()
	runner2, err := coord.AttachSession(controller.Config{
		StartURL:      "http://example.com/stop-test",
		MaxPages:      5,
		MaxDepth:      0,
		StorageDir:    filepath.Join(dir, "pages2"),
		CheckpointDir: filepath.Join(dir, "cp2"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr2)
	if err != nil {
		t.Fatalf("second AttachSession failed: %v", err)
	}
	run2Done := make(chan error, 1)
	go func() {
		run2Done <- runner2.Run(context.Background())
	}()
	waitForCondition(t, time.Second, "stop-test seed scheduled", func() bool {
		return mgr2.GetStats().TotalDiscovered == 1
	})
	c2, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(c2.Tasks) != 1 {
		t.Fatalf("stop-test claim failed: %v len=%d", err, len(c2.Tasks))
	}

	// Pause & Resume shifts retrying NextRetryAt forward.
	if err := runner2.Pause(); err != nil {
		t.Fatalf("Pause failed: %v", err)
	}
	time.Sleep(40 * time.Millisecond)
	if err := runner2.Resume(); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}

	if err := runner2.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	<-run2Done

	if _, err := coord.AckTask(context.Background(), c2.Tasks[0].LeaseID, TaskAckRequest{
		WorkerID:  "w1",
		SessionID: c2.Tasks[0].SessionID,
		Outcome:   OutcomeCompleted,
		Body:      []byte("late"),
	}); !errors.Is(err, ErrLeaseConflict) {
		t.Fatalf("expected ErrLeaseConflict for late ACK after Stop, got %v", err)
	}

	stopItem, _ := mgr2.GetStatus("http://example.com/stop-test")
	if stopItem.Status != urlmanager.StatusInProgress {
		t.Fatalf("expected leased URL to stay in_progress after Stop for recovery, got %+v", stopItem)
	}
}

func TestCoordinator_ConsecutiveSessions(t *testing.T) {
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       10 * time.Second,
		ReaperInterval: 50 * time.Millisecond,
		AllowLocal:     true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 1})
	dir := t.TempDir()

	for i := 1; i <= 2; i++ {
		mgr := urlmanager.NewManager()
		runner, err := coord.AttachSession(controller.Config{
			StartURL:      fmt.Sprintf("http://example.com/session-%d", i),
			MaxPages:      5,
			MaxDepth:      0,
			StorageDir:    filepath.Join(dir, fmt.Sprintf("pages-%d", i)),
			CheckpointDir: filepath.Join(dir, fmt.Sprintf("cp-%d", i)),
			AllowLocal:    true,
			RespectRobots: boolPtr(true),
			DomainDelay:   durPtr(0),
		}, mgr)
		if err != nil {
			t.Fatalf("session %d AttachSession failed: %v", i, err)
		}
		if runner.SessionID() == "" {
			t.Fatalf("session %d expected non-empty SessionID before Run", i)
		}
		if _, err := coord.AttachSession(controller.Config{StartURL: "http://example.com/dup"}, urlmanager.NewManager()); !errors.Is(err, ErrSessionActive) {
			t.Fatalf("expected ErrSessionActive while session %d attached, got %v", i, err)
		}
		if err := runner.Stop(); err != nil {
			t.Fatalf("session %d Stop failed: %v", i, err)
		}
	}
}

func TestCoordinator_PreRunPausePreserved(t *testing.T) {
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       10 * time.Second,
		ReaperInterval: 50 * time.Millisecond,
		AllowLocal:     true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 1})
	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	runner, err := coord.AttachSession(controller.Config{
		StartURL:      "http://example.com/paused",
		MaxPages:      5,
		MaxDepth:      0,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	if err != nil {
		t.Fatalf("AttachSession failed: %v", err)
	}

	// Pause BEFORE Run(ctx) starts.
	if err := runner.Pause(); err != nil {
		t.Fatalf("pre-Run Pause failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim1, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil {
		t.Fatalf("ClaimTasks while paused failed: %v", err)
	}
	if len(claim1.Tasks) != 0 {
		t.Fatalf("expected 0 tasks while pre-Run pause is active, got %d", len(claim1.Tasks))
	}

	if err := runner.Resume(); err != nil {
		t.Fatalf("Resume failed: %v", err)
	}
	claim2, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(claim2.Tasks) != 1 {
		t.Fatalf("expected 1 task after Resume, got %d (err=%v)", len(claim2.Tasks), err)
	}
}

func TestCoordinator_RespectRobotsFalseSkipsCheck(t *testing.T) {
	var robotsHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robotsHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer srv.Close()

	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       10 * time.Second,
		ReaperInterval: 50 * time.Millisecond,
		AllowLocal:     true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 1})
	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	_, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:      srv.URL + "/blocked",
		MaxPages:      5,
		MaxDepth:      0,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(claim.Tasks) != 1 {
		t.Fatalf("expected disallowed URL to be claimed when RespectRobots=false, got %d (err=%v)", len(claim.Tasks), err)
	}
	if hits := robotsHits.Load(); hits != 0 {
		t.Fatalf("expected 0 /robots.txt fetches when RespectRobots=false, got %d", hits)
	}
}

func TestCoordinator_OutcomeFailedBypassesPageStore(t *testing.T) {
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       10 * time.Second,
		ReaperInterval: 50 * time.Millisecond,
		AllowLocal:     true,
	})
	_, _ = coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 1})
	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	runner, err := coord.AttachSession(controller.Config{
		StartURL:      "http://example.com/missing",
		MaxPages:      5,
		MaxDepth:      0,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	if err != nil {
		t.Fatalf("AttachSession failed: %v", err)
	}
	spy := &spyPageStore{}
	coord.mu.Lock()
	coord.pageStore = spy
	coord.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runner.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(claim.Tasks) != 1 {
		t.Fatalf("claim failed: %v len=%d", err, len(claim.Tasks))
	}

	if _, err := coord.AckTask(context.Background(), claim.Tasks[0].LeaseID, TaskAckRequest{
		WorkerID:   "w1",
		SessionID:  claim.Tasks[0].SessionID,
		Outcome:    OutcomeFailed,
		StatusCode: 404,
		Error:      "HTTP status 404",
	}); err != nil {
		t.Fatalf("failed-outcome AckTask failed: %v", err)
	}

	if spy.CallCount() != 0 {
		t.Fatalf("expected pageStore.Save NOT to be called on OutcomeFailed, got %d calls", spy.CallCount())
	}
	item, _ := mgr.GetStatus("http://example.com/missing")
	if item.Status != urlmanager.StatusFailed || item.StatusCode != 404 {
		t.Fatalf("expected StatusFailed with 404, got %+v", item)
	}
}

func TestCoordinator_ConcurrentStress(t *testing.T) {
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:         500 * time.Millisecond,
		HeartbeatInterval: 100 * time.Millisecond,
		ReaperInterval:   50 * time.Millisecond,
		AllowLocal:       true,
	})
	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	_, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:      "http://example.com/0",
		MaxPages:      50,
		MaxDepth:      1,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	coord.mu.Lock()
	for i := 1; i < 30; i++ {
		u := fmt.Sprintf("http://example.com/%d", i)
		if ok, norm, err := coord.urlStore.TrySchedule(u, 0); err == nil && ok {
			coord.frontier.Enqueue(controller.Job{URL: norm, Depth: 0}, time.Now())
		}
	}
	coord.mu.Unlock()

	var seenMu sync.Mutex
	seenLeases := make(map[string]string)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wid := fmt.Sprintf("stress-w%d", i)
		wg.Add(1)
		go func(workerID string, idx int) {
			defer wg.Done()
			if _, err := coord.RegisterWorker(RegisterWorkerRequest{WorkerID: workerID, Concurrency: 4}); err != nil {
				t.Errorf("register %s failed: %v", workerID, err)
				return
			}
			for round := 0; round < 10; round++ {
				_, _ = coord.Heartbeat(workerID, HeartbeatRequest{})
				_ = coord.ClusterStatus()
				c, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: workerID, MaxTasks: 2})
				if err != nil {
					continue
				}
				for _, task := range c.Tasks {
					seenMu.Lock()
					if prev, dup := seenLeases[task.LeaseID]; dup {
						t.Errorf("duplicate lease ID %s assigned to %s and %s", task.LeaseID, prev, workerID)
					}
					seenLeases[task.LeaseID] = workerID
					seenMu.Unlock()

					if (idx+round)%4 == 0 {
						_, _ = coord.NackTask(context.Background(), task.LeaseID, TaskNackRequest{
							WorkerID:  workerID,
							SessionID: task.SessionID,
							Reason:    ReasonWorkerShutdown,
						})
					} else {
						_, _ = coord.AckTask(context.Background(), task.LeaseID, TaskAckRequest{
							WorkerID:    workerID,
							SessionID:   task.SessionID,
							Outcome:     OutcomeCompleted,
							StatusCode:  200,
							ContentType: "text/html",
							Body:        []byte("<html>stress</html>"),
						})
					}
				}
			}
		}(wid, i)
	}
	wg.Wait()
}

// A lease the worker does not report must expire and be requeued even while that worker ID
// keeps heartbeating. This covers a restart with the same worker ID and a lost claim response.
func TestCoordinator_UnreportedLeaseIsReclaimed(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:          10 * time.Second,
		HeartbeatInterval: 3 * time.Second,
		ReaperInterval:    time.Hour, // reaped manually below
		NowFunc:           clk.Now,
		AllowLocal:        true,
	})
	register := func(id string) {
		t.Helper()
		if _, err := coord.RegisterWorker(RegisterWorkerRequest{WorkerID: id, Concurrency: 2}); err != nil {
			t.Fatalf("register %s failed: %v", id, err)
		}
	}
	register("w1")
	register("w2")

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	_, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:      "http://example.com/",
		MaxPages:      10,
		MaxDepth:      1,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()
	waitForCondition(t, time.Second, "seed enqueued", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(claim.Tasks) != 1 {
		t.Fatalf("expected 1 leased task, got %d (err=%v)", len(claim.Tasks), err)
	}
	leaseID := claim.Tasks[0].LeaseID

	// Another worker cannot renew a lease it does not own.
	if hb, err := coord.Heartbeat("w2", HeartbeatRequest{LeaseIDs: []string{leaseID}}); err != nil || hb.RenewedLeases != 0 {
		t.Fatalf("foreign heartbeat must renew nothing, got %+v (err=%v)", hb, err)
	}

	// The w1 process restarts with the same ID and no memory of the lease.
	register("w1")
	for i := 0; i < 2; i++ {
		clk.Advance(3 * time.Second)
		if hb, err := coord.Heartbeat("w1", HeartbeatRequest{}); err != nil || hb.RenewedLeases != 0 {
			t.Fatalf("unreported lease must not be renewed, got %+v (err=%v)", hb, err)
		}
	}
	// A lease missing from one heartbeat is not dropped early: it may have just been issued.
	if n := coord.reapExpired(); n != 0 {
		t.Fatalf("lease reclaimed before its TTL elapsed (n=%d)", n)
	}

	clk.Advance(5 * time.Second)
	if n := coord.reapExpired(); n != 1 {
		t.Fatalf("expected orphaned lease to be reclaimed, got %d", n)
	}
	again, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(again.Tasks) != 1 || again.Tasks[0].URL != claim.Tasks[0].URL {
		t.Fatalf("expected the reclaimed URL to be claimable again, got %+v (err=%v)", again, err)
	}

	tooMany := make([]string, maxHeartbeatLeases+1)
	if _, err := coord.Heartbeat("w1", HeartbeatRequest{LeaseIDs: tooMany}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for oversized lease_ids, got %v", err)
	}
}

// ClusterStatus exposes per-host politeness state, with waits frozen while paused.
func TestCoordinator_ClusterStatusHosts(t *testing.T) {
	clk := newFakeClock(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC))
	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:       time.Hour,
		ReaperInterval: time.Hour,
		NowFunc:        clk.Now,
		AllowLocal:     true,
	})
	if st := coord.ClusterStatus(); st.Hosts == nil || len(st.Hosts) != 0 {
		t.Fatalf("expected empty non-nil hosts without a session, got %#v", st.Hosts)
	}
	if _, err := coord.RegisterWorker(RegisterWorkerRequest{WorkerID: "w1", Concurrency: 1}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	runner, cancel, done := startTestSession(t, coord, controller.Config{
		StartURL:      "http://example.com/",
		MaxPages:      10,
		MaxDepth:      1,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(500 * time.Millisecond),
	}, mgr)
	defer func() {
		cancel()
		<-done
	}()
	waitForCondition(t, time.Second, "seed enqueued", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	claim, err := coord.ClaimTasks(context.Background(), ClaimTasksRequest{WorkerID: "w1", MaxTasks: 1})
	if err != nil || len(claim.Tasks) != 1 {
		t.Fatalf("expected 1 leased task, got %d (err=%v)", len(claim.Tasks), err)
	}
	host := func() controller.HostStatus {
		t.Helper()
		st := coord.ClusterStatus()
		if len(st.Hosts) != 1 || st.TotalHosts != 1 {
			t.Fatalf("expected exactly one host, got %+v (total %d)", st.Hosts, st.TotalHosts)
		}
		return st.Hosts[0]
	}
	if h := host(); h.Host != "example.com" || h.State != controller.HostStateIdle || h.ActiveLeases != 1 || h.DelayMs != 500 {
		t.Fatalf("unexpected host while leased: %+v", h)
	}

	if _, err := coord.NackTask(context.Background(), claim.Tasks[0].LeaseID, TaskNackRequest{
		WorkerID: "w1", SessionID: claim.Tasks[0].SessionID, Reason: ReasonRetryableError,
		StatusCode: http.StatusTooManyRequests, RetryAfterMs: 20000, HasRetryAfter: true,
	}); err != nil {
		t.Fatal(err)
	}
	if h := host(); h.State != controller.HostStateCooldown || h.WaitMs != 20000 || h.Retrying != 1 || h.ActiveLeases != 0 {
		t.Fatalf("unexpected host after 429: %+v", h)
	}

	if err := runner.Pause(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(5 * time.Second)
	if h := host(); h.WaitMs != 20000 {
		t.Fatalf("wait must stay frozen while paused, got %+v", h)
	}
	if err := runner.Resume(); err != nil {
		t.Fatal(err)
	}
	clk.Advance(5 * time.Second)
	if h := host(); h.WaitMs != 15000 {
		t.Fatalf("wait must resume counting down from 20s, got %+v", h)
	}
}
