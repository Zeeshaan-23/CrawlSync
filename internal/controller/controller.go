package controller

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"time"

	"crawlsync/internal/fetcher"
	"crawlsync/internal/state"
	"crawlsync/internal/urlmanager"
)

// ControllerState represents the operational status of the crawler.
type ControllerState string

const (
	StateReady   ControllerState = "READY"
	StateRunning ControllerState = "RUNNING"
	StatePaused  ControllerState = "PAUSED"
	StateStopped ControllerState = "STOPPED"
)

// Sentinel lifecycle errors
var (
	ErrAlreadyStarted = errors.New("controller has already been started")
	ErrAlreadyStopped = errors.New("controller has already stopped")
)

type controlCmd int

const (
	cmdPause controlCmd = iota
	cmdResume
	cmdStop
	cmdCheckpoint
)

type checkpointResult struct {
	cp  *state.Checkpoint
	err error
}

type controlRequest struct {
	cmd            controlCmd
	ackChan        chan struct{}
	checkpointChan chan checkpointResult
}

// Config specifies the runtime configuration for a crawl session.
type Config struct {
	StartURL           string
	WorkerCount        int
	MaxPages           int
	MaxDepth           int
	RequestTimeout     time.Duration
	StorageDir         string
	CheckpointDir      string
	CheckpointInterval time.Duration
	SameDomainOnly     bool
	AllowLocal         bool
	RespectRobots      *bool          // Defaults to true when nil (RFC 9309 robots.txt compliance)
	DomainDelay        *time.Duration // Minimum per-domain request spacing (defaults to 500ms when nil; 0 disables pacing)
	MaxRetries         *int           // Maximum automatic retry attempts per URL (defaults to 3 when nil; 0 disables retries)
	SessionID          string         // Preserves session ID across recovery
	CumulativeElapsed  time.Duration  // Cumulative elapsed runtime from previous sessions
	InitialSequence    int64          // Checkpoint sequence to resume monotonically from
	IsResumed          bool           // Indicates this is a resumed crawl session
}

// EffectiveRespectRobots reports whether robots.txt enforcement is enabled (default true when nil).
func (cfg Config) EffectiveRespectRobots() bool {
	return cfg.RespectRobots == nil || *cfg.RespectRobots
}

// EffectiveDomainDelay returns the configured per-domain pacing delay,
// defaulting to DefaultDomainDelay (500ms) when nil and clamping negative values to 0.
func (cfg Config) EffectiveDomainDelay() time.Duration {
	if cfg.DomainDelay == nil {
		return DefaultDomainDelay
	}
	if *cfg.DomainDelay < 0 {
		return 0
	}
	return *cfg.DomainDelay
}

// EffectiveMaxRetries returns the configured automatic retry budget,
// defaulting to DefaultMaxRetries (3) when nil and clamping negative values to 0.
func (cfg Config) EffectiveMaxRetries() int {
	if cfg.MaxRetries == nil {
		return DefaultMaxRetries
	}
	if *cfg.MaxRetries < 0 {
		return 0
	}
	return *cfg.MaxRetries
}

// Controller coordinates the crawling session, acts as the single scheduler,
// manages the worker pool, triggers periodic checkpoints, handles runtime pause/resume,
// and detects crawl completion.
//
// OS CONCEPT - SINGLE OWNER SCHEDULER & DEADLOCK AVOIDANCE:
// In classical multithreaded systems, deadlock occurs when producer and consumer mutually
// block on each other's full buffers (Controller blocked sending to full Job channel while
// Workers are blocked sending to full Results channel).
//
// CrawlSync prevents this deadlock using an internal pending slice combined with a dynamic
// select multiplexer. If the jobs channel is full or the controller is paused, the controller
// does not block; it remains continuously ready to drain the results channel and handle control requests.
type Controller struct {
	config          Config
	sessionID       string
	urlStore        URLStore
	sessionStore    SessionStore
	frontierFactory func(userDelay time.Duration, respectRobots bool, workerCount int) Frontier
	workerPool      *WorkerPool
	fetcher         *fetcher.Fetcher
	robotsCache     *fetcher.RobotsCache

	// Synchronization & Goroutine management
	wg sync.WaitGroup

	// Runtime control & state management (Phase 5 & 6)
	stateMu           sync.RWMutex
	state             ControllerState
	started           bool
	controlChan       chan controlRequest
	doneChan          chan struct{}
	doneOnce          sync.Once
	stopCancel        context.CancelFunc
	cumulativeElapsed time.Duration
	sessionStartTime  time.Time
	isResumed         bool
}

// NewController creates and initializes a Controller with its default single-node components.
func NewController(cfg Config, mgr *urlmanager.Manager) (*Controller, error) {
	var deps Deps
	if mgr != nil {
		deps.URLStore = mgr
	}
	return NewControllerWithDeps(cfg, deps)
}

// NewControllerWithDeps creates and initializes a Controller with optional injected dependencies.
// Any nil field in deps defaults to its single-node implementation.
func NewControllerWithDeps(cfg Config, deps Deps) (*Controller, error) {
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

	urlStore := deps.URLStore
	if urlStore == nil {
		urlStore = urlmanager.NewManager()
	}

	sessionStore := deps.SessionStore
	if sessionStore == nil {
		sessionStore = state.NewCheckpointManager(cfg.CheckpointDir)
	}

	pageStore := deps.PageStore
	if pageStore == nil {
		pageStore = NewLocalPageStore(cfg.StorageDir)
	}

	frontierFactory := deps.FrontierFactory
	if frontierFactory == nil {
		frontierFactory = func(userDelay time.Duration, respectRobots bool, workerCount int) Frontier {
			return NewHostFrontier(userDelay, respectRobots, workerCount)
		}
	}

	var seedHost string
	if parsed, err := url.Parse(cfg.StartURL); err == nil {
		seedHost = parsed.Hostname()
	}

	f := fetcher.New(fetcher.Config{
		Timeout:        cfg.RequestTimeout,
		AllowLocal:     cfg.AllowLocal,
		MaxBodySize:    5 * 1024 * 1024,
		SameDomainOnly: cfg.SameDomainOnly,
		SeedHost:       seedHost,
	})

	wp := NewWorkerPool(cfg.WorkerCount, f, cfg.StorageDir, cfg.SameDomainOnly)
	respectRobots := cfg.EffectiveRespectRobots()
	var robotsCache *fetcher.RobotsCache
	if respectRobots {
		robotsCache = fetcher.NewRobotsCache(fetcher.RobotsConfig{
			Timeout:    cfg.RequestTimeout,
			AllowLocal: cfg.AllowLocal,
			Transport:  f.Transport(),
		})
	}
	wp.SetRobotsPolicy(robotsCache, respectRobots)
	wp.SetPageStore(pageStore)

	if cfg.InitialSequence > 0 {
		sessionStore.SetSaveCount(cfg.InitialSequence)
	}

	sessID := cfg.SessionID
	if sessID == "" {
		var err error
		sessID, err = state.GenerateSessionID()
		if err != nil {
			if robotsCache != nil {
				robotsCache.Close()
			}
			return nil, fmt.Errorf("failed to generate session id: %w", err)
		}
	}

	return &Controller{
		config:            cfg,
		sessionID:         sessID,
		urlStore:          urlStore,
		sessionStore:      sessionStore,
		frontierFactory:   frontierFactory,
		workerPool:        wp,
		fetcher:           f,
		robotsCache:       robotsCache,
		state:             StateReady,
		controlChan:       make(chan controlRequest, 10),
		doneChan:          make(chan struct{}),
		cumulativeElapsed: cfg.CumulativeElapsed,
		isResumed:         cfg.IsResumed,
	}, nil
}

// Run executes the complete crawl lifecycle from start URL until completion condition is met.
//
// OS CONCEPTS DEMONSTRATED:
// 1. Thread Pool Lifecycle: Worker pool spawned, jobs dispatched, channels drained and closed.
// 2. Preemption & Cancellation: Respects context.Context cancellation signals.
// 3. Runtime Scheduling Control: Dynamic select multiplexing enables pause/resume without busy loops.
// 4. Periodic Checkpointing & Durability: Checkpoint taken at clean event-loop boundaries.
// 5. Termination Detection: Crawl ends when: (pending in queue == 0) AND (in-flight jobs == 0).
func (c *Controller) Run(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	c.stateMu.Lock()
	if c.started {
		c.stateMu.Unlock()
		return ErrAlreadyStarted
	}
	if c.state == StateStopped {
		c.stateMu.Unlock()
		return ErrAlreadyStopped
	}
	c.started = true
	isInitiallyPaused := (c.state == StatePaused)
	if !isInitiallyPaused {
		c.state = StateRunning
	}
	c.sessionStartTime = time.Now()
	c.stopCancel = cancel
	c.stateMu.Unlock()

	defer func() {
		c.stateMu.Lock()
		c.state = StateStopped
		c.stateMu.Unlock()
		c.closeDone()
	}()
	defer func() {
		if c.robotsCache != nil {
			c.robotsCache.Close()
		}
	}()

	// 1. Initialize HostFrontier scheduler
	// OS CONCEPT - STATE RECONSTRUCTION & RESUME:
	// In a fresh crawl, the seed URL is scheduled into URLManager and enqueued into HostFrontier.
	// In a recovered session, HostFrontier is reconstructed from both pending and retrying items
	// in URLManager, preserving RetryCount and future NextRetryAt backoff windows.
	frontier := c.frontierFactory(c.config.EffectiveDomainDelay(), c.config.EffectiveRespectRobots(), min(c.config.WorkerCount, 3))
	nowInit := time.Now()

	if !c.isResumed {
		sched, normStartURL, err := c.urlStore.TrySchedule(c.config.StartURL, 0)
		if err != nil {
			return fmt.Errorf("failed to schedule seed URL: %w", err)
		}
		if sched {
			frontier.Enqueue(Job{URL: normStartURL, Depth: 0}, nowInit)
		}
	} else {
		for _, item := range c.urlStore.GetPendingItems() {
			frontier.Enqueue(Job{
				URL:        item.Normalized,
				Depth:      item.Depth,
				RetryCount: item.RetryCount,
			}, nowInit)
		}
		for _, item := range c.urlStore.GetRetryingItems() {
			job := Job{
				URL:        item.Normalized,
				Depth:      item.Depth,
				RetryCount: item.RetryCount,
			}
			if item.NextRetryAt != nil && item.NextRetryAt.After(nowInit) {
				frontier.ScheduleRetry(job, *item.NextRetryAt, nowInit)
			} else {
				frontier.Enqueue(job, nowInit)
			}
		}

		if frontier.Len() == 0 {
			log.Println("[Controller] Session is already complete; no pending or retrying tasks remaining.")
			return nil
		}
	}

	// 2. Setup communication channels (Producer-Consumer Buffer)
	// jobsChan is unbuffered so jobs are dispatched directly to ready workers (rendezvous).
	// This ensures that when the controller pauses, no pre-buffered jobs linger in the channel,
	// strictly guaranteeing that no new HTTP requests are dispatched while paused.
	jobsChan := make(chan Job)
	resultsChan := make(chan CrawlResult, c.config.WorkerCount*2)

	// 3. Start worker pool
	c.workerPool.Start(ctx, jobsChan, resultsChan, &c.wg)

	// 4. Setup periodic checkpoint ticker and single-owner politeness timer (Go 1.23+ Stop/Reset safety)
	var checkpointChan <-chan time.Time
	if c.config.CheckpointInterval > 0 {
		ticker := time.NewTicker(c.config.CheckpointInterval)
		defer ticker.Stop()
		checkpointChan = ticker.C
	}

	politenessTimer := time.NewTimer(time.Hour)
	politenessTimer.Stop()
	defer politenessTimer.Stop()

	inFlight := 0
	paused := isInitiallyPaused
	var pausedAt time.Time
	if paused {
		pausedAt = time.Now()
	}

	shiftPausedTimers := func(now time.Time) {
		if pausedAt.IsZero() {
			return
		}
		delta := now.Sub(pausedAt)
		if delta > 0 {
			frontier.ShiftBackoffs(delta, now)
			c.urlStore.ShiftRetryingNextRetryAt(delta)
		}
		pausedAt = now
	}

	// 6. Main Event Loop
	for {
		// Check completion condition:
		// Both the frontier queue must be empty AND no jobs may be in-flight.
		// OS CONCEPT: A paused crawler with pending/retrying work does NOT terminate because frontier.Len() > 0.
		// Crawl terminates only when genuinely completed with zero queued and zero in-flight tasks.
		if frontier.Len() == 0 && inFlight == 0 {
			break
		}

		// Dynamically enable/disable sending into jobsChan and timer wakeups in the select statement.
		var sendChan chan Job
		var timerChan <-chan time.Time
		var nextJob Job
		var nextHost string
		var fromRetry bool

		if !paused {
			now := time.Now()
			var ok bool
			var wakeAt time.Time
			nextJob, nextHost, fromRetry, ok, wakeAt = frontier.PeekReady(now)
			if ok {
				politenessTimer.Stop()
				sendChan = jobsChan
			} else if !wakeAt.IsZero() {
				waitDur := wakeAt.Sub(now)
				if waitDur < time.Millisecond {
					waitDur = time.Millisecond
				}
				politenessTimer.Reset(waitDur)
				timerChan = politenessTimer.C
			} else {
				politenessTimer.Stop()
			}
		} else {
			politenessTimer.Stop()
		}

		select {
		case <-ctx.Done():
			// Context canceled (timeout, interruption, or graceful stop)
			if c.robotsCache != nil {
				c.robotsCache.Close()
			}
			close(jobsChan)
			c.wg.Wait()

			// Shift pre-existing paused timers once BEFORE draining resultsChan so
			// newly drained retry records are never double-shifted.
			if paused {
				shiftPausedTimers(time.Now())
			}

			// OS CONCEPT - SHUTDOWN RESULT DRAINING:
			// Workers may have finished downloading and saving pages, sending CrawlResult
			// into the buffered resultsChan right before terminating.
			// Drain all remaining results so successfully saved pages are marked completed,
			// their discovered URLs are recorded, and interrupted jobs remain in_progress.
			for {
				select {
				case res := <-resultsChan:
					inFlight--
					c.handleCrawlResult(res, frontier, false)
				default:
					goto Drained
				}
			}
		Drained:
			_ = c.saveCheckpoint("shutdown")
			return ctx.Err()

		case req := <-c.controlChan:
			// OS CONCEPT - RUNTIME CONTROL COMMAND MULTIPLEXING:
			// Handle Pause, Resume, Stop, and Checkpoint requests sequentially within the single-owner scheduler loop.
			switch req.cmd {
			case cmdPause:
				if !paused {
					paused = true
					pausedAt = time.Now()
					politenessTimer.Stop()
					c.stateMu.Lock()
					c.state = StatePaused
					c.stateMu.Unlock()
					log.Println("[Controller] Crawl session paused")
				}
				req.ackChan <- struct{}{}

			case cmdResume:
				if paused {
					shiftPausedTimers(time.Now())
					paused = false
					pausedAt = time.Time{}
					c.stateMu.Lock()
					c.state = StateRunning
					c.stateMu.Unlock()
					log.Println("[Controller] Crawl session resumed")
				}
				req.ackChan <- struct{}{}

			case cmdStop:
				if req.ackChan != nil {
					req.ackChan <- struct{}{}
				}
				cancel()

			case cmdCheckpoint:
				if paused {
					shiftPausedTimers(time.Now())
				}
				cp, err := c.doSaveCheckpoint("manual")
				if req.checkpointChan != nil {
					req.checkpointChan <- checkpointResult{cp: cp, err: err}
				}
			}

		case sendChan <- nextJob:
			// Dispatched job into worker channel; commit token consumption and sub-queue pop.
			frontier.ConfirmDispatched(nextHost, fromRetry, time.Now())
			inFlight++

			// Mark URL as in_progress immediately upon dispatch into the channel.
			// Check error to ensure accounting consistency between inFlight and URL Manager.
			if err := c.urlStore.MarkInProgress(nextJob.URL); err != nil {
				log.Printf("[Controller WARN] failed transitioning %s to in_progress: %v", nextJob.URL, err)
				inFlight--
			}

		case res := <-resultsChan:
			// Worker returned a result for a completed or failed job.
			// Note: Even while paused, results from already-dispatched workers continue to be processed.
			inFlight--
			if paused {
				shiftPausedTimers(time.Now())
			}
			c.handleCrawlResult(res, frontier, true)

		case <-timerChan:
			// Politeness timer expired; loop top will re-evaluate frontier.PeekReady(time.Now()).

		case <-checkpointChan:
			// OS CONCEPT - CONSISTENT SNAPSHOT BOUNDARY:
			// Periodic checkpoint fires at the top of the event loop.
			// Continues to function while paused, capturing any completed in-flight results.
			if paused {
				shiftPausedTimers(time.Now())
			}
			_ = c.saveCheckpoint("periodic")
		}
	}

	// 7. Graceful Termination Sequence:
	close(jobsChan)

	// Wait for all workers to notice EOF on jobsChan and terminate their goroutines
	c.wg.Wait()

	// Drain any remaining results in channel before saving completion checkpoint
	for {
		select {
		case res := <-resultsChan:
			inFlight--
			c.handleCrawlResult(res, frontier, false)
		default:
			goto Finished
		}
	}
Finished:
	// Capture final checkpoint upon natural crawl completion
	_ = c.saveCheckpoint("completion")

	return nil
}

// Pause pauses job dispatch without cancelling active workers or dropping state.
// Idempotent: safe to call repeatedly or when stopped.
func (c *Controller) Pause() error {
	return c.transitionControl(StatePaused, cmdPause)
}

// Resume unpauses job dispatch.
// Idempotent: safe to call repeatedly or when stopped.
func (c *Controller) Resume() error {
	return c.transitionControl(StateRunning, cmdResume)
}

func (c *Controller) transitionControl(target ControllerState, cmd controlCmd) error {
	c.stateMu.RLock()
	st := c.state
	c.stateMu.RUnlock()

	if st == StateStopped || st == target {
		return nil
	}
	if st == StateReady {
		c.stateMu.Lock()
		c.state = target
		c.stateMu.Unlock()
		return nil
	}

	ack := make(chan struct{}, 1)
	req := controlRequest{
		cmd:     cmd,
		ackChan: ack,
	}

	select {
	case c.controlChan <- req:
		select {
		case <-ack:
			return nil
		case <-c.doneChan:
			return nil
		}
	case <-c.doneChan:
		return nil
	}
}

// Stop initiates a clean graceful shutdown of the controller.
// Idempotent: safe to call repeatedly or when already stopped.
func (c *Controller) Stop() error {
	c.stateMu.Lock()
	if c.state == StateStopped {
		c.stateMu.Unlock()
		return nil
	}
	cancel := c.stopCancel
	if cancel == nil {
		c.state = StateStopped
		c.stateMu.Unlock()
		c.closeDone()
		return nil
	}
	c.stateMu.Unlock()

	cancel()
	<-c.doneChan
	return nil
}

// State returns the current operational state of the controller.
func (c *Controller) State() ControllerState {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.state
}

// IsPaused reports whether the controller is currently paused.
func (c *Controller) IsPaused() bool {
	return c.State() == StatePaused
}

// IsRunning reports whether the controller is actively dispatching jobs.
func (c *Controller) IsRunning() bool {
	return c.State() == StateRunning
}

// IsStopped reports whether the controller has terminated.
func (c *Controller) IsStopped() bool {
	return c.State() == StateStopped
}

func (c *Controller) closeDone() {
	c.doneOnce.Do(func() {
		close(c.doneChan)
	})
}

// handleCrawlResult applies the status transition for a finished worker job.
// If allowNewPending is true, newly discovered links and retry jobs are queued into HostFrontier.
// If allowNewPending is false (e.g. during shutdown), newly discovered links and retrying URLs are
// recorded in URLManager for checkpoint durability without queuing dispatch jobs.
func (c *Controller) handleCrawlResult(res CrawlResult, frontier Frontier, allowNewPending bool) {
	now := time.Now()
	hostKey := normalizeHostKey(res.URL)

	if res.Error != nil {
		if IsInterruptedError(res.Error) {
			// Interrupted job: Do NOT mark failed; preserve in_progress status for recovery
			log.Printf("[Controller INFO] URL processing interrupted for %s: %v", res.URL, res.Error)
			return
		}

		if c.config.EffectiveRespectRobots() && res.CrawlDelay > 0 && frontier != nil {
			frontier.ObserveCrawlDelay(hostKey, res.CrawlDelay, now)
		}

		policy := DefaultBackoffPolicy()
		maxRetries := c.config.EffectiveMaxRetries()

		if res.HasRetryAfter && policy.ExceedsMax(res.RetryAfter) {
			failErr := fmt.Errorf("%w: Retry-After %v exceeds max backoff %v", res.Error, res.RetryAfter, policy.Max)
			if err := c.urlStore.MarkFailed(res.URL, res.StatusCode, failErr); err != nil {
				log.Printf("[Controller WARN] failed transitioning %s to failed: %v", res.URL, err)
			}
			return
		}

		if res.Retryable && res.RetryCount < maxRetries {
			nextCount := res.RetryCount + 1
			var delay time.Duration
			if res.HasRetryAfter {
				delay = res.RetryAfter
			} else {
				delay = policy.FullJitter(res.RetryCount)
			}
			nextAt := now.Add(delay)
			if err := c.urlStore.MarkRetrying(res.URL, res.StatusCode, res.Error, nextCount, nextAt); err != nil {
				log.Printf("[Controller WARN] failed transitioning %s to retrying: %v", res.URL, err)
			}
			if allowNewPending && frontier != nil {
				frontier.ScheduleRetry(Job{
					URL:        res.URL,
					Depth:      res.Depth,
					RetryCount: nextCount,
				}, nextAt, now)
				if res.StatusCode == http.StatusTooManyRequests || res.HasRetryAfter {
					frontier.SetHostCooldown(hostKey, nextAt, now)
				}
			}
			return
		}

		if err := c.urlStore.MarkFailed(res.URL, res.StatusCode, res.Error); err != nil {
			log.Printf("[Controller WARN] failed transitioning %s to failed: %v", res.URL, err)
		}
		if allowNewPending && frontier != nil && (res.StatusCode == http.StatusTooManyRequests || (res.HasRetryAfter && !policy.ExceedsMax(res.RetryAfter))) {
			cooldown := res.RetryAfter
			if !res.HasRetryAfter {
				cooldown = policy.FullJitter(res.RetryCount)
			}
			frontier.SetHostCooldown(hostKey, now.Add(cooldown), now)
		}
		return
	}

	// Rule 1: Mark completed only when HTML was successfully saved to disk.
	// Record size, duration, and saved file path metadata.
	if err := c.urlStore.MarkCompletedWithMetadata(res.URL, res.StatusCode, res.Size, res.Duration, res.SavedPath); err != nil {
		log.Printf("[Controller WARN] failed transitioning %s to completed: %v", res.URL, err)
	}

	if c.config.EffectiveRespectRobots() && res.CrawlDelay > 0 && frontier != nil {
		frontier.ObserveCrawlDelay(hostKey, res.CrawlDelay, now)
	}

	// Discover and schedule new links
	c.scheduleDiscoveredLinks(frontier, res.DiscoveredLinks, res.Depth+1, allowNewPending, now)
}

// saveCheckpoint captures a consistent snapshot of the URL Manager and commits it to disk.
// Checkpoint errors are logged but do not crash the crawler.
func (c *Controller) saveCheckpoint(reason string) error {
	_, err := c.doSaveCheckpoint(reason)
	return err
}

func (c *Controller) doSaveCheckpoint(reason string) (*state.Checkpoint, error) {
	snap := c.urlStore.Snapshot()

	respectRobots := c.config.EffectiveRespectRobots()
	domainDelayMs := c.config.EffectiveDomainDelay().Milliseconds()
	maxRetries := c.config.EffectiveMaxRetries()
	checkpointCfg := state.CheckpointConfig{
		StartURL:       c.config.StartURL,
		WorkerCount:    c.config.WorkerCount,
		MaxPages:       c.config.MaxPages,
		MaxDepth:       c.config.MaxDepth,
		RequestTimeout: c.config.RequestTimeout.String(),
		SameDomainOnly: c.config.SameDomainOnly,
		RespectRobots:  &respectRobots,
		DomainDelayMs:  &domainDelayMs,
		MaxRetries:     &maxRetries,
		StorageDir:     c.config.StorageDir,
	}

	totalElapsed := c.CumulativeElapsed()

	cp, err := c.sessionStore.Save(c.sessionID, checkpointCfg, snap, totalElapsed)
	if err != nil {
		log.Printf("[Checkpoint WARN] Failed saving %s checkpoint: %v", reason, err)
		return nil, err
	}

	log.Printf("[Checkpoint] Successfully saved %s checkpoint #%d (Discovered: %d, Completed: %d, Pending: %d, Retrying: %d, RobotsBlocked: %d)",
		reason, cp.Sequence, snap.Stats.TotalDiscovered, snap.Stats.Completed, snap.Stats.Pending, snap.Stats.Retrying, snap.Stats.RobotsBlocked)
	return cp, nil
}

// CreateCheckpoint manually triggers an immediate checkpoint save.
// OS CONCEPT - ATOMIC SNAPSHOT CONSISTENCY:
// When the controller is running or paused, the request is multiplexed through the
// event loop to ensure it executes at a clean boundary where no partial result processing
// (e.g. parent marked completed but discovered children not yet scheduled) is underway.
func (c *Controller) CreateCheckpoint() (*state.Checkpoint, error) {
	c.stateMu.RLock()
	st := c.state
	c.stateMu.RUnlock()

	// If controller is ready or stopped, no worker or event-loop interleaving can occur.
	if st == StateReady || st == StateStopped {
		return c.doSaveCheckpoint("manual")
	}

	cpChan := make(chan checkpointResult, 1)
	req := controlRequest{
		cmd:            cmdCheckpoint,
		checkpointChan: cpChan,
	}

	select {
	case c.controlChan <- req:
		select {
		case res := <-cpChan:
			return res.cp, res.err
		case <-c.doneChan:
			return c.doSaveCheckpoint("manual")
		}
	case <-c.doneChan:
		return c.doSaveCheckpoint("manual")
	}
}

// scheduleDiscoveredLinks filters and schedules newly extracted hyperlinks.
// Only the Controller modifies the scheduling state; workers only return discovered URLs.
func (c *Controller) scheduleDiscoveredLinks(frontier Frontier, links []string, nextDepth int, allowNewPending bool, now time.Time) {
	// Respect max depth bound (MaxDepth < 0 disables depth limit; 0 limits to seed URL)
	if c.config.MaxDepth >= 0 && nextDepth > c.config.MaxDepth {
		return
	}

	// Hoist TotalDiscovered lookup before the loop to avoid per-link GetStats() scans (D-04, PERF-01).
	discovered := 0
	if c.config.MaxPages > 0 {
		discovered = c.urlStore.GetStats().TotalDiscovered
		if discovered >= c.config.MaxPages {
			return
		}
	}

	for _, link := range links {
		// Respect max pages limit if configured (includes seed URL)
		if c.config.MaxPages > 0 && discovered >= c.config.MaxPages {
			return
		}

		// Atomically attempt to schedule link
		newlyScheduled, normURL, err := c.urlStore.TrySchedule(link, nextDepth)
		if err == nil && newlyScheduled {
			discovered++
			if allowNewPending && frontier != nil {
				frontier.Enqueue(Job{
					URL:   normURL,
					Depth: nextDepth,
				}, now)
			}
		}
	}
}

// SessionID returns the unique session identifier for this crawl session.
func (c *Controller) SessionID() string {
	return c.sessionID
}

// CumulativeElapsed returns total crawl runtime across original and recovered sessions.
func (c *Controller) CumulativeElapsed() time.Duration {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	if c.sessionStartTime.IsZero() {
		return c.cumulativeElapsed
	}
	return c.cumulativeElapsed + time.Since(c.sessionStartTime)
}

// IsResumed reports whether this controller was initialized as a recovered session.
func (c *Controller) IsResumed() bool {
	return c.isResumed
}

// CheckpointManager returns the associated CheckpointManager when backed by the default store,
// or nil if a custom SessionStore was injected via NewControllerWithDeps.
func (c *Controller) CheckpointManager() *state.CheckpointManager {
	cm, _ := c.sessionStore.(*state.CheckpointManager)
	return cm
}

// GetWorkerStates returns the live worker monitor data.
func (c *Controller) GetWorkerStates() []WorkerInfo {
	return c.workerPool.GetWorkerStates()
}

// GetStats retrieves URL tracking statistics.
func (c *Controller) GetStats() urlmanager.Stats {
	return c.urlStore.GetStats()
}

// GetURLManager exposes the underlying URL Manager when backed by the default store,
// or nil if a custom URLStore was injected via NewControllerWithDeps.
func (c *Controller) GetURLManager() *urlmanager.Manager {
	mgr, _ := c.urlStore.(*urlmanager.Manager)
	return mgr
}

// GetURLStore exposes the underlying URLStore interface.
func (c *Controller) GetURLStore() URLStore {
	return c.urlStore
}
