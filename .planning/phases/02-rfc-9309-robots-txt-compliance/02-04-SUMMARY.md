---
phase: 02-rfc-9309-robots-txt-compliance
plan: 04
subsystem: server
tags: [robots-txt, rest-api, service, dto, ssrf, go]

# Dependency graph
requires:
  - phase: 02-rfc-9309-robots-txt-compliance
    provides: Stats.RobotsBlocked and CheckpointConfig.RespectRobots from 02-02; controller.Config.RespectRobots and EffectiveRespectRobots() from 02-03
provides:
  - StartCrawlRequestDTO.RespectRobots (*bool, omitempty), CrawlStatusResponseDTO.RespectRobots, CrawlSessionResponseDTO.RespectRobots, and CrawlStatsResponseDTO.RobotsBlocked (all without omitempty)
  - CrawlerService ServiceOptions.DefaultRespectRobots, StartCrawlRequest.RespectRobots, CrawlStatusInfo.RespectRobots, CrawlSessionInfo.RespectRobots, and resume precedence resolution
  - HTTP handler wiring across handleCrawlStart, handleCrawlStatus, and handleCrawlStats while keeping allow_local strictly omitted and web/ untouched
affects: [02-05, 03-per-domain-rate-limiting-retry]

# Actuals (#2632)
actuals:
  tokens: 7902
  tasks: 2
  commits: 0
  plan_head_before: eef86102116e372fb4da06501c5f3a8251386661
  plan_head_after: eef86102116e372fb4da06501c5f3a8251386661

# Tech tracking
tech-stack:
  added: []
  patterns:
    - Precedence chain for pointer-bool policy (explicit request override > checkpoint config on resume > ServiceOptions default > true)
    - Non-omitted bool/int response DTO fields (`json:"respect_robots"`, `json:"robots_blocked"`) ensuring explicit false and zero values serialize deterministically
    - Strict JSON DisallowUnknownFields boundary keeping SSRF AllowLocal strictly operator-controlled via ServiceOptions

key-files:
  created: []
  modified:
    - internal/server/models.go
    - internal/server/service.go
    - internal/server/handlers.go
    - internal/server/service_test.go
    - internal/server/handlers_test.go

key-decisions:
  - "Copied ServiceOptions.DefaultRespectRobots in NewCrawlerService and allocated a fresh local bool for controller.Config.RespectRobots in startSessionInternal so external caller mutations cannot race or alias active sessions."
  - "Resolved RespectRobots in GetStatus() from ServiceOptions.DefaultRespectRobots (default true) while IDLE with empty activeSessionID, and from activeConfig.EffectiveRespectRobots() once a session is initialized."
  - "Kept allow_local omitted from StartCrawlRequestDTO and left web/ HTML/JS untouched for backward compatibility with existing dashboard polling."

patterns-established:
  - "Server policy override precedence: request *bool > checkpoint *bool on resume > ServiceOptions default *bool > safe-by-default true"

requirements-completed:
  - POLITE-02

# Coverage metadata (#1602)
coverage:
  - id: D1
    description: "Server models and HTTP handlers expose respect_robots on start/status/session DTOs (serializing both true and false without omitempty) and robots_blocked on GET /api/crawl/stats while strictly rejecting allow_local (400 INVALID_JSON) and leaving web/ untouched"
    requirement: POLITE-02
    verification:
      - kind: unit
        ref: "internal/server/handlers_test.go#TestHandlers_RobotsComplianceAndStats"
        status: pass
      - kind: other
        ref: "go vet ./..."
        status: pass
    human_judgment: false
  - id: D2
    description: "CrawlerService enforces RespectRobots precedence (request override > checkpoint on resume > ServiceOptions.DefaultRespectRobots > true), shapes idle GetStatus(), preserves RespectRobots across CreateCheckpoint/StopCrawl/StartCrawl{Resume:true}, and keeps AllowLocal:false SSRF enforcement isolated from respect_robots:false"
    requirement: POLITE-02
    verification:
      - kind: unit
        ref: "internal/server/service_test.go#TestService_ResumePreservesRespectRobots"
        status: pass
      - kind: other
        ref: "go test -count=1 -race ./internal/server"
        status: pass
    human_judgment: false
  - id: D3
    description: "Full repository vet and -race test suite pass across all packages with zero data races"
    requirement: POLITE-02
    verification:
      - kind: other
        ref: "go test -count=1 -race ./..."
        status: pass
    human_judgment: false

# Metrics
duration: 3min
completed: 2026-12-14
status: complete
---

# Phase 02 Plan 04: REST API DTOs, CrawlerService & HTTP Handler Wiring Summary

**REST API `respect_robots` control (`*bool` request override, non-omitted response booleans), `robots_blocked` stats exposure on `/api/crawl/stats`, `CrawlerService` resume/default precedence, and strict `allow_local` SSRF isolation.**

## Performance

- **Duration:** 3 min
- **Started:** 2026-12-14T14:07:18Z
- **Completed:** 2026-12-14T14:10:47Z
- **Tasks:** 2
- **Files modified:** 5 (`internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`, `internal/server/service_test.go`, `internal/server/handlers_test.go`)

## Accomplishments

- Extended `internal/server/models.go` with `StartCrawlRequestDTO.RespectRobots` (`*bool`, `json:"respect_robots,omitempty"`), `CrawlStatusResponseDTO.RespectRobots` (`bool`, `json:"respect_robots"`), `CrawlSessionResponseDTO.RespectRobots` (`bool`, `json:"respect_robots"`), and `CrawlStatsResponseDTO.RobotsBlocked` (`int`, `json:"robots_blocked"`), keeping `allow_local` strictly omitted from client request payloads.
- Updated `internal/server/service.go` with `ServiceOptions.DefaultRespectRobots`, `StartCrawlRequest.RespectRobots`, `CrawlStatusInfo.RespectRobots`, and `CrawlSessionInfo.RespectRobots`, implementing strict precedence (`explicit request override > checkpoint RespectRobots on resume (if non-nil) > ServiceOptions.DefaultRespectRobots (if non-nil) > true`) across `startSessionInternal`, `GetStatus()`, and `GetSessionInfo()`.
- Wired `RespectRobots` and `RobotsBlocked` in `internal/server/handlers.go` (`handleCrawlStart`, `handleCrawlStatus`, `handleCrawlStats`) while leaving `web/` completely unmodified.
- Added `boolPtr` (single definition in `package server`) and `TestService_ResumePreservesRespectRobots` in `internal/server/service_test.go` covering `nil` default `true`, `&false` checkpoint/resume round-trip, `ServiceOptions.DefaultRespectRobots` idle/new/resume/legacy-v1 fallback behavior, and `AllowLocal: false` SSRF enforcement when `RespectRobots` is `&false`.
- Added `TestHandlers_RobotsComplianceAndStats` in `internal/server/handlers_test.go` covering idle/start/status `"respect_robots":true` serialization and `"robots_blocked":1` stats reporting, explicit `"respect_robots":false` serialization without `omitempty` drop and `"robots_blocked":0`, and HTTP `400 INVALID_JSON` rejection for `"allow_local":true` and non-bool `"respect_robots"`.

## Task Commits

Per `.planning/PROJECT.md` and orchestrator instructions ("manual commits only — do NOT run `git commit` or `git push`"), all changes were verified and left uncommitted on the working tree:

1. **Task 1: Add RespectRobots and RobotsBlocked to server models, service, and HTTP handlers (POLITE-02, D-01, D-02)** - _uncommitted_ (`internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`)
2. **Task 2: Add CrawlerService and HTTP handler tests for respect_robots, robots_blocked, and SSRF isolation (POLITE-02, D-01, D-02)** - _uncommitted_ (`internal/server/service_test.go`, `internal/server/handlers_test.go`)

## Files Created/Modified

- `internal/server/models.go` - Added `RespectRobots` on `StartCrawlRequestDTO`, `CrawlStatusResponseDTO`, and `CrawlSessionResponseDTO`, plus `RobotsBlocked` on `CrawlStatsResponseDTO`.
- `internal/server/service.go` - Added `ServiceOptions.DefaultRespectRobots`, `StartCrawlRequest.RespectRobots`, `CrawlStatusInfo.RespectRobots`, `CrawlSessionInfo.RespectRobots`, defensive pointer copying in `NewCrawlerService`, precedence resolution in `startSessionInternal`, and status/session exposure in `GetStatus`/`GetSessionInfo`.
- `internal/server/handlers.go` - Wired `RespectRobots` and `RobotsBlocked` in `handleCrawlStart`, `handleCrawlStatus`, and `handleCrawlStats`.
- `internal/server/service_test.go` - Added `boolPtr` and `TestService_ResumePreservesRespectRobots` (`NilDefaultsToTrue`, `ExplicitFalsePersists`, `ServiceOptionsDefaultAndPrecedence`, `AllowLocalFalse_EnforcedWithRespectRobotsFalse`).
- `internal/server/handlers_test.go` - Added `TestHandlers_RobotsComplianceAndStats` (`OmittedRespectRobots_DefaultsTrueAndReportsRobotsBlockedStats`, `ExplicitFalse_SerializesFalseAndFetchesBlockedPath`, `AllowLocalInClientPayload_RejectedWith400InvalidJSON`).

## Decisions Made

- Copied `*ServiceOptions.DefaultRespectRobots` into `NewCrawlerService` and allocated a fresh local `bool` for `controller.Config.RespectRobots` in `startSessionInternal` so pointer mutations by callers never affect an active or idle `CrawlerService`.
- Used `s.state == StateIdle && s.activeSessionID == ""` in `GetStatus()` to report `ServiceOptions.DefaultRespectRobots` (defaulting `true`) before any crawl begins, transitioning to `s.activeConfig.EffectiveRespectRobots()` once a session is active or completed.

## Deviations from Plan

### Process & Alignment Adjustments

**1. [Project Rule] Omitted `git commit`, `git push`, and `STATE.md` / `ROADMAP.md` updates**
- **Reason:** `.planning/PROJECT.md` mandates manual git commits until explicit user approval, and the orchestrator updates `STATE.md` and `ROADMAP.md` centrally.
- **Impact:** All Task 1 and Task 2 production and test edits remain cleanly uncommitted on the working tree; no `git commit`, `git push`, `STATE.md`, or `ROADMAP.md` edits were performed.

---

**Total deviations:** 0 code deviations; manual-commit and central-state workflow compliance only.
**Impact on plan:** Plan executed exactly as specified with all acceptance criteria, `go vet ./...`, and `go test -count=1 -race ./internal/server` passing.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness

- `internal/server` REST API DTOs, `CrawlerService`, and HTTP handlers now expose `respect_robots` and `robots_blocked` safely while preserving strict `AllowLocal` isolation and full backward compatibility with `web/`.
- Ready for `02-05` (`cmd/crawlsync/main.go` `-ignore-robots` CLI wiring, mock-site `/robots.txt` routes in `testsite/server.py`, and `scripts/run_e2e_mock.py` E2E verification).

## Self-Check: PASSED

- Files verified present on disk:
  - `internal/server/models.go`
  - `internal/server/service.go`
  - `internal/server/handlers.go`
  - `internal/server/service_test.go`
  - `internal/server/handlers_test.go`
  - `.planning/phases/02-rfc-9309-robots-txt-compliance/02-04-SUMMARY.md`
- Verification commands executed after final code edit (all exited `0`):
  - `go vet ./...` — exited `0` with zero warnings.
  - `go test -v -count=1 -race ./internal/server` — `ok  	crawlsync/internal/server	4.069s` (all tests in `handlers_test.go`, `service_test.go`, `server_test.go`, `pause_http_test.go`, and `recovery_server_test.go` including `TestService_ResumePreservesRespectRobots/*` and `TestHandlers_RobotsComplianceAndStats/*` PASS).
  - `go test -count=1 -race ./...` — exited `0` across all packages:
    - `?   	crawlsync/cmd/crawlsync	[no test files]`
    - `ok  	crawlsync/internal/controller	6.025s`
    - `ok  	crawlsync/internal/fetcher	4.494s`
    - `ok  	crawlsync/internal/parser	1.881s`
    - `ok  	crawlsync/internal/server	5.353s`
    - `ok  	crawlsync/internal/state	2.556s`
    - `ok  	crawlsync/internal/urlmanager	2.160s`
    - `?   	crawlsync/web	[no test files]`
  - `go test -count=1 -race ./internal/server` (standalone repeat) — `ok  	crawlsync/internal/server	9.101s`
- Zero `git commit` / `git push` executed; `STATE.md`, `ROADMAP.md`, `web/`, and `cmd/` untouched by executor.

---
*Phase: 02-rfc-9309-robots-txt-compliance*
*Completed: 2026-12-14*
