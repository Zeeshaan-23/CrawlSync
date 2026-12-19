# Phase 3: Per-Domain Rate Limiting & Retry/Backoff Scheduler - Pattern Map

**Mapped:** 2026-12-16
**Files analyzed:** 33 (4 new, 29 modified; plus `go.sum` updated by `go get` / `go mod tidy`)
**Analogs found:** 33 / 33 (with custom `BackoffPolicy` math in `internal/controller/backoff.go` and `container/heap` + `golang.org/x/time/rate` scheduler mechanics in `internal/controller/frontier.go` noted under No Analog Found)

## File Classification

| New/Modified File | Role | Data Flow | Closest Analog | Match Quality |
|-------------------|------|-----------|----------------|---------------|
| `go.mod` | config | transform | `go.mod` | exact (self) |
| `internal/fetcher/fetcher.go` | service | request-response | `internal/fetcher/fetcher.go`, `internal/fetcher/robots.go` | exact (self) |
| `internal/fetcher/fetcher_test.go` | test | request-response | `internal/fetcher/fetcher_test.go`, `internal/fetcher/robots_test.go` | exact (self) |
| `internal/controller/backoff.go` *(NEW)* | utility | transform | `internal/fetcher/robots.go` | partial (hybrid; see No Analog Found) |
| `internal/controller/backoff_test.go` *(NEW)* | test | transform | `internal/fetcher/robots_test.go`, `internal/fetcher/fetcher_test.go` | role-match |
| `internal/controller/frontier.go` *(NEW)* | service (scheduler) | event-driven | `internal/urlmanager/normalize.go`, `internal/fetcher/robots.go`, `internal/controller/controller.go` | partial (hybrid; see No Analog Found) |
| `internal/controller/frontier_test.go` *(NEW)* | test | event-driven | `internal/fetcher/robots_test.go`, `internal/urlmanager/manager_test.go` | role-match |
| `internal/controller/worker.go` | worker | request-response | `internal/controller/worker.go` | exact (self) |
| `internal/controller/controller.go` | controller | event-driven | `internal/controller/controller.go` | exact (self) |
| `internal/controller/controller_test.go` | test | event-driven | `internal/controller/controller_test.go` | exact (self) |
| `internal/controller/pause_deterministic_test.go` | test | event-driven | `internal/controller/pause_deterministic_test.go` | exact (self) |
| `internal/controller/recovery_test.go` | test | file-I/O | `internal/controller/recovery_test.go` | exact (self) |
| `internal/urlmanager/manager.go` | store | CRUD | `internal/urlmanager/manager.go` | exact (self) |
| `internal/urlmanager/manager_test.go` | test | CRUD | `internal/urlmanager/manager_test.go`, `internal/controller/recovery_test.go` | exact (self) |
| `internal/state/checkpoint.go` | model | file-I/O | `internal/state/checkpoint.go` | exact (self) |
| `internal/state/recovery.go` | utility (validator) | transform | `internal/state/recovery.go` | exact (self) |
| `internal/state/recovery_test.go` | test | file-I/O | `internal/state/recovery_test.go` | exact (self) |
| `internal/server/models.go` | model | request-response | `internal/server/models.go` | exact (self) |
| `internal/server/service.go` | service | request-response | `internal/server/service.go` | exact (self) |
| `internal/server/handlers.go` | controller | request-response | `internal/server/handlers.go` | exact (self) |
| `internal/server/handlers_url.go` | controller | request-response | `internal/server/handlers_url.go` | exact (self) |
| `internal/server/handlers_test.go` | test | request-response | `internal/server/handlers_test.go` | exact (self) |
| `internal/server/service_test.go` | test | request-response | `internal/server/service_test.go` | exact (self) |
| `internal/server/pause_http_test.go` | test | request-response | `internal/server/pause_http_test.go` | exact (self) |
| `cmd/crawlsync/main.go` | cli | event-driven | `cmd/crawlsync/main.go` | exact (self) |
| `web/index.html` | view | UI | `web/index.html` | exact (self) |
| `web/css/styles.css` | config (style) | UI | `web/css/styles.css` | exact (self) |
| `web/js/api.js` | service (client) | request-response | `web/js/api.js` | exact (self) |
| `web/js/app.js` | controller | event-driven | `web/js/app.js` | exact (self) |
| `web/js/components.js` | component | transform | `web/js/components.js` | exact (self) |
| `web/js/dashboard.js` | controller | event-driven | `web/js/dashboard.js` | exact (self) |
| `testsite/server.py` | test-server | request-response | `testsite/server.py` | exact (self) |
| `scripts/run_e2e_mock.py` | test-e2e | batch | `scripts/run_e2e_mock.py` | exact (self) |

## Pattern Assignments

### `go.mod` (config, transform)

**Analog:** `go.mod` (self)

**Module & direct-require pattern** (`go.mod`, lines 1-9):
```go
module crawlsync

go 1.27.3

require (
	github.com/temoto/robotstxt v1.1.2
	golang.org/x/net v0.62.0
	golang.org/x/sync v0.25.0
)
```
*Guidance:* Preserve `go 1.27.3` and add `golang.org/x/time v0.16.0` via `go get golang.org/x/time@v0.16.0` (updating `go.sum` cleanly; zero transitive dependencies).

---

### `internal/fetcher/fetcher.go` (service, request-response)

**Analogs:** `internal/fetcher/fetcher.go` (self), `internal/fetcher/robots.go` (context cancellation vs client timeout check)

**FetchResult & sentinel errors pattern** (`internal/fetcher/fetcher.go`, lines 29-43, 81, 176):
```go
// FetchResult holds the outcome of an HTTP fetch operation.
type FetchResult struct {
	URL        string
	StatusCode int
	Body       []byte
	Size       int64
	Duration   time.Duration
	Error      error
	Retryable  bool
	RetryAfter time.Duration
	CrawlDelay time.Duration
}

// errSSRFBlocked marks errors triggered by SSRF dial or redirect security checks.
var errSSRFBlocked = errors.New("SSRF policy blocked")
```
```go
		CheckRedirect: newCheckRedirect(cfg.AllowLocal, cfg.SameDomainOnly, cfg.SeedHost, 10, errors.New("stopped after 10 redirects")),
```
```go
			if baseHost != "" && !parser.IsSameDomain(baseHost, req.URL.Hostname()) {
				return fmt.Errorf("cross-domain redirect blocked: %s -> %s", baseHost, req.URL.Hostname())
			}
```
*Guidance:*
1. Add `HasRetryAfter bool` to `FetchResult` right beside `RetryAfter time.Duration` so `"Retry-After: 0"` (or past HTTP-date) is distinguishable from an absent header for D-10 host-wide cooldown.
2. Promote `errTooManyRedirects = errors.New("stopped after 10 redirects")` and `errCrossDomainRedirect = errors.New("cross-domain redirect blocked")` to package sentinels (wrapping line 176 with `fmt.Errorf("%w: %s -> %s", errCrossDomainRedirect, ...)`).

**Parent context check before timeout/network error classification** (`internal/fetcher/robots.go`, lines 280-291; `internal/fetcher/fetcher.go`, lines 244-284):
```go
	resp, err := rc.client.Do(req)
	if err != nil {
		if rc.baseCtx.Err() != nil {
			return nil, rc.baseCtx.Err()
		}
		if errors.Is(err, errTooManyRobotsRedirects) {
			return allowAllEntry("robots.txt exceeded max redirects (allow-all)"), nil
		}
		if errors.Is(err, errSSRFBlocked) {
			return nil, err
		}
		return failClosedEntry("robots.txt fetch failed (fail-closed)"), nil
	}
```
```go
	// Only 2xx status codes are treated as fetch success.
	// Classify 429 and 5xx as retryable errors; all other non-2xx codes as permanent errors.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Duration = time.Since(start)
		if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode >= 500 && resp.StatusCode <= 599) {
			res.Retryable = true
			res.Error = fmt.Errorf("retryable HTTP status %d", resp.StatusCode)
		} else {
			res.Retryable = false
			res.Error = fmt.Errorf("HTTP status %d", resp.StatusCode)
		}
		return res
	}
```
*Guidance:*
1. When `f.client.Do(req)` or `io.ReadAll(limitReader)` fails:
   - First check `if ctxErr := ctx.Err(); ctxErr != nil`: set `res.Retryable = false`, `res.Error = ctxErr` (lets `WorkerPool.IsInterruptedError` preserve `StatusInProgress`).
   - Next check permanent policy errors (`errors.Is(err, errSSRFBlocked)`, `errors.Is(err, errCrossDomainRedirect)`, `errors.Is(err, errTooManyRedirects)`): `res.Retryable = false`, `res.Error = err`.
   - Next check per-request `http.Client.Timeout` (`errors.Is(err, context.DeadlineExceeded)` while `ctx.Err() == nil`): set `res.Retryable = true` and `res.Error = fmt.Errorf("request timeout: %v", err)` using **`%v`, NOT `%w`**, so `IsInterruptedError` returns `false`!
   - All other `client.Do` / `io.ReadAll` transport errors (EOF, connection reset, `net.OpError`) when `ctx.Err() == nil`: set `res.Retryable = true`, `res.Error = err`.
2. On `429` or `500–599`, call `parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())` and set `res.RetryAfter` + `res.HasRetryAfter`.

---

### `internal/fetcher/fetcher_test.go` (test, request-response)

**Analogs:** `internal/fetcher/fetcher_test.go` (self), `internal/fetcher/robots_test.go` (injected `Now` clock)

**Table-driven status & HTTP server test pattern** (`internal/fetcher/fetcher_test.go`, lines 111-218):
```go
func TestFetcher_StatusClassification(t *testing.T) {
	tests := []struct {
		name          string
		statusCode    int
		contentType   string
		body          string
		wantErr       bool
		wantRetryable bool
		wantErrSubstr string
		wantBody      bool
	}{
...
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.statusCode)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer ts.Close()

			f := New(Config{
				Timeout:    2 * time.Second,
				AllowLocal: true,
			})
```
*Guidance:* Add tests for `parseRetryAfter` (delta-seconds, HTTP-date, negative/empty/malformed, int64 overflow), `Fetch` parsing `Retry-After` on `429`/`503`, `http.Client.Timeout` setting `Retryable=true` without wrapping `context.DeadlineExceeded`, server-closed EOF / `io.ErrUnexpectedEOF` setting `Retryable=true`, and `errSSRFBlocked` / `errCrossDomainRedirect` / parent `context.Canceled` setting `Retryable=false`.

---

### `internal/controller/backoff.go` *(NEW)* (utility, transform)

**Analog:** `internal/fetcher/robots.go` (config defaults, `Now` / cap constants; see No Analog Found for jitter math)

**Constants, config defaults & cap pattern** (`internal/fetcher/robots.go`, lines 34-36, 44-55, 87-111):
```go
	// MaxCrawlDelay caps parsed Crawl-delay directives so hostile sites cannot stall crawls.
	MaxCrawlDelay = 30 * time.Second
```
```go
type RobotsConfig struct {
	Timeout       time.Duration
...
	MaxCrawlDelay time.Duration
	Now           func() time.Time
}
```
```go
	if cfg.MaxCrawlDelay <= 0 {
		cfg.MaxCrawlDelay = MaxCrawlDelay
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
```
*Guidance:* Define `DefaultDomainDelay = 500 * time.Millisecond`, `DefaultMaxRetries = 3`, `DefaultBackoffBase = 1 * time.Second`, `DefaultBackoffMax = 60 * time.Second`, and a pure `BackoffPolicy` struct with injectable `RandInt64N func(int64) int64` (defaulting to `math/rand/v2.Int64N`) implementing capped full-jitter `rand[0, min(Max, Base * 2^attempt)]` and `Retry-After > Max` checks (see `03-RESEARCH.md` lines 398-418).

---

### `internal/controller/backoff_test.go` *(NEW)* (test, transform)

**Analogs:** `internal/fetcher/robots_test.go` (lines 1026-1064), `internal/fetcher/fetcher_test.go` (lines 111-181)

**Table-driven duration bounds pattern** (`internal/fetcher/robots_test.go`, lines 1026-1064):
```go
func TestRobotsCache_CrawlDelay(t *testing.T) {
	tests := []struct {
		name      string
		directive string
		want      time.Duration
	}{
		{name: "none", directive: "", want: 0},
...
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
...
```
*Guidance:* Test deterministic min/max/mid jitter bounds with injected `RandInt64N`, exponential cap at `60s` across large `attempt` indices (zero integer overflow), `Retry-After <= 60s` acceptance, and `Retry-After > 60s` immediate failure flag (D-07).

---

### `internal/controller/frontier.go` *(NEW)* (service/scheduler, event-driven)

**Analogs:** `internal/urlmanager/normalize.go` (host key normalization), `internal/fetcher/robots.go` (bounded capacity eviction), `internal/controller/controller.go` (single-owner scheduler invariant); see No Analog Found for `container/heap` & `golang.org/x/time/rate`.

**Host key normalization pattern** (`internal/urlmanager/normalize.go`, lines 45-57; `internal/fetcher/robots.go`, lines 352-361):
```go
	// Hostname normalization: lowercase and strip default port
	host := strings.ToLower(u.Host)
	if host == "" {
		return "", fmt.Errorf("missing host in URL")
	}

	// Check if port is explicitly default port
	if scheme == "http" && strings.HasSuffix(host, ":80") {
		host = strings.TrimSuffix(host, ":80")
	} else if scheme == "https" && strings.HasSuffix(host, ":443") {
		host = strings.TrimSuffix(host, ":443")
	}
```
*Guidance:* Extract `normalizeHostKey(rawURL string) string` using normalized `u.Host` (lowercased, `:80`/`:443` stripped, non-default ports preserved) so `http://example.com` and `https://example.com` share domain limits while `127.0.0.1:<portA>` and `127.0.0.1:<portB>` remain independent hosts.

**Bounded idle host eviction pattern** (`internal/fetcher/robots.go`, lines 234-242):
```go
	for rc.lruList.Len() > rc.config.Capacity {
		oldest := rc.lruList.Back()
		if oldest == nil {
			break
		}
		rc.lruList.Remove(oldest)
		oldEntry := oldest.Value.(*robotsCacheEntry)
		delete(rc.entries, oldEntry.key)
	}
```
*Guidance:* Evict idle tracked hosts only when `len(hosts) > maxTrackedHosts` (e.g., `4096`) and the host has zero `pending`, zero `retrying`, and `!now.Before(cooldownUntil)` (never evict active or cooling-down domains). Use `03-RESEARCH.md` Pattern 1 (`lines 206-229`) and Code Example (`lines 342-368`) for non-consuming `TokensAt(readyAt)`, dispatch-only `AllowN(now, 1)`, round-robin `readyHosts` rotation, `container/heap` `delayedHeap` / `retryHeap`, `ObserveCrawlDelay` (`SetLimitAt`), `SetHostCooldown`, and `ShiftBackoffs`.

---

### `internal/controller/frontier_test.go` *(NEW)* (test, event-driven)

**Analogs:** `internal/fetcher/robots_test.go` (lines 321-367), `internal/urlmanager/manager_test.go` (lines 316-380)

**Controlled clock pattern** (`internal/fetcher/robots_test.go`, lines 321-338):
```go
		var clockMu sync.Mutex
		now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
...
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}
```
*Guidance:* Exercise `HostFrontier` directly with deterministic `now` timestamps: round-robin alternation across hosts A & B, FIFO within each host, `PeekReady` non-mutation when not confirmed, burst (`min(workers, 3)`) + steady `1/effectiveDelay` rate pacing, `ObserveCrawlDelay` composition (`max(userDelay, crawlDelay)` vs ignored when `!respectRobots`), `SetHostCooldown` halting only the cooling host while sibling host stays ready, `ScheduleRetry` per-URL backoff (`5xx`) without blocking sibling pending URLs on same host, `ShiftBackoffs(delta)` preserving remaining waits, and `Len()` accounting.

---

### `internal/controller/worker.go` (worker, request-response)

**Analog:** `internal/controller/worker.go` (self)

**Job, CrawlResult, processJob & IsInterruptedError pattern** (`internal/controller/worker.go`, lines 40-57, 174-210, 303-306):
```go
// Job encapsulates a unit of crawling work assigned to a worker.
type Job struct {
	URL   string `json:"url"`
	Depth int    `json:"depth"`
}

// CrawlResult encapsulates the output of a worker's fetch and parse phase.
type CrawlResult struct {
	URL             string        `json:"url"`
	Depth           int           `json:"depth"`
	StatusCode      int           `json:"status_code"`
	Size            int64         `json:"size"`
	Duration        time.Duration `json:"duration"`
	CrawlDelay      time.Duration `json:"crawl_delay,omitempty"`
	SavedPath       string        `json:"saved_path"`
	DiscoveredLinks []string      `json:"discovered_links"`
	Error           error         `json:"error"`
}
```
```go
func (wp *WorkerPool) processJob(ctx context.Context, workerID int, job Job) CrawlResult {
	res := CrawlResult{
		URL:   job.URL,
		Depth: job.Depth,
	}
...
	// 1. Fetch webpage (passes ctx to respect cancellation / timeouts)
	fetchRes := wp.fetcher.Fetch(ctx, job.URL)
	res.StatusCode = fetchRes.StatusCode
	res.Size = fetchRes.Size
	res.Duration = fetchRes.Duration
	if res.CrawlDelay == 0 && fetchRes.CrawlDelay > 0 {
		res.CrawlDelay = fetchRes.CrawlDelay
	}

	if fetchRes.Error != nil {
		res.Error = fetchRes.Error
		return res
	}
```
```go
// IsInterruptedError checks whether an error is caused by context cancellation or deadline expiration.
func IsInterruptedError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
```
*Guidance:* Add `RetryCount int \`json:"retry_count,omitempty"\`` to `Job` and `CrawlResult`, plus `Retryable bool \`json:"retryable,omitempty"\``, `RetryAfter time.Duration \`json:"retry_after,omitempty"\``, and `HasRetryAfter bool \`json:"has_retry_after,omitempty"\`` to `CrawlResult`. Copy `job.RetryCount` and `fetchRes.Retryable` / `fetchRes.RetryAfter` / `fetchRes.HasRetryAfter` in `processJob` without sleeping inside workers. Keep `IsInterruptedError` unchanged (relies on `Fetcher.Fetch` not wrapping `http.Client.Timeout` with `context.DeadlineExceeded`).

---

### `internal/controller/controller.go` (controller, event-driven)

**Analog:** `internal/controller/controller.go` (self)

**Config pointer helper pattern** (`internal/controller/controller.go`, lines 55-76):
```go
type Config struct {
...
	RespectRobots      *bool         // Defaults to true when nil (RFC 9309 robots.txt compliance)
...
}

// EffectiveRespectRobots reports whether robots.txt enforcement is enabled (default true when nil).
func (cfg Config) EffectiveRespectRobots() bool {
	return cfg.RespectRobots == nil || *cfg.RespectRobots
}
```
*Guidance:* Add `DomainDelay *time.Duration` (default `500ms` via `EffectiveDomainDelay()`) and `MaxRetries *int` (default `3` via `EffectiveMaxRetries()`) to `Config`, clamping negative values safely.

**Single-owner select loop, pause/resume & checkpoint config pattern** (`internal/controller/controller.go`, lines 241-396, 521-576, 614-638):
```go
	var pendingJobs []Job

	if !c.isResumed {
		sched, normStartURL, err := c.urlManager.TrySchedule(c.config.StartURL, 0)
		if err != nil {
			return fmt.Errorf("failed to schedule seed URL: %w", err)
		}
		if sched {
			pendingJobs = append(pendingJobs, Job{URL: normStartURL, Depth: 0})
		}
	} else {
		pendingItems := c.urlManager.GetPendingItems()
		for _, item := range pendingItems {
			pendingJobs = append(pendingJobs, Job{
				URL:   item.Normalized,
				Depth: item.Depth,
			})
		}

		if len(pendingJobs) == 0 {
			log.Println("[Controller] Session is already complete; no pending tasks remaining.")
			return nil
		}
	}
```
```go
		if len(pendingJobs) == 0 && inFlight == 0 {
			break
		}

		var sendChan chan Job
		var nextJob Job
		if !paused && len(pendingJobs) > 0 {
			sendChan = jobsChan
			nextJob = pendingJobs[0]
		}
```
```go
			case cmdPause:
				if !paused {
					paused = true
					c.stateMu.Lock()
					c.state = StatePaused
					c.stateMu.Unlock()
					log.Println("[Controller] Crawl session paused")
				}
				req.ackChan <- struct{}{}

			case cmdResume:
				if paused {
					paused = false
					c.stateMu.Lock()
					c.state = StateRunning
					c.stateMu.Unlock()
					log.Println("[Controller] Crawl session resumed")
				}
				req.ackChan <- struct{}{}
```
```go
func (c *Controller) handleCrawlResult(res CrawlResult, pendingJobs *[]Job, allowNewPending bool) {
```
```go
	checkpointCfg := state.CheckpointConfig{
		StartURL:       c.config.StartURL,
		WorkerCount:    c.config.WorkerCount,
		MaxPages:       c.config.MaxPages,
		MaxDepth:       c.config.MaxDepth,
		RequestTimeout: c.config.RequestTimeout.String(),
		SameDomainOnly: c.config.SameDomainOnly,
		RespectRobots:  &respectRobots,
		StorageDir:     c.config.StorageDir,
	}
```
*Guidance:*
1. Replace `pendingJobs []Job` with `frontier := NewHostFrontier(...)` (with `burst = min(c.config.WorkerCount, 3)` clamped `>= 1`). On `-resume`, enqueue BOTH `GetPendingItems()` and `GetRetryingItems()` (with `item.NextRetryAt` and `item.RetryCount`) before checking `frontier.Len() == 0`.
2. Add `politenessTimer := time.NewTimer(time.Hour); politenessTimer.Stop(); defer politenessTimer.Stop()` (Go 1.23+ guarantees no stale tick on `Reset`/`Stop`).
3. Termination invariant: `if frontier.Len() == 0 && inFlight == 0 { break }`.
4. Track `pausedAt time.Time` (initialized when `isInitiallyPaused` is true and on `cmdPause`). On `cmdResume`, before `doSaveCheckpoint` when `paused`, and before `handleCrawlResult` when `paused`, shift `frontier.ShiftBackoffs(delta)` + `c.urlManager.ShiftRetryingNextRetryAt(delta)` and advance `pausedAt = now`.
5. Update `handleCrawlResult` signature to `*HostFrontier`, apply `ObserveCrawlDelay` (when `EffectiveRespectRobots() && res.CrawlDelay > 0`), handle `Retry-After > 60s` immediate failure, schedule retries with `MarkRetrying` + `frontier.ScheduleRetry`, trigger `frontier.SetHostCooldown` on `429` or `HasRetryAfter`, and persist `DomainDelay` (`*int64` ms) + `MaxRetries` (`*int`) in `doSaveCheckpoint`.

---

### `internal/controller/controller_test.go` (test, event-driven)

**Analog:** `internal/controller/controller_test.go` (self)

**Pointer helper, DrainPolicy & Robots integration test pattern** (`internal/controller/controller_test.go`, lines 22-24, 675-741, 2038-2146):
```go
func boolPtr(v bool) *bool {
	return &v
}
```
```go
	var pendingJobs []Job
...
	ctrl.handleCrawlResult(successRes, &pendingJobs, false)
...
	if len(pendingJobs) != 0 {
		t.Errorf("expected pendingJobs to be empty when allowNewPending is false, got %d", len(pendingJobs))
	}
...
	ctrl.handleCrawlResult(interruptedRes, &pendingJobs, false)
```
*Guidance:*
1. Update `TestController_HandleCrawlResult_DrainPolicy` (`lines 692, 705, 724-726, 734`) to construct a `*HostFrontier` and assert `frontier.Len() == 0`.
2. Add integration tests verifying: multi-domain round-robin non-blocking when one host hits `429 Retry-After` or slow responses, per-domain rate pacing with concurrent workers and `Crawl-delay` composition (`max(userDelay, crawlDelay)` vs `-ignore-robots`), `http.Client.Timeout` retry recovery, `5xx` per-URL retry vs `429` host-wide cooldown, `Retry-After > 60s` immediate fail, and `Pause()`/`Resume()` freeze-shifting remaining backoff.

---

### `internal/controller/pause_deterministic_test.go` (test, event-driven)

**Analog:** `internal/controller/pause_deterministic_test.go` (self)

**Multi-worker deterministic pause config pattern** (`internal/controller/pause_deterministic_test.go`, lines 88-99, 115-120, 196-203):
```go
	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        workerCount,
		MaxPages:           20,
		MaxDepth:           3,
		RequestTimeout:     5 * time.Second,
		StorageDir:         filepath.Join(tempDir, "pages"),
		CheckpointDir:      filepath.Join(tempDir, "checkpoints"),
		CheckpointInterval: 0,
		SameDomainOnly:     true,
		AllowLocal:         true,
	}
```
*Guidance:* Pass explicit `DomainDelay: durationPtr(0)` in `TestController_RuntimePause_DeterministicMultiWorker` (per Pitfall 2) so the 3s `workersReached` and 5s post-resume completion assertions stay decoupled from the new 500ms default domain delay under `-race`.

---

### `internal/controller/recovery_test.go` (test, file-I/O)

**Analog:** `internal/controller/recovery_test.go` (self)

**Recovery test pattern** (`internal/controller/recovery_test.go`, lines 198-249, 381-412, 472-523):
```go
func TestRecovery_FailedURLs_RetriedWithFlag(t *testing.T) {
	records := []urlmanager.URLItem{
		{
			Sequence:     1,
			URL:          "https://example.com/fail",
			Normalized:   "https://example.com/fail",
			Status:       urlmanager.StatusFailed,
			ErrorMessage: "500 Server Error",
			StatusCode:   500,
		},
	}

	mgr := urlmanager.NewManager()
	_ = mgr.Restore(records, urlmanager.RestoreOptions{RetryFailed: true})
```
*Guidance:* Add recovery tests verifying: `StatusRetrying` items preserve `RetryCount` and `NextRetryAt` on `-resume` (both elapsed `NextRetryAt` dispatching immediately and future `NextRetryAt` waiting remaining duration), `alreadyComplete` check does NOT exit early when `StatusRetrying` items remain, and `-retry-failed` resets `RetryCount = 0` and clears `NextRetryAt` on demoted `StatusFailed` URLs.

---

### `internal/urlmanager/manager.go` (store, CRUD)

**Analog:** `internal/urlmanager/manager.go` (self)

**Enum, URLItem, Stats, transition, deep-copy & Restore pattern** (`internal/urlmanager/manager.go`, lines 17-55, 152-215, 240-252, 348-417):
```go
const (
	StatusPending    URLStatus = "pending"
	StatusInProgress URLStatus = "in_progress"
	StatusCompleted  URLStatus = "completed"
	StatusFailed     URLStatus = "failed"
...
)

type URLItem struct {
...
	SavedPath    string    `json:"saved_path,omitempty"`
}

type Stats struct {
	TotalDiscovered int `json:"total_discovered"`
	Pending         int `json:"pending"`
	InProgress      int `json:"in_progress"`
	Completed       int `json:"completed"`
	Failed          int `json:"failed"`
	RobotsBlocked   int `json:"robots_blocked"`
}
```
```go
func (m *Manager) MarkCompletedWithMetadata(normURL string, statusCode int, size int64, duration time.Duration, savedPath string) error {
...
	item.Status = StatusCompleted
	item.StatusCode = statusCode
	item.Size = size
	item.DurationMs = duration.Milliseconds()
	item.SavedPath = savedPath
	item.UpdatedAt = time.Now()
	return nil
}
```
```go
func tallyItemStatus(stats *Stats, item *URLItem) {
	switch item.Status {
	case StatusPending:
		stats.Pending++
	case StatusInProgress:
		stats.InProgress++
	case StatusCompleted:
		stats.Completed++
	case StatusFailed:
		stats.Failed++
...
```
```go
		urlsCopy = append(urlsCopy, *item) // Value copy: item is a struct with non-pointer fields
```
*Guidance:*
1. Add `StatusRetrying URLStatus = "retrying"`, `URLItem.RetryCount int \`json:"retry_count,omitempty"\`` + `NextRetryAt *time.Time \`json:"next_retry_at,omitempty"\``, and `Stats.Retrying int \`json:"retrying"\``.
2. Add `MarkRetrying(normURL string, statusCode int, err error, retryCount int, nextRetryAt time.Time) error`, `GetRetryingItems() []URLItem`, and `ShiftRetryingNextRetryAt(delta time.Duration)`.
3. Clear `item.ErrorMessage = ""` and `item.NextRetryAt = nil` in `MarkCompletedWithMetadata` (so recovered URLs do not show stale error banners), and clear `item.NextRetryAt = nil` in `MarkInProgress` / `MarkFailed`.
4. Add `cloneURLItem(item *URLItem) URLItem` that deep-copies `item.NextRetryAt` whenever non-nil, and use it in `GetStatus`, `Snapshot`, `GetAllItems`, `GetPendingItems`, `GetRetryingItems`, `GetBySequence`, `GetFilteredURLs`, and `Restore` (avoiding pointer aliasing under `-race`).
5. In `Restore`, preserve `StatusRetrying` (preserving `RetryCount` & cloning `NextRetryAt`), and under `case StatusFailed: if opts.RetryFailed` reset `item.RetryCount = 0` and `item.NextRetryAt = nil` (D-12).

---

### `internal/urlmanager/manager_test.go` (test, CRUD)

**Analogs:** `internal/urlmanager/manager_test.go` (self), `internal/controller/recovery_test.go`

**Stats & Snapshot equality / Restore assertion pattern** (`internal/urlmanager/manager_test.go`, lines 365-420):
```go
	stats := mgr.GetStats()
	snap := mgr.Snapshot()

	if stats != snap.Stats {
		t.Fatalf("GetStats() = %+v, Snapshot().Stats = %+v; want identical counts", stats, snap.Stats)
	}
```
*Guidance:* Test `MarkRetrying`, `Stats.Retrying` parity between `GetStats()` and `Snapshot().Stats`, `NextRetryAt` pointer isolation across `Snapshot()` / `GetStatus()` / `GetBySequence()` / `GetFilteredURLs()` under `-race`, `ShiftRetryingNextRetryAt`, `MarkCompletedWithMetadata` clearing `ErrorMessage` & `NextRetryAt`, `Restore` preserving `StatusRetrying`, and `RetryFailed: true` resetting `RetryCount = 0`.

---

### `internal/state/checkpoint.go` (model, file-I/O)

**Analog:** `internal/state/checkpoint.go` (self)

**CheckpointConfig backward-compatible pointer pattern** (`internal/state/checkpoint.go`, lines 27-36):
```go
type CheckpointConfig struct {
	StartURL       string `json:"startURL"`
	WorkerCount    int    `json:"workerCount"`
	MaxPages       int    `json:"maxPages"`
	MaxDepth       int    `json:"maxDepth"`
	RequestTimeout string `json:"requestTimeout"`
	SameDomainOnly bool   `json:"sameDomainOnly"`
	RespectRobots  *bool  `json:"respectRobots,omitempty"`
	StorageDir     string `json:"storageDir,omitempty"`
}
```
*Guidance:* Add `DomainDelayMs *int64 \`json:"domainDelayMs,omitempty"\`` and `MaxRetries *int \`json:"maxRetries,omitempty"\`` (keep `SchemaVersion = 1`). Using pointers with `omitempty` distinguishes omitted legacy v1 fields (`nil` -> defaults `500ms` / `3`) from explicit `0` overrides (`*int64(0)`, `*int(0)`).

---

### `internal/state/recovery.go` (utility/validator, transform)

**Analog:** `internal/state/recovery.go` (self)

**Config bounds & status validation switch pattern** (`internal/state/recovery.go`, lines 99-111, 140-146):
```go
	// 2. Sane configuration bounds
	if cp.Config.WorkerCount < 1 || cp.Config.WorkerCount > 20 {
		return fmt.Errorf("invalid workerCount %d in checkpoint (must be 1-20)", cp.Config.WorkerCount)
	}
	if cp.Config.MaxPages <= 0 {
		return fmt.Errorf("invalid maxPages %d in checkpoint (must be positive)", cp.Config.MaxPages)
	}
	if cp.Config.MaxDepth < -1 {
		return fmt.Errorf("invalid maxDepth %d in checkpoint (must be >= -1)", cp.Config.MaxDepth)
	}
	if cp.CumulativeElapsed < 0 {
		return fmt.Errorf("invalid cumulativeElapsed %v in checkpoint", cp.CumulativeElapsed)
	}
```
```go
		// Status validation
		switch item.Status {
		case urlmanager.StatusPending, urlmanager.StatusInProgress, urlmanager.StatusCompleted, urlmanager.StatusFailed:
			// Valid
		default:
			return fmt.Errorf("URL %s has unknown status %q", item.URL, item.Status)
		}
```
*Guidance:* Reject negative `cp.Config.DomainDelayMs` (`*cp.Config.DomainDelayMs < 0`) and `cp.Config.MaxRetries` (`*cp.Config.MaxRetries < 0`), add `urlmanager.StatusRetrying` to the status switch, and reject `item.RetryCount < 0` (per Pitfall 7).

---

### `internal/state/recovery_test.go` (test, file-I/O)

**Analog:** `internal/state/recovery_test.go` (self)

**Legacy v1 & explicit zero/false round-trip pattern** (`internal/state/recovery_test.go`, lines 603-702):
```go
	t.Run("LegacyV1WithoutRespectRobots", func(t *testing.T) {
		legacyJSON := `{ ... }`
		var cp Checkpoint
		if err := json.Unmarshal([]byte(legacyJSON), &cp); err != nil {
			t.Fatalf("json.Unmarshal legacy v1 checkpoint failed: %v", err)
		}
...
		if cp.Config.RespectRobots != nil {
			t.Fatalf("expected legacy v1 RespectRobots == nil, got %v", *cp.Config.RespectRobots)
		}
```
```go
	t.Run("ExplicitFalseRoundTripsDespiteOmitempty", func(t *testing.T) {
...
		if !strings.Contains(string(raw), `"respectRobots": false`) {
			t.Errorf("serialized checkpoint JSON missing explicit \"respectRobots\": false:\n%s", string(raw))
		}
```
*Guidance:* Copy `TestRecovery_RespectRobotsCheckpointCompat` to test legacy v1 JSON without `domainDelayMs`/`maxRetries` (`nil`), explicit `0` round-tripping (`"domainDelayMs": 0`, `"maxRetries": 0`), `StatusRetrying` with `RetryCount` & `NextRetryAt` passing `ValidateForRecovery` and `LoadWithFallback`, and negative `domainDelayMs` / `maxRetries` / `retry_count` rejection.

---

### `internal/server/models.go` (model, request-response)

**Analog:** `internal/server/models.go` (self)

**Request pointer & non-omitted response DTO pattern** (`internal/server/models.go`, lines 31-86, 104-117):
```go
type StartCrawlRequestDTO struct {
	URL            string `json:"url"`
	Workers        *int   `json:"workers,omitempty"`
	MaxPages       *int   `json:"max_pages,omitempty"`
	MaxDepth       *int   `json:"max_depth,omitempty"`
	TimeoutSeconds *int   `json:"timeout_seconds,omitempty"`
	SameDomain     *bool  `json:"same_domain,omitempty"`
	RespectRobots  *bool  `json:"respect_robots,omitempty"`
	Resume         *bool  `json:"resume,omitempty"`
	RetryFailed    *bool  `json:"retry_failed,omitempty"`
	PauseOnStart   *bool  `json:"pause_on_start,omitempty"`
}

type CrawlStatusResponseDTO struct {
...
	MaxDepth          int    `json:"max_depth"`
	SameDomain        bool   `json:"same_domain"`
	RespectRobots     bool   `json:"respect_robots"`
...
}

type CrawlStatsResponseDTO struct {
	TotalDiscovered int `json:"total_discovered"`
	Pending         int `json:"pending"`
	InProgress      int `json:"in_progress"`
	Completed       int `json:"completed"`
	Failed          int `json:"failed"`
	RobotsBlocked   int `json:"robots_blocked"`
}

type URLItemResponseDTO struct {
...
	ErrorMessage string    `json:"error_message,omitempty"`
...
}
```
*Guidance:*
1. Add `DomainDelayMs *int64 \`json:"domain_delay_ms,omitempty"\`` and `MaxRetries *int \`json:"max_retries,omitempty"\`` to `StartCrawlRequestDTO` (keeping `allow_local` omitted).
2. Add non-omitted `DomainDelayMs int64 \`json:"domain_delay_ms"\`` and `MaxRetries int \`json:"max_retries"\`` to `CrawlStatusResponseDTO` and `CrawlSessionResponseDTO` (mirroring `MaxDepth` / `RespectRobots`).
3. Add `Retrying int \`json:"retrying"\`` to `CrawlStatsResponseDTO`.
4. Add `RetryCount int \`json:"retry_count,omitempty"\`` and `NextRetryAt *time.Time \`json:"next_retry_at,omitempty"\`` to `URLItemResponseDTO`.

---

### `internal/server/service.go` (service, request-response)

**Analog:** `internal/server/service.go` (self)

**Options, pointer precedence on resume & idle status pattern** (`internal/server/service.go`, lines 42-101, 207-285, 524-559, 616-638):
```go
type ServiceOptions struct {
...
	DefaultRespectRobots      *bool // Defaults to true when nil
	AllowLocal                bool  // Operator-controlled: controls access to localhost/private networks (SSRF defense)
}

type StartCrawlRequest struct {
...
	MaxDepth           *int  // 0 = seed-only, -1 = unlimited; defaults to 2 (or checkpoint on resume) when nil
	RespectRobots      *bool // Defaults to ServiceOptions.DefaultRespectRobots (or true) when nil
...
}
```
```go
		if req.RespectRobots == nil && cp.Config.RespectRobots != nil {
			respectRobots = *cp.Config.RespectRobots
		}
```
```go
	respectRobots := true
	if s.state == StateIdle && s.activeSessionID == "" {
		if s.options.DefaultRespectRobots != nil {
			respectRobots = *s.options.DefaultRespectRobots
		}
	} else {
		respectRobots = s.activeConfig.EffectiveRespectRobots()
	}
```
*Guidance:*
1. Add `DefaultDomainDelay *time.Duration` & `DefaultMaxRetries *int` to `ServiceOptions`, `DomainDelayMs *int64` & `MaxRetries *int` to `StartCrawlRequest`, and `DomainDelayMs int64` & `MaxRetries int` to `CrawlStatusInfo` & `CrawlSessionInfo`.
2. Validate `DomainDelayMs` (`>= 0` and `<= math.MaxInt64 / int64(time.Millisecond)`) and `MaxRetries` (`>= 0`) with `ErrInvalidConfiguration`.
3. Resolve precedence: `service default (500ms / 3) -> checkpoint config (on resume) -> explicit request override`. Populate `DomainDelayMs` and `MaxRetries` in `startSessionInternal`, `GetStatus()` (including idle defaults), and `GetSessionInfo()`.

---

### `internal/server/handlers.go` (controller, request-response)

**Analog:** `internal/server/handlers.go` (self)

**Numeric validation & DTO mapping pattern** (`internal/server/handlers.go`, lines 282-296, 316-374):
```go
	if dto.MaxDepth != nil {
		if *dto.MaxDepth < -1 {
			writeError(w, http.StatusBadRequest, "INVALID_CONFIGURATION", "max_depth must be >= 0 or -1 for unlimited")
			return
		}
		req.MaxDepth = dto.MaxDepth
	}
```
```go
	resp := CrawlStatsResponseDTO{
		TotalDiscovered: stats.TotalDiscovered,
		Pending:         stats.Pending,
		InProgress:      stats.InProgress,
		Completed:       stats.Completed,
		Failed:          stats.Failed,
		RobotsBlocked:   stats.RobotsBlocked,
	}
```
*Guidance:* Validate `*dto.DomainDelayMs >= 0` (plus overflow guard against `time.Duration`) and `*dto.MaxRetries >= 0` returning `400 INVALID_CONFIGURATION`; copy `DomainDelayMs` & `MaxRetries` onto `StartCrawlRequest`, `CrawlSessionResponseDTO`, and `CrawlStatusResponseDTO`; copy `Retrying: stats.Retrying` onto `CrawlStatsResponseDTO`.

---

### `internal/server/handlers_url.go` (controller, request-response)

**Analog:** `internal/server/handlers_url.go` (self)

**Status filter & item DTO mapper pattern** (`internal/server/handlers_url.go`, lines 14-19, 61-69, 136-151):
```go
	validStatuses = []string{
		string(urlmanager.StatusPending),
		string(urlmanager.StatusInProgress),
		string(urlmanager.StatusCompleted),
		string(urlmanager.StatusFailed),
	}
```
```go
	if statusStr := q.Get("status"); statusStr != "" {
		statusLower := strings.ToLower(statusStr)
		if !slices.Contains(validStatuses, statusLower) {
			writeError(w, http.StatusBadRequest, "INVALID_QUERY_PARAMETER", "status must be one of: pending, in_progress, completed, failed")
			return
		}
```
```go
func toURLItemDTO(it urlmanager.URLItem) URLItemResponseDTO {
	return URLItemResponseDTO{
...
		SavedPath:    it.SavedPath,
	}
}
```
*Guidance:* Add `string(urlmanager.StatusRetrying)` to `validStatuses`, include `retrying` in the `INVALID_QUERY_PARAMETER` message, and copy `RetryCount: it.RetryCount` and `NextRetryAt: it.NextRetryAt` in `toURLItemDTO`.

---

### `internal/server/handlers_test.go` (test, request-response)

**Analog:** `internal/server/handlers_test.go` (self)

**Bounds & zero-value serialization test pattern** (`internal/server/handlers_test.go`, lines 250-271, 895-941, 966-1050):
```go
	badCases := []string{
		`{"url":"https://example.com","workers":0}`,
...
		`{"url":"https://example.com","timeout_seconds":0}`,
	}
```
*Guidance:* Add negative `domain_delay_ms: -1`, overflowing `domain_delay_ms`, and `max_retries: -1` to `TestHandlers_InvalidNumericConfiguration`; test `"domain_delay_ms": 0` and `"max_retries": 0` round-trip serialization (non-omitted) in `/api/crawl/start` and `/api/crawl/status`; test `/api/crawl/stats` returning `"retrying"` and `GET /api/urls?status=retrying` + `retry_count` / `next_retry_at` in URL responses.

---

### `internal/server/service_test.go` (test, request-response)

**Analog:** `internal/server/service_test.go` (self)

**Resume pointer option preservation pattern** (`internal/server/service_test.go`, lines 865-980):
```go
	tests := []struct {
		name              string
		respectRobots     *bool
...
	}{
		{name: "NilDefaultsToTrue", ...},
		{name: "ExplicitFalsePersists", ...},
	}
```
*Guidance:* Mirror `TestService_ResumePreservesRespectRobots` to test `DomainDelayMs` & `MaxRetries`: omitted defaults (`500ms`, `3`), explicit `0` persisting across checkpoint + resume (`"domainDelayMs": 0`, `"maxRetries": 0`), and explicit resume-time overrides taking precedence over checkpoint values.

---

### `internal/server/pause_http_test.go` (test, request-response)

**Analog:** `internal/server/pause_http_test.go` (self)

**HTTP start payload pattern** (`internal/server/pause_http_test.go`, lines 95-101):
```go
	startBody := strings.NewReader(fmt.Sprintf(`{
		"url": %q,
		"workers": %d,
		"max_pages": 10,
		"max_depth": 2,
		"same_domain": true
	}`, targetServer.URL+"/", workerCount))
```
*Guidance:* Include `"domain_delay_ms": 0` in `startBody` (per Pitfall 2) so post-resume completion stays fast and immune to `-race` 5s timeout jitter.

---

### `cmd/crawlsync/main.go` (cli, event-driven)

**Analog:** `cmd/crawlsync/main.go` (self)

**Flag registration, explicitFlags override & summary print pattern** (`cmd/crawlsync/main.go`, lines 20-47, 112-136, 171-193, 221-228, 271-289):
```go
	ignoreRobots := flag.Bool("ignore-robots", false, "Ignore robots.txt directives (use only for controlled local benchmarks/tests)")
...
	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})

	if *serve {
		checkpointDir := resolveCheckpointDir(*checkpointDirFlag, *storageDirFlag, explicitFlags["checkpoint-dir"])
		respectRobots := !*ignoreRobots
		runServerMode(*host, *port, *storageDirFlag, checkpointDir, *workers, *checkpointInterval, *allowLocal, respectRobots, *resume, *retryFailed)
		return
	}
```
```go
		respectRobots := true
		if cp.Config.RespectRobots != nil {
			respectRobots = *cp.Config.RespectRobots
		}
		if explicitFlags["ignore-robots"] {
			respectRobots = !*ignoreRobots
		}
```
```go
	fmt.Printf("Pending:         %d\n", stats.Pending)
	fmt.Printf("Failed:          %d\n", stats.Failed)
	fmt.Printf("Robots Blocked:  %d\n", stats.RobotsBlocked)
```
*Guidance:*
1. Add `-domain-delay` (`flag.Duration("domain-delay", 500*time.Millisecond, ...)` rejecting `< 0`) and `-max-retries` (`flag.Int("max-retries", 3, ...)` rejecting `< 0`).
2. On `-resume`, inherit `cp.Config.DomainDelayMs` / `cp.Config.MaxRetries` unless `explicitFlags["domain-delay"]` / `explicitFlags["max-retries"]` is set.
3. Pass `DefaultDomainDelay` and `DefaultMaxRetries` through `runServerMode` into `server.ServiceOptions`.
4. Print `Domain Delay` / `Max Retries` in startup summary and `Retrying:        %d\n` in final CLI stats.

---

### `web/index.html` (view, UI)

**Analog:** `web/index.html` (self)

**Stat cards, session details, URL filter & start modal pattern** (`web/index.html`, lines 193-220, 286-293, 330-336, 486-500):
```html
            <div class="stat-card stat-card-pending">
              <div class="stat-card-header">
                <span class="stat-label">Pending</span>
                <span class="stat-dot stat-dot-warning" aria-hidden="true"></span>
              </div>
              <div class="stat-value" id="stat-pending-count">0</div>
              <div class="stat-footer">Queued in controller</div>
            </div>
```
```html
            <select class="form-control select-control" id="filter-url-status" aria-label="Filter by Status">
              <option value="">All statuses</option>
              <option value="completed">Completed</option>
              <option value="in_progress">Crawling</option>
              <option value="pending">Pending</option>
              <option value="failed">Failed</option>
            </select>
```
```html
          <div class="form-row">
            <div class="form-group">
              <label class="form-label" for="input-crawl-max-depth">Max depth (&ge; 0, 0 = seed only)</label>
...
            </div>
            <div class="form-group">
              <label class="form-label" for="input-crawl-timeout">Request timeout (seconds)</label>
              <input type="number" class="form-control" id="input-crawl-timeout" min="1" value="10" required>
            </div>
          </div>
```
*Guidance:* Add:
1. 6th stat card (`stat-card-retrying`, `#stat-retrying-count`) inside `.stats-grid`.
2. Session detail rows for Domain delay (`#detail-domain-delay`) and Max retries (`#detail-max-retries`).
3. `<option value="retrying">Retrying</option>` in `#filter-url-status`.
4. `.form-row` in `#form-start-crawl` for `#input-crawl-domain-delay` (`min="0"`, default `500` ms) and `#input-crawl-max-retries` (`min="0"`, default `3`).

---

### `web/css/styles.css` (config/style, UI)

**Analog:** `web/css/styles.css` (self)

**Grid, status dot & URL badge pattern** (`web/css/styles.css`, lines 823-866, 1234-1252, 1562-1578):
```css
.stats-grid {
  display: grid;
  grid-template-columns: repeat(5, 1fr);
  gap: 16px;
}
...
.stat-dot-warning { background-color: var(--color-warning); }
```
```css
.url-error {
  font-size: 12px;
  color: var(--color-danger);
  margin-top: 4px;
}
...
.badge-url-completed { background-color: var(--color-success-subtle); color: var(--color-success); }
.badge-url-in-progress { background-color: var(--color-info-subtle); color: var(--color-info); }
.badge-url-pending { background-color: var(--color-warning-subtle); color: var(--color-warning); }
.badge-url-failed { background-color: var(--color-danger-subtle); color: var(--color-danger); }
```
*Guidance:* Update `.stats-grid` to `repeat(6, 1fr)` (preserving 3-col `@1200px`, 2-col `@992px`, 1-col `@768px`), and add muted matte graphite semantic styling for `.stat-dot-retrying`, `.badge-url-retrying`, and `.url-retry-meta` (for `retry_count` / `next_retry_at` inline detail).

---

### `web/js/api.js` (service/client, request-response)

**Analog:** `web/js/api.js` (self)

**JSDoc endpoint contract pattern** (`web/js/api.js`, lines 173-177, 207-216, 249-262):
```javascript
   * @param {string} [params.status] 'pending' | 'in_progress' | 'completed' | 'failed'
```
```javascript
   * @param {number} [config.timeout_seconds] >= 1
```
*Guidance:* Update JSDoc annotations in `getStats`, `getURLs` (`'retrying'`), and `startCrawl` (`domain_delay_ms`, `max_retries`) without changing `_request` transport behavior.

---

### `web/js/app.js` (controller, event-driven)

**Analog:** `web/js/app.js` (self)

**Zero-safe integer parsing pattern** (`web/js/app.js`, lines 248-273):
```javascript
      const parsedDepth = parseInt(inputMaxDepth?.value ?? '2', 10);
      const maxDepthVal = (checkUnlimitedDepth && checkUnlimitedDepth.checked)
        ? -1
        : (Number.isNaN(parsedDepth) ? 2 : parsedDepth);
...
      const payload = {
        workers: workersVal,
        max_pages: maxPagesVal,
        max_depth: maxDepthVal,
        timeout_seconds: timeoutVal,
        same_domain: sameDomainVal,
        resume: isResume,
        retry_failed: retryFailedVal
      };
```
*Guidance:* Copy `parsedDepth`'s `Number.isNaN(...)` pattern (NEVER `parseInt(...) || 500`, per Pitfall 6!) for `domain_delay_ms` (`0` = unthrottled) and `max_retries` (`0` = retries disabled) in the `formStart` submit handler.

---

### `web/js/components.js` (component, transform)

**Analog:** `web/js/components.js` (self)

**Status badge & XSS-safe table row pattern** (`web/js/components.js`, lines 135-163, 223-250):
```javascript
  renderURLStatusBadge(status) {
    const s = (status || '').toLowerCase();
    let cls = 'badge-pending';
    let text = s;

    switch (s) {
      case 'completed':
        cls = 'badge-url-completed';
        text = 'Completed';
        break;
      case 'in_progress':
        cls = 'badge-url-in-progress';
        text = 'Crawling';
        break;
      case 'pending':
        cls = 'badge-url-pending';
        text = 'Pending';
        break;
      case 'failed':
        cls = 'badge-url-failed';
        text = 'Failed';
        break;
```
```javascript
          ${item.error_message ? `<div class="url-error" title="${this.escapeHTML(item.error_message)}">${this.escapeHTML(this.truncate(item.error_message, 40))}</div>` : ''}
```
*Guidance:* Add `case 'retrying': cls = 'badge-url-retrying'; text = 'Retrying';` in `renderURLStatusBadge`, and render `retry_count` / `next_retry_at` details cleanly inside `renderURLTableRow` using `Components.escapeHTML` and `Components.formatTime` (keeping the 8-column table geometry intact).

---

### `web/js/dashboard.js` (controller, event-driven)

**Analog:** `web/js/dashboard.js` (self)

**State defaults, DOM cache, Chart.js & details sync pattern** (`web/js/dashboard.js`, lines 24-30, 89-106, 135-151, 300-305, 435-443, 496-541):
```javascript
      stats: {
        total_discovered: 0,
        pending: 0,
        in_progress: 0,
        completed: 0,
        failed: 0
      },
```
```javascript
    this.state.chartInstance = new Chart(ctx, {
      type: 'doughnut',
      data: {
        labels: ['Completed', 'Crawling', 'Pending', 'Failed'],
        datasets: [{
          data: [0, 0, 0, 0],
          backgroundColor: [
            '#4cc38a', // Completed
            '#6e9df5', // In Progress
            '#e5a02c', // Pending
            '#e5484d'  // Failed
          ],
```
*Guidance:* Add `retrying: 0` to `stats` defaults & idle reset, cache `statRetrying`, `sessionDomainDelay`, `sessionMaxRetries`, update `_renderStatCards` & `_renderProgressAndDetails` (showing `${status.domain_delay_ms ?? 500} ms` / `Unthrottled` when `0`, and `status.max_retries ?? 3`), and extend `_initChart` + `_renderChart` to 5 slices (`Completed`, `Crawling`, `Pending`, `Retrying`, `Failed`).

---

### `testsite/server.py` (test-server, request-response)

**Analog:** `testsite/server.py` (self)

**Dynamic route handler before `_resolve_page` pattern** (`testsite/server.py`, lines 214-239, 259-267):
```python
        clean_req_path = requested_path.split("?", 1)[0]
        if clean_req_path == "/status-500":
            err_body = (
                "<!DOCTYPE html><html><head><title>500 Internal Server Error</title></head>"
                "<body><h1>500 Internal Server Error</h1><p>Simulated server failure.</p></body></html>\n"
            ).encode("utf-8")
            self._send_bytes(HTTPStatus.INTERNAL_SERVER_ERROR, "text/html; charset=utf-8", err_body, is_head)
            print(f"[{ts_finished}] [{thread_name}] RESPONSE: 500 INTERNAL SERVER ERROR for {requested_path} (elapsed: {elapsed:.3f}s)", flush=True)
            return
```
*Guidance:* Add thread-safe per-server hit tracking on `CrawlTestServer` (using `threading.Lock`) and dynamic routes `/flaky-503` (returns `503` for the first N hits, e.g. 2, then `200 OK`) and `/rate-limited-429` (returns `429` with `Retry-After: 1` for the first hit(s), then `200 OK`) before `_resolve_page`, leaving the 37 `.html` files on disk untouched (D-14).

---

### `scripts/run_e2e_mock.py` (test-e2e, batch)

**Analog:** `scripts/run_e2e_mock.py` (self)

**CLI & Server E2E verification pattern** (`scripts/run_e2e_mock.py`, lines 142-153, 185-196, 220-235, 358-365):
```python
    cmd = [
        binary,
        "-url", f"http://127.0.0.1:{port}/status-500",
        "-max-pages", "1",
        "-allow-local",
        "-dir", pages_dir,
        "-checkpoint-dir", cp_dir,
    ]
```
```python
        status, body = http_json("POST", f"{base_api}/api/crawl/start", {
            "url": f"http://127.0.0.1:{site_port}/",
            "workers": 2,
            "max_pages": 20,
            "max_depth": 3,
        })
```
*Guidance:* Pass `-domain-delay 0` in `check_full_cli_crawl` and `check_duplicate_detection`, `-domain-delay 0 -max-retries 0` in `check_strict_http_500`, and `"domain_delay_ms": 0` in `check_server_pause_resume` (D-14). Add Phase 3 E2E checks verifying `/flaky-503` retry recovery (`retry_count > 0`, `status == "completed"`), `/rate-limited-429` `Retry-After: 1` adherence + recovery, and multi-worker per-domain rate pacing (`-domain-delay` elapsed bound).

---

## Shared Patterns

### Explicit Zero-Value & Legacy v1 Backward Compatibility (Pointer Configs & DTOs)
**Source:** `internal/state/checkpoint.go` (lines 27-36), `internal/controller/controller.go` (lines 66-76), `internal/server/models.go` (lines 31-86), `internal/server/service.go` (lines 53-101)
**Apply to:** `internal/state/checkpoint.go`, `internal/controller/controller.go`, `internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`, `cmd/crawlsync/main.go`, `web/js/app.js`
```go
// Input / Checkpoint structs use pointers + omitempty so nil = legacy/unspecified default,
// while &0 explicitly serializes as 0 (unthrottled / no retries).
DomainDelayMs *int64 `json:"domainDelayMs,omitempty"` // or "domain_delay_ms,omitempty" on StartCrawlRequestDTO
MaxRetries    *int   `json:"maxRetries,omitempty"`    // or "max_retries,omitempty" on StartCrawlRequestDTO

// Status / Session output DTOs use concrete value types WITHOUT omitempty:
DomainDelayMs int64 `json:"domain_delay_ms"`
MaxRetries    int   `json:"max_retries"`
```
*Note:* In `web/js/app.js`, match `const parsedDepth = parseInt(inputMaxDepth?.value ?? '2', 10); ... Number.isNaN(parsedDepth)` instead of `|| default` so user input `0` is preserved.

### Per-Request Timeout vs Controller Shutdown Cancellation (`IsInterruptedError`)
**Source:** `internal/fetcher/robots.go` (lines 280-303), `internal/controller/worker.go` (lines 303-306), `internal/controller/controller.go` (lines 521-531)
**Apply to:** `internal/fetcher/fetcher.go`, `internal/controller/worker.go`, `internal/controller/controller.go`
```go
if err != nil {
	if ctxErr := ctx.Err(); ctxErr != nil {
		res.Retryable = false
		res.Error = ctxErr
		return res
	}
	if errors.Is(err, context.DeadlineExceeded) {
		res.Retryable = true
		res.Error = fmt.Errorf("request timeout: %v", err) // %v intentionally detaches context.DeadlineExceeded
		return res
	}
```
*Note:* Only parent `ctx.Err()` may match `IsInterruptedError(res.Error)` (`StatusInProgress` preservation on shutdown); per-request `http.Client.Timeout` must set `Retryable = true` without wrapping `context.DeadlineExceeded`.

### Single-Owner CSP Event Loop & Non-Blocking Worker Boundary
**Source:** `internal/controller/controller.go` (lines 82-90, 267-396), `internal/controller/worker.go` (lines 143-170)
**Apply to:** `internal/controller/frontier.go`, `internal/controller/controller.go`, `internal/controller/worker.go`
*Note:* All queue state, `rate.Limiter` consumption, `politenessTimer` resets, cooldowns, and `pausedAt` timer shifting live solely on the `Controller.Run` goroutine. Workers remain stateless against an unbuffered `jobsChan` and never call `time.Sleep` or `rate.Limiter.Wait`.

### Deep-Copy Isolation in `URLManager`
**Source:** `internal/urlmanager/manager.go` (lines 188-199, 240-281, 401-440, 469-545)
**Apply to:** `internal/urlmanager/manager.go`
*Note:* Introducing `NextRetryAt *time.Time` on `URLItem` invalidates shallow struct copies `*item`; every read/snapshot/restore path must allocate a fresh `time.Time` copy via `cloneURLItem` to stay race-free under `go test -race`.

## No Analog Found

| File / Subsystem | Role | Data Flow | Reason |
|------------------|------|-----------|--------|
| `internal/controller/backoff.go` (full-jitter exponential math & `Retry-After > 60s` fail rule) | utility | transform | First retry backoff calculator in the codebase; planner should follow `03-RESEARCH.md` Pattern 3 (`lines 248-267`) and Code Example (`lines 398-418`) using `math/rand/v2.Int64N`. |
| `internal/controller/frontier.go` (`container/heap` delayed-host & per-host retry min-heaps, `golang.org/x/time/rate` `TokensAt`/`AllowN`/`SetLimitAt` non-consuming peek, `ShiftBackoffs`) | service (scheduler) | event-driven | Replaces flat `pendingJobs` slice with first multi-host rate-limited scheduler in the repo; planner should follow `03-RESEARCH.md` Pattern 1 (`lines 206-229`), Pattern 4 (`lines 268-278`), and Code Example (`lines 342-368`, `421-460`). |

## Metadata

**Analog search scope:** All git-tracked Go, JS, HTML, CSS, Python, and module files across `cmd/`, `internal/`, `web/`, `testsite/`, `scripts/`, and `go.mod` (`git ls-files`).
**Files scanned:** 33 target files/analogs plus cross-referenced suites (`recovery_server_test.go`, `query_test.go`, `checkpoint_test.go`, `robots_test.go`, and Phase 2 `02-PATTERNS.md`).
**Pattern extraction date:** 2026-12-16
