---
phase: 02-rfc-9309-robots-txt-compliance
plan: 02
subsystem: urlmanager
tags: [robots-txt, urlmanager, checkpoint, state-recovery, backward-compatibility, go]

# Dependency graph
requires:
  - phase: 02-rfc-9309-robots-txt-compliance
    provides: RobotsCache and FetchResult.CrawlDelay in internal/fetcher (02-01)
provides:
  - RobotsBlockedErrorPrefix ("robots.txt disallowed") and Stats.RobotsBlocked (json:"robots_blocked") tallied consistently across GetStats() and Snapshot() via tallyItemStatus
  - Backward-compatible CheckpointConfig.RespectRobots (*bool, json:"respectRobots,omitempty") keeping SchemaVersion = 1
affects: [02-03, 03-per-domain-rate-limiting-retry]

# Actuals (#2632)
actuals:
  tokens: 3592
  tasks: 2
  commits: 0
  plan_head_before: eef86102116e372fb4da06501c5f3a8251386661
  plan_head_after: eef86102116e372fb4da06501c5f3a8251386661

# Tech tracking
tech-stack:
  added: []
  patterns:
    - Shared tallyItemStatus helper invoked under RLock by both URLManager.GetStats and URLManager.Snapshot
    - Pointer-bool (*bool with omitempty) on SchemaVersion = 1 to distinguish omitted legacy v1 nil from explicit &false

key-files:
  created: []
  modified:
    - internal/urlmanager/manager.go
    - internal/urlmanager/manager_test.go
    - internal/state/checkpoint.go
    - internal/state/recovery_test.go

key-decisions:
  - "Kept URLStatus strictly at the 4 existing values (pending, in_progress, completed, failed) and derived Stats.RobotsBlocked from StatusFailed items whose ErrorMessage starts with RobotsBlockedErrorPrefix ('robots.txt disallowed') via shared tallyItemStatus."
  - "Added CheckpointConfig.RespectRobots as *bool (`json:\"respectRobots,omitempty\"`) while keeping SchemaVersion = 1 so legacy v1 checkpoints decode as nil (safe true default) while explicit &false round-trips as false."

patterns-established:
  - "StatusFailed sub-classification via RobotsBlockedErrorPrefix preserves TotalDiscovered == Pending + InProgress + Completed + Failed and automatically resets RobotsBlocked to 0 on Restore(..., RestoreOptions{RetryFailed: true})."
  - "Pointer-bool configuration fields (*bool with omitempty) preserve v1 checkpoint backward compatibility without schema version bumps."

requirements-completed:
  - POLITE-02

# Coverage metadata (#1602)
coverage:
  - id: D1
    description: "URLManager exports RobotsBlockedErrorPrefix ('robots.txt disallowed') and Stats.RobotsBlocked ('json:\"robots_blocked\"'), tallied identically in GetStats() and Snapshot() via tallyItemStatus while keeping URLStatus at 4 states and resetting on Restore(RetryFailed: true)"
    requirement: POLITE-02
    verification:
      - kind: unit
        ref: "internal/urlmanager/manager_test.go#TestURLManager_RobotsBlockedStatsAndRestore"
        status: pass
      - kind: other
        ref: "go vet ./internal/urlmanager ./internal/state"
        status: pass
    human_judgment: false
  - id: D2
    description: "CheckpointConfig defines RespectRobots *bool (`json:\"respectRobots,omitempty\"`) on SchemaVersion = 1 so omitted legacy v1 checkpoints decode as nil, explicit &false serializes and reloads as false, and Stats.RobotsBlocked survives Save/LoadWithFallback"
    requirement: POLITE-02
    verification:
      - kind: unit
        ref: "internal/state/recovery_test.go#TestRecovery_RespectRobotsCheckpointCompat"
        status: pass
      - kind: other
        ref: "go test -count=1 -race ./..."
        status: pass
    human_judgment: false

# Metrics
duration: 3min
completed: 2026-12-14
status: complete
---

# Phase 02 Plan 02: URLManager RobotsBlocked Stats & Checkpoint Compat Summary

**`URLManager` `RobotsBlockedErrorPrefix` (`"robots.txt disallowed"`) and shared `tallyItemStatus` `Stats.RobotsBlocked` accounting plus backward-compatible v1 `CheckpointConfig.RespectRobots` `*bool` persistence.**

## Performance

- **Duration:** 3 min
- **Started:** 2026-12-14T13:59:14Z
- **Completed:** 2026-12-14T14:02:01Z
- **Tasks:** 2
- **Files modified:** 4 (`internal/urlmanager/manager.go`, `internal/urlmanager/manager_test.go`, `internal/state/checkpoint.go`, `internal/state/recovery_test.go`)

## Accomplishments

- Exported `RobotsBlockedErrorPrefix = "robots.txt disallowed"` and added `RobotsBlocked int` (`json:"robots_blocked"`) to `urlmanager.Stats` while leaving `URLStatus` strictly unchanged (`StatusPending`, `StatusInProgress`, `StatusCompleted`, `StatusFailed`).
- Extracted `tallyItemStatus(stats *Stats, item *URLItem)` and shared it between `URLManager.GetStats()` and `URLManager.Snapshot()` under `m.mu.RLock()`, guaranteeing identical `Failed` and `RobotsBlocked` counts and preserving `TotalDiscovered == Pending + InProgress + Completed + Failed`.
- Added `TestURLManager_RobotsBlockedStatsAndRestore` verifying mixed failures, `GetStats()` / `Snapshot().Stats` parity, `json:"robots_blocked"` marshaling, `Restore(..., RestoreOptions{RetryFailed: false})` preservation, and `Restore(..., RestoreOptions{RetryFailed: true})` `ErrorMessage` clearing and `RobotsBlocked == 0` reset.
- Added `RespectRobots *bool` (`json:"respectRobots,omitempty"`) to `state.CheckpointConfig` while retaining `SchemaVersion = 1`, and added `TestRecovery_RespectRobotsCheckpointCompat` verifying legacy v1 `nil` unmarshaling, explicit `&false` serialization/round-trip across `Save` and `LoadWithFallback`, and `Stats.RobotsBlocked` checkpoint recovery validation.

## Task Commits

Per `.planning/PROJECT.md` and orchestrator instructions ("manual commits only — do NOT run `git commit` or `git push`"), all changes were verified and left uncommitted on the working tree:

1. **Task 1: Add RobotsBlockedErrorPrefix and Stats.RobotsBlocked accounting in URLManager (POLITE-02, D-01)** - _uncommitted_ (`internal/urlmanager/manager.go`, `internal/urlmanager/manager_test.go`)
2. **Task 2: Add CheckpointConfig.RespectRobots *bool with legacy v1 compatibility tests (D-02)** - _uncommitted_ (`internal/state/checkpoint.go`, `internal/state/recovery_test.go`)

## Files Created/Modified

- `internal/urlmanager/manager.go` - Exported `RobotsBlockedErrorPrefix`, added `Stats.RobotsBlocked`, and extracted shared `tallyItemStatus` used by `GetStats()` and `Snapshot()`.
- `internal/urlmanager/manager_test.go` - Added `TestURLManager_RobotsBlockedStatsAndRestore` covering mixed failure counts, snapshot parity, JSON encoding, and `Restore` with `RetryFailed` false/true.
- `internal/state/checkpoint.go` - Added `RespectRobots *bool` (`json:"respectRobots,omitempty"`) to `CheckpointConfig` with `SchemaVersion = 1` unchanged.
- `internal/state/recovery_test.go` - Added `boolPtr` test helper and `TestRecovery_RespectRobotsCheckpointCompat` (`LegacyV1WithoutRespectRobots`, `ExplicitFalseRoundTripsDespiteOmitempty`, `ExplicitTrueAndRobotsBlockedStatsPersist`).

## Decisions Made

- Kept `URLStatus` at its four existing states (`pending`, `in_progress`, `completed`, `failed`) and derived `Stats.RobotsBlocked` inside `tallyItemStatus` exclusively on `StatusFailed` entries carrying `RobotsBlockedErrorPrefix` (`"robots.txt disallowed"`), preserving v1 recovery validation and dashboard compatibility.
- Used `*bool` with `omitempty` on `CheckpointConfig.RespectRobots` (keeping `SchemaVersion = 1`) so omitted v1 fields decode as `nil` (allowing safe `true` defaulting in Wave 3) while explicit `&false` serializes as `"respectRobots": false`.

## Deviations from Plan

### Process & Alignment Adjustments

**1. [Project Rule] Omitted `git commit` and `STATE.md` / `ROADMAP.md` updates**
- **Reason:** `.planning/PROJECT.md` mandates manual git commits until explicit user approval, and the orchestrator manages `STATE.md` / `ROADMAP.md` centrally.
- **Impact:** All Task 1 and Task 2 production and test edits remain cleanly uncommitted on the working tree; no `git commit`, `git push`, `STATE.md`, or `ROADMAP.md` edits were performed.

---

**Total deviations:** 0 code deviations; manual-commit and central-state workflow compliance only.
**Impact on plan:** Plan executed exactly as specified with all acceptance criteria and `-race` tests passing.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness

- `internal/urlmanager` (`RobotsBlockedErrorPrefix`, `Stats.RobotsBlocked`) and `internal/state` (`CheckpointConfig.RespectRobots`) are ready for Wave 3 (`02-03`: `WorkerPool`, `Controller`, `server`, and CLI wiring).

## Self-Check: PASSED

- Files verified present on disk:
  - `internal/urlmanager/manager.go`
  - `internal/urlmanager/manager_test.go`
  - `internal/state/checkpoint.go`
  - `internal/state/recovery_test.go`
  - `.planning/phases/02-rfc-9309-robots-txt-compliance/02-02-SUMMARY.md`
- Verification commands executed after final code edit (all exited `0`):
  - `go vet ./...` — exited `0` with zero warnings.
  - `go test -v -count=1 -race ./internal/urlmanager ./internal/state`:
    - `ok  	crawlsync/internal/urlmanager	2.208s` (`TestURLManager_RobotsBlockedStatsAndRestore` PASS)
    - `ok  	crawlsync/internal/state	2.550s` (`TestRecovery_RespectRobotsCheckpointCompat` PASS across all 3 subtests)
  - `go test -count=1 -race ./...` — exited `0` across all packages:
    - `ok  	crawlsync/internal/controller	6.184s`
    - `ok  	crawlsync/internal/fetcher	4.419s`
    - `ok  	crawlsync/internal/parser	2.016s`
    - `ok  	crawlsync/internal/server	5.625s`
    - `ok  	crawlsync/internal/state	2.738s`
    - `ok  	crawlsync/internal/urlmanager	2.338s`
- Zero `git commit` / `git push` executed; `STATE.md` and `ROADMAP.md` untouched by executor.

---
*Phase: 02-rfc-9309-robots-txt-compliance*
*Completed: 2026-12-14*
