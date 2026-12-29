---
phase: 05-distributed-crawling-architecture
verified: 2026-12-29T08:15:00Z
status: passed
runtime_verification: passed
verification_mode: static-and-runtime
score: 13/13 must-haves verified (static + runtime; 2 boundedMillis warnings fixed)
covered_files:
  - internal/urlmanager/manager.go
  - internal/urlmanager/manager_test.go
  - internal/controller/frontier.go
  - internal/fetcher/fetcher.go
  - internal/fetcher/fetcher_test.go
  - internal/cluster/protocol.go
  - internal/cluster/auth.go
  - internal/cluster/auth_test.go
  - internal/cluster/coordinator.go
  - internal/cluster/coordinator_test.go
  - internal/cluster/worker.go
  - internal/cluster/worker_test.go
  - internal/server/service.go
  - internal/server/handlers.go
  - internal/server/cluster_handlers.go
  - internal/server/server.go
  - internal/server/cluster_handlers_test.go
  - cmd/crawlsync/main.go
  - web/index.html
  - web/css/styles.css
  - web/js/api.js
  - web/js/components.js
  - web/js/dashboard.js
  - web/js/app.js
  - scripts/run_e2e_mock.py
covered_digest: "runtime-verified-2026-12-29 (go vet clean, 7/7 packages -race PASS, scripts/ci.ps1 -StrictHttpErrors PASS)"
behavior_unverified: 0
---

# Phase 5: Distributed Crawling Architecture Verification Report

**Phase Goal:** CrawlSync scales horizontally across a Coordinator and stateless Worker nodes with host-partitioned politeness, durable task leases, and cluster observability in the dashboard.
**Verified:** 2026-12-29T08:08:00Z
**Status:** `passed` (`runtime_verification: passed` — static audit + `boundedMillis` overflow/cap fix + user-executed `go vet`, `go build`, `go test -count=1 -race ./...`, and `scripts/ci.ps1 -StrictHttpErrors` all green)
**Re-verification:** Yes — runtime evidence recorded 2026-12-29

> **Runtime Verification Recorded (2026-12-29):** Executed by user in PowerShell:
> - `go vet ./...`: PASS (clean)
> - `go build -o "$env:TEMP\crawlsync-phase5-check.exe" ./cmd/crawlsync`: PASS (clean)
> - `go test -count=1 -race ./...`: PASS (`cluster` 5.901s, `controller` 27.369s, `fetcher` 4.476s, `parser` 1.833s, `server` 15.744s, `state` 3.191s, `urlmanager` 2.312s)
> - `scripts/ci.ps1 -StrictHttpErrors`: **ALL MOCK-SITE & DISTRIBUTED E2E CHECKS PASSED** (`[5a/5]` fail-closed non-loopback check passed; `[5b/5]` `1x /robots.txt`, `0x /blocked.html`, `0 duplicate records`, `extra_fetches=1`, `reclaimed_leases=1`, `pacing_span=6.07s >= 0.80s`, `killed=worker-2 -> COMPLETED`)
> - `git diff --stat go.mod go.sum testsite/server.py internal/controller/interfaces.go`: empty (0 lines changed)
> - Cosmetic note: Python `ThreadingHTTPServer` printed an expected `ConnectionResetError [WinError 10054]` traceback when releasing the `/slow.html` response after `worker-2` was forcibly killed mid-flight.
> - Optional visual check: open dashboard in `-mode coordinator` vs `-serve` standalone mode to visually spot-check the matte graphite Cluster panel (`D-09`).

---

## Goal Achievement

### Observable Truths (Static Audit)

| # | Truth | Static Status | Evidence |
|---|-------|---------------|----------|
| 1 | `urlmanager.Manager.MarkPending(normURL)` transitions `in_progress`/`retrying`/`failed` back to `pending`, clears `NextRetryAt`, preserves `RetryCount`, and maintains `O(1)` incremental stats parity | ✓ STATICALLY VERIFIED | [manager.go](file:///d:/College/Sem%205/CrawlSync/internal/urlmanager/manager.go#L179-L195) uses `applyStatusDelta(..., -1)` before mutation and `applyStatusDelta(..., 1)` after mutation; preserves `item.RetryCount` and `item.ErrorMessage`; `RobotsBlocked` only counts `StatusFailed`. Tested by `TestURLManager_MarkPending` in [manager_test.go](file:///d:/College/Sem%205/CrawlSync/internal/urlmanager/manager_test.go#L1094-L1177). |
| 2 | `controller.NormalizeHostKey(rawURL)` is exported and `HostFrontier` remains single-owner with zero mutexes | ✓ STATICALLY VERIFIED | [frontier.go](file:///d:/College/Sem%205/CrawlSync/internal/controller/frontier.go#L18-L41); `normalizeHostKey` delegates to `NormalizeHostKey`; no `sync.Mutex`/`sync.RWMutex` in `HostFrontier`. |
| 3 | `fetcher.FetchResult.ContentType` is populated on 2xx HTML and rejected non-HTML 2xx responses without altering status classification or SSRF guards | ✓ STATICALLY VERIFIED | [fetcher.go](file:///d:/College/Sem%205/CrawlSync/internal/fetcher/fetcher.go#L34), [fetcher.go](file:///d:/College/Sem%205/CrawlSync/internal/fetcher/fetcher.go#L291-L297). Asserted in [fetcher_test.go](file:///d:/College/Sem%205/CrawlSync/internal/fetcher/fetcher_test.go#L41-L43) and [fetcher_test.go](file:///d:/College/Sem%205/CrawlSync/internal/fetcher/fetcher_test.go#L71-L73). |
| 4 | `controller.URLStore`, `go.mod`, and `testsite/server.py` remain completely unchanged with zero new external dependencies | ✓ STATICALLY VERIFIED | [interfaces.go](file:///d:/College/Sem%205/CrawlSync/internal/controller/interfaces.go#L26-L37) has no `MarkPending`; [go.mod](file:///d:/College/Sem%205/CrawlSync/go.mod#L1-L10) lists only `robotstxt`, `x/net`, `x/sync`, `x/time`; [server.py](file:///d:/College/Sem%205/CrawlSync/testsite/server.py) contains only Phase 1–3 routes. |
| 5 | `internal/cluster/` has an acyclic import graph (never imports `internal/server`) and zero external dependencies | ✓ STATICALLY VERIFIED | Imports checked in `protocol.go` (stdlib), `auth.go` (stdlib), `coordinator.go` (stdlib + `controller`, `fetcher`, `parser`, `state`, `urlmanager`), `worker.go` (stdlib + `fetcher`, `parser`). |
| 6 | Coordinator owns `HostFrontier`, `URLStore` (`+ MarkPending`), `RobotsCache`, `SessionStore`, and `LocalPageStore`, never holds `coord.mu` across I/O, and guards completion with `inFlightOps` | ✓ STATICALLY VERIFIED | [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L26-L31), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L417-L430), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L582-L597), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L975-L985), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L1158-L1160). |
| 7 | Leases use 128-bit `crypto/rand` hex fencing tokens; `Heartbeat` never resurrects expired leases; reaper bounds reclaims at `DefaultMaxLeaseReclaims` (`3`) | ✓ STATICALLY VERIFIED | [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L144-L150), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L326-L333), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L536-L543), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L774-L810). |
| 8 | `TaskAckRequest` and `LeasedTask` omit `saved_path`, `storage_dir`, and `allow_local`; Coordinator persists strictly via `pageStore.Save(lease.URL, req.Body)` on `OutcomeCompleted` and bypasses `pageStore.Save` on `OutcomeFailed` | ✓ STATICALLY VERIFIED | [protocol.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/protocol.go#L91-L120), [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L552-L586). **Hardening note:** see Warning W-01/W-02 on untrusted `CrawlDelayMs`/`RetryAfterMs` bounds. |
| 9 | Worker reuses `fetcher.Fetcher` and `parser.ExtractLinks`, enforces its own `AllowLocal`, caches Fetchers per `(seedHost, sameDomainOnly, timeoutMs)`, handles `409`/`404`, and NACK-releases active leases with `worker_shutdown` on cancel | ✓ STATICALLY VERIFIED | [worker.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/worker.go#L204-L230), [worker.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/worker.go#L261-L267), [worker.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/worker.go#L319-L330), [worker.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/worker.go#L353-L441), [worker.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/worker.go#L445-L470). |
| 10 | `ValidateCoordinatorBind` fails closed on non-loopback hosts without token; `ConstantTimeBearerMatch` uses SHA-256 + `subtle.ConstantTimeCompare`; zero token logging across all files | ✓ STATICALLY VERIFIED | [auth.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/auth.go#L13-L56), [server.go](file:///d:/College/Sem%205/CrawlSync/internal/server/server.go#L136-L144), [cluster_handlers.go](file:///d:/College/Sem%205/CrawlSync/internal/server/cluster_handlers.go#L19-L30), [main.go](file:///d:/College/Sem%205/CrawlSync/cmd/crawlsync/main.go#L86-L90), [main.go](file:///d:/College/Sem%205/CrawlSync/cmd/crawlsync/main.go#L398-L401), [main.go](file:///d:/College/Sem%205/CrawlSync/cmd/crawlsync/main.go#L516-L519). |
| 11 | `CrawlerService` uses the 8-method `crawlRunner` interface identically for `*controller.Controller` and `*cluster.SessionRunner`; `handlers.go`/`cluster_handlers.go` enforce strict JSON, `10 MiB` ACK / `64 KiB` control caps, bearer auth, `405` guards, and unauthenticated `GET /api/cluster/status` | ✓ STATICALLY VERIFIED | [service.go](file:///d:/College/Sem%205/CrawlSync/internal/server/service.go#L119-L135), [service.go](file:///d:/College/Sem%205/CrawlSync/internal/server/service.go#L387-L396), [service.go](file:///d:/College/Sem%205/CrawlSync/internal/server/service.go#L750-L759), [handlers.go](file:///d:/College/Sem%205/CrawlSync/internal/server/handlers.go#L56-L67), [handlers.go](file:///d:/College/Sem%205/CrawlSync/internal/server/handlers.go#L122-L126), [handlers.go](file:///d:/College/Sem%205/CrawlSync/internal/server/handlers.go#L211-L273), [cluster_handlers.go](file:///d:/College/Sem%205/CrawlSync/internal/server/cluster_handlers.go#L54-L167). |
| 12 | `APIResponse.data` envelope, CLI flags, JSON keys, and DOM escaping (`Components.escapeHTML`) match verbatim across Go, JS, and Python | ✓ STATICALLY VERIFIED | Go `writeJSON` wraps in `APIResponse{Success: true, Data: ...}` ([handlers.go](file:///d:/College/Sem%205/CrawlSync/internal/server/handlers.go#L159-L165)); `worker.go` unwraps `apiEnvelope.Data`; `api.js` unwraps `json.data` ([api.js](file:///d:/College/Sem%205/CrawlSync/web/js/api.js#L122-L125)); `run_e2e_mock.py` unwraps `resp.get("data", {})` ([run_e2e_mock.py](file:///d:/College/Sem%205/CrawlSync/scripts/run_e2e_mock.py#L723), [run_e2e_mock.py](file:///d:/College/Sem%205/CrawlSync/scripts/run_e2e_mock.py#L745), [run_e2e_mock.py](file:///d:/College/Sem%205/CrawlSync/scripts/run_e2e_mock.py#L761), [run_e2e_mock.py](file:///d:/College/Sem%205/CrawlSync/scripts/run_e2e_mock.py#L772)); `components.js` escapes dynamic worker fields ([components.js](file:///d:/College/Sem%205/CrawlSync/web/js/components.js#L194-L256)). |
| 13 | Single-binary `-mode standalone\|coordinator\|worker` CLI and `scripts/run_e2e_mock.py` (`check_coordinator_fail_closed` + `check_distributed_cluster`) use valid flags, DTO keys, checkpoint path, and clean Windows `proc.kill()` handling | ✓ STATICALLY VERIFIED | [main.go](file:///d:/College/Sem%205/CrawlSync/cmd/crawlsync/main.go#L23-L106), [run_e2e_mock.py](file:///d:/College/Sem%205/CrawlSync/scripts/run_e2e_mock.py#L539-L826). |

**Static Score:** `13/13` static contracts verified (**0 compile errors**, **0 missing/unused imports**, **0 type mismatches**, **0 contract mismatches**, **2 defense-in-depth warnings**, **runtime verification pending**).

---

## Cross-Package & Wire Contract Verification

### 1. `crawlRunner` Interface Parity (`internal/server/service.go`)
Verified verbatim against both `*controller.Controller` ([controller.go](file:///d:/College/Sem%205/CrawlSync/internal/controller/controller.go)) and `*cluster.SessionRunner` ([coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L959-L1371)):
- `Run(context.Context) error` ✓
- `Pause() error` ✓
- `Resume() error` ✓
- `Stop() error` ✓
- `CreateCheckpoint() (*state.Checkpoint, error)` ✓
- `SessionID() string` ✓
- `CumulativeElapsed() time.Duration` ✓
- `GetWorkerStates() []controller.WorkerInfo` ✓

All 3 references inside `service.go` (`activeController`, `ctrl` in `startSessionInternal`, `ctrl` parameter in `superviseSession`) are widened to `crawlRunner`. Lock hierarchy is strictly acyclic: `server.mu` → `coord.mu` → `urlStore.mu`.

### 2. JSON Key Parity (`cluster.ClusterStatus` / `cluster.WorkerNodeStatus` ↔ `web/js/` ↔ `scripts/run_e2e_mock.py`)
| Go Struct Field | JSON Tag | `web/js/dashboard.js` / `components.js` | `scripts/run_e2e_mock.py` |
|-----------------|----------|------------------------------------------|---------------------------|
| `ClusterStatus.Mode` | `mode` | `clusterData.mode` ✓ | `cluster_data.get("mode")` ✓ |
| `ClusterStatus.ActiveLeases` | `active_leases` | `clusterData.active_leases` ✓ | — |
| `ClusterStatus.ReclaimedLeases` | `reclaimed_leases` | `clusterData.reclaimed_leases` ✓ | `final_cluster.get("reclaimed_leases", 0)` ✓ |
| `ClusterStatus.OnlineWorkers` | `online_workers` | `clusterData.online_workers` ✓ | `cluster_data.get("online_workers")` ✓ |
| `ClusterStatus.Workers` | `workers` | `clusterData.workers` ✓ | `resp.get("data", {}).get("workers", [])` ✓ |
| `WorkerNodeStatus.WorkerID` | `worker_id` | `worker.worker_id` (escaped) ✓ | `w.get("worker_id")` ✓ |
| `WorkerNodeStatus.Status` | `status` | `worker.status` (escaped) ✓ | — |
| `WorkerNodeStatus.Concurrency` | `concurrency` | `worker.concurrency` (`formatNumber`) ✓ | — |
| `WorkerNodeStatus.HeartbeatAgeMs` | `heartbeat_age_ms` | `worker.heartbeat_age_ms` (`formatDuration` + `escapeHTML`) ✓ | — |
| `WorkerNodeStatus.ActiveLeases` | `active_leases` | `worker.active_leases` (`formatNumber`) ✓ | `w.get("active_leases", 0)` ✓ |
| `WorkerNodeStatus.CompletedCount` | `completed_count` | `worker.completed_count` (`formatNumber`) ✓ | — |
| `WorkerNodeStatus.FailedCount` | `failed_count` | `worker.failed_count` (`formatNumber`) ✓ | — |

### 3. `APIResponse` Wrapping Consistency
- `GET /api/cluster/status` returns `APIResponse{Success: true, Data: ClusterStatus}` (`{"success":true,"data":{...}}`).
- `web/js/api.js`: `_request()` checks `if (json && json.success !== undefined) return json.data;`.
- `internal/cluster/worker.go`: `postJSON()` decodes `apiEnvelope` and unmarshals `env.Data`.
- `scripts/run_e2e_mock.py`: reads `resp.get("data", {})` on `/api/cluster/status` and `st.get("data", {}).get("state", "")` on `/api/crawl/status`.

### 4. `scripts/run_e2e_mock.py` Audit
- `check_coordinator_fail_closed`: strips `CRAWLSYNC_CLUSTER_TOKEN` from `env`, binds `0.0.0.0` without `-cluster-token`, asserts non-zero exit and `"token"` in combined output. ✓
- `check_distributed_cluster`:
  - Uses in-process `ThreadingHTTPServer(("127.0.0.1", 0), TrackingHandler)` and file-backed child logs (zero `subprocess.PIPE` deadlock risk). ✓
  - CLI flags (`-mode`, `-host`, `-port`, `-dir`, `-checkpoint-dir`, `-allow-local`, `-lease-ttl`, `-heartbeat-interval`, `-domain-delay`, `-max-retries`, `-coordinator`, `-worker-id`, `-workers`) match `cmd/crawlsync/main.go` verbatim. ✓
  - `POST /api/crawl/start` payload (`url`, `workers`, `max_pages`, `max_depth`, `domain_delay_ms`) matches `StartCrawlRequestDTO` verbatim. ✓
  - `checkpoint.json` path matches `filepath.Join(cp_dir, state.CheckpointFileName)`. ✓
  - Windows `proc.kill()`: `victim_proc.kill(); victim_proc.wait(timeout=5)` hard-kills the worker (`TerminateProcess` on Windows), forcing genuine lease-expiry reclaim (`-lease-ttl 4s`, reaper every `1s`); `finally` calls `stop_process` on all remaining processes and shuts down `mock_server` cleanly. ✓

### 5. Security & XSS Audit
- **Token logging:** Zero occurrences of logging/printing `clusterToken` / `ClusterToken` in `cmd/crawlsync/main.go`, `internal/cluster/auth.go`, `internal/cluster/worker.go`, `internal/cluster/coordinator.go`, or `internal/server/cluster_handlers.go`.
- **XSS escaping:** `Components.escapeHTML` wraps `worker.worker_id`, `worker.status` (via `safeStatus` fallback), and `heartbeatAge` in `renderClusterWorkerRow`, and `label` in `renderModeBadge`; counts pass through `formatNumber` (returns `'0'` on `NaN`).
- **DOM IDs & hidden state:** `#header-mode-badge`, `#nav-cluster`, `#section-cluster`, `#cluster-active-workers`, `#cluster-inflight-leases`, `#cluster-reclaimed-leases`, `#cluster-workers-tbody` all match between `web/index.html` and `web/js/dashboard.js`. `[hidden] { display: none !important; }` ensures `#nav-cluster` and `#section-cluster` stay hidden in standalone mode. `web/js/app.js` ignores clicks on hidden nav targets (`if (!targetEl || targetEl.hidden) return;`).
- **Matte graphite aesthetic:** Only existing CSS custom properties (`--border-subtle`, `--font-mono`, `--text-secondary`, etc.) are used; zero purple gradients, glows, emoji labels, or external libs added.

---

## Anti-Patterns & Findings Found

| File | Line | Pattern | Severity | Impact |
|------|------|---------|----------|--------|
| [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L563) & [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L696) | 563, 696 | `time.Duration(req.RetryAfterMs) * time.Millisecond` without `math.MaxInt64 / int64(time.Millisecond)` overflow check | ⚠️ Warning | Authenticated/malicious worker sending `retry_after_ms > 9223372036854` silently overflows `int64` duration before `policy.ExceedsMax(retryAfter)` runs (unlike `service.go:255` and `handlers.go:336` which guard `maxDomainDelayMs`). |
| [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L560), [623](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L623), [676](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L676) | 560, 623, 676 | `time.Duration(req.CrawlDelayMs) * time.Millisecond` neither overflow-checked nor capped at `fetcher.MaxCrawlDelay` (`30s`) | ⚠️ Warning | Authenticated/malicious worker can pass an arbitrarily large `crawl_delay_ms` to stall a host's `HostFrontier` limiter indefinitely (beyond `RobotsCache`'s 30s cap), or overflow `time.Duration` to negative. Normal `Worker` always sends `0`. |
| [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L611) | 611 | `time.Duration(req.DurationMs) * time.Millisecond` without overflow cap | ℹ️ Info | Benign metadata display wrap-around if a hostile worker sends huge `duration_ms`. |
| [coordinator.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator.go#L950) | 950 | `isDisallowedHostname` returns `false` when `net.LookupIP(h)` fails | ℹ️ Info | Intentionally mirrors `internal/state/recovery.go:242-250`; actual fetches still fail closed in `fetcher.Fetcher`'s dial/redirect guards. |
| [coordinator_test.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator_test.go#L284) | 284 | `if len(claimed) == 1 && len(paceResp.Tasks) == 0 && paceResp.PollAfterMs <= 0` | ℹ️ Info | Assertion silently passes if `paceResp.Tasks` is non-empty after `ObserveCrawlDelay` (e.g. if `SetLimitAt` retained a token from `rate.Inf`). |
| [coordinator_test.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/coordinator_test.go#L733-L740) | 733–740 | Comment claims Pause & Resume shifts retrying `NextRetryAt`, but no retrying URL is present/asserted | ℹ️ Info | Minor test coverage gap (code in `shiftPausedTimersLocked` itself is correct). |
| [worker.go](file:///d:/College/Sem%205/CrawlSync/internal/cluster/worker.go#L25) / [server.go](file:///d:/College/Sem%205/CrawlSync/internal/server/server.go#L28) | 25 / 28 | Worker `defaultAckHTTPTimeout = 30s` exceeds server `DefaultReadTimeout = 15s` | ℹ️ Info | Fine on LAN/loopback; slow remote 5 MiB base64 uploads could hit the server's 15s read timeout first. |

**Debt markers (`TBD`/`FIXME`/`XXX`):** None found in any Phase 5 file.
**Compile errors / unused imports / missing imports / type mismatches:** None found in any Phase 5 file.

---

## Requirements Coverage

| Requirement | Source Plan | Description | Static Status | Runtime Status |
|-------------|-------------|-------------|---------------|----------------|
| DIST-01 | 05-01, 05-02, 05-03, 05-04 | Host-partitioned distributed frontier, Coordinator + stateless Worker nodes, task leases (`ACK`/`NACK`) with heartbeats, shared/partitioned `RobotsCache` and deduplication, and cluster observability in dashboard | ✓ Structurally satisfied (note SC-4 per-domain table scoped out by D-09 minimal panel) | Pending runtime verification |

---

## Pending Runtime Verification Commands

Run these commands in a working shell environment (where subprocess initialization succeeds) to complete Phase 5 verification:

```powershell
# 1. Static vet & compile check
go vet ./...
go build -o "$env:TEMP\crawlsync-phase5-check.exe" ./cmd/crawlsync
Remove-Item "$env:TEMP\crawlsync-phase5-check.exe" -ErrorAction SilentlyContinue

# 2. Full race-detector test suite across all packages (including new cluster & server tests)
go test -count=1 -race ./...

# 3. Full CI pipeline including standalone + multi-process distributed E2E & fail-closed bind check
powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors

# 4. Confirm go.mod, go.sum, and testsite/server.py remain clean
git diff --stat go.mod go.sum testsite/server.py internal/controller/interfaces.go
```

---

## Human Verification Required

1. **Execute Pending Runtime Commands** — Run the 4 command blocks above and verify exit code `0` with zero `-race` reports.
2. **Dashboard Visual & Interactive Check** — Launch `crawlsync -serve` (confirm `Standalone` badge and hidden `#section-cluster`/`#nav-cluster`) and `crawlsync -mode coordinator` with 1–2 workers (confirm `Coordinator` badge, live metrics, and escaped worker table rows).
3. **SC-4 Scope Confirmation** — Confirm that session-level `domain_delay_ms`/`max_retries` + URL-level retry metadata + Cluster worker/lease telemetry satisfies SC-4's *"per-domain politeness and retry state"* wording per D-09 (no separate per-domain table exists in `ClusterStatus`).
4. **Optional Hardening Decision** — Decide whether to cap/overflow-guard `req.CrawlDelayMs` (at `fetcher.MaxCrawlDelay`) and `req.RetryAfterMs` (at `math.MaxInt64 / int64(time.Millisecond)`) in `internal/cluster/coordinator.go` before shipping beyond trusted loopback/token workers.

---

_Verified: 2026-12-29T08:08:00Z_
_Verifier: the agent (gsd-verifier, static source audit mode)_
