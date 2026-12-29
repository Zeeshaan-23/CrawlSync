# Phase 4: Distributed Interfaces & Storage Decoupling - Pattern Map

**Mapped:** 2026-12-29
**Files analyzed:** 11 (core & test files to modify/create)
**Analogs found:** 10 / 11

> Note on tracked-source gate: `run_command` exited with `-1073741502` in this host shell environment, so `git ls-files` could not be executed. All analogs below are repository source files under `internal/` read directly with `read_file` (no mirror or generated directories).

## File Classification

| New/Modified File | Role | Data Flow | Closest Analog | Match Quality |
|---|---|---|---|---|
| `internal/urlmanager/manager.go` (modify) | store / monitor | CRUD (in-memory, lock-guarded) + path validation | Self (`tallyItemStatus`, `ValidateSavedPath`, `Restore`) | exact |
| `internal/urlmanager/manager_test.go` (modify) | test | concurrent unit + invariant verification | Self (`TestURLManager_RobotsBlockedStatsAndRestore`, `TestURLManager_RetryingLifecycleAndIsolation`, `TestRestore_BackslashSavedPath`) | exact |
| `internal/state/recovery_test.go` (modify) | test | file-I/O + validation table-driven tests | Self (`TestRecovery_Validation_SymlinkEscapeRejected`, `TestRecovery_Validation_PathTraversalRejected`, `TestRecovery_Validation_WindowsPathTraversalRejected`, `TestIsDisallowedHostname`) | exact |
| `internal/controller/interfaces.go` (new — or colocated in `frontier.go` / `controller.go`) | contract / interface | request-response / single-owner scheduling | `internal/fetcher/robots.go` (`Transport http.RoundTripper` seam) & `internal/server/handlers.go` (`StaticFS fs.FS` seam) | partial |
| `internal/controller/pagestore.go` (new — or colocated in `worker.go`) | storage adapter | file-I/O (atomic write + path validation) | `internal/controller/worker.go` (`savePageToDisk`) + `internal/state/checkpoint.go` (`WriteAtomic`) | exact |
| `internal/controller/worker.go` (modify) | worker pool / service | request-response + file-I/O | Self (`SetRobotsPolicy`, `savePageToDisk`) | exact |
| `internal/controller/frontier.go` (modify, compile-time check only if needed) | scheduler | event-driven (single-owner, non-blocking) | Self (`HostFrontier`) | exact |
| `internal/controller/controller.go` (modify) | orchestrator / event loop | event-driven + control multiplexing | Self (`NewController`, `Run`, `scheduleDiscoveredLinks`) + `internal/fetcher/robots.go` (`RobotsConfig` DI) | exact |
| `internal/controller/controller_test.go` (modify) | test | integration + drain/sharding checks | Self (`TestController_CompleteGraphCrawl`, `TestController_ShutdownResultDraining`, `TestController_HandleCrawlResult_DrainPolicy`) | exact |
| `internal/controller/worker_test.go` (optional new) | test | file-I/O unit + symlink tests | `internal/state/recovery_test.go` (`TestRecovery_Validation_SymlinkEscapeRejected`) + `internal/state/checkpoint_test.go` (`TestCommitFile_RotationFailurePreservesBackup`) | role-match |
| `internal/server/service.go` (modify) | service / monitor | request-response + lifecycle state machine | Self (`ServiceOptions`, `NewCrawlerService`, `startSessionInternal`, `GetStats`/`GetURLs`/`GetURLBySequence`) | exact |

---

## Pattern Assignments

### `internal/urlmanager/manager.go` (store / monitor, CRUD + path validation)

**Analog:** Self (`internal/urlmanager/manager.go`)

**Existing counter helper to convert into incremental add/sub deltas** (lines 247–279):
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

func (m *Manager) GetStats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var stats Stats
	stats.TotalDiscovered = len(m.urls)

	for _, item := range m.urls {
		tallyItemStatus(&stats, item)
	}
	return stats
}
```
Reuse rule:
- Track `stats Stats` and `bySeq map[int64]*URLItem` (or sequence slice) inside `Manager` guarded by `m.mu`.
- Update `stats` on every mutation site:
  - `TrySchedule` (lines 113–145): add new pending item (`TotalDiscovered++`, `Pending++`), insert into sequence index.
  - `MarkInProgress` (lines 148–161): decrement old status/robots-blocked, set `StatusInProgress`, increment new.
  - `MarkCompletedWithMetadata` (lines 170–187): decrement old status/robots-blocked, clear `ErrorMessage`, set `StatusCompleted`, increment new. (`MarkCompleted` delegates here at line 166.)
  - `MarkFailed` (lines 190–206): decrement old status/robots-blocked, update `ErrorMessage`, set `StatusFailed`, increment new (including `RobotsBlocked` check using `strings.HasPrefix(item.ErrorMessage, RobotsBlockedErrorPrefix)`). Note: if `err == nil`, existing `item.ErrorMessage` is preserved — so decrement *before* mutating `Status`/`ErrorMessage`, and increment *after*!
  - `MarkRetrying` (lines 209–231): decrement old status/robots-blocked, update `ErrorMessage`, set `StatusRetrying`, increment new.
  - `Restore` (lines 379–452): reset `m.stats = Stats{}` and rebuild `m.bySeq` from scratch as records are restored (after demotion logic runs), incrementing `m.stats` via the same delta helper.
- `GetBySequence` (lines 516–531) currently scans `m.urls`; guard with `if seq <= 0 { return nil, false }` and return `cloneURLItem(item)` under `m.mu.RLock()`.
- `Snapshot()` (lines 288–317) can copy `m.stats` directly under `m.mu.RLock()` (or keep matching scan in tests to verify parity).
- Deep-copy invariant: always clone via `cloneURLItem(item)` (lines 61–71) so `NextRetryAt` pointers cannot leak outside `m.mu`.

**Existing path & symlink validation pattern to extend for depth-1 `[0-9a-f]{2}` shards** (lines 334–370):
```go
func ValidateSavedPath(storageDir, savedPath string) (string, error) {
	if savedPath == "" {
		return "", fmt.Errorf("security violation: empty SavedPath")
	}
	normalizedSaved := filepath.FromSlash(strings.ReplaceAll(savedPath, "\\", "/"))
	absStorage, err1 := filepath.Abs(storageDir)
	absSaved, err2 := filepath.Abs(normalizedSaved)
	if err1 != nil || err2 != nil {
		return "", fmt.Errorf("failed resolving storage paths for %q", savedPath)
	}

	rel, errRel := filepath.Rel(absStorage, absSaved)
	if errRel != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("security violation: SavedPath %q points outside storage directory %q", savedPath, storageDir)
	}
	if filepath.Dir(absSaved) != absStorage {
		return "", fmt.Errorf("security violation: SavedPath %q is not in storage directory %q", savedPath, storageDir)
	}

	realStorage, errS := filepath.EvalSymlinks(absStorage)
	if errS != nil {
		realStorage = absStorage
	}
	if realDir, errD := filepath.EvalSymlinks(filepath.Dir(absSaved)); errD == nil {
		relDir, errDirRel := filepath.Rel(realStorage, realDir)
		if errDirRel != nil || strings.HasPrefix(relDir, "..") || filepath.IsAbs(relDir) {
			return "", fmt.Errorf("security violation: SavedPath directory %q resolves outside storage directory (target %q)", filepath.Dir(absSaved), realDir)
		}
	}
	if realTarget, errSym := filepath.EvalSymlinks(absSaved); errSym == nil {
		relTarget, errTarget := filepath.Rel(realStorage, realTarget)
		if errTarget != nil || strings.HasPrefix(relTarget, "..") || filepath.IsAbs(relTarget) {
			return "", fmt.Errorf("security violation: SavedPath symlink %q resolves outside storage directory (target %q)", savedPath, realTarget)
		}
	}
	return absSaved, nil
}
```
Key reuse & extension details:
- Line 349 (`if filepath.Dir(absSaved) != absStorage`) is the exact gate that currently rejects sharded paths.
- Keep `"security violation:"` prefix on all rejected path/traversal/symlink errors (tests in `recovery_test.go` assert `strings.Contains(err.Error(), "security violation")`).
- Keep `"symlink"` substring in symlink-escape errors (`Restore` line 406 checks `strings.Contains(pathErr.Error(), "symlink")` for security log escalation).
- Keep Windows backslash normalization (`filepath.FromSlash(strings.ReplaceAll(savedPath, "\\", "/"))`).
- Add a small exported helper (e.g., `IsValidShardDir(name string) bool` checking `len(name) == 2` and lowercase hex `[0-9a-f]{2}`) in `internal/urlmanager/manager.go` so `ValidateSavedPath` and `LocalPageStore` share one definition without drift.
- Reject `rel == "."` or `..` segments cleanly; check `filepath.SplitList`/slash-split depth of `rel`:
  - depth 0 (single component): legacy flat `<storageDir>/<file>`
  - depth 1 (`<ab>/<file>`): valid only if `IsValidShardDir(ab)` is true
  - depth >= 2: reject with `"security violation:"`
- Keep `realStorage` fallback (`if errS != nil { realStorage = absStorage }`) so pure-validation tests on non-existent dirs like `"data/pages"` keep working, and verify `EvalSymlinks` on `filepath.Dir(absSaved)` (shard dir) and `absSaved` (target file) stay inside `realStorage` (and check `relDir == ".."` or `strings.HasPrefix(relDir, ".."+string(filepath.Separator))` — existing code uses `strings.HasPrefix(rel, "..")`). Also note `strings.HasPrefix(rel, "..")` avoids false positives only when directory names don't start with `..`; checking `rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))` is strictly safer if shard names are already validated.

**Existing callers of `ValidateSavedPath` (no signature change needed):**
- `internal/urlmanager/manager.go:404` (`Restore`)
- `internal/state/recovery.go:220` (`ValidateForRecovery`)

---

### `internal/controller/worker.go` & `internal/controller/pagestore.go` (worker pool + storage adapter)

**Analog:** `internal/controller/worker.go` lines 67–114 & 276–309 + `internal/state/checkpoint.go` lines 130–169

**Optional dependency setter pattern** (`internal/controller/worker.go:111-114`):
```go
// SetRobotsPolicy configures the pre-fetch robots.txt cache and enforcement toggle.
func (wp *WorkerPool) SetRobotsPolicy(cache *fetcher.RobotsCache, respectRobots bool) {
	wp.robotsCache = cache
	wp.respectRobots = respectRobots
}
```
Mirror this directly for `wp.SetPageStore(store PageStore)` so `NewWorkerPool(count, f, storageDir, sameDomain)` keeps its exact existing signature (`D-12`).

**Existing `savePageToDisk` sharding anchor** (`internal/controller/worker.go:276-309`):
```go
func (wp *WorkerPool) savePageToDisk(pageURL string, body []byte) (string, error) {
	storageDir := wp.storageDir
	if storageDir == "" {
		storageDir = filepath.Join("data", "pages")
	}

	parsed, err := url.Parse(pageURL)
	var slug string
	if err == nil {
		slug = parsed.Host + "_" + strings.Trim(parsed.Path, "/")
	} else {
		slug = "page"
	}

	slug = invalidFileChars.ReplaceAllString(slug, "_")
	if len(slug) > 40 {
		slug = slug[:40]
	}

	// Compute hash of URL for collision resistance
	hash := sha256.Sum256([]byte(pageURL))
	hashHex := hex.EncodeToString(hash[:])[:12]

	filename := fmt.Sprintf("%s_%s.html", slug, hashHex)
	fullPath := filepath.Join(storageDir, filename)
	tmpPattern := fmt.Sprintf("%s_%s-*.tmp", slug, hashHex)

	if err := state.WriteAtomic(storageDir, fullPath, "", tmpPattern, body); err != nil {
		return "", fmt.Errorf("atomic page write failed for %s: %w", fullPath, err)
	}

	return fullPath, nil
}
```
Reuse rule:
- Extract `shard := hashHex[:2]` (lowercase hex from `hex.EncodeToString(hash[:])`), `shardDir := filepath.Join(storageDir, shard)`, `fullPath := filepath.Join(shardDir, filename)`.
- Pass `shardDir` (NOT `storageDir`) as the first arg to `state.WriteAtomic(shardDir, fullPath, "", tmpPattern, body)` (`D-09`) so temp files are created inside the same directory for atomic `os.Rename` and `os.MkdirAll(shardDir, 0755)` creates the shard bucket automatically.
- `LocalPageStore` implements `PageStore` reusing `state.WriteAtomic` and `urlmanager.ValidateSavedPath`.
- Note on package cycles: `internal/controller` already imports `internal/state` and `internal/urlmanager` (`worker.go:19-21`), and `internal/state` already imports `internal/urlmanager` (`checkpoint.go:14`, `recovery.go:16`). Placing `PageStore` + `LocalPageStore` in `internal/controller` causes zero import cycles.

---

### `internal/state/checkpoint.go` (atomic write helper — no changes required unless adding compile-time checks)

**Analog:** Self (`internal/state/checkpoint.go:130-169`, `277-287`)

**Atomic write primitive** (lines 130–137):
```go
func WriteAtomic(dir, targetPath, backupPath, tmpPattern string, data []byte) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(dir, tmpPattern)
	if err != nil {
		return fmt.Errorf("failed to create temporary file: %w", err)
	}
```
- Already creates `dir` with `0755`, writes temp file inside `dir`, calls `Sync()`, closes, and delegates to `CommitFileWithBackup(tmpPath, targetPath, backupPath)`.
- Keep `SchemaVersion = 1` unchanged (`checkpoint.go:19`, `D-06`).
- Note `CheckpointManager` methods consumed by `Controller`:
  - `Save(sessionID string, cfg CheckpointConfig, snap urlmanager.Snapshot, elapsed ...time.Duration) (*Checkpoint, error)` (`checkpoint.go:87`)
  - `SaveCount() int64` (`checkpoint.go:277`)
  - `SetSaveCount(seq int64)` (`checkpoint.go:283`)

---

### `internal/controller/frontier.go` (scheduler, single-owner event-driven)

**Analog:** Self (`internal/controller/frontier.go:179-495`)

**Exact method surface of `HostFrontier` to match in `Frontier` interface** (`controller.go` call sites):
- `Len() int` (line 218)
- `Enqueue(job Job, now time.Time)` (line 315)
- `ScheduleRetry(job Job, nextRetryAt, now time.Time)` (line 324)
- `ObserveCrawlDelay(hostKey string, crawlDelay time.Duration, now time.Time)` (line 339)
- `SetHostCooldown(hostKey string, until, now time.Time)` (line 359)
- `PeekReady(now time.Time) (job Job, hostKey string, fromRetry bool, ok bool, wakeAt time.Time)` (line 374)
- `ConfirmDispatched(hostKey string, fromRetry bool, now time.Time)` (line 415)
- `ShiftBackoffs(delta time.Duration, now time.Time)` (line 450)

**Concurrency rule:** `HostFrontier` has **no mutex** by design — it is exclusively owned by `Controller.Run` (`frontier.go:179-182`). The `Frontier` interface must preserve this single-owner, non-blocking contract (do not introduce locks into `HostFrontier`).

---

### `internal/controller/controller.go` (orchestrator, event-driven + control multiplexing)

**Analog:** Self (`internal/controller/controller.go:115-214`, `264`, `776-798`, `824-838`)

**Consumer fields & constructor pattern** (lines 115–138, 141–214):
```go
type Controller struct {
	config            Config
	sessionID         string
	urlManager        *urlmanager.Manager
	checkpointManager *state.CheckpointManager
	workerPool        *WorkerPool
	fetcher           *fetcher.Fetcher
	robotsCache       *fetcher.RobotsCache
...
```
Compatibility note (`D-12`):
- Existing `NewController(cfg Config, mgr *urlmanager.Manager) (*Controller, error)` must remain intact.
- Add `Deps` struct + `NewControllerWithDeps(cfg Config, deps Deps) (*Controller, error)` (or functional option), allowing callers/tests to inject custom `URLStore`, `SessionStore`, `Frontier` (or factory `func(delay time.Duration, respectRobots bool, workerCount int) Frontier`), and `PageStore` while defaulting nil fields to the concrete implementations.
- Watch existing concrete getters on `Controller`:
  - `CheckpointManager() *state.CheckpointManager` (line 824)
  - `GetURLManager() *urlmanager.Manager` (line 836)
  If `Controller` stores `urlStore URLStore` and `sessionStore SessionStore`, either retain typed concrete pointers alongside (when concrete type was passed) or type-assert in those getters (`if m, ok := c.urlStore.(*urlmanager.Manager); ok { return m }; return nil`) so existing signatures compile unchanged.
- Actual `Controller` call sites on `urlManager` (`URLStore` consumer seam):
  - `TrySchedule(rawURL string, depth int) (bool, string, error)` (lines 268, 791)
  - `MarkInProgress(normURL string) error` (line 441)
  - `MarkCompletedWithMetadata(normURL string, statusCode int, size int64, duration time.Duration, savedPath string) error` (line 682)
  - `MarkFailed(normURL string, statusCode int, err error) error` (lines 639, 659, 670)
  - `MarkRetrying(normURL string, statusCode int, err error, retryCount int, nextRetryAt time.Time) error` (line 654)
  - `GetPendingItems() []urlmanager.URLItem` (line 276)
  - `GetRetryingItems() []urlmanager.URLItem` (line 283)
  - `ShiftRetryingNextRetryAt(delta time.Duration)` (line 333)
  - `GetStats() urlmanager.Stats` (lines 785, 832)
  - `Snapshot() urlmanager.Snapshot` (line 708)

**`PERF-01` target — `scheduleDiscoveredLinks`** (lines 776–798):
```go
func (c *Controller) scheduleDiscoveredLinks(frontier *HostFrontier, links []string, nextDepth int, allowNewPending bool, now time.Time) {
	// Respect max depth bound (MaxDepth < 0 disables depth limit; 0 limits to seed URL)
	if c.config.MaxDepth >= 0 && nextDepth > c.config.MaxDepth {
		return
	}

	for _, link := range links {
		// Respect max pages limit if configured (includes seed URL)
		if c.config.MaxPages > 0 {
			stats := c.urlManager.GetStats()
			if stats.TotalDiscovered >= c.config.MaxPages {
				return
			}
		}

		// Atomically attempt to schedule link
		newlyScheduled, normURL, err := c.urlManager.TrySchedule(link, nextDepth)
		if err == nil && newlyScheduled && allowNewPending && frontier != nil {
			frontier.Enqueue(Job{
				URL:   normURL,
				Depth: nextDepth,
			}, now)
		}
	}
}
```
Notice `frontier *HostFrontier` in both `handleCrawlResult` (line 621) and `scheduleDiscoveredLinks` (line 776) becomes `frontier Frontier`. With `GetStats()` now `O(1)`, checking `discovered := c.urlManager.GetStats().TotalDiscovered` once before the loop (and incrementing `discovered++` on `newlyScheduled`) avoids even acquiring `m.mu.RLock()` on every link!

---

### `internal/server/service.go` (service / monitor, request-response + lifecycle state machine)

**Analog:** Self (`internal/server/service.go:43-52`, `119-163`, `329-385`, `616-667`)

**Actual `CrawlerService` call sites on `activeManager` (narrow `URLStore` consumer seam):**
- `Restore(records []urlmanager.URLItem, opts urlmanager.RestoreOptions) error` (line 330)
- `GetStats() urlmanager.Stats` (line 623)
- `GetFilteredURLs(opts urlmanager.URLFilterOptions) ([]urlmanager.URLItem, int, int)` (line 634)
- `GetBySequence(seq int64) (*urlmanager.URLItem, bool)` (line 646)

Note: `service.go` currently constructs `mgr = urlmanager.NewManager()` (lines 329, 346) and `controller.NewController(cfg, mgr)` (line 380). Keep `NewCrawlerService(opts ServiceOptions)` 100% backward-compatible (`D-12`); `activeManager` can be narrowed to a consumer interface (or left backed by `urlmanager.Manager` via a small default factory field on `ServiceOptions` if Phase 4 needs injectable stores in server tests).

**Lock discipline rule** (`service.go:115-118`, `452-558`, `616-658`):
- `s.mu` protects `state`, `activeSessionID`, `activeConfig`, `activeController`, `activeManager`, `sessionDoneChan`, `lastRunError`.
- **Never** hold `s.mu` across blocking `ctrl.Pause()`, `ctrl.Resume()`, `ctrl.Stop()`, `ctrl.CreateCheckpoint()`, or `<-doneChan`.
- Read queries copy the pointer (`mgr := s.activeManager`) under `s.mu.RLock()`, release `s.mu.RUnlock()`, then invoke `mgr.GetStats()` / `mgr.GetFilteredURLs()` / `mgr.GetBySequence()`.

---

### Test Files Impacted (`PREP-02` sharding breaks flat `os.ReadDir` assertions!)

**CRITICAL finding in `internal/controller/controller_test.go`:**
1. `TestController_CompleteGraphCrawl` (lines 142–148):
   ```go
	files, err := os.ReadDir(cfg.StorageDir)
	if err != nil {
		t.Fatalf("failed reading storage dir: %v", err)
	}
	if len(files) != 4 {
		t.Errorf("expected 4 saved HTML files in %s, found %d", cfg.StorageDir, len(files))
	}
   ```
   After `PREP-02`, `cfg.StorageDir` will contain `<ab>` shard subdirectories instead of 4 flat `.html` files. Update to walk subdirectories (`filepath.WalkDir`) counting `.html` files (and assert each resides in a 1-level `[0-9a-f]{2}` shard dir).
2. `TestController_ShutdownResultDraining` (lines 526–537):
   ```go
		entries, _ := os.ReadDir(cfg.StorageDir)
		htmlCount := 0
		for _, e := range entries {
			if !e.IsDir() && filepath.Ext(e.Name()) == ".html" {
				htmlCount++
			}
		}
   ```
   With sharding, `htmlCount` will always stay `0` and the test will time out! Replace with `filepath.WalkDir(cfg.StorageDir, ...)` counting non-dir `.html` files.

---

## Shared Patterns

### 1. Lock Ordering & Single-Owner Concurrency Rules
- **`urlmanager.Manager`** (`internal/urlmanager/manager.go`): Leaf monitor protected by `sync.RWMutex` (`m.mu`). Never calls into `state`, `controller`, or `server` while holding `m.mu`. Returns deep copies via `cloneURLItem`.
- **`state.CheckpointManager`** (`internal/state/checkpoint.go`): Serializes disk saves via `sync.Mutex` (`cm.mu`). Never calls back into `urlmanager` or `controller`.
- **`controller.HostFrontier`** (`internal/controller/frontier.go`): **Single-owner, zero mutexes.** Only mutated/read by `Controller.Run` event loop.
- **`controller.WorkerPool`** (`internal/controller/worker.go`): `wp.mu` (`sync.RWMutex`) guards only `wp.workers []WorkerInfo`. Workers never mutate `URLManager` or `HostFrontier` directly; they communicate exclusively via `jobsChan` / `resultsChan`. `wp.pageStore` and `wp.robotsCache` are configured before `Start()`.
- **`controller.Controller`** (`internal/controller/controller.go`): `c.stateMu` (`sync.RWMutex`) guards lifecycle state (`state`, `started`, `stopCancel`, `sessionStartTime`). Never held while sending on `c.controlChan` or waiting on `c.doneChan` or `checkpointChan`.
- **`server.CrawlerService`** (`internal/server/service.go`): `s.mu` (`sync.RWMutex`) guards service pointers and `LifecycleState`. **Released before** calling any blocking `Controller` method or waiting on `sessionDoneChan`. Generation check (`s.activeSessionID != sessID`) inside `superviseSession` prevents stale completions from overwriting newer sessions.

### 2. Compile-Time Interface Assertions & DI / Option Conventions
- **Existing compile-time assertions (`var _ I = (*T)(nil)`):** **None found** in the scanned codebase (`urlmanager`, `state`, `fetcher`, `controller`, `server`, `cmd/crawlsync`). Phase 4 introduces this idiomatic Go convention (`D-11`):
  ```go
  var _ URLStore = (*urlmanager.Manager)(nil)
  var _ SessionStore = (*state.CheckpointManager)(nil)
  var _ Frontier = (*HostFrontier)(nil)
  var _ PageStore = (*LocalPageStore)(nil)
  ```
- **Existing DI / option patterns to follow:**
  1. **Struct-based configs with nil-pointer defaults + `Effective*()` helpers:** `controller.Config` (`EffectiveRespectRobots`, `EffectiveDomainDelay`, `EffectiveMaxRetries`), `server.ServiceOptions`, `fetcher.Config`, `fetcher.RobotsConfig`, `server.HandlerConfig`.
  2. **Post-construction setters before `Start()`:** `WorkerPool.SetRobotsPolicy(cache, respectRobots)` (`worker.go:111`), `CheckpointManager.SetSaveCount(seq)` (`checkpoint.go:283`).
  3. **Injectable seam fields using stdlib interfaces or funcs:** `fetcher.RobotsConfig.Transport http.RoundTripper` (`robots.go:48`), `server.HandlerConfig.StaticFS fs.FS` (`handlers.go:23`), `fetcher.RobotsConfig.Now func() time.Time` (`robots.go:53`), `controller.BackoffPolicy.RandInt64N func(int64) int64` (`backoff.go:28`).

### 3. Path / Symlink Validation Helper Pattern
**Source:** `internal/urlmanager/manager.go:334-370` (`ValidateSavedPath`)
- Normalize slashes before `filepath.Abs`: `filepath.FromSlash(strings.ReplaceAll(savedPath, "\\", "/"))`.
- Validate lexical containment with `filepath.Rel(absStorage, absSaved)` (reject `err != nil`, `..`, or `filepath.IsAbs(rel)`).
- Validate shard depth (`0` for flat legacy, `1` for strictly lowercase 2-hex-char `[0-9a-f]{2}`).
- Resolve symlinks via `filepath.EvalSymlinks` on `absStorage` (fallback to `absStorage` if missing on disk), intermediate shard dir (`filepath.Dir(absSaved)`), and target file (`absSaved`), checking each resolved path stays inside `realStorage`.
- Preserve error wording invariants: `"security violation:"` prefix on all rejections, `"symlink"` substring on symlink escapes.

### 4. Test Structure & `-race` Hygiene
- **Temp directories:** Newer tests (Phase 2/3) use `t.TempDir()` (`recovery_test.go:634, 653, 693, 845, 859, 900, 1020`). Legacy tests use `os.MkdirTemp("", "crawlsync_*")` + `defer os.RemoveAll(tempDir)`. Prefer `t.TempDir()` for all new tests.
- **Table-driven tests & subtests:** Standard `tests := []struct{ ... }` with `t.Run(tc.name, func(t *testing.T) { ... })` (`recovery_test.go:535-565`, `960-1060`; `frontier_test.go:12-26`; `service_test.go:790-800`).
- **Symlink test portability on Windows:** Follow `recovery_test.go:492-514` — attempt `os.Symlink(...)` and log/skip gracefully if unprivileged Windows environment denies symlink creation (do not fail the test suite on OS permission errors).
- **Deterministic synchronization & `-race` hygiene:**
  - Start barriers (`startBarrier := make(chan struct{})`, `close(startBarrier)`) for contention tests (`manager_test.go:154-179`).
  - `sync.WaitGroup` + `sync/atomic` counters for concurrent goroutine tests (`manager_test.go:142-182`, `service_test.go:570-600`).
  - Channel signals (`slowStarted`, `fetchStarted`, `runErrChan`) with `select` + `time.After(...)` deadlines (`controller_test.go:336-346`).
  - Deterministic virtual timestamps (`time.Date(...)`) instead of `time.Sleep` for scheduler/retry unit tests (`frontier_test.go:31, 69, 113`).
  - Helper functions (`t.Helper()`, `boolPtr`, `intPtr`, `int64Ptr`, `durationPtr`) local to each test file.
  - Deep-copy mutation tests (`manager_test.go:494-540`) checking that mutating returned `URLItem` / `NextRetryAt` pointers never leaks into internal state.

## No Analog Found

| File | Role | Data Flow | Reason |
|------|------|-----------|--------|
| `internal/controller/interfaces.go` | interface definitions | contract-only | No existing consumer-defined interface files or `var _ I = (*T)(nil)` assertions exist in the repo yet; model minimal signatures directly after actual call sites in `controller.go`, `worker.go`, and `service.go` per `04-CONTEXT.md` `D-11`. |

## Metadata

**Analog search scope:** `internal/urlmanager/`, `internal/state/`, `internal/controller/`, `internal/server/`, `internal/fetcher/`, `cmd/crawlsync/`
**Files scanned:** 14 source/test files
**Pattern extraction date:** 2026-12-29
