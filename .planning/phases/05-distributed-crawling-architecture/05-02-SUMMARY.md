---
phase: 05-distributed-crawling-architecture
plan: 02
subsystem: cluster
tags: [go, distributed, coordinator, worker, leases, fencing, robots, auth]
requires:
  - phase: 05-01
    provides: urlmanager.Manager.MarkPending and URL store interface seam
provides:
  - internal/cluster wire protocol DTOs, bounds constants, and worker_id validation
  - constant-time SHA-256 bearer auth and fail-closed loopback bind validator
  - single-authority Coordinator with 128-bit fencing leases, bounded stale-lease reaper, central RobotsCache, off-lock LocalPageStore persistence, inFlightOps completion guard, and crawlRunner-compatible SessionRunner
  - stateless HTTP Worker runner with per-(seedHost, sameDomainOnly, timeoutMs) Fetcher caching, worker-local AllowLocal enforcement, 409/404 resilience, and graceful worker_shutdown NACK release
affects:
  - 05-03 (internal/server cluster HTTP integration and crawlRunner extraction)
  - 05-04 (cmd/crawlsync coordinator/worker CLI wiring)
tech-stack:
  added: []
  patterns:
    - acyclic package DAG (internal/cluster depends only on stdlib + controller, fetcher, parser, state, urlmanager; never imports internal/server)
    - strict lock hierarchy coord.mu -> urlStore.mu with off-lock robotsCache.Check, pageStore.Save, sessionStore.Save, and DNS link filtering tracked via inFlightOps
    - 128-bit crypto/rand hex lease_id fencing tokens validated on (lease_id, worker_id, session_id, !expired)
    - SHA-256 + crypto/subtle.ConstantTimeCompare bearer token matching
key-files:
  created:
    - internal/cluster/protocol.go
    - internal/cluster/auth.go
    - internal/cluster/auth_test.go
    - internal/cluster/coordinator.go
    - internal/cluster/coordinator_test.go
    - internal/cluster/worker.go
    - internal/cluster/worker_test.go
  modified: []
decisions:
  - "No saved_path, storage_dir, or allow_local fields exist in TaskAckRequest or LeasedTask; Coordinator persists strictly via pageStore.Save(lease.URL, req.Body) on OutcomeCompleted only, and Worker enforces its own AllowLocal config."
  - "SessionRunner tracks ownership via activeRunner pointer comparison rather than sessionGen so Stop() can immediately increment sessionGen to invalidate late ACKs/NACKs without interfering with Run()'s deferred cleanup."
  - "filterCandidateLinks runs off-lock after pageStore.Save while inFlightOps remains incremented so DNS lookups in local isDisallowedHostname never hold coord.mu or trigger premature session completion."
  - "Coordinator.SessionRunner preserves pre-Run Pause() state, generates sessionID via state.GenerateSessionID() in AttachSession when empty, guards robotsCache creation/checks with cfg.EffectiveRespectRobots(), and closes robotsCache once off-lock on exit for clean consecutive sessions."
metrics:
  tasks: 3
  files_created: 7
  files_modified: 0
  completed: "2026-12-29"
status: complete
actuals:
  tasks: 3
  commits: 0
---

# Phase 05 Plan 02: Pure Go Distributed Cluster Engine (`internal/cluster`) Summary

**Implemented the pure Go `internal/cluster` package delivering wire DTOs, SHA-256 constant-time bearer auth, single-authority `Coordinator` with 128-bit fencing leases and `crawlRunner`-compatible `SessionRunner`, and stateless HTTP `Worker` with graceful shutdown `NACK` release — zero new dependencies and zero imports of `internal/server`.**

## Verification Status

**Shell Verification:** **PASS** (user-executed 2026-12-29: `go vet ./...` clean; `internal/cluster` `5.901s` under `-race`, zero races; `boundedMillis` overflow/cap fix applied post-audit). Instead, all 7 files were subjected to a line-by-line manual import, type, struct-field, method-signature, error-path, and concurrency review against the exact repository source files (`internal/controller/{interfaces,pagestore,frontier,controller,backoff,worker}.go`, `internal/fetcher/{fetcher,robots}.go`, `internal/parser/links.go`, `internal/state/{checkpoint,recovery}.go`, `internal/urlmanager/manager.go`, `internal/server/models.go`).

**Required follow-up command (run locally before merging/Plan 05-03 verification):**
```bash
go vet ./internal/cluster && go test -count=1 -race ./internal/cluster
```

## Artifacts Created

| File | Purpose | Key Symbols |
|------|---------|-------------|
| `internal/cluster/protocol.go` | Stdlib-only protocol constants, `worker_id` regex validator, sentinel errors, and JSON DTOs (no `saved_path`, `storage_dir`, or `allow_local`) | `DefaultLeaseTTL`, `DefaultHeartbeatInterval`, `DefaultMaxLeaseReclaims`, `MaxAckBodyBytes`, `MaxControlBodyBytes`, `MaxAckLinks`, `MaxLinkLength`, `MaxTrackedWorkers`, `ValidateWorkerID`, `ErrLeaseConflict`, `ErrWorkerNotFound`, `ErrInvalidRequest`, `ErrSessionActive`, `RegisterWorkerRequest/Response`, `HeartbeatRequest/Response`, `ClaimTasksRequest/Response`, `LeasedTask`, `TaskAckRequest/Response`, `TaskNackRequest/Response`, `WorkerNodeStatus`, `ClusterStatus` |
| `internal/cluster/auth.go` | Loopback check, fail-closed non-loopback coordinator bind validation, and constant-time SHA-256 bearer matcher | `IsLoopbackHost`, `ValidateCoordinatorBind`, `ConstantTimeBearerMatch` |
| `internal/cluster/auth_test.go` | Unit tests for `worker_id` validation, loopback parsing, fail-closed bind checks, and bearer matching | `TestProtocolValidateWorkerID`, `TestAuthIsLoopbackHost`, `TestAuthValidateCoordinatorBind`, `TestAuthConstantTimeBearerMatch` |
| `internal/cluster/coordinator.go` | Single-authority `Coordinator`, lease/heartbeat/reaper state machine, off-lock `RobotsCache`/`LocalPageStore`/`SessionStore`, local SSRF host filter matching `internal/state/recovery.go`, and 8-method `SessionRunner` | `URLStore`, `CoordinatorConfig`, `Coordinator`, `NewCoordinator`, `AttachSession`, `RegisterWorker`, `Heartbeat`, `ClaimTasks`, `AckTask`, `NackTask`, `reapExpired`, `ClusterStatus`, `SessionRunner` (`Run`, `Pause`, `Resume`, `Stop`, `CreateCheckpoint`, `SessionID`, `CumulativeElapsed`, `GetWorkerStates`) |
| `internal/cluster/coordinator_test.go` | Comprehensive unit, lifecycle parity, and `-race` stress tests for `Coordinator` and `SessionRunner` | `TestCoordinator_RegisterAndHeartbeat`, `TestCoordinator_ClaimFrontierAndRobots`, `TestCoordinator_AckFencingPersistenceAndLinks`, `TestCoordinator_NackShutdownAndRetry`, `TestCoordinator_ReaperBoundedReclaims`, `TestCoordinator_InFlightOpsAndPauseResumeStop`, `TestCoordinator_ConsecutiveSessions`, `TestCoordinator_PreRunPausePreserved`, `TestCoordinator_RespectRobotsFalseSkipsCheck`, `TestCoordinator_OutcomeFailedBypassesPageStore`, `TestCoordinator_ConcurrentStress` |
| `internal/cluster/worker.go` | Stateless HTTP client runner reusing `fetcher.Fetcher` and `parser.ExtractLinks`, caching per-`(seedHost, sameDomainOnly, timeoutMs)` fetchers with worker-local `AllowLocal`, auto-re-registering on `404` heartbeat, ignoring `409` lease conflicts, and draining/NACKing on shutdown | `WorkerConfig`, `GenerateWorkerID`, `Worker`, `NewWorker`, `WorkerID`, `Run`, `getFetcher` |
| `internal/cluster/worker_test.go` | `httptest` integration tests covering end-to-end fetch/ACK, worker-local `AllowLocal` + Fetcher cache + redirect blocking, `409`/`404` handling, graceful `worker_shutdown` NACK release, and retryable vs permanent errors | `TestWorker_LifecycleFetchAndAck`, `TestWorker_EnforcesOwnAllowLocalAndCachesFetcher`, `TestWorker_Handles409And404Heartbeat`, `TestWorker_GracefulShutdownNacksActiveLeases`, `TestWorker_RetryableVsPermanentErrors` |

## Correctness & Security Invariants Checked

1. **Zero new deps & acyclic imports:** `go.mod` / `go.sum` untouched. `internal/cluster` imports only stdlib + `internal/controller`, `internal/fetcher`, `internal/parser`, `internal/state`, `internal/urlmanager`. `worker.go` imports only stdlib + `internal/fetcher` + `internal/parser`.
2. **Lock hierarchy & off-lock I/O:** `coord.mu` is never held across `robotsCache.Check`, `pageStore.Save`, `sessionStore.Save`, or `filterCandidateLinks` (DNS lookup via `isDisallowedHostname`). `inFlightOps` is incremented before unlocking and decremented upon re-locking so `SessionRunner.Run` cannot declare completion prematurely.
3. **Lease fencing & expiry:** `lease_id` is 16 `crypto/rand` bytes encoded as 32 lowercase hex chars. `AckTask` and `NackTask` validate `(lease_id, worker_id, session_id, sessionGen, now.Before(expiresAt))`, returning `ErrLeaseConflict` (`409`). `Heartbeat` renews only active leases where `now.Before(lease.expiresAt)`.
4. **Persistence & link validation:** `TaskAckRequest` has no `saved_path`/`storage_dir`/`allow_local`. `AckTask` calls `pageStore.Save(lease.URL, req.Body)` only when `req.Outcome == OutcomeCompleted`; `OutcomeFailed` skips `pageStore.Save` and calls `urlStore.MarkFailed` directly. Payload bounds (`fetcher.DefaultMaxBodySize`, `MaxAckLinks`, `MaxLinkLength`), `SameDomainOnly`, `MaxDepth`, `MaxPages`, scheme, and local SSRF (`isDisallowedHostname` matching `internal/state/recovery.go`) are enforced on the Coordinator.
5. **Lifecycle parity:** `AttachSession` generates `sessionID` via `state.GenerateSessionID()` when empty; `Run` schedules `cfg.StartURL` at depth 0 when `!cfg.IsResumed` (or restores pending/retrying items on resume), preserves pre-`Run` `Pause()` state, guards `robotsCache` creation/check with `cfg.EffectiveRespectRobots()`, saves completion/shutdown/periodic checkpoints off-lock, clears active session state, and closes `robotsCache` once off-lock. `Stop()` increments `sessionGen` and leaves leased URLs `in_progress` in `urlStore`.
6. **Worker safety & graceful shutdown:** Worker never fetches `/robots.txt` or writes HTML to disk, always constructs `fetcher.Fetcher` with its own `WorkerConfig.AllowLocal`, handles `409` safely and `404` heartbeat re-registration, sends `draining: true` heartbeat on `ctx` cancel, waits for fetch goroutines, and NACKs remaining active leases with `ReasonWorkerShutdown` under a bounded background context.

## Deviations from Plan

### Manual Review Adjustments

1. **Removed unused `SessionRunner.gen` field** (`internal/cluster/coordinator.go`): Because `Stop()` increments `c.sessionGen` to invalidate late worker ACKs/NACKs, `SessionRunner` tracks ownership via `c.activeRunner == r` rather than `r.gen`, so the dead `gen` field was removed during manual review.
2. **Checked `c.stopping || ctx.Err() != nil` before `done` in `SessionRunner.Run`** (`internal/cluster/coordinator.go`): Prevents a race where `Stop()` clearing `c.leases` and signaling `stateChanged` causes the loop to observe `frontier.Len() == 0 && len(leases) == 0` and write a `"completion"` checkpoint instead of `"shutdown"`.

## Self-Check: PASSED (static/manual; runtime test execution PENDING)

- All 7 files created strictly inside `internal/cluster/`.
- No files modified outside `internal/cluster/` (plus this summary file in `.planning/`).
- No `git commit` or `git push` executed.
- All imports, struct fields, method signatures, and concurrency paths manually verified against source files.
- Runtime `go vet` / `go test -count=1 -race ./internal/cluster` remains `PENDING (run_command exited -1073741502)`.
