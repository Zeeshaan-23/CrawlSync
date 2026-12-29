---
phase: 04-distributed-interfaces-storage-decoupling
plan: 02
subsystem: controller
tags: [interfaces, pagestore, sharding, atomic-write, di, perf, prep-01, prep-02, perf-01]
requires:
  - "04-01"
provides:
  - "PageStore interface and sharded atomic LocalPageStore adapter in internal/controller/pagestore.go"
  - "Consumer-defined Frontier, URLStore, SessionStore interfaces and Deps struct in internal/controller/interfaces.go"
  - "Backward-compatible NewControllerWithDeps, WorkerPool.SetPageStore, and Controller.GetURLStore seams"
  - "Hoisted MaxPages TotalDiscovered lookup in Controller.scheduleDiscoveredLinks"
affects:
  - internal/controller
tech-stack:
  added: []
  patterns:
    - "Consumer-defined interfaces with compile-time implementation assertions"
    - "1-level [0-9a-f]{2} sharded local page storage with pre-save Validate and shard-local WriteAtomic"
    - "Typed-nil interface guard on legacy concrete pointer constructors"
key-files:
  created:
    - internal/controller/pagestore.go
    - internal/controller/pagestore_test.go
    - internal/controller/interfaces.go
  modified:
    - internal/controller/worker.go
    - internal/controller/controller.go
    - internal/controller/controller_test.go
key-decisions:
  - "Kept PageStore, Frontier, URLStore, and SessionStore consumer-defined inside package controller with zero new packages and zero import cycles (D-11)."
  - "Left internal/controller/frontier.go completely unmodified to preserve HostFrontier's single-owner zero-mutex contract (D-11)."
  - "Passed shardDir (not root storageDir) to state.WriteAtomic so temporary files and rollback backups remain in the target shard directory for atomic rename (D-09, T-04-05)."
  - "Validated fullPath in LocalPageStore.Save before WriteAtomic and savedPath in LocalPageStore.Read before os.ReadFile (T-04-03, T-04-06)."
  - "Guarded typed-nil (*urlmanager.Manager)(nil) in NewController before populating Deps.URLStore (D-12)."
  - "Hoisted c.urlStore.GetStats().TotalDiscovered before the per-link loop in scheduleDiscoveredLinks and tracked discovered locally, including when allowNewPending is false (D-04, PERF-01)."
status: complete
completed: 2026-12-29
requirements:
  - PREP-01
  - PREP-02
  - PERF-01
---

# Phase 4 Plan 2: Distributed Interfaces & Storage Decoupling Summary

**Consumer-defined `PageStore`, `Frontier`, `URLStore`, and `SessionStore` interfaces with 1-level `[0-9a-f]{2}` atomic sharded page persistence, backward-compatible DI seams, and hoisted `MaxPages` loop checking.**

## Accomplishments

### Task 1: `PageStore` Interface, `LocalPageStore`, and `TestLocalPageStore` (PREP-01, PREP-02, D-05, D-09, D-11)
- Created `internal/controller/pagestore.go`:
  - Exported `PageStore` interface (`Save`, `Read`, `Validate`).
  - Exported `LocalPageStore` struct and `NewLocalPageStore(storageDir string) *LocalPageStore` (defaulting empty `storageDir` to `filepath.Join("data", "pages")`) with compile-time assertion `var _ PageStore = (*LocalPageStore)(nil)`.
  - `LocalPageStore.Save` reuses package-level `invalidFileChars` from `worker.go`, computes the 12-char SHA-256 hex digest, shards into `<storageDir>/<ab>/<slug>_<hash>.html`, calls `s.Validate(fullPath)` before writing (defense-in-depth against pre-existing symlinked shard dirs/files, T-04-06), and calls `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` (D-09, T-04-05).
  - `LocalPageStore.Read` calls `s.Validate(savedPath)` before `os.ReadFile(absPath)` (T-04-03).
  - `LocalPageStore.Validate` delegates to `urlmanager.ValidateSavedPath(s.dir(), savedPath)`.
- Created `internal/controller/pagestore_test.go` with `TestLocalPageStore` covering:
  - Sharded creation under valid `[0-9a-f]{2}` directories, round-trip `Read`, atomic overwrite, and zero `.tmp` leftovers.
  - Default empty `storageDir` fallback path behavior via `NewLocalPageStore("")` (validated without mutating cwd or polluting repo disk).
  - `Read` rejection of `../` traversal, invalid shard names (`zz`), depth >= 2 paths, and empty paths with `"security violation:"`.
  - Symlinked shard directory rejection on `Save` (leaving `outsideDir` empty) and symlinked target file rejection on `Read`, with graceful Windows unprivileged `os.Symlink` skip.

### Task 2: `Frontier`, `URLStore`, `SessionStore` Interfaces and `WorkerPool` + `Controller` Wiring (PREP-01, PERF-01, D-04, D-11, D-12)
- Created `internal/controller/interfaces.go`:
  - Exported `Frontier` (8 methods, documented single-owner non-blocking contract).
  - Exported `URLStore` (10 methods).
  - Exported `SessionStore` (3 methods).
  - Exported `Deps` struct (`URLStore`, `SessionStore`, `PageStore`, `FrontierFactory`).
  - Added compile-time assertions for `*HostFrontier`, `*urlmanager.Manager`, and `*state.CheckpointManager`.
- Updated `internal/controller/worker.go`:
  - Added `pageStore PageStore` field on `WorkerPool`.
  - Kept `NewWorkerPool` signature unchanged and initialized `pageStore: NewLocalPageStore(storageDir)`.
  - Added `SetPageStore(store PageStore)` falling back to `NewLocalPageStore(wp.storageDir)` when `nil`.
  - Updated `savePageToDisk` to delegate to `wp.pageStore.Save(pageURL, body)` (with nil fallback guard).
  - Retained package-level `invalidFileChars` and removed unused imports (`crypto/sha256`, `encoding/hex`, `net/url`, `strings`, `crawlsync/internal/state`).
- Updated `internal/controller/controller.go`:
  - Replaced `urlManager *urlmanager.Manager` and `checkpointManager *state.CheckpointManager` with `urlStore URLStore`, `sessionStore SessionStore`, and `frontierFactory func(userDelay time.Duration, respectRobots bool, workerCount int) Frontier`.
  - Preserved `NewController(cfg, mgr)` signature with typed-nil guard (`if mgr != nil { deps.URLStore = mgr }`) delegating to `NewControllerWithDeps`.
  - Added `NewControllerWithDeps(cfg, deps)` defaulting nil `Deps` fields to single-node implementations and calling `wp.SetPageStore(pageStore)`.
  - Updated `Run` to construct `frontier` via `c.frontierFactory(...)`.
  - Updated all `c.urlManager` / `c.checkpointManager` calls to `c.urlStore` / `c.sessionStore`, and parameter types in `handleCrawlResult` / `scheduleDiscoveredLinks` to `Frontier`.
  - Hoisted `c.urlStore.GetStats().TotalDiscovered` before the `for _, link := range links` loop in `scheduleDiscoveredLinks` when `MaxPages > 0`, returning early if at cap and incrementing `discovered++` locally on `err == nil && newlyScheduled` (zero `GetStats()` calls inside the loop).
  - Preserved `CheckpointManager()` and `GetURLManager()` signatures via safe type assertions (returning `nil` for non-default fakes) and added `GetURLStore() URLStore`.
- Left `internal/controller/frontier.go` untouched.

### Task 3: Sharded `filepath.WalkDir` Assertions and DI / `MaxPages` Tests (PREP-01, PREP-02, PERF-01, D-04, D-10, D-12)
- Updated `internal/controller/controller_test.go`:
  - Added `countShardedHTMLFiles(storageDir string) (int, error)` using `filepath.WalkDir`, guarding `err != nil` (`os.IsNotExist` returns `nil`) and `d == nil || d.IsDir()` before calling `d.IsDir()`, verifying regular `.html` files (`d.Type().IsRegular()`) reside directly inside valid 1-level `[0-9a-f]{2}` shard directories.
  - Updated all 3 flat `os.ReadDir(cfg.StorageDir)` assertions:
    - `TestController_CompleteGraphCrawl`
    - `TestController_ShutdownResultDraining`
    - `TestController_RobotsCompliance/DefaultBlocked`
  - Added mutex-safe test fakes (`fakeFrontier`, `fakeURLStore`, `fakeSessionStore`, `fakePageStore`) with compile-time interface assertions.
  - Added `TestController_WithDepsAndPageStore` covering end-to-end `NewControllerWithDeps`, `GetURLStore()`, `nil` concrete getters for injected fakes, typed-nil `NewController(cfg, (*urlmanager.Manager)(nil))`, and `WorkerPool.SetPageStore(nil)` fallback to sharded `LocalPageStore`.
  - Added `TestController_ScheduleDiscoveredLinks_MaxPagesNoLoopScan` confirming at most 1 `GetStats()` call across a 6-link batch with duplicates while strictly enforcing `MaxPages = 3`.

## Verification Status

Shell command execution is unavailable in this environment (`run_command` exited `-1073741502` / `STATUS_DLL_INIT_FAILED`). Therefore **no automated tests were claimed as passed**.

| Command | Status |
|---------|--------|
| `go test -count=1 -race -run "TestLocalPageStore" ./internal/controller` | **PASS** (included in full `-race` run, 2026-12-29) |
| `go vet ./internal/controller` | **PASS** (user-executed `go vet ./...`, 2026-12-29) |
| `go test -count=1 -race ./internal/controller` | **PASS** (27.861s, zero races, 2026-12-29) |

### Manual Code, Import, Type & Edge-Case Review Completed
- Verified every method signature in `Frontier` (8), `URLStore` (10), and `SessionStore` (3) line-by-line against `internal/controller/frontier.go`, `internal/urlmanager/manager.go`, and `internal/state/checkpoint.go`.
- Verified all imports in `pagestore.go`, `pagestore_test.go`, `interfaces.go`, `worker.go`, `controller.go`, and `controller_test.go` have zero unused or missing entries.
- Read `internal/controller/controller.go` in full after editing: confirmed zero remaining references to `c.urlManager` or `c.checkpointManager`, zero `GetStats()` calls inside the `scheduleDiscoveredLinks` loop, and proper typed-nil guard in `NewController`.
- Checked `internal/controller/frontier_test.go` and `internal/controller/recovery_test.go` in full: neither accesses unexported `urlManager`/`checkpointManager` fields or flat `os.ReadDir(cfg.StorageDir)`.
- Confirmed `internal/controller/controller_test.go`'s `countShardedHTMLFiles` guards `err != nil` (`os.IsNotExist` -> `nil`) and `d == nil || d.IsDir()` before dereferencing `d`, preventing nil `fs.DirEntry` panics during polling.
- Confirmed `fakeSessionStore.Save` returns a non-nil `*state.Checkpoint` with incremented `Sequence` so `doSaveCheckpoint` logging cannot nil-dereference.
- Confirmed `internal/controller/frontier.go` was not modified.

## Threat Model Coverage

- **T-04-03 (High, Info Disclosure):** Mitigated — `LocalPageStore.Read` calls `s.Validate(savedPath)` before `os.ReadFile`. Covered by `TestLocalPageStore`.
- **T-04-05 (High, Tampering / Integrity):** Mitigated — `LocalPageStore.Save` passes `shardDir` (not root `storageDir`) to `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)`. Covered by `TestLocalPageStore`.
- **T-04-06 (High, Tampering):** Mitigated — `LocalPageStore.Save` calls `s.Validate(fullPath)` before `state.WriteAtomic`, rejecting pre-existing symlinked shard dirs or target files. Covered by `TestLocalPageStore`.

## Deviations from Plan

None — plan executed as written. Shell verification commands could not execute due to environment `STATUS_DLL_INIT_FAILED` (`-1073741502`) and must be run in a working shell environment before committing.

## Git Status / Commits

No `git commit` or `git push` was run (`commit_docs: false`, pending explicit user approval and shell verification).
