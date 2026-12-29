# Phase 5: Distributed Crawling Architecture - Context

**Gathered:** 2026-12-29
**Status:** Ready for planning

<domain>
## Phase Boundary

Deliver `DIST-01`: horizontally scalable distributed crawling across a **pure Go Coordinator and stateless Worker nodes over HTTP/JSON**, with zero external infrastructure dependencies (no Docker, Redis, NATS, or protobuf toolchain required).

1. **Single Coordinator Authority:** Coordinator owns `HostFrontier`, `URLStore`, `RobotsCache`, `SessionStore`, and sharded `PageStore`, guaranteeing exact per-domain request pacing across all worker nodes and zero duplicate `/robots.txt` fetches without requiring a shared filesystem.
2. **Pull-Based Task Leases, Heartbeats & Fault Recovery:** Stateless Worker nodes register, send periodic heartbeats, claim leased jobs, and report `ACK`/`NACK` results over HTTP/JSON. A stale-lease reaper reclaims expired/crashed workers' in-flight URLs safely back into the frontier.
3. **Safe-by-Default Cluster Control Auth:** Optional shared secret token (`-cluster-token` / `CRAWLSYNC_CLUSTER_TOKEN`) protecting `/api/cluster/*` worker endpoints; binding to a non-loopback host in coordinator mode fails closed unless a cluster token is configured.
4. **Single Binary CLI & Dashboard Observability:** Keep the single `crawlsync` binary with `-mode standalone|coordinator|worker` (default `standalone` — 100% backward-compatible with all existing CLI flags, `-serve`, and E2E scripts). Add a minimal **Cluster** observability section to the existing matte graphite dashboard displaying worker nodes, heartbeat age, active leases, and reclaimed leases.

Out of scope for Phase 5: External message brokers (Redis/NATS), gRPC/protobuf codegen, consistent-hashed multi-coordinator consensus (Raft/Paxos), global unpartitioned work-stealing queues, headless browser rendering, SaaS auth/billing (`SEC-01` general dashboard auth stays in `v2`), async checkpoint writer (`PERF-02` in `v2`), and Markdown + Images ZIP export (Phase 6).

</domain>

<decisions>
## Implementation Decisions

### Cluster Topology & Transport (`DIST-01`)
- **D-01:** Implement a **pure Go Coordinator + stateless Worker topology over HTTP/JSON** using the Go standard library (`net/http`, `encoding/json`) with zero external infrastructure or codegen dependencies. — **Reversibility:** `costly` — changing transport later (e.g., gRPC or NATS JetStream) requires implementing a new coordinator/worker transport adapter while reusing the Phase 4 core interfaces.
- **D-02:** Keep a **Single Coordinator authority** owning `HostFrontier` (per-domain pacing, token buckets, cooldowns), `URLStore` (atomic deduplication + `O(1)` stats/sequence index), `RobotsCache` (RFC 9309 + `singleflight` + `Crawl-delay`), `SessionStore` (atomic checkpoint/recovery), and sharded `PageStore` (`LocalPageStore`). Workers are stateless fetch+parse runners that send discovered links, HTTP metadata, and fetched HTML body (bounded by existing 5 MB cap) back to the Coordinator — zero duplicate `/robots.txt` fetches, exact per-domain pacing across N worker processes, and no shared filesystem required. — **Reversibility:** `costly` — moving to consistent-hashed multi-coordinator shards requires host ownership routing and distributed checkpoint coordination.

### Task Leases, Heartbeats & Fault Recovery
- **D-03:** Use **pull-based task leases** over HTTP/JSON with **30s default lease TTL** and **10s default heartbeat interval**:
  - `POST /api/cluster/workers/register` — register worker node (`worker_id`, `concurrency`) and receive lease/heartbeat config.
  - `POST /api/cluster/workers/{id}/heartbeat` — refresh worker liveness and renew all active leases held by that worker (and indicate shutdown/draining).
  - `POST /api/cluster/tasks/claim` — claim up to `N` ready jobs from the Coordinator's `HostFrontier` (respecting per-domain pacing and `robots.txt`; returns empty slice when none are ready, never blocking indefinitely).
  - `POST /api/cluster/tasks/{leaseId}/ack` — report completed fetch (`status_code`, `duration_ms`, `content_type`, `body`, `links`, `crawl_delay_ms`) or permanent failure/robots block, validating lease ownership.
  - `POST /api/cluster/tasks/{leaseId}/nack` — report transient/retryable error (`status_code`, `retry_after_ms`, `error`, `crawl_delay_ms`) or graceful worker release so Coordinator schedules backoff or immediate requeue.
- **D-04:** Run a **stale-lease reaper** on the Coordinator that marks silent workers stale/offline after missed heartbeats and reclaims expired in-flight leases back into `HostFrontier` / `URLStore` (with bounded lease-reclaim/retry limits so poisoned URLs cannot loop indefinitely, incrementing a `reclaimed_leases` observability counter). Ignore late `ACK`/`NACK` calls for expired or reassigned lease IDs (idempotent / `409 Conflict` with fencing token or unique `lease_id`).
- **D-05:** Enforce **robots.txt centrally on Coordinator before handing out a lease** (or return a robots-blocked outcome from the Coordinator's `RobotsCache`) so stateless workers never issue uncoordinated `/robots.txt` requests or stampede origin servers. Reuse Phase 2's `fetcher.RobotsCache` SSRF-safe transport and `Crawl-delay` propagation into `HostFrontier`.

### Cluster Security & Fail-Closed Defaults
- **D-06:** Support an optional shared secret cluster token via **`-cluster-token`** flag (or **`CRAWLSYNC_CLUSTER_TOKEN`** env var) checked with constant-time comparison (`crypto/subtle.ConstantTimeCompare`) via `Authorization: Bearer <token>` on worker protocol endpoints (`/api/cluster/workers/*`, `/api/cluster/tasks/*`). When binding `-mode coordinator` to a **non-loopback host** (anything other than `127.0.0.1`, `localhost`, `::1`), fail closed at startup unless a cluster token is configured.
- **D-07:** Enforce strict HTTP request body size limits, JSON strict decoding (`DisallowUnknownFields`), server timeouts, SSRF protections (`AllowLocal` operator-controlled — workers must honor explicit `-allow-local` policy), and path-safe page persistence (`LocalPageStore.Save`) on Coordinator `ACK` payloads (bounded by existing 5 MB HTML cap plus JSON envelope overhead). Never allow workers to specify target filesystem paths or bypass `RobotsCache`/`SameDomainOnly`.

### CLI Packaging & Dashboard Observability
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

</decisions>

<canonical_refs>
## Canonical References

**Downstream agents MUST read these before planning or implementing.**

### Project & Phase Planning
- `.planning/REQUIREMENTS.md` — `DIST-01` requirement definition
- `.planning/ROADMAP.md` — Phase 5 goal and 4 success criteria
- `.planning/PROJECT.md` — Overall constraints (Go minimal deps, manual commits, `-race` safety, Phase 6 context)
- `.planning/phases/04-distributed-interfaces-storage-decoupling/04-CONTEXT.md` — Phase 4 decoupled interface contracts
- `.planning/phases/04-distributed-interfaces-storage-decoupling/04-VERIFICATION.md` — Phase 4 verification state

### Core Engine, Interfaces & Dashboard
- `internal/controller/interfaces.go` — `Frontier`, `URLStore`, `SessionStore`, `Deps`
- `internal/controller/pagestore.go` — `PageStore`, `LocalPageStore` (sharded atomic persistence)
- `internal/controller/frontier.go` — `HostFrontier` (single-owner pacing, cooldowns, retry min-heap)
- `internal/controller/controller.go` — `Controller`, `Run` event loop, pause/resume, checkpointing
- `internal/controller/worker.go` — `WorkerPool`, `fetchAndParse`, `RobotsCache` integration
- `internal/fetcher/fetcher.go` — SSRF-safe HTTP fetcher, 5 MB body cap, `Retry-After` & status classification
- `internal/fetcher/robots.go` — RFC 9309 `RobotsCache`, `singleflight`, LRU, `Crawl-delay`
- `internal/parser/parser.go` — Streaming HTML link extraction
- `internal/server/service.go` — `CrawlerService`, `URLStore`, lock discipline (`s.mu` never held across blocking calls)
- `internal/server/handlers.go` — Existing HTTP DTOs, strict JSON decoding, body size limits, error mapping
- `internal/server/server.go` — HTTP server timeouts, bind host/port, graceful shutdown
- `cmd/crawlsync/main.go` — CLI flags, `standalone` / `-serve` startup, signal handling
- `web/index.html`, `web/app.js`, `web/styles.css` — Embedded matte graphite dashboard UI

</canonical_refs>

<code_context>
## Existing Code Insights

### Reusable Assets
- `controller.Frontier`, `controller.URLStore`, `controller.SessionStore`, `controller.PageStore` (`internal/controller/interfaces.go`, `pagestore.go`): Directly back Coordinator state management without duplicating URL dedup, sharding, or checkpoint logic.
- `controller.HostFrontier` (`internal/controller/frontier.go`): Already enforces single-owner token-bucket pacing, cooldowns, `Crawl-delay`, and retry min-heap — Coordinator can drive it directly behind its own mutex or single-owner event loop.
- `fetcher.Fetcher` & `parser.ExtractLinks`: Stateless workers reuse both directly, preserving identical SSRF protections, 5 MB cap, `Retry-After` parsing, and HTML link extraction.
- `fetcher.RobotsCache` (`internal/fetcher/robots.go`): Lives on Coordinator so concurrent worker claims coalesce `/robots.txt` per host via `singleflight`.
- `state.CheckpointManager` & `urlmanager.Manager`: Already provide `SchemaVersion = 1` atomic checkpoint/recovery and `O(1)` `GetStats()`/`GetBySequence()`.

### Established Patterns
- **Single-Owner Event Loop / Clear Lock Hierarchy:** `HostFrontier` has no internal mutex; Coordinator must either run it inside a single-owner goroutine or strictly guard all calls with a dedicated coordinator mutex (never held during HTTP I/O).
- **Strict HTTP Input Hygiene:** Existing handlers enforce `http.MaxBytesReader`, `DisallowUnknownFields`, and safe error mapping without leaking internal paths.
- **No Unnecessary Dependencies:** Keep `go.mod` free of external brokers/gRPC/codegen dependencies — stdlib `net/http`, `encoding/json`, `crypto/subtle`, `crypto/rand`.
- **Standalone Backward Compatibility:** Default `-mode standalone` leaves existing CLI flags, `-serve` API contract, and `scripts/ci.ps1` E2E checks completely unchanged.
- **Manual Git Commits & `-race` Gate:** All concurrency changes must pass `go vet ./...`, `go test -count=1 -race ./...`, and `scripts/ci.ps1 -StrictHttpErrors`. Do not commit or push without explicit user approval.

### Integration Points
- `internal/cluster/` (new package): Coordinator state/lease manager, HTTP/JSON protocol DTOs, auth helper, worker loop client.
- `internal/server/handlers.go` & `server.go`: Mount `/api/cluster/*` routes when running in coordinator mode (and return mode info on `GET /api/cluster/status`).
- `cmd/crawlsync/main.go`: Add `-mode`, `-coordinator`, `-worker-id`, `-cluster-token`, `-lease-ttl`, `-heartbeat-interval` flags with fail-closed non-loopback check.
- `web/index.html`, `web/app.js`, `web/styles.css`: Add minimal matte graphite Cluster panel consuming `GET /api/cluster/status`.

</code_context>

<specifics>
## Specific Ideas

- **Recommended live demo & CI test flow:** Start mock site -> start 1 Coordinator (`-mode coordinator -allow-local`) -> start 2 Workers (`-mode worker -coordinator http://127.0.0.1:8080 -allow-local`) -> verify zero duplicate URL downloads, exact per-domain pacing, single `/robots.txt` fetch per host, and kill 1 worker mid-crawl to demonstrate lease expiry & automatic reclaim/completion by the surviving worker.
- Keep `worker.go` / `fetcher.go` SSRF rules intact: workers never bypass `AllowLocal` or `SameDomainOnly`, and `ACK` payloads cannot dictate filesystem paths.

</specifics>

<deferred>
## Deferred Ideas

- External distributed brokers (Redis Streams/ZSET, NATS JetStream) for multi-coordinator high availability
- gRPC + protobuf worker transport
- Consistent-hashed multi-coordinator host partitioning
- General dashboard/API authentication (`SEC-01` — `v2`)
- Asynchronous background checkpoint writer goroutine (`PERF-02` — `v2`)
- `Sitemap:` discovery from `robots.txt` & `<base href>`/`www.` normalization (`POLITE-03` — `v2`)
- Markdown + Images ZIP export web app and S3/R2 `PageStore` implementation (Phase 6)

</deferred>

---

*Phase: 05-distributed-crawling-architecture*
*Context gathered: 2026-12-29*
