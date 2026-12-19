---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
verified: 2026-12-17T05:09:00Z
status: passed
score: 12/12 must-haves verified
covered_files:
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-01-PLAN.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-01-SUMMARY.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-02-PLAN.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-02-SUMMARY.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-03-PLAN.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-03-SUMMARY.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-04-PLAN.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-04-SUMMARY.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-05-PLAN.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-05-SUMMARY.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-06-PLAN.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-06-SUMMARY.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-07-PLAN.md"
  - ".planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-07-SUMMARY.md"
  - "cmd/crawlsync/main.go"
  - "go.mod"
  - "go.sum"
  - "internal/controller/backoff.go"
  - "internal/controller/backoff_test.go"
  - "internal/controller/controller.go"
  - "internal/controller/controller_test.go"
  - "internal/controller/frontier.go"
  - "internal/controller/frontier_test.go"
  - "internal/controller/pause_deterministic_test.go"
  - "internal/controller/recovery_test.go"
  - "internal/controller/worker.go"
  - "internal/fetcher/fetcher.go"
  - "internal/fetcher/fetcher_test.go"
  - "internal/server/handlers.go"
  - "internal/server/handlers_test.go"
  - "internal/server/handlers_url.go"
  - "internal/server/models.go"
  - "internal/server/pause_http_test.go"
  - "internal/server/service.go"
  - "internal/server/service_test.go"
  - "internal/state/checkpoint.go"
  - "internal/state/recovery.go"
  - "internal/state/recovery_test.go"
  - "internal/urlmanager/manager.go"
  - "internal/urlmanager/manager_test.go"
  - "scripts/run_e2e_mock.py"
  - "testsite/server.py"
  - "web/css/styles.css"
  - "web/index.html"
  - "web/js/api.js"
  - "web/js/app.js"
  - "web/js/components.js"
  - "web/js/dashboard.js"
covered_digest: "v4:sha256:b3ec8b8dd5e0cc746ec9937772bc1d8226fce9294a820a11e886d8192cb27bc7"
behavior_unverified: 0
overrides_applied: 0
human_verification:
  - test: "Open the embedded dashboard (`go run ./cmd/crawlsync -serve -allow-local`) in a desktop and narrow viewport, inspect the 6-card `.stats-grid` (Discovered, Completed, Pending, Retrying, Failed, In flight), and verify responsive 6-col / 3x2 / 2x3 alignment and the 5-slice Chart.js doughnut legend."
    expected: "All 6 KPI cards and the 5-slice doughnut chart align cleanly inside the matte graphite layout with no overlapping labels or broken grids."
    why_human: "Visual layout, CSS responsiveness, and Chart.js canvas rendering cannot be verified by `node --check` or Go HTTP asset-serving tests."
  - test: "Open the Start Crawl modal, enter `0` for Domain delay and `0` for Max retries, submit against a local test endpoint (e.g. `testsite/server.py`), then start a second crawl against `/flaky-503` or `/rate-limited-429` with default `500 ms` / `3` retries and filter URL Explorer by `Retrying`."
    expected: "Submitting `0` sends `domain_delay_ms: 0` and `max_retries: 0` (Session configuration shows `Unthrottled (0 ms)` and `0`); active retries display the `Retrying` badge, `#stat-retrying-count`, and escaped `.url-retry-meta` (`attempt N • next retry HH:MM:SS`) cleanly."
    why_human: "Live browser DOM interaction, form payload assembly, and real-time polling UI updates have no headless browser E2E harness."
---

# Phase 03: Per-Domain Rate Limiting & Retry/Backoff Scheduler Verification Report

**Phase Goal:** Concurrent workers pace requests per domain without blocking unrelated hosts or `Pause()`/`Stop()` controls, and transient failures retry reliably across runs and checkpoints.
**Verified:** 2026-12-17T05:09:00Z
**Status:** human_needed
**Re-verification:** No — initial verification

## Goal Achievement

### Observable Truths

| #   | Truth | Status | Evidence |
| --- | ----- | ------ | -------- |
| 1   | **ROADMAP SC-1 (`SCHED-01`):** `Controller.Run` dispatches only ready hosts from a single-owner `HostFrontier` (per-host FIFO queues, round-robin host selection, cooldown/retry min-heaps, and `politenessTimer`) so slow or cooling-down domains never block unrelated domains or `Pause()`/`Stop()` responsiveness. | ✓ VERIFIED | `internal/controller/frontier.go` (`HostFrontier`, `PeekReady`, `ConfirmDispatched`, `SetHostCooldown`, `ShiftBackoffs`), `internal/controller/controller.go` (`Controller.Run` `politenessTimer` select loop, `frontier.Len() == 0 && inFlight == 0`); verified by `frontier_test.go` (7 tests), `TestController_NonBlockingMultiDomain`, `TestController_RetryBackoffAndPauseFreeze/PauseFreezesRemainingBackoff`, and `check_server_pause_resume`. |
| 2   | **ROADMAP SC-2 (`SCHED-02`):** Per-domain token-bucket rate limiting (`golang.org/x/time/rate`) ensures `1–20` concurrent workers never exceed a host's configured (`500ms` default, `0` unthrottled, burst `min(workers, 3)` clamped `[1,3]`) or `Crawl-delay`-derived (`max(userDelay, crawlDelay)` when `RespectRobots` true) request rate. | ✓ VERIFIED | `go.mod` (`golang.org/x/time v0.16.0`), `internal/controller/frontier.go` (`NewHostFrontier`, `ObserveCrawlDelay`, `durationToOneToken`, `AllowN` strictly in `ConfirmDispatched`), `internal/controller/controller.go` (`EffectiveDomainDelay`); verified by `TestHostFrontier_RateLimitingAndCrawlDelay`, `TestController_RatePacingAndCrawlDelay`, and `scripts/run_e2e_mock.py#check_domain_rate_pacing` (`0.63s >= 0.50s` at `300ms`). |
| 3   | **ROADMAP SC-3 (`SCHED-03`):** Transient errors (`429`, `500–599`, network timeouts/EOFs) are rescheduled with `Retry-After` honoring and capped full-jitter exponential backoff (`base=1s`, `max=60s`; `Retry-After > 60s` fails immediately), with `RetryCount` and `NextRetryAt` persisted across checkpoint and recovery. | ✓ VERIFIED | `internal/fetcher/fetcher.go` (`parseRetryAfter`, `classifyTransportError`), `internal/controller/backoff.go` (`BackoffPolicy.FullJitter`, `ExceedsMax`), `internal/controller/controller.go` (`handleCrawlResult`, `doSaveCheckpoint`), `internal/urlmanager/manager.go` (`StatusRetrying`), `internal/state/recovery.go`; verified by `fetcher_test.go`, `backoff_test.go`, `TestController_RetryBackoffAndPauseFreeze`, `recovery_test.go`, and `check_retry_backoff_and_429`. |
| 4   | **Plan 03-01 (`SCHED-02`, `SCHED-03`):** `Fetcher.Fetch` parses `Retry-After` (delta-seconds with `int64` overflow clamping and RFC 9110 HTTP-date) with `HasRetryAfter`, formats per-request `http.Client.Timeout` via `%v` (not `%w`) so `IsInterruptedError` stays false, and keeps `errSSRFBlocked`, `errCrossDomainRedirect`, `errTooManyRedirects`, invalid URLs/hosts, non-429 4xx, and parent `ctx.Err()` non-retryable. | ✓ VERIFIED | `internal/fetcher/fetcher.go:44-53,244-286,327-373`; `go mod verify` passed; `TestParseRetryAfter`, `TestFetcher_RetryAfterHeaders`, and `TestFetcher_TransientNetworkAndTimeoutClassification` passed under `-race`. |
| 5   | **Plan 03-02 (`SCHED-02`, `SCHED-03`):** `URLManager` adds `StatusRetrying`, `RetryCount`, deep-copied `NextRetryAt` (`cloneURLItem`), `Stats.Retrying`, `ShiftRetryingNextRetryAt`, completion error/timer cleanup, `Restore` preservation of `StatusRetrying`, and `RetryFailed` `RetryCount=0` reset; `internal/state` persists `DomainDelayMs`/`MaxRetries` pointers under `SchemaVersion = 1` and validates `StatusRetrying` & numeric bounds. | ✓ VERIFIED | `internal/urlmanager/manager.go:18-71,169-228,380-507`, `internal/state/checkpoint.go:27-38`, `internal/state/recovery.go:110-160`; verified by `TestURLManager_RetryingLifecycleAndIsolation` and `TestRecovery_RateLimitAndRetryCheckpointCompat` under `-race`. |
| 6   | **Plan 03-03 (`SCHED-01`..`03`):** `BackoffPolicy`, `WorkerPool` non-blocking retry metadata forwarding, and `HostFrontier` normalized scheme-agnostic `u.Host` keys (stripping `:80`/`:443`, preserving custom ports), round-robin + per-host FIFO/retry heaps, non-consuming `PeekReady`, `ConfirmDispatched(hostKey, fromRetry, now)`, cooldowns, `ShiftBackoffs`, and `4096` idle non-cooling eviction operate deterministically. | ✓ VERIFIED | `internal/controller/backoff.go`, `internal/controller/worker.go:41-62,179-219`, `internal/controller/frontier.go`; verified by `backoff_test.go` (3 tests) and `frontier_test.go` (7 tests) under `-race`. |
| 7   | **Plan 03-04 (`SCHED-01`..`03`):** `Controller.Run` loads both `GetPendingItems()` and `GetRetryingItems()` on `-resume`, `Pause()`/`Resume()`/checkpoint/drain idempotently freeze and shift active timers without double-shifting newly drained results, `429`/valid `Retry-After` sets host-wide cooldown (even when `maxRetries` exhausted) while `5xx`/timeouts use per-URL retry only. | ✓ VERIFIED | `internal/controller/controller.go:83-103,268-304,335-518,621-697,706-736`; verified by `TestController_ConfigEffectiveDefaults`, `TestController_HandleCrawlResult_DrainPolicy`, `TestController_RatePacingAndCrawlDelay`, `TestController_NonBlockingMultiDomain`, `TestController_RetryBackoffAndPauseFreeze`, `pause_deterministic_test.go`, and `controller/recovery_test.go` under `-race`. |
| 8   | **Plan 03-05 (`SCHED-02`, `SCHED-03`):** REST DTOs and `CrawlerService` expose `domain_delay_ms`, `max_retries`, `retrying`, `retry_count`, `next_retry_at`, and `GET /api/urls?status=retrying`, preserve explicit `0` in JSON responses, enforce `request > checkpoint > ServiceOptions > 500ms/3` precedence and overflow/negative bounds, and keep `allow_local` strictly excluded from client payloads. | ✓ VERIFIED | `internal/server/models.go:31-126`, `internal/server/service.go:43-163,235-425,581-709`, `internal/server/handlers.go:299-397`, `internal/server/handlers_url.go:14-70,137-154`; verified by `TestService_ResumePreservesDomainDelayAndMaxRetries`, `TestHandlers_InvalidNumericConfiguration`, `TestHandlers_RateLimitRetryDTOsAndFilter`, and `pause_http_test.go` under `-race`. |
| 9   | **Plan 03-06 (`SCHED-02`, `SCHED-03`):** Embedded dashboard (`web/`) implements the 6th `Retrying` card (`#stat-retrying-count`), 6-col `.stats-grid`, `<option value="retrying">`, `#detail-domain-delay` & `#detail-max-retries`, `#input-crawl-domain-delay` & `#input-crawl-max-retries` parsed via `Number.isNaN`, `.badge-url-retrying` & `Components.escapeHTML`-wrapped `.url-retry-meta`, and 5-slice Chart.js doughnut. | ✓ VERIFIED | Code/DOM/CSS/JS verified in `web/index.html`, `web/css/styles.css`, `web/js/{api,app,components,dashboard}.js` and embedded via `web/fs.go`; `node --check` exited 0 on all 4 JS files and `TestServer_StaticFileServingAndPrecedence` passed. Live browser visual/interactive flow routed to Human Verification. |
| 10  | **Plan 03-07 (`SCHED-01`..`03`):** `cmd/crawlsync/main.go` wires `-domain-delay` (default `500ms`) and `-max-retries` (default `3`), rejects negative values with exit `1`, honors `-resume` `explicitFlags` precedence while keeping `AllowLocal` bound to `-allow-local`, passes defaults to `runServerMode`, and prints `Retrying:`. | ✓ VERIFIED | `cmd/crawlsync/main.go:28-58,131-187,201-265,309-378`; `go vet ./...` clean; direct CLI check of `-domain-delay -1ms` and `-max-retries -1` both exited `1` with `[Config ERROR]`; `run_e2e_mock.py` verified CLI & server paths. |
| 11  | **Plan 03-07 Mock Site & E2E (`D-14`):** `testsite/server.py` serves thread-safe `/flaky-503`, `/rate-limited-429` (`Retry-After: 1`), and `/paced-index.html` + `/paced-1..4.html` while keeping the 37 static `.html` files and 42 discovered URLs on `/` intact; `scripts/run_e2e_mock.py` exercises Phase 3 recovery, `Retry-After`, and rate pacing plus fast `-domain-delay 0` bulk checks. | ✓ VERIFIED | `testsite/` contains exactly 37 `.html` files with zero links to dynamic Phase 3 routes; `testsite/server.py:249-313,343-352`; `scripts/ci.ps1 -StrictHttpErrors` exited 0 with all 8 E2E checks passing (`discovered=42, completed=38, failed=4`, `/flaky-503` `retry_count=2`, `/rate-limited-429` `1.04s`/`retry_count=1`, `/paced-index.html` `0.63s >= 0.50s`). |
| 12  | **Requirement & Decision Traceability (`SCHED-01`..`03`, `D-01`..`D-14`):** All Phase 3 requirements in `REQUIREMENTS.md` (`SCHED-01`, `SCHED-02`, `SCHED-03`) and locked decisions `D-01` through `D-14` in `03-CONTEXT.md` are fully implemented with zero orphaned requirements and zero unresolved prohibitions. | ✓ VERIFIED | Cross-referenced `REQUIREMENTS.md`, `03-CONTEXT.md`, and `03-01`..`03-07` plans against source files and test suites. All 19 declared prohibitions across `03-01`..`03-07` hold in code and are covered by tests/static checks. |

**Score:** 12/12 must-haves verified (0 present, behavior-unverified)

### Required Artifacts

| Artifact | Expected | Status | Details |
| -------- | -------- | ------ | ------- |
| `go.mod` / `go.sum` | `golang.org/x/time v0.16.0` direct dependency & checksums | ✓ VERIFIED | `go.mod:9` declares `golang.org/x/time v0.16.0`; `go mod verify` passed (`all modules verified`). |
| `internal/fetcher/fetcher.go` & `fetcher_test.go` | `HasRetryAfter`, `parseRetryAfter`, redirect sentinels, `classifyTransportError` | ✓ VERIFIED | Substantive, wired to `WorkerPool.processJob`; unit + `-race` tests pass. |
| `internal/urlmanager/manager.go` & `manager_test.go` | `StatusRetrying`, `RetryCount`, deep-copied `NextRetryAt`, `MarkRetrying`, `ShiftRetryingNextRetryAt`, `Restore` | ✓ VERIFIED | Substantive, deep-copy `cloneURLItem` verified under `-race`; wired to `Controller` & `server`. |
| `internal/state/checkpoint.go`, `recovery.go`, `recovery_test.go` | `CheckpointConfig.DomainDelayMs`/`MaxRetries` pointers, `StatusRetrying` & bounds validation | ✓ VERIFIED | SchemaVersion 1 preserved, explicit `0` round-trips, negative/overflow bounds quarantined. |
| `internal/controller/backoff.go` & `backoff_test.go` | `DefaultDomainDelay`, `DefaultMaxRetries`, `BackoffPolicy.FullJitter`, `ExceedsMax` | ✓ VERIFIED | Overflow-safe `math/rand/v2` jitter & `> 60s` check; wired to `Controller`. |
| `internal/controller/worker.go` | `Job.RetryCount` & `CrawlResult.RetryCount`/`Retryable`/`RetryAfter`/`HasRetryAfter` | ✓ VERIFIED | Non-blocking forwarding in `processJob`; no `Sleep`/`Wait`. |
| `internal/controller/frontier.go` & `frontier_test.go` | Single-owner `HostFrontier`, `rate.Limiter`, heaps, `PeekReady`/`ConfirmDispatched`, `ShiftBackoffs` | ✓ VERIFIED | 7 deterministic simulated-clock tests pass under `-race`; wired to `Controller.Run`. |
| `internal/controller/controller.go`, `controller_test.go`, `pause_deterministic_test.go`, `recovery_test.go` | `HostFrontier` + `politenessTimer` event loop, pause-freeze shifting, retry/cooldown, recovery | ✓ VERIFIED | Full `-race` package suite passes (`27.801s`). |
| `internal/server/models.go`, `service.go`, `handlers.go`, `handlers_url.go`, `*_test.go` | REST DTOs, precedence/validation, `status=retrying`, `allow_local` exclusion | ✓ VERIFIED | Full `-race` package suite passes (`15.106s`); `omitempty` absent on response `0` fields. |
| `web/index.html`, `web/css/styles.css`, `web/js/{api,app,components,dashboard}.js` | 6th `Retrying` card, 6-col grid, 5-slice chart, zero-safe modal inputs, escaped retry meta | ✓ VERIFIED | Embedded via `web/fs.go`; `node --check` & `TestServer_StaticFileServingAndPrecedence` pass (browser visual check in Step 8). |
| `cmd/crawlsync/main.go` | `-domain-delay`, `-max-retries`, `-resume` precedence, `runServerMode` defaults, `Retrying:` output | ✓ VERIFIED | `go vet` clean; negative flags exit `1`; E2E verified. |
| `testsite/server.py` & `scripts/run_e2e_mock.py` | Thread-safe `/flaky-503`, `/rate-limited-429`, `/paced-*` routes; 37 HTML / 42 URL invariant; Phase 3 E2E | ✓ VERIFIED | 37 `.html` files on disk, 42 URLs on `/`, all E2E checks pass under `--strict-http-errors`. |

### Key Link Verification

All 16 `key_links` declared across `03-01-PLAN.md` through `03-07-PLAN.md` passed `gsd-tools.cjs query verify.key-links` (`all_verified: true`, exit `0`) and were confirmed in source code:
- `internal/fetcher/fetcher.go` → `internal/controller/worker.go` (`FetchResult.Retryable`, `RetryAfter`, `HasRetryAfter`)
- `internal/state/recovery.go` & `checkpoint.go` → `internal/urlmanager/manager.go` (`StatusRetrying`, `RetryCount`, `NextRetryAt`, `Stats.Retrying`)
- `internal/controller/frontier.go` → `go.mod` (`golang.org/x/time/rate`)
- `internal/controller/worker.go` → `internal/fetcher/fetcher.go` (`fetchRes.Retryable`, `RetryAfter`, `HasRetryAfter`)
- `internal/controller/controller.go` → `frontier.go`, `urlmanager/manager.go`, `state/checkpoint.go`
- `internal/server/handlers.go` → `service.go` → `controller.go` & `handlers_url.go` → `urlmanager/manager.go`
- `web/js/app.js` & `web/js/dashboard.js` → `web/index.html`
- `cmd/crawlsync/main.go` → `internal/server/service.go` & `internal/controller/controller.go`
- `scripts/run_e2e_mock.py` → `testsite/server.py`

### Data-Flow Trace (Level 4)

| Artifact | Data Variable | Source | Produces Real Data | Status |
| -------- | ------------- | ------ | ------------------ | ------ |
| `internal/controller/controller.go` | `nextJob`, `fromRetry`, `wakeAt` | `HostFrontier.PeekReady` fed by `URLManager` / `parser.ExtractLinks` | Yes (`go test -race` + E2E) | ✓ FLOWING |
| `internal/server/handlers.go` & `handlers_url.go` | `DomainDelayMs`, `MaxRetries`, `Retrying`, `RetryCount`, `NextRetryAt` | `CrawlerService` ← `Controller.Config` & `URLManager` | Yes (`TestHandlers_RateLimitRetryDTOsAndFilter`) | ✓ FLOWING |
| `web/js/dashboard.js` & `components.js` | `stats.retrying`, `status.domain_delay_ms`, `item.retry_count`, `item.next_retry_at` | `api.getStatus()`, `api.getStats()`, `api.getURLs()` | Yes (wired to live REST endpoints; browser visual verification pending) | ✓ FLOWING |

### Behavioral Spot-Checks

| Behavior | Command | Result | Status |
| -------- | ------- | ------ | ------ |
| Module integrity & Go static analysis | `go mod verify; go vet ./...` | `all modules verified`, exit `0` | ✓ PASS |
| Full Go unit & `-race` suite | `go test -count=1 -race ./...` | All 6 test packages pass (`controller` 27.801s, `fetcher` 4.359s, `parser` 1.878s, `server` 15.106s, `state` 2.644s, `urlmanager` 2.062s), exit `0` | ✓ PASS |
| Full local CI & mock-site E2E suite | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` | All 8 E2E checks pass (`37` HTML / `42` URLs, `/flaky-503` `retry_count=2`, `/rate-limited-429` `1.04s` `retry_count=1`, `/paced-index.html` `0.63s >= 0.50s`, server pause/resume), exit `0` | ✓ PASS |
| Frontend JS syntax validation | `node --check web/js/{api,app,components,dashboard}.js` | `ALL_JS_OK`, exit `0` | ✓ PASS |
| CLI negative flag bounds | `go run ./cmd/crawlsync -domain-delay -1ms` & `-max-retries -1` | Both print `[Config ERROR]` and exit `1` | ✓ PASS |
| Static HTML file count & link isolation | `testsite/*.html` count & link scan | `37` `.html` files, `0` links to `/flaky-503`, `/rate-limited-429`, `/paced-*` | ✓ PASS |

### Requirements Coverage

| Requirement | Source Plan | Description | Status | Evidence |
| ----------- | ----------- | ----------- | ------ | -------- |
| `SCHED-01` | `03-03`, `03-04`, `03-07` | Single-owner `HostFrontier` (per-host queues + cooldown min-heap + `politenessTimer`) non-blocking on `Pause()`/`Stop()` and unrelated hosts | ✓ SATISFIED | `frontier.go`, `controller.go`, `frontier_test.go`, `TestController_NonBlockingMultiDomain`, `TestController_RetryBackoffAndPauseFreeze`, `check_server_pause_resume`. |
| `SCHED-02` | `03-01`..`03-07` | Per-domain token-bucket rate limiting (`golang.org/x/time/rate`) across `1–20` workers (`500ms` default, `Crawl-delay` composition, burst) | ✓ SATISFIED | `go.mod`, `frontier.go`, `controller.go`, `checkpoint.go`, `server/`, `main.go`, `web/`, `TestController_RatePacingAndCrawlDelay`, `check_domain_rate_pacing`. |
| `SCHED-03` | `03-01`..`03-07` | Transient error retry (`429`, `5xx`, network timeouts) with `Retry-After` honoring, capped full-jitter exponential backoff, `StatusRetrying`, and checkpoint persistence | ✓ SATISFIED | `fetcher.go`, `backoff.go`, `worker.go`, `manager.go`, `recovery.go`, `controller.go`, `server/`, `web/`, `main.go`, `testsite/server.py`, `check_retry_backoff_and_429`. |

Orphaned requirements: None (all 3 Phase 3 requirements in `REQUIREMENTS.md` are mapped and verified).

### Anti-Patterns Found

Scanned all 34 Phase 3 implementation, test, UI, CLI, and E2E files for `TBD`, `FIXME`, `XXX`, `TODO`, `HACK`, `PLACEHOLDER`, and empty stubs:
- `0` blockers (`TBD`/`FIXME`/`XXX`)
- `0` warnings (only HTML `placeholder="..."` attributes, a Chart.js `// Empty placeholder doughnut` comment, and `fastBDone` identifier substring match)

### Human Verification Required

### 1. Dashboard Visual Layout & 5-Slice Chart Inspection

**Test:** Start the dashboard server (`go run ./cmd/crawlsync -serve -allow-local`) and open `http://127.0.0.1:8080/` in a browser at desktop (`>=1200px`) and tablet (`~1024px`) widths.
**Expected:** The 6 KPI cards (`Discovered`, `Completed`, `Pending`, `Retrying`, `Failed`, `In flight`) render in a single 6-column row on wide viewports and clean 3x2 / 2x3 rows at breakpoints, and the Chart.js doughnut displays all 5 slices (`Completed`, `Crawling`, `Pending`, `Retrying`, `Failed`) in the matte graphite theme.
**Why human:** Visual layout, CSS responsiveness, and Chart.js canvas rendering cannot be verified by `node --check` or Go HTTP asset-serving tests.

### 2. Live Modal Zero-Override & Retrying Telemetry Flow

**Test:** In the dashboard Start Crawl modal, submit a crawl with `Domain delay = 0` and `Max retries = 0` against a local test server (`python testsite/server.py --delay 0`), then start another crawl against `http://127.0.0.1:9000/flaky-503` (or a slow `/rate-limited-429`) with default `500 ms` / `3` retries and select `Retrying` in the URL Explorer status filter.
**Expected:** `0` values transmit verbatim (`Session configuration` shows `Unthrottled (0 ms)` and `0`), while active retrying URLs increment `#stat-retrying-count`, show the `.badge-url-retrying` badge, and render escaped `.url-retry-meta` (`attempt N • next retry HH:MM:SS`) without layout breakage.
**Why human:** Live browser DOM interaction, form payload assembly, and real-time polling UI updates have no headless browser E2E harness.

### Gaps Summary

No automated or codebase gaps found. All Go packages pass `go vet ./...` and `go test -count=1 -race ./...`, all JS modules pass `node --check`, and `scripts/ci.ps1 -StrictHttpErrors` passes end-to-end. Only optional/live browser visual and interactive verification of `web/` remains (`status: human_needed`).

---

_Verified: 2026-12-17T05:09:00Z_
_Verifier: the agent (gsd-verifier)_
