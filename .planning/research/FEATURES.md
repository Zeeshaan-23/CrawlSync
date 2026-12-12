# Feature Research

**Domain:** Polite Single-Node & Distributed Web Crawling Engine (Go)
**Researched:** 2026-12-12
**Confidence:** HIGH

## Feature Landscape

### Table Stakes (Users Expect These)

Features users assume exist in a production-grade polite crawler and distributed crawling system. Missing these makes the crawler unsafe for real-world targets or non-functional across multiple nodes.

#### Phase A: Single-Node Politeness & Resilience

| Feature | Why Expected | Complexity | Notes |
|---------|--------------|------------|-------|
| **RFC 9309 `robots.txt` Compliance** | Standard web etiquette and legal/operational baseline; missing it gets IPs banned immediately | MEDIUM | Must support `User-agent` matching (exact product token + `*` wildcard fallback, case-insensitive), `Allow` and `Disallow` with longest-match precedence (`Allow` wins ties), redirect following (up to 5 hops, applied to initial authority), and HTTP status semantics (`4xx` = allow all, `5xx` = disallow all / use cached). |
| **`robots.txt` Per-Host Caching (TTL ≤ 24h)** | Fetching `/robots.txt` before every URL wastes bandwidth and hammers target hosts | LOW | Cache parsed rules per `scheme://host[:port]` with up to 24-hour TTL (per RFC 9309). Deduplicate concurrent in-flight `/robots.txt` fetches for the same host (`singleflight`). |
| **`Crawl-delay` Directive Enforcement** | Many sites specify `Crawl-delay` (non-RFC-9309 extension used by Bing/Yandex/academic crawlers) to protect origin capacity | LOW | Parse `Crawl-delay` in matched `User-agent` group and feed it into the per-domain rate limiter, **clamped to a sane ceiling** (e.g., 30s–60s) so misconfigured `Crawl-delay: 86400` values do not stall workers indefinitely. |
| **Per-Domain Rate Limiting** | Concurrent workers (`1–20` in CrawlSync) without per-host pacing will bombard a single domain in parallel | MEDIUM | Enforce a minimum inter-request delay (and/or max per-host concurrency of 1–2) per domain via token bucket or `nextAllowedAt` scheduling. Critical: workers must not block idle on a single delayed domain while other domains have ready URLs. |
| **HTTP Status Code Classification** | Treating 404/403/500 HTML error pages as `completed` (current CrawlSync bug) corrupts datasets, stats, and link graphs | LOW | Classify `2xx` as success, permanent `4xx` (`400`, `401`, `403`, `404`, `410`) as terminal `failed` (do not save HTML or extract links), and `429`/`502`/`503`/`504`/network timeouts as transient retryable errors. |
| **Exponential Backoff with Jitter & `Retry-After`** | Retrying `429`/`503` immediately causes thundering herds and permanent IP blocks | MEDIUM | Honor `Retry-After` header (both delta-seconds and HTTP-date formats) first; otherwise apply `min(maxDelay, baseDelay * 2^attempt)` with Full Jitter (`random(0, delay)`) and a bounded retry cap (e.g., 3–5 attempts). |

#### Phase B: Distributed Crawling

| Feature | Why Expected | Complexity | Notes |
|---------|--------------|------------|-------|
| **Host-Partitioned URL Frontier** | Random work pulling across nodes destroys per-domain politeness because multiple nodes hit the same host simultaneously | HIGH | Partition/shard URLs by normalized host/domain (consistent hashing or host-keyed queue partitions) so a single partition/worker owns politeness, `robots.txt` cache, and `nextAllowedAt` state for a given host. |
| **Distributed URL Deduplication** | Multiple nodes discovering overlapping links will re-crawl the same URLs without a shared or partitioned seen-set | MEDIUM | If frontier is host-partitioned, dedup state can be co-located with the host partition (local shard + persistent KV/WAL); otherwise requires a centralized/distributed store (e.g., Redis/PostgreSQL or partitioned Bloom filter + disk backing). |
| **Worker Registration & Heartbeats** | Coordinator/cluster must know which workers are alive, their capacity, and when a node dies mid-crawl | MEDIUM | Workers register with ID/capabilities and emit periodic heartbeats with lease TTLs. Missed heartbeats mark a worker dead and trigger partition/task reassignment. |
| **At-Least-Once Task Leases (`ACK`/`NACK`) & Recovery** | Node crashes mid-fetch must not silently lose in-flight URLs | HIGH | Dispatched URLs carry a lease timeout; workers `ACK` on completion/terminal failure. Expired leases are re-queued automatically. |
| **Distributed Checkpointing & Fault Tolerance** | Multi-hour/multi-day distributed crawls cannot restart from scratch after coordinator or worker failure | HIGH | Replace single-node monolithic `checkpoint.json` map serialization with incremental WAL/snapshot persistence or durable external frontier state so recovery scales beyond RAM. |

### Differentiators (Competitive Advantage)

Features that align with CrawlSync's Core Value (*correct, race-free, crash-recoverable Go engine with live observability*) and set it apart from generic scrapers.

| Feature | Value Proposition | Complexity | Notes |
|---------|-------------------|------------|-------|
| **Real-Time Politeness & Cluster Dashboard** | Most Go crawlers (Colly, Katana) are headless libraries/CLIs with no live UI; CrawlSync already has an embedded web dashboard | MEDIUM | Extend `/api/stats` and UI to show per-domain rate-limit backoffs, `robots.txt` blocked counts, retry queues, and (in distributed mode) active worker heartbeats and partition ownership. |
| **Adaptive Per-Domain Circuit Breaker** | Static delays waste bandwidth on fast CDNs and still overwhelm slow origins | MEDIUM | Dynamically increase per-host delay or pause host scheduling when `429`/`503`/timeout rate crosses a threshold; gradually decay back to baseline on sustained `2xx` responses. |
| **`Sitemap:` Directive Discovery** | Improves crawl coverage on sites with sparse internal linking without needing external tools | LOW | Parse `Sitemap:` URLs from `robots.txt` and optionally enqueue discovered sitemap URLs (behind an explicit config flag `FollowSitemaps`). |
| **Clean Single-Node-to-Distributed `Frontier` Abstraction** | Lets users run CrawlSync as a zero-dependency single binary for small/medium crawls and scale out to workers without changing crawl semantics | MEDIUM | Extract URL scheduling, dedup, and storage behind clean Go interfaces (`Frontier`, `RobotsCache`, `SessionStore`) validated under `go test -race`. |
| **Content Hash Near-Duplicate Detection** | Prevents storing/indexing mirror pages or URL-parameter duplicates with identical content | MEDIUM | Compute SHA-256 (exact) or SimHash (near-duplicate) on fetched body before disk/object persistence. |
| **Single-Binary Dual-Role Deployment** | Operational simplicity compared to JVM/Hadoop stacks (Nutch) or multi-service Python/Redis/Scrapyd setups | LOW | One Go binary supporting `-mode standalone | coordinator | worker` with minimal external runtime dependencies. |

### Anti-Features (Commonly Requested, Often Problematic)

Features that seem appealing but introduce disproportionate complexity, legal/operational risk, or architectural regressions.

| Anti-Feature | Why Requested | Why Problematic | Alternative |
|--------------|---------------|-----------------|-------------|
| **Headless Browser JS Rendering (Chromium/Playwright)** | "Modern SPAs need JS execution to extract links" | Blows up RAM/CPU by 10–50x per worker, destroys single-binary simplicity, and is already explicitly Out of Scope in `PROJECT.md` | Keep streaming `golang.org/x/net/html` tokenizer for fast, low-footprint static HTML crawling. |
| **Global Unpartitioned Work-Stealing Queue** | "Any idle worker should grab any URL for max throughput" | Completely breaks per-domain politeness across distributed workers unless every fetch acquires a distributed lock per host (high latency/contention) | Partition the URL frontier by host/domain (consistent hashing) so politeness is enforced locally per shard. |
| **Unbounded `Crawl-delay` & Infinite Retries** | "Strictly obey whatever `robots.txt` or `Retry-After` says" | A malicious or misconfigured server returning `Crawl-delay: 99999` or `Retry-After: 86400` starves/hangs worker slots indefinitely | Cap `Crawl-delay` and `Retry-After` at a configurable maximum (e.g., 60s–300s); fail or defer URLs exceeding the cap. |
| **CAPTCHA / Anti-Bot Bypassing** | "Some sites return Cloudflare/Turnstile challenges" | Violates site owner intent, creates legal/ethical exposure, and becomes an endless cat-and-mouse maintenance sink | Classify `403`/challenge pages as blocked/failed and respect site boundaries. |
| **Custom From-Scratch Consensus (Raft/Paxos)** | "Avoid external dependencies in distributed mode" | Implementing leader election, log replication, and split-brain handling from scratch is notoriously bug-prone and distracts from crawling correctness | Use a clean Coordinator + Worker lease model backed by a battle-tested store (e.g., SQLite/PostgreSQL/Redis/NATS) or single-coordinator + WAL. |
| **Per-URL Real-Time WebSocket Firehose** | "Stream every crawled URL live to the browser" | Saturates browser DOM and server serialization at high worker concurrency | Keep 1-second aggregated stats + paginated `/api/urls` polling with O(1) incremental counters. |

## Feature Dependencies

```
[HTTP Status Classification + SSRF/Parser Bugfixes]
    │
    ├──requires──> [Exponential Backoff + Retry-After]
    │                   │
    │                   └──enhances──> [Per-Domain Rate Limiter]
    │
    └──requires──> [RFC 9309 robots.txt Fetcher & Cache]
                        │
                        └──feeds──> [Per-Domain Rate Limiter (Crawl-delay)]
                                         │
                                         └──requires──> [Frontier / URLStore Interface Extraction]
                                                             │
                                                             ├──> [Host-Partitioned URL Frontier]
                                                             ├──> [Distributed URL Deduplication]
                                                             └──> [Worker Registration, Heartbeats & Leases]
                                                                       │
                                                                       └──> [Distributed Checkpointing & Recovery]
```

### Dependency Notes

- **Status Classification before `robots.txt` & Retries:** `robots.txt` itself is fetched over HTTP and relies on accurate `2xx` vs `4xx` (allow-all) vs `5xx` (disallow-all) classification, as well as the `CONCERNS.md` SSRF proxy/redirect fix.
- **`robots.txt` feeds Per-Domain Rate Limiting:** `Crawl-delay` parsed from `robots.txt` sets the minimum floor for a host's rate limiter; the rate limiter must be non-blocking across hosts (e.g., delay queue / `nextAllowedAt` heap) so one slow domain does not stall workers for other domains.
- **Interface Extraction before Distributed Mode:** Currently `Controller`, `URLManager`, and `CheckpointManager` are tightly coupled to in-memory maps and single-session global state (`CONCERNS.md`). Extracting `Frontier`/`URLStore` and `SessionStore` interfaces is a prerequisite for host-partitioned distributed queues and worker leases.
- **Host Partitioning enables Distributed Politeness:** Partitioning by host/domain ensures all URLs for `example.com` route to one owner, making distributed `robots.txt` caching and per-domain rate limiting tractable without global distributed locks on every HTTP request.

## MVP Definition

### Launch With (v1 — Single-Node Politeness & Resilience)

Minimum required to declare single-node crawling production-polite and resilient:

- [ ] **HTTP Status Classification & Error-Page Guard** — Stop marking 4xx/5xx HTML pages as `completed`; separate permanent 4xx from retryable 429/502/503/504.
- [ ] **RFC 9309 `robots.txt` Compliance (`internal/fetcher/robots.go`)** — Fetch, cache (≤24h TTL, `singleflight`), match `User-agent`, enforce `Allow`/`Disallow` longest-match, handle 4xx/5xx and redirects (≤5 hops), parse bounded `Crawl-delay`.
- [ ] **Per-Domain Rate Limiter** — Non-blocking per-host delay enforcement so `1–20` concurrent workers never hammer a single host.
- [ ] **Retry with Exponential Backoff, Jitter & `Retry-After`** — Bounded retries for `429`, `502`, `503`, `504`, and transient network timeouts.
- [ ] **Foundational Bugfixes from `CONCERNS.md`** — Fix SSRF proxy/redirect hostname check, IPv6 recovery check, `MaxDepth == 0`, `<base href>`, `www.` normalization mismatch, and `O(1)` `GetStats()`.

### Add After Validation (v1.x — Distributed Core)

Features for the distributed crawling milestone once single-node politeness is verified under `-race`:

- [ ] **Frontier & Session Abstractions** — Decouple `URLManager` and `CrawlerService` single-session state into partition-ready interfaces.
- [ ] **Host-Partitioned URL Frontier** — Consistent-hashed or host-sharded queues preserving per-domain politeness across nodes.
- [ ] **Distributed Deduplication** — Shared or partition-co-located canonical URL deduplication.
- [ ] **Worker Registration, Heartbeats & Lease Recovery** — `ACK`/`NACK` task leases with automatic re-queue on worker failure.
- [ ] **Incremental Distributed Checkpointing** — Crash-recoverable frontier/dedup persistence without monolithic JSON marshaling.

### Future Consideration (v2+ — Advanced Optimization)

- [ ] **Adaptive Per-Domain Circuit Breakers** — Auto-throttle host concurrency/delay based on response latency and error rates.
- [ ] **`Sitemap:` Directive Ingestion** — Optional seed expansion from `robots.txt` sitemaps.
- [ ] **Content Near-Duplicate Detection (SimHash/SHA-256)** — Avoid storing mirror/duplicate page bodies.

## Feature Prioritization Matrix

| Feature | User Value | Implementation Cost | Priority |
|---------|------------|---------------------|----------|
| HTTP Status Classification (4xx/5xx) | HIGH | LOW | P1 |
| RFC 9309 `robots.txt` + `Crawl-delay` | HIGH | MEDIUM | P1 |
| Per-Domain Rate Limiting | HIGH | MEDIUM | P1 |
| Exponential Backoff + Jitter + `Retry-After` | HIGH | MEDIUM | P1 |
| `CONCERNS.md` Bugfixes (SSRF, `MaxDepth`, `O(1)` stats) | HIGH | LOW | P1 |
| Host-Partitioned URL Frontier | HIGH | HIGH | P1 (Dist) |
| Distributed Deduplication | HIGH | MEDIUM | P1 (Dist) |
| Worker Registration, Heartbeats & Leases | HIGH | HIGH | P1 (Dist) |
| Distributed Checkpointing / WAL | HIGH | HIGH | P1 (Dist) |
| Adaptive Circuit Breaker | MEDIUM | MEDIUM | P2 |
| `Sitemap:` Discovery | LOW | LOW | P2 |
| Content SimHash Deduplication | MEDIUM | MEDIUM | P3 |

**Priority key:**
- P1: Must have for milestone completion
- P2: Should have, add when core is stable
- P3: Nice to have, future consideration

## Competitor Feature Analysis

| Feature | Colly (Go Library) | Katana (Go Security Spider) | Apache Nutch / StormCrawler | CrawlSync Approach |
|---------|--------------------|-----------------------------|-----------------------------|--------------------|
| **`robots.txt` Compliance** | Optional via extension / `temoto/robotstxt` | Optional / often disabled for recon | Built-in, strict RFC compliance | Built-in RFC 9309 compliance (`internal/fetcher/robots.go`) with 24h cache & `Crawl-delay` cap |
| **Per-Domain Rate Limiting** | `LimitRule` (`Delay`, `RandomDelay`, `Parallelism`) | Global/CLI rate limit (`-rl`) | Per-host/IP queues in Fetcher / Storm bolts | Non-blocking per-domain scheduler + `Crawl-delay` + `Retry-After` integration |
| **429/503 Retry & Backoff** | Manual via `OnError` callback | Basic retries | Configurable retry/backoff policies | First-class status classification + `Retry-After` + exponential backoff with full jitter |
| **Distributed Architecture** | None (single-process; custom queue/storage backends) | None (single-node CLI) | Heavyweight (Hadoop/HDFS or Apache Storm/Kafka) | Lightweight Go Coordinator + Workers with host-partitioned frontier & lease recovery |
| **Observability** | User-written callbacks | JSONL CLI stdout | External metrics/Kibana/Grafana | Built-in embedded real-time dashboard (`-serve`) + REST API |

## Sources

- [RFC 9309: Robots Exclusion Protocol (IETF Standard)](https://www.rfc-editor.org/rfc/rfc9309) — `Allow`/`Disallow` longest-match precedence, `User-agent` matching, 24h cache TTL, 5-hop redirect handling, 4xx vs 5xx semantics, and `Crawl-delay` non-standard status.
- [Mercator / Distributed Web Crawler Architecture Patterns](https://nlp.stanford.edu/IR-book/html/htmledition/the-url-frontier-1.html) — Two-tier front/back queue URL frontier, host-based partitioning, distributed deduplication, and checkpointing.
- [Colly Go Scraping Framework](https://go-colly.org/) & [ProjectDiscovery Katana](https://github.com/projectdiscovery/katana) — Go crawler feature comparison.
- Internal Project Context: `D:/College/Sem 5/CrawlSync/.planning/PROJECT.md` and `D:/College/Sem 5/CrawlSync/.planning/codebase/CONCERNS.md`.

---
*Feature research for: CrawlSync (Polite Single-Node & Distributed Web Crawling)*
*Researched: 2026-12-12*
