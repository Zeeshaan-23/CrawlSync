---
last_mapped_commit: c1381ec7216606e1d7e4d5882910512de6795ca4
last_mapped_at: 2026-12-12
---
# Codebase Structure

**Analysis Date:** 2026-12-12

## Directory Layout

```text
CrawlSync/
├── cmd/
│   └── crawlsync/          # Main binary entry point (CLI & -serve HTTP daemon)
├── internal/
│   ├── controller/         # Single-owner scheduler event loop & worker goroutine pool
│   ├── fetcher/            # SSRF-safe HTTP client with timeouts and 5 MB body cap
│   ├── parser/             # HTML tokenizer & same-domain link extractor
│   ├── server/             # HTTP server, REST API handlers, middleware, CrawlerService
│   ├── state/              # Atomic JSON checkpointing & crash recovery validation
│   └── urlmanager/         # Thread-safe URL normalization, deduplication, & query store
├── web/                    # Embedded dashboard SPA (HTML, CSS, vanilla JS, SVG logo)
│   ├── assets/             # Static SVG branding assets
│   ├── css/                # Dashboard stylesheets
│   └── js/                 # API client, dashboard controller, UI components, bootstrap
├── benchmarks/             # Python benchmark runner & generated CSV/PNG performance artifacts
├── testsite/               # Local static HTML site & duplicate-detection fixtures for testing
├── docs/                   # Architecture docs, API contracts, OS concepts, audit reports
├── video_presentation_evidence/ # Presentation run sheets, evidence docs, and UI screenshots
├── data/                   # Runtime output directory (downloaded HTML pages & checkpoints; gitignored)
├── new/                    # Runtime checkpoint output folder (gitignored)
├── scratch/                # Local verification scripts, Chrome profiles, & temp runs (gitignored)
├── .planning/              # GSD planning and codebase analysis artifacts
├── go.mod                  # Go module definition (`module crawlsync`, `go 1.27.3`)
├── go.sum                  # Go dependency checksums
├── test_server.py          # Python local HTTP test server serving `testsite/`
├── PROJECT_CONTEXT.md      # Project background and design context
└── README.md               # Repository overview and usage instructions
```

## Directory Purposes

**`cmd/crawlsync/`:**
- Purpose: Application entrypoint supporting both one-shot CLI crawling/resumption and long-running REST API + dashboard server mode (`-serve`).
- Contains: Go `main` package.
- Key files: `cmd/crawlsync/main.go`.

**`internal/controller/`:**
- Purpose: Core concurrency engine coordinating job scheduling, worker lifecycle, pause/resume/stop control, and checkpoint triggers.
- Contains: Scheduler event loop, worker pool implementation, and deterministic concurrency/recovery tests.
- Key files: `internal/controller/controller.go`, `internal/controller/worker.go`, `internal/controller/controller_test.go`, `internal/controller/pause_deterministic_test.go`, `internal/controller/recovery_test.go`.

**`internal/fetcher/`:**
- Purpose: Network I/O layer executing HTTP GET requests with dial-time SSRF protection, redirect validation, Content-Type enforcement, and memory bounds.
- Contains: `Fetcher` implementation and unit tests.
- Key files: `internal/fetcher/fetcher.go`, `internal/fetcher/fetcher_test.go`.

**`internal/parser/`:**
- Purpose: HTML parsing and hyperlink extraction.
- Contains: `golang.org/x/net/html` tokenizer logic, relative-to-absolute URL resolution, and same-domain filtering.
- Key files: `internal/parser/links.go`, `internal/parser/links_test.go`.

**`internal/server/`:**
- Purpose: HTTP server, REST API routing, middleware pipeline, DTO serialization, and `CrawlerService` lifecycle monitor.
- Contains: Server lifecycle, handlers, URL query endpoints, middleware, models, and HTTP/service tests.
- Key files: `internal/server/server.go`, `internal/server/service.go`, `internal/server/handlers.go`, `internal/server/handlers_url.go`, `internal/server/middleware.go`, `internal/server/models.go`.

**`internal/state/`:**
- Purpose: Crash-consistent checkpoint serialization and untrusted-input recovery validation.
- Contains: Atomic file writer with `.prev.json` backup rotation and fallback recovery loader.
- Key files: `internal/state/checkpoint.go`, `internal/state/recovery.go`, `internal/state/checkpoint_test.go`, `internal/state/recovery_test.go`.

**`internal/urlmanager/`:**
- Purpose: Thread-safe URL registry, canonicalization, deduplication, and paginated/filtered querying.
- Contains: `Manager` monitor, `NormalizeURL`, and unit/query tests.
- Key files: `internal/urlmanager/manager.go`, `internal/urlmanager/normalize.go`, `internal/urlmanager/manager_test.go`, `internal/urlmanager/normalize_test.go`, `internal/urlmanager/query_test.go`.

**`web/`:**
- Purpose: Browser-based monitoring console embedded into the Go binary via `go:embed` (`web/fs.go`) and served live from disk when `./web/index.html` exists.
- Contains: Single-page HTML shell, CSS, vanilla JS modules, and SVG logo.
- Key files: `web/fs.go`, `web/index.html`, `web/css/styles.css`, `web/js/api.js`, `web/js/dashboard.js`, `web/js/components.js`, `web/js/app.js`, `web/assets/logo.svg`.

**`benchmarks/` & `testsite/`:**
- Purpose: Reproducible performance benchmarking and local multi-page/duplicate-link test targets.
- Contains: Benchmark automation script (`benchmarks/run_benchmarks.py`), results (`benchmarks/results/`), static test HTML pages (`testsite/`), and duplicate-test fixtures (`testsite/fixtures/duplicate-test/`).
- Key files: `benchmarks/run_benchmarks.py`, `test_server.py`, `testsite/fixtures/duplicate-test/index.html`.

**`docs/` & `video_presentation_evidence/`:**
- Purpose: Project documentation, API contracts, OS concept writeups, technical audits, and presentation evidence.
- Contains: Markdown documentation and UI screenshots (`docs/screenshots/`, `video_presentation_evidence/screenshots/`).
- Key files: `docs/ARCHITECTURE.md`, `docs/FRONTEND_API_CONTRACT.md`, `docs/TECHNICAL_AUDIT.md`.

## Key File Locations

**Entry Points:**
- `cmd/crawlsync/main.go`: CLI and `-serve` HTTP daemon entry point.
- `web/index.html` & `web/js/app.js`: Frontend dashboard entry point.

**Configuration:**
- `go.mod`: Go module name (`crawlsync`), Go version (`1.27.3`), and external dependency (`golang.org/x/net`).
- `internal/controller/controller.go` (`Config`, `DefaultConfig`): Crawler runtime configuration.
- `internal/server/server.go` (`ServerConfig`): HTTP server timeouts, port/host, CORS, and static asset configuration.

**Core Logic:**
- `internal/controller/controller.go`: Main crawl event loop and state machine.
- `internal/controller/worker.go`: Worker goroutines and HTML disk persistence.
- `internal/urlmanager/manager.go` & `internal/urlmanager/normalize.go`: URL deduplication and normalization.
- `internal/state/checkpoint.go` & `internal/state/recovery.go`: Checkpointing and recovery.
- `internal/server/service.go`: Service-level session coordination.

**Testing:**
- `internal/controller/*_test.go`: Controller, deterministic pause, and recovery tests.
- `internal/server/*_test.go`: Server lifecycle, HTTP handler, pause, recovery, and service tests.
- `internal/state/*_test.go`: Checkpoint atomicity and recovery validation tests.
- `internal/urlmanager/*_test.go`: Normalization, concurrency, and query filtering tests.
- `internal/fetcher/fetcher_test.go` & `internal/parser/links_test.go`: Fetcher SSRF/size/content-type and link parser tests.

## Naming Conventions

**Files:**
- Go source files: lowercase `snake_case.go` (e.g., `handlers_url.go`), with tests co-located as `*_test.go` (e.g., `pause_deterministic_test.go`).
- Frontend JS/CSS/HTML: lowercase `*.js`, `*.css`, `*.html` (e.g., `dashboard.js`, `styles.css`).
- Downloaded HTML pages: `<sanitized_host_path>_<sha256_prefix>.html` in `data/pages/` (generated by `savePageToDisk` in `internal/controller/worker.go`).
- Checkpoint files: `checkpoint.json` (primary), `checkpoint.prev.json` (backup), `checkpoint.corrupt.<unix_nano>` (quarantined).

**Directories:**
- Go packages: short, lowercase single-word names under `internal/` (`controller`, `fetcher`, `parser`, `server`, `state`, `urlmanager`).
- Frontend assets: grouped by asset type (`web/assets/`, `web/css/`, `web/js/`).

## Where to Add New Code

**New Feature (Backend Crawl Capability):**
- Primary code: Add domain logic to the relevant `internal/<package>/` package and wire into `internal/controller/controller.go` or `internal/controller/worker.go`.
- Tests: Co-locate `*_test.go` in the same `internal/<package>/` directory.

**New REST API Endpoint:**
- Route & handler: Register route in `NewHandler` (`internal/server/handlers.go`) and implement handler in `internal/server/handlers.go` or a domain-grouped file like `internal/server/handlers_url.go`.
- DTOs: Add request/response structs to `internal/server/models.go`.
- Service method: Add business/lifecycle coordination to `internal/server/service.go`.
- Tests: Add HTTP tests in `internal/server/handlers_test.go` (or feature-specific `*_test.go`).

**New Dashboard UI Feature:**
- Markup: `web/index.html`
- API client method: `web/js/api.js` (`CrawlSyncAPI`)
- Polling/state sync: `web/js/dashboard.js` (`DashboardController`)
- Reusable DOM rendering/formatters: `web/js/components.js` (`Components`)
- Event bindings/modals: `web/js/app.js`

**Utilities:**
- Package-scoped helpers belong in the package that owns the domain (e.g., URL helpers in `internal/urlmanager/`, HTML/link helpers in `internal/parser/`).

## Special Directories

**`data/`:**
- Purpose: Default runtime output directory for downloaded HTML (`data/pages/`) and checkpoints (`data/checkpoints/`).
- Generated: Yes (created at runtime by `WorkerPool.savePageToDisk` and `CheckpointManager.Save`).
- Committed: No (excluded in `.gitignore`).

**`new/` & `scratch/`:**
- Purpose: Local experimental checkpoints (`new/`) and ad-hoc verification scripts, Chrome user-data profiles, and test artifacts (`scratch/`).
- Generated: Yes.
- Committed: No (excluded in `.gitignore`).

**`benchmarks/results/` & `testsite/fixtures/`:**
- Purpose: Preserved benchmark outputs (CSV/PNG) and test HTML fixtures explicitly un-ignored in `.gitignore`.
- Generated: `benchmarks/results/` generated by `benchmarks/run_benchmarks.py`; `testsite/fixtures/` authored for tests.
- Committed: Yes.

---

*Structure analysis: 2026-12-12*
