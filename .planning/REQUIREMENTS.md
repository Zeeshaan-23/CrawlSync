# Requirements: CrawlSync

**Defined:** 2026-12-12
**Core Value:** Correct, race-free, crash-recoverable URL scheduling and crawling—first as a polite, resilient single-node crawler, and then as a scalable distributed system.

## v1 Requirements

Requirements for completing the single-node polite/resilient crawler and transitioning to distributed crawling. Each maps to roadmap phases.

### Fetcher Correctness & SSRF Hardening

- [x] **FETCH-01**: `Fetcher.Fetch` classifies HTTP status codes (`2xx` success vs permanent `4xx` vs retryable `429`/`5xx`), never saving or marking `4xx`/`5xx` HTML error pages as `completed`
- [x] **FETCH-02**: `Fetcher` disables `http.ProxyFromEnvironment` (`Proxy: nil`) when `AllowLocal` is false and resolves/validates redirect target hostnames in `CheckRedirect` before following redirects
- [x] **FETCH-03**: Recovery SSRF check (`isDisallowedHostname` in `internal/state/recovery.go`) correctly parses portless IPv6 literals via `net.ParseIP` before calling `net.SplitHostPort`

### Politeness & `robots.txt` Compliance

- [x] **POLITE-01**: `RobotsCache` (`internal/fetcher/robots.go`) fetches, parses (RFC 9309 via `temoto/robotstxt`), and caches `robots.txt` per host (24h TTL, bounded LRU, 500 KiB body cap, `singleflight` dedup, SSRF-safe transport)
- [x] **POLITE-02**: Crawler enforces `Disallow`/`Allow` path rules (`4xx` = allow-all, `5xx` = fail-closed temporary disallow) and bounded `Crawl-delay` directives

### Rate Limiting & Retry Resilience

- [x] **SCHED-01**: `Controller.Run` replaces flat `pendingJobs` with a single-owner `HostFrontier` (per-host queues + cooldown min-heap + `politenessTimer`) so per-domain pacing never blocks `Pause()`/`Stop()` or unrelated domains
- [x] **SCHED-02**: Per-domain token-bucket rate limiting (`golang.org/x/time/rate`) prevents concurrent workers (`1–20`) from hammering a single host
- [x] **SCHED-03**: Transient errors (`429`, `502`, `503`, `504`, network timeouts) are retried with `Retry-After` honoring and capped full-jitter exponential backoff, with `RetryCount`/`NextRetryAt` persisted in checkpoints

### Distributed Preparation & Architecture

- [x] **PREP-01**: Extract `Frontier`, `URLStore`, and `SessionStore` interfaces so single-node in-memory state can swap cleanly to distributed storage without rewriting `WorkerPool`/`Fetcher`
- [x] **PREP-02**: Shard downloaded HTML storage (`data/pages/`) by hash prefix to avoid flat-directory filesystem bottlenecks at scale
- [x] **PERF-01**: Incremental `O(1)` status counters in `URLManager.GetStats()`, `O(1)` sequence lookup for `GetBySequence`, and non-scanning `MaxPages` checks in `Controller.scheduleDiscoveredLinks` (promoted from v2 ahead of Phase 5)
- [x] **DIST-01**: Host-partitioned distributed frontier, Coordinator + stateless Worker nodes, task leases (`ACK`/`NACK`) with heartbeats, shared/partitioned `RobotsCache` and deduplication, and cluster observability in dashboard (exact topology finalized in Phase 5 discussion)
- [x] **SEC-01**: Bearer-token authentication on mutating HTTP endpoints (`/api/crawl/*`) whenever a cluster token is configured (promoted from v2 after the Phase 5 audit)

## v2 Requirements

Deferred optimizations and non-blocking enhancements. Tracked but outside the current 5-phase path.

- **PERF-02**: Asynchronous background checkpoint writer goroutine (snapshot in `Controller.Run`, serialize/`fsync`/rename off the event loop) (deferred from Phase 1 per user scope decision)
- **POLITE-03**: `Sitemap:` discovery from `robots.txt` and `<base href>` / `www.` normalization policy alignment

## Out of Scope

Explicitly excluded. Documented to prevent scope creep.

| Feature | Reason |
|---------|--------|
| Multi-tenant SaaS auth/billing | CrawlSync is a developer/research crawling engine, not a hosted SaaS product |
| Headless browser JS rendering (Chromium/Playwright) | Static HTML streaming parser (`golang.org/x/net/html`) keeps resource footprint minimal |
| Global unpartitioned work-stealing queue | Breaks per-domain politeness across distributed workers |
| CAPTCHA / anti-bot bypass | Out of scope and violates crawler ethics |
| Custom Raft/Paxos consensus from scratch | High complexity/bug risk; use proven coordination primitives if needed |

## Traceability

Which phases cover which requirements. Updated during roadmap creation.

| Requirement | Phase | Status |
|-------------|-------|--------|
| FETCH-01 | Phase 1 | Complete |
| FETCH-02 | Phase 1 | Complete |
| FETCH-03 | Phase 1 | Complete |
| POLITE-01 | Phase 2 | Complete |
| POLITE-02 | Phase 2 | Complete |
| SCHED-01 | Phase 3 | Complete |
| SCHED-02 | Phase 3 | Complete |
| SCHED-03 | Phase 3 | Complete |
| PREP-01 | Phase 4 | Complete |
| PREP-02 | Phase 4 | Complete |
| PERF-01 | Phase 4 | Complete |
| DIST-01 | Phase 5 | Complete |
| SEC-01 | Phase 5 (audit fix) | Complete |

**Coverage:**
- v1 requirements: 13 total
- Mapped to phases: 13
- Unmapped: 0 ✓

---
*Requirements defined: 2026-12-12*
*Last updated: 2026-12-29 after the Phase 5 audit (`SEC-01` promoted from v2)*
