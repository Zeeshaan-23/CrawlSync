---
phase: 05-distributed-crawling-architecture
plan: 04
subsystem: cli-dashboard-e2e
tags: [cli, dashboard, cluster, e2e, distributed]
status: complete
dependency_graph:
  requires:
    - "05-01"
    - "05-02"
    - "05-03"
  provides:
    - "Single crawlsync binary supporting -mode standalone|coordinator|worker"
    - "Matte graphite Cluster observability section in embedded web/ dashboard"
    - "Multi-process distributed E2E verification suite in scripts/run_e2e_mock.py"
  affects:
    - "cmd/crawlsync/main.go"
    - "web/index.html"
    - "web/css/styles.css"
    - "web/js/api.js"
    - "web/js/components.js"
    - "web/js/dashboard.js"
    - "web/js/app.js"
    - "scripts/run_e2e_mock.py"
tech-stack:
  added: []
  patterns:
    - "Fail-closed coordinator bind validation before constructing server/listeners"
    - "Env-var bearer token fallback without secret logging"
    - "Mode-gated dashboard UI with Components.escapeHTML on all dynamic worker strings"
    - "In-process ThreadingHTTPServer + temp log files for deadlock-free multi-process E2E"
key-files:
  created: []
  modified:
    - cmd/crawlsync/main.go
    - web/index.html
    - web/css/styles.css
    - web/js/api.js
    - web/js/components.js
    - web/js/dashboard.js
    - web/js/app.js
    - scripts/run_e2e_mock.py
key-decisions:
  - "Preserved 100% of standalone CLI, -serve, and standalone E2E behavior unchanged"
  - "Did not modify go.mod, go.sum, or testsite/server.py"
  - "Used [hidden] { display: none !important; } in CSS so flex nav/panel rules cannot expose #nav-cluster/#section-cluster in standalone mode"
  - "Used slow_release threading.Event in E2E /slow.html handler so teardown never stalls waiting for sleeping request threads"
metrics:
  tasks: 3
  files_modified: 8
  completed_date: "2026-12-29"
actuals:
  tasks: 3
  commits: 0
  note: "No git commit performed per caller constraint (commit_docs: false / user approval required)"
---

# Phase 5 Plan 04: Single-Binary CLI, Cluster Dashboard & Distributed E2E Summary

Single `crawlsync` binary `-mode standalone|coordinator|worker` wiring with fail-closed non-loopback bind checks, matte graphite mode-gated Cluster observability panel with XSS-safe rendering, and deadlock-free multi-process distributed E2E verification (`1 Coordinator + 2 Workers` + crash reclaim).

## Changes Implemented

### Task 1: Single-binary CLI wiring (`cmd/crawlsync/main.go`)
- Added flags: `-mode` (`standalone|coordinator|worker`, default `standalone`), `-coordinator` (`http://127.0.0.1:8080`), `-worker-id` (auto-generated via `cluster.GenerateWorkerID()` when empty), `-cluster-token` (falls back to `os.Getenv("CRAWLSYNC_CLUSTER_TOKEN")` when flag not explicitly passed; raw token is never printed/logged), `-lease-ttl` (`cluster.DefaultLeaseTTL`), and `-heartbeat-interval` (`cluster.DefaultHeartbeatInterval`).
- Validated `-mode`, `*leaseTTL > 0`, `*heartbeatInterval > 0`, and `*heartbeatInterval < *leaseTTL` immediately after `flag.Parse()`.
- `-mode coordinator`: calls `cluster.ValidateCoordinatorBind(*host, clusterToken)` before constructing coordinator or server (fails closed with `[Config ERROR]` and exit `1`), builds `*cluster.Coordinator`, wires it into `server.ServiceOptions.Coordinator` and `server.ServerConfig.{Coordinator,ClusterToken}`, preserves `-resume`/`-retry-failed` via `runServerMode`, and prints auth status (`enabled (bearer token)` or `disabled (loopback only)`) plus `/api/cluster/*` routes.
- `-mode worker`: validates concurrency (`1..64`), builds `*cluster.Worker` with worker-local `AllowLocal`, and runs under `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)` so active leases are gracefully `NACK`-released on shutdown.
- `-mode standalone` (default): 100% backward-compatible with all existing CLI flags, `-serve`, and `scripts/ci.ps1`.

### Task 2: Minimal matte graphite Cluster observability section (`web/*`)
- **`web/index.html`**: Added `#header-mode-badge` (`Standalone` default) inside `.header-title-group`, initially hidden `#nav-cluster` sidebar link with matching stroke SVG icon, and initially hidden `#section-cluster` panel with 3 summary metrics (`Active workers`, `In-flight leases`, `Reclaimed leases`) and 7-column workers table (`Worker ID`, `Status`, `Concurrency`, `Heartbeat age`, `Active leases`, `Completed`, `Failed`).
- **`web/css/styles.css`**: Added `[hidden] { display: none !important; }`, `.state-badge.badge-url-failed` border/dot styles, `.cluster-metrics-strip` (3-column grid collapsing on mobile), `.cluster-worker-id`, and `.cluster-num-cell` reusing only existing matte graphite CSS variables (`--color-danger`, `--font-mono`, `--text-primary`, `--text-secondary`). Zero gradients, glows, external libraries, or emojis.
- **`web/js/api.js`**: Added `getClusterStatus()` calling `GET /api/cluster/status` with a standalone fallback object on `404`.
- **`web/js/components.js`**: Added `renderModeBadge(mode)` and `renderClusterWorkerRow(worker)` passing all dynamic server strings (`worker_id`, `status`, formatted `heartbeat_age_ms`) through `Components.escapeHTML(...)` (mitigating **T-05-09**), mapping statuses (`online` → `badge-running`, `draining` → `badge-paused`, `stale` → `badge-url-failed`, `offline` → `badge-stopped`).
- **`web/js/dashboard.js`**: Added `this.state.cluster`, cached Cluster DOM refs, polled `this.api.getClusterStatus().catch(() => null)` alongside `getStatus()` inside `refreshAll()` (so connected workers display even when `IDLE`), and added `_renderCluster()` keeping `#nav-cluster` and `#section-cluster` hidden in standalone mode with zero clutter.
- **`web/js/app.js`**: Guarded sidebar navigation click handler so hidden sections cannot be activated or scrolled to.

### Task 3: Multi-process distributed E2E suite (`scripts/run_e2e_mock.py`)
- Left all existing standalone checks (`[1/4]`–`[4/4]`) completely untouched and did not modify `testsite/server.py`.
- Added `check_coordinator_fail_closed(binary, work_dir)` verifying `-mode coordinator -host 0.0.0.0` with no token and unset `CRAWLSYNC_CLUSTER_TOKEN` exits non-zero with a config error mentioning `token`.
- Added `check_distributed_cluster(binary, work_dir)` using an in-process Python stdlib `ThreadingHTTPServer` (with `threading.Lock` event capture and temp log files for child processes — zero `subprocess.PIPE` deadlock risk!) running **1 Coordinator (`-lease-ttl 4s -heartbeat-interval 1s -domain-delay 300ms`) + 2 Workers (`worker-1`, `worker-2`)** against `/robots.txt`, `/` linking to `/p1.html`..`/p6.html`, `/slow.html`, and `/blocked.html`, asserting:
  1. Exactly 1 `GET /robots.txt` fetch across both workers.
  2. Zero requests to `/blocked.html`.
  3. Zero duplicate normalized URL records in `checkpoint.json`, all 8 expected pages completed, and `extra_fetches <= reclaimed_leases`.
  4. Multi-worker per-domain pacing span `>= 0.80s` across 8 non-robots URLs at `300ms` delay (clearing `HostFrontier` burst=3).
  5. Deterministic mid-crawl kill: waits for `/slow.html` to arrive, queries `GET /api/cluster/status` to kill a worker with `active_leases > 0`, verifies `reclaimed_leases >= 1`, and confirms surviving worker completes the crawl (`state == "COMPLETED"`).
- Normalizes empty trailing path to `"/"` when matching `checkpoint.json` URLs and releases `slow_release` event, stops child processes, shuts down the HTTP server, and closes log file handles cleanly in `finally:`.

## Verification Status

- **Shell verification:** **PASS** (user-executed 2026-12-29: `go vet ./...`, temp-path `go build`, `go test -count=1 -race ./...`, and `scripts/ci.ps1 -StrictHttpErrors` — ALL MOCK-SITE & DISTRIBUTED E2E CHECKS PASSED: `1x /robots.txt`, `0x /blocked.html`, `0 duplicate records`, `extra_fetches=1`, `reclaimed_leases=1`, `pacing_span=6.07s >= 0.80s`, `killed=worker-2 -> COMPLETED`).
- **Manual static audit:** PASSED across all 8 modified files:
  - `cmd/crawlsync/main.go`: Verified all imports used, exact parameter count/order/types for `runServerMode` (16 params) and `runWorkerMode` (5 params), exact field names matching `internal/cluster/{protocol,auth,coordinator,worker}.go` and `internal/server/{service,server}.go`, zero token logging, fail-closed bind validation before server construction.
  - `web/js/api.js`: Verified single `getClusterStatus()` method (removed accidental duplicate caught during edit review) and exact `/api/cluster/status` envelope unwrapping.
  - `web/index.html` / `web/css/styles.css` / `web/js/{components,dashboard,app}.js`: Verified matching DOM IDs, 7-column header/body alignment, balanced HTML tags, CSS variable definitions, `[hidden]` safety rule, and full `Components.escapeHTML(...)` escaping for T-05-09.
  - `scripts/run_e2e_mock.py`: Verified Python 3.10+ syntax, indentation, f-strings, `nonlocal slow_hits`, no `subprocess.PIPE` deadlocks on daemon processes, Windows-safe teardown closing log files before `shutil.rmtree`.
- **Untouched protected files:** `go.mod`, `go.sum`, and `testsite/server.py` were not modified. No `git commit` or `git push` was run.

## Deviations from Plan

### Auto-fixed Issues

**1. [Rule 1 - Bug] Removed accidental duplicate `getClusterStatus()` in `web/js/api.js`**
- **Found during:** Task 2 edit
- **Issue:** Target string `GET /api/urls` matched both `GET /api/urls` and `GET /api/urls/{id}` comments, inserting `getClusterStatus()` twice.
- **Fix:** Removed the second copy immediately and verified via `read_file`.
- **Files modified:** `web/js/api.js`

**2. [Rule 1 - Bug] Normalized empty path after host split to `"/"` in `scripts/run_e2e_mock.py`**
- **Found during:** Task 3 review
- **Issue:** If the normalizer omits a trailing slash on the root URL, `split(f":{site_port}", 1)[-1]` yields `""` instead of `"/"`.
- **Fix:** Changed expression to `(u.get("normalized", "").split(f":{site_port}", 1)[-1] or "/")`.
- **Files modified:** `scripts/run_e2e_mock.py`

## Threat Flags

None — T-05-09 is mitigated by escaping all dynamic strings in `renderModeBadge` and `renderClusterWorkerRow` via `Components.escapeHTML(...)`, and Coordinator non-loopback bind fails closed without a cluster token.

## Known Stubs

None.

## Self-Check: PASSED (static review) / Shell execution PENDING (-1073741502)

Run the following on a shell outside this sandbox to complete runtime verification:
```powershell
go vet ./...
go test -count=1 -race ./...
powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors
```
