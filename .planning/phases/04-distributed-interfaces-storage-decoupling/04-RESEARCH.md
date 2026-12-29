# Phase 4: Distributed Interfaces & Storage Decoupling - Research

**Researched:** 2026-12-29
**Domain:** Go interface decoupling, hash-prefix disk sharding, path/symlink security validation, O(1) in-memory indexing & counters
**Confidence:** HIGH

<user_constraints>
## User Constraints (from CONTEXT.md)

### Locked Decisions
- **D-01:** Promote **`PERF-01`** from `v2` into **Phase 4** ahead of Phase 5. Update `ROADMAP.md`, `REQUIREMENTS.md`, and `STATE.md` to reflect this approved scope change.
- **D-02:** `urlmanager.Manager` maintains incremental status counters (`TotalDiscovered`, `Pending`, `InProgress`, `Retrying`, `Completed`, `Failed`, `RobotsBlocked`) on every state mutation (`TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, `MarkRetrying`, `Restore`) so `GetStats()` runs in `O(1)` time without iterating `m.urls`. Verify counter parity against a full scan in tests (including `RobotsBlockedErrorPrefix` transitions and `Restore` demotions/retries).
- **D-03:** Maintain a sequence index (e.g., `bySeq map[int64]*URLItem` or append-only sequence slice guarded by `mu`) so `GetBySequence(seq)` runs in `O(1)` time instead of scanning `m.urls`, while keeping `Snapshot()` and `GetFilteredURLs()` semantics unchanged and race-free.
- **D-04:** Update `Controller.scheduleDiscoveredLinks` so `MaxPages` enforcement uses `O(1)` `GetStats().TotalDiscovered` (or checks a cached count updated only on newly scheduled URLs) with zero full-map scans inside the `for _, link := range links` loop.
- **D-05:** Use a **1-level 2-hex-char hash-prefix shard layout**: `<storageDir>/<ab>/<slug>_<hash>.html` (256 buckets), where `<ab>` is the first two hex characters of the existing `sha256.Sum256([]byte(pageURL))` hash in `savePageToDisk` (`internal/controller/worker.go`). — **Reversibility:** `costly` — changing shard depth later requires updating `savePageToDisk`, `ValidateSavedPath`, and supporting multiple on-disk layouts during resume.
- **D-06:** Keep legacy flat-folder checkpoints (`<storageDir>/<file>.html`) **resumable in-place** with **no automatic file migration**. Keep `state.SchemaVersion = 1` unchanged since `URLItem.SavedPath` already records the full/relative saved path.
- **D-07:** Update `urlmanager.ValidateSavedPath(storageDir, savedPath)` (shared by `internal/state/recovery.go` and `URLManager.Restore`) to accept:
  1. Legacy flat layout: `<storageDir>/<file>` (depth 0), **and**
  2. Sharded layout: `<storageDir>/<ab>/<file>` where `<ab>` is strictly 2 lowercase hex characters (`[0-9a-f]{2}`) (depth 1).
  Reject deeper nesting, uppercase/non-hex shard names, `..` traversal, absolute escapes, and empty paths.
- **D-08:** Preserve and strengthen symlink protections in `ValidateSavedPath`: resolve `EvalSymlinks` on `absStorage`, any intermediate shard directory (`<storageDir>/<ab>`), and the target file (`absSaved`), verifying each resolved path remains strictly inside `realStorage`.
- **D-09:** Write sharded HTML files atomically into their shard directory by passing `shardDir` (not the root `storageDir`) as the `dir` argument to `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` so temp files are created inside the same directory as the target file for atomic `os.Rename` and automatic `os.MkdirAll(shardDir, 0755)`.
- **D-10:** Add unit and recovery tests covering **both** flat legacy and 1-level sharded layouts, invalid shard depths/names, traversal attempts (`../`), and symlinked shard directories/files (where OS permissions permit).
- **D-11:** Define **minimal consumer-defined Go interfaces** (idiomatic Go, avoiding a premature monolithic `internal/store` package) plus a `PageStore` seam for Phase 6 S3/R2 blob export:
  - `Frontier` — scheduling seam in `internal/controller` (implemented by `*HostFrontier`).
  - `URLStore` — URL deduplication/state/query seam defined by consumers (`internal/controller` and/or `internal/server` narrowed to what each needs, implemented by `*urlmanager.Manager` with compile-time interface checks `var _ ... = (*...)(nil)`).
  - `SessionStore` — checkpoint persistence seam defined by consumers (`internal/controller` / `internal/server`, implemented by `*state.CheckpointManager`).
  - `PageStore` — page blob read/write/validate seam used by `WorkerPool` (with default local filesystem sharded implementation `LocalPageStore` reusing `state.WriteAtomic` and `urlmanager.ValidateSavedPath`).
  — **Reversibility:** `costly` — Phase 5 distributed backends and Phase 6 export backends will implement these interface contracts.
- **D-12:** Keep existing constructor signatures (`controller.NewController(cfg, mgr)`, `NewWorkerPool(count, f, storageDir, sameDomain)`, `server.NewCrawlerService(opts)`) **100% backward-compatible**. Add optional dependency-injection constructors or functional/struct options (e.g., `NewControllerWithDeps` / `Deps` struct, `WorkerPool.SetPageStore`) so existing callers and tests keep compiling untouched while alternate/fake implementations can be plugged in cleanly.

### Agent's Discretion
- Exact method grouping and names within `Frontier`, `URLStore`, `SessionStore`, and `PageStore` (keep interfaces minimal and strictly matching actual consumer call sites).
- Exact implementation detail of `LocalPageStore` (e.g., inside `internal/controller` or `internal/state` — avoid import cycles with `internal/urlmanager`).
- Exact sequence index data structure (`map[int64]*URLItem` vs `[]*URLItem`) inside `urlmanager.Manager` as long as `Restore` handles non-contiguous sequence IDs safely and `GetBySequence` is `O(1)`.
- Exact placement of the `isValidShardDir` helper (`[0-9a-f]{2}`) inside `internal/urlmanager/manager.go` so `savePageToDisk` / `LocalPageStore` and `ValidateSavedPath` never drift.

### Deferred Ideas (OUT OF SCOPE)
- Asynchronous background checkpoint writer goroutine (`PERF-02` — `v2`)
- `Sitemap:` discovery from `robots.txt` & `<base href>`/`www.` normalization alignment (`POLITE-03` — `v2`)
- Optional API auth middleware (`SEC-01` — `v2`)
- Distributed Coordinator/Worker architecture, leases, heartbeats, shared `RobotsCache`, cluster dashboard (`DIST-01` — Phase 5)
- S3/R2 blob storage implementation and Markdown + Images ZIP export app (Phase 6 — uses `PageStore` seam prepared here)
</user_constraints>

<phase_requirements>
## Phase Requirements

| ID | Description | Research Support |
|----|-------------|------------------|
| **PREP-01** | Extract `Frontier`, `URLStore`, and `SessionStore` interfaces so single-node in-memory state can swap cleanly to distributed storage without rewriting `WorkerPool`/`Fetcher` | Exact consumer call-site inventory for `*HostFrontier`, `*urlmanager.Manager`, and `*state.CheckpointManager`, plus minimal `PageStore` + `LocalPageStore` placement in `internal/controller` and backward-compatible `NewControllerWithDeps`/`SetPageStore` wiring. |
| **PREP-02** | Shard downloaded HTML storage (`data/pages/`) by hash prefix to avoid flat-directory filesystem bottlenecks at scale | 1-level `[0-9a-f]{2}` layout using existing `sha256.Sum256([]byte(pageURL))` prefix, `state.WriteAtomic(shardDir, ...)` same-dir atomicity, updated `ValidateSavedPath` for depth-0 flat + depth-1 shard with intermediate symlink & dangling-symlink checks, and identification of 3 existing `os.ReadDir` tests that must be updated to `filepath.WalkDir`. |
| **PERF-01** | Incremental `O(1)` status counters in `URLManager.GetStats()`, `O(1)` sequence lookup for `GetBySequence`, and non-scanning `MaxPages` checks in `Controller.scheduleDiscoveredLinks` (promoted from v2 ahead of Phase 5) | Exact mutation-site audit of `urlmanager.Manager` (handling `RobotsBlockedErrorPrefix` transitions and `MarkFailed(err == nil)` edge case), `bySeq map[int64]*URLItem` recommendation (DoS-safe for sparse sequence IDs), and single pre-loop `MaxPages` check in `Controller.scheduleDiscoveredLinks`. |
</phase_requirements>

## Summary

Phase 4 prepares CrawlSync's single-node engine for Phase 5 distributed scaling and Phase 6 S3/R2 blob export without changing runtime crawling behavior, breaking existing constructors, or bumping checkpoint `SchemaVersion = 1` `[VERIFIED: internal/state/checkpoint.go:19]`. Zero new external dependencies are required; every change uses the Go standard library and existing internal packages (`crawlsync/internal/urlmanager`, `crawlsync/internal/state`, `crawlsync/internal/controller`, `crawlsync/internal/server`).

Three concrete findings from reading the repository drive clean planning:
1. **`urlmanager.Manager` incremental counters & `bySeq` index:** There are no `Reset`, `Clear`, `Delete`, or `Requeue` methods in `internal/urlmanager/manager.go` `[VERIFIED: internal/urlmanager/manager.go:1-635]`. Only 5 mutators (`TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, `MarkRetrying`) plus `Restore` change status or `ErrorMessage` (`MarkCompleted` delegates to `MarkCompletedWithMetadata`, and `ShiftRetryingNextRetryAt` touches only `NextRetryAt`). Applying a remove-old / mutate / add-new delta helper using the exact `RobotsBlockedErrorPrefix` rule keeps `stats` exact even across self-transitions such as `MarkFailed(url, code, nil)` which preserves `item.ErrorMessage`. Using `bySeq map[int64]*URLItem` (not a slice) guarantees `O(1)` `GetBySequence` while preventing memory exhaustion from sparse/high sequence numbers during checkpoint `Restore`.
2. **Sharding breaks 3 existing unit tests (but NOT E2E Python scripts):** Switching `savePageToDisk` to `<storageDir>/<ab>/<slug>_<hash>.html` requires updating `ValidateSavedPath` (currently hard-coded to `filepath.Dir(absSaved) != absStorage` `[VERIFIED: internal/urlmanager/manager.go:345]`) AND updating 3 tests in `internal/controller/controller_test.go` that call `os.ReadDir(cfg.StorageDir)` assuming flat files (`TestController_CompleteGraphCrawl`, `TestController_ShutdownResultDraining`, `TestController_RobotsCompliance/DefaultBlocked`). Meanwhile `scripts/run_e2e_mock.py` already uses recursive `glob.glob(..., recursive=True)` `[VERIFIED: scripts/run_e2e_mock.py:242,314,369,412]` and works unchanged.
3. **Minimal acyclic consumer-defined interfaces:** Keeping the existing package dependency flow (`urlmanager` -> `state` -> `controller` -> `server`), `PageStore` and `LocalPageStore` belong in `internal/controller` (which already imports both `state` and `urlmanager`). `controller.Controller` gets minimal `Frontier`, `URLStore`, and `SessionStore` interfaces with `NewControllerWithDeps`, while `server.CrawlerService` gets a narrow 3-method read-only `URLStore` interface (`GetStats`, `GetFilteredURLs`, `GetBySequence`) reflecting its actual call sites.

**Primary recommendation:** Execute Phase 4 in 3 crisp waves: (1) `internal/urlmanager` (`PERF-01` counters + `bySeq` map + `PREP-02` `ValidateSavedPath` + `IsValidShardDir`), (2) `internal/controller` (`PREP-01` interfaces + `LocalPageStore` + `NewControllerWithDeps` + `SetPageStore` + `scheduleDiscoveredLinks` pre-loop `MaxPages` + updating the 3 `os.ReadDir` tests), and (3) `internal/server` (narrow read-only `URLStore` interface + unit tests with fakes) plus planning doc updates (`ROADMAP.md`, `REQUIREMENTS.md`, `STATE.md` per D-01).

## Architectural Responsibility Map

| Capability | Primary Tier | Secondary Tier | Rationale |
|------------|-------------|----------------|-----------|
| Incremental `O(1)` status counters & `bySeq` lookup | `internal/urlmanager` | — | `Manager` owns `m.urls`, `m.mu`, and status invariants (`RobotsBlockedErrorPrefix`, `nextSequence`). |
| Saved path validation & shard dir regex/rule | `internal/urlmanager` | `internal/state` (caller) | Single shared validator (`ValidateSavedPath`) used by both `state.ValidateForRecovery` and `Manager.Restore`; prevents drift. |
| Atomic sharded HTML writes (`LocalPageStore`) | `internal/controller` | `internal/state` (`WriteAtomic`) | `controller` already imports both `state` and `urlmanager`, avoiding import cycles while keeping `WriteAtomic` generic. |
| `Frontier`, `URLStore`, `SessionStore`, `PageStore` contracts | Consumer (`internal/controller`, `internal/server`) | Concrete providers (`*HostFrontier`, `*urlmanager.Manager`, `*state.CheckpointManager`, `*LocalPageStore`) | Idiomatic Go consumer-defined interfaces; zero premature `internal/store` package. |
| `MaxPages` check during link discovery | `internal/controller` | `internal/urlmanager` (`GetStats`) | `Controller.Run` is the single-owner scheduler calling `scheduleDiscoveredLinks`. |
| Resume / recovery validation | `internal/state` | `internal/urlmanager` (`ValidateSavedPath`, `Restore`) | `ValidateForRecovery` remains the untrusted-input gate before state restoration. |

## Standard Stack

### Core
| Library | Version | Purpose | Why Standard |
|---------|---------|---------|--------------|
| Go standard library (`crypto/sha256`, `encoding/hex`, `os`, `path/filepath`, `strings`, `sync`, `time`) | `go 1.27.3` `[VERIFIED: go.mod:3]` | Sharding hash prefix, filesystem validation, symlink resolution, mutex synchronization | Zero new external deps; matches existing repository conventions. |
| `golang.org/x/time` | `v0.16.0` `[VERIFIED: go.mod:9]` | Existing token-bucket limiter inside `HostFrontier` | Already in `go.mod`; untouched by Phase 4. |
| `golang.org/x/net` | `v0.62.0` `[VERIFIED: go.mod:7]` | Existing HTML link parser | Already in `go.mod`; untouched by Phase 4. |
| `golang.org/x/sync` | `v0.25.0` `[VERIFIED: go.mod:8]` | Existing `singleflight` in `RobotsCache` | Already in `go.mod`; untouched by Phase 4. |
| `github.com/temoto/robotstxt` | `v1.1.2` `[VERIFIED: go.mod:6]` | Existing RFC 9309 parser | Already in `go.mod`; untouched by Phase 4. |

**Installation:** No new packages required.

## Package Legitimacy Audit

No external packages are installed or added in Phase 4. All dependencies in `go.mod` (`github.com/temoto/robotstxt v1.1.2`, `golang.org/x/net v0.62.0`, `golang.org/x/sync v0.25.0`, `golang.org/x/time v0.16.0`) are pre-existing from Phases 1–3 `[VERIFIED: go.mod:1-10]`.

## Architecture Patterns

### System Architecture Diagram

```text
  HTTP / CLI Entry Points
            |
            v
  +------------------------+      URLStore (read-only: GetStats, GetFilteredURLs, GetBySequence)
  |  server.CrawlerService |---------------------------------------------+
  +------------------------+                                             |
            | owns & drives                                              v
            v                                                 +--------------------+
  +------------------------+      URLStore (r/w + Snapshot)   | urlmanager.Manager |
  | controller.Controller  |--------------------------------->|  - urls map        |
  |  - Run() event loop    |                                  |  - bySeq map  O(1) |
  |  - single-owner        |      SessionStore (Save/Count)   |  - stats      O(1) |
  |    Frontier            |----------+                       +--------------------+
  +------------------------+          |                                  ^
       |            |                 v                                  | ValidateSavedPath
       | jobsChan   | Frontier    +-------------------------+            | (depth 0 flat +
       v            v             | state.CheckpointManager |------------+  depth 1 [0-9a-f]{2}
  +---------+  +--------------+   |  - WriteAtomic()        |            |  + symlink walk)
  | Worker  |  | HostFrontier |   +-------------------------+            |
  |  Pool   |  +--------------+                ^                         |
  +---------+                                  | WriteAtomic(shardDir)   |
       |                                       |                         |
       | PageStore (Save / Read / Validate)    |                         |
       v                                       |                         |
  +------------------------+                   |                         |
  | LocalPageStore         |-------------------+-------------------------+
  |  <dir>/<ab>/<slug>.html|
  +------------------------+
```

### Package Import DAG (Strictly Acyclic)
```text
internal/urlmanager  (no internal imports)
internal/parser      (no internal imports)
internal/state       --> internal/parser, internal/urlmanager
internal/controller  --> internal/fetcher, internal/parser, internal/state, internal/urlmanager
internal/server      --> internal/controller, internal/state, internal/urlmanager
cmd/crawlsync        --> internal/controller, internal/server, internal/state, internal/urlmanager
```
Placing `PageStore` and `LocalPageStore` inside `internal/controller` (e.g. `internal/controller/pagestore.go`) requires zero new packages and zero import cycles `[VERIFIED: internal/controller/worker.go:18-21]`.

---

### Detailed Analysis 1: `urlmanager.Manager` Incremental `O(1)` Counters (`PERF-01`, D-02)

Discrete constants and struct fields read verbatim from `internal/urlmanager/manager.go`:
- Status constants (`internal/urlmanager/manager.go:18-27`):
  `StatusPending = "pending"`, `StatusInProgress = "in_progress"`, `StatusRetrying = "retrying"`, `StatusCompleted = "completed"`, `StatusFailed = "failed"`, `RobotsBlockedErrorPrefix = "robots.txt disallowed"`.
- `Stats` struct (`internal/urlmanager/manager.go:47-55`):
  `TotalDiscovered`, `Pending`, `InProgress`, `Retrying`, `Completed`, `Failed`, `RobotsBlocked`.
- Existing tally logic (`internal/urlmanager/manager.go:239-255`):
  ```go
  func tallyItemStatus(stats *Stats, item *URLItem) {
      switch item.Status {
      case StatusPending:
          stats.Pending++
      case StatusInProgress:
          stats.InProgress++
      case StatusRetrying:
          stats.Retrying++
      case StatusCompleted:
          stats.Completed++
      case StatusFailed:
          stats.Failed++
          if strings.HasPrefix(item.ErrorMessage, RobotsBlockedErrorPrefix) {
              stats.RobotsBlocked++
          }
      }
  }
  ```

#### Complete Mutation-Site Audit of `internal/urlmanager/manager.go`
Every method in `internal/urlmanager/manager.go` (lines 1–635) was inspected; there are **no** `Reset`, `Clear`, `Delete`, or `Requeue` methods `[VERIFIED: internal/urlmanager/manager.go:1-635]`.

| Method | Line Range | Mutates Status / ErrorMessage? | Counter Update Required |
|--------|------------|-------------------------------|-------------------------|
| `NewManager()` | 93–98 | Initializes empty map | Initialize `bySeq: make(map[int64]*URLItem)` and zero-value `stats: Stats{}`. |
| `TrySchedule(rawURL, depth)` | 107–139 | Yes (new item only, `StatusPending`) | When `!exists`: `m.stats.TotalDiscovered++`, `m.stats.Pending++`, `m.bySeq[seq] = item`. Duplicates leave `stats` and `bySeq` untouched. |
| `MarkInProgress(normURL)` | 142–154 | Yes (`StatusInProgress`, clears `NextRetryAt`) | `applyStatusDelta(&m.stats, item, -1)` -> mutate -> `applyStatusDelta(&m.stats, item, +1)`. |
| `MarkCompleted(normURL, statusCode)` | 158–160 | Delegates to `MarkCompletedWithMetadata` | None (covered by callee). |
| `MarkCompletedWithMetadata(...)` | 163–181 | Yes (`StatusCompleted`, `ErrorMessage = ""`) | `applyStatusDelta(&m.stats, item, -1)` -> mutate -> `applyStatusDelta(&m.stats, item, +1)`. |
| `MarkFailed(normURL, statusCode, err)` | 184–200 | Yes (`StatusFailed`, conditional `ErrorMessage`!) | `applyStatusDelta(&m.stats, item, -1)` -> mutate -> `applyStatusDelta(&m.stats, item, +1)`. **Critical:** when `err == nil`, `item.ErrorMessage` is retained `[VERIFIED: internal/urlmanager/manager.go:193-195]`, so removing the old `(Status, ErrorMessage)` delta *before* mutating handles self-transitions accurately. |
| `MarkRetrying(...)` | 203–223 | Yes (`StatusRetrying`, sets/clears `ErrorMessage`) | `applyStatusDelta(&m.stats, item, -1)` -> mutate -> `applyStatusDelta(&m.stats, item, +1)`. |
| `Restore(records, opts)` | 379–445 | Full rebuild + demotions (`in_progress`->`pending`, invalid/missing `completed`->`pending`, `failed`+`RetryFailed`->`pending`, `retrying` kept) | Reset `m.urls`, `m.bySeq`, `m.stats = Stats{}`. If `records` contains a duplicate `item.Normalized` (bypassing `ValidateForRecovery`), decrement old item's stats and delete old `bySeq` entry if it still points to `old` before inserting new item. Increment `TotalDiscovered` and `applyStatusDelta(..., +1)`. Insert `m.bySeq[item.Sequence] = &item` when `item.Sequence > 0`. |
| `ShiftRetryingNextRetryAt(delta)` | 484–500 | No (only `NextRetryAt`) | None. |

#### Recommended Delta Helper
```go
func applyStatusDelta(stats *Stats, status URLStatus, errMsg string, delta int) {
    switch status {
    case StatusPending:
        stats.Pending += delta
    case StatusInProgress:
        stats.InProgress += delta
    case StatusRetrying:
        stats.Retrying += delta
    case StatusCompleted:
        stats.Completed += delta
    case StatusFailed:
        stats.Failed += delta
        if strings.HasPrefix(errMsg, RobotsBlockedErrorPrefix) {
            stats.RobotsBlocked += delta
        }
    }
}
```
Keeping `tallyItemStatus` calling `applyStatusDelta(stats, item.Status, item.ErrorMessage, 1)` (or keeping `tallyItemStatus` only in tests as the reference full-scan oracle) guarantees zero logic drift.

`GetStats()` (`internal/urlmanager/manager.go:265-275`) becomes:
```go
func (m *Manager) GetStats() Stats {
    m.mu.RLock()
    defer m.mu.RUnlock()
    return m.stats
}
```
`Snapshot()` (`internal/urlmanager/manager.go:283-313`) can copy `stats := m.stats` under the same `RLock`, keeping point-in-time consistency between `Stats` and `URLs` because both are always updated under the same `m.mu.Lock()`. `Snapshot()` sorting by `Sequence` ascending and `cloneURLItem` deep-copy isolation remain unchanged.

---

### Detailed Analysis 2: `GetBySequence(seq)` & `bySeq` Index (`PERF-01`, D-03)

- Current implementation (`internal/urlmanager/manager.go:507-522`): returns `nil, false` immediately if `seq <= 0`, then acquires `m.mu.RLock()` and scans `m.urls` linearly looking for `item.Sequence == seq`, returning `&copied, true` via `cloneURLItem(item)`.
- **Use `bySeq map[int64]*URLItem` (NOT `[]*URLItem`).**
  - `Restore` accepts non-contiguous sequence IDs (e.g., `1, 7, 3` tested in `TestRecovery_NextSequenceExceedsEveryExistingSequence` `[VERIFIED: internal/controller/recovery_test.go:296-315]`).
  - A dense slice indexed by `Sequence` could OOM on a crafted checkpoint with a huge sequence number (e.g., `1_000_000_000`). A `map[int64]*URLItem` guarantees `O(1)` lookup and `O(N)` memory proportional strictly to actual record count.
- **Restore edge cases:**
  1. Reallocate `m.bySeq = make(map[int64]*URLItem, len(records))` alongside `m.urls`.
  2. Guard `if item.Sequence > 0` before inserting into `m.bySeq` (consistent with `GetBySequence` returning `nil, false` for `seq <= 0`).
  3. On duplicate `item.Normalized` inside `records`, decrement `m.stats` for the overwritten entry and delete `old.Sequence` from `m.bySeq` if `m.bySeq[old.Sequence] == old` so no stale pointer survives.
  4. On duplicate `item.Sequence` across two different `Normalized` URLs, `state.ValidateForRecovery` already rejects duplicate sequences `[VERIFIED: internal/state/recovery.go:135-141]`; in direct `Manager.Restore` calls, overwriting `m.bySeq[item.Sequence] = &item` matches the non-deterministic existing contract without breaking invariants.
  5. Keep `m.nextSequence = maxSeq + 1` (gives `1` for empty `records`, matching existing behavior `[VERIFIED: internal/urlmanager/manager.go:443]`).

---

### Detailed Analysis 3: `GetStats()` Call Sites in Loops (`PERF-01`, D-04)

Production call site audit across all read files:
- **`Controller.scheduleDiscoveredLinks`** (`internal/controller/controller.go:774-797`):
  ```go
  for _, link := range links {
      // Respect max pages limit if configured (includes seed URL)
      if c.config.MaxPages > 0 {
          stats := c.urlManager.GetStats()
          if stats.TotalDiscovered >= c.config.MaxPages {
              return
          }
      }
      newlyScheduled, normURL, err := c.urlManager.TrySchedule(link, nextDepth)
      if err == nil && newlyScheduled && allowNewPending && frontier != nil {
          frontier.Enqueue(Job{
              URL:   normURL,
              Depth: nextDepth,
          }, now)
      }
  }
  ```
  **Fix:** Hoist the `GetStats()` check before the loop when `c.config.MaxPages > 0`:
  ```go
  discovered := 0
  if c.config.MaxPages > 0 {
      discovered = c.urlStore.GetStats().TotalDiscovered
      if discovered >= c.config.MaxPages {
          return
      }
  }
  for _, link := range links {
      if c.config.MaxPages > 0 && discovered >= c.config.MaxPages {
          return
      }
      newlyScheduled, normURL, err := c.urlStore.TrySchedule(link, nextDepth)
      if err == nil && newlyScheduled {
          discovered++
          if allowNewPending && frontier != nil {
              frontier.Enqueue(Job{
                  URL:   normURL,
                  Depth: nextDepth,
              }, now)
          }
      }
  }
  ```
  Wait: note an edge case for Phase 5 compatibility! Under a single-owner `URLStore` (`Controller.Run` is the only caller of `TrySchedule`), `discovered++` is exact and avoids even an `RLock` per link. (Under a future distributed multi-writer `URLStore`, the store itself or an `O(1)` `GetStats()` check would enforce global `MaxPages` — Phase 4's contract is explicitly single-owner per D-04.)
- No other production loops call `GetStats()` (`doSaveCheckpoint` uses `Snapshot()` at `controller.go:725`; `Controller.GetStats` at `controller.go:831`, `CrawlerService.GetStats` at `service.go:635`, and `cmd/crawlsync/main.go:258` are single calls).

---

### Detailed Analysis 4: Hash-Prefix Page Sharding & `ValidateSavedPath` (`PREP-02`, D-05 to D-10)

#### On-Disk Shard Layout
Current `savePageToDisk` (`internal/controller/worker.go:275-307`) computes:
```go
hash := sha256.Sum256([]byte(pageURL))
hashHex := hex.EncodeToString(hash[:])[:12]
filename := fmt.Sprintf("%s_%s.html", slug, hashHex)
```
`hex.EncodeToString` always produces lowercase `[0-9a-f]` characters.
- Shard prefix: `shard := hashHex[:2]` (256 buckets: `00`..`ff`, matches `IsValidShardDir`).
- Shard directory: `shardDir := filepath.Join(storageDir, shard)`.
- Full target path: `fullPath := filepath.Join(shardDir, filename)`.
- Atomic write (D-09): `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)`.
  - Verified in `internal/state/checkpoint.go:128-170`: `WriteAtomic` calls `os.MkdirAll(dir, 0755)`, `os.CreateTemp(dir, tmpPattern)`, `tmpFile.Sync()`, `tmpFile.Close()`, and `CommitFileWithBackup(tmpPath, targetPath, "")`.
  - `commitFileWithRename` (`internal/state/checkpoint.go:184-191`) creates any ephemeral rollback backup in `filepath.Dir(targetPath)` (also `shardDir`), keeping temp file, backup, and target on the same directory/volume for atomic `os.Rename`.

#### `IsValidShardDir` Helper (inside `internal/urlmanager/manager.go`)
```go
// IsValidShardDir reports whether name is a valid 1-level shard directory (exactly 2 lowercase hex chars).
func IsValidShardDir(name string) bool {
    if len(name) != 2 {
        return false
    }
    for i := 0; i < 2; i++ {
        c := name[i]
        if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
            return false
        }
    }
    return true
}
```
Prefer this over `regexp.MustCompile("^[0-9a-f]{2}$")` for zero allocation and guaranteed exact matching (no newline quirk). Exported so `LocalPageStore` or tests can reuse it if desired without duplicating the rule.

#### `ValidateSavedPath(storageDir, savedPath string) (string, error)` Rules & Edge Cases
Current implementation (`internal/urlmanager/manager.go:328-367`) enforces `filepath.Dir(absSaved) != absStorage` (line 345), which rejects sharded paths! Updated validation rules:

1. **Empty / trailing separator rejection:**
   - Reject `savedPath == ""` or `strings.TrimSpace(savedPath) == ""`.
   - Reject `strings.HasSuffix(savedPath, "/") || strings.HasSuffix(savedPath, "\\")` before `filepath.Abs` cleans trailing slashes away.
2. **Cross-platform separator normalization & `filepath.Abs`:**
   - `normalizedSaved := filepath.FromSlash(strings.ReplaceAll(savedPath, "\\", "/"))`
   - `absStorage, err1 := filepath.Abs(storageDir)`
   - `absSaved, err2 := filepath.Abs(normalizedSaved)`
   - Existing test `TestRestore_BackslashSavedPath` (`internal/urlmanager/manager_test.go:258-291`) relies on backslash normalization.
3. **Strict containment check (`filepath.Rel`):**
   - Helper `isStrictlyInside(base, target string) bool`:
     ```go
     rel, err := filepath.Rel(base, target)
     if err != nil || filepath.IsAbs(rel) || rel == "." || rel == ".." {
         return false
     }
     return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
     ```
   - Avoids the classic bug where naive `strings.HasPrefix(rel, "..")` falsely rejects a legitimate file named `..page.html`.
   - On Windows, `filepath.Rel` returns an error for mismatched drive letters (e.g., `C:\` vs `D:\`); `err != nil` rejects cleanly. (If drive-letter case differs like `c:\` vs `C:\`, `strings.EqualFold(filepath.VolumeName(absStorage), filepath.VolumeName(absSaved))` can be checked only if needed.)
4. **Depth-0 (legacy flat) & Depth-1 (sharded) layout check:**
   - Split `filepath.ToSlash(rel)` on `"/"`:
     - `len(parts) == 1`: valid flat legacy layout if `parts[0] != "" && parts[0] != "." && parts[0] != ".."`.
     - `len(parts) == 2`: valid sharded layout if `IsValidShardDir(parts[0])` AND `parts[1] != "" && parts[1] != "." && parts[1] != ".."`.
     - Any other `len(parts)` (0 or >= 3): reject with `"security violation: ..."`.
5. **Symlink / junction escape check (D-08):**
   - `realStorage, errS := filepath.EvalSymlinks(absStorage)`; if `errS != nil`, keep `realStorage = absStorage` (required when `storageDir` does not exist yet on disk, e.g. `recovery_test.go` tests using `"data/pages"`).
   - **Intermediate shard directory check (when `len(parts) == 2`):**
     - `shardDir := filepath.Join(absStorage, parts[0])`
     - Check `realShard, errD := filepath.EvalSymlinks(shardDir)`:
       - If `errD == nil`: verify `isStrictlyInside(realStorage, realShard)` — if false, return `"security violation: SavedPath symlink directory ..."`.
       - Else if `fi, lerr := os.Lstat(shardDir); lerr == nil && fi.Mode()&os.ModeSymlink != 0`: reject **dangling symlink** with `"security violation: SavedPath symlink directory ..."`.
   - **Target file check (`absSaved`):**
     - If `realTarget, errSym := filepath.EvalSymlinks(absSaved); errSym == nil`: verify `isStrictlyInside(realStorage, realTarget)` — if false, return `"security violation: SavedPath symlink ..."`.
     - Else if `fi, lerr := os.Lstat(absSaved); lerr == nil && fi.Mode()&os.ModeSymlink != 0`: reject **dangling symlink** with `"security violation: SavedPath symlink ..."`.
   - **Preserve error message substrings!** Existing callers/tests depend on:
     - `"security violation"` checked by `internal/state/recovery_test.go:296,488,517`.
     - `"symlink"` checked by `URLManager.Restore` at `internal/urlmanager/manager.go:406` (`if strings.Contains(pathErr.Error(), "symlink")`).
   - **Defense-in-depth note for `LocalPageStore.Save`:** Before calling `state.WriteAtomic(shardDir, fullPath, ...)`, verify `shardDir` (if it already exists) does not resolve via `EvalSymlinks` or `os.Lstat` symlink outside `storageDir`, preventing writes through a pre-planted symlinked shard directory.

#### Existing Callers & Tests Affected by Sharding
| File | Line | Behavior | Action Needed |
|------|------|----------|---------------|
| `internal/state/recovery.go` | 219–222 | Calls `urlmanager.ValidateSavedPath(targetStorageDir, item.SavedPath)` | No code change needed; inherits updated rules. |
| `internal/urlmanager/manager.go` | 404–408 | Calls `ValidateSavedPath(opts.StorageDir, item.SavedPath)` | No code change needed; inherits updated rules. |
| `internal/controller/controller_test.go` | 142 | `TestController_CompleteGraphCrawl`: `os.ReadDir(cfg.StorageDir)` expects `len(files) == 4` | **UPDATE** to `filepath.WalkDir` counting `.html` files (and assert parent dir is valid 2-hex shard). |
| `internal/controller/controller_test.go` | 634 | `TestController_ShutdownResultDraining`: `os.ReadDir(cfg.StorageDir)` counts `!e.IsDir() && filepath.Ext(e.Name()) == ".html"` | **UPDATE** to `filepath.WalkDir` counting `.html` files. |
| `internal/controller/controller_test.go` | 2059 | `TestController_RobotsCompliance/DefaultBlocked`: `os.ReadDir(cfg.StorageDir)` expects `len(entries) == 2` | **UPDATE** to `filepath.WalkDir` counting `.html` files. |
| `scripts/run_e2e_mock.py` | 242, 314, 369, 412 | Uses `glob.glob(os.path.join(pages_dir, "**", "*.html"), recursive=True)` | No change needed — already recursive! |

---

### Detailed Analysis 5: Minimal Consumer-Defined Interfaces (`PREP-01`, D-11, D-12)

#### Exact Consumer Call-Site Method Signatures

**1. `controller.Frontier` (in `internal/controller`, implemented by `*HostFrontier`):**
Every method called by `Controller` (`internal/controller/controller.go`):
```go
// Frontier is the single-owner scheduling seam used by Controller.Run.
// Implementations are NOT required to be goroutine-safe; only Controller.Run calls it.
type Frontier interface {
    Len() int
    Enqueue(job Job, now time.Time)
    ScheduleRetry(job Job, nextRetryAt, now time.Time)
    ObserveCrawlDelay(hostKey string, crawlDelay time.Duration, now time.Time)
    SetHostCooldown(hostKey string, until, now time.Time)
    PeekReady(now time.Time) (job Job, hostKey string, fromRetry bool, ok bool, wakeAt time.Time)
    ConfirmDispatched(hostKey string, fromRetry bool, now time.Time)
    ShiftBackoffs(delta time.Duration, now time.Time)
}

var _ Frontier = (*HostFrontier)(nil)
```
Call sites verified: `Len` (`controller.go:304,356`), `Enqueue` (`controller.go:283,292,300,792`), `ScheduleRetry` (`controller.go:298,669`), `ObserveCrawlDelay` (`controller.go:644,696`), `SetHostCooldown` (`controller.go:674,686`), `PeekReady` (`controller.go:370`), `ConfirmDispatched` (`controller.go:467`), `ShiftBackoffs` (`controller.go:344`).

**2. `controller.URLStore` (in `internal/controller`, implemented by `*urlmanager.Manager`):**
Every method called by `Controller` (`internal/controller/controller.go`):
```go
// URLStore is the deduplication, status transition, and snapshot seam required by Controller.
type URLStore interface {
    TrySchedule(rawURL string, depth int) (bool, string, error)
    MarkInProgress(normURL string) error
    MarkCompletedWithMetadata(normURL string, statusCode int, size int64, duration time.Duration, savedPath string) error
    MarkFailed(normURL string, statusCode int, err error) error
    MarkRetrying(normURL string, statusCode int, err error, retryCount int, nextRetryAt time.Time) error
    GetStats() urlmanager.Stats
    Snapshot() urlmanager.Snapshot
    GetPendingItems() []urlmanager.URLItem
    GetRetryingItems() []urlmanager.URLItem
    ShiftRetryingNextRetryAt(delta time.Duration)
}

var _ URLStore = (*urlmanager.Manager)(nil)
```
Call sites verified: `TrySchedule` (`controller.go:278,790`), `GetPendingItems` (`controller.go:286`), `GetRetryingItems` (`controller.go:293`), `ShiftRetryingNextRetryAt` (`controller.go:345`), `MarkInProgress` (`controller.go:472`), `MarkFailed` (`controller.go:652,679`), `MarkRetrying` (`controller.go:665`), `MarkCompletedWithMetadata` (`controller.go:691`), `Snapshot` (`controller.go:725`), `GetStats` (`controller.go:782,831`).
- **Backward compatibility for `GetURLManager()`** (`controller.go:836`, called in `controller_test.go:1899`):
  ```go
  func (c *Controller) GetURLManager() *urlmanager.Manager {
      mgr, _ := c.urlStore.(*urlmanager.Manager)
      return mgr
  }
  ```
  (Optionally also expose `func (c *Controller) GetURLStore() URLStore { return c.urlStore }`.)

**3. `controller.SessionStore` (in `internal/controller`, implemented by `*state.CheckpointManager`):**
Every method called by `Controller` (`internal/controller/controller.go`):
```go
// SessionStore is the checkpoint persistence seam required by Controller.
type SessionStore interface {
    Save(sessionID string, cfg state.CheckpointConfig, snap urlmanager.Snapshot, elapsed ...time.Duration) (*state.Checkpoint, error)
    SaveCount() int64
    SetSaveCount(seq int64)
}

var _ SessionStore = (*state.CheckpointManager)(nil)
```
Call sites verified: `SetSaveCount` (`controller.go:189`), `Save` (`controller.go:742`), `SaveCount` (via `ctrl.CheckpointManager().SaveCount()` in `controller_test.go:1983,1989`).
- **Backward compatibility for `CheckpointManager()`** (`controller.go:821`):
  ```go
  func (c *Controller) CheckpointManager() *state.CheckpointManager {
      cm, _ := c.sessionStore.(*state.CheckpointManager)
      return cm
  }
  ```

**4. `controller.PageStore` + `LocalPageStore` (in `internal/controller/pagestore.go`):**
```go
// PageStore abstracts HTML page blob persistence and path validation (used by WorkerPool
// and prepared for Phase 6 S3/R2 export backends).
type PageStore interface {
    Save(pageURL string, body []byte) (savedPath string, err error)
    Read(savedPath string) ([]byte, error)
    Validate(savedPath string) (string, error)
}

var _ PageStore = (*LocalPageStore)(nil)
```
- `LocalPageStore` fields: `storageDir string` (defaults to `filepath.Join("data", "pages")` if empty).
- `Save(pageURL, body)`: builds `<slug>_<hashHex>.html` (same slug sanitization & 12-hex-char SHA-256 prefix as existing `worker.go:281-299`), computes `shard := hashHex[:2]`, `shardDir := filepath.Join(s.storageDir, shard)`, validates `shardDir` does not escape via symlink if it already exists, calls `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)`, returns `fullPath`.
- `Validate(savedPath)`: calls `urlmanager.ValidateSavedPath(s.storageDir, savedPath)`.
- `Read(savedPath)`: calls `absPath, err := s.Validate(savedPath)` first, then `os.ReadFile(absPath)`.

**5. `server.URLStore` (narrow consumer-defined read seam in `internal/server/service.go`):**
`CrawlerService` only calls 3 read methods on `s.activeManager` (`service.go:635,647,660`):
```go
// URLStore is the read-only URL query seam consumed by CrawlerService.
type URLStore interface {
    GetStats() urlmanager.Stats
    GetFilteredURLs(opts urlmanager.URLFilterOptions) (items []urlmanager.URLItem, total int, filtered int)
    GetBySequence(seq int64) (*urlmanager.URLItem, bool)
}

var _ URLStore = (*urlmanager.Manager)(nil)
```
Note: `startSessionInternal` (`service.go:292,332`) calls the package-level `state.LoadWithFallback` and `urlmanager.NewManager().Restore(...)` directly when initializing a new or resumed session. `CrawlerService` does **not** hold a `*state.CheckpointManager` field — so do NOT fabricate an unused `server.SessionStore` interface on `*state.CheckpointManager` unless adding a checkpoint-loader hook for tests (e.g., an optional `LoadCheckpoint` field on `ServiceOptions` if test injection is needed).

#### Backward-Compatible Constructors & Options (D-12)
- `controller.Deps`:
  ```go
  // Deps allows optional injection of alternate Frontier, URLStore, SessionStore, and PageStore implementations.
  // Any nil field falls back to the default single-node implementation.
  type Deps struct {
      URLStore        URLStore
      SessionStore    SessionStore
      PageStore       PageStore
      FrontierFactory func(userDelay time.Duration, respectRobots bool, workerCount int) Frontier
  }
  ```
- `NewController(cfg Config, mgr *urlmanager.Manager) (*Controller, error)` — unchanged signature; delegates to `NewControllerWithDeps(cfg, Deps{URLStore: mgr})`.
  - **Typed-nil trap in Go!** If a caller passes a typed `(*urlmanager.Manager)(nil)` into `Deps{URLStore: mgr}`, the interface value `deps.URLStore` is **non-nil**! Always guard in `NewController(cfg, mgr)`:
    ```go
    var deps Deps
    if mgr != nil {
        deps.URLStore = mgr
    }
    return NewControllerWithDeps(cfg, deps)
    ```
- `NewControllerWithDeps(cfg Config, deps Deps) (*Controller, error)` — populates nil fields with defaults (`urlmanager.NewManager()`, `state.NewCheckpointManager(cfg.CheckpointDir)`, `NewLocalPageStore(cfg.StorageDir)`, `NewHostFrontier`). Passes `pageStore` to `wp.SetPageStore(pageStore)`.
  - Inside `Controller.Run`, construct `frontier` via `c.frontierFactory(c.config.EffectiveDomainDelay(), c.config.EffectiveRespectRobots(), min(c.config.WorkerCount, 3))` — keeping `HostFrontier` single-owner and freshly built per `Run`.
- `NewWorkerPool(count int, f *fetcher.Fetcher, storageDir string, sameDomain bool) *WorkerPool` — unchanged signature; sets `wp.pageStore = NewLocalPageStore(storageDir)`.
- `func (wp *WorkerPool) SetPageStore(store PageStore)` — updates `wp.pageStore` (falling back to `NewLocalPageStore(wp.storageDir)` if `store == nil`).
- `server.NewCrawlerService(opts ServiceOptions) *CrawlerService` — unchanged signature; changes `activeManager` field type from `*urlmanager.Manager` to `URLStore` (zero callers in `service_test.go` access `activeManager` directly `[VERIFIED: internal/server/service_test.go:1-1421]`).

### Anti-Patterns to Avoid
- **Typed-nil interface injection:** Passing `(*urlmanager.Manager)(nil)` directly into `Deps{URLStore: mgr}` without `if mgr != nil` creates a non-nil interface holding a nil pointer, panicking at runtime.
- **Monolithic `internal/store` package:** Violates D-11 and adds premature coupling ahead of Phase 5 distributed requirements.
- **Dense slice `[]*URLItem` for `bySeq`:** Unbounded memory allocation on sparse or crafted high `Sequence` IDs in checkpoints.
- **Passing root `storageDir` to `state.WriteAtomic` for sharded files:** Violates D-09 and breaks same-directory atomic `os.Rename` and automatic shard dir creation.
- **Naive `strings.HasPrefix(rel, "..")` check:** Rejects valid filenames beginning with `..` (e.g., `..index.html`); always use `rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))`.
- **Migrating legacy flat HTML files in-place:** Explicitly out of scope per D-06.
- **Adding mutexes inside `HostFrontier`:** Violates single-owner event-loop contract (`04-CONTEXT.md`).
- **Holding `s.mu` across blocking calls in `CrawlerService`:** Preserve existing lock discipline (`internal/server/service.go:118-120`).

## Don't Hand-Roll

| Problem | Don't Build | Use Instead | Why |
|---------|-------------|-------------|-----|
| Atomic temp file + fsync + rollback rename | Custom `os.WriteFile` / rename logic | `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` | Already handles `MkdirAll`, `Sync()`, rollback backup, and cleanup on error `[VERIFIED: internal/state/checkpoint.go:128-170]`. |
| Path traversal & symlink verification | Separate checks in `worker`, `state`, and `urlmanager` | Single `urlmanager.ValidateSavedPath(storageDir, savedPath)` | Already shared by `state.ValidateForRecovery` and `Manager.Restore`; guarantees consistent security policy. |
| URL hashing for shard prefix | Second hash pass (MD5/FNV) | First 2 chars of existing `sha256.Sum256([]byte(pageURL))` hex | Zero extra hashing cost; guaranteed lowercase `[0-9a-f]{2}` uniform 256-bucket distribution. |
| Deep copy of `URLItem` (`NextRetryAt`) | Shallow struct copy `*item` | Existing `cloneURLItem(item)` | Prevents data races on `*time.Time` outside `m.mu` `[VERIFIED: internal/urlmanager/manager.go:57-67]`. |

## Common Pitfalls

### Pitfall 1: `MarkFailed` with `err == nil` Preserving `RobotsBlockedErrorPrefix`
**What goes wrong:** Decrementing `RobotsBlocked` only when `err != nil` or computing deltas *after* mutating `item.Status` leaves `stats.RobotsBlocked` permanently skewed.
**Why it happens:** `MarkFailed` only overwrites `item.ErrorMessage` when `err != nil` `[VERIFIED: internal/urlmanager/manager.go:193-195]`.
**How to avoid:** Always call `applyStatusDelta(&m.stats, item.Status, item.ErrorMessage, -1)` **before** modifying `item`, then call `applyStatusDelta(&m.stats, item.Status, item.ErrorMessage, +1)` **after**.

### Pitfall 2: Breaking Existing `os.ReadDir(cfg.StorageDir)` Unit Tests
**What goes wrong:** `TestController_CompleteGraphCrawl`, `TestController_ShutdownResultDraining`, and `TestController_RobotsCompliance/DefaultBlocked` fail immediately once `LocalPageStore` writes into `<storageDir>/<ab>/`.
**Why it happens:** `os.ReadDir` is non-recursive and counts shard directories instead of `.html` files.
**How to avoid:** Update all 3 tests to walk `cfg.StorageDir` with `filepath.WalkDir`, counting regular `.html` files and verifying shard layout (`IsValidShardDir`).

### Pitfall 3: Dangling Symlinks Bypassing `filepath.EvalSymlinks`
**What goes wrong:** `filepath.EvalSymlinks` returns `os.ErrNotExist` for a dangling symlink (e.g., `<storageDir>/aa -> /nonexistent/outside`), so ignoring non-nil errors lets it pass validation.
**Why it happens:** Existing `ValidateSavedPath` only checks `if realDir, errD := filepath.EvalSymlinks(...); errD == nil` `[VERIFIED: internal/urlmanager/manager.go:353,359]`.
**How to avoid:** When `EvalSymlinks` returns an error on `shardDir` or `absSaved`, follow up with `os.Lstat`; if `fi.Mode()&os.ModeSymlink != 0`, reject with `"security violation: SavedPath symlink ..."`.

### Pitfall 4: Losing `"symlink"` or `"security violation"` Substrings in Error Messages
**What goes wrong:** `Manager.Restore` stops logging `[URLManager SECURITY]` notices, and existing tests fail substring checks.
**Why it happens:** `Manager.Restore` checks `strings.Contains(pathErr.Error(), "symlink")` `[VERIFIED: internal/urlmanager/manager.go:406]`, and `recovery_test.go` checks `strings.Contains(err.Error(), "security violation")` `[VERIFIED: internal/state/recovery_test.go:296,488,517]`.
**How to avoid:** Preserve exact prefixes `"security violation:"` for all rejections and include `"symlink"` on every symlink/junction escape or dangling symlink error.

### Pitfall 5: Windows `os.Symlink` Permission Limitations
**What goes wrong:** Symlink tests fail on Windows hosts without Developer Mode or elevation.
**Why it happens:** Windows restricts symlink creation by default.
**How to avoid:** Follow existing repo pattern in `internal/state/recovery_test.go:473-475` (`if err := os.Symlink(...); err != nil { t.Skipf(...) }` or `t.Logf(...)`). On Windows, `filepath.EvalSymlinks` resolves both symlinks and junctions when target exists.

### Pitfall 6: `Restore` With Duplicate Normalized URLs in Raw Records
**What goes wrong:** Direct unit tests or corrupt input bypassing `state.ValidateForRecovery` can pass two records with identical `Normalized` URLs, causing `m.stats.TotalDiscovered` to exceed `len(m.urls)` and leaving stale pointers in `m.bySeq`.
**How to avoid:** In `Restore`, check `if old, exists := m.urls[item.Normalized]; exists` -> decrement `old`'s stats (`TotalDiscovered` and `applyStatusDelta(..., -1)`) and clean up `m.bySeq[old.Sequence]` if it points to `old` before inserting the replacement.

## Code Examples

### `LocalPageStore` Skeleton (Zero Cycle, Reuses `WriteAtomic` & `ValidateSavedPath`)
```go
// internal/controller/pagestore.go
package controller

import (
    "crypto/sha256"
    "encoding/hex"
    "fmt"
    "net/url"
    "os"
    "path/filepath"
    "strings"

    "crawlsync/internal/state"
    "crawlsync/internal/urlmanager"
)

type PageStore interface {
    Save(pageURL string, body []byte) (savedPath string, err error)
    Read(savedPath string) ([]byte, error)
    Validate(savedPath string) (string, error)
}

type LocalPageStore struct {
    storageDir string
}

var _ PageStore = (*LocalPageStore)(nil)

func NewLocalPageStore(storageDir string) *LocalPageStore {
    if storageDir == "" {
        storageDir = filepath.Join("data", "pages")
    }
    return &LocalPageStore{storageDir: storageDir}
}

func (s *LocalPageStore) Save(pageURL string, body []byte) (string, error) {
    parsed, err := url.Parse(pageURL)
    slug := "page"
    if err == nil {
        slug = parsed.Host + "_" + strings.Trim(parsed.Path, "/")
    }
    slug = invalidFileChars.ReplaceAllString(slug, "_")
    if len(slug) > 40 {
        slug = slug[:40]
    }

    hash := sha256.Sum256([]byte(pageURL))
    hashHex := hex.EncodeToString(hash[:])[:12]
    shard := hashHex[:2] // [0-9a-f]{2}, 256 buckets

    shardDir := filepath.Join(s.storageDir, shard)
    filename := fmt.Sprintf("%s_%s.html", slug, hashHex)
    fullPath := filepath.Join(shardDir, filename)
    tmpPattern := fmt.Sprintf("%s_%s-*.tmp", slug, hashHex)

    // Defense-in-depth: refuse to write through a pre-existing symlinked shard dir or target file.
    if _, err := s.Validate(fullPath); err != nil {
        return "", fmt.Errorf("page path validation failed for %s: %w", fullPath, err)
    }

    if err := state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body); err != nil {
        return "", fmt.Errorf("atomic page write failed for %s: %w", fullPath, err)
    }
    return fullPath, nil
}

func (s *LocalPageStore) Validate(savedPath string) (string, error) {
    return urlmanager.ValidateSavedPath(s.storageDir, savedPath)
}

func (s *LocalPageStore) Read(savedPath string) ([]byte, error) {
    absPath, err := s.Validate(savedPath)
    if err != nil {
        return nil, err
    }
    return os.ReadFile(absPath)
}
```
Note: `LocalPageStore.Save` validates `fullPath` *before* calling `WriteAtomic`, which works cleanly even when `s.storageDir` and `shardDir` do not exist yet (because `ValidateSavedPath` falls back to `absStorage` when `EvalSymlinks` returns not-exist, while still rejecting pre-existing symlinks and dangling symlinks).

## State of the Art

| Old Approach | Current Approach | When Changed | Impact |
|--------------|------------------|--------------|--------|
| Flat `data/pages/<slug>_<hash>.html` | 1-level 256-bucket `data/pages/<ab>/<slug>_<hash>.html` (flat legacy resumable in-place) | Phase 4 (D-05, D-06) | Avoids OS directory entry scan bottlenecks at tens/hundreds of thousands of pages while keeping `SchemaVersion = 1`. |
| Concrete `*HostFrontier`, `*urlmanager.Manager`, `*state.CheckpointManager` fields | Consumer-defined `Frontier`, `URLStore`, `SessionStore`, `PageStore` interfaces | Phase 4 (D-11, D-12) | Enables Phase 5 distributed backends and Phase 6 S3/R2 export without rewriting `WorkerPool`/`Fetcher`. |
| `O(N)` full-map scan in `GetStats()`, `GetBySequence()`, and per-link loop in `scheduleDiscoveredLinks` | `O(1)` incremental counters, `O(1)` `bySeq map[int64]*URLItem`, single pre-loop `MaxPages` check | Phase 4 (`PERF-01`, D-01–D-04) | Eliminates `O(N^2)` link scheduling overhead on large crawls ahead of Phase 5. |

## Assumptions Log

| # | Claim | Section | Risk if Wrong |
|---|-------|---------|---------------|
| A1 | Host shell toolchain (`go`, `python`, `scripts/ci.ps1`) is available during execution even though `run_command` was not used in this research turn. | Environment Availability | Executor must run `go vet ./...`, `go test -count=1 -race ./...`, and `scripts/ci.ps1 -StrictHttpErrors` to verify. |
| A2 | `internal/fetcher` has no internal package imports that would affect the DAG (not opened this session). | Architecture Patterns | Low — Phase 4 does not modify `internal/fetcher`. |

## Open Questions

1. **Should `PageStore` stay in `internal/controller` or be shared with Phase 6 export?**
   - What we know: Placing `PageStore` in `internal/controller/pagestore.go` avoids import cycles and follows D-11 (no premature `internal/store` package). Go structural typing allows Phase 6 S3/R2 adapters to satisfy `PageStore` without even importing `internal/controller`.
   - Recommendation: Keep `PageStore` and `LocalPageStore` in `internal/controller/pagestore.go`.

2. **Should `ROADMAP.md`, `REQUIREMENTS.md`, and `STATE.md` edits be checked against D-01?**
   - What we know: `REQUIREMENTS.md` and `ROADMAP.md` already reflect `PERF-01` promoted into Phase 4 `[VERIFIED: .planning/REQUIREMENTS.md:45,75]`, `[VERIFIED: .planning/ROADMAP.md:83-89]`. The planner/executor should verify `STATE.md` is aligned as well.

## Environment Availability

`run_command` was not invoked during this research session due to the known host shell limitation (`-1073741502`). All findings are grounded in direct source reads.

| Dependency | Required By | Available | Version | Fallback |
|------------|------------|-----------|---------|----------|
| Go toolchain | Build, vet, `-race` tests | `[ASSUMED]` (not probed) | `go 1.27.3` declared in `go.mod:3` | — |
| Python 3 | `scripts/run_e2e_mock.py` via `scripts/ci.ps1` | `[ASSUMED]` (not probed) | — | Run `go vet` + `go test -count=1 -race ./...` directly |

## Validation Architecture

`workflow.nyquist_validation` is `true` in `.planning/config.json` `[VERIFIED: .planning/config.json:25]`.

### Test Framework
| Property | Value |
|----------|-------|
| Framework | Go standard library `testing` (race detector enabled) + Python E2E (`scripts/run_e2e_mock.py`) |
| Config file | `go.mod` (`go 1.27.3`), `scripts/ci.ps1` |
| Quick run command | `go test -count=1 -race ./internal/urlmanager ./internal/state ./internal/controller ./internal/server` |
| Full suite command | `go vet ./...; go test -count=1 -race ./...` (and `scripts/ci.ps1 -StrictHttpErrors` for phase gate) |

### Phase Requirements → Test Map
| Req ID | Behavior | Test Type | Automated Command | File Exists? |
|--------|----------|-----------|-------------------|-------------|
| **PERF-01** | Incremental `stats` parity across `TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed` (incl. `err == nil` & `RobotsBlockedErrorPrefix`), `MarkRetrying`, `Restore` (demotions, `RetryFailed`, duplicate normalized URLs) | unit + race | `go test -count=1 -race -run TestURLManager_IncrementalStatsParity ./internal/urlmanager` | ❌ Wave 1 (add to `internal/urlmanager/manager_test.go`) |
| **PERF-01** | `GetBySequence(seq)` `O(1)` lookup with sparse/non-contiguous `Restore` sequences, `seq <= 0`, deep-copy isolation | unit + race | `go test -count=1 -race -run TestURLManager_BySequenceIndex ./internal/urlmanager` | ❌ Wave 1 (add to `internal/urlmanager/manager_test.go`) |
| **PERF-01** | `GetStats()` & `GetBySequence()` constant-time microbenchmarks (10k URLs) | benchmark | `go test -bench="Benchmark(GetStats|GetBySequence)" -benchmem ./internal/urlmanager` | ❌ Wave 1 (add to `internal/urlmanager/manager_test.go`) |
| **PERF-01** | `Controller.scheduleDiscoveredLinks` calls `GetStats()` at most once (zero calls inside link loop) while enforcing `MaxPages` with duplicate links | unit (fake `URLStore` call counter) | `go test -count=1 -race -run TestController_ScheduleDiscoveredLinks_MaxPagesNoLoopScan ./internal/controller` | ❌ Wave 2 (add to `internal/controller/controller_test.go`) |
| **PREP-02** | `ValidateSavedPath` accepts depth-0 flat and depth-1 `[0-9a-f]{2}` shard paths; rejects uppercase (`AA`), non-hex (`gg`), wrong len (`a`, `abc`), depth >= 2 (`ab/cd/f.html`), `..` traversal, Windows `\..\..\`, trailing slash, empty, absolute escapes, symlinked shard dir/file & dangling symlinks | unit | `go test -count=1 -race -run TestValidateSavedPath_ShardedAndSecurity ./internal/urlmanager` | ❌ Wave 1 (add to `internal/urlmanager/manager_test.go`) |
| **PREP-02** | `state.ValidateForRecovery` & `Manager.Restore` resume both legacy flat AND 1-level sharded checkpoints in-place; reject invalid shard dirs & symlinked shard dirs | integration | `go test -count=1 -race -run TestRecovery_ShardedAndLegacyLayouts ./internal/state` | ❌ Wave 1 (add to `internal/state/recovery_test.go`) |
| **PREP-02** | `LocalPageStore` writes `<dir>/<ab>/<slug>_<hash>.html`, creates shard dir via `WriteAtomic(shardDir, ...)`, validates before `Read`/`Save`, no `.tmp` leftovers | unit | `go test -count=1 -race -run TestLocalPageStore ./internal/controller` | ❌ Wave 2 (add `internal/controller/pagestore_test.go`) |
| **PREP-02** | Existing `os.ReadDir` controller tests pass with sharded storage via `filepath.WalkDir` | unit + race | `go test -count=1 -race -run "TestController_(CompleteGraphCrawl|ShutdownResultDraining|RobotsCompliance)" ./internal/controller` | ✅ Update (`internal/controller/controller_test.go:142,634,2059`) |
| **PREP-01** | Compile-time interface checks + `NewControllerWithDeps` (fake `Frontier`, `URLStore`, `SessionStore`, `PageStore`) + typed-nil `NewController(cfg, nil)` + `WorkerPool.SetPageStore` | unit + race | `go test -count=1 -race -run TestController_WithDepsAndPageStore ./internal/controller` | ❌ Wave 2 (add to `internal/controller/controller_test.go`) |
| **PREP-01** | `CrawlerService` consumes narrow `server.URLStore` (read-only) cleanly under `-race` | unit + race | `go test -count=1 -race -run TestService_URLStoreInterface ./internal/server` | ❌ Wave 3 (add to `internal/server/service_test.go`) |
| **ALL** | Full repo static check, race test suite, and mock-site E2E | gate | `scripts/ci.ps1 -StrictHttpErrors` | ✅ (`scripts/ci.ps1`) |

### Sampling Rate
- **Per task commit:** `go test -count=1 -race` on the touched package(s)
- **Per wave merge:** `go test -count=1 -race ./internal/urlmanager ./internal/state ./internal/controller ./internal/server`
- **Phase gate:** `go vet ./...`, `go test -count=1 -race ./...`, and `scripts/ci.ps1 -StrictHttpErrors` green before verification

### Wave 0 Gaps
None — existing Go `testing` infrastructure and `scripts/ci.ps1` cover all phase requirements.

## Security Domain

`security_enforcement` is `true` at ASVS Level 1 `[VERIFIED: .planning/config.json:47-49]`.

### Applicable ASVS Categories
| ASVS Category | Applies | Standard Control |
|---------------|---------|-----------------|
| V2 Authentication | no | Deferred (`SEC-01` in `v2`); no auth added in Phase 4. |
| V3 Session Management | no | Crawl session IDs remain unchanged (`state.GenerateSessionID`). |
| V4 Access Control | no | Local operator tool; `AllowLocal` SSRF boundary untouched. |
| V5 Input Validation | yes | Strict `ValidateSavedPath` depth/hex/traversal checks + `state.ValidateForRecovery` untrusted checkpoint checks. |
| V6 Cryptography | no | Reuses existing `crypto/sha256` URL hash prefix for non-secret bucketing only. |

### Known Threat Patterns for Phase 4
| ID | Pattern | STRIDE | Standard Mitigation |
|----|---------|--------|---------------------|
| **T-04-01** | Path traversal via crafted `SavedPath` in checkpoint (`../`, `..\`, uppercase/non-hex shard, depth >= 2, trailing slash, `..foo.html` bypass) | Tampering | Strict `filepath.Rel` containment + `parts` length (1 or 2) + `IsValidShardDir` (`[0-9a-f]{2}`) + trailing separator rejection in `urlmanager.ValidateSavedPath`. |
| **T-04-02** | Symlink / junction escape or dangling symlink at `<storageDir>/<ab>` shard dir or `<storageDir>/<ab>/<file>` target | Tampering / Info Disclosure | `filepath.EvalSymlinks` on `absStorage`, `shardDir`, and `absSaved` verifying strict containment inside `realStorage`, plus `os.Lstat` dangling symlink rejection. |
| **T-04-03** | Arbitrary file read via `PageStore.Read(savedPath)` | Info Disclosure | `LocalPageStore.Read` calls `s.Validate(savedPath)` before `os.ReadFile`; never reads unvalidated paths. |
| **T-04-04** | Memory exhaustion DoS via sparse/huge `Sequence` values in checkpoint | Denial of Service | Use `map[int64]*URLItem` for `bySeq` instead of a dense slice indexed by `Sequence`. |
| **T-04-05** | Cross-directory non-atomic write or partial HTML file | Integrity | Pass `shardDir` (not root `storageDir`) to `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` (D-09). |
| **T-04-06** | Pre-planted symlinked shard dir write-through (TOCTOU) | Tampering | `LocalPageStore.Save` validates `fullPath` via `ValidateSavedPath` before `state.WriteAtomic`. |
| **T-04-07** | Incremental counter drift (`RobotsBlocked` mismatch) | Integrity / Repudiation | Remove-before-mutate / add-after-mutate `applyStatusDelta` helper tested for exact parity against full-map scan. |

## Sources

### Primary (HIGH confidence — read verbatim this session)
- `.planning/phases/04-distributed-interfaces-storage-decoupling/04-CONTEXT.md` (lines 1–124) — locked decisions D-01 through D-12
- `.planning/REQUIREMENTS.md` (lines 1–80) — `PREP-01`, `PREP-02`, `PERF-01`
- `.planning/ROADMAP.md` (lines 1–126) — Phase 4 goal and success criteria
- `.planning/config.json` (lines 1–72) — `nyquist_validation: true`, `security_enforcement: true`, `security_asvs_level: 1`
- `go.mod` (lines 1–10) — Go version & direct dependencies
- `internal/urlmanager/manager.go` (lines 1–635) — `Manager`, mutators, `tallyItemStatus`, `GetStats`, `GetBySequence`, `ValidateSavedPath`, `Restore`
- `internal/urlmanager/manager_test.go` (lines 1–668) — existing unit & recovery tests
- `internal/urlmanager/normalize.go` (lines 1–100) — URL normalization rules
- `internal/state/checkpoint.go` (lines 1–287) — `SchemaVersion = 1`, `CheckpointManager`, `WriteAtomic`, `CommitFileWithBackup`
- `internal/state/recovery.go` (lines 1–258) — `LoadWithFallback`, `ValidateForRecovery`
- `internal/state/recovery_test.go` (lines 1–1097) — existing recovery & symlink tests
- `internal/state/checkpoint_test.go` (lines 1–348) — atomic rotation tests
- `internal/controller/worker.go` (lines 1–315) — `WorkerPool`, `savePageToDisk`
- `internal/controller/frontier.go` (lines 1–518) — `HostFrontier`
- `internal/controller/backoff.go` (lines 1–96) — `BackoffPolicy` defaults
- `internal/controller/controller.go` (lines 1–838) — `Controller`, `NewController`, `Run`, `scheduleDiscoveredLinks`
- `internal/controller/controller_test.go` (lines 1–3078) — identified 3 `os.ReadDir` tests needing `filepath.WalkDir` updates
- `internal/controller/recovery_test.go` (lines 1–953) — recovery integration tests
- `internal/controller/frontier_test.go` (lines 1–491) — frontier unit tests
- `internal/server/service.go` (lines 1–724) — `CrawlerService`
- `internal/server/handlers.go` (lines 1–504) — HTTP routing
- `internal/server/server.go` (lines 1–317) — server lifecycle
- `internal/server/service_test.go` (lines 1–1421) — service unit tests
- `internal/server/handlers_test.go` (lines 1–1312) — handler unit tests
- `cmd/crawlsync/main.go` (lines 1–415) — CLI entry point
- `scripts/ci.ps1` (lines 1–22) & `scripts/run_e2e_mock.py` (lines 1–575) — CI & recursive E2E checks

## Metadata

**Confidence breakdown:**
- Standard stack: HIGH — zero new dependencies; `go.mod` read verbatim.
- Architecture & interfaces: HIGH — every call site in `controller`, `server`, `state`, and `urlmanager` read verbatim.
- Pitfalls & security: HIGH — exact edge cases (`MarkFailed(err == nil)`, dangling symlinks, typed-nil interface, 3 `os.ReadDir` tests, sparse `bySeq` DoS) verified directly in source.

**Research date:** 2026-12-29
**Valid until:** 2027-01-28 (30 days; internal Go repo contracts)
