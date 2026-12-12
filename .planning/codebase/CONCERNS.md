---
last_mapped_commit: c1381ec7216606e1d7e4d5882910512de6795ca4
last_mapped_at: 2026-12-12
---
# Codebase Concerns

**Analysis Date:** 2026-12-12

## Tech Debt

**Single-Session Global State in HTTP Service:**
- Issue: `CrawlerService` holds a single in-memory session (`activeSessionID`, `activeController`, `activeManager`, `activeConfig`) rather than a multi-session registry or persistent job queue. Starting a new crawl requires the previous session to be stopped or completed.
- Files: `internal/server/service.go` (`CrawlerService` struct lines 105-117, `startSessionInternal` lines 156-176)
- Impact: Only one crawl job can be managed at a time, and restarting the server loses in-memory session history unless explicitly booted with `--resume`. Blocks multi-tenant or distributed job scheduling.
- Fix approach: Extract a `SessionStore` / job repository interface keyed by `sessionID` so multiple crawl sessions can be tracked, queried, and persisted independently.

**Inconsistent API Units for Timeouts and Intervals:**
- Issue: `StartCrawlRequest` mixes integer seconds (`TimeoutSeconds int`) with raw `time.Duration` (`CheckpointInterval time.Duration`, which serializes/deserializes as nanoseconds in JSON) and `CrawlStatusResponseDTO` returns `CumulativeElapsed` in milliseconds.
- Files: `internal/server/service.go` (lines 57-61), `internal/server/handlers.go` (lines 290-296, 325, 343)
- Impact: Callers using JSON over HTTP must pass nanoseconds for `checkpoint_interval` while passing seconds for `timeout_seconds`.
- Fix approach: Standardize all JSON request/response duration fields to explicit `_seconds` or `_ms` integer fields or RFC/Go duration strings.

**Duplicated Atomic File Replacement Logic:**
- Issue: Both `WorkerPool` and `CheckpointManager` implement near-identical temp-file creation, `Sync()`, backup rotation, and `os.Rename` rollback logic independently.
- Files: `internal/controller/worker.go` (`savePageToDisk` and `replaceFileWithBackup` lines 235-344), `internal/state/checkpoint.go` (`Save` and `commitFile` lines 121-187)
- Impact: Bug fixes or platform-specific Windows file-locking improvements must be applied in two places.
- Fix approach: Extract a shared `internal/fsutil` or `internal/state` atomic file writer helper used by both page persistence and checkpointing.

**Frontend Served from Repo Working Directory by Default:**
- Issue: `createStaticHandler` checks `os.Stat("web/index.html")` on disk before falling back to embedded `web.Files()`.
- Files: `internal/server/handlers.go` (lines 77-92)
- Impact: Behavior differs depending on the working directory from which the binary is launched; in production, a stray `web/` directory overrides the compiled-in embedded assets.
- Fix approach: Default to `web.Files()` unless an explicit `-static-dir` development flag is provided.

## Known Bugs

**HTTP 4xx/5xx Responses with HTML Bodies Marked `completed`:**
- Issue: `Fetcher.Fetch` checks `isHTMLContentType(contentType)` and response size, but never checks `resp.StatusCode >= 400`. When a server returns an HTML 404, 403, or 500 error page, `Fetch` returns `Error: nil`. `WorkerPool.processJob` then saves the error page to disk and `Controller.handleCrawlResult` marks the URL as `completed` and extracts links from the error page.
- Files: `internal/fetcher/fetcher.go` (lines 199-228), `internal/controller/worker.go` (lines 168-204), `internal/controller/controller.go` (lines 541-550)
- Impact: Crawl statistics (`completed` vs `failed`) are inaccurate, disk storage is polluted with error pages, and links on error pages (e.g., login redirects or 404 navigation) are scheduled.
- Fix approach: Treat non-2xx HTTP status codes (or `StatusCode >= 400`) as fetch errors in `Fetcher.Fetch` (or differentiate permanent 4xx vs retryable 5xx/429).

**IPv6 Hostname Parsing Error in Recovery SSRF Check:**
- Issue: `isDisallowedHostname` receives `startURL.Hostname()` (which already strips brackets and port, e.g., `::1` or `2001:db8::1`), then checks `if strings.Contains(h, ":")` and calls `net.SplitHostPort(h)`. Because `h` has no port, `SplitHostPort` fails and returns `true` (disallowed) for every IPv6 literal, including valid public IPv6 addresses.
- Files: `internal/state/recovery.go` (lines 122, 188, 237-253)
- Impact: Any crawl or checkpoint containing a public IPv6 literal URL fails recovery validation even when `--allow-local` is false.
- Fix approach: Call `net.ParseIP(strings.Trim(h, "[]"))` before attempting `net.SplitHostPort`, or only call `SplitHostPort` when a port is actually present.

**`MaxDepth == 0` Ambiguity Disables Depth Limiting:**
- Issue: `Controller.scheduleDiscoveredLinks` checks `if c.config.MaxDepth > 0 && nextDepth > c.config.MaxDepth`, and `CrawlerService.startSessionInternal` checks `if req.MaxDepth <= 0 && cp.Config.MaxDepth > 0`. Passing `max_depth: 0` (which `handlers.go` explicitly permits as "non-negative integer") disables depth bounds entirely instead of restricting the crawl to depth 0 (seed URL only).
- Files: `internal/controller/controller.go` (line 624), `internal/server/service.go` (line 262), `internal/server/handlers.go` (lines 282-288)
- Impact: Users configuring `max_depth: 0` expecting a single-page seed crawl get an unbounded-depth crawl (capped only by `MaxPages`).
- Fix approach: Use a pointer `*int` or explicit sentinel (e.g., `-1` for unlimited) so `0` cleanly enforces seed-only depth.

**`AllowLocal` Not Persisted in Checkpoint Config:**
- Issue: `CheckpointConfig` does not store `AllowLocal`. While `main.go` and `CrawlerService` intentionally source `AllowLocal` from operator flags for security, `Controller.doSaveCheckpoint` omits it, and resuming a local crawl without remembering to pass `--allow-local` again fails `ValidateForRecovery`.
- Files: `internal/state/checkpoint.go` (lines 27-35), `internal/controller/controller.go` (lines 563-571), `internal/state/recovery.go` (lines 122-124)
- Impact: Confusing recovery failure when resuming local test crawls if the operator omits `-allow-local` on restart.
- Fix approach: Keep enforcement controlled by the operator flag, but record `allowLocal` in `CheckpointConfig` for diagnostic clarity so recovery can emit an actionable error message ("checkpoint was created with --allow-local").

**HTML `<base href>` Tag Ignored During Link Extraction:**
- Issue: `parser.ExtractLinks` resolves all relative `<a href>` attributes against `baseRawURL` and does not inspect `<base href="...">` elements in `<head>`.
- Files: `internal/parser/links.go` (lines 45-76)
- Impact: Pages using `<base href="...">` produce incorrect resolved URLs (404s or wrong paths).
- Fix approach: Track the first valid `<base href>` tag encountered during tokenization and update `base` for subsequent link resolution.

**`www.` Domain Normalization Mismatch:**
- Issue: `parser.IsSameDomain` strips `www.` when checking same-domain eligibility, but `urlmanager.NormalizeURL` preserves `www.` in the canonical URL.
- Files: `internal/parser/links.go` (lines 101-105), `internal/urlmanager/normalize.go` (lines 45-57)
- Impact: `https://example.com/about` and `https://www.example.com/about` are treated as the same domain by the parser, yet scheduled and downloaded twice as distinct URLs by `URLManager`.
- Fix approach: Decide on canonical host policy (either preserve `www.` in both or strip/canonicalize consistently if configured).

## Security Considerations

**Unvalidated Client-Supplied `StorageDir` and `CheckpointDir` in `StartCrawlRequest`:**
- Risk: `StartCrawlRequest` exposes `StorageDir` and `CheckpointDir` fields, and `CrawlerService.startSessionInternal` uses them directly if non-empty without path traversal or root-directory confinement checks. While `StartCrawlRequestDTO` in `handlers.go` currently does not bind those fields over HTTP, any internal or future caller passing `StartCrawlRequest` with untrusted values can write HTML pages and checkpoints to arbitrary filesystem paths.
- Files: `internal/server/service.go` (lines 59-60, 179-186), `internal/server/models.go`
- Current mitigation: `StartCrawlRequestDTO` omits `storage_dir` and `checkpoint_dir` and `decodeJSONBody` uses `DisallowUnknownFields()`.
- Recommendations: Enforce `StorageDir` and `CheckpointDir` confinement inside a configured base data directory in `CrawlerService` (or remove those fields from `StartCrawlRequest` entirely so only `ServiceOptions` controls filesystem paths).

**SSRF Redirect Check Bypass via Hostname and HTTP Proxy:**
- Risk: `Fetcher`'s `CheckRedirect` only checks `host == "localhost"` and `net.ParseIP(host)`, which does not catch hostnames that resolve to private/loopback IPs (e.g., `nip.io` or internal DNS names). While `DialContext` performs DNS resolution and blocks private IPs at socket dial time, `http.Transport` has `Proxy: http.ProxyFromEnvironment` enabled; if an HTTP/HTTPS proxy is configured in the environment, `DialContext` dials the proxy rather than the target IP, bypassing the SSRF IP check completely.
- Files: `internal/fetcher/fetcher.go` (lines 75-129)
- Current mitigation: `DialContext` resolves DNS and validates IPs when no proxy is used and `AllowLocal` is false.
- Recommendations: Disable `Proxy` (set `Proxy: nil`) on `http.Transport` when `AllowLocal` is false, and resolve/validate redirect target hostnames in `CheckRedirect` before following redirects.

**No Authentication or CSRF Protection on Mutating HTTP Endpoints:**
- Risk: `POST /api/crawl/start`, `/pause`, `/resume`, `/stop`, and `/checkpoint` have no authentication, API key, or CSRF token checks. If bound beyond loopback (`-host 0.0.0.0`), any network client (or malicious webpage via cross-origin form/fetch if CORS/network allows) can start, stop, or hijack crawls.
- Files: `internal/server/server.go` (lines 130-135), `internal/server/handlers.go` (lines 39-48), `internal/server/middleware.go` (lines 93-111)
- Current mitigation: Server defaults to `127.0.0.1`, logs a security warning when bound to non-loopback hosts, and restricts CORS to an explicit origin whitelist (disabled by default).
- Recommendations: Add optional bearer-token / API-key authentication middleware before exposing the server beyond localhost or moving to distributed worker/coordinator communication.

## Performance Bottlenecks

**O(N) Full-Map Scans in `URLManager.GetStats()` Inside Link Scheduling Loop:**
- Problem: `URLManager.GetStats()` acquires `RLock` and iterates over every entry in `m.urls` (`O(N)`). `Controller.scheduleDiscoveredLinks` calls `c.urlManager.GetStats()` on *every single link* extracted from a page (`O(L * N)` per page).
- Files: `internal/urlmanager/manager.go` (lines 199-219), `internal/controller/controller.go` (lines 628-635)
- Cause: `URLManager` does not maintain incremental status counters (`pendingCount`, `inProgressCount`, `completedCount`, `failedCount`) under `mu`.
- Improvement path: Maintain O(1) incremental counters in `URLManager` updated during `TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, and `Restore`.

**Synchronous Checkpointing Blocks the Controller Event Loop:**
- Problem: `Controller.doSaveCheckpoint` executes `urlManager.Snapshot()` (copying and sorting all `URLItem`s), `json.MarshalIndent` (pretty-printing the entire URL table), `tmpFile.Sync()` (`fsync`), and `os.Rename` synchronously inside `Controller.Run()`'s main `select` loop.
- Files: `internal/controller/controller.go` (lines 343-348, 368-373, 560-584), `internal/state/checkpoint.go` (lines 85-160)
- Cause: Periodic and manual checkpoints are executed inline on the event-loop goroutine.
- Improvement path: Take the in-memory `Snapshot()` at the clean event-loop boundary, then hand off JSON serialization and disk `fsync`/rename to a background checkpoint writer goroutine (with `CheckpointManager.mu` serializing writes and `WaitGroup` draining on shutdown).

**O(N) Linear Scan in `URLManager.GetBySequence` and O(N log N) Copy-and-Sort in `GetFilteredURLs`:**
- Problem: `GetBySequence` scans the entire `m.urls` map linearly. `GetFilteredURLs` copies every matching `URLItem` and sorts the entire slice on every `/api/urls` poll (every 1s while running).
- Files: `internal/urlmanager/manager.go` (lines 426-441, 470-546)
- Cause: `URLManager` only stores `urls map[string]*URLItem` without an ordered slice or sequence index.
- Improvement path: Maintain an append-only slice `ordered []*URLItem` indexed by `sequence - 1` for O(1) `GetBySequence` and O(limit) `seq_asc`/`seq_desc` pagination.

**Uncompacted `pendingJobs` Slice Backing Array:**
- Problem: `Controller.Run` pops jobs using `pendingJobs = pendingJobs[1:]`.
- Files: `internal/controller/controller.go` (line 352)
- Cause: Reslicing a Go slice from the front without resetting or using a ring buffer retains references to popped `Job` strings in the underlying backing array until `append` triggers reallocation.
- Improvement path: Use a ring buffer or periodically copy remaining elements to a fresh slice when `cap(pendingJobs) > 2*len(pendingJobs)`.

**Per-URL Synchronous DNS Lookups During Checkpoint Recovery:**
- Problem: `ValidateForRecovery` calls `isDisallowedHostname(itemParsed.Hostname())` for every URL in the checkpoint, which invokes `net.LookupIP` synchronously per URL.
- Files: `internal/state/recovery.go` (lines 188, 255-265)
- Cause: No DNS result cache is used during the validation loop, so a checkpoint with 10,000 same-domain URLs performs 10,000 sequential DNS queries.
- Improvement path: Cache resolved hostnames within `ValidateForRecovery` (a local `map[string]bool` per recovery call).

## Fragile Areas

**Windows File Locking During Atomic Rename & Backup Rotation:**
- Files: `internal/state/checkpoint.go` (`commitFile` lines 163-187), `internal/controller/worker.go` (`replaceFileWithBackup` lines 309-344)
- Why fragile: On Windows, `os.Rename` fails if another process (e.g., antivirus, file indexer, or concurrent reader) has an open handle on `checkpoint.json` or `checkpoint.prev.json`, and `commitFile` removes `backupPath` before renaming `targetPath` to `backupPath`, creating a brief window where `backupPath` does not exist on disk.
- Safe modification: Keep tests running on Windows (`TestCheckpoint_WindowsRotation`) and avoid holding open handles on checkpoint/page files; consider retry-with-backoff on `os.Rename` `ERROR_ACCESS_DENIED` on Windows.
- Test coverage: Covered by `internal/state/checkpoint_test.go`, but concurrent external-reader contention is not simulated.

**`Controller.Run` Shutdown & `controlChan` Coordination:**
- Files: `internal/controller/controller.go` (lines 290-312, 419-436, 458-475, 601-618)
- Why fragile: `Pause()`, `Resume()`, and `CreateCheckpoint()` synchronize via `controlChan` and `doneChan`. Because `doneChan` is closed in `defer` after `saveCheckpoint("shutdown")`, a caller blocking on `controlChan` during shutdown waits until the shutdown checkpoint finishes writing. Adding new control commands or changing `ctx.Done()` ordering risks deadlocking callers if `doneChan` is not closed on all exit paths.
- Safe modification: Always keep `defer c.closeDone()` at the top of `Run()` and ensure every `controlChan` send selects on `<-c.doneChan`.
- Test coverage: Well-tested in `internal/controller/pause_deterministic_test.go` and `internal/server/pause_http_test.go`.

## Scaling Limits

**Single-Node In-Memory URL Frontier & Dedup Map:**
- Current capacity: Suitable for hundreds to low tens of thousands of URLs in RAM (`m.urls map[string]*URLItem`).
- Limit: Memory usage grows linearly with every discovered URL and full metadata struct; checkpointing serializes the entire map as indented JSON on every interval.
- Scaling path: Before or during transition to distributed crawling, move URL frontier and deduplication state out of in-memory maps into an external/persistent store (e.g., SQLite/BoltDB for single-node scale, or Redis/PostgreSQL/consistent-hashed partitions for multi-node).

**Bounded Worker Pool Hard-Capped at 20:**
- Current capacity: `WorkerCount` is clamped to `1..20` across `controller.go`, `worker.go`, `service.go`, `handlers.go`, and `recovery.go`.
- Limit: Single-process concurrency cannot scale beyond 20 workers without modifying validation across 5 files, and has no per-host politeness/rate-limiting to avoid overwhelming target servers at higher concurrency.
- Scaling path: Centralize worker bounds in a single config constant, add per-domain rate limiting, and decouple worker execution from the single-node `Controller` via a task queue for distributed workers.

**HTML Storage in Flat Directory:**
- Current capacity: All downloaded HTML pages are written into a single flat directory (`data/pages/`).
- Limit: Filesystem directory enumeration and lookup degrade on NTFS/ext4 once a flat directory accumulates tens of thousands of files.
- Scaling path: Shard saved pages into subdirectories by hash prefix (e.g., `data/pages/ab/cd/...`) or object storage.

## Dependencies at Risk

**Single External Dependency (`golang.org/x/net`):**
- Risk: `go.mod` specifies `go 1.27.3` (a very recent/bleeding-edge Go toolchain version) and `golang.org/x/net v0.62.0` (for `html.NewTokenizer`).
- Impact: Environments with older Go toolchains (e.g., Go 1.22–1.25) cannot build `go.mod` without lowering the `go` directive.
- Migration plan: Keep `golang.org/x/net` updated for security advisories; verify minimum required Go version (Go 1.22+ `net/http` routing is used in `internal/server/handlers.go`) and set `go 1.22` in `go.mod` if broader toolchain compatibility is needed.

## Missing Critical Features

These items are needed to complete the current single-node implementation properly (as specified in `PROJECT_CONTEXT.md` Section 6 and Section 8) before moving to distributed crawling:

**`robots.txt` Compliance (`internal/fetcher/robots.go`):**
- Problem: `PROJECT_CONTEXT.md` Section 6 mandates *"Respect `robots.txt`"* and Section 8 lists `internal/fetcher/robots.go`, but no `robots.txt` fetcher, parser, or `Disallow` / `Crawl-delay` enforcement exists in the codebase.
- Blocks: Polite/compliant crawling of real-world websites on single-node and distributed crawlers.

**Per-Domain Rate Limiting & Retry with Backoff:**
- Problem: `PROJECT_CONTEXT.md` Section 6 specifies *"modest request rate"*, but workers fetch URLs at full speed with zero per-host delay and zero retry logic for transient `429`/`503`/network timeout errors.
- Blocks: Reliable single-node crawling of rate-limited sites and safe scaling of worker counts without getting IP-banned.

**HTTP Status Code Classification (4xx/5xx Handling):**
- Problem: Non-2xx responses returning HTML are currently treated as `completed` rather than `failed` or retried (see Known Bugs).
- Blocks: Accurate crawl completion accounting and clean HTML dataset output.

**Explicit Crawl Scope & Content-Encoding / Redirect Handling:**
- Problem: `SameDomainOnly` only compares exact hostnames minus `www.` (no configurable subdomain inclusion), and `Parser` ignores `<base href>`.
- Blocks: Predictable single-node crawl boundaries before introducing distributed URL partitioning.

## Test Coverage Gaps

**`cmd/crawlsync` CLI Entrypoint Has Zero Tests:**
- What's not tested: Flag parsing, `resolveCheckpointDir` priority order, CLI `--resume` config merging, and `runServerMode` signal/shutdown wiring.
- Files: `cmd/crawlsync/main.go`
- Risk: Regressions in CLI flag precedence or `--resume` directory auto-discovery go undetected by `go test ./...`.
- Priority: Medium

**HTTP Error Status Pages (404/500 HTML) Not Tested in `fetcher_test.go` / `controller_test.go`:**
- What's not tested: Behavior when a server returns HTTP 404 or 500 with `Content-Type: text/html`.
- Files: `internal/fetcher/fetcher_test.go`, `internal/controller/controller_test.go`
- Risk: Known bug where error pages are marked `completed` remains unflagged by the test suite.
- Priority: High

**SSRF Redirect & Proxy Bypass Edge Cases:**
- What's not tested: Redirects to hostnames resolving to `127.0.0.1` / private IPs (e.g., DNS rebinding or nip.io-style domains) and behavior when `HTTP_PROXY` is set.
- Files: `internal/fetcher/fetcher_test.go`
- Risk: SSRF bypasses could go unnoticed in future transport changes.
- Priority: High

**Frontend Dashboard Has No Automated Tests in `go test`:**
- What's not tested: `web/js/api.js`, `web/js/app.js`, `web/js/components.js`, and `web/js/dashboard.js` have no unit tests or CI-integrated browser tests (only ad-hoc scripts under `scratch/`).
- Files: `web/js/`
- Risk: UI regressions or API contract drift between Go DTOs (`internal/server/models.go`) and JS (`web/js/dashboard.js`) are not caught automatically.
- Priority: Low

---

*Concerns audit: 2026-12-12*
