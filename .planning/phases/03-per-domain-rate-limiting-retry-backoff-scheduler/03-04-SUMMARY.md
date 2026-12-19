---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
plan: 04
subsystem: controller
tags: [controller, host-frontier, rate-limiting, retry-backoff, politeness-timer, pause-freeze, checkpoint-recovery]

# Dependency graph
requires:
  - phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
    plan: 02
    provides: "URLManager StatusRetrying, NextRetryAt deep-copy/shift, Restore preserve/reset, CheckpointConfig DomainDelayMs/MaxRetries"
  - phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
    plan: 03
    provides: "BackoffPolicy, WorkerPool retry metadata forwarding, and single-owner HostFrontier scheduler"
provides:
  - "Controller.Config DomainDelay (*time.Duration, default 500ms) and MaxRetries (*int, default 3) with EffectiveDomainDelay() and EffectiveMaxRetries()"
  - "Single-owner HostFrontier + Go 1.23+ politenessTimer event loop in Controller.Run loading both pending and retrying items on -resume"
  - "Idempotent pausedAt freeze/shift across Resume, checkpoints while paused, completions while paused, and shutdown draining"
  - "Controller.handleCrawlResult CrawlDelay observation, Retry-After > 60s immediate failure, 429/Retry-After host cooldowns (including exhausted attempts), and 5xx/timeout per-URL retry scheduling"
  - "CheckpointConfig.DomainDelayMs and MaxRetries persistence in doSaveCheckpoint plus full -race controller and recovery integration tests"
affects: [03-05-server-cli-ui, 04-storage-abstraction]

# Actuals (#2632)
actuals:
  tokens: 13765
  tasks: 3
  commits: 0

# Tech tracking
tech-stack:
  added: []
  patterns:
    - "Single-owner HostFrontier + Go 1.23+ politenessTimer multiplexed with nil-gated sendChan/timerChan in Controller.Run"
    - "Idempotent shiftPausedTimers(now) advancing pausedAt = now across Resume, checkpoints, results, and pre-drain shutdown"
    - "Host-wide cooldown on HTTP 429 / Retry-After <= 60s (even on exhausted attempts) vs per-URL NextRetryAt backoff on 5xx/timeouts"

key-files:
  created: []
  modified:
    - internal/controller/controller.go
    - internal/controller/controller_test.go
    - internal/controller/pause_deterministic_test.go
    - internal/controller/recovery_test.go

key-decisions:
  - "Clamped politenessTimer.Reset duration to >= 1ms when HostFrontier.PeekReady returns a future wakeAt to avoid tight timer spinning while keeping pause/stop non-blocking"
  - "Called shiftPausedTimers(time.Now()) in <-ctx.Done() BEFORE draining resultsChan so pre-existing paused timers shift accurately while newly drained retry records are never double-shifted"
  - "Applied SetHostCooldown on exhausted 429 or Retry-After <= 60s failures (maxRetries == 0 or RetryCount >= maxRetries) so sibling queued URLs on that domain still respect D-10"

patterns-established:
  - "Explicit DomainDelay: durationPtr(0) isolation for timing-sensitive deterministic multi-worker pause unit tests"
  - "shiftPausedTimers closure pattern updating pausedAt = now after every shift for additive idempotency"

requirements-completed:
  - SCHED-01
  - SCHED-02
  - SCHED-03

coverage:
  - id: D1
    description: "Controller.Config DomainDelay/MaxRetries defaults and EffectiveDomainDelay/EffectiveMaxRetries helpers"
    requirement: SCHED-02
    verification:
      - kind: unit
        ref: "internal/controller/controller_test.go#TestController_ConfigEffectiveDefaults"
        status: pass
    human_judgment: false
  - id: D2
    description: "Single-owner HostFrontier + politenessTimer scheduler replacing flat pendingJobs for non-blocking multi-domain round-robin and per-domain rate pacing with Crawl-delay composition"
    requirement: SCHED-01
    verification:
      - kind: integration
        ref: "internal/controller/controller_test.go#TestController_RatePacingAndCrawlDelay,TestController_NonBlockingMultiDomain"
        status: pass
    human_judgment: false
  - id: D3
    description: "Retry/backoff handling (timeout/5xx recovery, Retry-After > 60s fail-fast, 429/Retry-After host cooldowns, and Pause/Resume timer freeze-shift)"
    requirement: SCHED-03
    verification:
      - kind: integration
        ref: "internal/controller/controller_test.go#TestController_RetryBackoffAndPauseFreeze,TestController_HandleCrawlResult_DrainPolicy"
        status: pass
    human_judgment: false
  - id: D4
    description: "Checkpoint persistence of DomainDelayMs/MaxRetries, -resume StatusRetrying preservation (future & elapsed NextRetryAt), and -retry-failed RetryCount reset"
    requirement: SCHED-03
    verification:
      - kind: integration
        ref: "internal/controller/recovery_test.go#TestRecovery_StatusRetryingPreservedAndResumed,TestRecovery_RetryFailedResetsRetryCount"
        status: pass
    human_judgment: false

# Metrics
duration: 4 min
completed: 2026-12-17
status: complete
---

# Phase 03 Plan 04: Controller HostFrontier & Retry/Backoff Integration Summary

**Wired `HostFrontier`, `BackoffPolicy`, `politenessTimer`, idempotent `pausedAt` freeze-shifting, `handleCrawlResult` retry/cooldown transitions, and `StatusRetrying` checkpoint/recovery into `Controller`**

## Performance

- **Duration:** ~4 min
- **Started:** 2026-12-17T04:51:16Z
- **Completed:** 2026-12-17T04:55:20Z
- **Tasks:** 3
- **Files modified:** 4

## Accomplishments
- Added `Config.DomainDelay` (`*time.Duration`), `Config.MaxRetries` (`*int`), `EffectiveDomainDelay()` (`500ms` default, negative clamped to `0`, `&0` preserved), and `EffectiveMaxRetries()` (`3` default, negative clamped to `0`, `&0` preserved) in `internal/controller/controller.go`.
- Replaced `pendingJobs` in `Controller.Run` with single-owner `HostFrontier` + Go 1.23+ `politenessTimer` (`PeekReady`/`ConfirmDispatched`), loading both `GetPendingItems()` and `GetRetryingItems()` on `-resume` and terminating strictly when `frontier.Len() == 0 && inFlight == 0`.
- Implemented `pausedAt` and idempotent `shiftPausedTimers(now)` across `Pause()`, `Resume()`, manual/periodic checkpoints while paused, worker result completions while paused, and pre-drain paused shutdown handling.
- Updated `handleCrawlResult` to call `ObserveCrawlDelay`, immediately mark `StatusFailed` on `Retry-After > 60s` (`Retry-After exceeds max backoff`), schedule retries via `MarkRetrying` + `frontier.ScheduleRetry`, apply host-wide `SetHostCooldown` on `429` or `Retry-After <= 60s` (including exhausted attempts), and persist `DomainDelayMs`/`MaxRetries` in `doSaveCheckpoint`.
- Added comprehensive `-race` integration and recovery tests across `controller_test.go`, `pause_deterministic_test.go`, and `recovery_test.go`.

## Task Commits

Manual-commit policy in `.planning/PROJECT.md` prohibits automated `git add` / `git commit` — all verified edits remain in the working tree for user review:

1. **Task 1: Replace pendingJobs with HostFrontier + politenessTimer in Controller.Run, update DrainPolicy signature, and implement pause-freeze + retry/cooldown handling** - uncommitted (`internal/controller/controller.go`, `internal/controller/controller_test.go`)
2. **Task 2: Isolate deterministic pause tests and add Controller rate-limit, non-blocking multi-domain, retry/backoff, cooldown, and pause-freeze integration tests** - uncommitted (`internal/controller/pause_deterministic_test.go`, `internal/controller/controller_test.go`)
3. **Task 3: Add Phase 3 StatusRetrying, elapsed/future NextRetryAt, and RetryFailed reset recovery tests in recovery_test.go** - uncommitted (`internal/controller/recovery_test.go`)

## Files Created/Modified
- `internal/controller/controller.go` - `Config.DomainDelay`/`MaxRetries` + `Effective*` helpers, `HostFrontier` + `politenessTimer` CSP event loop, `pausedAt`/`shiftPausedTimers`, `handleCrawlResult` retry/cooldown/fail-fast, `scheduleDiscoveredLinks` frontier enqueueing, and `doSaveCheckpoint` config persistence + `Retrying` log telemetry
- `internal/controller/controller_test.go` - `durationPtr`, `intPtr`, updated `TestController_HandleCrawlResult_DrainPolicy`, `TestController_ConfigEffectiveDefaults`, `TestController_RatePacingAndCrawlDelay`, `TestController_NonBlockingMultiDomain`, and `TestController_RetryBackoffAndPauseFreeze`
- `internal/controller/pause_deterministic_test.go` - Explicit `DomainDelay: durationPtr(0)` isolation in `TestController_RuntimePause_DeterministicMultiWorker`
- `internal/controller/recovery_test.go` - `TestRecovery_StatusRetryingPreservedAndResumed` (`FutureNextRetryAtWaitsRemaining`, `ElapsedNextRetryAtDispatchesImmediately`) and `TestRecovery_RetryFailedResetsRetryCount`

## Decisions Made
- Clamped `politenessTimer.Reset` wait durations to a minimum of `1ms` when `PeekReady` returns a future `wakeAt`, preventing tight wakeup loops from sub-millisecond clock/timer jitter while keeping `Pause()`, `Resume()`, `CreateCheckpoint()`, and `Stop()` responsive.
- Invoked `shiftPausedTimers(time.Now())` inside `<-ctx.Done()` before draining `resultsChan` so pre-existing paused retry timestamps shift once without double-shifting newly drained retry records.
- Ensured `SetHostCooldown` still executes when `429` or `Retry-After <= 60s` exhausts `MaxRetries` (including `MaxRetries == 0`) so queued sibling URLs on the same host continue respecting domain-level cooldowns (`D-10`).

## Deviations from Plan

None - plan executed as specified (plus `TestController_ConfigEffectiveDefaults` in `controller_test.go` to directly cover `EffectiveDomainDelay` and `EffectiveMaxRetries` edge cases).

## Verification Results

All plan verification commands ran after final edits and exited `0`:
- `go test -count=1 -vet=all -race ./internal/controller -run TestController_HandleCrawlResult_DrainPolicy` — passed (`ok crawlsync/internal/controller 3.287s`)
- `go test -count=1 -race ./internal/controller -run "TestController_|TestHostFrontier_|TestBackoff_"` — passed (`ok crawlsync/internal/controller 22.056s`)
- `go vet ./...` — exited `0`
- `go test -count=1 -race ./internal/controller` — passed (`ok crawlsync/internal/controller 26.142s`)

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness
- Wave 4 (`03-05-PLAN.md`) can now wire `-domain-delay`, `-max-retries`, REST DTOs (`domain_delay_ms`, `max_retries`, `retrying`), and the embedded dashboard UI (`web/`) directly onto `Controller` and `URLManager`.
- `STATE.md`, `ROADMAP.md`, and git history were left untouched for the orchestrator / manual commit workflow.

## Self-Check: PASSED
- Verified modified files exist on disk: `internal/controller/controller.go`, `internal/controller/controller_test.go`, `internal/controller/pause_deterministic_test.go`, `internal/controller/recovery_test.go`.
- Verified `go vet ./...` exited `0` and `go test -count=1 -race ./internal/controller` passed (`ok crawlsync/internal/controller 26.142s`) after all edits.
- Verified zero stub markers (`TODO`, `FIXME`, `placeholder`, `coming soon`) in modified files and zero git commits made (`commits: 0`).

---
*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Completed: 2026-12-17*
