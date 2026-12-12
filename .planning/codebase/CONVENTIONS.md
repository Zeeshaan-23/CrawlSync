---
last_mapped_commit: c1381ec7216606e1d7e4d5882910512de6795ca4
last_mapped_at: 2026-12-12
---
# Coding Conventions

**Analysis Date:** 2026-12-12

## Naming Patterns

**Files:**
- Go source files: `lowercase.go` or `snake_case.go` (e.g., `internal/controller/controller.go`, `internal/server/handlers_url.go`, `internal/urlmanager/normalize.go`).
- Go test files: `<subject>_test.go` co-located in the same package (e.g., `internal/controller/pause_deterministic_test.go`, `internal/server/recovery_server_test.go`).
- Frontend JavaScript files: `lowercase.js` under `web/js/` (`web/js/api.js`, `web/js/app.js`, `web/js/components.js`, `web/js/dashboard.js`).
- Python scripts: `snake_case.py` (`test_server.py`, `benchmarks/run_benchmarks.py`).

**Functions:**
- Go exported functions/methods: `PascalCase` (`NewController`, `TrySchedule`, `ExtractLinks`, `LoadWithFallback`).
- Go unexported functions/methods: `camelCase` (`createStaticHandler`, `mapServiceError`, `isDisallowedIP`, `applyMiddleware`).
- Go constructors: `New<Type>(...)` or `New(...)` when package name matches (`urlmanager.NewManager()`, `controller.NewController(...)`, `fetcher.New(...)`, `state.NewCheckpointManager(...)`, `server.NewHandler(...)`).
- JavaScript functions/methods: `camelCase` (`setBaseURL`, `onConnectionChange`, `escapeHTML`, `formatDuration`). Private helper methods on classes are prefixed with `_` (`_request`, `_notifyConnection`, `_cacheDOMElements`, `_initChart`).
- Python functions: `snake_case` (`parse_go_duration`, `build_crawler`, `wait_for_server`).

**Variables:**
- Go variables: `camelCase` (`normURL`, `checkpointDir`, `storageDirFlag`, `explicitFlags`). Short receiver names (`m` for `*Manager`, `cm` for `*CheckpointManager`, `h` for `*apiHandler`, `f` for `*Fetcher`, `c` for `*Controller`).
- Go constants: `PascalCase` for exported constants (`DefaultUserAgent`, `SchemaVersion`, `StateRunning`, `StatusPending`) and `camelCase` for unexported constants (`cmdPause`, `cmdResume`).
- Go sentinel errors: `Err<Condition>` (`ErrAlreadyStarted`, `ErrAlreadyStopped`, `ErrCrawlAlreadyRunning`, `ErrNoActiveCrawl`).
- JavaScript constants: `UPPER_SNAKE_CASE` for local storage keys (`STORAGE_KEY_SIDEBAR_COLLAPSED`), `camelCase` for DOM references and state objects (`btnToggleSidebar`, `appContainer`).
- Python module-level constants: `UPPER_SNAKE_CASE` (`ROOT_DIR`, `SERVER_PORT`, `MAX_PAGES`).

**Types:**
- Go structs/types: `PascalCase` for exported (`ControllerState`, `URLItem`, `CheckpointConfig`, `APIResponse`), `camelCase` for unexported (`apiHandler`, `controlRequest`, `responseWriterInterceptor`).
- Go API DTOs: suffixed with `DTO` (`StartCrawlRequestDTO`, `CrawlStatusResponseDTO`, `CrawlStatsResponseDTO`, `WorkerInfoResponseDTO`) in `internal/server/models.go`.
- Go string-backed enums: typed `string` with grouped `const` values (`type URLStatus string`, `type ControllerState string`, `type LifecycleState string`).
- JavaScript classes: `PascalCase` (`CrawlSyncAPI`, `DashboardController`). Component namespace object uses `PascalCase` (`Components` in `web/js/components.js`).

## Code Style

**Formatting:**
- Go: Standard `gofmt` formatting (tabs for indentation, aligned struct tags and fields). No `.golangci.yml` or custom linter config is present in the repository.
- JavaScript: 2-space indentation, single quotes for strings, semicolons at statement ends, trailing-comma-free object literals in `web/js/`. No ESLint or Prettier config is present.
- Python: 4-space indentation, PEP 8 style with type hints on newer helpers (e.g., `def parse_go_duration(dur_str: str) -> float:` in `benchmarks/run_benchmarks.py`).

**Linting:**
- No automated linter configuration (`.eslintrc*`, `.golangci.yml`, `biome.json`) is present; standard `go vet` / `gofmt` conventions are followed manually.

## Import Organization

**Order:**
1. Go standard library packages (alphabetical), blank line, then internal module packages (`crawlsync/internal/...`, `crawlsync/web`) or external packages (`golang.org/x/net/html`), as seen in `cmd/crawlsync/main.go`, `internal/controller/controller.go`, and `internal/parser/links.go`.
2. Python: standard library imports first (`os`, `sys`, `time`, `json`, ...), followed by third-party imports (`numpy`, `matplotlib`) in `benchmarks/run_benchmarks.py`.
3. Frontend JS: vanilla browser scripts loaded in dependency order via `<script>` tags in `web/index.html` (`api.js`, `components.js`, `dashboard.js`, `app.js`) without ES module imports or a bundler.

**Path Aliases:**
- None. Go uses full module-qualified import paths (`crawlsync/internal/...`, `crawlsync/web`) defined in `go.mod`.

## Error Handling

**Patterns:**
- **Go error wrapping:** Errors are wrapped with context using `fmt.Errorf("...: %w", err)` (e.g., `internal/urlmanager/manager.go`, `internal/state/checkpoint.go`, `internal/fetcher/fetcher.go`, `internal/parser/links.go`).
- **Sentinel errors with `errors.Is`:** Lifecycle and service errors are defined as package-level `var Err... = errors.New(...)` (`internal/controller/controller.go`, `internal/server/service.go`) and translated to HTTP status codes in `apiHandler.mapServiceError` (`internal/server/handlers.go`) using `errors.Is`.
- **HTTP API error envelopes:** All `/api/*` errors return `APIErrorResponse` (`{"success": false, "error": {"code": "SCREAMING_SNAKE_CASE", "message": "..."}}`) via `writeError` (`internal/server/handlers.go`). Success responses use `APIResponse` (`{"success": true, "data": ...}`).
- **Panic recovery:** HTTP server wraps all routes in `panicRecoveryMiddleware` (`internal/server/middleware.go`), logging stack traces via `debug.Stack()` and returning HTTP 500 `INTERNAL_ERROR`.
- **JavaScript:** `CrawlSyncAPI._request` (`web/js/api.js`) uses `AbortController` timeouts, catches network/abort errors, updates connection state listeners, and throws structured errors; `localStorage` access in `web/js/app.js` is wrapped in `try/catch` blocks to ignore storage quota/privacy mode failures.

## Logging

**Framework:** Standard library `log` package in Go (`log.Printf`), `fmt.Printf`/`fmt.Println` for CLI banners and recovery output in `cmd/crawlsync/main.go`, and `console.error` in `web/js/api.js`.

**Patterns:**
- Go log messages use bracketed component prefixes: `[HTTP]`, `[HTTP PANIC]` (`internal/server/middleware.go`), `[Recovery]`, `[Recovery ERROR]` (`cmd/crawlsync/main.go`), `[BUILD]`, `[ERROR]` (`benchmarks/run_benchmarks.py`), `[API]` (`web/js/api.js`).
- Request logging in `requestLoggingMiddleware` (`internal/server/middleware.go`) records `method`, `path`, `statusCode`, and `duration`.

## Comments

**When to Comment:**
- Architectural and OS-concept rationale is documented directly in doc comments using `OS CONCEPT - ...:` blocks (e.g., `OS CONCEPT - SINGLE OWNER SCHEDULER & DEADLOCK AVOIDANCE:` in `internal/controller/controller.go`, `OS CONCEPT - ATOMIC FILE OPERATIONS & CRASH CONSISTENCY:` in `internal/state/checkpoint.go`, `OS CONCEPT - ATOMIC TEST-AND-SET / CRITICAL SECTION:` in `internal/urlmanager/manager.go`).
- Critical sections and invariants are marked inline (`// CRITICAL SECTION START`, `// SERIALIZE WRITES`, `// Rule 1: ...`).

**JSDoc/TSDoc:**
- Go uses standard GoDoc comments (`// FunctionName ...`) on exported types, functions, constants, and methods.
- Frontend JS uses JSDoc blocks (`/** ... @param ... @returns ... @private */`) consistently across `web/js/api.js`, `web/js/components.js`, and `web/js/dashboard.js`.

## Function Design

**Size:** Focused single-responsibility functions in `internal/parser/links.go`, `internal/server/middleware.go`, and `web/js/components.js`; longer orchestration loops (`Controller.Run` in `internal/controller/controller.go`, `apiHandler` in `internal/server/handlers.go`) use `switch`/`select` state machines and helper methods.

**Parameters:**
- Configuration structs (`Config`, `HandlerConfig`, `ServiceOptions`, `ParseOptions`, `RestoreOptions`) are passed by value rather than long positional parameter lists.
- Optional overrides in Go use pointer fields in DTOs (`*int`, `*bool` in `StartCrawlRequestDTO` in `internal/server/models.go`) or variadic optional arguments (`elapsed ...time.Duration` in `CheckpointManager.Save` in `internal/state/checkpoint.go`).
- Context propagation: `context.Context` is passed as the first parameter to blocking/I/O methods (`Controller.Run(ctx)`, `Fetcher.Fetch(ctx, url)`).

**Return Values:**
- Go functions return `(result, error)` or `(bool, string, error)` (`TrySchedule`).
- Non-blocking control/status methods return value snapshots (`Snapshot()`, `GetStatus()`, `GetStats()`) to avoid exposing internal mutable pointers.

## Module Design

**Exports:**
- Each `internal/*` package exposes a clear, minimal surface: `controller` (`Controller`, `Config`, `NewController`), `urlmanager` (`Manager`, `URLItem`, `Snapshot`, `Stats`, `NormalizeURL`), `fetcher` (`Fetcher`, `Config`, `FetchResult`, `New`), `parser` (`ExtractLinks`, `ParseOptions`, `IsSameDomain`), `state` (`CheckpointManager`, `Checkpoint`, `Load`, `LoadWithFallback`), `server` (`NewServer`, `NewHandler`, `NewCrawlerService`, `HandlerConfig`, `ServiceOptions`).
- `web/fs.go` embeds static dashboard assets using `//go:embed` and exposes `web.Files() fs.FS`.

**Barrel Files:**
- Not used in Go or JS.

---

*Convention analysis: 2026-12-12*
