# Roadmap: CrawlSync

## Overview

CrawlSync transitions from a race-free single-node OS prototype into a production-polite single-node crawler and then a horizontally scalable distributed system. The roadmap first hardens HTTP status classification and SSRF boundaries in `Fetcher` and checkpoint recovery (Phase 1), adds RFC 9309 `robots.txt` compliance (Phase 2), and introduces a non-blocking `HostFrontier` with per-domain rate limiting and checkpointed retry/backoff (Phase 3). With single-node politeness verified under `-race`, CrawlSync extracts clean storage and scheduling interfaces with sharded page storage (Phase 4) before scaling out to a host-partitioned Coordinator and stateless Worker architecture (Phase 5).

## Phases

**Phase Numbering:**
- Integer phases (1, 2, 3): Planned milestone work
- Decimal phases (2.1, 2.2): Urgent insertions (marked with INSERTED)

Decimal phases appear between their surrounding integers in numeric order.

- [x] **Phase 1: Fetcher Correctness & SSRF Hardening** - Classify HTTP status codes accurately and close proxy, redirect, and IPv6 recovery SSRF gaps (completed 2026-12-12)
- [x] **Phase 2: RFC 9309 robots.txt Compliance** - Fetch, cache, and enforce per-host `robots.txt` Allow/Disallow rules and `Crawl-delay` directives (completed 2026-12-14)
- [x] **Phase 3: Per-Domain Rate Limiting & Retry/Backoff Scheduler** - Replace flat job queues with a non-blocking `HostFrontier` for per-domain pacing and checkpointed retries (completed 2026-12-19)
- [x] **Phase 4: Distributed Interfaces & Storage Decoupling** - Extract `Frontier`, `URLStore`, and `SessionStore` interfaces and shard downloaded HTML storage by hash prefix (completed 2026-12-29)
- [x] **Phase 5: Distributed Crawling Architecture** - Scale out to a host-partitioned Coordinator and stateless Worker topology with leases and cluster observability (completed 2026-12-29)

## Phase Details

### Phase 1: Fetcher Correctness & SSRF Hardening
**Goal**: `Fetcher` accurately distinguishes successful responses from permanent and retryable HTTP errors, and all fetch, redirect, and checkpoint recovery paths enforce SSRF protections.
**Depends on**: Nothing (first phase)
**Requirements**: FETCH-01, FETCH-02, FETCH-03
**Success Criteria** (what must be TRUE):
  1. Crawling URLs that return HTTP 4xx or 5xx HTML error pages never saves those pages as crawled content or marks their URLs as `completed`, and distinguishes permanent `4xx` failures from retryable `429`/`5xx` statuses.
  2. When `AllowLocal` is false, `Fetcher` ignores environment HTTP proxy settings (`Proxy: nil`) and rejects redirects whose resolved target hostname points to a disallowed or private IP before following them.
  3. Checkpoint recovery (`isDisallowedHostname` in `internal/state/recovery.go`) accurately detects and rejects portless IPv6 loopback and private literals without failing on `net.SplitHostPort`.
**Plans**: 2/2 plans complete

Plans:
- [x] 01-01-PLAN.md — Go fetcher status classification, SSRF proxy/redirect hardening, and IPv6 recovery fix (`FETCH-01`, `FETCH-02`, `FETCH-03`)
- [x] 01-02-PLAN.md — Mock-site HTML 404/500 routes and `--strict-http-errors` CI verification (`FETCH-01`)

### Phase 2: RFC 9309 robots.txt Compliance
**Goal**: Crawler respects site-owner `robots.txt` rules and `Crawl-delay` directives per host without stampeding origin servers or bypassing SSRF controls.
**Depends on**: Phase 1
**Requirements**: POLITE-01, POLITE-02
**Success Criteria** (what must be TRUE):
  1. Concurrent workers targeting the same host coalesce `/robots.txt` requests via `singleflight`, reusing `Fetcher`'s SSRF-safe transport, 500 KiB body cap, and 24-hour bounded LRU cache.
  2. Crawler enforces `Allow`/`Disallow` path matching per RFC 9309, treating `4xx` `/robots.txt` responses as allow-all and `5xx`/timeouts as fail-closed temporary disallow.
  3. Crawler extracts and caps `Crawl-delay` directives per host and surfaces `robots.txt`-blocked URLs in crawl stats and results.
**Plans**: 5/5 plans complete

Plans:
**Wave 1**
- [x] 02-01-PLAN.md — Go dependencies, Fetcher SSRF transport/redirect sharing, and RFC 9309 `RobotsCache` (`POLITE-01`, `POLITE-02`)

**Wave 2** *(blocked on Wave 1 completion)*
- [x] 02-02-PLAN.md — `URLManager.Stats.RobotsBlocked` accounting and v1-compatible `CheckpointConfig.RespectRobots` (`POLITE-02`)

**Wave 3** *(blocked on Wave 2 completion)*
- [x] 02-03-PLAN.md — `WorkerPool` pre-fetch `RobotsCache.Check` enforcement, `CrawlDelay` propagation, and `Controller` lifecycle/checkpoint wiring (`POLITE-01`, `POLITE-02`)

**Wave 4** *(blocked on Wave 3 completion)*
- [x] 02-04-PLAN.md — Server DTOs (`respect_robots`, `robots_blocked`), `CrawlerService` resolution/resume persistence, and HTTP API tests (`POLITE-02`)

**Wave 5** *(blocked on Wave 4 completion)*
- [x] 02-05-PLAN.md — CLI `-ignore-robots` flag, mock-site `/robots.txt` + `/robots-blocked.html` routes, and E2E CI verification (`POLITE-01`, `POLITE-02`)

### Phase 3: Per-Domain Rate Limiting & Retry/Backoff Scheduler
**Goal**: Concurrent workers pace requests per domain without blocking unrelated hosts or `Pause()`/`Stop()` controls, and transient failures retry reliably across runs and checkpoints.
**Depends on**: Phase 2
**Requirements**: SCHED-01, SCHED-02, SCHED-03
**Success Criteria** (what must be TRUE):
  1. `Controller.Run` dispatches only ready hosts from a single-owner `HostFrontier` (per-host queues, cooldown min-heap, and `politenessTimer`) so slow or cooling-down domains never block unrelated domains or `Pause()`/`Stop()` responsiveness.
  2. Per-domain token-bucket rate limiting (`golang.org/x/time/rate`) ensures `1–20` concurrent workers never exceed a host's configured or `Crawl-delay`-derived request rate.
  3. Transient errors (`429`, `502`, `503`, `504`, network timeouts) are rescheduled with `Retry-After` honoring and capped full-jitter exponential backoff, with `RetryCount` and `NextRetryAt` persisted across checkpoint and recovery.
**Plans**: 7/7 plans complete

Plans:
**Wave 1**
- [x] 03-01-PLAN.md — `golang.org/x/time` dependency, `Fetcher` `Retry-After` parsing, and transient timeout/network classification (`SCHED-02`, `SCHED-03`)
- [x] 03-02-PLAN.md — `URLManager` `StatusRetrying`/`RetryCount`/`NextRetryAt` lifecycle and `state` v1-compatible checkpoint/recovery (`SCHED-02`, `SCHED-03`)

**Wave 2** *(blocked on Wave 1 `03-01`)*
- [x] 03-03-PLAN.md — `BackoffPolicy`, `WorkerPool` retry metadata propagation, and single-owner `HostFrontier` (`SCHED-01`, `SCHED-02`, `SCHED-03`)

**Wave 3** *(blocked on Wave 1 `03-02` and Wave 2 `03-03`)*
- [x] 03-04-PLAN.md — `Controller.Run` `HostFrontier` + `politenessTimer` integration, pause-freeze shifting, and recovery tests (`SCHED-01`, `SCHED-02`, `SCHED-03`)

**Wave 4** *(blocked on Wave 3 `03-04`)*
- [x] 03-05-PLAN.md — Server REST DTOs, `CrawlerService` precedence/validation, `/api/urls?status=retrying`, and HTTP tests (`SCHED-02`, `SCHED-03`)

**Wave 5** *(blocked on Wave 4 `03-05`)*
- [x] 03-06-PLAN.md — Embedded dashboard UI updates for `Retrying` card, 5-slice chart, URL metadata, and zero-safe modal inputs (`SCHED-02`, `SCHED-03`)

**Wave 6** *(blocked on Waves 4–5)*
- [x] 03-07-PLAN.md — CLI `-domain-delay`/`-max-retries` flags, mock-site `/flaky-503` & `/rate-limited-429` routes, and E2E CI verification (`SCHED-01`, `SCHED-02`, `SCHED-03`)

### Phase 4: Distributed Interfaces & Storage Decoupling
**Goal**: Single-node scheduling, URL deduplication, session state, and page storage are decoupled behind clean Go interfaces and scalable disk sharding with full race-free parity.
**Depends on**: Phase 3
**Requirements**: PREP-01, PREP-02, PERF-01
**Success Criteria** (what must be TRUE):
  1. `Controller`, `WorkerPool`, and `CrawlerService` interact with scheduling, URL deduplication, session state, and page storage through minimal consumer-defined `Frontier`, `URLStore`, `SessionStore`, and `PageStore` interfaces while existing single-node behavior and constructors remain intact and pass `go test -count=1 -race ./...`.
  2. Downloaded HTML files under `data/pages/` are stored in 1-level 2-hex-char hash-prefix subdirectories (`<ab>/<slug>_<hash>.html`), while `ValidateSavedPath`, checkpoint recovery, and `URLManager.Restore` continue to resume legacy flat-folder checkpoints in-place with full path traversal and symlink protections.
  3. `URLManager.GetStats()` and `GetBySequence()` operate in `O(1)` time via incremental status counters and a sequence index, eliminating the per-link full-map scan in `Controller.scheduleDiscoveredLinks` when `MaxPages` is set.
**Plans**: 3 plans

Plans:
**Wave 1**
- [x] 04-01-PLAN.md — `urlmanager` incremental `O(1)` counters, `bySeq` index, `IsValidShardDir` + hardened `ValidateSavedPath`, and flat/sharded recovery tests (`PERF-01`, `PREP-02`)

**Wave 2** *(blocked on Wave 1 completion)*
- [x] 04-02-PLAN.md — `controller` `PageStore`/`LocalPageStore` sharding, consumer-defined `Frontier`/`URLStore`/`SessionStore` interfaces, backward-compatible DI, pre-loop `MaxPages` check, and `WalkDir` test updates (`PREP-01`, `PREP-02`, `PERF-01`)

**Wave 3** *(blocked on Wave 2 completion)*
- [x] 04-03-PLAN.md — Narrow read-only `server.URLStore` seam in `CrawlerService`, fake-store test, and full Phase 4 verification gate (`PREP-01`, `PREP-02`, `PERF-01`)

### Phase 5: Distributed Crawling Architecture
**Goal**: CrawlSync scales horizontally across a Coordinator and stateless Worker nodes with host-partitioned politeness, durable task leases, and cluster observability in the dashboard.
**Depends on**: Phase 4
**Requirements**: DIST-01
**Success Criteria** (what must be TRUE):
  1. Crawler supports distributed execution with a host-partitioned frontier so each domain is paced by a single owner and concurrent worker nodes do not multiply per-domain request rates.
  2. Stateless Worker nodes claim leased crawl tasks (`ACK`/`NACK`) with heartbeats so crashed or disconnected workers have their in-flight URLs safely reclaimed and rescheduled.
  3. Shared or partitioned `RobotsCache` and atomic push-time URL deduplication prevent duplicate crawls and `/robots.txt` stampedes across worker nodes.
  4. The monitoring dashboard displays cluster-wide crawl progress, active worker nodes/heartbeats, and per-domain politeness and retry state.
**Plans**: 4 plans
**UI hint**: yes

Plans:
**Wave 1**
- [x] 05-01-PLAN.md — Core non-breaking prerequisites (`MarkPending`, `NormalizeHostKey`, `FetchResult.ContentType`) (`DIST-01`)

**Wave 2** *(blocked on Wave 1 completion)*
- [x] 05-02-PLAN.md — Pure Go `internal/cluster/` package (DTOs, bearer auth, `Coordinator`, `SessionRunner`, `Worker`) (`DIST-01`)

**Wave 3** *(blocked on Wave 2 completion)*
- [x] 05-03-PLAN.md — `internal/server` `crawlRunner` seam, `/api/cluster/*` handlers, bearer middleware, and fail-closed bind (`DIST-01`)

**Wave 4** *(blocked on Wave 3 completion)*
- [x] 05-04-PLAN.md — Single-binary `-mode` CLI, matte graphite Cluster UI panel, and multi-process E2E suite (`DIST-01`)

## Progress

**Execution Order:**
Phases execute in numeric order: 1 → 2 → 3 → 4 → 5

| Phase | Plans Complete | Status | Completed |
|-------|----------------|--------|-----------|
| 1. Fetcher Correctness & SSRF Hardening | 2/2 | Complete    | 2026-12-12 |
| 2. RFC 9309 robots.txt Compliance | 5/5 | Complete    | 2026-12-14 |
| 3. Per-Domain Rate Limiting & Retry/Backoff Scheduler | 7/7 | Complete    | 2026-12-19 |
| 4. Distributed Interfaces & Storage Decoupling | 3/3 | Complete    | 2026-12-29 |
| 5. Distributed Crawling Architecture | 4/4 | Complete    | 2026-12-29 |
