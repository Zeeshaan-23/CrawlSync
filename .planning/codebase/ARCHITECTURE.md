---
last_mapped_commit: c1381ec7216606e1d7e4d5882910512de6795ca4
last_mapped_at: 2026-12-12
---
<!-- refreshed: 2026-12-12 -->
# Architecture

**Analysis Date:** 2026-12-12

## System Overview

```text
┌──────────────────────────────────────────────────────────────────────────────┐
│                        Entry & Presentation Layer                            │
├──────────────────────────────┬───────────────────────────────────────────────┤
│     CLI / Daemon Entry       │        Embedded Web Dashboard (SPA)           │
│   `cmd/crawlsync/main.go`    │  `web/index.html`, `web/js/*.js`, `web/fs.go` │
└──────────────┬───────────────┴───────────────────────┬───────────────────────┘
               │                                       │ HTTP / JSON (/api/*)
               ▼                                       ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                       HTTP API & Service Layer                               │
│  `internal/server/server.go` (`Server`)                                      │
│  `internal/server/handlers.go`, `handlers_url.go`, `middleware.go`           │
│  `internal/server/service.go` (`CrawlerService` lifecycle monitor)           │
└──────────────────────────────────────┬───────────────────────────────────────┘
                                       │
                                       ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                     Orchestration & Concurrency Layer                        │
│  `internal/controller/controller.go` (`Controller` single-owner event loop)  │
│  `internal/controller/worker.go` (`WorkerPool` fixed goroutine pool)         │
└──────────┬───────────────────────────┬───────────────────────────┬───────────┘
           │                           │                           │
           ▼                           ▼                           ▼
┌─────────────────────┐   ┌─────────────────────────┐   ┌──────────────────────┐
│    URL Management   │   │   Network & Parsing     │   │  State Persistence   │
│`internal/urlmanager`│   │`internal/fetcher`       │   │`internal/state`      │
│`manager.go`         │   │`fetcher.go` (SSRF-safe) │   │`checkpoint.go`       │
│`normalize.go`       │   │`internal/parser`        │   │`recovery.go`         │
└──────────┬──────────┘   │`links.go`               │   └──────────┬───────────┘
           │              └────────────┬────────────┘              │
           │                           │                           │
           ▼                           ▼                           ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                         Filesystem & External Targets                        │
│  HTML pages (`data/pages/*.html`) | Checkpoints (`data/checkpoints/*.json`)  │
└──────────────────────────────────────────────────────────────────────────────┘
```

## Component Responsibilities

| Component | Responsibility | File |
|-----------|----------------|------|
| CLI & Server Bootstrap | Parses flags, initializes CLI crawl or HTTP daemon mode, handles OS signals (`SIGINT`, `SIGTERM`) | `cmd/crawlsync/main.go` |
| HTTP Server | Manages `net.Listener`, timeouts, and two-phase graceful shutdown (HTTP drain then crawler stop) | `internal/server/server.go` |
| HTTP Router & Middleware | Registers Go 1.22+ method-aware routes, serves static dashboard assets, applies JSON/CORS/logging/panic middleware | `internal/server/handlers.go`, `internal/server/middleware.go` |
| Crawler Service | Application-level monitor managing session lifecycle (`IDLE`, `RUNNING`, `PAUSED`, `STOPPING`, `STOPPED`, `COMPLETED`) | `internal/server/service.go` |
| Controller | Single-owner scheduler event loop; dispatches jobs, drains results, handles pause/resume/stop/checkpoint commands | `internal/controller/controller.go` |
| Worker Pool | Fixed-size goroutine pool (`1-20` workers) executing HTTP fetch, disk write, and link extraction | `internal/controller/worker.go` |
| Fetcher | Executes HTTP GET requests with dial-time SSRF protection, redirect validation, Content-Type checks, and 5 MB body cap | `internal/fetcher/fetcher.go` |
| Parser | Tokenizes HTML via `golang.org/x/net/html`, extracts `<a href>` links, resolves relative URLs, filters schemes/domains | `internal/parser/links.go` |
| URL Manager | Thread-safe monitor (`sync.RWMutex`) for URL normalization, atomic deduplication, sequence ordering, and pagination/filtering | `internal/urlmanager/manager.go`, `internal/urlmanager/normalize.go` |
| Checkpoint & Recovery | Atomic temp-file + `fsync` + rename checkpointing with `.prev.json` rotation and untrusted-input recovery validation | `internal/state/checkpoint.go`, `internal/state/recovery.go` |
| Embedded Web UI | Vanilla JS + Chart.js polling dashboard embedded via `go:embed` with live-disk fallback during local development | `web/fs.go`, `web/index.html`, `web/js/app.js`, `web/js/api.js`, `web/js/dashboard.js` |

## Pattern Overview

**Overall:** Single-Owner Event Loop (CSP / Actor-style Scheduler) paired with a Fixed Worker Thread Pool and Monitor-Protected Shared State.

**Key Characteristics:**
- **Single-Owner Scheduling:** Only `Controller.Run` (`internal/controller/controller.go`) mutates the `pendingJobs` queue, dispatches jobs, and transitions URL states based on `CrawlResult` messages. Workers never touch `urlmanager.Manager` or `jobsChan` directly.
- **Deadlock-Free Multiplexing:** `Controller.Run` uses a dynamic `select` where `sendChan` is set to `nil` when paused or when `pendingJobs` is empty, keeping the loop continuously responsive to `resultsChan`, `controlChan`, and `checkpointChan`.
- **Rendezvous Job Dispatch:** `jobsChan` is unbuffered (`make(chan Job)`) so pausing immediately halts dispatch without leaving pre-buffered jobs queued for workers.
- **Persistence Before Completion:** Workers persist downloaded HTML to disk (`savePageToDisk`) *before* returning a successful `CrawlResult` so `urlmanager.Manager` only marks a URL `completed` after durable write.
- **Atomic Checkpoint Rotation:** `CheckpointManager.Save` writes to a temp file in the target directory, calls `tmpFile.Sync()`, rotates `checkpoint.json` to `checkpoint.prev.json`, and atomically renames the temp file into place.

## Layers

**Presentation & Entry Layer:**
- Purpose: Provides CLI execution, HTTP daemon startup, and the browser-based monitoring console.
- Location: `cmd/crawlsync/main.go`, `web/`
- Contains: Flag parsing, signal handling, embedded static assets (`web/fs.go`), vanilla JS polling controller (`web/js/dashboard.js`), API client (`web/js/api.js`), and UI component helpers (`web/js/components.js`).
- Depends on: `internal/server`, `internal/controller`, `internal/state`, `internal/urlmanager` (from `cmd/crawlsync/main.go`), and REST API endpoints `/api/*` (from `web/js/api.js`).
- Used by: End users via CLI or browser.

**HTTP API & Service Layer:**
- Purpose: Exposes REST endpoints for crawl control and observability while isolating HTTP transport concerns from crawler execution.
- Location: `internal/server/`
- Contains: `Server` (`server.go`), `CrawlerService` (`service.go`), HTTP handlers (`handlers.go`, `handlers_url.go`), middleware (`middleware.go`), and request/response DTOs (`models.go`).
- Depends on: `internal/controller`, `internal/state`, `internal/urlmanager`, `web`.
- Used by: `cmd/crawlsync/main.go` (`-serve` mode) and dashboard frontend.

**Orchestration & Worker Layer:**
- Purpose: Coordinates concurrent crawling, job scheduling, pause/resume/stop control, and periodic/manual checkpointing.
- Location: `internal/controller/`
- Contains: `Controller` (`controller.go`) and `WorkerPool` (`worker.go`).
- Depends on: `internal/fetcher`, `internal/parser`, `internal/state`, `internal/urlmanager`.
- Used by: `cmd/crawlsync/main.go` (CLI mode) and `internal/server/service.go` (server mode).

**Domain & Infrastructure Primitives Layer:**
- Purpose: Implements URL canonicalization/deduplication, SSRF-safe HTTP fetching, HTML link extraction, and crash-consistent checkpointing/recovery.
- Location: `internal/urlmanager/`, `internal/fetcher/`, `internal/parser/`, `internal/state/`
- Contains: `Manager` (`internal/urlmanager/manager.go`), `NormalizeURL` (`internal/urlmanager/normalize.go`), `Fetcher` (`internal/fetcher/fetcher.go`), `ExtractLinks` (`internal/parser/links.go`), `CheckpointManager` (`internal/state/checkpoint.go`), and `LoadWithFallback`/`ValidateForRecovery` (`internal/state/recovery.go`).
- Depends on: Go standard library and `golang.org/x/net/html` (`internal/parser/links.go`).
- Used by: `internal/controller`, `internal/server`, and `cmd/crawlsync/main.go`.

## Data Flow

### Primary Request Path (Crawl Execution Loop)

1. Session starts via CLI (`cmd/crawlsync/main.go:186`) or `POST /api/crawl/start` (`internal/server/handlers.go` -> `CrawlerService.StartCrawl` in `internal/server/service.go:144`), spawning `Controller.Run(ctx)` (`internal/controller/controller.go:188`).
2. `Controller.Run` seeds `pendingJobs` either by scheduling `StartURL` via `urlManager.TrySchedule` (`internal/controller/controller.go:225`) or reconstructing from `urlManager.GetPendingItems()` on resume (`internal/controller/controller.go:233`), then launches `WorkerPool.Start` (`internal/controller/controller.go:255`).
3. When not paused and `len(pendingJobs) > 0`, `Controller.Run` sends `pendingJobs[0]` over unbuffered `jobsChan` and marks it `in_progress` in `urlManager` (`internal/controller/controller.go:350-360`).
4. A worker in `WorkerPool.runWorker` (`internal/controller/worker.go:111`) receives the `Job`, sets its status to `DOWNLOADING`, calls `fetcher.Fetch` (`internal/controller/worker.go:168`), writes HTML to `storageDir` via `savePageToDisk` (`internal/controller/worker.go:185`), and extracts links via `parser.ExtractLinks` (`internal/controller/worker.go:193`).
5. The worker sends `CrawlResult` to buffered `resultsChan` (`internal/controller/worker.go:150`).
6. `Controller.Run` receives `CrawlResult` (`internal/controller/controller.go:362`), calls `handleCrawlResult` (`internal/controller/controller.go:531`) to mark the URL `completed` (or `failed`, or leave `in_progress` on interruption), and schedules newly discovered links up to `MaxDepth` and `MaxPages` (`internal/controller/controller.go:622`).
7. When `len(pendingJobs) == 0 && inFlight == 0`, `Controller.Run` closes `jobsChan`, waits for workers (`c.wg.Wait()`), drains remaining results, and saves a `"completion"` checkpoint (`internal/controller/controller.go:376-395`).

### Secondary Flow: Crash Recovery & Resume

1. On `-resume` (CLI) or `resume: true` (`CrawlerService.startSessionInternal` in `internal/server/service.go`), `state.LoadWithFallback` (`internal/state/recovery.go:33`) loads `checkpoint.json` or falls back to `checkpoint.prev.json` if primary is corrupt/invalid (quarantining corrupt files to `checkpoint.corrupt.<timestamp>`).
2. `state.ValidateForRecovery` (`internal/state/recovery.go:89`) validates schema version, config bounds, URL schemes, SSRF constraints (`AllowLocal`), sequence uniqueness, and storage directory containment for `SavedPath`.
3. `urlmanager.Manager.Restore` reloads all URLs, resetting `in_progress` items back to `pending` (and optionally `failed` items when `RetryFailed` is true) so interrupted work is retried without duplicating completed pages.

**State Management:**
- **Server Lifecycle State:** Managed by `CrawlerService` (`internal/server/service.go`) under `sync.RWMutex` (`IDLE`, `RUNNING`, `PAUSED`, `STOPPING`, `STOPPED`, `COMPLETED`).
- **Scheduler & Control State:** Managed by `Controller` (`internal/controller/controller.go`) via `controlChan` multiplexing (`cmdPause`, `cmdResume`, `cmdStop`, `cmdCheckpoint`) and `stateMu sync.RWMutex`.
- **URL State:** Managed by `urlmanager.Manager` (`internal/urlmanager/manager.go`) under `mu sync.RWMutex` with monotonic `Sequence` IDs.
- **Frontend State:** Managed in-memory by `DashboardController.state` (`web/js/dashboard.js`) synchronized via periodic HTTP polling of `/api/crawl/status`, `/api/crawl/stats`, `/api/workers`, and `/api/urls`, with `api.baseURL` and sidebar collapse state persisted in `localStorage`.

## Key Abstractions

**`Controller` (`internal/controller/controller.go`):**
- Purpose: Single-owner scheduler coordinating worker pool, URL manager, and checkpoint manager.
- Pattern: Event-loop actor with channel-based control multiplexing (`controlRequest` with `ackChan`/`checkpointChan`).

**`CrawlerService` (`internal/server/service.go`):**
- Purpose: Application-level monitor bridging HTTP handlers and `Controller` lifecycle.
- Pattern: Monitor pattern; `s.mu` is never held across blocking `Controller` calls (`Stop`, `CreateCheckpoint`, or waiting on `sessionDoneChan`) to prevent lock inversion.

**`urlmanager.Manager` (`internal/urlmanager/manager.go`):**
- Purpose: Canonical URL registry, deduplication gate, and queryable store.
- Pattern: Monitor (`sync.RWMutex`) with atomic test-and-set (`TrySchedule`) and consistent point-in-time `Snapshot()`.

**`CheckpointManager` (`internal/state/checkpoint.go`):**
- Purpose: Crash-consistent JSON state persistence.
- Pattern: Serialized write-ahead temp file + `fsync` + backup rotation (`checkpoint.prev.json`) + atomic `os.Rename`.

## Entry Points

**CLI & Server Binary:**
- Location: `cmd/crawlsync/main.go` (`main()`)
- Triggers: Direct CLI execution (`crawlsync -url ...` or `crawlsync -resume`) or server daemon mode (`crawlsync -serve -port 8080`).
- Responsibilities: Parses flags, resolves checkpoint directories, initializes either a single `Controller.Run` session or `CrawlerService` + `server.Server`, and handles `SIGINT`/`SIGTERM` graceful shutdown.

**HTTP REST API & Dashboard:**
- Location: `internal/server/handlers.go` (`NewHandler`)
- Triggers: HTTP requests to `/api/crawl/*`, `/api/workers`, `/api/urls`, `/api/urls/{id}`, and `GET /`.
- Responsibilities: Routes Go 1.22+ method patterns, enforces security/path-traversal checks, serves embedded or local `web/` assets, and wraps responses in `APIResponse` / `APIErrorResponse` envelopes.

**Browser Dashboard:**
- Location: `web/index.html`, `web/js/app.js` (`DOMContentLoaded`)
- Triggers: Opening the server root URL in a browser.
- Responsibilities: Initializes `DashboardController(api)` (`web/js/dashboard.js`), binds modal/control actions, and polls backend endpoints.

## Architectural Constraints

- **Concurrency & Lock Ordering:** `CrawlerService.mu`, `Controller.stateMu`, `urlmanager.Manager.mu`, `WorkerPool.mu`, and `CheckpointManager.mu` must never be held during blocking network I/O (`Fetcher.Fetch`) or blocking channel/wait operations (`Controller.Stop`, `Controller.CreateCheckpoint`).
- **Single-Owner Mutation:** `pendingJobs` in `Controller.Run` is owned exclusively by the event-loop goroutine; workers communicate only via `jobsChan` and `resultsChan`.
- **SSRF Security Boundary:** `AllowLocal` is strictly operator-controlled (CLI flag `-allow-local` -> `ServiceOptions.AllowLocal`) and intentionally omitted from `StartCrawlRequestDTO` (`internal/server/models.go:31`) so API clients cannot bypass private-IP/loopback dial restrictions.
- **Global State:** Minimal package-level state exists—only compiled regex `invalidFileChars` (`internal/controller/worker.go:231`), static route/validation tables (`postOnlyAPIRoutes` in `internal/server/handlers.go:57`, `validStatuses`/`validSortOptions` in `internal/server/handlers_url.go:13`), sentinel errors (`internal/controller/controller.go:28`, `internal/server/service.go:31`), and the browser global `const api = new CrawlSyncAPI()` (`web/js/api.js:319`).
- **Circular Imports:** None; package dependency graph is strictly acyclic (`cmd` -> `server` -> `controller` -> `{fetcher, parser, state, urlmanager}`; `state` -> `{parser, urlmanager}`).

## Anti-Patterns

### Bypassing `Controller` Event Loop for Checkpoints or State Transitions

**What happens:** Calling `urlManager.Snapshot()` or mutating `pendingJobs` concurrently outside `Controller.Run` while workers are active.
**Why it's wrong:** Produces inconsistent checkpoints where a parent URL is marked `completed` before its discovered child links are scheduled in `URLManager`, or causes data races on `pendingJobs`.
**Do this instead:** Multiplex checkpoint and control commands through `Controller.controlChan` (`Controller.CreateCheckpoint`, `Controller.Pause`, `Controller.Resume` in `internal/controller/controller.go`) so snapshots occur at clean event-loop boundaries.

### Holding Service or Fetcher Locks Across Blocking I/O

**What happens:** Acquiring `CrawlerService.mu` before calling `Controller.Stop()` or `Controller.CreateCheckpoint()`, or holding a lock during `Fetcher.Fetch`.
**Why it's wrong:** Causes lock inversion or starves status/stats readers (`GET /api/crawl/status`, `GET /api/crawl/stats`) during slow network operations or shutdown.
**Do this instead:** Snapshot pointers/state under `s.mu`, release `s.mu`, and then perform blocking calls (`internal/server/service.go`).

## Error Handling

**Strategy:** Explicit Go error returns with `fmt.Errorf("...: %w", err)` wrapping, sentinel errors for lifecycle/service state mapping, and non-fatal degradation for per-page parse/checkpoint warnings.

**Patterns:**
- **Lifecycle Sentinel Mapping:** `internal/server/service.go` defines sentinel errors (`ErrCrawlAlreadyRunning`, `ErrNoActiveCrawl`, `ErrInvalidConfiguration`, etc.) mapped to HTTP `400`/`404`/`409` JSON `APIErrorResponse` envelopes in `internal/server/handlers.go`.
- **Interrupted vs. Failed Jobs:** `Controller.handleCrawlResult` (`internal/controller/controller.go:533`) checks `IsInterruptedError(res.Error)` so context-canceled jobs stay `in_progress` for crash recovery rather than being marked `failed`.
- **Non-Fatal Parse Warnings:** Malformed HTML in `WorkerPool.processJob` (`internal/controller/worker.go:196`) logs a warning without failing an already-saved page.
- **HTTP Panic Recovery:** `panicRecoveryMiddleware` (`internal/server/middleware.go:56`) catches panics in HTTP handlers, logs stack traces, and returns a structured `500 INTERNAL_ERROR` JSON response.

## Cross-Cutting Concerns

**Logging:** Standard library `log.Printf` / `log.Println` with component prefixes (`[Controller]`, `[Checkpoint]`, `[Recovery]`, `[HTTP]`, `[Worker N]`) and `requestLoggingMiddleware` (`internal/server/middleware.go:76`).
**Validation:** URL canonicalization and scheme checks in `internal/urlmanager/normalize.go`, SSRF dial/redirect IP filtering in `internal/fetcher/fetcher.go`, untrusted checkpoint validation in `internal/state/recovery.go`, and query/body DTO validation in `internal/server/handlers.go` and `internal/server/handlers_url.go`.
**Authentication:** None implemented; `internal/server/server.go:131` logs a security notice if bound to a non-loopback host, and `internal/server/middleware.go:93` enforces an explicit `CORSOrigins` whitelist (wildcard `*` disabled).

---

*Architecture analysis: 2026-12-12*
