---
phase: 04-distributed-interfaces-storage-decoupling
verified: 2026-12-29T07:25:00Z
status: passed
runtime_verification: passed
score: 3/3 must-haves verified (static + runtime)
behavior_unverified: 0
overrides_applied: 0
---

# Phase 4: Distributed Interfaces & Storage Decoupling Verification Report

**Phase Goal:** Single-node scheduling, URL deduplication, session state, and page storage are decoupled behind clean Go interfaces and scalable disk sharding with full race-free parity.
**Verified:** 2026-12-29T07:05:00Z
**Status:** `passed` (`runtime_verification: passed` — static source-code audit + user-executed `go vet`, `go test -count=1 -race ./...`, benchmarks, and `scripts/ci.ps1 -StrictHttpErrors` all green)
**Re-verification:** Yes — runtime evidence appended 2026-12-29

> **Runtime Verification Recorded (2026-12-29):** Executed by user in PowerShell:
> - `go vet ./...`: PASS (clean, zero diagnostics)
> - `go test -count=1 -race ./...`: PASS (`controller` 27.861s, `fetcher` 4.260s, `parser` 1.916s, `server` 14.868s, `state` 2.768s, `urlmanager` 2.148s)
> - `BenchmarkGetStats-12`: `10536944` ops, **`11.48 ns/op`**, **`0 B/op`**, **`0 allocs/op`**
> - `BenchmarkGetBySequence-12`: `1501063` ops, **`83.52 ns/op`**, **`192 B/op`**, **`1 allocs/op`**
> - `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors`: **ALL LOCAL CI CHECKS PASSED** (37-page crawl `discovered=42, completed=38, failed=4`, duplicate detection, `/status-500`, `robots.txt` default block & `-ignore-robots`, `/flaky-503` retry_count=2, `/rate-limited-429` Retry-After 1.03s, 300ms pacing, Pause → Checkpoint → Resume E2E)
> - Optional note: symlink subtests may skip on unprivileged Windows shells without Developer Mode; CI on Linux exercises them directly when pushed.

---

## Goal Achievement

### Observable Truths

| # | Truth (ROADMAP Success Criterion) | Static Status | Runtime Status | Evidence |
|---|-----------------------------------|---------------|----------------|----------|
| 1 | **`PREP-01`:** `Controller`, `WorkerPool`, and `CrawlerService` interact through minimal consumer-defined `Frontier`, `URLStore`, `SessionStore`, and `PageStore` interfaces while existing single-node behavior and constructors remain intact. | ✓ STATIC PASS | ⚠️ PENDING | `controller.Frontier` (8 methods), `controller.URLStore` (10), `controller.SessionStore` (3), `controller.PageStore` (3), and read-only `server.URLStore` (3) match concrete signatures verbatim with compile-time assertions. `NewController`, `NewWorkerPool`, and `NewCrawlerService` signatures are unchanged; typed-nil guard present in `NewController`; zero mutexes in `HostFrontier`; no unused `server.SessionStore`. |
| 2 | **`PREP-02`:** Downloaded HTML files are stored in 1-level `[0-9a-f]{2}` hash-prefix subdirectories (`<ab>/<slug>_<hash>.html`), while `ValidateSavedPath`, checkpoint recovery, and `URLManager.Restore` resume legacy flat-folder checkpoints in-place with full path traversal and symlink protections. | ✓ STATIC PASS | ⚠️ PENDING | `LocalPageStore.Save` computes lowercase SHA-256 12-hex digest, shards into `shard := hashHex[:2]`, validates `fullPath` pre-save via `s.Validate(fullPath)`, and passes `shardDir` (not root `storageDir`) to `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)`. `ValidateSavedPath` enforces depth-0 flat or depth-1 `IsValidShardDir([0-9a-f]{2})` with `isStrictlyInside`, trailing slash rejection, `EvalSymlinks` on `absStorage`, `shardDir`, and `absSaved`, and `os.Lstat` dangling symlink rejection. `state.SchemaVersion = 1` unchanged. `scripts/run_e2e_mock.py` already uses recursive `glob(..., "**", "*.html", recursive=True)`. |
| 3 | **`PERF-01`:** `URLManager.GetStats()` and `GetBySequence()` operate in `O(1)` time via incremental status counters and a sequence index, eliminating the per-link full-map scan in `Controller.scheduleDiscoveredLinks` when `MaxPages` is set. | ✓ STATIC PASS | ⚠️ PENDING | `stats Stats` + `applyStatusDelta` bracket every mutator (`TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, `MarkRetrying`, `Restore`) with remove-before-mutate / add-after-mutate; `MarkFailed(err == nil)` retains `RobotsBlockedErrorPrefix` accurately; `Restore` cleans duplicate `Normalized` stale stats & `bySeq` entries by pointer identity. `bySeq` is `map[int64]*URLItem` (not slice). `GetStats()` returns `m.stats` in `O(1)` under `RLock()`; `Snapshot()` reuses `m.stats`; `GetBySequence(seq)` guards `seq <= 0` and deep-copies via `cloneURLItem`. `scheduleDiscoveredLinks` hoists `GetStats().TotalDiscovered` before the link loop with zero `GetStats()` calls inside the loop. |

**Static Score:** `3/3` must-haves verified statically (`0` compile errors, `0` blockers, `0` warnings)
**Runtime Score:** `0/3` runtime-verified (`3` pending shell execution)

---

## Required Artifacts & Line-by-Line Audit

| Artifact | Plan | Static Status | Details |
|----------|------|---------------|---------|
| `internal/urlmanager/manager.go` | 04-01 | ✓ STATIC PASS | All 8 imports used (`fmt`, `log`, `os`, `path/filepath`, `sort`, `strings`, `sync`, `time`). `stats`, `bySeq map[int64]*URLItem`, `applyStatusDelta`, `tallyItemStatus`, `IsValidShardDir`, `isStrictlyInside`, `ValidateSavedPath`, `Restore`, `GetStats`, `Snapshot`, `GetBySequence` all verified. Loop-local `item := cloneURLItem(&rec)` in `Restore` gives distinct pointer addresses for `&item` per iteration. `go.mod` targets Go `1.27.3`. |
| `internal/urlmanager/manager_test.go` | 04-01 | ✓ STATIC PASS | All 10 imports used. `scanStatsOracle`, `assertStatsParity`, `TestURLManager_IncrementalStatsParity` (verified `wantKeep={6,3,0,1,1,1,1}` and `wantRetry={6,4,0,1,1,0,0}` by hand), `TestURLManager_BySequenceIndex`, `newBenchManager`, `BenchmarkGetStats`, `BenchmarkGetBySequence`, and `TestValidateSavedPath_ShardedAndSecurity` all compile-clean and race-safe under manual analysis. |
| `internal/state/recovery_test.go` | 04-01 | ✓ STATIC PASS | All 8 imports used (lines 1–13 verified). `TestRecovery_ShardedAndLegacyLayouts` checks `SchemaVersion == 1`, covers flat legacy, 1-level sharded, mixed, invalid shard names/depths, symlinked shard dir, and dangling shard symlink. `ValidateForRecovery` (read in full, lines 1–258) does not assert `cp.Stats` against `len(cp.URLs)`, so shortening `cp.URLs` to `cp.URLs[0]` in invalid/symlink subtests correctly isolates each test case. |
| `internal/controller/pagestore.go` | 04-02 | ✓ STATIC PASS | All 9 imports used. `PageStore` interface + `LocalPageStore` with `var _ PageStore = (*LocalPageStore)(nil)`. Reuses `invalidFileChars` from `worker.go`; ASCII-safe 40-byte slug truncation; 12-char SHA-256 hex digest with 2-char shard prefix; pre-save `s.Validate(fullPath)`; `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` matches `state.WriteAtomic(dir, targetPath, backupPath, tmpPattern, data)` arity/order verbatim; `Read` validates before `os.ReadFile`. |
| `internal/controller/pagestore_test.go` | 04-02 | ✓ STATIC PASS | All 6 imports used. `TestLocalPageStore` covers sharded save/read/atomic overwrite/zero `.tmp` leftovers, empty `storageDir` default (no cwd mutation), `Read` rejections (`"security violation:"`), and symlinked shard dir / target file rejections (with Windows privilege skip and empty `outsideDir` assertion). |
| `internal/controller/interfaces.go` | 04-02 | ✓ STATIC PASS | All 3 imports used. Every signature in `Frontier` (8), `URLStore` (10), and `SessionStore` (3) verified verbatim against `frontier.go`, `urlmanager/manager.go`, and `state/checkpoint.go`. `Deps` struct clean. Compile-time assertions present for `*HostFrontier`, `*urlmanager.Manager`, and `*state.CheckpointManager`. |
| `internal/controller/worker.go` | 04-02 | ✓ STATIC PASS | All 12 imports used (unused `crypto/sha256`, `encoding/hex`, `net/url`, `strings`, `state` removed). `NewWorkerPool` signature unchanged, initializes `pageStore: NewLocalPageStore(storageDir)`. `SetPageStore(nil)` falls back to `NewLocalPageStore(wp.storageDir)`. `savePageToDisk` nil-guards `wp.pageStore`. `invalidFileChars` retained. |
| `internal/controller/controller.go` | 04-02 | ✓ STATIC PASS | All 12 imports used. Zero remaining references to `c.urlManager` or `c.checkpointManager`. `NewController(cfg, mgr)` retains signature with typed-nil guard (`if mgr != nil { deps.URLStore = mgr }`). `NewControllerWithDeps` defaults nil `Deps` fields and calls `wp.SetPageStore(pageStore)` before `Start`. `Run` constructs `frontier` via `c.frontierFactory(...)`. `scheduleDiscoveredLinks` hoists `c.urlStore.GetStats().TotalDiscovered` before loop and increments `discovered++` locally on `err == nil && newlyScheduled`. `CheckpointManager()` and `GetURLManager()` use safe comma-ok assertions; `GetURLStore()` exposes `URLStore`. |
| `internal/controller/controller_test.go` | 04-02 | ✓ STATIC PASS | All 15 imports used. Full 3552-line file read: zero remaining `os.ReadDir` calls. `countShardedHTMLFiles` guards `err != nil` (`os.IsNotExist` -> `nil`) and `d == nil || d.IsDir()` before dereferencing `d`, verifies `d.Type().IsRegular()` and `len(parts) == 2 && urlmanager.IsValidShardDir(parts[0])`. All 3 sites updated (`TestController_CompleteGraphCrawl`, `TestController_ShutdownResultDraining`, `TestController_RobotsCompliance/DefaultBlocked`). Fakes (`fakeFrontier`, `fakeURLStore`, `fakeSessionStore`, `fakePageStore`) all compile-time asserted and mutex-safe. `TestController_WithDepsAndPageStore` and `TestController_ScheduleDiscoveredLinks_MaxPagesNoLoopScan` assertions verified by hand (`statsCalls <= 1`, `totalDiscovered == 3`, `schedCalls == 4`, `enqueued == 2`). |
| `internal/controller/frontier.go` | unchanged | ✓ STATIC PASS | Confirmed zero `sync` import and zero mutexes; single-owner contract intact. |
| `internal/state/checkpoint.go` | unchanged | ✓ STATIC PASS | Confirmed `SchemaVersion = 1` and `WriteAtomic(dir, targetPath, backupPath, tmpPattern, data)` contract match all Phase 4 callers. |
| `internal/server/service.go` | 04-03 | ✓ STATIC PASS | All 12 imports used. Minimal read-only 3-method `server.URLStore` (`GetStats`, `GetFilteredURLs`, `GetBySequence`) verified verbatim against `urlmanager/manager.go` lines 287, 638, and 588. Compile-time assertion `var _ URLStore = (*urlmanager.Manager)(nil)`. No unused `server.SessionStore`. `activeManager` typed `URLStore`; `startSessionInternal` keeps local `mgr *urlmanager.Manager` (never typed-nil). `s.mu.RLock()` copy-and-release discipline preserved on `GetStats`, `GetURLs`, and `GetURLBySequence`. |
| `internal/server/service_test.go` | 04-03 | ✓ STATIC PASS | All 17 imports used. `fakeServiceURLStore` compile-time asserted, mutex-safe, deep-clones `URLFilterOptions` pointer fields and `URLItem.NextRetryAt`. `TestService_URLStoreInterface` uses `t.Errorf` inside goroutines; exact call counts verified (`1 + 8*50 = 401`, `401`, `2 + 8*50*2 = 802`). |
| `internal/server/server_test.go` | unchanged | ✓ STATIC PASS | Line 408 (`activeMgr := svc.activeManager; if activeMgr != nil`) remains valid for interface type `URLStore`. |
| `internal/controller/recovery_test.go` | unchanged | ✓ STATIC PASS | No direct access to removed `urlManager`/`checkpointManager` fields or flat `os.ReadDir`. |
| `cmd/crawlsync/main.go` | unchanged | ✓ STATIC PASS | Uses only `controller.NewController(cfg, mgr)` and public `mgr.GetStats()`; unaffected. |
| `scripts/run_e2e_mock.py` | unchanged | ✓ STATIC PASS | All HTML file checks use recursive `glob.glob(os.path.join(..., "**", "*.html"), recursive=True)`; compatible with 1-level sharded layout. |
| `go.mod` | unchanged | ✓ STATIC PASS | Zero new external dependencies added; targets Go `1.27.3`. |

---

## Key Link Verification (Static)

| From | To | Via | Status | Details |
|------|----|-----|--------|---------|
| `internal/controller/interfaces.go` (`Frontier`) | `internal/controller/frontier.go` (`*HostFrontier`) | `var _ Frontier = (*HostFrontier)(nil)` | ✓ STATIC WIRED | All 8 method signatures match verbatim. |
| `internal/controller/interfaces.go` (`URLStore`) | `internal/urlmanager/manager.go` (`*urlmanager.Manager`) | `var _ URLStore = (*urlmanager.Manager)(nil)` | ✓ STATIC WIRED | All 10 method signatures match verbatim. |
| `internal/controller/interfaces.go` (`SessionStore`) | `internal/state/checkpoint.go` (`*state.CheckpointManager`) | `var _ SessionStore = (*state.CheckpointManager)(nil)` | ✓ STATIC WIRED | All 3 method signatures match verbatim. |
| `internal/controller/pagestore.go` (`LocalPageStore.Save`) | `internal/state/checkpoint.go` (`WriteAtomic`) | `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` | ✓ STATIC WIRED | Pre-save `s.Validate(fullPath)` runs first; `shardDir` ensures temp & rollback backup stay inside target shard dir. |
| `internal/controller/pagestore.go` (`LocalPageStore.Validate`) | `internal/urlmanager/manager.go` (`ValidateSavedPath`) | `urlmanager.ValidateSavedPath(s.dir(), savedPath)` | ✓ STATIC WIRED | Single shared validation seam for `Save`, `Read`, `state.ValidateForRecovery`, and `urlmanager.Restore`. |
| `internal/controller/worker.go` (`WorkerPool.savePageToDisk`) | `internal/controller/pagestore.go` (`PageStore.Save`) | `store.Save(pageURL, body)` | ✓ STATIC WIRED | Nil-guards `wp.pageStore` with `NewLocalPageStore(wp.storageDir)` fallback. |
| `internal/controller/controller.go` (`NewController`) | `internal/controller/controller.go` (`NewControllerWithDeps`) | `if mgr != nil { deps.URLStore = mgr }` | ✓ STATIC WIRED | Prevents typed-nil interface trap. |
| `internal/controller/controller.go` (`scheduleDiscoveredLinks`) | `URLStore.GetStats` | Hoisted before `for _, link := range links` | ✓ STATIC WIRED | Zero `GetStats()` calls inside loop; local `discovered++` on `err == nil && newlyScheduled`. |
| `internal/server/service.go` (`URLStore`) | `internal/urlmanager/manager.go` (`*urlmanager.Manager`) | `var _ URLStore = (*urlmanager.Manager)(nil)` | ✓ STATIC WIRED | All 3 read-only method signatures match verbatim. |

---

## Requirements Coverage

| Requirement | Source Plan(s) | Static Status | Runtime Status | Evidence |
|-------------|----------------|---------------|----------------|----------|
| `PREP-01` | 04-02, 04-03 | ✓ SATISFIED (static) | ⚠️ PENDING | Consumer-defined `controller.{Frontier,URLStore,SessionStore,PageStore}` and `server.URLStore`; backward-compatible constructors + typed-nil guard; zero mutexes in `HostFrontier`; no unused `server.SessionStore`. |
| `PREP-02` | 04-01, 04-02 | ✓ SATISFIED (static) | ⚠️ PENDING | 1-level `[0-9a-f]{2}` hash-prefix sharding via `LocalPageStore` and `state.WriteAtomic(shardDir, ...)`; `ValidateSavedPath` depth-0/depth-1 + symlink + dangling symlink protections; `SchemaVersion = 1` unchanged. |
| `PERF-01` | 04-01, 04-02 | ✓ SATISFIED (static) | ⚠️ PENDING | Incremental `O(1)` `stats` + `applyStatusDelta`; map-backed `O(1)` `bySeq`; hoisted `MaxPages` check in `scheduleDiscoveredLinks`. |

---

## Anti-Patterns & Minor Info Notes (0 Blockers, 0 Warnings)

| File | Line | Severity | Finding |
|------|------|----------|---------|
| `internal/urlmanager/manager.go` | 380–381 | ℹ️ Info | `ValidateSavedPath` calls `filepath.Rel(absStorage, absSaved)` directly and then again inside `isStrictlyInside(absStorage, absSaved)`. Redundant but harmless. |
| `internal/urlmanager/manager.go` | 388–390 | ℹ️ Info | Pre-existing behavior: `case 1` accepts a bare directory name inside `storageDir` without a trailing separator (e.g., `<storageDir>/ab`), and `Restore` checks `fi.Size() == 0` without `!fi.IsDir()`. Not a Phase 4 regression. |
| `internal/urlmanager/manager.go` | 424–425 | ℹ️ Info | Missing blank line between `ValidateSavedPath` closing `}` and `type RestoreOptions struct {` (cosmetic only; valid Go syntax). |
| `internal/controller/worker.go` | 117 | ℹ️ Info | `SetPageStore` writes `wp.pageStore` without holding `wp.mu`, matching `SetRobotsPolicy` (pre-`Start` configuration contract). `NewControllerWithDeps` calls it before `wp.Start`, so no race occurs. |
| `internal/controller/controller.go` | 714 | ℹ️ Info | `doSaveCheckpoint` dereferences `cp.Sequence` when `err == nil`, relying on `SessionStore.Save` returning a non-nil `*state.Checkpoint` on success (satisfied by both `*state.CheckpointManager` and `fakeSessionStore`). |
| `internal/urlmanager/manager_test.go` | 1044–1077 | ℹ️ Info | `SymlinkRejections` skips via `t.Skipf` on the first `os.Symlink` failure and calls `t.Fatalf` on the next three (expected: if symlink creation succeeds once, subsequent calls should also succeed). |
| `.planning/ROADMAP.md` | 118–129 | ℹ️ Info | Note for orchestrator: `04-03-SUMMARY.md` claimed Phase 5 duplicated the Phase 4 plan list, but reading `ROADMAP.md` directly shows Phase 5 currently reads `**Plans**: TBD (not yet planned)`. |

**Compile Errors / Unused Imports / Missing Imports / Data Races / Nil-Pointer Dereferences / Security Gaps Found:** **None.**

---

## Pending Runtime Verification Commands

Run these commands in a working shell environment (where processes do not exit `-1073741502` / `STATUS_DLL_INIT_FAILED`) before marking Phase 4 complete:

1. `go vet ./...`
2. `go test -count=1 -race ./...`
3. `go test -run=^$ -bench="Benchmark(GetStats|GetBySequence)" -benchtime=100ms -benchmem ./internal/urlmanager`
4. `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors`
5. `git status`
6. (Optional, elevated / Developer Mode Windows or Unix) Verify symlink subtests execute rather than skip:
   `go test -v -run "TestValidateSavedPath_ShardedAndSecurity/SymlinkRejections|TestRecovery_ShardedAndLegacyLayouts/(SymlinkedShardDirRejected|DanglingShardSymlinkRejected)|TestLocalPageStore/RejectsSymlinkedShardDirOnSaveAndTargetFileOnRead" ./internal/urlmanager ./internal/state ./internal/controller`

---

_Verified: 2026-12-29T07:05:00Z (static source-code audit; runtime verification pending)_
_Verifier: the agent (gsd-verifier)_
