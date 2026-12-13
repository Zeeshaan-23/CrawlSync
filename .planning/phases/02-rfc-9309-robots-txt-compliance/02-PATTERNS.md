# Phase 2: RFC 9309 robots.txt Compliance - Pattern Map

**Mapped:** 2026-12-13
**Files analyzed:** 19 (2 new, 17 modified)
**Analogs found:** 19 / 19 (with `singleflight` + `container/list` LRU + `temoto/robotstxt` portions of `robots.go` noted under No Analog Found)

## File Classification

| New/Modified File | Role | Data Flow | Closest Analog | Match Quality |
|-------------------|------|-----------|----------------|---------------|
| `go.mod` | config | transform | `go.mod` | exact (self) |
| `internal/fetcher/fetcher.go` | service | request-response | `internal/fetcher/fetcher.go` | exact (self) |
| `internal/fetcher/robots.go` | service | request-response + cache | `internal/fetcher/fetcher.go`, `internal/urlmanager/normalize.go`, `internal/urlmanager/manager.go` | partial (hybrid) |
| `internal/fetcher/robots_test.go` | test | request-response | `internal/fetcher/fetcher_test.go` | exact |
| `internal/urlmanager/manager.go` | store | CRUD / aggregation | `internal/urlmanager/manager.go` | exact (self) |
| `internal/urlmanager/manager_test.go` | test | CRUD | `internal/urlmanager/manager_test.go`, `internal/controller/recovery_test.go` | exact |
| `internal/state/checkpoint.go` | model | file-I/O | `internal/state/checkpoint.go` | exact (self) |
| `internal/state/recovery_test.go` | test | file-I/O | `internal/state/recovery_test.go`, `internal/state/checkpoint_test.go` | exact |
| `internal/controller/worker.go` | worker | request-response | `internal/controller/worker.go` | exact (self) |
| `internal/controller/controller.go` | controller | event-driven | `internal/controller/controller.go` | exact (self) |
| `internal/controller/controller_test.go` | test | event-driven | `internal/controller/controller_test.go` | exact (self) |
| `internal/server/models.go` | model | request-response | `internal/server/models.go` | exact (self) |
| `internal/server/service.go` | service | request-response | `internal/server/service.go` | exact (self) |
| `internal/server/handlers.go` | controller | request-response | `internal/server/handlers.go` | exact (self) |
| `internal/server/handlers_test.go` | test | request-response | `internal/server/handlers_test.go` | exact (self) |
| `internal/server/service_test.go` | test | request-response | `internal/server/service_test.go` | exact (self) |
| `cmd/crawlsync/main.go` | cli | event-driven | `cmd/crawlsync/main.go` | exact (self) |
| `testsite/server.py` | test-server | request-response | `testsite/server.py` | exact (self) |
| `scripts/run_e2e_mock.py` | test-e2e | batch | `scripts/run_e2e_mock.py` | exact (self) |

## Pattern Assignments

### `go.mod` (config, transform)

**Analog:** `go.mod` (self)

**Module & direct-require pattern** (`go.mod`, lines 1-5):
```go
module crawlsync

go 1.27.3

require golang.org/x/net v0.62.0
```
*Guidance:* Keep `go 1.27.3` intact and add only `github.com/temoto/robotstxt v1.1.2` and `golang.org/x/sync v0.25.0` (via `go get` / `go mod tidy` so `go.sum` updates cleanly).

---

### `internal/fetcher/fetcher.go` (service, request-response)

**Analog:** `internal/fetcher/fetcher.go` (self)

**Constants & result struct pattern** (`internal/fetcher/fetcher.go`, lines 17-38):
```go
const (
	// DefaultUserAgent identifies CrawlSync requests.
	DefaultUserAgent = "CrawlSync/1.0 (academic project)"

	// DefaultTimeout is the HTTP client timeout per request.
	DefaultTimeout = 10 * time.Second

	// DefaultMaxBodySize limits HTML content to 5MB to avoid memory exhaustion (OS resource bounds).
	DefaultMaxBodySize = 5 * 1024 * 1024
)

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
}
```
*Guidance:* Add `CrawlDelay time.Duration` to `FetchResult` right next to `RetryAfter time.Duration` (per D-03).

**SSRF transport & redirect guard pattern to extract and share** (`internal/fetcher/fetcher.go`, lines 80-169):
```go
	var proxyFunc func(*http.Request) (*url.URL, error)
	if cfg.AllowLocal {
		proxyFunc = http.ProxyFromEnvironment
	}

	transport := &http.Transport{
		Proxy: proxyFunc,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !cfg.AllowLocal {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, fmt.Errorf("invalid address: %w", err)
				}

				// Resolve IP addresses to inspect whether any point to private/local networks
				ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
				if err != nil {
					return nil, fmt.Errorf("dns resolution failed for %s: %w", host, err)
				}

				for _, ip := range ips {
					if isDisallowedIP(ip) {
						return nil, fmt.Errorf("connection to private/local IP blocked: %s (%s)", host, ip.String())
					}
				}

				// Dial using first safe IP to prevent DNS rebinding race conditions
				if len(ips) > 0 {
					addr = net.JoinHostPort(ips[0].String(), port)
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	f.client = &http.Client{
		Transport: transport,
		Timeout:   cfg.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}

			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "http" && scheme != "https" {
				return fmt.Errorf("redirect to unsupported scheme blocked: %s", req.URL.Scheme)
			}

			if cfg.SameDomainOnly {
				baseHost := cfg.SeedHost
				if baseHost == "" && len(via) > 0 {
					baseHost = via[0].URL.Hostname()
				}
				if baseHost != "" && !parser.IsSameDomain(baseHost, req.URL.Hostname()) {
					return fmt.Errorf("cross-domain redirect blocked: %s -> %s", baseHost, req.URL.Hostname())
				}
			}

			// Enforce DNS-resolved IP checks on redirects if local access is disallowed
			if !cfg.AllowLocal {
				host := strings.ToLower(req.URL.Hostname())
				if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") {
					return fmt.Errorf("redirect to disallowed host blocked: %s", host)
				}
				if ip := net.ParseIP(host); ip != nil {
					if isDisallowedIP(ip) {
						return fmt.Errorf("redirect to private IP blocked: %s", ip.String())
					}
					return nil
				}
				ips, err := net.DefaultResolver.LookupIP(req.Context(), "ip", host)
				if err != nil {
					return fmt.Errorf("redirect dns resolution failed for %s: %w", host, err)
				}
				for _, ip := range ips {
					if isDisallowedIP(ip) {
						return fmt.Errorf("redirect to private/local IP blocked: %s (%s)", host, ip.String())
					}
				}
			}
			return nil
		},
	}
```
*Guidance:* Extract `CheckRedirect` into `newCheckRedirect(...)` parameterized by `(allowLocal, sameDomainOnly bool, seedHost string, maxRedirects int, tooManyErr error)` so `Fetcher` uses `(cfg.AllowLocal, cfg.SameDomainOnly, cfg.SeedHost, 10, ...)` and `RobotsCache` reuses `f.client.Transport` + `newCheckRedirect(cfg.AllowLocal, false, "", ...)` (allowing up to 5 cross-host redirects per RFC 9309 while preserving identical SSRF protection).

---

### `internal/fetcher/robots.go` (service, request-response + cache)

**Analogs:** `internal/fetcher/fetcher.go` (SSRF transport & bounded read), `internal/urlmanager/normalize.go` (authority normalization), `internal/urlmanager/manager.go` (mutex-guarded in-memory map discipline)

**Authority & scheme normalization pattern** (`internal/urlmanager/normalize.go`, lines 38-57):
```go
	// Only http and https are allowed
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}
	u.Scheme = scheme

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
	u.Host = host
```

**HTTP request creation, User-Agent, and `io.LimitReader` bounded body read pattern** (`internal/fetcher/fetcher.go`, lines 199-216, 242-256):
```go
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		res.Duration = time.Since(start)
		res.Error = fmt.Errorf("failed to create request: %w", err)
		return res
	}

	req.Header.Set("User-Agent", f.config.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	// Execute HTTP request
	resp, err := f.client.Do(req)
	if err != nil {
		res.Duration = time.Since(start)
		res.Error = err
		return res
	}
	defer resp.Body.Close()
```
```go
	// Limit reader to prevent memory exhaustion (DoS / resource starvation in OS)
	// We read at most MaxBodySize + 1 bytes to detect truncation.
	limitReader := io.LimitReader(resp.Body, f.config.MaxBodySize+1)
	body, err := io.ReadAll(limitReader)
```
*Guidance:* For `/robots.txt`, set `Accept: text/plain,*/*;q=0.8` (or omit HTML-only `Accept`), use `500 * 1024` (`DefaultRobotsMaxBodySize`) with `io.LimitReader(resp.Body, maxBodySize+1)`, and when truncated, trim back to the last `'\n'` so a rule path is never split mid-line.

**Mutex discipline pattern (never hold locks during network I/O)** (`internal/urlmanager/manager.go`, lines 98-106; `internal/fetcher/fetcher.go`, line 179):
```go
// OS CONCURRENCY NOTE: Never hold locks during this call as it performs blocking network I/O.
```
```go
	// CRITICAL SECTION START: Mutual Exclusion
	m.mu.Lock()
	defer m.mu.Unlock()
```
*Guidance:* Use `sync.Mutex` (NOT `sync.RWMutex.RLock()`, because `container/list.MoveToFront` mutates pointers on cache hits) strictly for in-memory map + LRU list access; release the mutex before `singleflight.DoChan` network fetches.

*(Note: `singleflight.DoChan`, `container/list` LRU eviction, and `temoto/robotstxt.FromStatusAndBytes` / `TestAgent` have no existing codebase analog — see "No Analog Found" and `02-RESEARCH.md` Pattern 1 & Code Example 1.)*

---

### `internal/fetcher/robots_test.go` (test, request-response)

**Analog:** `internal/fetcher/fetcher_test.go`

**Mock HTTP server + table-driven test pattern** (`internal/fetcher/fetcher_test.go`, lines 14-27, 111-141, 183-217):
```go
func TestFetcher_HTMLSuccess(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<html><body>Hello CrawlSync</body></html>")
	}))
	defer ts.Close()

	// Must set AllowLocal: true because httptest.Server binds to 127.0.0.1 (local address)
	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: true,
	})
```
```go
	tests := []struct {
		name          string
		statusCode    int
		contentType   string
		body          string
...
	}{
...
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
...
```

**Proxy disabled & SSRF redirect verification pattern** (`internal/fetcher/fetcher_test.go`, lines 220-293):
```go
func TestFetcher_ProxyDisabledWhenDisallowLocal(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html><body>Via Proxy</body></html>")
	}))
	defer proxy.Close()

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)

	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: false,
	})
...
```
```go
func TestFetcher_RedirectSSRFBlocked(t *testing.T) {
...
	tests := []struct {
		name      string
		targetURL string
	}{
		{name: "localhost", targetURL: "http://localhost/admin"},
		{name: "dot local", targetURL: "http://printer.local/status"},
		{name: "IPv4 loopback", targetURL: "http://127.0.0.1/secret"},
		{name: "IPv6 loopback", targetURL: "http://[::1]/secret"},
		{name: "link-local metadata", targetURL: "http://169.254.169.254/latest/meta-data/"},
		{name: "unsupported scheme", targetURL: "ftp://example.com/file"},
		{name: "unresolvable hostname fails closed", targetURL: "http://nonexistent.invalid.test/"},
	}
```

---

### `internal/urlmanager/manager.go` (store, CRUD / aggregation)

**Analog:** `internal/urlmanager/manager.go` (self)

**Constants, Stats struct, and GetStats / Snapshot aggregation pattern** (`internal/urlmanager/manager.go`, lines 17-22, 44-58, 199-248):
```go
const (
	StatusPending    URLStatus = "pending"
	StatusInProgress URLStatus = "in_progress"
	StatusCompleted  URLStatus = "completed"
	StatusFailed     URLStatus = "failed"
)
```
```go
// Stats represents aggregated crawl status counts.
type Stats struct {
	TotalDiscovered int `json:"total_discovered"`
	Pending         int `json:"pending"`
	InProgress      int `json:"in_progress"`
	Completed       int `json:"completed"`
	Failed          int `json:"failed"`
}
```
```go
func (m *Manager) GetStats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var stats Stats
	stats.TotalDiscovered = len(m.urls)

	for _, item := range m.urls {
		switch item.Status {
		case StatusPending:
			stats.Pending++
		case StatusInProgress:
			stats.InProgress++
		case StatusCompleted:
			stats.Completed++
		case StatusFailed:
			stats.Failed++
		}
	}
	return stats
}
```
*Guidance:* Add `RobotsBlockedErrorPrefix = "robots.txt disallowed"` and `RobotsBlocked int \`json:"robots_blocked"\`` on `Stats`. Extract or share the `Status` tally loop between `GetStats()` and `Snapshot()` so `stats.Failed++` and `if strings.HasPrefix(item.ErrorMessage, RobotsBlockedErrorPrefix) { stats.RobotsBlocked++ }` cannot drift. Note `Restore` (`lines 377-385`) already clears `item.ErrorMessage = ""` when `opts.RetryFailed` is true, automatically resetting `RobotsBlocked`.

---

### `internal/urlmanager/manager_test.go` (test, CRUD)

**Analogs:** `internal/urlmanager/manager_test.go` (self), `internal/controller/recovery_test.go`

**Stats, Snapshot isolation, and Failed/RetryFailed assertion pattern** (`internal/urlmanager/manager_test.go`, lines 74-95; `internal/controller/recovery_test.go`, lines 382-406):
```go
	snap := mgr.Snapshot()

	// 1. Verify snapshot counts
	if snap.Stats.TotalDiscovered != 3 {
		t.Errorf("Stats.TotalDiscovered = %d, want 3", snap.Stats.TotalDiscovered)
	}
	if snap.Stats.Completed != 1 || snap.Stats.InProgress != 1 || snap.Stats.Pending != 1 {
		t.Errorf("Stats breakdown mismatch: %+v", snap.Stats)
	}
```
```go
	mgr := urlmanager.NewManager()
	_ = mgr.Restore(records, urlmanager.RestoreOptions{RetryFailed: true})

	item, _ := mgr.GetStatus("https://example.com/fail")
	if item.Status != urlmanager.StatusPending {
		t.Errorf("expected failed URL to be demoted to pending with RetryFailed, got %s", item.Status)
	}
	if item.ErrorMessage != "" {
		t.Errorf("expected error message to be cleared, got %s", item.ErrorMessage)
	}
```

---

### `internal/state/checkpoint.go` (model, file-I/O)

**Analog:** `internal/state/checkpoint.go` (self)

**CheckpointConfig schema pattern** (`internal/state/checkpoint.go`, lines 26-35):
```go
// CheckpointConfig stores crawler parameters needed for documentation and recovery.
type CheckpointConfig struct {
	StartURL       string `json:"startURL"`
	WorkerCount    int    `json:"workerCount"`
	MaxPages       int    `json:"maxPages"`
	MaxDepth       int    `json:"maxDepth"`
	RequestTimeout string `json:"requestTimeout"`
	SameDomainOnly bool   `json:"sameDomainOnly"`
	StorageDir     string `json:"storageDir,omitempty"`
}
```
*Guidance:* Add `RespectRobots *bool \`json:"respectRobots,omitempty"\`` (keep `SchemaVersion = 1`). Using `*bool` with `omitempty` distinguishes legacy v1 checkpoints (`nil` -> default `true`) from explicit `false` (`&false` -> `"respectRobots": false`).

---

### `internal/state/recovery_test.go` (test, file-I/O)

**Analogs:** `internal/state/recovery_test.go` (self), `internal/state/checkpoint_test.go`

**Checkpoint JSON round-trip & mode validation pattern** (`internal/state/checkpoint_test.go`, lines 82-94; `internal/state/recovery_test.go`, lines 552-586):
```go
	// Verify on-disk file can be loaded and validated
	targetPath := filepath.Join(tempDir, CheckpointFileName)
	loaded, err := Load(targetPath)
	if err != nil {
		t.Fatalf("Failed to load saved checkpoint: %v", err)
	}
...
	if loaded.Stats.TotalDiscovered != 2 || loaded.Stats.Completed != 1 {
		t.Errorf("Loaded stats mismatch: %+v", loaded.Stats)
	}
```
```go
func TestRecovery_Validation_MaxDepthModes(t *testing.T) {
	opts := RecoveryValidationOptions{
		AllowLocal: false,
		StorageDir: "data/pages",
	}

	t.Run("SeedOnly_ZeroValidAtDepth0", func(t *testing.T) {
		cp := validTestCheckpoint()
		cp.Config.MaxDepth = 0
		for i := range cp.URLs {
			cp.URLs[i].Depth = 0
		}
		if err := ValidateForRecovery(cp, opts); err != nil {
			t.Fatalf("expected maxDepth=0 with depth 0 items to be valid, got: %v", err)
		}
	})
```
*Guidance:* Add tests verifying legacy v1 checkpoint JSON without `"respectRobots"` unmarshals `RespectRobots == nil`, explicit `&false` round-trips as `*loaded.Config.RespectRobots == false`, and `Stats.RobotsBlocked` + `ErrorMessage: "robots.txt disallowed: ..."` survive `Save` + `LoadWithFallback`.

---

### `internal/controller/worker.go` (worker, request-response)

**Analog:** `internal/controller/worker.go` (self)

**CrawlResult, WorkerPool constructor, processJob, and IsInterruptedError pattern** (`internal/controller/worker.go`, lines 46-101, 164-185, 272-275):
```go
// CrawlResult encapsulates the output of a worker's fetch and parse phase.
type CrawlResult struct {
	URL             string        `json:"url"`
	Depth           int           `json:"depth"`
	StatusCode      int           `json:"status_code"`
	Size            int64         `json:"size"`
	Duration        time.Duration `json:"duration"`
	SavedPath       string        `json:"saved_path"`
	DiscoveredLinks []string      `json:"discovered_links"`
	Error           error         `json:"error"`
}
```
```go
type WorkerPool struct {
	workerCount int
	fetcher     *fetcher.Fetcher
	storageDir  string
	sameDomain  bool

	mu      sync.RWMutex
	workers []WorkerInfo
}

// NewWorkerPool initializes the pool structure with default IDLE states.
func NewWorkerPool(count int, f *fetcher.Fetcher, storageDir string, sameDomain bool) *WorkerPool {
```
```go
func (wp *WorkerPool) processJob(ctx context.Context, workerID int, job Job) CrawlResult {
	res := CrawlResult{
		URL:   job.URL,
		Depth: job.Depth,
	}

	// 1. Fetch webpage (passes ctx to respect cancellation / timeouts)
	fetchRes := wp.fetcher.Fetch(ctx, job.URL)
	res.StatusCode = fetchRes.StatusCode
	res.Size = fetchRes.Size
	res.Duration = fetchRes.Duration

	if fetchRes.Error != nil {
		res.Error = fetchRes.Error
		return res
	}

	// Check if context was canceled immediately after fetch
	if err := ctx.Err(); err != nil {
		res.Error = err
		return res
	}
```
```go
// IsInterruptedError checks whether an error is caused by context cancellation or deadline expiration.
func IsInterruptedError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
```
*Guidance:* Add `CrawlDelay time.Duration \`json:"crawl_delay,omitempty"\`` to `CrawlResult`. Add `robotsCache *fetcher.RobotsCache` and `respectRobots bool` to `WorkerPool` (either updating `NewWorkerPool` or adding `SetRobotsPolicy` / config struct; check call sites — `NewWorkerPool` is only called inside `controller.go:142`). In `processJob`, run `wp.robotsCache.Check(ctx, job.URL)` **before** `wp.fetcher.Fetch`: if `err != nil`, return `res.Error = err` (preserving `context.Canceled` for `IsInterruptedError`!); capture `res.CrawlDelay = decision.CrawlDelay`; if `!decision.Allowed`, return `res.Error = fmt.Errorf("%s: %s", urlmanager.RobotsBlockedErrorPrefix, decision.Reason)` without calling `Fetcher.Fetch` and without wrapping `context.DeadlineExceeded`.

---

### `internal/controller/controller.go` (controller, event-driven)

**Analog:** `internal/controller/controller.go` (self)

**Config & NewController wiring pattern** (`internal/controller/controller.go`, lines 55-70, 129-146):
```go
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
	SessionID          string        // Preserves session ID across recovery
	CumulativeElapsed  time.Duration // Cumulative elapsed runtime from previous sessions
	InitialSequence    int64         // Checkpoint sequence to resume monotonically from
	IsResumed          bool          // Indicates this is a resumed crawl session
}
```
```go
	f := fetcher.New(fetcher.Config{
		Timeout:        cfg.RequestTimeout,
		AllowLocal:     cfg.AllowLocal,
		MaxBodySize:    5 * 1024 * 1024,
		SameDomainOnly: cfg.SameDomainOnly,
		SeedHost:       seedHost,
	})

	wp := NewWorkerPool(cfg.WorkerCount, f, cfg.StorageDir, cfg.SameDomainOnly)
```

**Shutdown lifecycle & checkpoint config pattern** (`internal/controller/controller.go`, lines 180-183, 282-304, 491-501, 520-532):
```go
func (c *Controller) Run(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
```
```go
		case <-ctx.Done():
			// Context canceled (timeout, interruption, or graceful stop)
			close(jobsChan)
			c.wg.Wait()
```
```go
func (c *Controller) handleCrawlResult(res CrawlResult, pendingJobs *[]Job, allowNewPending bool) {
	if res.Error != nil {
		if IsInterruptedError(res.Error) {
			// Interrupted job: Do NOT mark failed; preserve in_progress status for recovery
			log.Printf("[Controller INFO] URL processing interrupted for %s: %v", res.URL, res.Error)
		} else {
			if err := c.urlManager.MarkFailed(res.URL, res.StatusCode, res.Error); err != nil {
				log.Printf("[Controller WARN] failed transitioning %s to failed: %v", res.URL, err)
			}
		}
```
```go
	checkpointCfg := state.CheckpointConfig{
		StartURL:       c.config.StartURL,
		WorkerCount:    c.config.WorkerCount,
		MaxPages:       c.config.MaxPages,
		MaxDepth:       c.config.MaxDepth,
		RequestTimeout: c.config.RequestTimeout.String(),
		SameDomainOnly: c.config.SameDomainOnly,
		StorageDir:     c.config.StorageDir,
	}
```
*Guidance:*
1. Add `RespectRobots *bool` to `Config` (defaulting to `true` when `nil` via a helper like `effectiveRespectRobots()`).
2. In `NewController`, construct `robotsCache` sharing `f`'s transport/SSRF configuration when `respectRobots == true`, and pass both to `WorkerPool`.
3. In `Run`, `defer` closing `c.robotsCache` AND call `c.robotsCache.Close()` on `<-ctx.Done()` **before** `c.wg.Wait()` so in-flight `/robots.txt` fetches abort immediately on `Stop()`/`cancel()`!
4. Persist `RespectRobots: &respectRobots` (or `c.config.RespectRobots` normalized) in `doSaveCheckpoint`.

---

### `internal/controller/controller_test.go` (test, event-driven)

**Analog:** `internal/controller/controller_test.go` (self)

**Seed-only request expectation (needs Phase 2 update) & MaxDepth table test pattern** (`internal/controller/controller_test.go`, lines 158-215, 296-305, 1983-2029):
```go
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requestedPages[r.URL.Path]++
		mu.Unlock()
...
	cfg := Config{
		StartURL:           ts.URL + "/",
		WorkerCount:        3,
		MaxPages:           1, // Only allow 1 page (seed URL)
...
	mu.Lock()
	defer mu.Unlock()
	if len(requestedPages) != 1 || requestedPages["/"] != 1 {
		t.Errorf("expected only root URL to be requested, got: %v", requestedPages)
	}
```
```go
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(fetchStarted)
		})
		<-r.Context().Done()
...
```
```go
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir, err := os.MkdirTemp("", "crawlsync_maxdepth_*")
...
```
*Guidance:* Update `TestController_MaxPages_SeedOnly` (`RespectRobots: boolPtr(false)` or exclude `"/robots.txt"` from `requestedPages`) since `RespectRobots` now defaults to `true`. Keep `TestController_ActiveDownloadCancellation` passing by canceling `robotsCache.Close()` in `Controller.Run` when `ctx.Done()` fires. Add integration tests verifying: default `RespectRobots` blocks `Disallow`ed paths (`stats.Failed`, `stats.RobotsBlocked`, `"robots.txt disallowed"` prefix, 0 requests to blocked path), `RespectRobots: boolPtr(false)` fetches blocked paths, `5xx` `/robots.txt` fails closed, and `CrawlDelay` caps at `30s` on `CrawlResult`.

---

### `internal/server/models.go` (model, request-response)

**Analog:** `internal/server/models.go` (self)

**Pointer input DTO & non-omitted boolean/int response DTO pattern** (`internal/server/models.go`, lines 31-82):
```go
// StartCrawlRequestDTO represents the client payload to start or resume a crawl.
// Note: allow_local is intentionally omitted to maintain server-side SSRF safety.
type StartCrawlRequestDTO struct {
	URL            string `json:"url"`
	Workers        *int   `json:"workers,omitempty"`
	MaxPages       *int   `json:"max_pages,omitempty"`
	MaxDepth       *int   `json:"max_depth,omitempty"`
	TimeoutSeconds *int   `json:"timeout_seconds,omitempty"`
	SameDomain     *bool  `json:"same_domain,omitempty"`
	Resume         *bool  `json:"resume,omitempty"`
	RetryFailed    *bool  `json:"retry_failed,omitempty"`
	PauseOnStart   *bool  `json:"pause_on_start,omitempty"`
}

// CrawlStatusResponseDTO represents the current crawler lifecycle and session status.
type CrawlStatusResponseDTO struct {
	State             string `json:"state"`
	SessionID         string `json:"session_id,omitempty"`
	StartURL          string `json:"start_url,omitempty"`
	WorkerCount       int    `json:"worker_count,omitempty"`
	MaxPages          int    `json:"max_pages,omitempty"`
	MaxDepth          int    `json:"max_depth"`
	SameDomain        bool   `json:"same_domain"`
	CumulativeElapsed int64  `json:"cumulative_elapsed_ms"`
	IsResumed         bool   `json:"is_resumed"`
	IsPaused          bool   `json:"is_paused"`
	LastRunError      string `json:"last_run_error,omitempty"`
}

// CrawlStatsResponseDTO represents aggregated URL counts.
type CrawlStatsResponseDTO struct {
	TotalDiscovered int `json:"total_discovered"`
	Pending         int `json:"pending"`
	InProgress      int `json:"in_progress"`
	Completed       int `json:"completed"`
	Failed          int `json:"failed"`
}
```
*Guidance:* Mirror `SameDomain *bool` in `StartCrawlRequestDTO` (`RespectRobots *bool \`json:"respect_robots,omitempty"\``), mirror `SameDomain bool` (no `omitempty`) in `CrawlStatusResponseDTO` and `CrawlSessionResponseDTO` (`RespectRobots bool \`json:"respect_robots"\``), and add `RobotsBlocked int \`json:"robots_blocked"\`` (no `omitempty`, matching `Failed`) in `CrawlStatsResponseDTO`. Keep `allow_local` omitted from `StartCrawlRequestDTO`.

---

### `internal/server/service.go` (service, request-response)

**Analog:** `internal/server/service.go` (self)

**Options, Request, StatusInfo, SessionInfo & pointer resolution/resume pattern** (`internal/server/service.go`, lines 42-97, 194-269, 290-349, 502-605):
```go
type ServiceOptions struct {
	DefaultStorageDir         string
	DefaultCheckpointDir      string
	DefaultWorkerCount        int
	DefaultCheckpointInterval time.Duration
	AllowLocal                bool // Operator-controlled: controls access to localhost/private networks (SSRF defense)
}

type StartCrawlRequest struct {
	URL                string
	Workers            int
	MaxPages           int
	MaxDepth           *int // 0 = seed-only, -1 = unlimited; defaults to 2 (or checkpoint on resume) when nil
	TimeoutSeconds     int
	SameDomain         *bool // Defaults to true if nil
...
```
```go
	sameDomain := true
	if req.SameDomain != nil {
		sameDomain = *req.SameDomain
	}
```
```go
		if req.SameDomain == nil {
			sameDomain = cp.Config.SameDomainOnly
		}
```
```go
	cfg = controller.Config{
		StartURL:           startURL,
...
		SameDomainOnly:     sameDomain,
		AllowLocal:         s.options.AllowLocal, // Operator controlled
```
```go
	info := &CrawlSessionInfo{
		SessionID:          ctrl.SessionID(),
...
		SameDomain:         cfg.SameDomainOnly,
```
*Guidance:*
1. Add `DefaultRespectRobots *bool` to `ServiceOptions`, `RespectRobots *bool` to `StartCrawlRequest`, and `RespectRobots bool` to `CrawlStatusInfo` and `CrawlSessionInfo`.
2. Resolve `respectRobots := true`; if `s.options.DefaultRespectRobots != nil`, set `respectRobots = *s.options.DefaultRespectRobots`; on `req.Resume` when `req.RespectRobots == nil` and `cp.Config.RespectRobots != nil`, inherit `*cp.Config.RespectRobots`; if `req.RespectRobots != nil`, override `respectRobots = *req.RespectRobots`.
3. Pass `&respectRobots` to `controller.Config.RespectRobots` and populate `RespectRobots` in `startSessionInternal`, `GetStatus()`, and `GetSessionInfo()`. (In `GetStatus()`, when `s.state == StateIdle` / `activeSessionID == ""`, surface the resolved default from `s.options.DefaultRespectRobots` or `true` if `s.activeConfig.RespectRobots == nil`.)

---

### `internal/server/handlers.go` (controller, request-response)

**Analog:** `internal/server/handlers.go` (self)

**DTO mapping in start, status, and stats handlers** (`internal/server/handlers.go`, lines 298-370):
```go
	req.SameDomain = dto.SameDomain
	if dto.Resume != nil {
		req.Resume = *dto.Resume
	}
	if dto.RetryFailed != nil {
		req.RetryFailed = *dto.RetryFailed
	}
	if dto.PauseOnStart != nil {
		req.PauseOnStart = *dto.PauseOnStart
	}

	sessionInfo, err := h.service.StartCrawl(req)
	if err != nil {
		h.mapServiceError(w, err)
		return
	}

	resp := CrawlSessionResponseDTO{
		SessionID:          sessionInfo.SessionID,
		State:              string(sessionInfo.State),
		StartURL:           sessionInfo.StartURL,
		WorkerCount:        sessionInfo.WorkerCount,
		MaxPages:           sessionInfo.MaxPages,
		MaxDepth:           sessionInfo.MaxDepth,
		SameDomain:         sessionInfo.SameDomain,
		StorageDir:         sessionInfo.StorageDir,
		CheckpointDir:      sessionInfo.CheckpointDir,
		CheckpointInterval: sessionInfo.CheckpointInterval.String(),
		IsResumed:          sessionInfo.IsResumed,
	}

	writeJSON(w, http.StatusAccepted, resp)
}

// GET /api/crawl/status
func (h *apiHandler) handleCrawlStatus(w http.ResponseWriter, r *http.Request) {
	st := h.service.GetStatus()

	resp := CrawlStatusResponseDTO{
		State:             string(st.State),
		SessionID:         st.SessionID,
		StartURL:          st.StartURL,
		WorkerCount:       st.WorkerCount,
		MaxPages:          st.MaxPages,
		MaxDepth:          st.MaxDepth,
		SameDomain:        st.SameDomain,
		CumulativeElapsed: st.CumulativeElapsed.Milliseconds(),
		IsResumed:         st.IsResumed,
		IsPaused:          st.IsPaused,
		LastRunError:      st.LastRunError,
	}

	writeJSON(w, http.StatusOK, resp)
}

// GET /api/crawl/stats
func (h *apiHandler) handleCrawlStats(w http.ResponseWriter, r *http.Request) {
	stats, err := h.service.GetStats()
	if err != nil {
		h.mapServiceError(w, err)
		return
	}

	resp := CrawlStatsResponseDTO{
		TotalDiscovered: stats.TotalDiscovered,
		Pending:         stats.Pending,
		InProgress:      stats.InProgress,
		Completed:       stats.Completed,
		Failed:          stats.Failed,
	}

	writeJSON(w, http.StatusOK, resp)
}
```

---

### `internal/server/handlers_test.go` (test, request-response)

**Analog:** `internal/server/handlers_test.go` (self)

**Explicit zero/false JSON serialization test pattern** (`internal/server/handlers_test.go`, lines 893-920):
```go
func TestHandlers_MaxDepthZeroAndUnlimited(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	t.Run("SeedOnly_ZeroSerializesExplicitly", func(t *testing.T) {
		svc, handler, _ := setupTestHandler(t)
		body := `{"url":"` + ts.URL + `/","workers":1,"max_pages":5,"max_depth":0,"pause_on_start":true}`
		req := httptest.NewRequest(http.MethodPost, "/api/crawl/start", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusAccepted {
			t.Fatalf("expected 202 for max_depth=0, got %d: %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"max_depth":0`) {
			t.Errorf("expected start response to serialize max_depth:0, got: %s", rec.Body.String())
		}

		statusReq := httptest.NewRequest(http.MethodGet, "/api/crawl/status", nil)
		statusRec := httptest.NewRecorder()
		handler.ServeHTTP(statusRec, statusReq)
		if !strings.Contains(statusRec.Body.String(), `"max_depth":0`) {
			t.Errorf("expected status JSON to include max_depth:0 without omitempty drop, got: %s", statusRec.Body.String())
		}

		_ = svc.StopCrawl()
	})
```
*Guidance:* Copy this exact pattern to test `respect_robots` omitted (`"respect_robots":true`), `respect_robots: false` (`"respect_robots":false` on both start and status), and `/api/crawl/stats` returning `"robots_blocked"`.

---

### `internal/server/service_test.go` (test, request-response)

**Analog:** `internal/server/service_test.go` (self)

**Pointer option preservation across checkpoint + resume** (`internal/server/service_test.go`, lines 790-858):
```go
func TestService_ResumePreservesMaxDepthZeroAndUnlimited(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()
...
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
```
*Guidance:* Mirror this pattern for `RespectRobots` (`nil` defaults to `true`, `&false` disables blocking and persists across checkpoint + resume, and `ServiceOptions.DefaultRespectRobots` works in server mode).

---

### `cmd/crawlsync/main.go` (cli, event-driven)

**Analog:** `cmd/crawlsync/main.go` (self)

**Flag registration & explicit-override tracking pattern** (`cmd/crawlsync/main.go`, lines 26-45):
```go
	allowLocal := flag.Bool("allow-local", false, "Allow crawling localhost/private IP addresses")
	resume := flag.Bool("resume", false, "Resume crawl session from checkpoint")
	retryFailed := flag.Bool("retry-failed", false, "Retry previously failed URLs when resuming")
	storageDirFlag := flag.String("dir", "data/pages", "Storage directory for downloaded HTML pages")
	checkpointDirFlag := flag.String("checkpoint-dir", "", "Directory containing checkpoints (defaults to data/checkpoints or relative to storage dir)")
	serve := flag.Bool("serve", false, "Enable REST API server mode")
	port := flag.Int("port", 8080, "REST API server port (1-65535)")
	host := flag.String("host", "127.0.0.1", "REST API server bind host")
	flag.Parse()

	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})

	if *serve {
		checkpointDir := resolveCheckpointDir(*checkpointDirFlag, *storageDirFlag, explicitFlags["checkpoint-dir"])
		runServerMode(*host, *port, *storageDirFlag, checkpointDir, *workers, *checkpointInterval, *allowLocal, *resume, *retryFailed)
		return
	}
```

**Resume vs new Config & final stats print pattern** (`cmd/crawlsync/main.go`, lines 110-126, 157-177, 205-212):
```go
		cfg = controller.Config{
			StartURL:           cp.Config.StartURL,
			WorkerCount:        workerCount,
			MaxPages:           cp.Config.MaxPages,
			MaxDepth:           cp.Config.MaxDepth,
			RequestTimeout:     reqTimeout,
			StorageDir:         storageDir,
			CheckpointDir:      checkpointDir,
			CheckpointInterval: cpInterval,
			SameDomainOnly:     cp.Config.SameDomainOnly,
			AllowLocal:         *allowLocal, // Safety permissions come strictly from CLI
			SessionID:          cp.SessionID,
			CumulativeElapsed:  cp.CumulativeElapsed,
			InitialSequence:    cp.Sequence,
			IsResumed:          true,
		}
```
```go
	stats := mgr.GetStats()
	fmt.Printf("Total Elapsed:   %v\n", ctrl.CumulativeElapsed())
	fmt.Printf("Discovered:      %d\n", stats.TotalDiscovered)
	fmt.Printf("Completed:       %d\n", stats.Completed)
	fmt.Printf("Pending:         %d\n", stats.Pending)
	fmt.Printf("Failed:          %d\n", stats.Failed)
	fmt.Println("==================================================")
```
*Guidance:* Add `ignoreRobots := flag.Bool("ignore-robots", false, "Ignore robots.txt directives (use only for controlled local benchmarks/tests)")`. Compute `respectRobots := !*ignoreRobots`; on `-resume`, inherit `*cp.Config.RespectRobots` when `cp.Config.RespectRobots != nil && !explicitFlags["ignore-robots"]`; pass `DefaultRespectRobots: &respectRobots` into `runServerMode` -> `server.ServiceOptions`; print `Respect Robots` in startup summary and `Robots Blocked:  %d\n` in final CLI stats.

---

### `testsite/server.py` (test-server, request-response)

**Analog:** `testsite/server.py` (self)

**Dynamic route handler before `_resolve_page` pattern** (`testsite/server.py`, lines 204-220):
```python
        if requested_path.split("?", 1)[0] == "/status-500":
            err_body = (
                "<!DOCTYPE html><html><head><title>500 Internal Server Error</title></head>"
                "<body><h1>500 Internal Server Error</h1><p>Simulated server failure.</p></body></html>\n"
            ).encode("utf-8")
            self.send_response(HTTPStatus.INTERNAL_SERVER_ERROR)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Content-Length", str(len(err_body)))
            self.send_header("Connection", "close")
            self.end_headers()
            if not is_head:
                self.wfile.write(err_body)
            print(f"[{ts_finished}] [{thread_name}] RESPONSE: 500 INTERNAL SERVER ERROR for {requested_path} (elapsed: {elapsed:.3f}s)", flush=True)
            return

        filename, body = self._resolve_page(requested_path)
```
*Guidance:* Add dynamic routes for `/robots.txt` (`Content-Type: text/plain; charset=utf-8`, body `User-agent: *\nDisallow: /robots-blocked.html\n`) and `/robots-blocked.html` (`Content-Type: text/html; charset=utf-8`, 200 OK HTML page) right alongside `/status-500` before `self._resolve_page(requested_path)` so on-disk `testsite/*.html` remains strictly 37 files (D-04).

---

### `scripts/run_e2e_mock.py` (test-e2e, batch)

**Analog:** `scripts/run_e2e_mock.py` (self)

**Health check & isolated CLI checkpoint verification pattern** (`scripts/run_e2e_mock.py`, lines 92-118, 199-230):
```python
def check_mock_site_health(root_dir: str, port: int) -> None:
    print("[1/4] Verifying mock site health...")
    testsite_dir = os.path.join(root_dir, "testsite")
    html_files = sorted(glob.glob(os.path.join(testsite_dir, "*.html")))
    assert len(html_files) == 37, f"Expected 37 HTML files in testsite/, found {len(html_files)}"
```
```python
def check_strict_http_500(binary: str, port: int, work_dir: str) -> None:
    print("[3b/4] Verifying strict HTTP 500 handling (/status-500)...")
    pages_dir = os.path.join(work_dir, "http500_pages")
    cp_dir = os.path.join(work_dir, "http500_cp")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(cp_dir, exist_ok=True)

    cmd = [
        binary,
        "-url", f"http://127.0.0.1:{port}/status-500",
        "-max-pages", "1",
        "-allow-local",
        "-dir", pages_dir,
        "-checkpoint-dir", cp_dir,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
    assert res.returncode == 0, f"HTTP 500 crawl failed ({res.returncode}):\n{res.stdout}\n{res.stderr}"

    cp_path = os.path.join(cp_dir, "checkpoint.json")
    assert os.path.isfile(cp_path), "checkpoint.json was not created for /status-500"
    with open(cp_path, "r", encoding="utf-8") as f:
        cp = json.load(f)

    urls = cp.get("urls", [])
    assert len(urls) == 1, f"Expected 1 URL record for /status-500, got {len(urls)}"
    assert urls[0].get("status") == "failed", f"Expected status='failed', got {urls[0].get('status')!r}"
    assert urls[0].get("status_code") == 500, f"Expected status_code=500, got {urls[0].get('status_code')!r}"

    saved_html = glob.glob(os.path.join(pages_dir, "**", "*.html"), recursive=True)
    assert len(saved_html) == 0, f"Expected 0 saved .html files for /status-500, found {saved_html}"
    print("  PASS: /status-500 marked failed (status_code=500) with 0 saved HTML files")
```
*Guidance:* Copy `check_strict_http_500`'s structure to add `check_robots_compliance(binary, port, work_dir)` testing both default blocking (`/robots-blocked.html` -> `status == "failed"`, `error_message` starts with `"robots.txt disallowed"`, `stats.robots_blocked == 1`, 0 saved `.html` files) and `-ignore-robots` opt-out (`status == "completed"`, `status_code == 200`, `stats.robots_blocked == 0`, 1 saved `.html` file), while preserving the existing 37-file and 42-URL assertions in `check_mock_site_health` and `check_full_cli_crawl`.

---

## Shared Patterns

### SSRF Network & Redirect Boundary
**Source:** `internal/fetcher/fetcher.go` (lines 80-175)
**Apply to:** `internal/fetcher/fetcher.go`, `internal/fetcher/robots.go`
```go
	var proxyFunc func(*http.Request) (*url.URL, error)
	if cfg.AllowLocal {
		proxyFunc = http.ProxyFromEnvironment
	}

	transport := &http.Transport{
		Proxy: proxyFunc,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !cfg.AllowLocal {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, fmt.Errorf("invalid address: %w", err)
				}
				ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
				if err != nil {
					return nil, fmt.Errorf("dns resolution failed for %s: %w", host, err)
				}
				for _, ip := range ips {
					if isDisallowedIP(ip) {
						return nil, fmt.Errorf("connection to private/local IP blocked: %s (%s)", host, ip.String())
					}
				}
				if len(ips) > 0 {
					addr = net.JoinHostPort(ips[0].String(), port)
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
```
*Note:* `RobotsCache` MUST reuse `Fetcher`'s `*http.Transport` and extractable `newCheckRedirect` validator (`sameDomainOnly = false`, `maxRedirects = 5`) rather than creating an unhardened `&http.Client{}`. `AllowLocal` stays strictly operator-controlled (`cmd/crawlsync/main.go` and `server.ServiceOptions`).

### Pointer Booleans (`*bool`) for Default-True Config & DTOs
**Source:** `internal/server/models.go` (lines 35-38, 52-53) & `internal/server/service.go` (lines 56-59, 194-197, 261-268)
**Apply to:** `internal/controller/controller.go`, `internal/state/checkpoint.go`, `internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`
```go
	MaxDepth       *int   `json:"max_depth,omitempty"`
	SameDomain     *bool  `json:"same_domain,omitempty"`
```
```go
	sameDomain := true
	if req.SameDomain != nil {
		sameDomain = *req.SameDomain
	}
```
```go
	MaxDepth          int    `json:"max_depth"`
	SameDomain        bool   `json:"same_domain"`
```
*Note:* Input/config structs (`StartCrawlRequestDTO`, `StartCrawlRequest`, `CheckpointConfig`, `controller.Config`, `ServiceOptions`) use `*bool` so `nil` safely defaults to `true` (including on zero-value Go literals and legacy v1 checkpoints), while status/session output structs omit `,omitempty` on `bool` so `"respect_robots": false` is always serialized.

### Cancellation vs Failure Classification (`IsInterruptedError`)
**Source:** `internal/controller/controller.go` (lines 491-501) & `internal/controller/worker.go` (lines 272-275)
**Apply to:** `internal/fetcher/robots.go`, `internal/controller/worker.go`, `internal/controller/controller.go`
```go
	if res.Error != nil {
		if IsInterruptedError(res.Error) {
			// Interrupted job: Do NOT mark failed; preserve in_progress status for recovery
			log.Printf("[Controller INFO] URL processing interrupted for %s: %v", res.URL, res.Error)
		} else {
			if err := c.urlManager.MarkFailed(res.URL, res.StatusCode, res.Error); err != nil {
				log.Printf("[Controller WARN] failed transitioning %s to failed: %v", res.URL, err)
			}
		}
```
*Note:* Caller context cancellation (`ctx.Err() != nil`) MUST propagate `ctx.Err()` unchanged so `Stop()` preserves `in_progress` URLs for checkpoint resume and `RobotsCache.Close()` unblocks test servers (`TestController_ActiveDownloadCancellation`, `TestService_StopMidCrawl`). Conversely, `/robots.txt` HTTP timeouts/`5xx` when `ctx.Err() == nil` MUST NOT return raw `context.DeadlineExceeded` — return a disallow decision mapped to `RobotsBlockedErrorPrefix` so `MarkFailed` records the fail-closed block.

### Robots-Blocked Error Prefix & Stats Attribution
**Source:** `internal/urlmanager/manager.go` (lines 199-219, 377-385)
**Apply to:** `internal/urlmanager/manager.go`, `internal/controller/worker.go`, `internal/server/models.go`, `internal/server/handlers.go`, `cmd/crawlsync/main.go`
*Note:* Standardize on `URLStatus = StatusFailed` (`"failed"`) with `ErrorMessage` prefixed by `RobotsBlockedErrorPrefix = "robots.txt disallowed"` (D-01). Both `URLManager.GetStats()` and `URLManager.Snapshot()` count matching `StatusFailed` items into `Stats.RobotsBlocked` so `Pending`, `InProgress`, `Completed`, `Failed`, `Checkpoint`, and the existing `web/` dashboard stay 100% backward-compatible.

## No Analog Found

| File / Subsystem | Role | Data Flow | Reason |
|------------------|------|-----------|--------|
| `internal/fetcher/robots.go` (`singleflight` coalescing, `container/list` 24h/5m TTL LRU, `temoto/robotstxt` parsing) | service / cache | request-response + cache | First RFC 9309 `robots.txt` cache, `singleflight.Group.DoChan` coalescing, and `container/list` LRU in the repository; planner should use `02-RESEARCH.md` Pattern 1, Code Example 1, and Pitfalls 1–4 & 6 for these mechanics while copying SSRF transport/normalization/locking from the codebase analogs above. |

## Metadata

**Analog search scope:** All git-tracked Go, Python, JS, and CI files in `cmd/`, `internal/`, `testsite/`, `scripts/`, `web/`, and `go.mod` (`git ls-files`).
**Files scanned:** 19 target files/analogs plus cross-referenced test suites (`pause_deterministic_test.go`, `pause_http_test.go`, `recovery_test.go`, `checkpoint_test.go`, `scripts/ci.ps1`, `.github/workflows/ci.yml`).
**Pattern extraction date:** 2026-12-13
