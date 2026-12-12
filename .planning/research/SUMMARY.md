# Project Research Summary

**Project:** CrawlSync
**Domain:** Polite Single-Node & Distributed Web Crawling Engine (Go)
**Researched:** 2026-12-12
**Confidence:** HIGH

## Executive Summary

CrawlSync is transitioning from a race-free single-node OS prototype into a production-polite single-node web crawler and, subsequently, a distributed crawling system. Experts build this class of engine around a **Mercator-style host-partitioned frontier**: a single-owner scheduler separates *ready* domains from *cooling-down* domains using per-host queues and a cooldown min-heap, while stateless workers execute SSRF-safe HTTP fetches and HTML parsing without ever sleeping on rate limits or retries. For CrawlSync, this maps directly onto its existing CSP `Controller.Run` loop and `WorkerPool`, allowing single-node politeness and resilience to be added cleanly without rewriting the fetch/parse pipeline.

The recommended approach is strictly incremental. First, harden `Fetcher` and `URLManager`/`State` (HTTP status classification, SSRF proxy/redirect/IPv6 fixes, `O(1)` incremental stats, and async checkpointing), then layer RFC 9309 `robots.txt` compliance (`temoto/robotstxt` + `singleflight` + bounded TTL cache) and non-blocking per-host politeness (`HostFrontier` + `golang.org/x/time/rate` + jittered exponential backoff with `Retry-After`). Only after single-node politeness passes `go test -race` should CrawlSync extract `Frontier`/`URLStore`/`SessionStore` interfaces and scale out to a host-partitioned distributed topology (consistent hashing via `buraksezer/consistent`, NATS JetStream / Redis, and gRPC control plane).

The primary risks are architectural rather than algorithmic: (1) naive `time.Sleep` or `rate.Limiter.Wait` inside `Controller.Run` or `WorkerPool` will starve the event loop, break instant `Pause()`/`Stop()`, and cause head-of-line blocking across domains; (2) detached retry timers cause early crawl termination or closed-channel panics; (3) `robots.txt` fetches without `singleflight` and shared SSRF transport create stampedes and security bypasses; and (4) unpartitioned distributed queues multiply per-domain request rates by `N` worker nodes. Keeping all cooldown/retry state inside the single-owner `Frontier` (and sharding by host in distributed mode) mitigates all four risks.

## Key Findings

### Recommended Stack

CrawlSync's stack is split into minimal Tier 1 additions for single-node politeness (preserving the low-dependency Go core) and Go-native Tier 2 primitives for distributed scaling (avoiding JVM/ZooKeeper overhead). See [STACK.md](./STACK.md) for full details and version compatibility.

**Core technologies:**
- `github.com/temoto/robotstxt` (`v1.1.2`): `robots.txt` parsing & path matching — natively supports `Crawl-delay` and `Sitemap` alongside `Allow`/`Disallow` and RFC 9309 status fallbacks.
- `golang.org/x/time/rate` (`v0.16.0`): Per-domain token-bucket rate limiting — context-aware `Wait(ctx)` and lock-free token reservation.
- Go stdlib (`net/http`, `math/rand/v2`, `time`) + `golang.org/x/sync/singleflight`: Status classification, full-jitter exponential backoff, `Retry-After` parsing, and `/robots.txt` request coalescing (optional `github.com/cenkalti/backoff/v5@v5.0.3`).
- `github.com/nats-io/nats.go` (`v1.56.0`, Tier 2): Distributed work queue & KV state via NATS JetStream — single Go binary with durable `Ack()`/`Nak()` task leases.
- `google.golang.org/grpc` (`v1.85.0`, Tier 2): Coordinator/worker control plane — strongly typed Protobuf heartbeats, registration, and drain signals.
- `github.com/redis/go-redis/v9` (`v9.24.1`, Tier 2) & `github.com/buraksezer/consistent` (`v1.1.0`, Tier 2): Shared `ZSET` frontier/dedup and consistent-hashed domain routing so `robots.txt` and rate limiters remain local to each shard.

### Expected Features

Features divide cleanly into single-node politeness/resilience (v1), distributed core (v1.x), and post-validation optimizations (v2+). See [FEATURES.md](./FEATURES.md) for the full prioritization matrix and anti-features.

**Must have (table stakes):**
- **HTTP Status Classification & Error-Page Guard** — stop marking 4xx/5xx HTML pages as `completed`; separate permanent `4xx` from retryable `429`/`502`/`503`/`504`/timeouts.
- **RFC 9309 `robots.txt` Compliance (`internal/fetcher/robots.go`)** — 24h TTL LRU cache, `singleflight` coalescing, `Allow`/`Disallow` longest-match, 5-hop redirects, `4xx` allow-all / `5xx` temporary disallow-all, and capped `Crawl-delay`.
- **Non-Blocking Per-Domain Rate Limiting & Retry Backoff** — per-host delay enforcement so `1–20` workers never hammer a single host, plus `Retry-After` and jittered exponential backoff.
- **Foundational `CONCERNS.md` Bugfixes** — SSRF proxy/redirect/IPv6 fixes, `MaxDepth == 0` semantics, `<base href>`, `www.` canonicalization, `O(1)` `GetStats()`, and async checkpointing.
- **Distributed Core (v1.x)** — `Frontier`/`URLStore` interface extraction, host-partitioned URL frontier, atomic push-time deduplication, worker heartbeats/leases (`ACK`/`NACK`), and incremental distributed checkpointing.

**Should have (competitive):**
- **Real-Time Politeness & Cluster Dashboard** — extend existing `-serve` UI/API with per-domain backoffs, `robots.txt` block counts (`blocked_by_robots`), retry queues, and worker heartbeats.
- **Single-Binary Dual-Role Deployment** — `-mode standalone | coordinator | worker` without external JVM/multi-service sprawl.
- **Clean Single-Node-to-Distributed `Frontier` Abstraction** — swap in-memory frontier/store for distributed backends without changing worker crawl semantics.

**Defer (v2+):**
- **Adaptive Per-Domain Circuit Breakers** — dynamic host throttling based on latency/error rate.
- **`Sitemap:` Directive Ingestion** — optional seed expansion from `robots.txt`.
- **Content Near-Duplicate Detection (SimHash/SHA-256)** — mirror/duplicate body suppression.

### Architecture Approach

Preserve `Controller.Run` as a non-blocking, single-owner CSP event loop and keep `WorkerPool`, `Fetcher`, and `Parser` completely stateless with respect to scheduling and deduplication. Moving per-host queues, cooldowns, and retry timers into a `HostFrontier` (`internal/controller/frontier.go`) owned by `Controller.Run` ensures workers only receive *ready* jobs, `Pause()`/`Stop()` remain instantaneous, and the exact same worker/fetcher pipeline can later pull leased jobs from a host-partitioned distributed coordinator. See [ARCHITECTURE.md](./ARCHITECTURE.md) for diagrams and data flows.

**Major components:**
1. **`Controller` & `HostFrontier` (`internal/controller/`)** — single-owner event loop multiplexing `Frontier` (per-host queues + cooldown min-heap + backoff scheduling), `resultsChan`, `politenessTimer`, and `controlChan`.
2. **`RobotsCache` (`internal/fetcher/robots.go`)** — `singleflight`-coalesced `/robots.txt` fetcher/parser reusing `Fetcher`'s SSRF-hardened `http.Transport` with a bounded 24h LRU cache.
3. **`Fetcher` & `WorkerPool` (`internal/fetcher/`, `internal/controller/worker.go`)** — stateless execution: `RobotsCache.Check` -> SSRF-safe `Fetcher.Fetch` with status classification -> disk/object write -> `parser.ExtractLinks`.
4. **`urlmanager.Manager` & `CheckpointManager` (`internal/urlmanager/`, `internal/state/`)** — canonical dedup, `O(1)` incremental stats, and off-loop async snapshot/fsync persistence (evolving to `Frontier`/`URLStore` interfaces for `DIST-01`).

### Critical Pitfalls

Avoid these high-impact failure modes documented in [PITFALLS.md](./PITFALLS.md):

1. **Event-Loop Starvation & Worker Head-of-Line Blocking** — never sleep or call `rate.Limiter.Wait` inside `Controller.Run` or `WorkerPool` for slow domains; dispatch only *ready* hosts from `HostFrontier` so fast domains proceed and `Pause()`/`Stop()` stay sub-100ms.
2. **Early Crawl Termination / Closed-Channel Panics on Retries** — never use detached `time.AfterFunc` goroutines for backoff; track `scheduledRetries` inside `HostFrontier` so `Controller.Run` only exits when `pending`, `delayed`, and `activeWorkers` are all zero, and persist `RetryCount`/`NextRetryAt` in checkpoints.
3. **`robots.txt` Stampede, Inverted 5xx Semantics & SSRF Bypass** — coalesce `/robots.txt` fetches with `singleflight`, treat `5xx`/timeouts as temporary disallow-all (fail-closed) and `4xx` as allow-all, cap reads at 500 KiB, and reuse `Fetcher`'s `DialContext` (`Proxy: nil` when `!AllowLocal`) and 5-hop `CheckRedirect`.
4. **`O(L * N)` `GetStats()` & Synchronous Checkpoint Stalls** — convert `URLManager.GetStats()` to `O(1)` incremental counters and move `json.MarshalIndent` + `fsync` to a background goroutine before adding retry/politeness load.
5. **Distributed Politeness Multiplication & Pop-vs-Push Dedup Races** — partition distributed frontiers by `hash(host)` so only one owner paces each domain, enforce atomic check-and-insert deduplication *at push time* (`TrySchedule`), and use lease TTLs with heartbeats to recover crashed workers.

## Implications for Roadmap

Based on dependencies across stack, features, architecture, and pitfalls, a 5-phase roadmap is recommended:

### Phase 1: Fetcher Correctness & Single-Node Hardening
**Rationale:** `CONCERNS.md` bugs (4xx/5xx marked `completed`, SSRF proxy/IPv6 gaps, `O(L * N)` `GetStats()`, synchronous checkpoint stalls, `www.` mismatch, `MaxDepth == 0`) undermine both `robots.txt` fetching and retry/politeness accuracy. Fixing them first establishes a clean, fast baseline.
**Delivers:** Accurate HTTP status classification (`2xx` vs permanent `4xx` vs retryable `429`/`5xx`), SSRF proxy/redirect/IPv6 fixes, canonical `www.`/`<base href>`/`MaxDepth == 0` fixes, `O(1)` `URLManager` stats, and async checkpoint writing.
**Addresses:** `POLITE-03` (status classification half), foundational `CONCERNS.md` bugfixes.
**Avoids:** Pitfall 6 (`O(N)` scans and sync checkpoint stalls) and SSRF transport bypasses.

### Phase 2: RFC 9309 `robots.txt` Compliance
**Rationale:** `robots.txt` depends on Phase 1's hardened `Fetcher` (SSRF transport + 4xx/5xx classification) and produces `Crawl-delay` metadata needed by Phase 3's rate limiter.
**Delivers:** `internal/fetcher/robots.go` with `temoto/robotstxt`, `singleflight` request coalescing, bounded 24h LRU cache, 500 KiB body cap, capped `Crawl-delay` extraction, and `blocked_by_robots` dashboard/stats visibility.
**Addresses:** `POLITE-01`.
**Uses:** `github.com/temoto/robotstxt@v1.1.2`, `golang.org/x/sync/singleflight`.
**Avoids:** Pitfall 3 (`robots.txt` stampede, inverted 5xx semantics, SSRF redirect bypass).

### Phase 3: Per-Domain Rate Limiting & Retry/Backoff Scheduler
**Rationale:** Consumes `Crawl-delay` from Phase 2 and `RetryableError`/`RetryAfter` from Phase 1 inside a unified `HostFrontier` scheduler, preventing worker head-of-line blocking and early termination.
**Delivers:** `HostFrontier` (`internal/controller/frontier.go`) with per-host queues + cooldown min-heap + `politenessTimer`, `golang.org/x/time/rate` integration, `internal/controller/backoff.go` (full jitter + `Retry-After`), and checkpoint persistence of `RetryCount`/`NextRetryAt`.
**Addresses:** `POLITE-02`, `POLITE-03` (retry/backoff half).
**Uses:** `golang.org/x/time/rate@v0.16.0`, `math/rand/v2` (or `cenkalti/backoff/v5`).
**Avoids:** Pitfall 1 (event-loop starvation / worker blocking) and Pitfall 2 (early termination / retry state loss).

### Phase 4: Distributed Interfaces & Storage Decoupling
**Rationale:** Single-node `Controller`, `URLManager`, `CheckpointManager`, and `CrawlerService` currently couple in-memory maps and single-session global state. Extracting clean interfaces and verifying single-node parity under `-race` de-risks the distributed implementation.
**Delivers:** `Frontier`, `URLStore`, and `SessionStore` Go interfaces; hash-sharded disk/object page storage (`data/pages/ab/cd/`); multi-session `CrawlerService` prep.
**Addresses:** Distributed prerequisite from `FEATURES.md` & `ARCHITECTURE.md`.
**Avoids:** Tight coupling and flat-directory OS bottlenecks before scaling out.

### Phase 5: Distributed Crawling Architecture (`DIST-01`)
**Rationale:** Builds directly on verified polite `WorkerPool` + `Fetcher` + `Frontier` boundaries once single-node behavior is race-free and compliant.
**Delivers:** Host-partitioned distributed frontier (`consistent` hashing), Coordinator + stateless Worker binary (`-mode standalone | coordinator | worker`), shared `RobotsCache`/dedup, worker registration/heartbeats/task leases (`ACK`/`NACK`), incremental distributed checkpointing, and cluster observability in the dashboard.
**Addresses:** `DIST-01`.
**Uses:** `github.com/nats-io/nats.go@v1.56.0`, `google.golang.org/grpc@v1.85.0`, `github.com/redis/go-redis/v9@v9.24.1`, `github.com/buraksezer/consistent@v1.1.0`.
**Avoids:** Pitfall 4 (distributed politeness multiplication) and Pitfall 5 (pop-vs-push dedup races / lost worker leases).

### Phase Ordering Rationale

- **Dependencies:** Status classification & SSRF fixes (Phase 1) -> `robots.txt` fetching & `Crawl-delay` extraction (Phase 2) -> `HostFrontier` rate limiting & retry scheduling (Phase 3) -> Interface extraction (Phase 4) -> Distributed Coordinator/Workers (Phase 5).
- **Architecture:** Keeping politeness and retry timers inside `Controller.Run`'s `HostFrontier` (Phases 1–3) mirrors the exact host-partitioned frontier pattern used in distributed mode (Phase 5).
- **Risk Mitigation:** Fixing `O(N)` stats and sync checkpoints in Phase 1 prevents performance regressions when retry metadata and per-domain queues are introduced in Phase 3.

### Research Flags

Phases likely needing deeper research during planning:
- **Phase 5 (`DIST-01`):** Needs dedicated `/gsd-discuss-phase` / `/gsd-plan-phase --research-phase` to finalize the distributed topology & transport choice (NATS JetStream + Consistent Hashing vs Redis ZSET + gRPC) and address hot-domain skew and coordinator HA.

Phases with standard patterns (skip research-phase):
- **Phase 1 (Hardening):** Concrete bugs and fixes are already mapped in `.planning/codebase/CONCERNS.md`.
- **Phase 2 (`robots.txt`):** Well-specified by RFC 9309, `temoto/robotstxt`, and `singleflight`.
- **Phase 3 (Rate Limiting & Backoff):** Standard Mercator back-queue + cooldown heap + `x/time/rate` patterns.
- **Phase 4 (Interface Extraction):** Standard Go interface refactoring grounded in the existing codebase.

## Confidence Assessment

| Area | Confidence | Notes |
|------|------------|-------|
| Stack | HIGH | Verified against `pkg.go.dev` module versions and Go `1.27.3` / `1.22+` compatibility. |
| Features | HIGH | Grounded in RFC 9309, Mercator architecture, Go crawler benchmarks, and `.planning/codebase/CONCERNS.md`. |
| Architecture | HIGH | Directly mapped onto CrawlSync's existing `Controller`, `WorkerPool`, `Fetcher`, and `URLManager` boundaries. |
| Pitfalls | HIGH | Derived from CrawlSync's actual codebase audit and well-known Go concurrency / distributed crawling failure modes. |

**Overall confidence:** HIGH

### Gaps to Address

- **Distributed Topology Decision (`DIST-01`):** Exact selection between NATS JetStream + Consistent Hashing vs Redis `ZSET` + gRPC Coordinator is intentionally deferred until Phase 5 planning.
- **`MaxDepth == 0` Backward Compatibility:** Changing `0` from "unlimited" to "seed-only" (using `-1` for unlimited) affects CLI/API defaults and existing tests; confirm migration behavior during Phase 1 planning.
- **Hot-Domain Skew in Distributed Mode:** Consistent hashing routes a single massive domain (e.g., Wikipedia) to one shard; Phase 5 planning must decide whether to cap per-domain depth/concurrency or allow controlled sub-partitioning.

## Sources

### Primary (HIGH confidence)
- [RFC 9309: Robots Exclusion Protocol](https://www.rfc-editor.org/rfc/rfc9309) — `Allow`/`Disallow` longest-match, 24h cache TTL, 500 KiB cap, 5-hop redirects, 4xx/5xx semantics
- `pkg.go.dev` module docs (`temoto/robotstxt@v1.1.2`, `golang.org/x/time/rate@v0.16.0`, `cenkalti/backoff/v5@v5.0.3`, `nats-io/nats.go@v1.56.0`, `google.golang.org/grpc@v1.85.0`, `redis/go-redis/v9@v9.24.1`, `buraksezer/consistent@v1.1.0`, `bits-and-blooms/bloom/v3@v3.7.1`)
- CrawlSync Internal Docs: `.planning/PROJECT.md`, `.planning/codebase/ARCHITECTURE.md`, `.planning/codebase/CONCERNS.md`

### Secondary (MEDIUM confidence)
- Mercator / IRLbot Host-Partitioned URL Frontier & Back-Queue Politeness Pattern (Stanford IR Book / standard distributed crawler architecture)
- Go crawler feature comparisons (Colly, ProjectDiscovery Katana, Apache Nutch / StormCrawler)

---
*Research completed: 2026-12-12*
*Ready for roadmap: yes*
