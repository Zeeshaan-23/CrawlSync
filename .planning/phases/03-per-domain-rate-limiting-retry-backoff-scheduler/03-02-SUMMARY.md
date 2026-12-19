---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
plan: 02
subsystem: urlmanager-and-state
tags: [urlmanager, state, checkpoint, recovery, retrying, rate-limit, race-safety]

# Dependency graph
requires:
  - phase: 02-rfc-9309-robots-txt-compliance
    provides: "RespectRobots *bool CheckpointConfig pattern, RobotsBlocked stats parity, and ValidateForRecovery schema rules"
provides:
  - "StatusRetrying ('retrying'), URLItem.RetryCount, deep-copied URLItem.NextRetryAt, and Stats.Retrying in internal/urlmanager"
  - "MarkRetrying, GetRetryingItems, ShiftRetryingNextRetryAt, cloneURLItem, completion error cleanup, and Restore preserve/reset rules"
  - "Backward-compatible CheckpointConfig.DomainDelayMs (*int64) and MaxRetries (*int) under SchemaVersion = 1"
  - "ValidateForRecovery support for StatusRetrying and bounds checks on DomainDelayMs, MaxRetries, and RetryCount"
affects: [03-03, 03-04, 03-05, controller, server, cli]

# Actuals (#2632)
actuals:
  tokens: 7722
  tasks: 2
  commits: 0

# Tech tracking
tech-stack:
  added: []
  patterns:
    - "Deep-copy helper cloneURLItem(item *URLItem) cloning NextRetryAt *time.Time across every read/Snapshot/Restore boundary under sync.RWMutex"
    - "Pointer CheckpointConfig fields (*int64, *int) with omitempty under SchemaVersion = 1 to distinguish omitted legacy v1 defaults from explicit 0 overrides"

key-files:
  created: []
  modified:
    - internal/urlmanager/manager.go
    - internal/urlmanager/manager_test.go
    - internal/state/checkpoint.go
    - internal/state/recovery.go
    - internal/state/recovery_test.go

key-decisions:
  - "Normalized MarkRetrying NextRetryAt timestamps to UTC and cloned *time.Time on every URLManager read/Snapshot/Restore boundary to eliminate pointer aliasing under -race"
  - "Bounded CheckpointConfig.DomainDelayMs at math.MaxInt64 / int64(time.Millisecond) in ValidateForRecovery to prevent int64 duration multiplication overflow on -resume"

patterns-established:
  - "cloneURLItem deep-copy boundary for pointer fields inside URLManager"
  - "Pointer-backed numeric config fields in CheckpointConfig for legacy v1 nil-default compatibility alongside explicit zero preservation"

requirements-completed: [SCHED-02, SCHED-03]

coverage:
  - id: D1
    description: "StatusRetrying ('retrying'), URLItem.RetryCount/NextRetryAt, Stats.Retrying, MarkRetrying, GetRetryingItems, ShiftRetryingNextRetryAt, deep-copy cloneURLItem, completion error cleanup, and Restore preserve/reset semantics"
    requirement: "SCHED-03"
    verification:
      - kind: unit
        ref: "internal/urlmanager/manager_test.go#TestURLManager_RetryingLifecycleAndIsolation"
        status: pass
      - kind: other
        ref: "go test -count=1 -race ./internal/urlmanager (exit 0)"
        status: pass
    human_judgment: false
  - id: D2
    description: "CheckpointConfig.DomainDelayMs (*int64) and MaxRetries (*int) backward-compatible SchemaVersion 1 persistence and ValidateForRecovery StatusRetrying + negative/overflow bounds validation"
    requirement: "SCHED-02"
    verification:
      - kind: unit
        ref: "internal/state/recovery_test.go#TestRecovery_RateLimitAndRetryCheckpointCompat"
        status: pass
      - kind: other
        ref: "go test -count=1 -race ./internal/state (exit 0)"
        status: pass
    human_judgment: false

duration: 4 min
completed: 2026-12-17
status: complete
---

# Phase 3 Plan 02: URLManager Retrying State & Checkpoint Compatibility Summary

**`URLManager` `StatusRetrying` lifecycle with deep-copied `NextRetryAt`, pause-shift accounting, completion error cleanup, and backward-compatible v1 checkpoint pacing/retry validation**

## Performance

- **Duration:** 4 min
- **Started:** 2026-12-17T04:31:30Z
- **Completed:** 2026-12-17T04:34:30Z
- **Tasks:** 2
- **Files modified:** 5

## Accomplishments
- Added `StatusRetrying` (`"retrying"`), `URLItem.RetryCount` (`json:"retry_count,omitempty"`), `URLItem.NextRetryAt` (`*time.Time`, `json:"next_retry_at,omitempty"`), and `Stats.Retrying` (`json:"retrying"`) tallied identically in `GetStats()` and `Snapshot()`.
- Implemented `cloneURLItem(item *URLItem)` to deep-copy `NextRetryAt` across `GetStatus`, `Snapshot`, `GetAllItems`, `GetPendingItems`, `GetRetryingItems`, `GetBySequence`, `GetFilteredURLs`, and `Restore`.
- Implemented `MarkRetrying`, `GetRetryingItems`, and `ShiftRetryingNextRetryAt`, cleared `ErrorMessage` + `NextRetryAt` in `MarkCompletedWithMetadata` (and `NextRetryAt` in `MarkInProgress` / `MarkFailed`), preserved `StatusRetrying` on `Restore`, and reset `RetryCount = 0` + `NextRetryAt = nil` when `Restore` demotes `StatusFailed` under `RetryFailed: true`.
- Added `CheckpointConfig.DomainDelayMs *int64` (`json:"domainDelayMs,omitempty"`) and `CheckpointConfig.MaxRetries *int` (`json:"maxRetries,omitempty"`) under `SchemaVersion = 1`, plus `ValidateForRecovery` support for `StatusRetrying` and rejection of negative or `time.Duration`-overflowing bounds.

## Task Commits

Changes remain uncommitted in the working tree per project manual-commit policy (`PROJECT.md` / `03-02` dispatch constraint).

1. **Task 1: Add StatusRetrying, retry metadata, deep-copy isolation, pause shifting, and Restore rules to URLManager** - uncommitted (`internal/urlmanager/manager.go`, `internal/urlmanager/manager_test.go`)
2. **Task 2: Add CheckpointConfig.DomainDelayMs/MaxRetries pointers and StatusRetrying/bounds validation in internal/state** - uncommitted (`internal/state/checkpoint.go`, `internal/state/recovery.go`, `internal/state/recovery_test.go`)

## Files Created/Modified
- `internal/urlmanager/manager.go` - Added `StatusRetrying`, `URLItem.RetryCount`/`NextRetryAt`, `Stats.Retrying`, `cloneURLItem`, `MarkRetrying`, `GetRetryingItems`, `ShiftRetryingNextRetryAt`, completion/transition cleanup, and `Restore` rules.
- `internal/urlmanager/manager_test.go` - Added `TestURLManager_RetryingLifecycleAndIsolation` verifying `Stats.Retrying` parity, `-race` `NextRetryAt` pointer isolation across all getters/shifters, `ShiftRetryingNextRetryAt`, `MarkCompletedWithMetadata` cleanup, and `Restore` preserve/reset behavior.
- `internal/state/checkpoint.go` - Added pointer-backed `DomainDelayMs *int64` and `MaxRetries *int` fields to `CheckpointConfig` under `SchemaVersion = 1`.
- `internal/state/recovery.go` - Updated `ValidateForRecovery` to accept `urlmanager.StatusRetrying` and reject negative or `time.Duration`-overflowing `DomainDelayMs`, negative `MaxRetries`, and negative `RetryCount`.
- `internal/state/recovery_test.go` - Added `TestRecovery_RateLimitAndRetryCheckpointCompat` verifying legacy v1 nil compatibility, explicit `0` round-trip serialization, `StatusRetrying` recovery/SSRF/same-domain enforcement, and bounds rejection + `LoadWithFallback` quarantine.

## Verification Results

All plan verification commands ran after final edits and passed cleanly:
- `go vet ./internal/urlmanager ./internal/state` — exit code `0`
- `go test -count=1 -race ./internal/urlmanager` — exit code `0` (`ok crawlsync/internal/urlmanager 2.123s`)
- `go test -count=1 -race ./internal/state` — exit code `0` (`ok crawlsync/internal/state 2.755s`)

## Decisions Made
- Normalized `MarkRetrying` `NextRetryAt` to UTC and deep-copied `*time.Time` in `cloneURLItem` across every `URLManager` read/Restore boundary so concurrent readers/shifters cannot share mutable pointer state under `-race`.
- Capped `CheckpointConfig.DomainDelayMs` at `math.MaxInt64 / int64(time.Millisecond)` in `ValidateForRecovery` to prevent `time.Duration` multiplication overflow during `-resume`.

## Deviations from Plan

None - plan executed exactly as written (with commits omitted per manual-commit dispatch directive).

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness
- `internal/urlmanager` and `internal/state` contracts for `StatusRetrying`, retry metadata, deep-copy isolation, pause-shifting, and v1-compatible `DomainDelayMs`/`MaxRetries` checkpoints are ready for Wave 2/3 controller and server wiring (`03-03`, `03-04`, `03-05`).
- `STATE.md` and `ROADMAP.md` were left untouched for the orchestrator's post-wave tracking update.

## Self-Check: PASSED
- Verified files exist on disk: `internal/urlmanager/manager.go`, `internal/urlmanager/manager_test.go`, `internal/state/checkpoint.go`, `internal/state/recovery.go`, `internal/state/recovery_test.go`.
- Verified `go vet ./internal/urlmanager ./internal/state`, `go test -count=1 -race ./internal/urlmanager`, and `go test -count=1 -race ./internal/state` all exited `0` after final edits.

---
*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Completed: 2026-12-17*
