---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
plan: 05
subsystem: server
tags: [server, rest-api, dto, rate-limiting, retry-backoff, url-filter, validation]

# Dependency graph
requires:
  - phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
    plan: 04
    provides: "Controller.Config DomainDelay/MaxRetries + Effective* helpers, HostFrontier retry/backoff transitions, and CheckpointConfig persistence"
provides:
  - "StartCrawlRequestDTO optional domain_delay_ms (*int64) and max_retries (*int) with allow_local strictly excluded"
  - "Non-omitted domain_delay_ms and max_retries on CrawlStatusResponseDTO/CrawlSessionResponseDTO and retrying on CrawlStatsResponseDTO"
  - "GET /api/urls status=retrying filter, updated 5-status error guidance, and retry_count/next_retry_at on URLItemResponseDTO"
  - "CrawlerService.ServiceOptions.DefaultDomainDelay/DefaultMaxRetries, precedence resolution (request > checkpoint > ServiceOptions > 500ms/3), and overflow/negative validation"
affects: [03-06-cli-ui-e2e]

# Actuals (#2632)
actuals:
  tokens: 8365
  tasks: 3
  commits: 0

# Tech tracking
tech-stack:
  added: []
  patterns:
    - "Explicit numeric bounds checking against math.MaxInt64/int64(time.Millisecond) at both HTTP handler and CrawlerService layers to prevent time.Duration overflow"
    - "Pointer request DTO fields (*int64, *int) paired with non-omitted response DTO fields so explicit 0 overrides serialize cleanly across idle, start, status, and resume"

key-files:
  created: []
  modified:
    - internal/server/models.go
    - internal/server/service.go
    - internal/server/handlers.go
    - internal/server/handlers_url.go
    - internal/server/service_test.go
    - internal/server/handlers_test.go
    - internal/server/pause_http_test.go

key-decisions:
  - "Validated domain_delay_ms <= math.MaxInt64/int64(time.Millisecond) and >= 0 in both handleCrawlStart and startSessionInternal so direct service callers and HTTP clients share identical overflow protection"
  - "Copied and clamped ServiceOptions.DefaultDomainDelay and DefaultMaxRetries (< 0 -> 0) in NewCrawlerService to prevent caller pointer mutation and negative idle status values"

patterns-established:
  - "Explicit \"domain_delay_ms\": 0 isolation in HTTP pause/resume integration tests (pause_http_test.go) so 500ms default pacing does not delay deterministic timing assertions under -race"

requirements-completed:
  - SCHED-02
  - SCHED-03

coverage:
  - id: D1
    description: "StartCrawlRequestDTO, CrawlStatusResponseDTO, CrawlSessionResponseDTO, CrawlStatsResponseDTO, and URLItemResponseDTO expose domain_delay_ms, max_retries, retrying, retry_count, and next_retry_at without exposing allow_local or dropping explicit 0 values"
    requirement: SCHED-02
    verification:
      - kind: integration
        ref: "internal/server/handlers_test.go#TestHandlers_RateLimitRetryDTOsAndFilter"
        status: pass
    human_judgment: false
  - id: D2
    description: "CrawlerService resolves DomainDelay and MaxRetries precedence (request > checkpoint > ServiceOptions > 500ms/3), preserves explicit 0 across checkpoints, and rejects negative or overflowing values"
    requirement: SCHED-02
    verification:
      - kind: unit
        ref: "internal/server/service_test.go#TestService_ResumePreservesDomainDelayAndMaxRetries"
        status: pass
    human_judgment: false
  - id: D3
    description: "HTTP handlers validate domain_delay_ms and max_retries bounds (400 INVALID_CONFIGURATION), report stats.retrying, filter GET /api/urls?status=retrying, and expose retry_count/next_retry_at on URL endpoints"
    requirement: SCHED-03
    verification:
      - kind: integration
        ref: "internal/server/handlers_test.go#TestHandlers_InvalidNumericConfiguration,TestHandlers_RateLimitRetryDTOsAndFilter"
        status: pass
    human_judgment: false

# Metrics
duration: 4 min
completed: 2026-12-17
status: complete
---

# Phase 03 Plan 05: Server DTOs, CrawlerService Precedence & HTTP Handlers Summary

**Exposed `domain_delay_ms`, `max_retries`, `retrying` stats/filter, and URL retry metadata (`retry_count`, `next_retry_at`) across `internal/server` DTOs, `CrawlerService`, HTTP handlers, and `-race` tests**

## Performance

- **Duration:** ~4 min
- **Started:** 2026-12-17T04:56:16Z
- **Completed:** 2026-12-17T04:59:45Z
- **Tasks:** 3
- **Files modified:** 7

## Accomplishments
- Extended `internal/server/models.go` with optional `StartCrawlRequestDTO.DomainDelayMs` (`*int64`) and `MaxRetries` (`*int`), non-omitted `DomainDelayMs`/`MaxRetries` on `CrawlStatusResponseDTO` and `CrawlSessionResponseDTO`, non-omitted `Retrying` on `CrawlStatsResponseDTO`, and `RetryCount`/`NextRetryAt` on `URLItemResponseDTO`, while keeping `allow_local` strictly absent.
- Updated `internal/server/service.go` (`ServiceOptions`, `StartCrawlRequest`, `CrawlStatusInfo`, `CrawlSessionInfo`, `NewCrawlerService`, `startSessionInternal`, `GetStatus`, `GetSessionInfo`) with `duration/int` bounds validation, negative-clamped defaults, and `request > checkpoint > ServiceOptions > 500ms / 3` precedence.
- Updated `internal/server/handlers.go` and `internal/server/handlers_url.go` with HTTP `400 INVALID_CONFIGURATION` bounds enforcement, DTO mappings, `status=retrying` filtering in `validStatuses`, 5-status error guidance, and `RetryCount`/`NextRetryAt` projection in `toURLItemDTO`.
- Isolated `internal/server/pause_http_test.go` with `"domain_delay_ms": 0` and added `TestService_ResumePreservesDomainDelayAndMaxRetries`, expanded `TestHandlers_InvalidNumericConfiguration`, and `TestHandlers_RateLimitRetryDTOsAndFilter`.

## Task Commits

Manual-commit policy in `.planning/PROJECT.md` prohibits automated `git add` / `git commit` — all verified edits remain in the working tree for user review:

1. **Task 1: Extend server DTOs, CrawlerService precedence/validation, and HTTP handlers for domain_delay_ms, max_retries, and retrying** - uncommitted (`internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`, `internal/server/handlers_url.go`)
2. **Task 2: Add CrawlerService pacing/retry precedence tests and isolate pause_http_test.go** - uncommitted (`internal/server/service_test.go`, `internal/server/pause_http_test.go`)
3. **Task 3: Add HTTP handler tests for domain_delay_ms/max_retries validation, zero serialization, retrying stats/filter, and SSRF allow_local exclusion** - uncommitted (`internal/server/handlers_test.go`)

## Files Created/Modified
- `internal/server/models.go` - Added `DomainDelayMs`, `MaxRetries`, `Retrying`, `RetryCount`, and `NextRetryAt` DTO fields while preserving `allow_local` exclusion.
- `internal/server/service.go` - Added `ServiceOptions.DefaultDomainDelay`/`DefaultMaxRetries`, request/status/session fields, overflow/negative validation, and resume precedence resolution.
- `internal/server/handlers.go` - Added `domain_delay_ms`/`max_retries` HTTP bounds checks (`400 INVALID_CONFIGURATION`) and `DomainDelayMs`/`MaxRetries`/`Retrying` DTO mappings.
- `internal/server/handlers_url.go` - Added `urlmanager.StatusRetrying` to `validStatuses`, updated invalid status error message, and mapped `RetryCount`/`NextRetryAt` in `toURLItemDTO`.
- `internal/server/pause_http_test.go` - Added `"domain_delay_ms": 0` to `startBody` in `TestServer_RuntimePause_DeterministicOverHTTP`.
- `internal/server/service_test.go` - Added `int64Ptr`, `intPtr`, `durationPtr`, and `TestService_ResumePreservesDomainDelayAndMaxRetries`.
- `internal/server/handlers_test.go` - Extended `TestHandlers_InvalidNumericConfiguration` and added `TestHandlers_RateLimitRetryDTOsAndFilter`.

## Decisions Made
- Enforced `domain_delay_ms` bounds (`0 <= v <= math.MaxInt64/int64(time.Millisecond)`) and `max_retries >= 0` in both `handleCrawlStart` and `startSessionInternal` so both HTTP callers and direct Go service callers receive consistent `ErrInvalidConfiguration` / `400 INVALID_CONFIGURATION` protection against `time.Duration` overflow.
- Copied and clamped negative `ServiceOptions.DefaultDomainDelay` and `ServiceOptions.DefaultMaxRetries` to `0` in `NewCrawlerService`, mirroring `DefaultRespectRobots` defensive copying.

## Deviations from Plan

None - plan executed exactly as written.

## Verification Results

All plan verification commands ran after final edits and exited `0`:
- `go test -count=1 -race ./internal/server -run "TestHandlers_SuccessfulResponses|TestHandlers_MaxDepthZeroAndUnlimited|TestService_ResumePreservesMaxDepthZeroAndUnlimited"` — passed (`ok crawlsync/internal/server 4.864s`)
- `go test -count=1 -race ./internal/server -run "TestService_|TestServer_RuntimePause_DeterministicOverHTTP"` — passed (`ok crawlsync/internal/server 12.273s`)
- `go vet ./internal/server` — exited `0`
- `go test -count=1 -race ./internal/server` — passed (`ok crawlsync/internal/server 13.827s`)

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness
- Wave 5 (`03-06-PLAN.md` / CLI, `web/` dashboard, and E2E verification) can now wire `-domain-delay`, `-max-retries`, dashboard UI controls/badges/filters, and mock-site E2E checks directly onto the verified REST API and `CrawlerService` contracts.
- `STATE.md`, `ROADMAP.md`, and git history were left untouched for the orchestrator / manual commit workflow.

## Self-Check: PASSED
- Verified all 7 modified files exist on disk: `internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`, `internal/server/handlers_url.go`, `internal/server/service_test.go`, `internal/server/handlers_test.go`, `internal/server/pause_http_test.go`.
- Verified `go vet ./internal/server` exited `0` and `go test -count=1 -race ./internal/server` passed (`ok crawlsync/internal/server 13.827s`) after final edits.
- Verified zero stub markers (`TODO`, `FIXME`, `placeholder`, `coming soon`, `not available`) in modified files and zero git commits made (`commits: 0`).

---
*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Completed: 2026-12-17*
