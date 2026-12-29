package cluster

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"crawlsync/internal/fetcher"
	"crawlsync/internal/parser"
)

const (
	defaultControlHTTPTimeout = 10 * time.Second
	defaultAckHTTPTimeout     = 30 * time.Second
	defaultShutdownTimeout    = 5 * time.Second
	maxResponseEnvelopeBytes  = 1 << 20
)

// reportRetryDelays spaces the extra attempts to deliver an ACK/NACK after a transient failure.
var reportRetryDelays = []time.Duration{250 * time.Millisecond, 1 * time.Second}

// WorkerConfig configures a stateless distributed crawl worker node.
type WorkerConfig struct {
	CoordinatorURL  string
	WorkerID        string
	Concurrency     int
	AllowLocal      bool
	ClusterToken    string
	ShutdownTimeout time.Duration
	UserAgent       string
}

type fetcherCacheKey struct {
	seedHost       string
	sameDomainOnly bool
	timeoutMs      int64
}

type apiEnvelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   *apiErrorBody   `json:"error"`
}

type apiErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type httpStatusError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *httpStatusError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("coordinator HTTP %d (%s): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("coordinator HTTP %d", e.StatusCode)
}

func isHTTPStatus(err error, code int) bool {
	var se *httpStatusError
	return errors.As(err, &se) && se.StatusCode == code
}

// GenerateWorkerID returns a sanitized worker identifier combining the local hostname
// (or "worker" fallback) with 8 cryptographically random lowercase hex characters.
func GenerateWorkerID() string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("worker-%d", time.Now().UnixNano()&0xffffffff)
	}
	suffix := hex.EncodeToString(buf[:])

	host, err := os.Hostname()
	if err != nil {
		return "worker-" + suffix
	}
	var sb strings.Builder
	for i := 0; i < len(host) && sb.Len() < 64; i++ {
		ch := host[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '_' || ch == '-' {
			sb.WriteByte(ch)
		} else {
			sb.WriteByte('-')
		}
	}
	prefix := strings.Trim(sb.String(), "-._")
	if prefix == "" {
		prefix = "worker"
	}
	return prefix + "-" + suffix
}

// Worker is a stateless HTTP client runner that leases tasks from a Coordinator,
// fetches HTML via fetcher.Fetcher (enforcing worker-local AllowLocal), extracts links
// via parser.ExtractLinks, and uploads outcomes back via ACK/NACK.
//
// Worker never fetches /robots.txt and never writes HTML pages to disk.
type Worker struct {
	cfg     WorkerConfig
	baseURL string
	client  *http.Client

	fetcherMu sync.Mutex
	fetchers  map[fetcherCacheKey]*fetcher.Fetcher

	leaseMu      sync.Mutex
	activeLeases map[string]LeasedTask

	timingMu          sync.RWMutex
	leaseTTL          time.Duration
	heartbeatInterval time.Duration
}

// NewWorker validates cfg and constructs a stateless Worker runner.
func NewWorker(cfg WorkerConfig) (*Worker, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.CoordinatorURL), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("%w: invalid coordinator URL", ErrInvalidRequest)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: coordinator URL must use http or https", ErrInvalidRequest)
	}
	if cfg.WorkerID == "" {
		cfg.WorkerID = GenerateWorkerID()
	}
	if err := ValidateWorkerID(cfg.WorkerID); err != nil {
		return nil, err
	}
	if cfg.Concurrency == 0 {
		cfg.Concurrency = 1
	}
	if cfg.Concurrency < 1 || cfg.Concurrency > 64 {
		return nil, fmt.Errorf("%w: worker concurrency must be between 1 and 64", ErrInvalidRequest)
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = defaultShutdownTimeout
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = fetcher.DefaultUserAgent
	}

	return &Worker{
		cfg:               cfg,
		baseURL:           baseURL,
		client:            &http.Client{Timeout: 0},
		fetchers:          make(map[fetcherCacheKey]*fetcher.Fetcher),
		activeLeases:      make(map[string]LeasedTask),
		leaseTTL:          DefaultLeaseTTL,
		heartbeatInterval: DefaultHeartbeatInterval,
	}, nil
}

// WorkerID returns the worker's validated identifier.
func (w *Worker) WorkerID() string {
	return w.cfg.WorkerID
}

// Run registers with the Coordinator, runs background heartbeats and concurrent fetch loops,
// and performs graceful shutdown (draining heartbeat + worker_shutdown NACKs) on ctx cancel.
func (w *Worker) Run(ctx context.Context) error {
	regResp, err := w.register(ctx)
	if err != nil {
		return fmt.Errorf("worker registration failed: %w", err)
	}
	w.updateTimings(regResp.LeaseTTLMs, regResp.HeartbeatIntervalMs)

	hbCtx, hbCancel := context.WithCancel(ctx)
	var hbWg sync.WaitGroup
	hbWg.Add(1)
	go func() {
		defer hbWg.Done()
		w.heartbeatLoop(hbCtx)
	}()

	var taskWg sync.WaitGroup
	doneCh := make(chan struct{}, w.cfg.Concurrency)
	inFlight := 0

	shutdown := func() error {
		hbCancel()
		hbWg.Wait()

		shutCtx, shutCancel := context.WithTimeout(context.Background(), w.cfg.ShutdownTimeout)
		defer shutCancel()

		// Notify coordinator that this worker is draining so no new leases are issued.
		if _, err := w.sendHeartbeat(shutCtx, true); err != nil && !isHTTPStatus(err, http.StatusNotFound) {
			log.Printf("[Worker %s WARN] draining heartbeat failed: %v", w.cfg.WorkerID, err)
		}

		// Wait for in-flight fetch goroutines to observe ctx cancellation and exit.
		taskWg.Wait()

		// Release all still-active leases immediately with reason worker_shutdown.
		remaining := w.drainActiveLeases()
		for _, lease := range remaining {
			_, nackErr := w.nackTask(shutCtx, lease.LeaseID, TaskNackRequest{
				WorkerID:  w.cfg.WorkerID,
				SessionID: lease.SessionID,
				Reason:    ReasonWorkerShutdown,
			})
			if nackErr != nil && !isHTTPStatus(nackErr, http.StatusConflict) {
				log.Printf("[Worker %s WARN] shutdown NACK failed for lease %s: %v", w.cfg.WorkerID, lease.LeaseID, nackErr)
			}
		}

		return ctx.Err()
	}

	for {
		// Reap completed fetch goroutines without blocking.
		for {
			select {
			case <-doneCh:
				inFlight--
			default:
				goto Reaped
			}
		}
	Reaped:
		if ctx.Err() != nil {
			return shutdown()
		}

		freeSlots := w.cfg.Concurrency - inFlight
		if freeSlots <= 0 {
			select {
			case <-ctx.Done():
				return shutdown()
			case <-doneCh:
				inFlight--
			}
			continue
		}

		claimResp, claimErr := w.claimTasks(ctx, freeSlots)
		if claimErr != nil {
			if ctx.Err() != nil {
				return shutdown()
			}
			if isHTTPStatus(claimErr, http.StatusNotFound) {
				if reReg, reErr := w.register(ctx); reErr == nil {
					w.updateTimings(reReg.LeaseTTLMs, reReg.HeartbeatIntervalMs)
					continue
				}
			} else {
				log.Printf("[Worker %s WARN] task claim failed: %v", w.cfg.WorkerID, claimErr)
			}
			if !waitPoll(ctx, doneCh, &inFlight, 250*time.Millisecond) {
				return shutdown()
			}
			continue
		}

		if len(claimResp.Tasks) == 0 {
			waitDur := time.Duration(claimResp.PollAfterMs) * time.Millisecond
			if waitDur < 25*time.Millisecond {
				waitDur = 25 * time.Millisecond
			}
			if waitDur > 5*time.Second {
				waitDur = 5 * time.Second
			}
			if !waitPoll(ctx, doneCh, &inFlight, waitDur) {
				return shutdown()
			}
			continue
		}

		for _, task := range claimResp.Tasks {
			w.addActiveLease(task)
			inFlight++
			taskWg.Add(1)
			go func(t LeasedTask) {
				defer taskWg.Done()
				defer func() {
					doneCh <- struct{}{}
				}()
				w.processTask(ctx, t)
			}(task)
		}
	}
}

func waitPoll(ctx context.Context, doneCh <-chan struct{}, inFlight *int, dur time.Duration) bool {
	timer := time.NewTimer(dur)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-doneCh:
		*inFlight--
		return true
	case <-timer.C:
		return true
	}
}

func (w *Worker) updateTimings(leaseTTLMs, heartbeatIntervalMs int64) {
	w.timingMu.Lock()
	if leaseTTLMs > 0 {
		w.leaseTTL = time.Duration(leaseTTLMs) * time.Millisecond
	}
	if heartbeatIntervalMs > 0 {
		w.heartbeatInterval = time.Duration(heartbeatIntervalMs) * time.Millisecond
	}
	w.timingMu.Unlock()
}

func (w *Worker) currentHeartbeatInterval() time.Duration {
	w.timingMu.RLock()
	d := w.heartbeatInterval
	w.timingMu.RUnlock()
	if d < 100*time.Millisecond {
		d = 100 * time.Millisecond
	}
	return d
}

func (w *Worker) heartbeatLoop(ctx context.Context) {
	for {
		interval := w.currentHeartbeatInterval()
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		resp, err := w.sendHeartbeat(ctx, false)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if isHTTPStatus(err, http.StatusNotFound) {
				log.Printf("[Worker %s INFO] heartbeat returned 404; re-registering", w.cfg.WorkerID)
				if regResp, regErr := w.register(ctx); regErr == nil {
					w.updateTimings(regResp.LeaseTTLMs, regResp.HeartbeatIntervalMs)
				} else if ctx.Err() == nil {
					log.Printf("[Worker %s WARN] re-registration failed: %v", w.cfg.WorkerID, regErr)
				}
				continue
			}
			log.Printf("[Worker %s WARN] heartbeat failed: %v", w.cfg.WorkerID, err)
			continue
		}
		w.updateTimings(resp.LeaseTTLMs, resp.HeartbeatIntervalMs)
	}
}

func (w *Worker) processTask(ctx context.Context, task LeasedTask) {
	f := w.getFetcher(task)
	fetchRes := f.Fetch(ctx, task.URL)

	// If shutting down, leave lease in activeLeases so shutdown() emits worker_shutdown NACK.
	if ctx.Err() != nil {
		return
	}

	if fetchRes.Error != nil {
		if fetchRes.Retryable {
			nackReq := TaskNackRequest{
				WorkerID:      w.cfg.WorkerID,
				SessionID:     task.SessionID,
				Reason:        ReasonRetryableError,
				StatusCode:    fetchRes.StatusCode,
				Error:         fetchRes.Error.Error(),
				RetryAfterMs:  fetchRes.RetryAfter.Milliseconds(),
				HasRetryAfter: fetchRes.HasRetryAfter,
				CrawlDelayMs:  fetchRes.CrawlDelay.Milliseconds(),
			}
			w.reportOutcome(ctx, task, "retryable NACK", func() error {
				_, err := w.nackTask(ctx, task.LeaseID, nackReq)
				return err
			})
			return
		}

		ackReq := TaskAckRequest{
			WorkerID:      w.cfg.WorkerID,
			SessionID:     task.SessionID,
			Outcome:       OutcomeFailed,
			StatusCode:    fetchRes.StatusCode,
			DurationMs:    fetchRes.Duration.Milliseconds(),
			CrawlDelayMs:  fetchRes.CrawlDelay.Milliseconds(),
			Error:         fetchRes.Error.Error(),
			RetryAfterMs:  fetchRes.RetryAfter.Milliseconds(),
			HasRetryAfter: fetchRes.HasRetryAfter,
		}
		w.reportOutcome(ctx, task, "failed-outcome ACK", func() error {
			_, err := w.ackTask(ctx, task.LeaseID, ackReq)
			return err
		})
		return
	}

	links, parseErr := parser.ExtractLinks(bytes.NewReader(fetchRes.Body), task.URL, parser.ParseOptions{
		SameDomainOnly: task.SameDomainOnly,
	})
	if parseErr != nil {
		log.Printf("[Worker %s WARN] non-fatal HTML parse warning for %s: %v", w.cfg.WorkerID, task.URL, parseErr)
		links = nil
	} else if len(links) > 0 {
		filtered := links[:0]
		for _, link := range links {
			if len(link) <= MaxLinkLength {
				filtered = append(filtered, link)
				if len(filtered) >= MaxAckLinks {
					break
				}
			}
		}
		links = filtered
	}

	ackReq := TaskAckRequest{
		WorkerID:     w.cfg.WorkerID,
		SessionID:    task.SessionID,
		Outcome:      OutcomeCompleted,
		StatusCode:   fetchRes.StatusCode,
		DurationMs:   fetchRes.Duration.Milliseconds(),
		ContentType:  fetchRes.ContentType,
		Body:         fetchRes.Body,
		Links:        links,
		CrawlDelayMs: fetchRes.CrawlDelay.Milliseconds(),
	}
	w.reportOutcome(ctx, task, "completed-outcome ACK", func() error {
		_, err := w.ackTask(ctx, task.LeaseID, ackReq)
		return err
	})
}

// reportOutcome delivers a task result, retrying transient failures with a short backoff.
// The lease stays active (and heartbeat-renewed) while retrying, and is dropped afterwards
// even if delivery failed, so the Coordinator can expire it and requeue the URL.
// On shutdown the lease is kept so shutdown() can release it with a worker_shutdown NACK.
func (w *Worker) reportOutcome(ctx context.Context, task LeasedTask, label string, send func() error) {
	var err error
	for attempt := 0; ; attempt++ {
		err = send()
		// A 409 means the lease is already settled, e.g. an earlier attempt succeeded
		// but its response was lost.
		if err == nil || isHTTPStatus(err, http.StatusConflict) {
			w.removeActiveLease(task.LeaseID)
			return
		}
		if ctx.Err() != nil {
			return
		}
		if attempt >= len(reportRetryDelays) || !isTransientReportError(err) {
			break
		}
		timer := time.NewTimer(reportRetryDelays[attempt])
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	log.Printf("[Worker %s WARN] %s failed for lease %s: %v", w.cfg.WorkerID, label, task.LeaseID, err)
	w.removeActiveLease(task.LeaseID)
}

// isTransientReportError reports whether resending the same ACK/NACK could succeed:
// network failures and 5xx responses, but not 4xx rejections.
func isTransientReportError(err error) bool {
	var se *httpStatusError
	if errors.As(err, &se) {
		return se.StatusCode >= 500
	}
	return true
}

// getFetcher returns a cached *fetcher.Fetcher keyed by (seedHost, sameDomainOnly, timeoutMs),
// always enforcing this worker's own AllowLocal configuration (never from server payload).
func (w *Worker) getFetcher(task LeasedTask) *fetcher.Fetcher {
	timeoutMs := task.RequestTimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = fetcher.DefaultTimeout.Milliseconds()
	}
	key := fetcherCacheKey{
		seedHost:       strings.ToLower(strings.TrimSpace(task.SeedHost)),
		sameDomainOnly: task.SameDomainOnly,
		timeoutMs:      timeoutMs,
	}

	w.fetcherMu.Lock()
	defer w.fetcherMu.Unlock()

	if f, ok := w.fetchers[key]; ok {
		return f
	}
	f := fetcher.New(fetcher.Config{
		Timeout:        time.Duration(timeoutMs) * time.Millisecond,
		UserAgent:      w.cfg.UserAgent,
		MaxBodySize:    fetcher.DefaultMaxBodySize,
		AllowLocal:     w.cfg.AllowLocal,
		SameDomainOnly: task.SameDomainOnly,
		SeedHost:       key.seedHost,
	})
	w.fetchers[key] = f
	return f
}

func (w *Worker) addActiveLease(task LeasedTask) {
	w.leaseMu.Lock()
	w.activeLeases[task.LeaseID] = task
	w.leaseMu.Unlock()
}

func (w *Worker) removeActiveLease(leaseID string) {
	w.leaseMu.Lock()
	delete(w.activeLeases, leaseID)
	w.leaseMu.Unlock()
}

func (w *Worker) activeLeaseIDs() []string {
	w.leaseMu.Lock()
	defer w.leaseMu.Unlock()

	ids := make([]string, 0, len(w.activeLeases))
	for id := range w.activeLeases {
		ids = append(ids, id)
	}
	return ids
}

func (w *Worker) drainActiveLeases() []LeasedTask {
	w.leaseMu.Lock()
	defer w.leaseMu.Unlock()

	out := make([]LeasedTask, 0, len(w.activeLeases))
	for id, task := range w.activeLeases {
		out = append(out, task)
		delete(w.activeLeases, id)
	}
	return out
}

func (w *Worker) register(ctx context.Context) (RegisterWorkerResponse, error) {
	var resp RegisterWorkerResponse
	err := w.postJSON(ctx, defaultControlHTTPTimeout, "/api/cluster/workers/register", RegisterWorkerRequest{
		WorkerID:    w.cfg.WorkerID,
		Concurrency: w.cfg.Concurrency,
	}, &resp)
	return resp, err
}

func (w *Worker) sendHeartbeat(ctx context.Context, draining bool) (HeartbeatResponse, error) {
	var resp HeartbeatResponse
	path := "/api/cluster/workers/" + url.PathEscape(w.cfg.WorkerID) + "/heartbeat"
	err := w.postJSON(ctx, defaultControlHTTPTimeout, path, HeartbeatRequest{
		Draining: draining,
		LeaseIDs: w.activeLeaseIDs(),
	}, &resp)
	return resp, err
}

func (w *Worker) claimTasks(ctx context.Context, maxTasks int) (ClaimTasksResponse, error) {
	var resp ClaimTasksResponse
	err := w.postJSON(ctx, defaultControlHTTPTimeout, "/api/cluster/tasks/claim", ClaimTasksRequest{
		WorkerID: w.cfg.WorkerID,
		MaxTasks: maxTasks,
	}, &resp)
	return resp, err
}

func (w *Worker) ackTask(ctx context.Context, leaseID string, req TaskAckRequest) (TaskAckResponse, error) {
	var resp TaskAckResponse
	path := "/api/cluster/tasks/" + url.PathEscape(leaseID) + "/ack"
	err := w.postJSON(ctx, defaultAckHTTPTimeout, path, req, &resp)
	return resp, err
}

func (w *Worker) nackTask(ctx context.Context, leaseID string, req TaskNackRequest) (TaskNackResponse, error) {
	var resp TaskNackResponse
	path := "/api/cluster/tasks/" + url.PathEscape(leaseID) + "/nack"
	err := w.postJSON(ctx, defaultControlHTTPTimeout, path, req, &resp)
	return resp, err
}

func (w *Worker) postJSON(parentCtx context.Context, timeout time.Duration, path string, body any, dst any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("failed encoding request body: %w", err)
	}

	reqCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, w.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed creating request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if w.cfg.ClusterToken != "" {
		req.Header.Set("Authorization", "Bearer "+w.cfg.ClusterToken)
	}

	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseEnvelopeBytes))
	if readErr != nil {
		return fmt.Errorf("failed reading coordinator response: %w", readErr)
	}

	var env apiEnvelope
	if jsonErr := json.Unmarshal(raw, &env); jsonErr != nil {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return &httpStatusError{StatusCode: resp.StatusCode, Message: strings.TrimSpace(string(raw))}
		}
		return fmt.Errorf("invalid coordinator JSON response: %w", jsonErr)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !env.Success {
		se := &httpStatusError{StatusCode: resp.StatusCode}
		if env.Error != nil {
			se.Code = env.Error.Code
			se.Message = env.Error.Message
		}
		return se
	}

	if dst != nil && len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, dst); err != nil {
			return fmt.Errorf("failed decoding coordinator response data: %w", err)
		}
	}
	return nil
}
