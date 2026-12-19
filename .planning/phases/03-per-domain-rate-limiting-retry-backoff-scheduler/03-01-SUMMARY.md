---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
plan: 01
subsystem: fetcher
tags: [go, rate-limiting, golang.org/x/time, retry-after, timeout-classification, ssrf]

# Dependency graph
requires:
  - phase: 01-fetcher-correctness-ssrf-hardening
    provides: "HTTP 429/5xx vs 4xx status classification, dial-time SSRF protection, and CheckRedirect domain guards"
  - phase: 02-rfc-9309-robots-txt-compliance
    provides: "FetchResult.CrawlDelay field and parent-ctx vs http.Client.Timeout disambiguation pattern"
provides:
  - "Direct module dependency golang.org/x/time v0.16.0 in go.mod with pinned checksums in go.sum"
  - "FetchResult.HasRetryAfter boolean distinguishing Retry-After: 0 / past HTTP-date from omitted headers"
  - "parseRetryAfter helper parsing delta-seconds (with int64 overflow clamping) and RFC 9110 HTTP-dates"
  - "errCrossDomainRedirect and errTooManyRedirects sentinel errors alongside errSSRFBlocked"
  - "classifyTransportError classifying per-request http.Client.Timeout (%v, non-wrapping context.DeadlineExceeded) and EOF/network errors as Retryable=true while keeping ctx.Err(), SSRF, redirect policy, and invalid URLs/hosts Retryable=false"
affects:
  - 03-02-urlmanager-state-retry-foundation
  - 03-03-host-frontier-backoff-scheduler
  - 03-04-controller-retry-integration

# Actuals (#2632) — measured from working-tree diff (manual commits disabled per PROJECT.md)
actuals:
  tokens: 5231
  tasks: 2
  commits: 0

# Tech tracking
tech-stack:
  added:
    - golang.org/x/time v0.16.0
  patterns:
    - "Non-wrapping %v formatting for http.Client.Timeout when parent ctx.Err() == nil so WorkerPool.IsInterruptedError does not strand timed-out URLs in StatusInProgress"
    - "Explicit HasRetryAfter boolean beside RetryAfter time.Duration to preserve Retry-After: 0 and past-date signals for D-10 host-wide cooldowns"

key-files:
  created: []
  modified:
    - go.mod
    - go.sum
    - internal/fetcher/fetcher.go
    - internal/fetcher/fetcher_test.go

key-decisions:
  - "Promoted errCrossDomainRedirect and errTooManyRedirects to package-level sentinels wrapped via %w in CheckRedirect so classifyTransportError can exclude all SSRF/policy redirects from retries uniformly"
  - "Handled strconv.ErrRange alongside strconv.ParseInt integer bounds in parseRetryAfter so arbitrarily large Retry-After integer headers (beyond math.MaxInt64) clamp to math.MaxInt64 instead of failing syntax fallback"
  - "Rejected hostless URLs (parsedURL.Hostname() == \"\") before http.NewRequestWithContext so malformed hostless inputs stay Retryable=false instead of triggering client.Do transport classification"
  - "Kept golang.org/x/time v0.16.0 in go.mod direct require block and validated via go mod verify rather than running go mod tidy before Plan 03-03 imports golang.org/x/time/rate"

patterns-established:
  - "Transport error precedence: parent ctx.Err() != nil -> (ctxErr, false); SSRF/redirect sentinels -> (err, false); per-request DeadlineExceeded -> (fmt.Errorf(\"request timeout: %v\", err), true); other transport/EOF errors -> (err/wrapped, true)"

requirements-completed:
  - SCHED-02
  - SCHED-03

coverage:
  - id: D1
    description: "go.mod declares direct dependency golang.org/x/time v0.16.0 with verified go.sum checksums and zero transitive dependencies"
    requirement: "SCHED-02"
    verification:
      - kind: other
        ref: "go mod verify && go test -count=1 -race ./internal/fetcher"
        status: pass
    human_judgment: false
  - id: D2
    description: "Fetcher.Fetch parses Retry-After (non-negative delta-seconds with int64 overflow clamping and RFC 9110 HTTP-dates clamped >= 0) and sets HasRetryAfter on 429 and 500-599 responses without sleeping"
    requirement: "SCHED-03"
    verification:
      - kind: unit
        ref: "internal/fetcher/fetcher_test.go#TestParseRetryAfter"
        status: pass
      - kind: unit
        ref: "internal/fetcher/fetcher_test.go#TestFetcher_RetryAfterHeaders"
        status: pass
    human_judgment: false
  - id: D3
    description: "Fetcher.Fetch classifies per-request http.Client.Timeout (%v, without wrapping context.DeadlineExceeded) and mid-body EOF/network errors as Retryable=true while parent ctx.Err() returns verbatim with Retryable=false"
    requirement: "SCHED-03"
    verification:
      - kind: unit
        ref: "internal/fetcher/fetcher_test.go#TestFetcher_TransientNetworkAndTimeoutClassification"
        status: pass
    human_judgment: false
  - id: D4
    description: "Fetcher.Fetch keeps errSSRFBlocked, errCrossDomainRedirect, errTooManyRedirects, invalid URLs/schemes/hosts, and non-429 4xx strictly Retryable=false"
    requirement: "SCHED-03"
    verification:
      - kind: unit
        ref: "internal/fetcher/fetcher_test.go#TestFetcher_TransientNetworkAndTimeoutClassification"
        status: pass
    human_judgment: false

# Metrics
duration: 6 min
completed: 2026-12-16
status: complete
---

# Phase 03 Plan 01: Rate-Limiter Dependency & Fetcher Retryability Foundation Summary

**Added `golang.org/x/time v0.16.0` and hardened `Fetcher.Fetch` with `Retry-After` parsing (`HasRetryAfter`), sentinel redirect errors, and non-wrapping `http.Client.Timeout` / EOF transient retry classification.**

## Performance

- **Duration:** 6 min
- **Started:** 2026-12-16T14:20:33Z
- **Completed:** 2026-12-16T14:26:00Z
- **Tasks:** 2
- **Files modified:** 4

## Accomplishments
- Installed verified module `golang.org/x/time v0.16.0` directly into `go.mod` with checksum entries in `go.sum` and verified integrity via `go mod verify` (`all modules verified`).
- Extended `FetchResult` with `HasRetryAfter bool` and implemented `parseRetryAfter` for delta-seconds (rejecting negatives, clamping `int64` duration overflows to `math.MaxInt64`) and RFC 9110 HTTP-dates (`http.ParseTime`, clamped `>= 0`) on HTTP `429` and `500-599` responses without sleeping inside `Fetcher.Fetch`.
- Promoted `errCrossDomainRedirect` and `errTooManyRedirects` to package sentinels wrapped via `%w`, and implemented `classifyTransportError` so per-request `http.Client.Timeout` (`errors.Is(err, context.DeadlineExceeded)` while caller `ctx.Err() == nil`) returns `Retryable = true` formatted with `%v` (preventing `WorkerPool.IsInterruptedError` from stranding timed-out URLs in `StatusInProgress`), mid-body EOF/network failures return `Retryable = true`, and parent `ctx.Err()`, `errSSRFBlocked`, `errCrossDomainRedirect`, `errTooManyRedirects`, and invalid URLs/schemes/hosts remain strictly `Retryable = false`.
- Added comprehensive unit and `-race` tests in `internal/fetcher/fetcher_test.go` (`TestParseRetryAfter`, `TestFetcher_RetryAfterHeaders`, `TestFetcher_TransientNetworkAndTimeoutClassification`) covering all edge cases with zero data races.

## Task Commits

All edits remain uncommitted in the working tree per `.planning/PROJECT.md` manual-commit policy (`git add` / `git commit` / `git push` intentionally skipped for user review):

1. **Task 1: Install golang.org/x/time@v0.16.0 and implement Retry-After parsing + transient error classification in Fetcher** - working tree (`go.mod`, `go.sum`, `internal/fetcher/fetcher.go`)
2. **Task 2: Add unit tests for Retry-After parsing, Client.Timeout retryability, EOF/reset, and SSRF/cancel exclusion** - working tree (`internal/fetcher/fetcher_test.go`)

## Files Created/Modified
- `go.mod` - Added direct `golang.org/x/time v0.16.0` requirement in `require (...)`.
- `go.sum` - Added verified checksums for `golang.org/x/time v0.16.0` (`h1:` and `/go.mod`).
- `internal/fetcher/fetcher.go` - Added `FetchResult.HasRetryAfter`, `errCrossDomainRedirect`, `errTooManyRedirects`, empty-hostname validation, `parseRetryAfter`, `classifyTransportError`, and `Retry-After` / transport error handling in `Fetcher.Fetch`.
- `internal/fetcher/fetcher_test.go` - Added `TestParseRetryAfter`, `TestFetcher_RetryAfterHeaders`, and `TestFetcher_TransientNetworkAndTimeoutClassification`.

## Verification Results
- `go mod verify` -> exit code `0` (`all modules verified`)
- `go vet ./internal/fetcher` -> exit code `0`
- `go test -count=1 -race ./internal/fetcher` -> exit code `0` (`ok crawlsync/internal/fetcher 3.453s`; verbose run confirmed all existing tests plus `TestParseRetryAfter`, `TestFetcher_RetryAfterHeaders`, and `TestFetcher_TransientNetworkAndTimeoutClassification` passed with zero data races)

## Decisions Made
- Placed `golang.org/x/time v0.16.0` directly inside the `require (...)` block in `go.mod` and verified via `go mod verify` rather than running `go mod tidy` in Wave 1 (since `golang.org/x/time/rate` is first imported in Plan `03-03` `internal/controller/frontier.go`).
- Handled `strconv.ErrRange` in `parseRetryAfter` alongside `secs > math.MaxInt64/int64(time.Second)` so huge hostile integer strings exceeding `math.MaxInt64` still clamp cleanly to `math.MaxInt64` instead of failing integer parsing.
- Added an explicit `parsedURL.Hostname() == ""` check in `Fetcher.Fetch` so hostless URLs (e.g., `http:///missing-host`) fail upfront as non-retryable invalid URLs rather than reaching `client.Do`.

## Deviations from Plan

### Auto-fixed Issues

**1. [Rule 3 - Blocking] Preserved unimported `golang.org/x/time v0.16.0` in `go.mod` without running `go mod tidy`**
- **Found during:** Task 1 (`go get golang.org/x/time@v0.16.0`)
- **Issue:** No `.go` file in the repository imports `golang.org/x/time/rate` during Wave 1 (`frontier.go` is added in Plan `03-03`). Running `go get` marked `golang.org/x/time v0.16.0` as `// indirect`, and running `go mod tidy` before an import exists would delete `golang.org/x/time` from `go.mod` and `go.sum`, violating the `must_haves` acceptance criterion.
- **Fix:** Ran `go get golang.org/x/time@v0.16.0`, moved `golang.org/x/time v0.16.0` into the direct `require (...)` block in `go.mod` formatted with `go mod edit -fmt`, and validated checksums/module graph with `go mod verify` and `go test -mod=readonly ./internal/fetcher`.
- **Files modified:** `go.mod`, `go.sum`
- **Verification:** `go mod verify` (`all modules verified`, exit 0) and `go test -mod=readonly ./internal/fetcher` (exit 0).

**2. [Rule 2 - Missing Critical] Added explicit empty-hostname guard in `Fetcher.Fetch`**
- **Found during:** Task 1 (`Fetcher.Fetch` error path review against `D-05`)
- **Issue:** `url.Parse("http:///missing-host")` succeeds with `Scheme == "http"` and `Hostname() == ""`, which previously fell through to `f.client.Do(req)` and would have been classified by `classifyTransportError` as a retryable transport error (`http: no Host in request URL`).
- **Fix:** Added `if parsedURL.Hostname() == ""` check in `Fetcher.Fetch` returning `invalid URL: missing host` with `Retryable = false`.
- **Files modified:** `internal/fetcher/fetcher.go`, `internal/fetcher/fetcher_test.go`
- **Verification:** Covered in `TestFetcher_TransientNetworkAndTimeoutClassification/invalid_URLs_and_schemes_are_never_retryable` (`go test -count=1 -race ./internal/fetcher` exit 0).

---

**Total deviations:** 2 auto-fixed (1 Rule 3 blocking build/mod constraint, 1 Rule 2 missing input validation)
**Impact on plan:** Both adjustments are strictly aligned with `03-01-PLAN.md` `must_haves` and `D-05`/`SCHED-02` guarantees; no scope creep.

## Issues Encountered
- Initial `TestFetcher_TransientNetworkAndTimeoutClassification` compile check via `go vet ./internal/fetcher` caught an unused `"io"` import before adding the explicit `errors.Is(res.Error, io.ErrUnexpectedEOF) || errors.Is(res.Error, io.EOF)` assertion; resolved cleanly and re-verified.

## User Setup Required
None - no external service configuration required.

## Next Phase Readiness
- `golang.org/x/time v0.16.0` is ready for Plan `03-03` (`internal/controller/frontier.go` importing `golang.org/x/time/rate`).
- `FetchResult.HasRetryAfter`, `FetchResult.RetryAfter`, and `FetchResult.Retryable` are ready for `WorkerPool.processJob` (`internal/controller/worker.go`) and `Controller.handleCrawlResult` (`internal/controller/controller.go`) in Plans `03-03` and `03-04`.
- Note for Wave 2 (`03-03`): once `internal/controller/frontier.go` imports `golang.org/x/time/rate`, `go mod tidy` can be run safely if needed.

## Self-Check: PASSED
- Verified files exist on disk: `go.mod`, `go.sum`, `internal/fetcher/fetcher.go`, `internal/fetcher/fetcher_test.go`, and `.planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-01-SUMMARY.md`.
- Verified only plan-specified files plus `03-01-SUMMARY.md` were modified; `STATE.md`, `ROADMAP.md`, and `REQUIREMENTS.md` were left untouched; zero git commits were created.
- Verified `go vet ./internal/fetcher` (exit 0) and `go test -count=1 -race ./internal/fetcher` (exit 0, `ok crawlsync/internal/fetcher 3.453s`) after final edits.

---
*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Completed: 2026-12-16*
