# Phase 5: Distributed Crawling Architecture - Research

**Researched:** 2026-12-29
**Domain:** Pure Go Coordinator + Stateless Worker Distributed Web Crawling over HTTP/JSON (`net/http`, `encoding/json`, `crypto/rand`, `crypto/subtle`)
**Confidence:** HIGH

<user_constraints>
## User Constraints (from CONTEXT.md)

### Locked Decisions
- **D-01:** Implement a **pure Go Coordinator + stateless Worker topology over HTTP/JSON** using the Go standard library (`net/http`, `encoding/json`) with zero external infrastructure or codegen dependencies. — **Reversibility:** `costly` — changing transport later (e.g., gRPC or NATS JetStream) requires implementing a new coordinator/worker transport adapter while reusing the Phase 4 core interfaces.
- **D-02:** Keep a **Single Coordinator authority** owning `HostFrontier` (per-domain pacing, token buckets, cooldowns), `URLStore` (atomic deduplication + `O(1)` stats/sequence index), `RobotsCache` (RFC 9309 + `singleflight` + `Crawl-delay`), `SessionStore` (atomic checkpoint/recovery), and sharded `PageStore` (`LocalPageStore`). Workers are stateless fetch+parse runners that send discovered links, HTTP metadata, and fetched HTML body (bounded by existing 5 MB cap) back to the Coordinator — zero duplicate `/robots.txt` fetches, exact per-domain pacing across N worker processes, and no shared filesystem required. — **Reversibility:** `costly` — moving to consistent-hashed multi-coordinator shards requires host ownership routing and distributed checkpoint coordination.
- **D-03:** Use **pull-based task leases** over HTTP/JSON with **30s default lease TTL** and **10s default heartbeat interval**:
  - `POST /api/cluster/workers/register` — register worker node (`worker_id`, `concurrency`) and receive lease/heartbeat config.
  - `POST /api/cluster/workers/{id}/heartbeat` — refresh worker liveness and renew all active leases held by that worker (and indicate shutdown/draining).
  - `POST /api/cluster/tasks/claim` — claim up to `N` ready jobs from the Coordinator's `HostFrontier` (respecting per-domain pacing and `robots.txt`; returns empty slice when none are ready, never blocking indefinitely).
  - `POST /api/cluster/tasks/{leaseId}/ack` — report completed fetch (`status_code`, `duration_ms`, `content_type`, `body`, `links`, `crawl_delay_ms`) or permanent failure/robots block, validating lease ownership.
  - `POST /api/cluster/tasks/{leaseId}/nack` — report transient/retryable error (`status_code`, `retry_after_ms`, `error`, `crawl_delay_ms`) or graceful worker release so Coordinator schedules backoff or immediate requeue.
- **D-04:** Run a **stale-lease reaper** on the Coordinator that marks silent workers stale/offline after missed heartbeats and reclaims expired in-flight leases back into `HostFrontier` / `URLStore` (with bounded lease-reclaim/retry limits so poisoned URLs cannot loop indefinitely, incrementing a `reclaimed_leases` observability counter). Ignore late `ACK`/`NACK` calls for expired or reassigned lease IDs (idempotent / `409 Conflict` with fencing token or unique `lease_id`).
- **D-05:** Enforce **robots.txt centrally on Coordinator before handing out a lease** (or return a robots-blocked outcome from the Coordinator's `RobotsCache`) so stateless workers never issue uncoordinated `/robots.txt` requests or stampede origin servers. Reuse Phase 2's `fetcher.RobotsCache` SSRF-safe transport and `Crawl-delay` propagation into `HostFrontier`.
- **D-06:** Support an optional shared secret cluster token via **`-cluster-token`** flag (or **`CRAWLSYNC_CLUSTER_TOKEN`** env var) checked with constant-time comparison (`crypto/subtle.ConstantTimeCompare`) via `Authorization: Bearer <token>` on worker protocol endpoints (`/api/cluster/workers/*`, `/api/cluster/tasks/*`). When binding `-mode coordinator` to a **non-loopback host** (anything other than `127.0.0.1`, `localhost`, `::1`), fail closed at startup unless a cluster token is configured.
- **D-07:** Enforce strict HTTP request body size limits, JSON strict decoding (`DisallowUnknownFields`), server timeouts, SSRF protections (`AllowLocal` operator-controlled — workers must honor explicit `-allow-local` policy), and path-safe page persistence (`LocalPageStore.Save`) on Coordinator `ACK` payloads (bounded by existing 5 MB HTML cap plus JSON envelope overhead). Never allow workers to specify target filesystem paths or bypass `RobotsCache`/`SameDomainOnly`.
- **D-08:** Keep a **single `crawlsync` binary** with **`-mode standalone|coordinator|worker`** (default `standalone` — 100% backward-compatible with every existing flag, `-serve` dashboard, and `scripts/ci.ps1`).
  - Coordinator mode (`-mode coordinator`) starts the existing REST API + dashboard server (`-host`, `-port`) plus `/api/cluster/*` endpoints.
  - Worker mode (`-mode worker`) runs stateless HTTP fetch+parse goroutines pointing at `-coordinator http://127.0.0.1:8080`, with `-workers N` (local concurrency per node), `-worker-id` (auto-generated hostname+suffix if omitted), `-allow-local`, and `-cluster-token` (or env var), shutting down gracefully on `SIGINT`/`SIGTERM` by `NACK`-releasing uncompleted leases.
- **D-09:** Add a **read-only cluster status endpoint (`GET /api/cluster/status`)** and a **minimal Cluster section inside the existing matte graphite dashboard** (`web/`) showing: execution mode badge (`Standalone` vs `Coordinator`), active/stale worker nodes table (worker ID, concurrency, heartbeat age, active leases, completed/failed counts), total in-flight leases, and reclaimed leases counter. Preserve standalone mode cleanliness (no fake worker rows or clutter when running standalone) and match existing design tokens and layout conventions.

### Agent's Discretion
- Exact package placement for distributed coordinator/worker code (e.g., new `internal/cluster/` package consumed by `internal/server` and `cmd/crawlsync`, keeping `internal/controller`, `internal/fetcher`, `internal/parser`, `internal/state`, and `internal/urlmanager` acyclic).
- Exact HTML body encoding inside `ACK` JSON payloads (e.g., `base64` `[]byte` or UTF-8 string; preserve raw bytes accurately for `LocalPageStore` and respect the 5 MB HTML cap).
- Exact heartbeat sweep interval / stale-worker cutoff (e.g., reaper tick every `2s–5s`, worker marked stale after `30s` silence, offline/evicted after longer TTL or retained briefly for dashboard visibility).
- Exact JSON DTO shapes for `/api/cluster/*`, ensuring strict decoding (`DisallowUnknownFields`) and clean HTTP status codes (`200`, `204`, `400`, `401`, `404`, `409`).
- Exact design of the multi-process mock-site E2E test verifying: 1 Coordinator + 2 Worker processes crawling the mock site with zero duplicate URL downloads, exact per-domain pacing across workers, zero duplicate `/robots.txt` fetches, and killing 1 worker mid-crawl triggers lease expiration & safe completion by the surviving worker.

### Deferred Ideas (OUT OF SCOPE)
- External distributed brokers (Redis Streams/ZSET, NATS JetStream) for multi-coordinator high availability
- gRPC + protobuf worker transport
- Consistent-hashed multi-coordinator host partitioning
- General dashboard/API authentication (`SEC-01` — `v2`)
- Asynchronous background checkpoint writer goroutine (`PERF-02` — `v2`)
- `Sitemap:` discovery from `robots.txt` & `<base href>`/`www.` normalization (`POLITE-03` — `v2`)
- Markdown + Images ZIP export web app and S3/R2 `PageStore` implementation (Phase 6)
</user_constraints>

<phase_requirements>
## Phase Requirements

| ID | Description | Research Support |
|----|-------------|------------------|
| **DIST-01** | Host-partitioned distributed frontier, Coordinator + stateless Worker nodes, task leases (`ACK`/`NACK`) with heartbeats, shared/partitioned `RobotsCache` and deduplication, and cluster observability in dashboard | Single-authority `internal/cluster.Coordinator` reusing `controller.HostFrontier`, `controller.URLStore`/`urlmanager.Manager`, `controller.SessionStore`/`state.CheckpointManager`, `controller.PageStore`/`LocalPageStore`, `controller.BackoffPolicy`, and `fetcher.RobotsCache`; `internal/cluster.Worker` reusing `fetcher.Fetcher` and `parser.ExtractLinks`; `crawlRunner` interface inside `internal/server.CrawlerService`; `/api/cluster/*` HTTP/JSON handlers with constant-time bearer auth and strict body caps; single-binary `-mode standalone|coordinator|worker` CLI; minimal matte graphite Cluster UI in `web/index.html`, `web/css/styles.css`, `web/js/{api,components,dashboard}.js`. |
</phase_requirements>

## Summary

CrawlSync already has clean Phase 4 decoupled seams (`controller.Frontier`, `controller.URLStore`, `controller.SessionStore`, `controller.PageStore`, and read-only `server.URLStore`) and zero external broker dependencies in `go.mod` (`github.com/temoto/robotstxt v1.1.2`, `golang.org/x/net v0.62.0`, `golang.org/x/sync v0.25.0`, `golang.org/x/time v0.16.0` on `go 1.27.3`) `[VERIFIED: go.mod:1-10]`. Phase 5 can implement `DIST-01` cleanly with **zero new external dependencies** by adding one new package, `internal/cluster/`, that sits directly above the Phase 4 core packages and below `internal/server` and `cmd/crawlsync` — preserving a strictly acyclic dependency DAG.

The cleanest, smallest design reuses `internal/server.CrawlerService` for all session lifecycle, recovery, pause/resume/stop, checkpointing, and REST observability endpoints (`/api/crawl/*`, `/api/urls`, `/api/workers`) by extracting an 8-method unexported `crawlRunner` interface matching `*controller.Controller` verbatim. In `standalone` mode, `CrawlerService` builds `*controller.Controller`; in `coordinator` mode, it attaches the session to `*cluster.Coordinator`, which returns a `crawlRunner` backed by `HostFrontier`, `RobotsCache`, `LocalPageStore`, `CheckpointManager`, lease management, and a stale-lease reaper. Workers never touch `/robots.txt`, never specify filesystem paths, and honor their own `-allow-local` flag while fetching and parsing HTML via existing `fetcher.Fetcher` and `parser.ExtractLinks`.

Key correctness subtleties discovered during codebase inspection:
1. **`internal/urlmanager/manager.go` lacks `MarkPending(normURL string)`**: adding this 10-line method (reusing `applyStatusDelta`) lets graceful worker shutdown (`NACK` with `reason: "worker_shutdown"`) and stale-lease reclaim return URLs to `pending` cleanly without corrupting incremental `O(1)` stats or burning HTTP `retry_count`.
2. **Atomic termination requires tracking `inFlightOps` alongside `len(leases)`**: because `RobotsCache.Check` (during `Claim`) and `LocalPageStore.Save` (during `ACK`) must run **outside** `coord.mu`, decrementing `frontier` or removing a lease before those blocking calls finish would otherwise let the Coordinator falsely declare `COMPLETED` and drop discovered links from the final page.
3. **Existing `decodeJSONBody` hardcodes a 1 MB limit** (`internal/server/handlers.go:171`): `POST /api/cluster/tasks/{leaseId}/ack` encodes up to 5 MiB raw HTML as base64 (`~6.67 MiB`) plus JSON metadata/links, so adding a parameterized `decodeJSONBodyWithLimit` (`10 MiB` for `/ack`, `64 KiB` for all other cluster endpoints) preserves strict decoding without breaking `/api/crawl/*`.
4. **Actual frontend asset paths are `web/css/styles.css` and `web/js/{api,components,dashboard,app}.js`** (not `web/styles.css` / `web/app.js`), and the link extractor is `internal/parser/links.go` (not `parser.go`).

**Primary recommendation:** Build `internal/cluster/` (DTOs, bearer auth + loopback check, `Coordinator` + `SessionRunner`, `Worker` HTTP client/runner), add `urlmanager.Manager.MarkPending`, `controller.NormalizeHostKey`, and `fetcher.FetchResult.ContentType` (all tiny, zero-breaking additions), wire `crawlRunner` + `/api/cluster/*` into `internal/server/`, add `-mode` flags to `cmd/crawlsync/main.go`, add the mode-gated Cluster panel to `web/`, and prove all invariants with `-race` unit/HTTP tests plus a multi-process mock-site E2E suite.

## Architectural Responsibility Map

| Capability | Primary Tier | Secondary Tier | Rationale |
|------------|-------------|----------------|-----------|
| Per-domain pacing, cooldowns, retry min-heap (`HostFrontier`) | Coordinator (`internal/cluster` + `internal/controller`) | — | Single-owner authority prevents N worker processes from multiplying request rates (`D-02`). |
| URL dedup, `O(1)` stats, sequence index (`urlmanager.Manager`) | Coordinator (`internal/cluster` + `internal/urlmanager`) | — | Atomic push-time dedup and single authoritative lifecycle ledger (`D-02`). |
| `robots.txt` fetch/cache & `Crawl-delay` (`fetcher.RobotsCache`) | Coordinator (`internal/cluster` + `internal/fetcher`) | — | Central pre-lease check with `singleflight` prevents `/robots.txt` stampedes across workers (`D-05`). |
| Atomic checkpoints (`state.CheckpointManager`) & sharded HTML persistence (`controller.LocalPageStore`) | Coordinator (`internal/cluster` + `internal/state`) | — | No shared filesystem required; workers cannot specify or tamper with paths (`D-02`, `D-07`). |
| Lease issuance, renewal, fencing (`lease_id`), stale-lease reaper | Coordinator (`internal/cluster`) | — | Authoritative lease TTL, heartbeat liveness, and bounded crash-loop protection (`D-03`, `D-04`). |
| HTTP GET fetching (5 MiB cap, SSRF dial/redirect guards) & HTML link extraction | Stateless Worker (`internal/cluster` + `internal/fetcher` + `internal/parser`) | Coordinator (re-validates links, `SameDomainOnly`, `MaxDepth`, `MaxPages`, body cap on `ACK`) | Scales network I/O and HTML parsing horizontally; Coordinator enforces defense-in-depth (`D-02`, `D-07`). |
| Cluster auth (`-cluster-token`) & fail-closed non-loopback bind | HTTP Server / CLI (`internal/cluster` + `internal/server` + `cmd/crawlsync`) | — | Protects `/api/cluster/workers/*` and `/api/cluster/tasks/*` with constant-time comparison (`D-06`). |
| Session lifecycle & observability API (`/api/crawl/*`, `/api/cluster/status`) | HTTP Server (`internal/server`) | Browser Dashboard (`web/`) | Reuses `CrawlerService` monitor pattern; read-only status avoids exposing bearer tokens to browser (`D-09`). |
| Cluster observability panel | Browser / Client (`web/`) | HTTP Server (`GET /api/cluster/status`) | Mode-gated display keeps `standalone` mode clean and matches existing matte graphite tokens (`D-09`). |

## Standard Stack

### Core (Existing `go.mod` + Go Standard Library — Zero New Dependencies)
| Library | Version | Purpose | Why Standard |
|---------|---------|---------|--------------|
| Go stdlib `net/http` | `go 1.27.3` `[VERIFIED: go.mod:3]` | HTTP/JSON Coordinator server (`ServeMux` method+path patterns) and Worker client | Zero external infra or codegen (`D-01`); matches existing `internal/server` routing. |
| Go stdlib `encoding/json` | `go 1.27.3` `[VERIFIED: go.mod:3]` | Strict DTO decoding (`DisallowUnknownFields`) and base64 `[]byte` HTML body encoding | Preserves raw bytes cleanly without UTF-8 corruption; matches existing handlers. |
| Go stdlib `crypto/rand` + `encoding/hex` | `go 1.27.3` `[VERIFIED: go.mod:3]` | 128-bit unpredictable `lease_id` fencing tokens and auto-generated `worker_id` suffix | Already used in `state.GenerateSessionID` `[VERIFIED: internal/state/checkpoint.go:75-81]`. |
| Go stdlib `crypto/subtle` + `crypto/sha256` | `go 1.27.3` `[VERIFIED: go.mod:3]` | Length-invariant constant-time bearer token comparison | Eliminates timing side-channels on `-cluster-token` auth (`D-06`). |
| `golang.org/x/time` (`rate`) | `v0.16.0` `[VERIFIED: go.mod:9]` | Per-domain token bucket inside `controller.HostFrontier` | Already in `go.mod`; reused unchanged. |
| `golang.org/x/sync` (`singleflight`) | `v0.25.0` `[VERIFIED: go.mod:8]` | `/robots.txt` coalescing inside `fetcher.RobotsCache` | Already in `go.mod`; reused unchanged. |
| `github.com/temoto/robotstxt` | `v1.1.2` `[VERIFIED: go.mod:6]` | RFC 9309 `robots.txt` parsing inside `fetcher.RobotsCache` | Already in `go.mod`; reused unchanged. |
| `golang.org/x/net` (`html`) | `v0.62.0` `[VERIFIED: go.mod:7]` | Streaming HTML link extraction inside `parser.ExtractLinks` | Already in `go.mod`; reused unchanged. |

### Supporting
| Library | Version | Purpose | When to Use |
|---------|---------|---------|-------------|
| Python 3 stdlib (`subprocess`, `urllib`, `http.server`) | Existing test harness | Multi-process mock-site E2E verification (`scripts/run_e2e_mock.py`) | Matches existing E2E suite `[VERIFIED: scripts/run_e2e_mock.py:1-28]`. |

### Alternatives Considered
| Instead of | Could Use | Tradeoff |
|------------|-----------|----------|
| Pure Go HTTP/JSON + single Coordinator | Redis Streams / NATS JetStream / gRPC | Locked out by `D-01` and `D-02`; adds external infra/codegen unnecessary for Phase 5. |
| Standard base64 `[]byte` in `ACK` JSON | Multipart/form-data or raw binary body | JSON envelope with `[]byte` gives `DisallowUnknownFields`, uniform strict decoding, atomic metadata+body delivery, and only `~33%` wire overhead (5 MiB raw -> 6.67 MiB base64). |

**Installation:** None — **zero new packages added** to `go.mod`.

## Package Legitimacy Audit

No new external packages are installed in Phase 5. All dependencies already reside in `go.mod` (`go 1.27.3`, `github.com/temoto/robotstxt v1.1.2`, `golang.org/x/net v0.62.0`, `golang.org/x/sync v0.25.0`, `golang.org/x/time v0.16.0`) `[VERIFIED: go.mod:1-10]`.

**Packages removed due to `[SLOP]` verdict:** none
**Packages flagged as suspicious `[SUS]`:** none

## Architecture Patterns

### System Architecture Diagram

```mermaid
flowchart LR
    UI["Browser Dashboard (web/)"] -->|"GET /api/crawl/*, /api/urls, /api/cluster/status"| HTTP["HTTP Server (internal/server)"]
    OP["Operator / CLI"] -->|"POST /api/crawl/start|pause|resume|stop|checkpoint"| HTTP
    HTTP -->|"crawlRunner interface"| SVC["CrawlerService"]

    subgraph COORD["Coordinator Node (-mode coordinator)"]
        SVC -->|"AttachSession / Run"| ENG["cluster.Coordinator"]
        ENG --> HF["controller.HostFrontier<br/>(single-owner pacing, cooldowns, retry heap)"]
        ENG --> RC["fetcher.RobotsCache<br/>(singleflight, Crawl-delay)"]
        ENG --> US["urlmanager.Manager<br/>(atomic dedup, O(1) stats)"]
        ENG --> PS["controller.LocalPageStore<br/>(2-hex sharded atomic disk write)"]
        ENG --> SS["state.CheckpointManager<br/>(atomic SchemaVersion=1)"]
        REAP["Stale-Lease Reaper<br/>(tick: clamp(TTL/4, 100ms, 5s))"] -->|"reclaim expired"| ENG
    end

    W1["Worker Process 1<br/>(-mode worker)"] -->|"Bearer auth: register / heartbeat / claim / ack / nack"| HTTP
    W2["Worker Process 2<br/>(-mode worker)"] -->|"Bearer auth: register / heartbeat / claim / ack / nack"| HTTP
    HTTP -->|"/api/cluster/workers/*, /api/cluster/tasks/*"| ENG

    RC -->|"1x /robots.txt per host"| ORIGIN["Target Origin Servers"]
    W1 -->|"SSRF-safe Fetch + ExtractLinks (5 MiB cap)"| ORIGIN
    W2 -->|"SSRF-safe Fetch + ExtractLinks (5 MiB cap)"| ORIGIN
```

### Package Layout & Acyclic Import DAG

Verified from reading existing package imports `[VERIFIED: internal/controller/interfaces.go:1-8]`, `[VERIFIED: internal/controller/controller.go:1-18]`, `[VERIFIED: internal/fetcher/fetcher.go:1-19]`, `[VERIFIED: internal/fetcher/robots.go:1-20]`, `[VERIFIED: internal/state/recovery.go:1-17]`, `[VERIFIED: internal/server/service.go:1-18]`, `[VERIFIED: cmd/crawlsync/main.go:1-18]`:

```
internal/parser      -> stdlib, golang.org/x/net/html
internal/urlmanager  -> stdlib
internal/fetcher     -> internal/parser, temoto/robotstxt, x/sync/singleflight
internal/state       -> internal/parser, internal/urlmanager
internal/controller  -> internal/fetcher, internal/parser, internal/state, internal/urlmanager, x/time/rate
internal/cluster     -> internal/controller, internal/fetcher, internal/parser, internal/state, internal/urlmanager   [NEW]
internal/server      -> internal/cluster, internal/controller, internal/state, internal/urlmanager, web
cmd/crawlsync        -> internal/cluster, internal/controller, internal/server, internal/state, internal/urlmanager
```

**Cycle check:** Strictly acyclic DAG. `internal/cluster` does NOT import `internal/server`, and none of the Phase 4 core packages (`parser`, `urlmanager`, `fetcher`, `state`, `controller`) import `internal/cluster` or `internal/server`.

**Suggested `internal/cluster/` file layout:**
```
internal/cluster/
├── protocol.go          # Wire DTOs, constants (lease TTL, heartbeat, body caps), worker_id regex, ClusterStatus snapshot
├── auth.go              # IsLoopbackHost, ValidateCoordinatorBind, ConstantTimeBearerMatch, RequireBearerToken middleware
├── coordinator.go       # Coordinator, lease/worker state machine, Claim/ACK/NACK, reaper, sessionRunner (crawlRunner)
├── worker.go            # Worker HTTP client + concurrent fetch/parse runner + graceful SIGINT/SIGTERM NACK release
├── auth_test.go
├── coordinator_test.go  # Lease fencing, reaper, bounded reclaim, RobotsCache singleflight, pacing, -race stress
└── worker_test.go       # Worker client against httptest Coordinator, 409 tolerance, graceful shutdown NACK release
```

### Minimal Non-Breaking Additions to Existing Packages

1. **`internal/urlmanager/manager.go`** — Add `MarkPending(normURL string) error`:
   - Reuses existing `applyStatusDelta(&m.stats, item.Status, item.ErrorMessage, -1)` / `+1` pattern `[VERIFIED: internal/urlmanager/manager.go:153-167]`.
   - Sets `item.Status = StatusPending`, `item.NextRetryAt = nil`, `item.UpdatedAt = time.Now()`.
   - Leaves `item.RetryCount` untouched so graceful worker shutdown release and stale-lease reclaim do not silently consume the URL's HTTP retry budget.
   - Does NOT modify `controller.URLStore` or `server.URLStore` (Go interfaces are structural).
2. **`internal/controller/frontier.go`** — Export `NormalizeHostKey(rawURL string) string` (currently unexported `normalizeHostKey` `[VERIFIED: internal/controller/frontier.go:18-36]`, with an unexported wrapper or updating the 2 call sites in `frontier.go` and `controller.go`) so `internal/cluster` uses the exact same scheme-agnostic `host[:port]` key normalization without duplicating logic.
3. **`internal/fetcher/fetcher.go`** — Add `ContentType string` field to `FetchResult` `[VERIFIED: internal/fetcher/fetcher.go:31-43]` and populate `res.ContentType = contentType` at line 286 so workers report the real response `Content-Type` header in `ACK`. (Zero breaking change for existing callers.)
4. **`internal/server/handlers.go`** — Factor `decodeJSONBodyWithLimit(w, r, dst, maxBytes int64) error` out of `decodeJSONBody` `[VERIFIED: internal/server/handlers.go:171-230]`, preserving `maxRequestBodyBytes = 1024 * 1024` for existing `/api/crawl/*` handlers while allowing `10 MiB` on `POST /api/cluster/tasks/{leaseId}/ack` and `64 KiB` on register/heartbeat/claim/nack.

### Pattern 1: Coordinator Integration with `CrawlerService` (`crawlRunner`)

Instead of duplicating lifecycle state transitions, pause/resume/stop synchronization, checkpoint recovery (`state.LoadWithFallback`), or `/api/crawl/*` handlers, define a minimal consumer-side interface in `internal/server/service.go`:

```go
type crawlRunner interface {
	Run(ctx context.Context) error
	Pause() error
	Resume() error
	Stop() error
	CreateCheckpoint() (*state.Checkpoint, error)
	SessionID() string
	CumulativeElapsed() time.Duration
	GetWorkerStates() []controller.WorkerInfo
}

var _ crawlRunner = (*controller.Controller)(nil)
```

Verified method signatures on `*controller.Controller`:
- `Run(parentCtx context.Context) error` `[VERIFIED: internal/controller/controller.go:262]`
- `Pause() error` `[VERIFIED: internal/controller/controller.go:532]`
- `Resume() error` `[VERIFIED: internal/controller/controller.go:538]`
- `Stop() error` `[VERIFIED: internal/controller/controller.go:581]`
- `CreateCheckpoint() (*state.Checkpoint, error)` `[VERIFIED: internal/controller/controller.go:725]`
- `SessionID() string` `[VERIFIED: internal/controller/controller.go:840]`
- `CumulativeElapsed() time.Duration` `[VERIFIED: internal/controller/controller.go:845]`
- `GetWorkerStates() []WorkerInfo` `[VERIFIED: internal/controller/controller.go:867]`

In `internal/server/service.go`:
- Change `activeController *controller.Controller` `[VERIFIED: internal/server/service.go:130]` to `activeController crawlRunner` (or rename field to `activeRunner` — check `internal/server/server_test.go` for any direct field access first; keeping field name `activeController` minimizes diff!).
- Add `Coordinator *cluster.Coordinator` to `ServiceOptions` `[VERIFIED: internal/server/service.go:42-51]`.
- In `startSessionInternal` `[VERIFIED: internal/server/service.go:349-354]`:
  - If `s.options.Coordinator == nil` (`standalone` mode): `ctrl, err = controller.NewController(cfg, mgr)` — 100% unchanged!
  - If `s.options.Coordinator != nil` (`coordinator` mode): `ctrl, err = s.options.Coordinator.AttachSession(cfg, mgr)` — attaches `cfg`, `urlStore` (`mgr`), `HostFrontier`, `RobotsCache`, `LocalPageStore`, and `CheckpointManager` to the Coordinator and returns a `crawlRunner` (zero local `WorkerPool` goroutines spawned!).
- **Single-session safety:** `CrawlerService` already enforces `ErrCrawlAlreadyRunning` / `ErrCrawlStopping` / `ErrPreviousSessionTerminating` `[VERIFIED: internal/server/service.go:173-188]`. `Coordinator` rejects `AttachSession` if a session is already running.
- **`GET /api/workers` compatibility:** `Coordinator.GetWorkerStates()` maps registered cluster workers into `[]controller.WorkerInfo` (`ID`: 1-based ordinal, `State`: `WorkerStateDownloading` when `activeLeases > 0` else `WorkerStateIdle`, `CurrentURL`: first active lease URL if any, `UpdatedAt`: `lastHeartbeat`), so existing API consumers and the Worker Pool UI card grid still render cleanly.

### Pattern 2: Coordinator Lock Hierarchy & Atomic `inFlightOps` Accounting

**Lock order (strictly acyclic — prevents deadlocks):**
1. `server.CrawlerService.mu` — **NEVER** held across blocking `ctrl.Pause()`/`Resume()`/`Stop()`/`CreateCheckpoint()` calls `[VERIFIED: internal/server/service.go:120-124]`.
2. `cluster.Coordinator.mu` — guards `workers`, `leases`, `reclaimCount`, `reclaimedLeases`, `frontier`, `session`, `paused`, `pausedAt`, `inFlightOps`. **NEVER** held during `robotsCache.Check`, `pageStore.Save`, `sessionStore.Save`, or HTTP response writes!
3. `urlmanager.Manager.mu` — leaf mutex; never calls back into `Coordinator` or `CrawlerService`.
4. `fetcher.RobotsCache.mu` — leaf mutex; never held during network I/O or `singleflight` waits `[VERIFIED: internal/fetcher/robots.go:129-130]`.

**Why `inFlightOps` is mandatory:**
- During `Claim`: `frontier.ConfirmDispatched` pops the job and consumes 1 token under `coord.mu`, increments `inFlightOps++`, then **unlocks `coord.mu`** to call `robotsCache.Check(ctx, job.URL)`. When `coord.mu` is re-acquired, either a lease is added to `coord.leases` (and `inFlightOps--`), or the URL is marked `robots_blocked` / `failed` / re-enqueued (and `inFlightOps--`).
- During `ACK`: under `coord.mu`, lease is validated and deleted from `coord.leases`, and `inFlightOps++`, then **`coord.mu` is unlocked** to call `pageStore.Save(lease.URL, req.Body)`. When `coord.mu` is re-acquired, `urlStore.MarkCompletedWithMetadata`, `ObserveCrawlDelay`, and `scheduleDiscoveredLinks` run, then `inFlightOps--` and `signalStateChange()`.
- **Completion condition** (checked in `sessionRunner.Run` event loop):
  `frontier.Len() == 0 && len(leases) == 0 && inFlightOps == 0`
- This guarantees the Coordinator can never declare `COMPLETED` or close the session while the last page is mid-`robotsCache.Check` or mid-`pageStore.Save`.

### Pattern 3: Exact HTTP/JSON API Contract (`/api/cluster/*`)

All responses use existing `APIResponse` / `APIErrorResponse` envelopes `[VERIFIED: internal/server/models.go:9-23]`. All mutating/worker endpoints require `Authorization: Bearer <token>` when `clusterToken != ""` and use strict decoding (`Content-Type: application/json` if non-empty, `DisallowUnknownFields`, single JSON value check).

| Method & Path | Auth | Body Limit | Success | Errors | Notes |
|---------------|------|------------|---------|--------|-------|
| `POST /api/cluster/workers/register` | Bearer (if set) | `64 KiB` | `200 OK` | `400`, `401`, `413`, `415` | Validates `worker_id` (`^[a-zA-Z0-9._-]{1,128}$`), `concurrency` (`1..64`). Returns `worker_id`, `lease_ttl_ms`, `heartbeat_interval_ms`, `session_id`. |
| `POST /api/cluster/workers/{id}/heartbeat` | Bearer (if set) | `64 KiB` | `200 OK` | `400`, `401`, `404`, `413`, `415` | Refreshes `lastHeartbeat`, updates `draining`, renews **only non-expired** active leases held by `{id}` (`!now.After(lease.ExpiresAt)`). Returns `renewed_leases`, `lease_ttl_ms`, `heartbeat_interval_ms`. Worker auto-re-registers on `404`. |
| `POST /api/cluster/tasks/claim` | Bearer (if set) | `64 KiB` | `200 OK` | `400`, `401`, `404`, `413`, `415` | Validates `worker_id` (registered & `!draining`), `max_tasks` (`1..20`). Runs `HostFrontier.PeekReady` + central `RobotsCache.Check` (skipping up to `max(maxTasks*4, 16)` robots-blocked URLs per call). Never blocks indefinitely; returns `{ "tasks": [], "poll_after_ms": 50..1000 }` when idle/paused/cooling. |
| `POST /api/cluster/tasks/{leaseId}/ack` | Bearer (if set) | `10 MiB` | `200 OK` | `400`, `401`, `404`, `409`, `413`, `415`, `500` | Fencing check on `leaseId` + `worker_id` + `session_id` + `!expired` (`409 Conflict` if stale/mismatched). Validates `len(body) <= 5 MiB`, `len(links) <= 10000`, per-link len `<= 4096`. `body` is base64 `[]byte`. Coordinator saves via `LocalPageStore.Save` using authoritative `lease.URL`, re-checks `SameDomainOnly`, `MaxDepth`, `MaxPages`, and SSRF before `TrySchedule`. |
| `POST /api/cluster/tasks/{leaseId}/nack` | Bearer (if set) | `64 KiB` | `200 OK` | `400`, `401`, `404`, `409`, `413`, `415` | Fencing check (`409 Conflict` if stale/mismatched). `reason`: `"worker_shutdown"` -> `MarkPending` + `frontier.Enqueue` (no retry penalty, no `reclaimed_leases` bump); `"retryable_error"` -> exact `controller.BackoffPolicy` parity (`Retry-After`, full jitter, host cooldown on `429`/`Retry-After`, `MarkRetrying` / `MarkFailed`). |
| `GET /api/cluster/status` | **None** (read-only, same as `/api/crawl/status`) | — | `200 OK` | — | Never returns token or worker IPs. Standalone returns `{ "mode": "standalone", "active_leases": 0, "reclaimed_leases": 0, "workers": [] }`. Coordinator returns full snapshot (`mode`, `session_id`, `lease_ttl_ms`, `heartbeat_interval_ms`, `active_leases`, `reclaimed_leases`, `total_workers`, `online_workers`, `stale_workers`, `workers`). |

**Why `10 MiB` body cap for `ACK`:**
- `fetcher.DefaultMaxBodySize = 5 * 1024 * 1024` (`5,242,880` bytes) `[VERIFIED: internal/fetcher/fetcher.go:27]`.
- Standard RFC 4648 base64 expands `5,242,880` bytes to `ceil(5,242,880 / 3) * 4 = 6,990,508` bytes (`~6.67 MiB`).
- `10 MiB` leaves `~3.33 MiB` headroom for JSON envelope fields and discovered links while capping worst-case per-request memory strictly.
- Existing `server.DefaultReadTimeout = 15 * time.Second` `[VERIFIED: internal/server/server.go:26]` and `DefaultWriteTimeout = 30 * time.Second` accommodate `10 MiB` over loopback/LAN cleanly while mitigating slowloris.

### Pattern 4: Lease, Heartbeat & Stale-Lease Reaper State Machine

```mermaid
stateDiagram-v2
    [*] --> Pending: TrySchedule
    Pending --> InProgress_Leased: Claim (RobotsCache allowed, crypto/rand lease_id)
    Pending --> Failed_RobotsBlocked: Claim (RobotsCache disallowed -> RobotsBlockedErrorPrefix)
    InProgress_Leased --> Completed: ACK (valid lease_id, body saved to LocalPageStore)
    InProgress_Leased --> Failed: ACK outcome=failed (4xx / non-HTML / SSRF / save err)
    InProgress_Leased --> Pending: NACK reason=worker_shutdown (no retry penalty)
    InProgress_Leased --> Retrying: NACK reason=retryable_error (retry_count < maxRetries)
    InProgress_Leased --> Failed: NACK reason=retryable_error (budget exhausted or Retry-After > 60s)
    InProgress_Leased --> Pending: Reaper expired (reclaim_count <= maxReclaims, reclaimed_leases++)
    InProgress_Leased --> Failed: Reaper expired (reclaim_count > maxReclaims, poisoned URL cap)
    Retrying --> InProgress_Leased: Claim when nextRetryAt <= now
    Completed --> [*]
    Failed --> [*]
    Failed_RobotsBlocked --> [*]
```

**Reaper & Worker Liveness Parameters:**
- `DefaultLeaseTTL = 30 * time.Second` (`D-03`)
- `DefaultHeartbeatInterval = 10 * time.Second` (`D-03`)
- `reaperInterval`: `clamp(leaseTTL / 4, 100*time.Millisecond, 5*time.Second)` -> ticks every `5s` in production (`30s` TTL) and every `500ms` in E2E tests (`2s` TTL).
- `DefaultMaxLeaseReclaims = 3`: independent of HTTP `-max-retries` so even if an operator sets `-max-retries 0`, a killed worker's in-flight URL still recovers once (up to 3 times), while a poisoned URL that crashes workers repeatedly transitions cleanly to `StatusFailed` (`"lease reclaim limit exceeded"`).
- **Worker liveness status:**
  - `online`: `now.Sub(lastHeartbeat) < leaseTTL && !draining`
  - `draining`: `draining == true`
  - `stale`: `now.Sub(lastHeartbeat) >= leaseTTL && now.Sub(lastHeartbeat) < 3*leaseTTL`
  - `offline`: `now.Sub(lastHeartbeat) >= 3*leaseTTL` (evicted after `10*leaseTTL` or when `len(workers) > 1024`, oldest `offline` first).
- **Fencing:** `lease_id` is `hex(crypto/rand(16 bytes))` (32 lowercase hex chars). Late `ACK`/`NACK` after expiry, reclaim, or session change returns **`409 Conflict`** and never mutates the reassigned URL's state.
- **Pause/Resume parity:** On `Pause`, `Claim` returns `{ "tasks": [], "poll_after_ms": 500 }`, `pausedAt = time.Now()`. On `Resume`, `frontier.ShiftBackoffs(delta, now)` and `urlStore.ShiftRetryingNextRetryAt(delta)` freeze remaining backoffs exactly like `Controller.Run` `[VERIFIED: internal/controller/controller.go:373-382]`. The reaper still reclaims leases of dead workers during pause (putting them back into `frontier`, which will not dispatch until resumed).

### Pattern 5: Stateless Worker Reuse & Graceful Shutdown

- Worker reuses `fetcher.New(fetcher.Config{...})` and `parser.ExtractLinks(bytes.NewReader(fetchRes.Body), task.URL, parser.ParseOptions{SameDomainOnly: task.SameDomainOnly})` `[VERIFIED: internal/parser/links.go:20]`.
- **Per-session `SameDomainOnly` redirect safety:** Because `fetcher.Config` binds `SameDomainOnly` and `SeedHost` to `CheckRedirect` `[VERIFIED: internal/fetcher/fetcher.go:57-64]`, the worker caches one `*fetcher.Fetcher` keyed by `(task.SeedHost, task.SameDomainOnly, task.RequestTimeoutMs)` under a mutex so cross-domain redirects are blocked identically to single-node mode while reusing connection pooling across tasks of the same crawl session.
- **Operator SSRF policy (`D-07`):** Worker constructs `fetcher.Fetcher` strictly with its own CLI `-allow-local` flag. Task payloads do NOT contain an `allow_local` field.
- **Graceful shutdown (`SIGINT`/`SIGTERM`):**
  1. Cancel `runCtx` -> claim loops stop issuing `/tasks/claim`.
  2. Send final heartbeat with `draining: true` using a fresh `context.WithTimeout(context.Background(), 5*time.Second)`.
  3. Wait for active fetch goroutines to finish or abort on `runCtx.Done()`; for every un-ACK'd active lease, send `POST /api/cluster/tasks/{leaseId}/nack` with `reason: "worker_shutdown"` (using the bounded shutdown context) so the Coordinator immediately returns them to `pending`.
  4. Ignore `409 Conflict` on shutdown `NACK` (lease may have already expired).
  5. Stop heartbeat ticker and return cleanly.
- **HTTP client settings:** Disable `http.Client.Timeout == 0`; set explicit per-request timeouts (`10s` for control/claim/nack, `30s` for `10 MiB` ACK uploads), drain/close `resp.Body` on every call, cap response read with `io.LimitReader(resp.Body, 1<<20)`.
- **Auto-generated `worker_id`:** `<sanitized-hostname>-<8-hex-chars>` using `os.Hostname()` + `crypto/rand` (4 bytes), falling back to `worker-<8-hex-chars>`.

### Pattern 6: `-cluster-token` Auth & Fail-Closed Non-Loopback Check

- Flag `-cluster-token` takes precedence over `CRAWLSYNC_CLUSTER_TOKEN` env var when explicitly passed (`explicitFlags["cluster-token"]`), otherwise reads `os.Getenv("CRAWLSYNC_CLUSTER_TOKEN")`.
- Never log or print the token value; only log `"enabled (bearer token)"` or `"disabled (loopback only)"`.
- `IsLoopbackHost(host string) bool`:
  ```go
  h := strings.ToLower(strings.TrimSpace(host))
  h = strings.Trim(h, "[]")
  if h == "" {
      return false // empty host binds all interfaces in net.Listen
  }
  if h == "localhost" {
      return true
  }
  if ip := net.ParseIP(h); ip != nil {
      return ip.IsLoopback() // covers 127.0.0.0/8, ::1, ::ffff:127.0.0.1
  }
  return false
  ```
- Fail closed in **both** `cmd/crawlsync/main.go` and `cluster.ValidateCoordinatorBind(host, token)` (called in `server.NewServer` when `Coordinator != nil`) so non-loopback coordinator binds without a token return an error immediately before `net.Listen`.
- Constant-time bearer check: hash both `provided` and `expected` with `sha256.Sum256` before `subtle.ConstantTimeCompare(a[:], b[:]) == 1` so neither contents nor length leak via timing. Return `401 Unauthorized` with `WWW-Authenticate: Bearer realm="crawlsync-cluster"` and standard `APIErrorResponse`.

### Pattern 7: Minimal Cluster UI Panel (Matching Existing Matte Graphite Design Tokens)

Verified actual asset locations:
- `web/index.html` (links `css/styles.css`, `js/api.js`, `js/components.js`, `js/dashboard.js`, `js/app.js`) `[VERIFIED: web/index.html:16,595-598]`
- `web/css/styles.css` (matte graphite tokens: `--bg-canvas: #141415`, `--bg-sidebar: #0f0f10`, `--bg-surface: #19191b`, `--bg-surface-elevated: #232325`, `--color-accent: #e5a02c`, `--color-success: #4cc38a`, `--color-warning: #e5a02c`, `--color-danger: #e5484d`, `--color-info: #6e9df5`, `--font-mono: 'JetBrains Mono', ...`) `[VERIFIED: web/css/styles.css:6-56]`
- `web/js/api.js`, `web/js/components.js`, `web/js/dashboard.js`, `web/js/app.js`

Minimal additions:
1. **`web/index.html`**:
   - Add subtle mode pill `#header-mode-badge` (`<span class="state-badge badge-idle"><span class="badge-dot"></span><span class="badge-text">Standalone</span></span>`) inside `.header-title-group` `[VERIFIED: web/index.html:116-124]`.
   - Add sidebar nav item `#nav-cluster` (initially `hidden`) linking to `#section-cluster`.
   - Add `<section id="section-cluster" class="dashboard-panel" hidden aria-label="Cluster Nodes">` using existing `.panel-header`, `.panel-title`, `.secondary-metrics-bar` (showing `Online`, `Stale`, `In-flight leases`, `Reclaimed leases`), `.table-responsive`, and `.data-table` (columns: `Worker ID`, `Status`, `Concurrency`, `Heartbeat age`, `Active leases`, `Completed`, `Failed`).
2. **`web/js/api.js`**:
   - Add `getClusterStatus()` calling `GET /api/cluster/status`; gracefully return `{ mode: 'standalone', workers: [] }` on `404` so older binaries remain compatible.
3. **`web/js/components.js`**:
   - Add `renderModeBadge(mode)` and `renderClusterWorkerRow(w)` escaping `w.worker_id` with existing `Components.escapeHTML(...)` `[VERIFIED: web/js/components.js:12-20]`.
   - Add worker status pill mapping (`online` -> `badge-running`, `draining` -> `badge-paused`, `stale` -> `badge-url-failed` / warning, `offline` -> `badge-stopped`).
4. **`web/js/dashboard.js`**:
   - Poll `this.api.getClusterStatus()` inside `refreshAll()` (alongside `getStatus()` — works even when session is `IDLE` so operators see connected worker nodes before starting a crawl!).
   - Keep `#section-cluster` and `#nav-cluster` hidden when `mode !== 'coordinator'` (zero clutter or fake rows in `standalone` mode per `D-09`).
5. **`web/css/styles.css`**:
   - Reuse existing `.dashboard-panel`, `.secondary-metrics-bar`, `.data-table`, `.state-badge`, and `.meta-value` monospace tokens; add at most a tiny `.cluster-metrics-strip` margin rule and `[hidden] { display: none !important; }` safety rule.

### Anti-Patterns to Avoid
- **Holding `coord.mu` during `robotsCache.Check`, `pageStore.Save`, or `sessionStore.Save`:** stalls all worker heartbeats and causes false lease expiries across the cluster.
- **Letting workers fetch `/robots.txt`:** multiplies `/robots.txt` requests by N workers and diverges from Coordinator `Crawl-delay` state (`D-05`).
- **Trusting worker-supplied `url`, `saved_path`, `allow_local`, or unfiltered `links` on `ACK`:** always use authoritative `lease.URL` and Coordinator `LocalPageStore` / `SameDomainOnly` / `MaxDepth` / `MaxPages` / SSRF rules (`D-07`).
- **Gating `GET /api/cluster/status` behind the worker bearer token:** breaks browser dashboard polling (`D-09`).
- **Using `worker_id` without strict validation or forgetting `escapeHTML`:** enables log/path injection or dashboard XSS.

## Don't Hand-Roll

| Problem | Don't Build | Use Instead | Why |
|---------|-------------|-------------|-----|
| Per-domain rate limiting & cooldowns | Custom sleep maps / per-worker limiters | `controller.HostFrontier` `[VERIFIED: internal/controller/frontier.go:180]` | Already handles token buckets, `Crawl-delay`, retry min-heap, `ShiftBackoffs`, and idle host eviction. |
| `robots.txt` parsing & coalescing | Worker-side `/robots.txt` fetching | `fetcher.RobotsCache` `[VERIFIED: internal/fetcher/robots.go:70]` | Already implements RFC 9309, `singleflight`, 1,024-host LRU, 500 KiB cap, SSRF transport, and `24h`/`5m` TTL. |
| HTML page persistence & path safety | Custom `os.WriteFile` in `cluster` | `controller.LocalPageStore` `[VERIFIED: internal/controller/pagestore.go:25]` | Already provides 1-level `[0-9a-f]{2}` sharding, symlink/traversal checks, and `fsync` atomic replace. |
| Exponential backoff & `Retry-After` cap | Duplicate retry math in `cluster` | `controller.DefaultBackoffPolicy()` `[VERIFIED: internal/controller/backoff.go:32]` | Ensures exact `1s..60s` full-jitter and `ExceedsMax` parity with `Controller`. |
| Checkpointing & recovery | Separate cluster checkpoint format | `state.CheckpointManager` + `state.LoadWithFallback` `[VERIFIED: internal/state/checkpoint.go:58]`, `[VERIFIED: internal/state/recovery.go:34]` | Keeps `SchemaVersion = 1` checkpoints 100% portable between `standalone` and `coordinator`. |
| Constant-time token comparison | `header == expected` string compare | `sha256.Sum256` + `subtle.ConstantTimeCompare` | Prevents timing side-channel leaks including token length. |
| Fencing tokens | Sequential integer lease IDs (`1, 2, 3...`) | 128-bit `crypto/rand` hex `lease_id` | Prevents predictable/spoofable `ACK`/`NACK` guessing. |

**Key insight:** Almost every hard distributed-crawling invariant (politeness, dedup, `robots.txt`, sharded atomic disk writes, jittered retries, checkpoint recovery) already exists in CrawlSync's Phase 1–4 packages. `internal/cluster/` only needs to add lease orchestration, fencing, liveness/reaping, and HTTP/JSON transport.

## Common Pitfalls

### Pitfall 1: Premature `COMPLETED` While `robotsCache.Check` or `pageStore.Save` Runs Outside `coord.mu`
**What goes wrong:** Coordinator removes the last lease from `coord.leases`, releases `coord.mu` to write HTML to disk, and the run loop observes `frontier.Len() == 0 && len(leases) == 0` -> marks session `COMPLETED` and drops the last page's discovered links.
**Why it happens:** Splitting atomic claim/ack transitions across lock release boundaries creates a transient zero-count window.
**How to avoid:** Track `inFlightOps int` under `coord.mu`, incremented before releasing the lock for `robotsCache.Check` or `pageStore.Save` and decremented after recording the outcome & discovered links.

### Pitfall 2: Heartbeat Resurrecting an Already-Expired Lease
**What goes wrong:** A worker pauses/GC-stalls past `leaseTTL`. Before the reaper tick runs, its delayed heartbeat arrives and extends `lease.ExpiresAt`, hiding the missed SLA or colliding with a late `ACK`.
**How to avoid:** In `Heartbeat`, only renew leases where `!now.After(lease.ExpiresAt)`. If already expired, leave it for the reaper to reclaim.

### Pitfall 3: `ACK` Rejected by Existing `1 MB` JSON Body Limit
**What goes wrong:** Valid 1–5 MiB HTML pages fail `POST /api/cluster/tasks/{leaseId}/ack` with `413 Payload Too Large` because `decodeJSONBody` uses `maxRequestBodyBytes = 1024 * 1024` `[VERIFIED: internal/server/handlers.go:171]`.
**How to avoid:** Use `decodeJSONBodyWithLimit(w, r, &req, maxAckBodyBytes)` (`10 MiB`) exclusively for `/ack`, keeping `64 KiB` for other cluster endpoints and `1 MiB` for `/api/crawl/*`.

### Pitfall 4: `robots.txt`-Disallowed Loop Inside `Claim`
**What goes wrong:** If 500 queued URLs are blocked by `robots.txt`, a naive loop inside `Claim` holds an HTTP request open checking all 500 synchronously until the worker client times out.
**How to avoid:** Cap robots-blocked skips per `Claim` call (e.g., `maxRobotsSkips = max(maxTasks*4, 16)`) and return immediately with `tasks: []` and `poll_after_ms: 50` so the worker polls cleanly while progress stays bounded.

### Pitfall 5: Double-Penalizing Graceful Shutdown Releases or Infinite Crash Loops
**What goes wrong:** Either killing a worker consumes `max_retries` (failing healthy URLs when `-max-retries 0`), OR a poisoned URL crashes workers forever.
**How to avoid:** Separate `reason: "worker_shutdown"` (`MarkPending`, no counter bump) from reaper expiry (`MarkPending` + `reclaimCount[url]++` + `reclaimedLeases++`, failing cleanly once `reclaimCount[url] > maxLeaseReclaims`).

### Pitfall 6: `HostFrontier` Burst Clamping in E2E Pacing Tests
**What goes wrong:** `HostFrontier` sets `burst = min(workerCount, 3)` `[VERIFIED: internal/controller/frontier.go:203-209]`. A pacing test with only 3 URLs completes instantaneously even with `domain_delay_ms=300`!
**How to avoid:** Verify pacing with `>= 5` (prefer `6–8`) URLs across 2 worker processes (e.g., `5` URLs at `300ms` delay & burst `3` takes `>= 0.50s`; `8` URLs takes `>= 1.40s`) `[VERIFIED: scripts/run_e2e_mock.py:397-424]`.

### Pitfall 7: Typed-Nil / Unregistered `Server` Bind Validation
**What goes wrong:** Calling `crawlsync -mode coordinator -host 0.0.0.0` starts listening without a token if validation only exists in `main.go` (bypassed by tests or alternate entrypoints).
**How to avoid:** Enforce `cluster.ValidateCoordinatorBind(host, token)` in **both** `cmd/crawlsync/main.go` and `server.NewServer` when `Coordinator != nil`.

### Pitfall 8: `POST /api/cluster/*` Hitting Static Fallback `405` Map
**What goes wrong:** `createStaticHandler` uses `postOnlyAPIRoutes` `[VERIFIED: internal/server/handlers.go:56-62]` to return `405 Method Not Allowed` for `GET` on `POST`-only endpoints. Unknown `/api/*` paths already return JSON `404` `[VERIFIED: internal/server/handlers.go:108-112]`.
**How to avoid:** Add the fixed `POST`-only cluster routes (`/api/cluster/workers/register`, `/api/cluster/tasks/claim`) to `postOnlyAPIRoutes`, and ensure Go 1.22+ ServeMux pattern matching registers `POST /api/cluster/workers/{id}/heartbeat`, `POST /api/cluster/tasks/{leaseId}/ack`, `POST /api/cluster/tasks/{leaseId}/nack`, and `GET /api/cluster/status` only when coordinator mode is active (returning `404` or `mode: "standalone"` for `/status` in standalone mode).

### Pitfall 9: Worker `CheckRedirect` Missing Per-Session `SameDomainOnly`
**What goes wrong:** Worker checks `SameDomainOnly` only in `parser.ExtractLinks`, allowing a `302` redirect to escape the seed domain.
**How to avoid:** Pass `seed_host` and `same_domain_only` in the claimed task DTO and construct/cache `fetcher.Fetcher` keyed by `(seedHost, sameDomainOnly, timeoutMs)` while keeping `AllowLocal` strictly from the worker's own CLI flag.

## Code Examples

### Verified Existing `urlmanager.Manager.MarkPending` Addition Pattern
```go
// Mirrors MarkInProgress in internal/urlmanager/manager.go:153-167 [VERIFIED]
func (m *Manager) MarkPending(normURL string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	item, exists := m.urls[normURL]
	if !exists {
		return fmt.Errorf("url not found: %s", normURL)
	}
	applyStatusDelta(&m.stats, item.Status, item.ErrorMessage, -1)
	item.Status = StatusPending
	item.NextRetryAt = nil
	item.UpdatedAt = time.Now()
	applyStatusDelta(&m.stats, item.Status, item.ErrorMessage, 1)
	return nil
}
```

### Length-Invariant Constant-Time Bearer Auth & Loopback Check
```go
// internal/cluster/auth.go (new — stdlib only)
func IsLoopbackHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "" {
		return false
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func ConstantTimeBearerMatch(authHeader, expectedToken string) bool {
	const prefix = "Bearer "
	if len(authHeader) <= len(prefix) || !strings.EqualFold(authHeader[:len(prefix)], prefix) {
		return false
	}
	provided := authHeader[len(prefix):]
	if provided == "" {
		return false
	}
	a := sha256.Sum256([]byte(provided))
	b := sha256.Sum256([]byte(expectedToken))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}
```

### Coordinator `ACK` DTO (Base64 Raw HTML Bytes)
```go
// internal/cluster/protocol.go (new)
type TaskAckRequest struct {
	WorkerID     string   `json:"worker_id"`
	Outcome      string   `json:"outcome"` // "completed" | "failed"
	StatusCode   int      `json:"status_code"`
	DurationMs   int64    `json:"duration_ms"`
	ContentType  string   `json:"content_type,omitempty"`
	Body         []byte   `json:"body,omitempty"` // RFC 4648 base64 via encoding/json; <= 5 MiB decoded
	Links        []string `json:"links,omitempty"`
	CrawlDelayMs int64    `json:"crawl_delay_ms,omitempty"`
	Error        string   `json:"error,omitempty"`
	RetryAfterMs int64    `json:"retry_after_ms,omitempty"`
	HasRetryAfter bool    `json:"has_retry_after,omitempty"`
}
```

### Verified In-Repo `RobotsCache` & `LocalPageStore` Reuse
```go
// Coordinator creates RobotsCache reusing fetcher's transport [VERIFIED: internal/controller/controller.go:216-223]
robotsCache := fetcher.NewRobotsCache(fetcher.RobotsConfig{
	Timeout:    cfg.RequestTimeout,
	AllowLocal: cfg.AllowLocal,
	Transport:  f.Transport(),
})
// Coordinator persists accepted ACK bodies via LocalPageStore [VERIFIED: internal/controller/pagestore.go:53]
savedPath, err := pageStore.Save(lease.URL, req.Body)
```

## State of the Art

| Old Approach | Current Approach | When Changed | Impact |
|--------------|------------------|--------------|--------|
| Single-process `WorkerPool` + `jobsChan` | Single-authority HTTP/JSON Coordinator + pull-leased stateless Workers (`D-01`–`D-03`) | Phase 5 (`DIST-01`) | Horizontal process scaling with zero broker ops burden; `standalone` stays default and unchanged. |
| Worker-side `robots.txt` check | Central Coordinator pre-lease `RobotsCache.Check` (`D-05`) | Phase 5 (`DIST-01`) | Guarantees 1 `/robots.txt` fetch per host across N worker processes. |
| Naive JSON body cap (`1 MiB`) | Endpoint-scoped `http.MaxBytesReader` (`10 MiB` ACK / `64 KiB` control) | Phase 5 (`D-07`) | Safely carries 5 MiB raw HTML base64 payloads without opening DoS surface on control routes. |

**Deprecated/outdated:** None within CrawlSync; `standalone` mode remains fully supported.

## Assumptions Log

| # | Claim | Section | Risk if Wrong |
|---|-------|---------|---------------|
| A1 | `internal/server/server_test.go` does not reference `svc.activeController` with concrete `*controller.Controller`-only methods (only read `service.go` and `04-VERIFICATION.md` line note for `svc.activeManager`). | Pattern 1 | Minor compile adjustment in `server_test.go` if it calls a non-interface method on `svc.activeController`. Planner should verify with `go test`. |
| A2 | `internal/cluster/worker.go` sets HTTP client timeout `10s` for control/claim/nack and `30s` for `ACK` uploads; `server.DefaultReadTimeout` (`15s`) suffices for `10 MiB` JSON uploads over loopback/LAN. | Pattern 3 & 5 | On very slow WAN links, `10 MiB` ACK could exceed `15s` `ReadTimeout`. Coordinator operators can tune `ReadTimeout` if deployed cross-region. |
| A3 | `DefaultMaxLeaseReclaims = 3`, `maxAckLinks = 10_000`, `maxLinkLength = 4096`, `maxTrackedWorkers = 1024`, `workerStaleAfter = leaseTTL`, `workerOfflineAfter = 3 * leaseTTL`, `workerEvictAfter = 10 * leaseTTL` are sensible defaults within `D-04`'s discretion area. | Pattern 3 & 4 | Defaults are easily configurable constants in `internal/cluster/protocol.go`. |
| A4 | Adding `check_distributed_cluster` to `scripts/run_e2e_mock.py` (with an in-process Python tracking mock HTTP server or stdout log parsing) avoids modifying `testsite/server.py` and stays under the existing CI timeout. | Validation Architecture | If preferred standalone, a separate `scripts/run_e2e_distributed.py` can be called from `scripts/ci.ps1` without changing `run_e2e_mock.py`. |

## Open Questions

1. **Coordinator shutdown checkpoint vs active leases:**
   - What we know: In `standalone` mode, interrupted `in_progress` URLs remain `in_progress` in the `"shutdown"` checkpoint and `urlmanager.Manager.Restore` demotes them to `pending` on `-resume` `[VERIFIED: internal/urlmanager/manager.go:451-456]`.
   - What's unclear: Should Coordinator `Stop()` leave leased URLs `in_progress` for checkpoint recovery (exact parity with `Controller.Stop`), or demote them to `pending` on stop?
   - Recommendation: Leave in-flight leased URLs `in_progress` (matching `Controller.Stop` and `Restore` contract cleanly) and invalidate the session generation so any late `ACK`/`NACK` returns `409 Conflict`.
2. **Existing `server.go` non-loopback notice vs fail-closed check:**
   - What we know: `server.NewServer` currently only **logs a warning** on non-loopback binds (`127.0.0.1`, `localhost`, `::1`) `[VERIFIED: internal/server/server.go:128-132]`.
   - Recommendation: Keep warning-only behavior for `standalone` mode (backward compatibility per `D-08`), and **fail closed** (return error) in `coordinator` mode when `!cluster.IsLoopbackHost(host) && clusterToken == ""` (`D-06`).

## Environment Availability

> Note: `run_command` exits `-1073741502` (`STATUS_DLL_INIT_FAILED`) in this subagent shell environment, so live probes could not be executed here. Toolchain status is cited from the Phase 4 runtime verification recorded earlier on the same date.

| Dependency | Required By | Available | Version | Fallback |
|------------|------------|-----------|---------|----------|
| Go toolchain (`go vet`, `go test -race`, `go build`) | Build & verification | ✓ (per Phase 4 verification) `[VERIFIED: .planning/phases/04-distributed-interfaces-storage-decoupling/04-VERIFICATION.md:19-24]` | `go 1.27.3` target `[VERIFIED: go.mod:3]` | User runs verification commands in PowerShell. |
| Python 3 | `scripts/run_e2e_mock.py` E2E suite | ✓ (per Phase 4 verification) `[VERIFIED: .planning/phases/04-distributed-interfaces-storage-decoupling/04-VERIFICATION.md:24]` | Python 3.x | — |
| PowerShell | `scripts/ci.ps1` | ✓ (per Phase 4 verification) `[VERIFIED: .planning/phases/04-distributed-interfaces-storage-decoupling/04-VERIFICATION.md:24]` | Windows PowerShell 5.1 | — |
| External brokers (Redis/NATS/Docker) | Not required (`D-01`) | N/A | — | — |

**Missing dependencies with no fallback:** None.

## Validation Architecture

### Test Framework
| Property | Value |
|----------|-------|
| Framework | Go `testing` + `-race` detector; Python 3 stdlib E2E (`scripts/run_e2e_mock.py`) |
| Config file | `go.mod` + `scripts/ci.ps1` `[VERIFIED: scripts/ci.ps1:1-22]` |
| Quick run command | `go test -count=1 -race ./internal/cluster ./internal/server ./internal/urlmanager ./internal/controller` |
| Full suite command | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` |

### Phase Requirements → Test Map
| Req ID | Behavior | Test Type | Automated Command | File Exists? |
|--------|----------|-----------|-------------------|-------------|
| `DIST-01` | `IsLoopbackHost`, constant-time bearer auth, fail-closed non-loopback bind | unit | `go test -count=1 -race -run TestAuth ./internal/cluster` | ❌ Wave 0 (`internal/cluster/auth_test.go`) |
| `DIST-01` | `urlmanager.Manager.MarkPending` preserves `RetryCount` & `O(1)` stats parity | unit | `go test -count=1 -race -run TestURLManager_MarkPending ./internal/urlmanager` | ❌ Wave 0 (extend `internal/urlmanager/manager_test.go`) |
| `DIST-01` | Lease issue/renew/fencing (`409` on expired/wrong worker/wrong session), reaper reclaim + bounded `maxLeaseReclaims`, graceful `NACK` release vs retryable backoff/cooldown, `inFlightOps` last-page completion safety, central `RobotsCache` singleflight & `Crawl-delay`, Coordinator-side `SameDomainOnly`/`MaxDepth`/`MaxPages` re-filtering | unit + `-race` | `go test -count=1 -race ./internal/cluster` | ❌ Wave 0 (`internal/cluster/coordinator_test.go`) |
| `DIST-01` | Worker HTTP client: register, heartbeat renewal, claim empty poll, fetch+parse (`SameDomainOnly` redirect safety), `ACK` base64 HTML round-trip, `409` handling, `404` heartbeat re-register, `SIGINT`/ctx cancel graceful `NACK` release | integration (`httptest`) | `go test -count=1 -race -run TestWorker ./internal/cluster` | ❌ Wave 0 (`internal/cluster/worker_test.go`) |
| `DIST-01` | HTTP `/api/cluster/*` handlers: strict JSON (`DisallowUnknownFields`), `10 MiB` ACK vs `64 KiB` control caps, `401` bearer auth, `409` fencing, `GET /api/cluster/status` unauthenticated read-only in both `standalone` and `coordinator` modes, `CrawlerService` `crawlRunner` lifecycle (`start/pause/resume/stop/checkpoint`) | integration (`httptest`) | `go test -count=1 -race -run TestCluster ./internal/server` | ❌ Wave 0 (`internal/server/cluster_handlers_test.go`) |
| `DIST-01` | Multi-process E2E: 1 Coordinator (`-mode coordinator -allow-local`) + 2 Workers (`-mode worker -allow-local`) crawling mock site -> zero duplicate URL fetches, single `/robots.txt` fetch, exact per-domain pacing across 2 workers, kill 1 worker mid-crawl -> `reclaimed_leases >= 1` and surviving worker completes crawl | E2E (multi-process) | `python scripts/run_e2e_mock.py --strict-http-errors` | ❌ Wave 0 (extend `scripts/run_e2e_mock.py`) |
| `DIST-01` | Standalone backward compatibility (`-mode standalone` default, existing CLI/server/E2E) | E2E regression | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` | ✅ (`scripts/ci.ps1`) |

### Sampling Rate
- **Per task commit:** `go vet ./...` and targeted `go test -count=1 -race ./internal/<pkg>`
- **Per wave merge:** `go test -count=1 -race ./...`
- **Phase gate:** Full `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` green (including multi-process distributed E2E)

### Wave 0 Gaps
- [ ] `internal/cluster/auth_test.go` — auth, timing-safe match, loopback check, fail-closed non-loopback bind
- [ ] `internal/cluster/coordinator_test.go` — leases, reaper, fencing, bounded reclaim, central `RobotsCache`, `inFlightOps`, `-race`
- [ ] `internal/cluster/worker_test.go` — worker HTTP lifecycle, `409`/`404` handling, graceful `NACK` release
- [ ] `internal/server/cluster_handlers_test.go` — HTTP DTO strictness, `10 MiB`/`64 KiB` body limits, bearer auth, `standalone` vs `coordinator` status
- [ ] `internal/urlmanager/manager_test.go` — `MarkPending` parity test
- [ ] `scripts/run_e2e_mock.py` — multi-process distributed E2E check (`1 coordinator + 2 workers`, zero dupes, 1x `/robots.txt`, pacing, kill-1-worker reclaim)
- [ ] Framework install: none (Go stdlib + existing Python 3)

## Security Domain

### Applicable ASVS Categories

| ASVS Category | Applies | Standard Control |
|---------------|---------|-----------------|
| V2 Authentication | Yes | Optional `-cluster-token` / `CRAWLSYNC_CLUSTER_TOKEN` bearer auth on worker endpoints; fail-closed on non-loopback coordinator bind (`D-06`). |
| V3 Session Management | Yes | 128-bit `crypto/rand` hex `lease_id` fencing tokens scoped to `(session_id, worker_id, expires_at)` (`D-04`). |
| V4 Access Control | Yes | Worker-ID ownership check on `ACK`/`NACK`/`heartbeat`; read-only `GET /api/cluster/status` exposes no secrets or internal IPs; workers cannot bypass Coordinator `RobotsCache`/`SameDomainOnly`/`MaxDepth` (`D-05`, `D-07`). |
| V5 Input Validation | Yes | `http.MaxBytesReader` (`10 MiB` ACK / `64 KiB` control), `DisallowUnknownFields`, single-JSON-object check, `worker_id` regex `^[a-zA-Z0-9._-]{1,128}$`, `len(body) <= 5 MiB`, `len(links) <= 10000`, `EscapeHTML` in dashboard (`D-07`, `D-09`). |
| V6 Cryptography | Yes | `crypto/rand` for `lease_id`/`worker_id`; `crypto/sha256` + `crypto/subtle.ConstantTimeCompare` for bearer token comparison (`D-06`). |

### Known Threat Patterns for Distributed HTTP/JSON Coordinator

| ID | Pattern | STRIDE | Standard Mitigation |
|----|---------|--------|---------------------|
| `T-05-01` | Unauthenticated worker registration / task hijacking on exposed network | Spoofing / Tampering | Fail-closed startup in `coordinator` mode when `!IsLoopbackHost(host) && token == ""` (`cmd/crawlsync/main.go` + `server.NewServer`). |
| `T-05-02` | Timing side-channel on bearer token comparison (including length leak) | Information Disclosure | Hash both header token and expected token with `sha256.Sum256`, compare digests via `subtle.ConstantTimeCompare`. Never log token. |
| `T-05-03` | Forged or late `ACK`/`NACK` overwriting a reassigned lease | Tampering / Repudiation | Unique 128-bit `crypto/rand` `lease_id` + `worker_id` + `session_id` + expiry check; return `409 Conflict` after expiry/reclaim. |
| `T-05-04` | Oversized `ACK` JSON / link-flood DoS exhausting Coordinator RAM/CPU | Denial of Service | `http.MaxBytesReader` (`10 MiB` for `/ack`, `64 KiB` for control), `len(body) <= 5 MiB`, `len(links) <= 10000`, per-link len `<= 4096`, `DefaultReadTimeout = 15s`. |
| `T-05-05` | Poisoned URL crashing workers in an infinite reclaim loop | Denial of Service | Per-URL `reclaimCount` capped at `DefaultMaxLeaseReclaims` (`3`), transitioning offending URL to `StatusFailed` cleanly. |
| `T-05-06` | Worker SSRF / `SameDomainOnly` / `MaxDepth` bypass via `ACK` links or redirects | Elevation of Privilege / Spoofing | Worker enforces its own `-allow-local` (never from task payload) and per-session `CheckRedirect`; Coordinator re-validates `SameDomainOnly`, `MaxDepth`, `MaxPages`, and SSRF before `TrySchedule`. |
| `T-05-07` | Path traversal / arbitrary file write via `ACK` payload | Tampering | No `saved_path`/`storage_dir` fields in `TaskAckRequest` (`DisallowUnknownFields` rejects them with `400`); Coordinator saves strictly via `LocalPageStore.Save(lease.URL, req.Body)` using authoritative `lease.URL`. |
| `T-05-08` | Lock-order deadlock or heartbeat starvation under slow disk/network I/O | Denial of Service | Strict acyclic lock order (`server.mu` -> `coord.mu` -> `urlStore.mu`), never holding `coord.mu` during `robotsCache.Check`, `pageStore.Save`, or `sessionStore.Save`; `inFlightOps` prevents premature completion. |
| `T-05-09` | XSS or log injection via malicious `worker_id` or `error` strings | Tampering | Strict regex `^[a-zA-Z0-9._-]{1,128}$` on `worker_id`; `Components.escapeHTML(...)` on all dashboard-rendered strings. |

## Sources

### Primary (HIGH confidence — Read This Session)
- `.planning/phases/05-distributed-crawling-architecture/05-CONTEXT.md` — Locked decisions `D-01`–`D-09`
- `.planning/REQUIREMENTS.md`, `.planning/ROADMAP.md`, `.planning/PROJECT.md` — `DIST-01` and constraints
- `.planning/phases/04-distributed-interfaces-storage-decoupling/04-VERIFICATION.md` — Phase 4 verified runtime baselines
- `go.mod` — Go `1.27.3` and exact 4 existing dependencies
- `internal/controller/{interfaces,pagestore,frontier,worker,controller,backoff}.go` — Phase 4 interfaces, `HostFrontier`, `LocalPageStore`, `WorkerPool`, `Controller`, `BackoffPolicy`
- `internal/fetcher/{fetcher,robots}.go` — SSRF transport, 5 MiB cap, `FetchResult`, `RobotsCache`
- `internal/parser/links.go` — `ExtractLinks`, `IsSameDomain`
- `internal/urlmanager/{manager,normalize}.go` — `Manager`, `applyStatusDelta`, `O(1)` stats/bySeq, `ValidateSavedPath`
- `internal/state/{checkpoint,recovery}.go` — `SchemaVersion = 1`, `WriteAtomic`, `LoadWithFallback`, `GenerateSessionID`
- `internal/server/{service,handlers,handlers_url,models,server,middleware}.go` — `CrawlerService`, `decodeJSONBody`, `ServerConfig`, `APIResponse`
- `cmd/crawlsync/main.go` — CLI flags and `runServerMode`
- `web/index.html`, `web/css/styles.css`, `web/js/{api,components,dashboard,app}.js` — Matte graphite dashboard tokens & polling loop
- `scripts/run_e2e_mock.py`, `scripts/ci.ps1`, `testsite/server.py` — E2E & CI suite

### Secondary (MEDIUM confidence)
- None needed — pure Go stdlib + existing verified repo code.

### Tertiary (LOW confidence)
- None.

## Metadata

**Confidence breakdown:**
- Standard stack: HIGH — zero new dependencies; all packages read from `go.mod`.
- Architecture: HIGH — every interface signature, lock discipline, and asset path verified verbatim against repo files.
- Pitfalls: HIGH — grounded directly in inspected code (`maxRequestBodyBytes`, `HostFrontier` burst clamp, missing `MarkPending`, `inFlightOps` window, `FetchResult.ContentType`, `web/css/` & `web/js/` paths).

**Research date:** 2026-12-29
**Valid until:** 2027-01-28 (30 days — stable Go stdlib + internal architecture)
