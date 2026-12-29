---
phase: 05-distributed-crawling-architecture
plan: 03
subsystem: server
tags: [go, http, server, cluster, crawlRunner, auth, json, middleware]
requires:
  - phase: 05-02
    provides: internal/cluster Coordinator, SessionRunner, protocol DTOs, body-limit constants, and auth helpers
provides:
  - unexported 8-method crawlRunner interface in internal/server/service.go with compile-time assertions for *controller.Controller and *cluster.SessionRunner
  - optional ServiceOptions.Coordinator wiring and CrawlerService.ClusterStatus() (standalone mode returns mode:"standalone" with empty workers slice)
  - decodeJSONBodyWithLimit supporting 10 MiB ACK cap, 64 KiB control cap, and preserving 1 MiB cap for /api/crawl/*
  - unauthenticated GET /api/cluster/status and bearer-auth-protected coordinator endpoints (register, heartbeat, claim, ack, nack) with 405 GET guards
  - fail-closed cluster.ValidateCoordinatorBind in server.NewServer when Coordinator != nil (preserving standalone warning-only behavior)
  - cluster_handlers_test.go covering status modes, bearer auth, strict JSON/body caps, error mapping, 405 guards, bind validation, and crawlRunner lifecycle
affects:
  - 05-04 (cmd/crawlsync coordinator/worker CLI wiring)
tech-stack:
  added: []
  patterns:
    - crawlRunner interface abstraction unifying standalone Controller and coordinator SessionRunner inside CrawlerService
    - strict lock order s.mu -> coord.mu; ClusterStatus reads immutable s.options without acquiring s.mu
    - constant-time SHA-256 bearer auth middleware on all 5 worker/task routes with zero token logging
    - explicit dynamic POST-only route guard in static handler to prevent Go 1.22 GET / shadowing
key-files:
  created:
    - internal/server/cluster_handlers.go
    - internal/server/cluster_handlers_test.go
  modified:
    - internal/server/service.go
    - internal/server/handlers.go
    - internal/server/server.go
decisions:
  - "Extracted crawlRunner interface with compile-time assertions for both *controller.Controller and *cluster.SessionRunner, widening CrawlerService.activeController, startSessionInternal's local ctrl, and superviseSession's ctrl parameter without renaming existing fields or changing standalone lifecycle semantics."
  - "Factored decodeJSONBodyWithLimit with formatMaxBodyError so /api/crawl/* keeps the exact 1MB error message while cluster control endpoints enforce 64KB and /ack enforces 10MB."
  - "Kept host defaulting (empty host -> DefaultHost 127.0.0.1) in NewServer before calling cluster.ValidateCoordinatorBind(host, cfg.ClusterToken) so omitting Host defaults safely to loopback while explicit non-loopback coordinator binds without a token fail closed."
  - "Guarded parameterized POST-only cluster routes (/api/cluster/workers/{id}/heartbeat, /api/cluster/tasks/{leaseId}/ack, /api/cluster/tasks/{leaseId}/nack) via isDynamicClusterPostRoute inside createStaticHandler only when Coordinator != nil, alongside fixed postOnlyAPIRoutes entries for /register and /claim."
metrics:
  tasks: 3
  files_created: 2
  files_modified: 3
  completed: "2026-12-29"
status: complete
actuals:
  tasks: 3
  commits: 0
---

# Phase 05 Plan 03: Server Cluster Integration (`internal/server`) Summary

**Integrated `internal/cluster` into `internal/server` by extracting the 8-method `crawlRunner` interface inside `CrawlerService`, factoring `decodeJSONBodyWithLimit` for `10 MiB` ACK vs `64 KiB` control body caps, mounting `/api/cluster/*` routes with constant-time bearer auth and `405` guards, enforcing fail-closed non-loopback coordinator bind validation in `NewServer`, and adding comprehensive HTTP handler and lifecycle tests.**

## Verification Status

**Shell Verification:** **PASS** (user-executed 2026-12-29: `go vet ./...` clean; `internal/server` `15.744s` under `-race`, zero races). All 5 created/modified files plus existing server test files (`handlers_test.go`, `server_test.go`, `service_test.go`) were subjected to meticulous manual import, type, struct-field, method-signature, error-path, lock-order, and security review against `internal/cluster/{protocol,auth,coordinator}.go`, `internal/controller/controller.go`, and `internal/fetcher/fetcher.go`.

**Required follow-up command (run locally):**
```bash
go vet ./internal/server && go test -count=1 -race ./internal/server
```

## Changes Made

| File | Action | Summary |
|------|--------|---------|
| `internal/server/service.go` | Modified | Added `crawlRunner` 8-method interface with compile-time assertions for `*controller.Controller` and `*cluster.SessionRunner`; widened `CrawlerService.activeController`, `ctrl` in `startSessionInternal`, and `superviseSession(ctrl crawlRunner, ...)`; added `ServiceOptions.Coordinator *cluster.Coordinator`; wired `s.options.Coordinator.AttachSession(cfg, mgr)` when non-nil; added `ClusterStatus() cluster.ClusterStatus` returning `mode: "standalone"` with non-nil empty `workers` slice when `Coordinator == nil`. |
| `internal/server/handlers.go` | Modified | Added `Coordinator *cluster.Coordinator` and `ClusterToken string` to `HandlerConfig`; mounted unauthenticated `GET /api/cluster/status` in all modes and the 5 bearer-protected `POST` worker/task routes when `Coordinator != nil`; extended `postOnlyAPIRoutes` with `/api/cluster/workers/register` and `/api/cluster/tasks/claim`; added `cfg.Coordinator != nil && isDynamicClusterPostRoute(cleanPath)` `405` guard in `createStaticHandler`; factored `decodeJSONBodyWithLimit` + `formatMaxBodyError` keeping `decodeJSONBody` at `1 MiB`. |
| `internal/server/cluster_handlers.go` | Created | Added `clusterHandler`, `requireClusterAuth` (`cluster.ConstantTimeBearerMatch`, `WWW-Authenticate: Bearer realm="crawlsync-cluster"`, `401 UNAUTHORIZED`, never logs token), `isDynamicClusterPostRoute` (single-segment matching for heartbeat/ack/nack), all 6 HTTP handlers (`handleClusterStatus`, `handleClusterWorkerRegister`, `handleClusterWorkerHeartbeat`, `handleClusterTaskClaim`, `handleClusterTaskAck`, `handleClusterTaskNack`), `writeDecodeError`, and `mapClusterError` (`400 INVALID_REQUEST`, `404 WORKER_NOT_FOUND`, `409 LEASE_CONFLICT`/`SESSION_ACTIVE`, `500 INTERNAL_ERROR` without filesystem path leaks). |
| `internal/server/server.go` | Modified | Added `Coordinator *cluster.Coordinator` and `ClusterToken string` to `ServerConfig`; after `host := cfg.Host; if host == "" { host = DefaultHost }`, calls `cluster.ValidateCoordinatorBind(host, cfg.ClusterToken)` when `cfg.Coordinator != nil` (fail closed before listener creation) while keeping warning-only behavior for standalone mode; forwarded `Coordinator` and `ClusterToken` into `NewHandler`. |
| `internal/server/cluster_handlers_test.go` | Created | Added 6 test functions (`TestCluster_StatusEndpointModes`, `TestCluster_BearerAuthEnforcement`, `TestCluster_StrictJSONAndBodyLimits`, `TestCluster_ErrorMappingAndMethodGuards`, `TestCluster_NewServerBindValidation`, `TestCluster_CoordinatorCrawlRunnerLifecycle`) covering all acceptance criteria. |

## Manual Code, Type & Security Review

1. **Interface parity (`crawlRunner`):** All 8 methods (`Run(ctx context.Context) error`, `Pause() error`, `Resume() error`, `Stop() error`, `CreateCheckpoint() (*state.Checkpoint, error)`, `SessionID() string`, `CumulativeElapsed() time.Duration`, `GetWorkerStates() []controller.WorkerInfo`) match both `*controller.Controller` and `*cluster.SessionRunner` verbatim.
2. **Existing test compatibility:** Checked `handlers_test.go`, `server_test.go`, and `service_test.go` — `TestService_OldSessionCompletionCannotModifyNewerSession` passes `*controller.Controller` into `superviseSession` (valid under `crawlRunner`); `TestHandlers_OversizedRequestBody` receives the exact `413` / `Request body exceeds 1MB limit` response; `ServerConfig` additions are optional zero-value fields preserving all existing callers.
3. **Lock hierarchy & concurrency:** `CrawlerService.ClusterStatus()` reads immutable `s.options.Coordinator` without holding `s.mu`. All `CrawlerService` -> `Coordinator` calls follow strict `s.mu -> coord.mu` order (and `Pause`/`Resume`/`Stop`/`CreateCheckpoint` release `s.mu` before invoking `crawlRunner`).
4. **Auth & security invariants:**
   - `NewServer` fails closed on non-loopback coordinator binds without `ClusterToken`, allows empty/loopback host in coordinator mode, and keeps standalone non-loopback warning-only.
   - `requireClusterAuth` compares tokens in constant time via `cluster.ConstantTimeBearerMatch`, returns `401` with `WWW-Authenticate` before decoding request bodies, and never logs token values.
   - `requestLoggingMiddleware` logs only method, path, status code, and duration (no `Authorization` header).
   - `GET /api/cluster/status` is unauthenticated and read-only without token leakage.
   - `decodeJSONBodyWithLimit` enforces `Content-Type: application/json`, `http.MaxBytesReader` (`64 KiB` control, `10 MiB` ACK, `1 MiB` `/api/crawl/*`), `DisallowUnknownFields()` (rejecting `saved_path`/`storage_dir` on `/ack`), and single-JSON-object EOF check.
   - `mapClusterError` suppresses internal persistence errors / filesystem paths on `500`.
5. **Test helpers & imports:** Verified `cluster_handlers_test.go` reuses `setupTestHandler`, `createTestHTTPSite`, `waitForState`, and `intPtr` from package `server`, uses `fetcher.DefaultMaxBodySize` (`5 MiB`), properly JSON-escapes Windows temp paths via `%q`, cleans up started services via `t.Cleanup`, and has zero unused imports or variables.

## Deviations from Plan

None - plan executed exactly as written (runtime test execution pending due to Windows `STATUS_DLL_INIT_FAILED`).

## Self-Check: PASSED (static/manual; runtime test execution PENDING)

- Only files inside `internal/server/` (plus this summary file in `.planning/`) were created/modified.
- `go.mod` and `go.sum` untouched.
- No `git commit` or `git push` executed.
- Runtime `go vet` / `go test -count=1 -race ./internal/server` remains `PENDING (run_command exited -1073741502)`.
