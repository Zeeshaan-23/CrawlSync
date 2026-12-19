---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
plan: 03
subsystem: controller
tags: [rate-limiting, backoff, host-frontier, scheduler, golang.org/x/time/rate, container/heap, math/rand/v2]

# Dependency graph
requires:
  - phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
    plan: 01
    provides: "golang.org/x/time/rate v0.16.0 dependency and FetchResult.Retryable, RetryAfter, HasRetryAfter fields"
provides:
  - "BackoffPolicy with overflow-safe full-jitter exponential backoff (base=1s, max=60s) and ExceedsMax (>60s) detection"
  - "WorkerPool Job.RetryCount and CrawlResult.RetryCount, Retryable, RetryAfter, HasRetryAfter non-blocking propagation"
  - "Single-owner HostFrontier scheduler with normalized u.Host keys, round-robin readyHosts, delayedHostHeap, retryMinHeap, non-consuming PeekReady, ConfirmDispatched, ObserveCrawlDelay, SetHostCooldown, ShiftBackoffs, and bounded idle eviction"
affects: [03-04-controller-integration, 03-05-server-cli-ui, 04-storage-abstraction]

# Actuals
actuals:
  tokens: 10042
  tasks: 3
  commits: 0

# Tech tracking
tech-stack:
  added: []
  patterns:
    - "Non-consuming rate.Limiter.TokensAt + math.Ceil durationToOneToken in PeekReady, reserving AllowN(now, 1) strictly for ConfirmDispatched"
    - "Per-host round-robin dispatch with FIFO pending slice (compacted on head advance) and container/heap retryMinHeap / delayedHostHeap"
    - "Normalized scheme-agnostic u.Host keys stripping :80/:443 while preserving non-default ports"

key-files:
  created:
    - internal/controller/backoff.go
    - internal/controller/backoff_test.go
    - internal/controller/frontier.go
    - internal/controller/frontier_test.go
  modified:
    - internal/controller/worker.go

key-decisions:
  - "Use burst = min(workerCount, 3) clamped to [1, 3] in NewHostFrontier so 1-worker runs pace strictly at 1/effectiveDelay while multi-worker crawls allow brief 2-3 request bursts"
  - "Preserve existing readyHosts slice order across ShiftBackoffs rather than iterating Go map keys so round-robin fairness stays deterministic across Pause/Resume"
  - "Use head-index compaction on per-host pending slices and bound idle non-cooling hosts at defaultMaxTrackedHosts=4096"

patterns-established:
  - "PeekReady/ConfirmDispatched split passes fromRetry explicitly so wall-clock advances between peek and dispatch never pop the wrong sub-queue"
  - "Evict only idle, non-cooling hosts (!hasWork() && !now.Before(cooldownUntil)) above defaultMaxTrackedHosts"

requirements-completed:
  - SCHED-01
  - SCHED-02
  - SCHED-03

coverage:
  - id: D1
    description: "BackoffPolicy full-jitter exponential delay [0, min(60s, 1s * 2^attempt)] without overflow and Retry-After > 60s ExceedsMax detection"
    requirement: SCHED-03
    verification:
      - kind: unit
        ref: "internal/controller/backoff_test.go#TestBackoff_FullJitterBounds,TestBackoff_RetryAfterThreshold"
        status: pass
    human_judgment: false
  - id: D2
    description: "WorkerPool forwards Job.RetryCount and FetchResult Retryable/RetryAfter/HasRetryAfter onto CrawlResult without sleeping"
    requirement: SCHED-03
    verification:
      - kind: unit
        ref: "internal/controller/backoff_test.go#TestBackoff_WorkerMetadataForwarding"
        status: pass
    human_judgment: false
  - id: D3
    description: "HostFrontier round-robin multi-host scheduling, FIFO per host, non-consuming PeekReady, ConfirmDispatched sub-queue & token accounting, rate.Limiter + CrawlDelay composition, cooldown vs per-URL retry isolation, ShiftBackoffs, and bounded idle eviction"
    requirement: SCHED-01
    verification:
      - kind: unit
        ref: "internal/controller/frontier_test.go#TestHostFrontier_HostKeyNormalization,TestHostFrontier_RoundRobinAndFIFOWithinHost,TestHostFrontier_PeekReadyDoesNotConsumeTokens,TestHostFrontier_RateLimitingAndCrawlDelay,TestHostFrontier_HostCooldownVsPerURLRetry,TestHostFrontier_ConfirmDispatchedWallClockAdvance,TestHostFrontier_ShiftBackoffsAndIdleEviction"
        status: pass
    human_judgment: false
  - id: D4
    description: "Per-domain token-bucket rate pacing across 1-20 workers with 500ms default and max(userDelay, crawlDelay) composition"
    requirement: SCHED-02
    verification:
      - kind: unit
        ref: "internal/controller/frontier_test.go#TestHostFrontier_RateLimitingAndCrawlDelay"
        status: pass
    human_judgment: false

# Metrics
duration: 4 min
completed: 2026-12-17
status: complete
---

# Phase 03 Plan 03: BackoffPolicy, Worker Retry Metadata & HostFrontier Scheduler Summary

**Overflow-safe full-jitter `BackoffPolicy`, non-blocking `WorkerPool` retry metadata forwarding, and single-owner `HostFrontier` scheduler backed by `golang.org/x/time/rate` and `container/heap`**

## Performance

- **Duration:** ~4 min
- **Started:** 2026-12-17T04:46:56Z
- **Completed:** 2026-12-17T04:50:20Z
- **Tasks:** 3
- **Files modified:** 5 (4 created, 1 modified)

## Accomplishments
- Implemented `internal/controller/backoff.go` exporting `DefaultDomainDelay` (`500ms`), `DefaultMaxRetries` (`3`), `DefaultBackoffBase` (`1s`), `DefaultBackoffMax` (`60s`), `BackoffPolicy`, and `DefaultBackoffPolicy()` using `math/rand/v2` with overflow-safe doubling and `ExceedsMax` (`Retry-After > 60s`) detection.
- Updated `internal/controller/worker.go` to carry `RetryCount` on `Job` and `RetryCount`, `Retryable`, `RetryAfter`, and `HasRetryAfter` on `CrawlResult`, copying them directly from `FetchResult` in `processJob` without sleeping inside workers.
- Implemented `internal/controller/frontier.go` (`HostFrontier`, `NewHostFrontier`, `normalizeHostKey`, `durationToOneToken`, `PeekReady`, `ConfirmDispatched`, `Enqueue`, `ScheduleRetry`, `ObserveCrawlDelay`, `SetHostCooldown`, `ShiftBackoffs`, `Len`) using non-consuming `TokensAt` checks, `AllowN` strictly in `ConfirmDispatched`, `fromRetry` sub-queue matching, round-robin `readyHosts` rotation, `container/heap` retry/delayed heaps, and `4096`-host idle non-cooling eviction.
- Added comprehensive deterministic simulated-clock and boundary tests in `internal/controller/backoff_test.go` and `internal/controller/frontier_test.go`.

## Task Commits

Manual-commit policy in `.planning/PROJECT.md` prohibits automated `git add` / `git commit` — all verified edits remain in the working tree for user review:

1. **Task 1: BackoffPolicy + WorkerPool retry metadata forwarding** - uncommitted (working tree: `internal/controller/backoff.go`, `internal/controller/backoff_test.go`, `internal/controller/worker.go`)
2. **Task 2: Single-owner HostFrontier scheduler** - uncommitted (working tree: `internal/controller/frontier.go`)
3. **Task 3: Deterministic HostFrontier unit tests** - uncommitted (working tree: `internal/controller/frontier_test.go`)

## Files Created/Modified
- `internal/controller/backoff.go` - `DefaultDomainDelay`, `DefaultMaxRetries`, `DefaultBackoffBase`, `DefaultBackoffMax`, `BackoffPolicy.FullJitter`, `BackoffPolicy.ExceedsMax`, `DefaultBackoffPolicy`
- `internal/controller/backoff_test.go` - `TestBackoff_FullJitterBounds`, `TestBackoff_RetryAfterThreshold`, `TestBackoff_WorkerMetadataForwarding`
- `internal/controller/worker.go` - `Job.RetryCount` and `CrawlResult.RetryCount`/`Retryable`/`RetryAfter`/`HasRetryAfter` propagation in `processJob`
- `internal/controller/frontier.go` - `HostFrontier` single-owner per-host scheduler, normalized host keys, rate limiters, retry/delayed heaps, pause backoff shifting, and bounded idle eviction
- `internal/controller/frontier_test.go` - 7 deterministic simulated-clock test functions covering normalization, round-robin/FIFO, non-consuming `PeekReady`, rate pacing & `CrawlDelay`, cooldown vs per-URL retry isolation, wall-clock advance between `PeekReady` and `ConfirmDispatched`, `ShiftBackoffs`, heap promotion past re-pushed entries, float64 precision guard, and idle eviction

## Decisions Made
- Clamped per-host `rate.Limiter` burst to `min(workerCount, 3)` within `[1, 3]` (`NewHostFrontier`) so 1-worker crawls pace strictly at `1 / effectiveDelay` while multi-worker crawls allow small bursts.
- Preserved `readyHosts` slice ordering across `ShiftBackoffs` rather than rebuilding from Go map iteration order so round-robin fairness stays deterministic across `Pause()` / `Resume()`.
- Kept `evictIdleHosts` strictly bounded to hosts with zero pending jobs, zero retrying jobs, and expired cooldowns (`!now.Before(cooldownUntil)`), protecting active and cooling hosts from eviction.

## Deviations from Plan

None - plan executed as specified (plus `TestBackoff_WorkerMetadataForwarding` in `backoff_test.go` to directly cover `WorkerPool.processJob` retry metadata forwarding under `-race`).

## Verification Results

- `go vet ./internal/controller` — exited 0
- `go test -count=1 -race ./internal/controller -run "TestBackoff_"` — passed (`ok crawlsync/internal/controller 3.199s`)
- `go test -count=1 -race ./internal/controller -run "TestHostFrontier_|TestBackoff_"` — passed (`ok crawlsync/internal/controller 4.241s`)
- `go test -count=1 -race ./internal/controller` — passed (`ok crawlsync/internal/controller 5.457s`)

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness
- Wave 3 (`03-04-PLAN.md`) can now wire `HostFrontier`, `BackoffPolicy`, and `politenessTimer` directly into `Controller.Run` and `handleCrawlResult`.

## Self-Check: PASSED
- Verified files exist on disk: `internal/controller/backoff.go`, `internal/controller/backoff_test.go`, `internal/controller/worker.go`, `internal/controller/frontier.go`, `internal/controller/frontier_test.go`.
- Verified `go vet ./internal/controller` and `go test -count=1 -race ./internal/controller` exit 0 after final edits.
- Verified `STATE.md`, `ROADMAP.md`, and git history were not modified by this plan execution (`commits: 0`, manual commit rule respected).

---
*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Completed: 2026-12-17*
