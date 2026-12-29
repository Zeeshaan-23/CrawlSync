# Phase 5: Distributed Crawling Architecture - Pattern Map

**Mapped:** 2026-12-29
**Files analyzed:** 17 (6 new `internal/cluster/` files, 5 modified `internal/server/` files, 1 modified CLI entry point, 6 modified `web/` files — note actual paths below, 1 modified E2E script)
**Analogs found:** 15 / 17 (with 2 sub-components noted in `## No Analog Found`)

> **Environment & Path Notes:**
> - `run_command` exits `-1073741502` (`STATUS_DLL_INIT_FAILED`) in this environment, so `git ls-files` could not be executed via shell. All analogs listed below are tracked core source files in the repository tree (no mirror/generated paths).
> - Frontend files live under `web/css/styles.css` and `web/js/{api,components,dashboard,app}.js` — **not** `web/styles.css` or `web/app.js`.
> - `go.mod` uses Go `1.27.3` with only `robotstxt`, `golang.org/x/net`, `golang.org/x/sync`, and `golang.org/x/time`. Keep Phase 5 100% stdlib (`net/http`, `encoding/json`, `encoding/base64`, `crypto/subtle`, `crypto/rand`, `os`).

---

## File Classification

| New/Modified File | Role | Data Flow | Closest Analog | Match Quality |
|-------------------|------|-----------|----------------|---------------|
| `internal/cluster/protocol.go` | model (DTOs) | request-response | `internal/server/models.go`, `internal/controller/worker.go` | exact |
| `internal/cluster/auth.go` | middleware / utility | request-response | `internal/server/middleware.go`, `internal/server/server.go` | role-match |
| `internal/cluster/coordinator.go` | service | event-driven / CRUD | `internal/controller/controller.go`, `internal/controller/frontier.go`, `internal/controller/interfaces.go`, `internal/controller/pagestore.go`, `internal/fetcher/robots.go` | role-match |
| `internal/cluster/worker.go` | service | request-response / transform | `internal/controller/worker.go`, `internal/fetcher/fetcher.go` | exact |
| `internal/cluster/client.go` | utility (HTTP client) | request-response | `internal/fetcher/fetcher.go` | partial |
| `internal/cluster/cluster_test.go` | test | request-response / event-driven | `internal/server/handlers_test.go` | role-match |
| `internal/server/models.go` (modify) | model (DTOs) | request-response | `internal/server/models.go` | exact |
| `internal/server/handlers.go` (modify) | controller (HTTP) | request-response | `internal/server/handlers.go` | exact |
| `internal/server/server.go` (modify) | config / lifecycle | request-response | `internal/server/server.go` | exact |
| `internal/server/service.go` (modify) | service | CRUD / state machine | `internal/server/service.go` | exact |
| `internal/server/handlers_test.go` (modify) | test | request-response | `internal/server/handlers_test.go` | exact |
| `cmd/crawlsync/main.go` (modify) | config / entrypoint | CLI lifecycle | `cmd/crawlsync/main.go` | exact |
| `web/index.html` (modify) | component (view) | UI render | `web/index.html` | exact |
| `web/css/styles.css` (modify) | config (tokens/styles) | UI styling | `web/css/styles.css` | exact |
| `web/js/api.js` (modify) | utility (HTTP client) | request-response | `web/js/api.js` | exact |
| `web/js/components.js` (modify) | component (templates) | transform | `web/js/components.js` | exact |
| `web/js/dashboard.js` (modify) | controller (UI state) | polling / event-driven | `web/js/dashboard.js` | exact |
| `web/js/app.js` (modify) | entrypoint (UI events) | event-driven | `web/js/app.js` | exact |
| `scripts/run_e2e_mock.py` (modify) | test (E2E harness) | batch / process I/O | `scripts/run_e2e_mock.py`, `testsite/server.py` | exact |

---

## Pattern Assignments

### 1. `internal/cluster/protocol.go` (model/DTOs, request-response)

**Analogs:** `internal/server/models.go`, `internal/controller/worker.go`

**DTO & JSON envelope conventions** (`internal/server/models.go` lines 9-26, 108-149):
```go
type APIResponse struct {
	Success bool `json:"success"`
	Data    any  `json:"data"`
}

type APIErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type APIErrorResponse struct {
	Success bool           `json:"success"`
	Error   APIErrorDetail `json:"error"`
}

type WorkerInfoResponseDTO struct {
	ID         int       `json:"id"`
	State      string    `json:"state"`
	CurrentURL string    `json:"current_url"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type WorkerListResponseDTO struct {
	WorkerCount int                     `json:"worker_count"`
	Workers     []WorkerInfoResponseDTO `json:"workers"`
}
```

**Core job/result fields to mirror** (`internal/controller/worker.go` lines 32-55):
```go
type Job struct {
	URL        string `json:"url"`
	Depth      int    `json:"depth"`
	RetryCount int    `json:"retry_count,omitempty"`
}

type CrawlResult struct {
	URL             string        `json:"url"`
	Depth           int           `json:"depth"`
	RetryCount      int           `json:"retry_count,omitempty"`
	StatusCode      int           `json:"status_code"`
	Size            int64         `json:"size"`
	Duration        time.Duration `json:"duration"`
	CrawlDelay      time.Duration `json:"crawl_delay,omitempty"`
	Retryable       bool          `json:"retryable,omitempty"`
	RetryAfter      time.Duration `json:"retry_after,omitempty"`
	HasRetryAfter   bool          `json:"has_retry_after,omitempty"`
	SavedPath       string        `json:"saved_path"`
	DiscoveredLinks []string      `json:"discovered_links"`
	Error           error         `json:"error"`
}
```
- **Reuse notes:** Convert `time.Duration` fields to explicit `*_ms int64` JSON fields on the wire (matches `domain_delay_ms`, `cumulative_elapsed_ms`, `duration_ms` in `internal/server/models.go`).
- **Security invariant (D-07):** Omit `saved_path`, `storage_dir`, and `allow_local` from worker request DTOs (`ACK`/`NACK`/`register`). Encode raw HTML bytes as `[]byte` (Go stdlib JSON base64) so binary/non-UTF-8 bytes survive round-trip into `LocalPageStore.Save`.

---

### 2. `internal/cluster/auth.go` (middleware/utility, request-response)

**Analogs:** `internal/server/middleware.go`, `internal/server/server.go`

**Loopback check to extract & promote from warning to fail-closed error in coordinator mode** (`internal/server/server.go` lines 118-123):
```go
	// Security check: Warn operator if binding beyond loopback addresses
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		log.Printf("[HTTP Server SECURITY NOTICE] Server configured to bind on %s. "+
			"Exposing the API beyond localhost without access control or reverse proxy authentication "+
			"is insecure.", host)
	}
```
- Note: also consider `strings.EqualFold(host, "localhost")` and `net.ParseIP(host).IsLoopback()` (or matching `127.0.0.1`, `localhost`, `::1`, and any loopback IP) so `127.0.0.2` or `[::1]` are handled cleanly.

**Middleware wrapping & JSON error envelope** (`internal/server/middleware.go` lines 40-62, 86-109):
```go
func panicRecoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		...
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(APIErrorResponse{
			Success: false,
			Error: APIErrorDetail{
				Code:    "INTERNAL_ERROR",
				Message: "An internal server error occurred",
			},
		})
	})
}

// corsMiddleware already allows Authorization header (line 93):
w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, Authorization")
```
- **No exact auth analog exists** for `crypto/subtle.ConstantTimeCompare` Bearer verification — write a concise helper checking `Authorization: Bearer <token>` with `subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1`, returning `401 Unauthorized` with standard `APIErrorResponse` (`code: "UNAUTHORIZED"`).

---

### 3. `internal/cluster/coordinator.go` (service, event-driven/CRUD)

**Analogs:**
- `internal/controller/interfaces.go` — reuse `controller.Frontier`, `controller.URLStore`, `controller.SessionStore`
- `internal/controller/pagestore.go` — reuse `controller.PageStore` / `controller.NewLocalPageStore`
- `internal/controller/frontier.go` — reuse `controller.NewHostFrontier` (single-owner, NO internal mutex!)
- `internal/controller/controller.go` — reuse `handleCrawlResult` retry/backoff/cooldown/discovery logic & `DefaultBackoffPolicy()`
- `internal/fetcher/robots.go` — reuse `fetcher.NewRobotsCache` (SSRF-safe transport + `singleflight` + `Crawl-delay`)
- `internal/server/service.go` — reuse mutex discipline (never hold lock during blocking I/O)

**Reusable interface contracts** (`internal/controller/interfaces.go` lines 10-43):
```go
type Frontier interface {
	Len() int
	Enqueue(job Job, now time.Time)
	ScheduleRetry(job Job, nextRetryAt, now time.Time)
	ObserveCrawlDelay(hostKey string, crawlDelay time.Duration, now time.Time)
	SetHostCooldown(hostKey string, until, now time.Time)
	PeekReady(now time.Time) (job Job, hostKey string, fromRetry bool, ok bool, wakeAt time.Time)
	ConfirmDispatched(hostKey string, fromRetry bool, now time.Time)
	ShiftBackoffs(delta time.Duration, now time.Time)
}

type URLStore interface {
	TrySchedule(rawURL string, depth int) (bool, string, error)
	MarkInProgress(normURL string) error
	MarkCompletedWithMetadata(normURL string, statusCode int, size int64, duration time.Duration, savedPath string) error
	MarkFailed(normURL string, statusCode int, err error) error
	MarkRetrying(normURL string, statusCode int, err error, retryCount int, nextRetryAt time.Time) error
	GetStats() urlmanager.Stats
	Snapshot() urlmanager.Snapshot
	GetPendingItems() []urlmanager.URLItem
	GetRetryingItems() []urlmanager.URLItem
	ShiftRetryingNextRetryAt(delta time.Duration)
}

type SessionStore interface {
	Save(sessionID string, cfg state.CheckpointConfig, snap urlmanager.Snapshot, elapsed ...time.Duration) (*state.Checkpoint, error)
	SaveCount() int64
	SetSaveCount(seq int64)
}
```

**Path-safe sharded persistence** (`internal/controller/pagestore.go` lines 18-22, 48-84):
```go
type PageStore interface {
	Save(pageURL string, body []byte) (savedPath string, err error)
	Read(savedPath string) ([]byte, error)
	Validate(savedPath string) (string, error)
}
```
- Call `pageStore.Save(lease.URL, ackBody)` using the **Coordinator's own `lease.URL`**, never a URL or path supplied by the worker!

**Centralized `robots.txt` check before leasing** (`internal/controller/worker.go` lines 178-194 + `internal/fetcher/robots.go` lines 123-163):
```go
	if wp.respectRobots && wp.robotsCache != nil {
		decision, err := wp.robotsCache.Check(ctx, job.URL)
		if err != nil {
			res.Error = err
			return res
		}
		res.CrawlDelay = decision.CrawlDelay
		if !decision.Allowed {
			reason := decision.Reason
			if reason == "" {
				reason = "disallowed by host policy"
			}
			res.Error = fmt.Errorf("%s: %s", urlmanager.RobotsBlockedErrorPrefix, reason)
			return res
		}
	}
```
- **CRITICAL Lock Discipline** (`internal/fetcher/robots.go` line 124): `Never hold rc.mu during network I/O or singleflight waits.`
  In Coordinator `ClaimTasks`, pop candidate jobs from `HostFrontier` under `c.mu`, **release `c.mu`**, run `c.robotsCache.Check(ctx, job.URL)` (so concurrent worker claims coalesce via `singleflight` without stalling heartbeats/ACKs), then **reacquire `c.mu`** to either record `robots_blocked` + `ObserveCrawlDelay` or mint the lease and call `urlStore.MarkInProgress`.
  *(If robots blocks the URL, loop to try the next ready job up to the requested batch size `N`, respecting `HostFrontier` pacing.)*

**Retry/cooldown/backoff handling to mirror** (`internal/controller/controller.go` lines 555-626 + `internal/controller/backoff.go` lines 9-37):
```go
		policy := DefaultBackoffPolicy()
		maxRetries := c.config.EffectiveMaxRetries()

		if res.HasRetryAfter && policy.ExceedsMax(res.RetryAfter) {
			failErr := fmt.Errorf("%w: Retry-After %v exceeds max backoff %v", res.Error, res.RetryAfter, policy.Max)
			_ = c.urlStore.MarkFailed(res.URL, res.StatusCode, failErr)
			return
		}
		if res.Retryable && res.RetryCount < maxRetries {
			nextCount := res.RetryCount + 1
			delay := res.RetryAfter
			if !res.HasRetryAfter {
				delay = policy.FullJitter(res.RetryCount)
			}
			nextAt := now.Add(delay)
			_ = c.urlStore.MarkRetrying(res.URL, res.StatusCode, res.Error, nextCount, nextAt)
			frontier.ScheduleRetry(Job{URL: res.URL, Depth: res.Depth, RetryCount: nextCount}, nextAt, now)
			if res.StatusCode == http.StatusTooManyRequests || res.HasRetryAfter {
				frontier.SetHostCooldown(hostKey, nextAt, now)
			}
			return
		}
```
- Note: `controller.normalizeHostKey` and `controller.DefaultBackoffPolicy` are in package `controller` — `DefaultBackoffPolicy` is exported; `normalizeHostKey` is unexported, so keep a small equivalent or export/avoid duplication if minimal.
- **Note on `urlStore.TrySchedule` & `MaxPages`** (`internal/controller/controller.go` lines 812-835): hoist `discovered := c.urlStore.GetStats().TotalDiscovered` before iterating `ack.Links` to preserve `O(1)` stats discipline.

**Read-only `URLStore` seam for `CrawlerService`** (`internal/server/service.go` lines 105-110):
```go
type URLStore interface {
	GetStats() urlmanager.Stats
	GetFilteredURLs(opts urlmanager.URLFilterOptions) (items []urlmanager.URLItem, total int, filtered int)
	GetBySequence(seq int64) (*urlmanager.URLItem, bool)
}
```
- Because Coordinator owns `urlmanager.Manager`, `CrawlerService` (or Coordinator mode status/stats/urls/workers handlers) can expose the exact same `GetStats`, `GetURLs`, `GetURLBySequence`, `CreateCheckpoint`, `Pause`, `Resume`, `Stop` endpoints so the existing dashboard UI works seamlessly in Coordinator mode!

---

### 4. `internal/cluster/worker.go` (service, request-response/transform)

**Analogs:** `internal/controller/worker.go`, `internal/fetcher/fetcher.go`

**Fetch + parse pattern to copy verbatim (minus `RobotsCache` and minus `savePageToDisk`)** (`internal/controller/worker.go` lines 196-238):
```go
	// 1. Fetch webpage (passes ctx to respect cancellation / timeouts)
	fetchRes := wp.fetcher.Fetch(ctx, job.URL)
	res.StatusCode = fetchRes.StatusCode
	res.Size = fetchRes.Size
	res.Duration = fetchRes.Duration
	res.Retryable = fetchRes.Retryable
	res.RetryAfter = fetchRes.RetryAfter
	res.HasRetryAfter = fetchRes.HasRetryAfter
	...
	if fetchRes.Error != nil {
		res.Error = fetchRes.Error
		return res
	}
	if err := ctx.Err(); err != nil {
		res.Error = err
		return res
	}
	// Extract hyperlinks from downloaded body (worker NEVER saves to disk)
	links, err := parser.ExtractLinks(bytes.NewReader(fetchRes.Body), job.URL, parser.ParseOptions{
		SameDomainOnly: wp.sameDomain,
	})
```
- Reuse `fetcher.New(fetcher.Config{Timeout: ..., AllowLocal: cfg.AllowLocal, MaxBodySize: fetcher.DefaultMaxBodySize, SameDomainOnly: task.SameDomain, SeedHost: task.SeedHost})` (or per-task `SameDomainOnly` / `SeedHost` check via `parser.ExtractLinks` + safe `fetcher.Fetcher` preserving `AllowLocal` strictly from the worker's `-allow-local` CLI flag — D-07).
- **Graceful shutdown:** on `ctx.Done()`, `NACK` all uncompleted claimed leases with a short background timeout context (e.g., `context.WithTimeout(context.Background(), 3*time.Second)`) before exiting `wg.Wait()` (D-08).
- **Goroutine lifecycle:** mirror `defer wg.Done()` (`internal/controller/worker.go` line 132) for fetch workers and heartbeat goroutine.

---

### 5. `internal/cluster/client.go` (utility/HTTP client, request-response)

**Analog:** `internal/fetcher/fetcher.go` (lines 68-86, 224-252)

```go
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
```
- Bound response reads with `io.LimitReader(resp.Body, maxResponseBytes)` and parse `APIResponse` / `APIErrorResponse` envelopes cleanly.
- Use a dedicated `&http.Client{Timeout: ...}` with reasonable idle pool settings.
- Distinguish `409 Conflict` (lease expired/reassigned — log & ignore per D-04) and `401 Unauthorized` (fail fast / log clearly).

---

### 6. `internal/server/handlers.go`, `models.go`, `server.go`, `service.go` (HTTP API & Coordinator hook)

**Exact HTTP handler hygiene patterns to copy verbatim:**

1. **Go 1.22+ `ServeMux` method-aware routing** (`internal/server/handlers.go` lines 34-54):
   ```go
   mux := http.NewServeMux()
   h := &apiHandler{service: cfg.Service}

   mux.HandleFunc("POST /api/crawl/start", h.handleCrawlStart)
   mux.HandleFunc("GET /api/crawl/status", h.handleCrawlStatus)
   ...
   mux.HandleFunc("GET /api/urls/{id}", h.handleURLDetail)

   // New Phase 5 cluster routes:
   mux.HandleFunc("GET /api/cluster/status", h.handleClusterStatus) // read-only, always mounted (reports Standalone vs Coordinator)
   // Mounted when Coordinator is active (and wrapped in cluster bearer auth middleware when configured):
   mux.HandleFunc("POST /api/cluster/workers/register", ...)
   mux.HandleFunc("POST /api/cluster/workers/{id}/heartbeat", ...)
   mux.HandleFunc("POST /api/cluster/tasks/claim", ...)
   mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/ack", ...)
   mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/nack", ...)

   staticHandler := createStaticHandler(cfg)
   mux.Handle("GET /", staticHandler)
   ```
   > **CRITICAL `ServeMux` + `GET /` Gotcha (`internal/server/handlers.go` lines 57-63, 98-102):**
   > Because `mux.Handle("GET /", staticHandler)` matches *all* unmatched `GET` requests, it shadows Go 1.22's automatic `405 Method Not Allowed` for `POST`-only routes! That is why `handlers.go` maintains:
   > ```go
   > var postOnlyAPIRoutes = map[string]bool{
   > 	"/api/crawl/start":      true,
   > 	"/api/crawl/pause":      true,
   > 	"/api/crawl/resume":     true,
   > 	"/api/crawl/stop":       true,
   > 	"/api/crawl/checkpoint": true,
   > }
   > ```
   > Add `"/api/cluster/workers/register": true`, `"/api/cluster/tasks/claim": true`, and check `/api/cluster/workers/{id}/heartbeat`, `/api/cluster/tasks/{leaseId}/ack`, `/api/cluster/tasks/{leaseId}/nack` prefix/suffix in `createStaticHandler` so `GET` against those paths returns `405` with `Allow: POST` instead of `404`.

2. **Standard response writers** (`internal/server/handlers.go` lines 133-152):
   ```go
   func writeJSON(w http.ResponseWriter, statusCode int, data any) {
   	w.WriteHeader(statusCode)
   	_ = json.NewEncoder(w).Encode(APIResponse{
   		Success: true,
   		Data:    data,
   	})
   }

   func writeError(w http.ResponseWriter, statusCode int, code, message string) {
   	w.WriteHeader(statusCode)
   	_ = json.NewEncoder(w).Encode(APIErrorResponse{
   		Success: false,
   		Error: APIErrorDetail{
   			Code:    code,
   			Message: message,
   		},
   	})
   }
   ```

3. **Strict JSON decoding** (`internal/server/handlers.go` lines 165-225):
   ```go
   const maxRequestBodyBytes = 1024 * 1024 // 1 MB limit

   func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
   	ct := r.Header.Get("Content-Type")
   	if ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
   		return &httpError{
   			statusCode: http.StatusUnsupportedMediaType,
   			code:       "UNSUPPORTED_MEDIA_TYPE",
   			message:    "Content-Type must be application/json",
   		}
   	}

   	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
   	dec := json.NewDecoder(r.Body)
   	dec.DisallowUnknownFields()

   	if err := dec.Decode(dst); err != nil {
   		var maxBytesErr *http.MaxBytesError
   		if errors.As(err, &maxBytesErr) {
   			return &httpError{statusCode: http.StatusRequestEntityTooLarge, code: "PAYLOAD_TOO_LARGE", ...}
   		}
   		var unmarshalErr *json.UnmarshalTypeError
   		if errors.As(err, &unmarshalErr) {
   			return &httpError{statusCode: http.StatusBadRequest, code: "INVALID_JSON", ...}
   		}
   		if strings.HasPrefix(err.Error(), "json: unknown field") {
   			return &httpError{statusCode: http.StatusBadRequest, code: "INVALID_JSON", message: err.Error()}
   		}
   		return &httpError{statusCode: http.StatusBadRequest, code: "INVALID_JSON", ...}
   	}

   	var extra struct{}
   	if err := dec.Decode(&extra); err != io.EOF {
   		return &httpError{
   			statusCode: http.StatusBadRequest,
   			code:       "INVALID_JSON",
   			message:    "Request body must contain only a single JSON object",
   		}
   	}
   	return nil
   }
   ```
   > **CRITICAL Body-Size Adaptation for `ACK` (D-07):**
   > Parameterize `decodeJSONBodyWithLimit(w, r, dst, maxBytes)` (and keep `decodeJSONBody` delegating with `maxRequestBodyBytes = 1 MiB`) so `POST /api/cluster/tasks/{leaseId}/ack` can accept up to `5 MiB` raw HTML (`base64` ≈ `6.67 MiB`) + JSON envelope overhead (e.g. `8 * 1024 * 1024` bytes), while rejecting oversized payloads with `413 PAYLOAD_TOO_LARGE` and validating decoded `len(body) <= fetcher.DefaultMaxBodySize`.

4. **Server timeouts & two-phase shutdown** (`internal/server/server.go` lines 25-29, 240-316):
   ```go
   DefaultReadHeaderTimeout = 5 * time.Second
   DefaultReadTimeout       = 15 * time.Second
   DefaultWriteTimeout      = 30 * time.Second
   DefaultIdleTimeout       = 60 * time.Second
   DefaultMaxHeaderBytes    = 1 << 20 // 1 MB
   ```
   - On `Server.Shutdown(ctx)`: Phase 1 drains HTTP listener with `httpDrainBudget`; Phase 2 stops Coordinator reaper / commits shutdown checkpoint / calls `s.service.Shutdown(crawlerCtx)`.
   - `HandlerConfig` & `ServerConfig`: add optional `ClusterCoordinator` (or interface) + `ClusterToken` + `Mode` (`"standalone"` / `"coordinator"`).

5. **Test setup & table-driven handler checks** (`internal/server/handlers_test.go` lines 19-42):
   ```go
   func setupTestHandler(t *testing.T) (*CrawlerService, http.Handler, string) {
   	t.Helper()
   	tempDir, err := os.MkdirTemp("", "crawlsync_hdlr_test_*")
   	...
   	t.Cleanup(func() { _ = os.RemoveAll(tempDir) })
   	svc := NewCrawlerService(ServiceOptions{
   		DefaultStorageDir:    filepath.Join(tempDir, "pages"),
   		DefaultCheckpointDir: filepath.Join(tempDir, "checkpoints"),
   		AllowLocal:           true,
   	})
   	handler := NewHandler(HandlerConfig{Service: svc, CORSOrigins: []string{"http://localhost:3000"}})
   	return svc, handler, tempDir
   }
   ```
   - Mirror tests for: `400 INVALID_JSON` (malformed, unknown field, trailing JSON), `413 PAYLOAD_TOO_LARGE`, `401 UNAUTHORIZED`, `404` unknown lease/worker, `409` stale/expired lease ACK/NACK, `405` wrong method, concurrent read/claim/ack `-race` tests.

---

### 7. `cmd/crawlsync/main.go` (CLI flags & graceful shutdown)

**Analog:** `cmd/crawlsync/main.go` (lines 19-57, 232-235, 315-415)

**Flag declaration & validation pattern** (lines 19-50):
```go
	targetURL := flag.String("url", "https://example.com", "Target start URL to crawl (new session)")
	workers := flag.Int("workers", 5, "Number of concurrent worker goroutines (1-20)")
	...
	allowLocal := flag.Bool("allow-local", false, "Allow crawling localhost/private IP addresses")
	domainDelay := flag.Duration("domain-delay", controller.DefaultDomainDelay, "Minimum delay between requests per domain (e.g. 500ms, 1s; 0 = unthrottled)")
	maxRetries := flag.Int("max-retries", controller.DefaultMaxRetries, "Maximum retry attempts for transient errors (0 = disable retries)")
	serve := flag.Bool("serve", false, "Enable REST API server mode")
	port := flag.Int("port", 8080, "REST API server port (1-65535)")
	host := flag.String("host", "127.0.0.1", "REST API server bind host")
	flag.Parse()

	if *domainDelay < 0 {
		fmt.Printf("[Config ERROR] Invalid domain-delay %v: must be >= 0\n", *domainDelay)
		os.Exit(1)
	}
	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})
```
- Add Phase 5 flags matching D-06 & D-08:
  - `-mode` (`"standalone"`, allowed: `standalone|coordinator|worker`)
  - `-coordinator` (`"http://127.0.0.1:8080"`)
  - `-worker-id` (`""`, auto-generate hostname+random suffix when empty)
  - `-cluster-token` (`""`, fallback to `os.Getenv("CRAWLSYNC_CLUSTER_TOKEN")` when flag not set or empty)
  - `-lease-ttl` (`30 * time.Second`)
  - `-heartbeat-interval` (`10 * time.Second`)
- Preserve `-serve` behavior when `-mode` is default `"standalone"` (`100%` backward compatible).
- Print clear `[Config ERROR] ...` + `os.Exit(1)` if `-mode coordinator` binds a non-loopback `-host` without a cluster token.

**Two existing signal handling patterns to reuse:**
1. **Worker mode** — copy CLI `signal.NotifyContext` (lines 232-235):
   ```go
   ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
   defer stop()
   ```
2. **Coordinator mode** — copy `runServerMode` `sigChan` + `srv.Shutdown(shutdownCtx)` (lines 401-415):
   ```go
   sigChan := make(chan os.Signal, 1)
   signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
   <-sigChan

   fmt.Println("\n[Server] Shutdown signal received. Performing graceful shutdown...")

   shutdownCtx, cancel := context.WithTimeout(context.Background(), srv.ShutdownTimeout())
   defer cancel()

   if err := srv.Shutdown(shutdownCtx); err != nil {
   	fmt.Printf("[Server ERROR] Graceful shutdown error: %v\n", err)
   	os.Exit(1)
   }

   fmt.Println("[Server] Server stopped cleanly.")
   ```

---

### 8. `web/` Dashboard — Minimal Cluster Panel (Matte Graphite Tokens & Polling)

**Analogs:** `web/css/styles.css`, `web/index.html`, `web/js/api.js`, `web/js/components.js`, `web/js/dashboard.js`, `web/js/app.js`

**Exact CSS custom properties (matte graphite ramp)** (`web/css/styles.css` lines 6-59):
```css
:root {
  /* Neutral Graphite Surface Ramp */
  --bg-canvas: #141415;
  --bg-sidebar: #0f0f10;
  --bg-surface: #19191b;
  --bg-surface-elevated: #232325;
  --bg-surface-hover: #2a2a2d;
  --bg-surface-active: #323236;

  /* Hairlines & Borders */
  --border-subtle: rgba(237, 237, 237, 0.08);
  --border-medium: rgba(237, 237, 237, 0.14);
  --border-strong: rgba(237, 237, 237, 0.22);
  --border-focus: #e5a02c;

  /* Typography Ramp (3 Roles) */
  --text-primary: #ededed;
  --text-secondary: #a1a1a6;
  --text-muted: #82828a;

  /* Accent & Muted Semantic Colors */
  --color-accent: #e5a02c;
  --color-accent-subtle: rgba(229, 160, 44, 0.12);
  --color-success: #4cc38a;
  --color-success-subtle: rgba(76, 195, 138, 0.12);
  --color-warning: #e5a02c;
  --color-warning-subtle: rgba(229, 160, 44, 0.12);
  --color-danger: #e5484d;
  --color-danger-subtle: rgba(229, 72, 77, 0.12);
  --color-info: #6e9df5;
  --color-info-subtle: rgba(110, 157, 245, 0.12);

  /* Typography Stacks & Radii */
  --font-sans: 'Inter', -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif;
  --font-mono: 'JetBrains Mono', 'Fira Code', 'Cascadia Code', Consolas, monospace;
  --radius-sm: 4px;
  --radius-md: 8px;
  --radius-lg: 12px;
  --radius-panel: 14px;
}
```

**Exact existing reusable CSS classes for Cluster section:**
- Panel wrapper: `.dashboard-panel` (`background-color: var(--bg-surface); border: 1px solid var(--border-subtle); border-radius: var(--radius-panel); padding: 20px;`)
- Panel header: `.panel-header` + `.panel-title`
- Mode / status badges: `.state-badge` + `.badge-dot` + `.badge-text` with `.badge-running` (active worker / coordinator active), `.badge-paused` (stale worker), `.badge-stopped` (offline), `.badge-idle` (standalone), `.badge-completed` (info/mode badge)
- Summary metric strip: `.secondary-metrics-bar` + `.metric-item` + `.metric-title` + `.metric-data` (for total in-flight leases, reclaimed leases, worker counts)
- Table wrapper & table: `.table-responsive` + `.data-table` (mono tabular nums for heartbeat age, active leases, completed/failed counts; `.table-empty-cell` for clean empty state)
- Do **not** invent gradients, glows, or new colors — reuse existing tokens verbatim.

**HTML panel skeleton mirroring existing sections** (`web/index.html` lines 298-370):
```html
<section id="section-cluster" class="dashboard-panel" aria-label="Cluster Status">
  <div class="panel-header">
    <h2 class="panel-title">Cluster</h2>
    <span class="state-badge badge-idle" id="cluster-mode-badge">
      <span class="badge-dot"></span>
      <span class="badge-text">Standalone</span>
    </span>
  </div>
  <!-- Summary strip shown in coordinator mode; hidden or minimal message in standalone mode -->
  <div class="secondary-metrics-bar" id="cluster-metrics-bar" hidden>
    <div class="metric-item"><span class="metric-title">Active workers</span><span class="metric-data" id="cluster-active-workers">0</span></div>
    <div class="metric-item"><span class="metric-title">In-flight leases</span><span class="metric-data" id="cluster-inflight-leases">0</span></div>
    <div class="metric-item"><span class="metric-title">Reclaimed leases</span><span class="metric-data" id="cluster-reclaimed-leases">0</span></div>
  </div>
  <div class="table-responsive" id="cluster-workers-table-wrap" hidden>
    <table class="data-table">
      <thead>
        <tr>
          <th>Worker ID</th>
          <th>Status</th>
          <th>Concurrency</th>
          <th>Heartbeat age</th>
          <th>Active leases</th>
          <th>Completed</th>
          <th>Failed</th>
        </tr>
      </thead>
      <tbody id="cluster-workers-tbody"></tbody>
    </table>
  </div>
</section>
```
- Standalone cleanliness (D-09): keep `#cluster-metrics-bar` and `#cluster-workers-table-wrap` hidden when `mode === 'standalone'`, showing only the subtle `Standalone` badge and a brief single-line note (no fake rows).

**API client method pattern** (`web/js/api.js` lines 163-185):
```js
  /**
   * GET /api/cluster/status
   * Read-only cluster topology, worker nodes, and lease counters.
   * @returns {Promise<ClusterStatus|null>}
   */
  async getClusterStatus() {
    try {
      return await this._request('/api/cluster/status', { method: 'GET' });
    } catch (err) {
      if (err.status === 404) {
        return null;
      }
      throw err;
    }
  }
```

**XSS-safe component rendering pattern** (`web/js/components.js` lines 12-20, 48-55):
- Always escape server-provided `worker_id` and `status` with `Components.escapeHTML(...)`.
- Format heartbeat age with `Components.formatDuration(ms)` and counts with `Components.formatNumber(n)`.

**Adaptive polling & parallel fetch pattern** (`web/js/dashboard.js` lines 242-316):
```js
    // Poll intervals in _pollCycle(): RUNNING=1000ms, STOPPING=500ms, PAUSED=2000ms, IDLE/STOPPED/COMPLETED=4000ms
    const [statusData, clusterData] = await Promise.all([
      this.api.getStatus(),
      this.api.getClusterStatus().catch(() => null),
    ]);
    // Store in this.state.cluster, call this._renderCluster() inside this.render().
```
- Keep `cluster` fetch isolated with `.catch(() => null)` so a transient cluster endpoint error never breaks standalone telemetry polling.

---

### 9. `scripts/run_e2e_mock.py` (E2E harness — distributed multi-process test)

**Analogs:** `scripts/run_e2e_mock.py`, `testsite/server.py`

**Reusable helpers already in `scripts/run_e2e_mock.py` (lines 31-90):**
```python
find_free_port() -> int
wait_for_http(url: str, timeout: float = 10.0) -> None
http_json(method: str, url: str, payload: dict | None = None) -> tuple[int, dict]
stop_process(proc: subprocess.Popen) -> None
start_mock_server(root_dir: str, port: int, delay: float) -> subprocess.Popen
```

**Process spawning & cleanup pattern** (`scripts/run_e2e_mock.py` lines 466-528):
```python
    site_port = find_free_port()
    api_port = find_free_port()
    pages_dir = os.path.join(work_dir, "dist_pages")
    cp_dir = os.path.join(work_dir, "dist_cp")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(cp_dir, exist_ok=True)

    srv_proc = subprocess.Popen(
        [binary, "-mode", "coordinator", "-host", "127.0.0.1", "-port", str(api_port), ...],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        cwd=root_dir,
    )
    try:
        wait_for_http(f"{base_api}/api/crawl/status", timeout=10.0)
        ...
    finally:
        stop_process(worker2_proc)
        stop_process(worker1_proc)
        stop_process(coord_proc)
        stop_process(mock_proc)
```

**Request-log verification pattern using `testsite/server.py` stdout** (`testsite/server.py` lines 199-203, 212-222):
- Note: `start_mock_server` in `run_e2e_mock.py` currently passes `stdout=subprocess.DEVNULL`. For the distributed E2E check, spawn `testsite/server.py` with `stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True` (or redirect to a log file in `work_dir` to avoid pipe buffer deadlock!) and parse its existing structured lines:
  ```
  [2026-12-29 12:34:56.789] [Thread-1] INCOMING: GET /paced-1.html from 127.0.0.1:54321
  [2026-12-29 12:34:56.790] [Thread-1] RESPONSE: 200 OK for /paced-1.html [paced-1.html, 123 bytes] (elapsed: 0.001s)
  ```
- **Why redirecting to a temp file in `work_dir` is safer than `PIPE`:** zero risk of blocking `testsite/server.py` on a full OS pipe buffer during multi-worker crawls, and works cleanly on Windows and Linux.
- Verify from the captured request log:
  1. `GET /robots.txt` count == `1` (zero duplicate robots fetches across 2 workers).
  2. Non-robots page path counts have zero duplicates across the 2 workers (except the URL deliberately interrupted when killing worker 1 mid-crawl, if the kill happened mid-flight — verify completed URLs & final `checkpoint.json` have zero duplicate records).
  3. Inter-request arrival timestamps for paced domain respect `-domain-delay`.
  4. Killing 1 worker (`worker1.kill()`) mid-crawl with a short `-lease-ttl` (e.g. `2s`) and `-heartbeat-interval` (e.g. `500ms`) causes `GET /api/cluster/status` to report `reclaimed_leases >= 1` and surviving worker 2 finishes the crawl (`state == "COMPLETED"`).

---

## Shared Patterns

### 1. Strict HTTP Input Hygiene & JSON Envelopes
- **Sources:** `internal/server/handlers.go`, `internal/server/models.go`, `internal/server/middleware.go`
- **Apply to:** All new `/api/cluster/*` handlers
- Enforce `Content-Type: application/json`, `http.MaxBytesReader`, `DisallowUnknownFields`, second `Decode` checking `io.EOF`, `writeJSON`/`writeError` envelopes, and safe error mapping (no internal filesystem paths leaked).

### 2. Lock Discipline (Never Hold Mutex Across I/O)
- **Sources:** `internal/server/service.go`, `internal/fetcher/robots.go`, `internal/fetcher/fetcher.go`
- **Apply to:** `internal/cluster/coordinator.go`, `internal/server/service.go`
- Release coordinator mutex before `robotsCache.Check(...)`, `pageStore.Save(...)` (optional/preferred), checkpoint disk writes where possible, and HTTP writes.

### 3. Single-Owner `HostFrontier` & Phase 4 Interface Reuse
- **Sources:** `internal/controller/interfaces.go`, `internal/controller/frontier.go`, `internal/controller/pagestore.go`
- **Apply to:** `internal/cluster/coordinator.go`
- `HostFrontier` has no internal mutex; guard every call with the Coordinator's mutex (or single-owner event loop). Reuse `controller.URLStore`, `controller.SessionStore`, `controller.PageStore` directly.

### 4. SSRF & Path Safety
- **Sources:** `internal/fetcher/fetcher.go`, `internal/controller/pagestore.go`, `internal/server/models.go`
- **Apply to:** `internal/cluster/protocol.go`, `internal/cluster/worker.go`, `internal/cluster/coordinator.go`
- Never accept `allow_local`, `saved_path`, or `storage_dir` from HTTP payloads. Workers enforce `-allow-local` strictly via `fetcher.New`. Coordinator persists `ACK` bodies via `LocalPageStore.Save(lease.URL, body)`.

### 5. Standalone Backward Compatibility & Minimal Dependencies
- **Sources:** `cmd/crawlsync/main.go`, `internal/server/server.go`, `go.mod`
- **Apply to:** All Phase 5 files
- Default `-mode standalone` leaves all existing flags, `-serve` API behavior, dashboard layout, and `scripts/ci.ps1` E2E tests intact. Zero new dependencies in `go.mod`.

---

## No Analog Found

Components with no direct existing match in the repository (follow `05-CONTEXT.md` decisions + Go stdlib):

| Component / Pattern | Role | Data Flow | Reason |
|---------------------|------|-----------|--------|
| `crypto/subtle.ConstantTimeCompare` Bearer auth (`internal/cluster/auth.go`) | middleware | request-response | No token auth exists yet (`SEC-01` general dashboard auth is deferred to `v2`) |
| Lease table, fencing `lease_id`, & stale-lease reaper loop (`internal/cluster/coordinator.go`) | service | event-driven | New distributed concept; use `crypto/rand` lease IDs, bounded reclaim count, and `time.NewTicker` reaper |
| `CRAWLSYNC_CLUSTER_TOKEN` env fallback (`cmd/crawlsync/main.go`) | config | CLI startup | Existing CLI uses only `flag.*`; check `os.Getenv("CRAWLSYNC_CLUSTER_TOKEN")` when `-cluster-token` is unset |

---

## Metadata

**Analog search scope:** `internal/controller/`, `internal/fetcher/`, `internal/server/`, `cmd/crawlsync/`, `web/`, `scripts/`, `testsite/`, `go.mod`
**Files scanned:** 19 source/config files read directly via `read_file`
**Pattern extraction date:** 2026-12-29
