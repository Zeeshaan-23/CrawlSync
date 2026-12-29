# Phase 4: Distributed Interfaces & Storage Decoupling - Context

**Gathered:** 2026-12-29
**Status:** Ready for planning

<domain>
## Phase Boundary

Deliver `PREP-01`, `PREP-02`, and promoted `PERF-01`:
1. **`PREP-01` (Distributed Interfaces):** Extract minimal consumer-defined Go interfaces for `Frontier`, `URLStore`, `SessionStore`, and a `PageStore` seam (preparing for Phase 5 distributed storage and Phase 6 S3/R2 blob export) so `Controller`, `WorkerPool`, and `CrawlerService` decouple from concrete in-memory/local implementations without rewriting `WorkerPool`/`Fetcher` logic or breaking existing constructors.
2. **`PREP-02` (Hash-Prefix Page Sharding & Safe Resume):** Shard newly downloaded HTML files into 1-level 2-hex-char subdirectories (`<storageDir>/<ab>/<slug>_<hash>.html`, 256 buckets derived from the existing SHA-256 URL hash prefix) while keeping `ValidateSavedPath`, `state.ValidateForRecovery`, and `URLManager.Restore` compatible with both sharded and legacy flat (`<storageDir>/<file>.html`) checkpoints without migrating old files in-place. Preserve full path traversal and symlink protections across intermediate shard directories.
3. **`PERF-01` (Promoted from v2 — `O(1)` Stats & `MaxPages` Check):** Maintain incremental `O(1)` status counters inside `urlmanager.Manager` (keeping `GetStats()` constant-time under `RLock` and maintaining an accurate sequence index/slice for `GetBySequence` where beneficial) and eliminate the per-link full-map scan in `Controller.scheduleDiscoveredLinks` when `MaxPages > 0`.

Out of scope for Phase 4: Distributed Coordinator/Worker network topology, NATS/Redis/gRPC backends, task leases (`ACK`/`NACK`), worker heartbeats, shared distributed `RobotsCache` (`DIST-01` in Phase 5), asynchronous background checkpoint writer (`PERF-02` in `v2`), Markdown/ZIP export (Phase 6), and migrating existing flat `data/pages/*.html` files on disk.

</domain>

<decisions>
## Implementation Decisions

### Roadmap Scope Promotion (`PERF-01`)
- **D-01:** Promote **`PERF-01`** from `v2` into **Phase 4** ahead of Phase 5. Update `ROADMAP.md`, `REQUIREMENTS.md`, and `STATE.md` to reflect this approved scope change.
- **D-02:** `urlmanager.Manager` maintains incremental status counters (`TotalDiscovered`, `Pending`, `InProgress`, `Retrying`, `Completed`, `Failed`, `RobotsBlocked`) on every state mutation (`TrySchedule`, `MarkInProgress`, `MarkCompletedWithMetadata`, `MarkFailed`, `MarkRetrying`, `Restore`) so `GetStats()` runs in `O(1)` time without iterating `m.urls`. Verify counter parity against a full scan in tests (including `RobotsBlockedErrorPrefix` transitions and `Restore` demotions/retries).
- **D-03:** Maintain a sequence index (e.g., `bySeq map[int64]*URLItem` or append-only sequence slice guarded by `mu`) so `GetBySequence(seq)` runs in `O(1)` time instead of scanning `m.urls`, while keeping `Snapshot()` and `GetFilteredURLs()` semantics unchanged and race-free.
- **D-04:** Update `Controller.scheduleDiscoveredLinks` so `MaxPages` enforcement uses `O(1)` `GetStats().TotalDiscovered` (or checks a cached count updated only on newly scheduled URLs) with zero full-map scans inside the `for _, link := range links` loop.

### Page Storage Sharding & Resume Safety (`PREP-02`)
- **D-05:** Use a **1-level 2-hex-char hash-prefix shard layout**: `<storageDir>/<ab>/<slug>_<hash>.html` (256 buckets), where `<ab>` is the first two hex characters of the existing `sha256.Sum256([]byte(pageURL))` hash in `savePageToDisk` (`internal/controller/worker.go`). — **Reversibility:** `costly` — changing shard depth later requires updating `savePageToDisk`, `ValidateSavedPath`, and supporting multiple on-disk layouts during resume.
- **D-06:** Keep legacy flat-folder checkpoints (`<storageDir>/<file>.html`) **resumable in-place** with **no automatic file migration**. Keep `state.SchemaVersion = 1` unchanged since `URLItem.SavedPath` already records the full/relative saved path.
- **D-07:** Update `urlmanager.ValidateSavedPath(storageDir, savedPath)` (shared by `internal/state/recovery.go` and `URLManager.Restore`) to accept:
  1. Legacy flat layout: `<storageDir>/<file>` (depth 0), **and**
  2. Sharded layout: `<storageDir>/<ab>/<file>` where `<ab>` is strictly 2 lowercase hex characters (`[0-9a-f]{2}`) (depth 1).
  Reject deeper nesting, uppercase/non-hex shard names, `..` traversal, absolute escapes, and empty paths.
- **D-08:** Preserve and strengthen symlink protections in `ValidateSavedPath`: resolve `EvalSymlinks` on `absStorage`, any intermediate shard directory (`<storageDir>/<ab>`), and the target file (`absSaved`), verifying each resolved path remains strictly inside `realStorage`.
- **D-09:** Write sharded HTML files atomically into their shard directory by passing `shardDir` (not the root `storageDir`) as the `dir` argument to `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` so temp files are created inside the same directory as the target file for atomic `os.Rename` and automatic `os.MkdirAll(shardDir, 0755)`.
- **D-10:** Add unit and recovery tests covering **both** flat legacy and 1-level sharded layouts, invalid shard depths/names, traversal attempts (`../`), and symlinked shard directories/files (where OS permissions permit).

### Interface Seams & Package Layout (`PREP-01`)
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

</decisions>

<canonical_refs>
## Canonical References

**Downstream agents MUST read these before planning or implementing.**

### Project & Phase Planning
- `.planning/REQUIREMENTS.md` — `PREP-01`, `PREP-02`, and promoted `PERF-01` definitions
- `.planning/ROADMAP.md` — Phase 4 goal, success criteria, and updated Phase 1–5 status
- `.planning/PROJECT.md` — Phase 5 distributed goal and Phase 6 Any-Site Markdown + Images ZIP export context
- `.planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-CONTEXT.md` — Prior `HostFrontier`, `StatusRetrying`, and pause-freeze contracts

### Core Engine & Storage Code
- `internal/urlmanager/manager.go` — `Manager`, `TrySchedule`, status mutators, `GetStats`, `GetBySequence`, `ValidateSavedPath` (lines 328–367), `Restore` (lines 379–445)
- `internal/state/checkpoint.go` — `CheckpointManager`, `WriteAtomic` (lines 128–170), `CommitFileWithBackup`, `SchemaVersion = 1`
- `internal/state/recovery.go` — `ValidateForRecovery` (line 220 calls `urlmanager.ValidateSavedPath`)
- `internal/controller/worker.go` — `WorkerPool`, `savePageToDisk` (lines 275–307)
- `internal/controller/frontier.go` — `HostFrontier` scheduling methods
- `internal/controller/controller.go` — `Controller`, `NewController`, `Run`, `scheduleDiscoveredLinks` (lines 774–797)
- `internal/server/service.go` — `CrawlerService` usage of `*controller.Controller`, `*urlmanager.Manager`, and `*state.CheckpointManager`

</canonical_refs>

<code_context>
## Existing Code Insights

### Reusable Assets
- `state.WriteAtomic(dir, targetPath, backupPath, tmpPattern, data)` (`internal/state/checkpoint.go:128`): Already creates `dir` via `os.MkdirAll(dir, 0755)`, writes a temp file in `dir`, calls `Sync()`, and performs rollback-safe `CommitFileWithBackup`.
- `sha256.Sum256([]byte(pageURL))` (`internal/controller/worker.go:296`): Already computes a deterministic hex hash per page URL; taking `hashHex[:2]` yields a uniform 256-bucket shard prefix with zero extra hashing cost.
- `urlmanager.ValidateSavedPath(storageDir, savedPath)` (`internal/urlmanager/manager.go:328`): Single shared validation entry point called by both `state.ValidateForRecovery` and `URLManager.Restore`.
- `tallyItemStatus(stats *Stats, item *URLItem)` (`internal/urlmanager/manager.go:239`): Existing status-to-counter helper that can guide incremental delta helpers (`addItemStats` / `removeItemStats`).

### Established Patterns
- **Single-Owner Event Loop (`Controller.Run`):** `HostFrontier` has no internal mutex because it is owned exclusively by `Controller.Run`; the `Frontier` interface should preserve this single-owner contract (no spurious locking inside `HostFrontier`).
- **Backward-Compatible `SchemaVersion = 1`:** Checkpoints remain v1-compatible; existing flat-layout `SavedPath` entries continue to resume cleanly without migration.
- **No Unnecessary Package Cycles:** Dependency flow stays `urlmanager` -> `state` -> `controller` -> `server`. Consumer-defined interfaces respect this acyclic hierarchy cleanly.
- **Race-Free Verification:** All changes must pass `go vet ./...`, `go test -count=1 -race ./...`, and `scripts/ci.ps1 -StrictHttpErrors`.

### Integration Points
- `internal/controller/worker.go`: `savePageToDisk` delegates to `PageStore` (default `LocalPageStore`), creating `<storageDir>/<ab>/<slug>_<hash>.html` via `state.WriteAtomic(shardDir, fullPath, ...)`.
- `internal/urlmanager/manager.go`: `ValidateSavedPath` allows depth-0 flat files and depth-1 `[0-9a-f]{2}` shard dirs with full symlink walk; `Manager` tracks `stats Stats` incrementally and indexes sequences for `O(1)` `GetBySequence`.
- `internal/controller/controller.go`: `scheduleDiscoveredLinks` avoids per-link full-map scans; `Controller` holds `Frontier`, `URLStore`, and `SessionStore` interfaces with `NewController` keeping backward compatibility.
- `internal/server/service.go`: Consume interface seams cleanly where helpful without complicating lock discipline (`s.mu` never held across blocking calls).

</code_context>

<specifics>
## Specific Ideas

- Audit verified `cmd/crawlsync`, `internal/state`, `internal/urlmanager`, and `internal/controller` before Phase 4 planning:
  - `ValidateSavedPath` at `internal/urlmanager/manager.go:345` explicitly enforces `filepath.Dir(absSaved) != absStorage`, which would reject sharded paths on checkpoint recovery (`internal/state/recovery.go:220`) and `URLManager.Restore` (`internal/urlmanager/manager.go:404`) unless updated together with `savePageToDisk`.
  - `scheduleDiscoveredLinks` at `internal/controller/controller.go:782` calls `c.urlManager.GetStats()` inside the per-link loop when `MaxPages > 0`, while `GetStats()` scans all `m.urls` (`internal/urlmanager/manager.go:265`).
- All git commits remain manual until explicit user approval; `go test -count=1 -race ./...` must pass after execution.

</specifics>

<deferred>
## Deferred Ideas

- Asynchronous background checkpoint writer goroutine (`PERF-02` — `v2`)
- `Sitemap:` discovery from `robots.txt` & `<base href>`/`www.` normalization alignment (`POLITE-03` — `v2`)
- Optional API auth middleware (`SEC-01` — `v2`)
- Distributed Coordinator/Worker architecture, leases, heartbeats, shared `RobotsCache`, cluster dashboard (`DIST-01` — Phase 5)
- S3/R2 blob storage implementation and Markdown + Images ZIP export app (Phase 6 — uses `PageStore` seam prepared here)

</deferred>

---

*Phase: 04-distributed-interfaces-storage-decoupling*
*Context gathered: 2026-12-29*
