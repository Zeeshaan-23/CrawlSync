package cluster

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"crawlsync/internal/controller"
	"crawlsync/internal/fetcher"
	"crawlsync/internal/parser"
	"crawlsync/internal/state"
	"crawlsync/internal/urlmanager"
)

// boundedMillis converts a millisecond count into time.Duration without int64 overflow.
// Negative values clamp to 0; when max > 0, the returned duration is capped at max.
func boundedMillis(ms int64, max time.Duration) time.Duration {
	if ms <= 0 {
		return 0
	}
	const maxSafeMs = math.MaxInt64 / int64(time.Millisecond)
	var d time.Duration
	if ms > maxSafeMs {
		d = time.Duration(math.MaxInt64)
	} else {
		d = time.Duration(ms) * time.Millisecond
	}
	if max > 0 && d > max {
		return max
	}
	return d
}

// URLStore abstracts URL lifecycle operations required by Coordinator.
// It embeds controller.URLStore and adds MarkPending for lease reclaim and graceful worker shutdown.
type URLStore interface {
	controller.URLStore
	MarkPending(normURL string) error
}

var _ URLStore = (*urlmanager.Manager)(nil)

// CoordinatorConfig configures lease timings, reaper bounds, clock injection, and SSRF policy.
type CoordinatorConfig struct {
	LeaseTTL          time.Duration
	HeartbeatInterval time.Duration
	ReaperInterval    time.Duration
	MaxLeaseReclaims  int
	NowFunc           func() time.Time
	AllowLocal        bool
}

type workerRecord struct {
	workerID       string
	concurrency    int
	draining       bool
	lastHeartbeat  time.Time
	completedCount int64
	failedCount    int64
}

type taskLease struct {
	leaseID    string
	sessionID  string
	sessionGen uint64
	workerID   string
	url        string
	depth      int
	retryCount int
	expiresAt  time.Time
}

// Coordinator is the single authority for distributed crawl scheduling, task leases,
// worker liveness, stale-lease reclamation, central robots.txt checks, and HTML persistence.
//
// LOCK HIERARCHY: coord.mu -> urlStore.mu.
// coord.mu is NEVER held across robotsCache.Check, pageStore.Save, sessionStore.Save, or DNS lookups.
type Coordinator struct {
	cfg CoordinatorConfig

	mu              sync.Mutex
	workers         map[string]*workerRecord
	leases          map[string]*taskLease
	reclaimCount    map[string]int
	reclaimedLeases int64

	// Active session state (guarded by mu)
	active            bool
	activeRunner      *SessionRunner
	sessionGen        uint64
	sessionID         string
	sessionCfg        controller.Config
	seedHost          string
	frontier          controller.Frontier
	urlStore          URLStore
	sessionStore      controller.SessionStore
	pageStore         controller.PageStore
	robotsCache       *fetcher.RobotsCache
	paused            bool
	pausedAt          time.Time
	sessionStartTime  time.Time
	cumulativeElapsed time.Duration
	stopping          bool
	stopped           bool
	inFlightOps       int
	stateChanged      chan struct{}
	stopCancel        context.CancelFunc
}

// NewCoordinator constructs a Coordinator with safe default lease and reaper intervals.
func NewCoordinator(cfg CoordinatorConfig) *Coordinator {
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = DefaultLeaseTTL
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = DefaultHeartbeatInterval
	}
	if cfg.ReaperInterval <= 0 {
		interval := cfg.LeaseTTL / 4
		if interval < 100*time.Millisecond {
			interval = 100 * time.Millisecond
		}
		if interval > 5*time.Second {
			interval = 5 * time.Second
		}
		cfg.ReaperInterval = interval
	}
	if cfg.MaxLeaseReclaims <= 0 {
		cfg.MaxLeaseReclaims = DefaultMaxLeaseReclaims
	}
	if cfg.NowFunc == nil {
		cfg.NowFunc = time.Now
	}
	return &Coordinator{
		cfg:          cfg,
		workers:      make(map[string]*workerRecord),
		leases:       make(map[string]*taskLease),
		reclaimCount: make(map[string]int),
	}
}

func (c *Coordinator) now() time.Time {
	return c.cfg.NowFunc()
}

func (c *Coordinator) signalStateChangedLocked() {
	if c.stateChanged == nil {
		return
	}
	select {
	case c.stateChanged <- struct{}{}:
	default:
	}
}

func generateLeaseID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("crypto/rand entropy failure: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

// AttachSession binds a new crawl session to the Coordinator and returns a SessionRunner
// implementing the same 8 lifecycle methods as *controller.Controller.
func (c *Coordinator) AttachSession(cfg controller.Config, mgr URLStore) (*SessionRunner, error) {
	if cfg.WorkerCount < 1 {
		cfg.WorkerCount = 1
	}
	if cfg.WorkerCount > 20 {
		cfg.WorkerCount = 20
	}
	if cfg.StorageDir == "" {
		cfg.StorageDir = filepath.Join("data", "pages")
	}
	if cfg.CheckpointDir == "" {
		cfg.CheckpointDir = filepath.Join("data", "checkpoints")
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 10 * time.Second
	}

	if mgr == nil {
		mgr = urlmanager.NewManager()
	}

	sessionStore := state.NewCheckpointManager(cfg.CheckpointDir)
	if cfg.InitialSequence > 0 {
		sessionStore.SetSaveCount(cfg.InitialSequence)
	}
	pageStore := controller.NewLocalPageStore(cfg.StorageDir)

	var seedHost string
	if parsed, err := url.Parse(cfg.StartURL); err == nil {
		seedHost = parsed.Hostname()
	}

	sessID := cfg.SessionID
	if sessID == "" {
		var err error
		sessID, err = state.GenerateSessionID()
		if err != nil {
			return nil, fmt.Errorf("failed to generate session id: %w", err)
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.active {
		return nil, ErrSessionActive
	}

	allowLocal := c.cfg.AllowLocal || cfg.AllowLocal
	var robotsCache *fetcher.RobotsCache
	if cfg.EffectiveRespectRobots() {
		f := fetcher.New(fetcher.Config{
			Timeout:        cfg.RequestTimeout,
			AllowLocal:     allowLocal,
			MaxBodySize:    fetcher.DefaultMaxBodySize,
			SameDomainOnly: cfg.SameDomainOnly,
			SeedHost:       seedHost,
		})
		robotsCache = fetcher.NewRobotsCache(fetcher.RobotsConfig{
			Timeout:    cfg.RequestTimeout,
			AllowLocal: allowLocal,
			Transport:  f.Transport(),
		})
	}

	c.sessionGen++
	frontier := controller.NewHostFrontier(cfg.EffectiveDomainDelay(), cfg.EffectiveRespectRobots(), min(cfg.WorkerCount, 3))

	runner := &SessionRunner{
		coord:            c,
		sessionID:        sessID,
		cfg:              cfg,
		urlStore:         mgr,
		sessionStore:     sessionStore,
		doneChan:         make(chan struct{}),
		lastElapsedValue: cfg.CumulativeElapsed,
	}

	c.active = true
	c.activeRunner = runner
	c.sessionID = sessID
	c.sessionCfg = cfg
	c.seedHost = seedHost
	c.frontier = frontier
	c.urlStore = mgr
	c.sessionStore = sessionStore
	c.pageStore = pageStore
	c.robotsCache = robotsCache
	c.leases = make(map[string]*taskLease)
	c.reclaimCount = make(map[string]int)
	c.reclaimedLeases = 0
	c.paused = false
	c.pausedAt = time.Time{}
	c.sessionStartTime = time.Time{}
	c.cumulativeElapsed = cfg.CumulativeElapsed
	c.stopping = false
	c.stopped = false
	c.inFlightOps = 0
	c.stateChanged = make(chan struct{}, 1)
	c.stopCancel = nil

	return runner, nil
}

// RegisterWorker registers or refreshes a worker node record.
func (c *Coordinator) RegisterWorker(req RegisterWorkerRequest) (RegisterWorkerResponse, error) {
	if err := ValidateWorkerID(req.WorkerID); err != nil {
		return RegisterWorkerResponse{}, err
	}
	if req.Concurrency < 1 || req.Concurrency > 64 {
		return RegisterWorkerResponse{}, fmt.Errorf("%w: concurrency must be between 1 and 64", ErrInvalidRequest)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if existing, ok := c.workers[req.WorkerID]; ok {
		existing.concurrency = req.Concurrency
		existing.draining = false
		existing.lastHeartbeat = now
	} else {
		if len(c.workers) >= MaxTrackedWorkers {
			c.evictOfflineWorkersLocked(now)
			if len(c.workers) >= MaxTrackedWorkers {
				return RegisterWorkerResponse{}, fmt.Errorf("%w: maximum tracked workers (%d) reached", ErrInvalidRequest, MaxTrackedWorkers)
			}
		}
		c.workers[req.WorkerID] = &workerRecord{
			workerID:      req.WorkerID,
			concurrency:   req.Concurrency,
			lastHeartbeat: now,
		}
	}

	return RegisterWorkerResponse{
		WorkerID:            req.WorkerID,
		LeaseTTLMs:          c.cfg.LeaseTTL.Milliseconds(),
		HeartbeatIntervalMs: c.cfg.HeartbeatInterval.Milliseconds(),
		SessionID:           c.sessionID,
	}, nil
}

// Heartbeat refreshes worker liveness and extends ONLY the non-expired leases the worker
// lists in req.LeaseIDs. A lease the worker does not list is left to expire: it may have just
// been issued (it still has its full TTL until the next heartbeat) or it may be orphaned, in
// which case the reaper requeues its URL. Expired leases are never resurrected.
func (c *Coordinator) Heartbeat(workerID string, req HeartbeatRequest) (HeartbeatResponse, error) {
	if err := ValidateWorkerID(workerID); err != nil {
		return HeartbeatResponse{}, err
	}

	if len(req.LeaseIDs) > maxHeartbeatLeases {
		return HeartbeatResponse{}, fmt.Errorf("%w: lease_ids count %d exceeds limit %d", ErrInvalidRequest, len(req.LeaseIDs), maxHeartbeatLeases)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	w, ok := c.workers[workerID]
	if !ok {
		return HeartbeatResponse{}, ErrWorkerNotFound
	}

	now := c.now()
	w.lastHeartbeat = now
	w.draining = req.Draining

	renewed := 0
	if c.active && !c.stopping && !c.stopped {
		newExp := now.Add(c.cfg.LeaseTTL)
		for _, id := range req.LeaseIDs {
			lease, held := c.leases[id]
			if held && lease.workerID == workerID && lease.sessionGen == c.sessionGen && now.Before(lease.expiresAt) {
				lease.expiresAt = newExp
				renewed++
			}
		}
	}

	return HeartbeatResponse{
		RenewedLeases:       renewed,
		LeaseTTLMs:          c.cfg.LeaseTTL.Milliseconds(),
		HeartbeatIntervalMs: c.cfg.HeartbeatInterval.Milliseconds(),
		SessionID:           c.sessionID,
	}, nil
}

// ClaimTasks leases up to maxTasks ready URLs to a registered non-draining worker.
// RobotsCache.Check runs centrally off-lock so concurrent claims coalesce /robots.txt fetches.
func (c *Coordinator) ClaimTasks(ctx context.Context, req ClaimTasksRequest) (ClaimTasksResponse, error) {
	if err := ValidateWorkerID(req.WorkerID); err != nil {
		return ClaimTasksResponse{}, err
	}

	maxTasks := req.MaxTasks
	if maxTasks <= 0 {
		maxTasks = 1
	}
	if maxTasks > 64 {
		maxTasks = 64
	}
	maxRobotsSkips := maxTasks * 4
	if maxRobotsSkips < 16 {
		maxRobotsSkips = 16
	}

	tasks := make([]LeasedTask, 0, maxTasks)
	var pollAfterMs int64

	c.mu.Lock()
	w, ok := c.workers[req.WorkerID]
	if !ok {
		c.mu.Unlock()
		return ClaimTasksResponse{}, ErrWorkerNotFound
	}
	if w.draining {
		c.mu.Unlock()
		return ClaimTasksResponse{Tasks: tasks, PollAfterMs: 500}, nil
	}
	if !c.active || c.stopping || c.stopped || c.paused {
		c.mu.Unlock()
		return ClaimTasksResponse{Tasks: tasks, PollAfterMs: 250}, nil
	}

	gen := c.sessionGen
	sessID := c.sessionID
	respectRobots := c.sessionCfg.EffectiveRespectRobots()
	rc := c.robotsCache
	seedHost := c.seedHost
	sameDomain := c.sessionCfg.SameDomainOnly
	timeoutMs := c.sessionCfg.RequestTimeout.Milliseconds()

	robotsSkips := 0
	for len(tasks) < maxTasks && robotsSkips < maxRobotsSkips {
		if !c.active || c.sessionGen != gen || c.stopping || c.stopped || c.paused {
			break
		}

		now := c.now()
		job, hostKey, fromRetry, ready, wakeAt := c.frontier.PeekReady(now)
		if !ready {
			if len(tasks) == 0 && !wakeAt.IsZero() {
				ms := wakeAt.Sub(now).Milliseconds()
				if ms < 50 {
					ms = 50
				}
				if ms > 5000 {
					ms = 5000
				}
				pollAfterMs = ms
			}
			break
		}

		c.frontier.ConfirmDispatched(hostKey, fromRetry, now)

		if respectRobots && rc != nil {
			c.inFlightOps++
			c.mu.Unlock()

			decision, rcErr := rc.Check(ctx, job.URL)

			c.mu.Lock()
			c.inFlightOps--
			c.signalStateChangedLocked()

			if !c.active || c.sessionGen != gen || c.stopping || c.stopped {
				break
			}
			if rcErr != nil {
				if ctx.Err() != nil || errors.Is(rcErr, context.Canceled) || errors.Is(rcErr, context.DeadlineExceeded) {
					c.frontier.Enqueue(job, c.now())
					break
				}
				if err := c.urlStore.MarkFailed(job.URL, 0, rcErr); err != nil {
					log.Printf("[Coordinator WARN] failed marking robots-error URL %s failed: %v", job.URL, err)
				}
				robotsSkips++
				continue
			}
			if decision.CrawlDelay > 0 {
				c.frontier.ObserveCrawlDelay(hostKey, decision.CrawlDelay, c.now())
			}
			if !decision.Allowed {
				reason := decision.Reason
				if reason == "" {
					reason = "disallowed by host policy"
				}
				if err := c.urlStore.MarkFailed(job.URL, 0, fmt.Errorf("%s: %s", urlmanager.RobotsBlockedErrorPrefix, reason)); err != nil {
					log.Printf("[Coordinator WARN] failed marking robots-blocked URL %s failed: %v", job.URL, err)
				}
				robotsSkips++
				continue
			}
			if c.paused {
				c.frontier.Enqueue(job, c.now())
				break
			}
		}

		leaseID, err := generateLeaseID()
		if err != nil {
			c.frontier.Enqueue(job, c.now())
			c.mu.Unlock()
			return ClaimTasksResponse{}, err
		}

		if err := c.urlStore.MarkInProgress(job.URL); err != nil {
			log.Printf("[Coordinator WARN] failed transitioning %s to in_progress: %v", job.URL, err)
			continue
		}

		expiresAt := c.now().Add(c.cfg.LeaseTTL)
		c.leases[leaseID] = &taskLease{
			leaseID:    leaseID,
			sessionID:  sessID,
			sessionGen: gen,
			workerID:   req.WorkerID,
			url:        job.URL,
			depth:      job.Depth,
			retryCount: job.RetryCount,
			expiresAt:  expiresAt,
		}
		tasks = append(tasks, LeasedTask{
			LeaseID:          leaseID,
			SessionID:        sessID,
			URL:              job.URL,
			Depth:            job.Depth,
			RetryCount:       job.RetryCount,
			SeedHost:         seedHost,
			SameDomainOnly:   sameDomain,
			RequestTimeoutMs: timeoutMs,
			ExpiresAt:        expiresAt.UTC(),
		})
	}
	c.mu.Unlock()

	if len(tasks) == 0 && pollAfterMs == 0 {
		pollAfterMs = 250
	}
	return ClaimTasksResponse{
		Tasks:       tasks,
		PollAfterMs: pollAfterMs,
	}, nil
}

// AckTask validates the fencing token and finalizes a leased URL as completed or failed.
// On OutcomeCompleted, HTML is persisted strictly via pageStore.Save(lease.URL, req.Body) off-lock.
// On OutcomeFailed, pageStore.Save is bypassed and urlStore.MarkFailed is called directly.
func (c *Coordinator) AckTask(ctx context.Context, leaseID string, req TaskAckRequest) (TaskAckResponse, error) {
	if err := ValidateWorkerID(req.WorkerID); err != nil {
		return TaskAckResponse{}, err
	}
	if leaseID == "" {
		return TaskAckResponse{}, fmt.Errorf("%w: empty lease_id", ErrInvalidRequest)
	}
	if req.Outcome != OutcomeCompleted && req.Outcome != OutcomeFailed {
		return TaskAckResponse{}, fmt.Errorf("%w: invalid outcome %q", ErrInvalidRequest, req.Outcome)
	}
	if int64(len(req.Body)) > fetcher.DefaultMaxBodySize {
		return TaskAckResponse{}, fmt.Errorf("%w: body exceeds max allowed size of %d bytes", ErrInvalidRequest, fetcher.DefaultMaxBodySize)
	}
	if len(req.Links) > MaxAckLinks {
		return TaskAckResponse{}, fmt.Errorf("%w: links count %d exceeds limit %d", ErrInvalidRequest, len(req.Links), MaxAckLinks)
	}
	for _, link := range req.Links {
		if len(link) > MaxLinkLength {
			return TaskAckResponse{}, fmt.Errorf("%w: link exceeds maximum length %d", ErrInvalidRequest, MaxLinkLength)
		}
	}

	c.mu.Lock()
	lease, ok := c.leases[leaseID]
	now := c.now()
	if !ok || !c.active || c.stopping || c.stopped ||
		lease.sessionGen != c.sessionGen ||
		lease.sessionID != req.SessionID ||
		lease.workerID != req.WorkerID ||
		!now.Before(lease.expiresAt) {
		c.mu.Unlock()
		return TaskAckResponse{}, ErrLeaseConflict
	}

	// Atomically claim exclusive completion ownership of this lease.
	delete(c.leases, leaseID)
	delete(c.reclaimCount, lease.url)

	gen := lease.sessionGen
	leaseURL := lease.url
	leaseDepth := lease.depth
	urlStore := c.urlStore
	pageStore := c.pageStore
	frontier := c.frontier
	cfg := c.sessionCfg
	seedHost := c.seedHost
	allowLocal := c.cfg.AllowLocal || cfg.AllowLocal
	hostKey := controller.NormalizeHostKey(leaseURL)

	if req.Outcome == OutcomeFailed {
		failMsg := strings.TrimSpace(req.Error)
		if failMsg == "" {
			failMsg = fmt.Sprintf("fetch failed with status %d", req.StatusCode)
		}
		if err := urlStore.MarkFailed(leaseURL, req.StatusCode, errors.New(failMsg)); err != nil {
			log.Printf("[Coordinator WARN] failed marking %s failed: %v", leaseURL, err)
		}
		if w, exists := c.workers[req.WorkerID]; exists {
			w.failedCount++
		}
		if cfg.EffectiveRespectRobots() && req.CrawlDelayMs > 0 && frontier != nil {
			frontier.ObserveCrawlDelay(hostKey, boundedMillis(req.CrawlDelayMs, fetcher.MaxCrawlDelay), now)
		}
		policy := controller.DefaultBackoffPolicy()
		retryAfter := boundedMillis(req.RetryAfterMs, 0)
		if frontier != nil && (req.StatusCode == http.StatusTooManyRequests || (req.HasRetryAfter && !policy.ExceedsMax(retryAfter))) {
			cooldown := retryAfter
			if !req.HasRetryAfter {
				cooldown = policy.FullJitter(lease.retryCount)
			}
			frontier.SetHostCooldown(hostKey, now.Add(cooldown), now)
		}
		c.signalStateChangedLocked()
		c.mu.Unlock()
		return TaskAckResponse{Status: "ok", AcceptedLinks: 0}, nil
	}

	// OutcomeCompleted: persist body and filter candidate links off-lock while tracking inFlightOps.
	c.inFlightOps++
	c.mu.Unlock()

	savedPath, saveErr := pageStore.Save(leaseURL, req.Body)

	var candidateLinks []string
	nextDepth := leaseDepth + 1
	if saveErr == nil && len(req.Links) > 0 && (cfg.MaxDepth < 0 || nextDepth <= cfg.MaxDepth) {
		candidateLinks = filterCandidateLinks(req.Links, seedHost, cfg.SameDomainOnly, allowLocal)
	}

	c.mu.Lock()
	c.inFlightOps--

	if !c.active || c.sessionGen != gen || c.stopping || c.stopped {
		c.signalStateChangedLocked()
		c.mu.Unlock()
		return TaskAckResponse{}, ErrLeaseConflict
	}

	if saveErr != nil {
		if err := c.urlStore.MarkFailed(leaseURL, req.StatusCode, fmt.Errorf("failed saving HTML to disk: %w", saveErr)); err != nil {
			log.Printf("[Coordinator WARN] failed marking %s failed after save error: %v", leaseURL, err)
		}
		if w, exists := c.workers[req.WorkerID]; exists {
			w.failedCount++
		}
		c.signalStateChangedLocked()
		c.mu.Unlock()
		return TaskAckResponse{}, fmt.Errorf("failed saving HTML page: %w", saveErr)
	}

	dur := boundedMillis(req.DurationMs, 0)
	if err := c.urlStore.MarkCompletedWithMetadata(leaseURL, req.StatusCode, int64(len(req.Body)), dur, savedPath); err != nil {
		log.Printf("[Coordinator WARN] failed marking %s completed: %v", leaseURL, err)
	}
	if w, exists := c.workers[req.WorkerID]; exists {
		w.completedCount++
	}

	nowDone := c.now()
	if cfg.EffectiveRespectRobots() && req.CrawlDelayMs > 0 && c.frontier != nil {
		c.frontier.ObserveCrawlDelay(hostKey, boundedMillis(req.CrawlDelayMs, fetcher.MaxCrawlDelay), nowDone)
	}

	accepted := 0
	if len(candidateLinks) > 0 && (cfg.MaxDepth < 0 || nextDepth <= cfg.MaxDepth) {
		discovered := 0
		if cfg.MaxPages > 0 {
			discovered = c.urlStore.GetStats().TotalDiscovered
		}
		for _, link := range candidateLinks {
			if cfg.MaxPages > 0 && discovered >= cfg.MaxPages {
				break
			}
			newlyScheduled, normURL, err := c.urlStore.TrySchedule(link, nextDepth)
			if err == nil && newlyScheduled {
				discovered++
				accepted++
				c.frontier.Enqueue(controller.Job{
					URL:   normURL,
					Depth: nextDepth,
				}, nowDone)
			}
		}
	}

	c.signalStateChangedLocked()
	c.mu.Unlock()
	return TaskAckResponse{Status: "ok", AcceptedLinks: accepted}, nil
}

// NackTask releases a lease back to pending (worker_shutdown) or retry/failed (retryable_error).
func (c *Coordinator) NackTask(ctx context.Context, leaseID string, req TaskNackRequest) (TaskNackResponse, error) {
	if err := ValidateWorkerID(req.WorkerID); err != nil {
		return TaskNackResponse{}, err
	}
	if leaseID == "" {
		return TaskNackResponse{}, fmt.Errorf("%w: empty lease_id", ErrInvalidRequest)
	}
	if req.Reason != ReasonWorkerShutdown && req.Reason != ReasonRetryableError {
		return TaskNackResponse{}, fmt.Errorf("%w: invalid nack reason %q", ErrInvalidRequest, req.Reason)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	lease, ok := c.leases[leaseID]
	now := c.now()
	if !ok || !c.active || c.stopping || c.stopped ||
		lease.sessionGen != c.sessionGen ||
		lease.sessionID != req.SessionID ||
		lease.workerID != req.WorkerID ||
		!now.Before(lease.expiresAt) {
		return TaskNackResponse{}, ErrLeaseConflict
	}

	delete(c.leases, leaseID)
	hostKey := controller.NormalizeHostKey(lease.url)

	if c.sessionCfg.EffectiveRespectRobots() && req.CrawlDelayMs > 0 {
		c.frontier.ObserveCrawlDelay(hostKey, boundedMillis(req.CrawlDelayMs, fetcher.MaxCrawlDelay), now)
	}

	if req.Reason == ReasonWorkerShutdown {
		if err := c.urlStore.MarkPending(lease.url); err != nil {
			log.Printf("[Coordinator WARN] failed marking %s pending on worker shutdown: %v", lease.url, err)
		}
		c.frontier.Enqueue(controller.Job{
			URL:        lease.url,
			Depth:      lease.depth,
			RetryCount: lease.retryCount,
		}, now)
		c.signalStateChangedLocked()
		return TaskNackResponse{Status: "requeued"}, nil
	}

	policy := controller.DefaultBackoffPolicy()
	maxRetries := c.sessionCfg.EffectiveMaxRetries()
	retryAfter := boundedMillis(req.RetryAfterMs, 0)
	errMsg := strings.TrimSpace(req.Error)
	if errMsg == "" {
		errMsg = fmt.Sprintf("retryable fetch error (status %d)", req.StatusCode)
	}
	nackErr := errors.New(errMsg)

	if req.HasRetryAfter && policy.ExceedsMax(retryAfter) {
		failErr := fmt.Errorf("%w: Retry-After %v exceeds max backoff %v", nackErr, retryAfter, policy.Max)
		if err := c.urlStore.MarkFailed(lease.url, req.StatusCode, failErr); err != nil {
			log.Printf("[Coordinator WARN] failed marking %s failed: %v", lease.url, err)
		}
		delete(c.reclaimCount, lease.url)
		if w, exists := c.workers[req.WorkerID]; exists {
			w.failedCount++
		}
		c.signalStateChangedLocked()
		return TaskNackResponse{Status: "failed"}, nil
	}

	if lease.retryCount < maxRetries {
		nextCount := lease.retryCount + 1
		var delay time.Duration
		if req.HasRetryAfter {
			delay = retryAfter
		} else {
			delay = policy.FullJitter(lease.retryCount)
		}
		nextAt := now.Add(delay)
		if err := c.urlStore.MarkRetrying(lease.url, req.StatusCode, nackErr, nextCount, nextAt); err != nil {
			log.Printf("[Coordinator WARN] failed marking %s retrying: %v", lease.url, err)
		}
		c.frontier.ScheduleRetry(controller.Job{
			URL:        lease.url,
			Depth:      lease.depth,
			RetryCount: nextCount,
		}, nextAt, now)
		if req.StatusCode == http.StatusTooManyRequests || req.HasRetryAfter {
			c.frontier.SetHostCooldown(hostKey, nextAt, now)
		}
		c.signalStateChangedLocked()
		return TaskNackResponse{Status: "retrying"}, nil
	}

	if err := c.urlStore.MarkFailed(lease.url, req.StatusCode, nackErr); err != nil {
		log.Printf("[Coordinator WARN] failed marking %s failed after exhausting retries: %v", lease.url, err)
	}
	delete(c.reclaimCount, lease.url)
	if w, exists := c.workers[req.WorkerID]; exists {
		w.failedCount++
	}
	if req.StatusCode == http.StatusTooManyRequests || (req.HasRetryAfter && !policy.ExceedsMax(retryAfter)) {
		cooldown := retryAfter
		if !req.HasRetryAfter {
			cooldown = policy.FullJitter(lease.retryCount)
		}
		c.frontier.SetHostCooldown(hostKey, now.Add(cooldown), now)
	}
	c.signalStateChangedLocked()
	return TaskNackResponse{Status: "failed"}, nil
}

// reapExpired reclaims expired leases back to pending (capped at MaxLeaseReclaims)
// and evicts offline worker records past 10*LeaseTTL with zero active leases.
func (c *Coordinator) reapExpired() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	reclaimed := 0

	if c.active && !c.stopping && !c.stopped {
		for id, lease := range c.leases {
			if lease.sessionGen != c.sessionGen {
				delete(c.leases, id)
				continue
			}
			if !now.Before(lease.expiresAt) {
				delete(c.leases, id)
				c.reclaimedLeases++
				reclaimed++
				count := c.reclaimCount[lease.url] + 1
				c.reclaimCount[lease.url] = count
				if count > c.cfg.MaxLeaseReclaims {
					failErr := fmt.Errorf("exceeded max lease reclaim attempts (%d)", c.cfg.MaxLeaseReclaims)
					if err := c.urlStore.MarkFailed(lease.url, 0, failErr); err != nil {
						log.Printf("[Coordinator WARN] failed marking poisoned URL %s failed: %v", lease.url, err)
					}
					delete(c.reclaimCount, lease.url)
				} else {
					if err := c.urlStore.MarkPending(lease.url); err != nil {
						log.Printf("[Coordinator WARN] failed marking expired lease URL %s pending: %v", lease.url, err)
					}
					c.frontier.Enqueue(controller.Job{
						URL:        lease.url,
						Depth:      lease.depth,
						RetryCount: lease.retryCount,
					}, now)
				}
			}
		}
	}

	c.evictOfflineWorkersLocked(now)

	if reclaimed > 0 {
		c.signalStateChangedLocked()
	}
	return reclaimed
}

func (c *Coordinator) evictOfflineWorkersLocked(now time.Time) {
	activeByWorker := make(map[string]int, len(c.leases))
	for _, lease := range c.leases {
		activeByWorker[lease.workerID]++
	}
	offlineCutoff := 10 * c.cfg.LeaseTTL
	for id, w := range c.workers {
		if activeByWorker[id] == 0 && now.Sub(w.lastHeartbeat) > offlineCutoff {
			delete(c.workers, id)
		}
	}
}

// ClusterStatus returns a consistent snapshot of coordinator lease, reaper, and worker fleet status.
func (c *Coordinator) ClusterStatus() ClusterStatus {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	activeByWorker := make(map[string]int, len(c.leases))
	for _, lease := range c.leases {
		activeByWorker[lease.workerID]++
	}

	workers := make([]WorkerNodeStatus, 0, len(c.workers))
	onlineCount := 0
	staleCount := 0
	offlineThreshold := c.cfg.LeaseTTL * 2

	for _, w := range c.workers {
		age := now.Sub(w.lastHeartbeat)
		if age < 0 {
			age = 0
		}
		var status string
		switch {
		case age > offlineThreshold:
			status = WorkerStatusOffline
			staleCount++
		case age > c.cfg.LeaseTTL:
			status = WorkerStatusStale
			staleCount++
		case w.draining:
			status = WorkerStatusDraining
			onlineCount++
		default:
			status = WorkerStatusOnline
			onlineCount++
		}
		workers = append(workers, WorkerNodeStatus{
			WorkerID:       w.workerID,
			Status:         status,
			Concurrency:    w.concurrency,
			LastHeartbeat:  w.lastHeartbeat.UTC(),
			HeartbeatAgeMs: age.Milliseconds(),
			ActiveLeases:   activeByWorker[w.workerID],
			CompletedCount: w.completedCount,
			FailedCount:    w.failedCount,
		})
	}

	sort.Slice(workers, func(i, j int) bool {
		return workers[i].WorkerID < workers[j].WorkerID
	})

	hosts, totalHosts := c.hostStatusesLocked(now)

	return ClusterStatus{
		Mode:                "coordinator",
		SessionID:           c.sessionID,
		LeaseTTLMs:          c.cfg.LeaseTTL.Milliseconds(),
		HeartbeatIntervalMs: c.cfg.HeartbeatInterval.Milliseconds(),
		ActiveLeases:        len(c.leases),
		ReclaimedLeases:     c.reclaimedLeases,
		TotalWorkers:        len(workers),
		OnlineWorkers:       onlineCount,
		StaleWorkers:        staleCount,
		Workers:             workers,
		Hosts:               hosts,
		TotalHosts:          totalHosts,
	}
}

// hostStatusesLocked reports per-host politeness state for the active session.
func (c *Coordinator) hostStatusesLocked(now time.Time) ([]controller.HostStatus, int) {
	reporter, ok := c.frontier.(interface {
		HostStatuses(now time.Time, limit int) ([]controller.HostStatus, int)
	})
	if !ok || !c.active || c.stopped {
		return []controller.HostStatus{}, 0
	}
	// Waits are frozen while paused and shifted on resume, so measure from the pause.
	if c.paused && !c.pausedAt.IsZero() {
		now = c.pausedAt
	}
	hosts, total := reporter.HostStatuses(now, maxStatusHosts)

	leasesByHost := make(map[string]int, len(c.leases))
	for _, lease := range c.leases {
		leasesByHost[controller.NormalizeHostKey(lease.url)]++
	}
	for i := range hosts {
		hosts[i].ActiveLeases = leasesByHost[hosts[i].Host]
	}
	return hosts, total
}

func (c *Coordinator) shiftPausedTimersLocked(now time.Time) {
	if c.pausedAt.IsZero() {
		return
	}
	delta := now.Sub(c.pausedAt)
	if delta > 0 {
		if c.frontier != nil {
			c.frontier.ShiftBackoffs(delta, now)
		}
		if c.urlStore != nil {
			c.urlStore.ShiftRetryingNextRetryAt(delta)
		}
	}
	c.pausedAt = now
}

func filterCandidateLinks(links []string, seedHost string, sameDomainOnly, allowLocal bool) []string {
	out := make([]string, 0, len(links))
	for _, raw := range links {
		parsed, err := url.Parse(raw)
		if err != nil {
			continue
		}
		scheme := strings.ToLower(parsed.Scheme)
		if scheme != "http" && scheme != "https" {
			continue
		}
		host := parsed.Hostname()
		if host == "" {
			continue
		}
		if sameDomainOnly && seedHost != "" && !parser.IsSameDomain(seedHost, host) {
			continue
		}
		if !allowLocal && isDisallowedHostname(host) {
			continue
		}
		out = append(out, raw)
	}
	return out
}

// isDisallowedHostname mirrors internal/state/recovery.go's SSRF host guard.
func isDisallowedHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".local") {
		return true
	}

	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return isDisallowedIP(ip)
	}

	if strings.Contains(h, ":") {
		var err error
		h, _, err = net.SplitHostPort(h)
		if err != nil {
			return true
		}
		if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
			return isDisallowedIP(ip)
		}
	}

	ips, err := net.LookupIP(h)
	if err != nil {
		return false
	}
	for _, resolvedIP := range ips {
		if isDisallowedIP(resolvedIP) {
			return true
		}
	}
	return false
}

func isDisallowedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// SessionRunner adapts a Coordinator session to the exact 8-method lifecycle interface
// exposed by *controller.Controller (Run, Pause, Resume, Stop, CreateCheckpoint,
// SessionID, CumulativeElapsed, GetWorkerStates).
type SessionRunner struct {
	coord        *Coordinator
	sessionID    string
	cfg          controller.Config
	urlStore     URLStore
	sessionStore controller.SessionStore
	doneChan     chan struct{}
	doneOnce     sync.Once

	elapsedMu        sync.RWMutex
	lastElapsedValue time.Duration
}

func (r *SessionRunner) closeDone() {
	r.doneOnce.Do(func() {
		close(r.doneChan)
	})
}

func (r *SessionRunner) recordElapsed(d time.Duration) {
	r.elapsedMu.Lock()
	r.lastElapsedValue = d
	r.elapsedMu.Unlock()
}

func (r *SessionRunner) currentElapsedLocked(now time.Time) time.Duration {
	if r.coord.sessionStartTime.IsZero() {
		return r.coord.cumulativeElapsed
	}
	return r.coord.cumulativeElapsed + now.Sub(r.coord.sessionStartTime)
}

func (r *SessionRunner) saveCheckpointOffLock(reason string) (*state.Checkpoint, error) {
	c := r.coord

	c.mu.Lock()
	if c.activeRunner == r {
		if c.paused {
			c.shiftPausedTimersLocked(c.now())
		}
		elapsed := r.currentElapsedLocked(c.now())
		r.recordElapsed(elapsed)
		c.inFlightOps++
		c.mu.Unlock()

		cp, err := r.writeCheckpoint(reason, elapsed)

		c.mu.Lock()
		c.inFlightOps--
		c.signalStateChangedLocked()
		c.mu.Unlock()
		return cp, err
	}
	c.mu.Unlock()

	return r.writeCheckpoint(reason, r.CumulativeElapsed())
}

func (r *SessionRunner) writeCheckpoint(reason string, totalElapsed time.Duration) (*state.Checkpoint, error) {
	snap := r.urlStore.Snapshot()
	respectRobots := r.cfg.EffectiveRespectRobots()
	domainDelayMs := r.cfg.EffectiveDomainDelay().Milliseconds()
	maxRetries := r.cfg.EffectiveMaxRetries()
	cpCfg := state.CheckpointConfig{
		StartURL:       r.cfg.StartURL,
		WorkerCount:    r.cfg.WorkerCount,
		MaxPages:       r.cfg.MaxPages,
		MaxDepth:       r.cfg.MaxDepth,
		RequestTimeout: r.cfg.RequestTimeout.String(),
		SameDomainOnly: r.cfg.SameDomainOnly,
		RespectRobots:  &respectRobots,
		DomainDelayMs:  &domainDelayMs,
		MaxRetries:     &maxRetries,
		StorageDir:     r.cfg.StorageDir,
	}

	cp, err := r.sessionStore.Save(r.sessionID, cpCfg, snap, totalElapsed)
	if err != nil {
		log.Printf("[Coordinator Checkpoint WARN] Failed saving %s checkpoint: %v", reason, err)
		return nil, err
	}
	log.Printf("[Coordinator Checkpoint] Saved %s checkpoint #%d (Discovered: %d, Completed: %d, Pending: %d, Retrying: %d, RobotsBlocked: %d)",
		reason, cp.Sequence, snap.Stats.TotalDiscovered, snap.Stats.Completed, snap.Stats.Pending, snap.Stats.Retrying, snap.Stats.RobotsBlocked)
	return cp, nil
}

// Run executes the Coordinator session loop until completion, Stop(), or parentCtx cancellation.
func (r *SessionRunner) Run(parentCtx context.Context) error {
	c := r.coord

	c.mu.Lock()
	if c.activeRunner != r || c.stopped {
		c.mu.Unlock()
		return controller.ErrAlreadyStopped
	}
	if !c.sessionStartTime.IsZero() {
		c.mu.Unlock()
		return controller.ErrAlreadyStarted
	}

	ctx, cancel := context.WithCancel(parentCtx)
	c.stopCancel = cancel
	nowInit := c.now()
	c.sessionStartTime = nowInit
	// Preserve pre-Run Pause() state (e.g., RestoreSession with pauseOnStart=true).
	if c.paused && c.pausedAt.IsZero() {
		c.pausedAt = nowInit
	}
	stateChanged := c.stateChanged

	if !r.cfg.IsResumed {
		sched, normStartURL, err := c.urlStore.TrySchedule(r.cfg.StartURL, 0)
		if err != nil {
			rcToClose := c.robotsCache
			c.robotsCache = nil
			c.stopped = true
			c.active = false
			c.activeRunner = nil
			c.stopCancel = nil
			c.frontier = nil
			c.urlStore = nil
			c.sessionStore = nil
			c.pageStore = nil
			c.stateChanged = nil
			c.mu.Unlock()
			cancel()
			if rcToClose != nil {
				rcToClose.Close()
			}
			r.closeDone()
			return fmt.Errorf("failed to schedule seed URL: %w", err)
		}
		if sched {
			c.frontier.Enqueue(controller.Job{URL: normStartURL, Depth: 0}, nowInit)
		}
	} else {
		for _, item := range c.urlStore.GetPendingItems() {
			c.frontier.Enqueue(controller.Job{
				URL:        item.Normalized,
				Depth:      item.Depth,
				RetryCount: item.RetryCount,
			}, nowInit)
		}
		for _, item := range c.urlStore.GetRetryingItems() {
			job := controller.Job{
				URL:        item.Normalized,
				Depth:      item.Depth,
				RetryCount: item.RetryCount,
			}
			if item.NextRetryAt != nil && item.NextRetryAt.After(nowInit) {
				c.frontier.ScheduleRetry(job, *item.NextRetryAt, nowInit)
			} else {
				c.frontier.Enqueue(job, nowInit)
			}
		}
		if c.frontier.Len() == 0 {
			r.recordElapsed(r.currentElapsedLocked(c.now()))
			rcToClose := c.robotsCache
			c.robotsCache = nil
			c.stopped = true
			c.active = false
			c.activeRunner = nil
			c.stopCancel = nil
			c.frontier = nil
			c.urlStore = nil
			c.sessionStore = nil
			c.pageStore = nil
			c.leases = make(map[string]*taskLease)
			c.reclaimCount = make(map[string]int)
			c.stateChanged = nil
			c.mu.Unlock()
			cancel()
			if rcToClose != nil {
				rcToClose.Close()
			}
			r.closeDone()
			log.Println("[Coordinator] Session is already complete; no pending or retrying tasks remaining.")
			return nil
		}
	}
	c.mu.Unlock()

	defer func() {
		cancel()
		var rcToClose *fetcher.RobotsCache
		c.mu.Lock()
		if c.activeRunner == r {
			r.recordElapsed(r.currentElapsedLocked(c.now()))
			rcToClose = c.robotsCache
			c.robotsCache = nil
			c.stopped = true
			c.active = false
			c.activeRunner = nil
			c.stopCancel = nil
			c.frontier = nil
			c.urlStore = nil
			c.sessionStore = nil
			c.pageStore = nil
			c.leases = make(map[string]*taskLease)
			c.reclaimCount = make(map[string]int)
			c.stateChanged = nil
		}
		c.mu.Unlock()
		if rcToClose != nil {
			rcToClose.Close()
		}
		r.closeDone()
	}()

	reaperTicker := time.NewTicker(c.cfg.ReaperInterval)
	defer reaperTicker.Stop()

	var checkpointChan <-chan time.Time
	if r.cfg.CheckpointInterval > 0 {
		cpTicker := time.NewTicker(r.cfg.CheckpointInterval)
		defer cpTicker.Stop()
		checkpointChan = cpTicker.C
	}

	for {
		c.mu.Lock()
		stopping := c.stopping || ctx.Err() != nil
		done := !stopping && c.activeRunner == r && !c.stopped && c.frontier.Len() == 0 && len(c.leases) == 0 && c.inFlightOps == 0
		c.mu.Unlock()
		if stopping {
			_, _ = r.saveCheckpointOffLock("shutdown")
			if err := ctx.Err(); err != nil {
				return err
			}
			return context.Canceled
		}
		if done {
			_, _ = r.saveCheckpointOffLock("completion")
			return nil
		}

		select {
		case <-ctx.Done():
			_, _ = r.saveCheckpointOffLock("shutdown")
			return ctx.Err()
		case <-stateChanged:
		case <-reaperTicker.C:
			c.reapExpired()
		case <-checkpointChan:
			_, _ = r.saveCheckpointOffLock("periodic")
		}
	}
}

// Pause halts new lease issuance without dropping active leases or shifting state prematurely.
func (r *SessionRunner) Pause() error {
	c := r.coord
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.activeRunner != r || c.stopped {
		return nil
	}
	if !c.paused {
		c.paused = true
		c.pausedAt = c.now()
		c.signalStateChangedLocked()
		log.Println("[Coordinator] Crawl session paused")
	}
	return nil
}

// Resume shifts paused frontier/retrying backoffs forward and resumes lease issuance.
func (r *SessionRunner) Resume() error {
	c := r.coord
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.activeRunner != r || c.stopped {
		return nil
	}
	if c.paused {
		c.shiftPausedTimersLocked(c.now())
		c.paused = false
		c.pausedAt = time.Time{}
		c.signalStateChangedLocked()
		log.Println("[Coordinator] Crawl session resumed")
	}
	return nil
}

// Stop invalidates the current session generation so late ACKs/NACKs return ErrLeaseConflict,
// clears in-memory leases while leaving those URLs in_progress for checkpoint recovery,
// and waits for Run to persist its shutdown checkpoint and clean up.
func (r *SessionRunner) Stop() error {
	c := r.coord
	c.mu.Lock()
	if c.activeRunner != r || c.stopped {
		c.mu.Unlock()
		return nil
	}

	c.stopping = true
	c.sessionGen++
	c.leases = make(map[string]*taskLease)
	c.reclaimCount = make(map[string]int)
	cancel := c.stopCancel
	if cancel == nil {
		// Stopped before Run started: clean up immediately.
		r.recordElapsed(r.currentElapsedLocked(c.now()))
		rcToClose := c.robotsCache
		c.robotsCache = nil
		c.stopped = true
		c.active = false
		c.activeRunner = nil
		c.frontier = nil
		c.urlStore = nil
		c.sessionStore = nil
		c.pageStore = nil
		c.stateChanged = nil
		c.mu.Unlock()
		if rcToClose != nil {
			rcToClose.Close()
		}
		r.closeDone()
		return nil
	}
	c.signalStateChangedLocked()
	c.mu.Unlock()

	cancel()
	<-r.doneChan
	return nil
}

// CreateCheckpoint persists a manual checkpoint off-lock.
func (r *SessionRunner) CreateCheckpoint() (*state.Checkpoint, error) {
	return r.saveCheckpointOffLock("manual")
}

// SessionID returns the immutable identifier for this session.
func (r *SessionRunner) SessionID() string {
	return r.sessionID
}

// CumulativeElapsed returns total crawl elapsed time across original and resumed sessions.
func (r *SessionRunner) CumulativeElapsed() time.Duration {
	c := r.coord
	c.mu.Lock()
	if c.activeRunner == r {
		d := r.currentElapsedLocked(c.now())
		c.mu.Unlock()
		return d
	}
	c.mu.Unlock()

	r.elapsedMu.RLock()
	defer r.elapsedMu.RUnlock()
	return r.lastElapsedValue
}

// GetWorkerStates maps connected cluster workers into controller.WorkerInfo snapshots.
func (r *SessionRunner) GetWorkerStates() []controller.WorkerInfo {
	c := r.coord
	c.mu.Lock()
	defer c.mu.Unlock()

	activeURLByWorker := make(map[string]string, len(c.leases))
	for _, lease := range c.leases {
		if _, exists := activeURLByWorker[lease.workerID]; !exists {
			activeURLByWorker[lease.workerID] = lease.url
		}
	}

	keys := make([]string, 0, len(c.workers))
	for id := range c.workers {
		keys = append(keys, id)
	}
	sort.Strings(keys)

	infos := make([]controller.WorkerInfo, 0, len(keys))
	for i, id := range keys {
		w := c.workers[id]
		curURL := activeURLByWorker[id]
		st := controller.WorkerStateIdle
		if curURL != "" {
			st = controller.WorkerStateDownloading
		}
		infos = append(infos, controller.WorkerInfo{
			ID:         i + 1,
			State:      st,
			CurrentURL: curURL,
			UpdatedAt:  w.lastHeartbeat,
		})
	}
	return infos
}
