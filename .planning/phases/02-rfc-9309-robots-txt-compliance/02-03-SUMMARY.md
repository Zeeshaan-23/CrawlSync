---
phase: 02-rfc-9309-robots-txt-compliance
plan: 03
subsystem: controller
tags: [robots-txt, rfc-9309, controller, worker-pool, crawl-delay, checkpoint, go]

# Dependency graph
requires:
  - phase: 02-rfc-9309-robots-txt-compliance
    provides: RobotsCache (NewRobotsCache, Check, Close) and (*Fetcher).Transport() from 02-01; RobotsBlockedErrorPrefix, Stats.RobotsBlocked, and CheckpointConfig.RespectRobots from 02-02
provides:
  - Config.RespectRobots (*bool) and (Config).EffectiveRespectRobots() bool defaulting true when nil
  - Controller RobotsCache lifecycle (shared Fetcher.Transport() and AllowLocal, Close() on <-ctx.Done() before wg.Wait() and via post-lock defer)
  - WorkerPool.SetRobotsPolicy, CrawlResult.CrawlDelay (`json:"crawl_delay,omitempty"`), and pre-fetch RobotsCache.Check enforcement in WorkerPool.processJob without sleeping
  - CheckpointConfig.RespectRobots persistence and RobotsBlocked log telemetry in Controller.doSaveCheckpoint
affects: [02-04, 02-05, 03-per-domain-rate-limiting-retry]

# Actuals (#2632)
actuals:
  tokens: 5788
  tasks: 2
  commits: 0
  plan_head_before: eef86102116e372fb4da06501c5f3a8251386661
  plan_head_after: eef86102116e372fb4da06501c5f3a8251386661

# Tech tracking
tech-stack:
  added: []
  patterns:
    - Pre-fetch worker-side RobotsCache.Check before Fetcher.Fetch keeping network I/O off Controller.Run CSP loop
    - Immediate RobotsCache.Close() on <-ctx.Done() prior to close(jobsChan) and c.wg.Wait()
    - Context-cancellation pass-through from RobotsCache.Check into IsInterruptedError to preserve in_progress URLs

key-files:
  created: []
  modified:
    - internal/controller/worker.go
    - internal/controller/controller.go
    - internal/controller/controller_test.go

key-decisions:
  - "Added SetRobotsPolicy(*fetcher.RobotsCache, bool) on WorkerPool rather than altering NewWorkerPool's 4-argument signature, keeping existing callers backward-compatible."
  - "Registered defer c.robotsCache.Close() in Controller.Run strictly after c.started/StateStopped validation so concurrent rejected Run() calls (ErrAlreadyStarted) never cancel the active controller's RobotsCache."
  - "Populated res.CrawlDelay from decision.CrawlDelay prior to disallow return and preserved FetchResult.CrawlDelay fallback after Fetcher.Fetch without sleeping in workers."

patterns-established:
  - "Pointer-bool Config.RespectRobots resolved via EffectiveRespectRobots() in NewController and doSaveCheckpoint"
  - "Direct CrawlDelay propagation on CrawlResult for Phase 3 HostFrontier consumption"

requirements-completed:
  - POLITE-01
  - POLITE-02

# Coverage metadata (#1602)
coverage:
  - id: D1
    description: "WorkerPool.processJob enforces pre-fetch RobotsCache.Check before Fetcher.Fetch, marks disallowed/5xx URLs with urlmanager.RobotsBlockedErrorPrefix without disk writes, propagates bounded CrawlDelay without sleeping, and preserves context.Canceled for IsInterruptedError"
    requirement: POLITE-01
    verification:
      - kind: unit
        ref: "internal/controller/controller_test.go#TestController_RobotsCompliance"
        status: pass
      - kind: unit
        ref: "internal/controller/controller_test.go#TestController_RobotsCancellationPreservesInProgress"
        status: pass
    human_judgment: false
  - id: D2
    description: "Controller defaults EffectiveRespectRobots() to true, shares Fetcher.Transport() with RobotsCache, closes RobotsCache before wg.Wait() on <-ctx.Done() and in defer cleanup, persists RespectRobots in checkpoints, and passes full-repo go vet + -race suite"
    requirement: POLITE-02
    verification:
      - kind: unit
        ref: "internal/controller/controller_test.go#TestController_RobotsCompliance"
        status: pass
      - kind: unit
        ref: "internal/controller/controller_test.go#TestController_RobotsCancellationPreservesInProgress"
        status: pass
      - kind: other
        ref: "go vet ./... && go test -count=1 -race ./..."
        status: pass
    human_judgment: false

# Metrics
duration: 3min
completed: 2026-12-14
status: complete
---

# Phase 02 Plan 03: Controller & WorkerPool robots.txt Integration Summary

**Pre-fetch `RobotsCache` enforcement in `WorkerPool.processJob` with zero-sleep `CrawlDelay` propagation, `Controller` lifecycle/cancellation wiring (`RobotsCache.Close()` before `wg.Wait()`), and checkpoint `RespectRobots` persistence.**

## Performance

- **Duration:** 3 min
- **Started:** 2026-12-14T14:02:49Z
- **Completed:** 2026-12-14T14:06:03Z
- **Tasks:** 2
- **Files modified:** 3 (`internal/controller/worker.go`, `internal/controller/controller.go`, `internal/controller/controller_test.go`)

## Accomplishments

- Extended `CrawlResult` with `CrawlDelay time.Duration` (`json:"crawl_delay,omitempty"`) and `WorkerPool` with `SetRobotsPolicy(*fetcher.RobotsCache, bool)` while keeping `NewWorkerPool`'s 4-argument signature backward-compatible.
- Wired `wp.robotsCache.Check(ctx, job.URL)` at the start of `WorkerPool.processJob` prior to `wp.fetcher.Fetch(ctx, job.URL)`:
  - Preserves caller/shutdown `context.Canceled` verbatim so `IsInterruptedError` keeps interrupted jobs `in_progress`.
  - Populates `res.CrawlDelay` from `decision.CrawlDelay` (with post-fetch `fetchRes.CrawlDelay` fallback) without sleeping inside worker goroutines.
  - Rejects disallowed or `5xx` fail-closed hosts immediately without invoking `Fetcher.Fetch` or writing to disk, prefixing `res.Error` with `urlmanager.RobotsBlockedErrorPrefix`.
- Added `Config.RespectRobots *bool` and `(Config).EffectiveRespectRobots() bool` (defaulting `true` when `nil`) in `internal/controller/controller.go`, initialized `fetcher.NewRobotsCache` sharing `f.Transport()` and `cfg.AllowLocal`, closed `c.robotsCache` immediately on `<-ctx.Done()` before `close(jobsChan)`/`c.wg.Wait()` and via `defer`, and persisted `RespectRobots` + `RobotsBlocked` log counts in `doSaveCheckpoint`.
- Updated `TestController_MaxPages_SeedOnly` (`RespectRobots: boolPtr(false)`) and added `TestController_RobotsCompliance` (`DefaultBlocked`, `ExplicitOptOut`, `FiveXXFailClosed`, `CrawlDelayPropagation`) and `TestController_RobotsCancellationPreservesInProgress` in `internal/controller/controller_test.go`.

## Task Commits

Per `.planning/PROJECT.md` and orchestrator instructions ("manual commits only — do NOT run `git commit` or `git push`"), all changes were verified and left uncommitted on the working tree:

1. **Task 1: Enforce pre-fetch RobotsCache checks in WorkerPool.processJob and wire Controller lifecycle & checkpointing** - _uncommitted_ (`internal/controller/worker.go`, `internal/controller/controller.go`)
2. **Task 2: Update MaxPages seed-only expectation and add Controller robots.txt compliance tests** - _uncommitted_ (`internal/controller/controller_test.go`)

## Files Created/Modified

- `internal/controller/worker.go` - Added `CrawlResult.CrawlDelay`, `WorkerPool.robotsCache`/`respectRobots`, `SetRobotsPolicy`, and pre-fetch `RobotsCache.Check` enforcement in `processJob`.
- `internal/controller/controller.go` - Added `Config.RespectRobots`, `EffectiveRespectRobots()`, `RobotsCache` setup sharing `f.Transport()`, immediate `Close()` before `wg.Wait()` on `<-ctx.Done()` plus post-lock `defer`, and `RespectRobots` / `RobotsBlocked` checkpoint handling.
- `internal/controller/controller_test.go` - Added `boolPtr`, isolated `TestController_MaxPages_SeedOnly` with `RespectRobots: boolPtr(false)`, and added `TestController_RobotsCompliance` and `TestController_RobotsCancellationPreservesInProgress`.

## Decisions Made

- Registered `defer c.robotsCache.Close()` in `Controller.Run` after `c.started` / `StateStopped` validation so rejected concurrent `Run()` calls returning `ErrAlreadyStarted` do not close the running controller's `RobotsCache`.
- Kept `NewWorkerPool`'s 4-parameter signature unchanged and introduced `(*WorkerPool).SetRobotsPolicy` so any existing callers remain unaffected.

## Deviations from Plan

### Process & Alignment Adjustments

**1. [Project Rule] Omitted `git commit`, `git push`, and `STATE.md` / `ROADMAP.md` updates**
- **Reason:** `.planning/PROJECT.md` mandates manual git commits until explicit user approval, and the orchestrator updates `STATE.md` and `ROADMAP.md` centrally.
- **Impact:** All Task 1 and Task 2 production and test edits remain cleanly uncommitted on the working tree; no `git commit`, `git push`, `STATE.md`, or `ROADMAP.md` edits were performed.

---

**Total deviations:** 0 code deviations; manual-commit and central-state workflow compliance only.
**Impact on plan:** Plan executed exactly as specified with all acceptance criteria, `go vet ./...`, and `go test -count=1 -race ./...` passing.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness

- `internal/controller` now enforces `robots.txt` policies safely by default, propagates capped `CrawlDelay`, handles `Stop()`/`cancel()` cleanly without blocking on hung `/robots.txt` fetches, and records `RespectRobots` + `RobotsBlocked` in checkpoints.
- Ready for remaining Phase 2 plans (`02-04`: `internal/server` DTOs/service/handlers and `cmd/crawlsync/main.go` `-ignore-robots` CLI wiring; `02-05`: mock-site `/robots.txt` and `scripts/run_e2e_mock.py` E2E validation).

## Self-Check: PASSED

- Files verified present on disk:
  - `internal/controller/worker.go`
  - `internal/controller/controller.go`
  - `internal/controller/controller_test.go`
  - `.planning/phases/02-rfc-9309-robots-txt-compliance/02-03-SUMMARY.md`
- Verification commands executed after final code edit (all exited `0`):
  - `go vet ./...` — exited `0` with zero warnings.
  - `go test -v -count=1 -race ./internal/controller` — `ok  	crawlsync/internal/controller	5.312s` (all tests including `TestController_MaxPages_SeedOnly`, `TestController_RobotsCompliance/*`, `TestController_RobotsCancellationPreservesInProgress`, `TestController_ActiveDownloadCancellation`, `TestController_ConcurrentRunRejected`, `TestController_RuntimePause_DeterministicMultiWorker`, and `TestRecovery_*` PASS with zero data races).
  - `go test -count=1 -race ./...` — exited `0` across all packages:
    - `ok  	crawlsync/internal/controller	6.117s`
    - `ok  	crawlsync/internal/fetcher	4.674s`
    - `ok  	crawlsync/internal/parser	1.799s`
    - `ok  	crawlsync/internal/server	9.867s`
    - `ok  	crawlsync/internal/state	2.570s`
    - `ok  	crawlsync/internal/urlmanager	2.200s`
- Zero `git commit` / `git push` executed; `STATE.md` and `ROADMAP.md` untouched by executor.

---
*Phase: 02-rfc-9309-robots-txt-compliance*
*Completed: 2026-12-14*
