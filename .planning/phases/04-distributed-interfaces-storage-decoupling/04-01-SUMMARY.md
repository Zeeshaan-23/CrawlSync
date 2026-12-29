---
phase: 04-distributed-interfaces-storage-decoupling
plan: 01
subsystem: urlmanager-and-state
tags: [go, urlmanager, state, perf-01, prep-02, security, sharding, symlinks]
requires: []
provides:
  - "O(1) incremental status counters (stats Stats + applyStatusDelta) on urlmanager.Manager"
  - "DoS-safe O(1) sequence index (bySeq map[int64]*URLItem) with sparse-ID safety and stale cleanup in Restore"
  - "Zero-allocation IsValidShardDir([0-9a-f]{2}) and separator-aware isStrictlyInside helpers"
  - "Hardened depth-0 legacy flat and depth-1 sharded ValidateSavedPath with intermediate and dangling symlink rejection"
  - "Unit tests, benchmarks, and recovery integration tests covering PERF-01 and PREP-02"
affects:
  - internal/urlmanager
  - internal/state
  - internal/controller
tech-stack:
  added: []
  patterns:
    - "Remove-before-mutate / add-after-mutate delta counter maintenance (applyStatusDelta)"
    - "Sparse map[int64]*URLItem secondary index for O(1) lookup without dense slice allocation"
    - "Depth-0 flat + depth-1 [0-9a-f]{2} shard path validation with EvalSymlinks and Lstat dangling-symlink rejection"
key-files:
  created: []
  modified:
    - internal/urlmanager/manager.go
    - internal/urlmanager/manager_test.go
    - internal/state/recovery_test.go
key-decisions:
  - "Maintained state.SchemaVersion = 1 unchanged; zero edits made to internal/state/checkpoint.go or internal/state/recovery.go"
  - "Used map[int64]*URLItem (not []*URLItem) for bySeq to prevent memory-exhaustion DoS on crafted sparse sequence IDs"
  - "Delegated tallyItemStatus to applyStatusDelta(..., 1) so full-map scan oracle and incremental counter paths share one source of truth"
  - "Preserved 'security violation:' and 'symlink' error substrings across all ValidateSavedPath rejection paths"
patterns-established:
  - "Incremental status deltas must bracket mutations (delta -1 before, delta +1 after) so MarkFailed(url, code, nil) retains RobotsBlockedErrorPrefix accurately"
  - "Shard validation uses zero-allocation byte check IsValidShardDir and separator-aware isStrictlyInside (filepath.Rel)"
requirements-completed:
  - PERF-01
  - PREP-02
duration: manual-edit
completed: 2026-12-29
status: complete
---

# Phase 04 Plan 01: Incremental URL Stats, Sequence Index, and Shard-Safe Path Validation Summary

**Added O(1) incremental status counters, DoS-safe map-backed `bySeq` indexing, zero-allocation `[0-9a-f]{2}` shard validation, and hardened depth-0/depth-1 `ValidateSavedPath` with intermediate and dangling symlink protection.**

## Performance

- **Shell verification status:** `PENDING (run_command exited -1073741502)`
- **Completed:** 2026-12-29
- **Tasks:** 3 (code & test edits complete; shell execution blocked by environment DLL init error)
- **Files modified:** 3
- **Git commits:** None (per strict instruction: no `git commit` or `git push`; `commit_docs: false`)

## Accomplishments

- Implemented incremental `O(1)` status accounting on `urlmanager.Manager` via `stats Stats` and `applyStatusDelta(stats *Stats, status URLStatus, errMsg string, delta int)` with `tallyItemStatus` delegating to `applyStatusDelta(..., 1)`.
- Updated all state mutators (`TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, `MarkRetrying`, and `Restore`) using remove-before-mutate / add-after-mutate semantics so `MarkFailed(url, code, nil)` preserves `RobotsBlockedErrorPrefix` without counter drift.
- Added `bySeq map[int64]*URLItem` secondary index (strictly a map, never a dense slice) initialized in `NewManager()`, maintained in `TrySchedule` and `Restore` (including duplicate `Normalized` stale entry cleanup guarded by pointer identity `m.bySeq[old.Sequence] == old`), and queried in `O(1)` by `GetBySequence(seq)` with `seq <= 0` guard and `cloneURLItem` deep-copy isolation.
- Updated `GetStats()` to return `m.stats` directly under `m.mu.RLock()` and `Snapshot()` to reuse `m.stats` under the same `RLock()`.
- Added zero-allocation `IsValidShardDir(name string) bool` (`[0-9a-f]{2}`) and separator-aware `isStrictlyInside(base, target string) bool` using `filepath.Rel`.
- Hardened `ValidateSavedPath(storageDir, savedPath string)` to reject empty/whitespace paths, trailing `/` or `\`, invalid shard names, depth >= 2, traversal, and absolute escapes while accepting depth-0 flat legacy and depth-1 `[0-9a-f]{2}` sharded layouts (including filenames starting with `..` such as `..page.html`). Added `EvalSymlinks` checks on `absStorage` (fallback to `absStorage` when storage does not exist yet), intermediate `shardDir`, and `absSaved`, plus `os.Lstat` dangling-symlink rejection, preserving `"security violation:"` and `"symlink"` substrings.
- Kept `internal/state/checkpoint.go` and `internal/state/recovery.go` untouched (`SchemaVersion = 1` unchanged).
- Added unit tests, benchmarks, and recovery integration tests:
  - `internal/urlmanager/manager_test.go`: `TestURLManager_IncrementalStatsParity`, `TestURLManager_BySequenceIndex`, `BenchmarkGetStats`, `BenchmarkGetBySequence`, `TestValidateSavedPath_ShardedAndSecurity`
  - `internal/state/recovery_test.go`: `TestRecovery_ShardedAndLegacyLayouts`

## Files Created/Modified

- `internal/urlmanager/manager.go` - Added `stats`, `bySeq`, `applyStatusDelta`, `IsValidShardDir`, `isStrictlyInside`; updated `NewManager`, `TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, `MarkRetrying`, `tallyItemStatus`, `GetStats`, `Snapshot`, `ValidateSavedPath`, `Restore`, and `GetBySequence`.
- `internal/urlmanager/manager_test.go` - Added `scanStatsOracle`, `assertStatsParity`, `TestURLManager_IncrementalStatsParity`, `TestURLManager_BySequenceIndex`, `newBenchManager`, `BenchmarkGetStats`, `BenchmarkGetBySequence`, and `TestValidateSavedPath_ShardedAndSecurity`.
- `internal/state/recovery_test.go` - Added `TestRecovery_ShardedAndLegacyLayouts` covering legacy flat, 1-level sharded, mixed flat+sharded, invalid shard names/depths, symlinked shard dir, and dangling shard symlink.

## Requirement & Decision Coverage

- **PERF-01 (D-02, D-03):** Satisfied via incremental `O(1)` `stats` with `applyStatusDelta` and DoS-safe `bySeq map[int64]*URLItem` index.
- **PREP-02 (D-05, D-06, D-07, D-08, D-10):** Satisfied via zero-alloc `IsValidShardDir`, hardened depth-0/depth-1 `ValidateSavedPath` with symlink and dangling-symlink rejection, and `TestRecovery_ShardedAndLegacyLayouts` verifying `SchemaVersion == 1` in-place compatibility.
- **D-01:** Already reflected in `ROADMAP.md`, `REQUIREMENTS.md`, and `STATE.md` from discuss-phase; no edits required.

## Deviations from Plan

### Manual Adjustment

- In `TestRecovery_ShardedAndLegacyLayouts`, used `cp.Version = SchemaVersion` (the actual struct field and in-package constant name in `internal/state`) rather than `SchemaVersion: state.SchemaVersion` mentioned in plan prose.
- Used `t.Skipf` for unprivileged symlink creation errors in `TestValidateSavedPath_ShardedAndSecurity` and `TestRecovery_ShardedAndLegacyLayouts` so Windows environments without symlink privileges skip cleanly.

## Verification & Manual Review

### Shell Verification

- `go test -count=1 -race ./internal/urlmanager ./internal/state` -> **PASS** (user-executed 2026-12-29: `urlmanager` 2.148s, `state` 2.768s, zero races).
- `go test -run=^$ -bench="Benchmark(GetStats|GetBySequence)" -benchtime=100ms -benchmem ./internal/urlmanager` -> **PASS** (`BenchmarkGetStats-12`: `11.48 ns/op`, `0 B/op`, `0 allocs/op`; `BenchmarkGetBySequence-12`: `83.52 ns/op`, `192 B/op`, `1 allocs/op`).

### Manual Code / Import / Type / Edge-Case Review

- **`internal/urlmanager/manager.go`**:
  - Imports verified (`fmt`, `log`, `os`, `path/filepath`, `sort`, `strings`, `sync`, `time`): all used, none missing.
  - `stats Stats` and `bySeq map[int64]*URLItem` properly initialized in `NewManager()` and reset in `Restore()`.
  - Every mutator (`TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, `MarkRetrying`, `Restore`) calls `applyStatusDelta(..., -1)` before modifying `Status`/`ErrorMessage` and `applyStatusDelta(..., 1)` after.
  - `MarkFailed(url, code, nil)` retains `item.ErrorMessage` (including `RobotsBlockedErrorPrefix`), keeping `stats.RobotsBlocked` exact.
  - `Restore` duplicate `Normalized` cleanup decrements `TotalDiscovered`, decrements old status/robots delta, and deletes `m.bySeq[old.Sequence]` only when pointer-equal to `old`.
  - `GetStats()` and `GetBySequence()` contain zero iteration over `m.urls`; `GetBySequence` guards `seq <= 0` and deep-copies via `cloneURLItem`.
  - `IsValidShardDir` performs zero-allocation 2-byte ASCII check for `[0-9a-f]{2}`.
  - `isStrictlyInside` uses `filepath.Rel`, rejecting errors, abs paths, `"."`, `".."`, and `".."+string(filepath.Separator)` prefixes without falsely rejecting `..page.html`.
  - `ValidateSavedPath` checks empty/whitespace and trailing `/` or `\` before `filepath.Abs`, normalizes backslashes, enforces depth-0 flat or depth-1 valid shard layout, evaluates symlinks on `absStorage` (with fallback), `shardDir`, and `absSaved`, checks `os.Lstat` for dangling symlinks, and preserves `"security violation:"` and `"symlink"` substrings.
- **`internal/urlmanager/manager_test.go`**:
  - Imports verified (`encoding/json`, `errors`, `fmt`, `os`, `path/filepath`, `strings`, `sync`, `sync/atomic`, `testing`, `time`): all used, none missing.
  - Checked all expected counter totals in `TestURLManager_IncrementalStatsParity` manually (`RetryFailed=false`: `TotalDiscovered=6, Pending=3, Completed=1, Retrying=1, Failed=1, RobotsBlocked=1`; `RetryFailed=true`: `TotalDiscovered=6, Pending=4, Completed=1, Retrying=1, Failed=0, RobotsBlocked=0`).
  - Verified `TestURLManager_BySequenceIndex` covers `seq <= 0`, missing seq, sparse/high `1_000_000_000`, duplicate `Normalized` stale cleanup, `NextRetryAt` deep-copy isolation, and concurrent stress.
  - Verified `BenchmarkGetStats` and `BenchmarkGetBySequence` populate 10,000 items before `b.ResetTimer()`.
- **`internal/state/recovery_test.go`**:
  - Imports verified (`encoding/json`, `math`, `os`, `path/filepath`, `strings`, `testing`, `time`, `crawlsync/internal/urlmanager`): all used, none missing.
  - Verified `TestRecovery_ShardedAndLegacyLayouts` asserts `SchemaVersion == 1`, isolates each invalid/symlink subtest to a single `StatusCompleted` URL item, and checks `"security violation"` (and `"symlink"` for symlink subtests).
  - Confirmed `internal/state/checkpoint.go` and `internal/state/recovery.go` were NOT modified.

## Known Issues / Pending Actions

- Shell verification commands must be executed in an environment where `run_command` does not fail with `-1073741502`:
  - `go test -count=1 -race ./internal/urlmanager ./internal/state`
  - `go test -run=^$ -bench="Benchmark(GetStats|GetBySequence)" -benchtime=100ms -benchmem ./internal/urlmanager`

## Self-Check: PASSED (Code Review) / PENDING (Shell Tests)

- [x] Only files listed in `04-01-PLAN.md` modified (`manager.go`, `manager_test.go`, `recovery_test.go`).
- [x] `internal/state/checkpoint.go` and `internal/state/recovery.go` untouched (`SchemaVersion = 1`).
- [x] No `git commit` or `git push` executed.
- [ ] Shell test/benchmark verification (`PENDING (run_command exited -1073741502)`).
