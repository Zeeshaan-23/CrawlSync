# Pitfalls Research

**Domain:** Concurrent Go Web Crawler — Single-Node Politeness/Resilience & Distributed Transition (CrawlSync)
**Researched:** 2026-12-12
**Confidence:** HIGH (grounded in CrawlSync codebase analysis, RFC 9309, Go stdlib/`x/time/rate`/`x/sync/singleflight` semantics, and distributed crawler architecture patterns)

## Critical Pitfalls

### Pitfall 1: Head-of-Line Blocking and Event-Loop Starvation from Rate Limiting in CSP Controller / WorkerPool

**What goes wrong:**
Adding per-domain `Crawl-delay` or `rate.Limiter.Wait(ctx)` naively either freezes `Controller.Run()`'s single-owner `select` loop (starving `Pause()`, `Resume()`, `Stop()`, and `results` draining) or pins all 20 `WorkerPool` goroutines waiting on a single slow domain while fast domains sit idle in `pendingJobs`.

**Why it happens:**
CrawlSync's `Controller.Run()` dispatches jobs from a single FIFO `pendingJobs` slice over an unbuffered `jobs` channel to a fixed `WorkerPool` (`1–20` workers). If rate-limit waiting happens *before* `jobs <- job` inside `Controller.Run()`, the entire event loop blocks for `Crawl-delay` seconds. If waiting happens *inside* `WorkerPool.processJob()` without domain-aware scheduling, 20 URLs from `slow-site.com` (`Crawl-delay: 10s`) occupy all 20 workers sleeping on timers, blocking `fast-site.com` URLs behind them. Additionally, `time.Sleep(delay)` inside a worker that does not `select` on `<-ctx.Done()` delays `Stop()` and `Pause()` until the sleep finishes.

**How to avoid:**
1. **Never block `Controller.Run()` on a domain timer.** Dispatch only *ready* jobs (where `now >= domainNextAllowedAt`).
2. **Partition `pendingJobs` into per-domain ready queues (Mercator-style back-queues) or a min-heap of `(readyAt, domain)`** inside `Controller` (or a dedicated scheduler), so `slow-site.com` waits in its own queue while `fast-site.com` jobs continue dispatching to idle workers.
3. **Never sleep uninterruptibly in workers.** Any wait in a worker must `select` on `<-ctx.Done()` and `<-timer.C` (stopping the timer on cancel to avoid timer leaks).

**Warning signs:**
- `Pause()` or `POST /api/crawl/stop` hangs for several seconds when crawling a site with `Crawl-delay`.
- Worker utilization drops to near-zero while `pending` URLs for other domains remain queued.
- `go test -race` or shutdown tests fail with context deadline exceeded during graceful stop.

**Phase to address:**
Single-Node Rate Limiting & Scheduling (POLITE-02)

---

### Pitfall 2: Early Crawl Termination When Retries Are Sleeping Outside `pendingJobs`

**What goes wrong:**
`Controller.Run()` declares the crawl complete and shuts down the worker pool while retryable URLs (`429`, `503`, transient timeouts) are still waiting on exponential backoff timers.

**Why it happens:**
CrawlSync's completion check relies on `len(pendingJobs) == 0 && activeWorkers == 0`. If retry scheduling uses `time.AfterFunc` or a detached goroutine to re-enqueue failed jobs after backoff, there is a window where `pendingJobs` is empty and `activeWorkers` is `0`, causing `Controller` to exit before the retry timer fires—or worse, the timer fires after `jobs` / `results` channels are closed and panics (`send on closed channel`).

**How to avoid:**
1. **Track a `scheduledRetries` (delayed heap) inside `Controller.Run()`** rather than spawning detached `time.AfterFunc` goroutines.
2. **Include `len(delayedQueue) > 0` in the completion guard** so `Controller.Run()` only exits when `pendingJobs`, `delayedQueue`, and `activeWorkers` are all zero.
3. **Drive delayed wakeup with a single reusable `time.Timer`** in `Controller.Run()`'s `select` loop, updated to the earliest `nextRetryAt` whenever the heap head changes (and gated to `nil` when paused, matching existing `Pause()` semantics).
4. **Persist `RetryCount` and `NextRetryAt` in `URLItem` / `Checkpoint`** so a pause/resume or crash recovery does not lose pending retries or reset retry counters to zero.

**Warning signs:**
- Crawls terminate with `completed + failed < total_discovered` when transient `503` responses occur.
- Panic `send on closed channel` under `-race` when `Stop()` races with a retry timer.
- Retried URLs re-trigger `URLManager.TrySchedule()` deduplication and get silently dropped as "already seen."

**Phase to address:**
Single-Node Resilience: Status Classification & Retry/Backoff (POLITE-03)

---

### Pitfall 3: `robots.txt` Cache Stampede, Inverted RFC 9309 Error Semantics, and SSRF Bypass

**What goes wrong:**
1. **Thundering herd:** 20 workers simultaneously discover links on a new domain and fire 20 concurrent `GET /robots.txt` requests at the exact same millisecond.
2. **Inverted error handling:** Treating `5xx` or network timeouts on `/robots.txt` as "allow all" (fail-open) hammers a struggling origin server, while treating `404` as "disallow all" skips valid sites.
3. **SSRF & OOM via `robots.txt`:** Fetching `robots.txt` with a separate `http.Client` bypasses CrawlSync's dial-time SSRF protection, or reading an unbounded `robots.txt` response (e.g., 100 MB) OOMs the process.

**Why it happens:**
Developers implement `robots.txt` as a simple `map[string]rules` check-then-fetch without request coalescing, use `resp.StatusCode != 200` as a single boolean fallback, or forget that RFC 9309 allows up to 5 cross-host redirects on `/robots.txt` (which can redirect to `http://127.0.0.1/` or internal IPs if `CheckRedirect` and `DialContext` aren't shared).

**How to avoid:**
1. **Coalesce concurrent fetches with `golang.org/x/sync/singleflight.Group`** keyed by `scheme://host:port`. Only one goroutine fetches and parses `/robots.txt` per host; all others wait on the shared result.
2. **Follow RFC 9309 status semantics strictly:**
   - `2xx`: Parse rules; cap body read at 500 KiB (per RFC 9309) using `io.LimitReader`.
   - `4xx` (`400–499`): Treat as **allow all**.
   - `5xx` (`500–599`) or network error: Treat as **temporary disallow all** (short negative-cache TTL with backoff/retry, never fail-open).
3. **Reuse `Fetcher`'s SSRF-hardened `http.Transport`** (with `Proxy: nil` when `AllowLocal` is false, dial-time private-IP blocking, and redirect-host validation capped at 5 hops).
4. **Enforce an LRU bound and a 24-hour max TTL** on the `robots.txt` cache (RFC 9309 maximum cache duration).

**Warning signs:**
- Origin access logs show N simultaneous `/robots.txt` hits on first discovery of a domain.
- Crawl stops completely on sites returning `404 /robots.txt`, or continues hammering a site returning `503 /robots.txt`.
- Memory climbs steadily on broad multi-domain crawls.

**Phase to address:**
Single-Node Politeness: `robots.txt` Compliance (POLITE-01)

---

### Pitfall 4: Distributed Politeness Multiplication (N Nodes × W Workers Hammering One Host)

**What goes wrong:**
Transitioning CrawlSync from 1 node (up to 20 workers) to `N` distributed worker nodes with node-local `rate.Limiter` and `robots.txt` caches multiplies the request rate against any single domain by `N` (e.g., 10 nodes × 20 workers = 200 uncoordinated requests/sec to one host), getting the crawler's IP range banned or causing a DoS.

**Why it happens:**
Single-node politeness state (`lastRequestTime`, `Crawl-delay`, `robots.txt` cache) lives in process memory. When multiple worker nodes pull URLs from a shared queue (e.g., Redis/Kafka/RabbitMQ) round-robin, URLs for `example.com` land on different nodes simultaneously, and each node thinks it is respecting the 1 req/sec limit locally.

**How to avoid:**
Choose one of two explicit distributed politeness architectures before writing distributed workers:
1. **Domain-Partitioned Routing (Mercator pattern — recommended for CrawlSync):** Route URLs via consistent hashing on `eTLD+1` (or `scheme+host+port`) so *all* URLs for a given domain are owned by exactly one partition/worker node. Politeness, `robots.txt` cache, and rate limiters remain fast and node-local without distributed locks.
2. **Centralized Lease / Distributed Token Bucket:** If workers are stateless and pull from a global queue, enforce per-domain cooldowns in a shared store (e.g., Redis Lua GCRA / `SETNX` lease with TTL = `crawl_delay`) before dispatching or fetching.

**Warning signs:**
- Target servers return `429 Too Many Requests` or `503` immediately after scaling from 1 to 3+ nodes.
- Aggregate request rate per domain in server logs equals `N * configured_rate`.

**Phase to address:**
Distributed Architecture & Frontier Partitioning (DIST-01)

---

### Pitfall 5: "Pop vs. Push" Distributed Deduplication Race & Split-Brain In-Flight Loss

**What goes wrong:**
1. **Duplicate crawl storm:** Distributed workers check/mark a URL as "visited" when they *pop* a task from the queue rather than atomically *when pushing* discovered links, flooding the queue with thousands of duplicate URLs.
2. **Silent URL loss on worker crash:** A worker pops a URL, crashes (OOM/SIGKILL/network partition), and the URL remains stuck in `in_progress` forever—or a short visibility timeout re-delivers the URL while the first worker is still retrying it, causing duplicate execution and conflicting writes.

**Why it happens:**
In single-node CrawlSync, `Controller` calls `URLManager.TrySchedule()` synchronously before pushing to `pendingJobs`, and `activeWorkers` are in the same process. In a distributed setup, network latency tempts developers to defer dedup to workers or omit task leases/heartbeats.

**How to avoid:**
1. **Atomic "Check-and-Insert at Push":** Preserve CrawlSync's `TrySchedule()` semantics in the distributed frontier—URLs must be atomically tested and recorded in the global/partitioned seen-set *before* being enqueued.
2. **Task Leases with Heartbeats & Fencing Tokens:** Every dispatched task must carry a lease TTL (longer than max single fetch timeout, shorter than crash-recovery SLA) and an attempt/epoch ID. Workers extend leases on active retries; expired leases return the URL to `pending` cleanly.
3. **Decouple Checkpoint from Global Coordinator RAM:** Replace CrawlSync's single-node `json.MarshalIndent` full-map snapshot with partitioned/incremental state persistence (DB/WAL/broker offsets) so coordinator memory and disk I/O do not scale `O(N)` on every checkpoint.

**Warning signs:**
- Queue depth grows much faster than unique URL count.
- Crawl never reaches 100% completion after a worker pod restarts (`in_progress > 0` with no active workers).
- Duplicate HTML files or conflicting `completed`/`failed` statuses for the same URL.

**Phase to address:**
Distributed Architecture & Worker Execution (DIST-01)

---

### Pitfall 6: Synchronous Checkpointing & `O(N)` Scans Breaking Under Backoff/Distributed Load

**What goes wrong:**
CrawlSync's existing `Controller.doSaveCheckpoint()` (`json.MarshalIndent` + `fsync` inside `Controller.Run()`) and `URLManager.GetStats()` (`O(N)` map scan per discovered link) already stall the event loop at tens of thousands of URLs. Adding retry metadata, per-domain queues, and higher throughput causes checkpoint intervals and link-extraction loops to freeze the controller for seconds, triggering HTTP API timeouts and missed rate-limit windows.

**Why it happens:**
As noted in `.planning/codebase/CONCERNS.md`, `GetStats()` is called inside `scheduleDiscoveredLinks` for every single extracted link (`O(L * N)` per page), and `doSaveCheckpoint` blocks `Controller.Run()`.

**How to avoid:**
1. **Fix `URLManager.GetStats()` to `O(1)` incremental counters** before adding retry/politeness complexity on top of it.
2. **Offload checkpoint serialization and `fsync` to a background writer goroutine** (take an immutable snapshot at the event-loop boundary; serialize and `fsync` off-loop).
3. **Replace `pendingJobs = pendingJobs[1:]`** with a ring buffer or per-domain queues so popped jobs don't leak backing-array memory.

**Warning signs:**
- Dashboard `/api/stats` and `/api/urls` polls stall during periodic checkpoints.
- CPU spikes to 100% on a single core during link extraction on link-heavy pages (e.g., Wikipedia).

**Phase to address:**
Single-Node Hardening / Pre-Politeness or Rate Limiting Phase

---

## Technical Debt Patterns

| Shortcut | Immediate Benefit | Long-term Cost | When Acceptable |
|----------|-------------------|----------------|-----------------|
| Unbounded `map[string]*rate.Limiter` without TTL/LRU eviction | 10 lines of code for per-domain limiting | Unbounded RAM growth (OOM) on multi-domain crawls | Only for single-domain (`SameDomainOnly: true`) crawls |
| Inline `time.Sleep` retry loop inside `WorkerPool` | No `Controller` or `Checkpoint` changes needed | Pins workers, breaks `Pause()`/`Stop()` responsiveness, loses retry state on crash | Never in production; only throwaway prototypes |
| Hardcoding `Proxy: http.ProxyFromEnvironment` on `http.Transport` | Respects local dev proxies automatically | Bypasses dial-time SSRF IP checks when `HTTP_PROXY` is set | Never when `AllowLocal == false` |
| `www.` stripping in `parser.IsSameDomain` but not in `urlmanager.NormalizeURL` | Quick same-domain check | Schedules and downloads `example.com` and `www.example.com` twice; splits `robots.txt` & rate limiters | Never; fix canonicalization before politeness/distribution |
| Single-session global state in `CrawlerService` | Simple HTTP API without session IDs | Blocks concurrent jobs, multi-node job dispatch, and persistent job history | Acceptable for single-node CLI/UI only; must refactor for `DIST-01` |

## Integration Gotchas

| Integration | Common Mistake | Correct Approach |
|-------------|----------------|------------------|
| `robots.txt` (RFC 9309) | Treating `5xx` as allow-all or `404` as disallow-all; ignoring `Allow` vs `Disallow` longest-match precedence | `4xx` → allow all; `5xx`/network error → temporary disallow all; longest path match wins (`Allow` wins ties); cap body at 500 KiB and cache TTL at 24h |
| `Crawl-delay` + `Retry-After` headers | Ignoring `Retry-After` on `429`/`503` or accepting unbounded `Crawl-delay: 86400` | Parse both integer seconds and HTTP-date `Retry-After`; clamp `Crawl-delay` and `Retry-After` to a configurable ceiling (e.g., 60s) or mark URL deferred/failed |
| `golang.org/x/time/rate` | Initializing `rate.NewLimiter(r, burst)` with `burst > 1` for polite crawling | Use `burst = 1` for strict per-domain spacing, and update limiter rate dynamically when `robots.txt` specifies `Crawl-delay` |
| HTTP 4xx/5xx Responses | Checking only `isHTMLContentType` (current `Fetcher.Fetch` bug) | Classify `2xx` = success, `429`/`503`/timeouts = retryable error, other `4xx`/`5xx` = permanent failure (do not save HTML or extract links) |
| DNS Resolution in Distributed Workers | Relying on OS `net.LookupIP` per request without caching | Use a bounded TTL DNS cache (or local caching resolver) shared with SSRF IP validation to avoid DNS rate-limiting and latency spikes |

## Performance Traps

| Trap | Symptoms | Prevention | When It Breaks |
|------|----------|------------|----------------|
| `O(L * N)` `URLManager.GetStats()` in link scheduling loop | CPU spikes, crawl throughput collapses as URL count grows | Maintain `O(1)` incremental status counters under `mu` | ~10,000+ discovered URLs |
| Synchronous `json.MarshalIndent` + `fsync` in `Controller.Run()` | Event loop freezes every checkpoint interval; `Pause()`/`Stop()` lag | Snapshot in-memory state, serialize & `fsync` on a background goroutine | ~20,000+ URLs or slow disks |
| Flat `data/pages/` directory for saved HTML | Slow file creation, directory listing, and OS inode/NTFS lookup stalls | Shard by URL hash prefix (`data/pages/ab/cd/<hash>.html`) or object store | ~20,000–50,000+ saved files |
| Hot-domain skew in consistent-hashed distributed frontier | 1 worker node at 100% CPU/rate-limit backlog while `N-1` nodes sit idle | Enforce per-domain queue caps/depth limits and allow sub-domain or explicit hot-domain splitting only when politeness allows | Crawling a single massive domain (e.g., Wikipedia) on >2 nodes |
| Uncompressed in-memory `map[string]*URLItem` in distributed coordinator | Coordinator OOMs as frontier grows | Move seen-set and frontier out of coordinator RAM to Redis/Postgres/SQLite/partitioned storage | ~500k–1M+ URLs |

## Security Mistakes

| Mistake | Risk | Prevention |
|---------|------|------------|
| Separate `http.Client` for `robots.txt` without `Fetcher`'s `DialContext` / `CheckRedirect` | SSRF via `robots.txt` HTTP redirects to `127.0.0.1`, `169.254.169.254`, or internal DNS | Construct `robots.txt` client from the exact same SSRF-hardened `Transport` and `CheckRedirect` policy |
| `HTTP_PROXY` env var honored when `AllowLocal == false` | `DialContext` dials the proxy instead of target IP, bypassing SSRF private-IP blocking | Explicitly set `Proxy: nil` on `http.Transport` when `AllowLocal == false` |
| SSRF checks only on Coordinator, not on Distributed Worker nodes | Worker pods in cloud VPCs can be tricked into fetching internal metadata/services via DNS rebinding | Every distributed worker must enforce dial-time IP validation in its own `DialContext` |
| Unauthenticated mutating HTTP endpoints (`POST /api/crawl/*`) exposed in distributed mode | Any network client can start/stop crawls or inject malicious seed URLs | Add bearer-token / mTLS authentication before exposing coordinator or worker RPCs beyond `127.0.0.1` |

## UX Pitfalls

| Pitfall | User Impact | Better Approach |
|---------|-------------|-----------------|
| `MaxDepth == 0` disables depth limit instead of seed-only crawl | Users testing a single-page crawl unexpectedly crawl the entire site | Use explicit `-1` (or `*int` nil) for unlimited depth so `0` cleanly means seed URL only |
| Silently dropping `robots.txt`-disallowed URLs without surfacing a counter | Users think the crawler is broken or missed links when `discovered > completed + failed` | Add a `blocked_by_robots` (or `skipped`) status/counter in `URLManager` and expose it in `/api/stats` and the dashboard |
| Mixing seconds, nanoseconds (`time.Duration`), and milliseconds in HTTP API JSON | API consumers accidentally set 10ns checkpoint intervals instead of 10s | Standardize all JSON API fields to explicit `_ms` or `_seconds` units |

## "Looks Done But Isn't" Checklist

- [ ] **HTTP Error Handling:** `Fetcher.Fetch` rejects `4xx`/`5xx` HTML pages instead of marking them `completed` — verify with `404` and `500` `text/html` tests in `fetcher_test.go` and `controller_test.go`.
- [ ] **`robots.txt` Concurrency:** 20 concurrent workers hitting a fresh domain fire only **1** `/robots.txt` request — verify with `httptest.Server` atomic request counter under `go test -race`.
- [ ] **`robots.txt` 5xx Fail-Closed:** `503` on `/robots.txt` pauses/disallows crawling that host instead of allowing all — verify with unit test.
- [ ] **Rate Limiter Memory Bound:** Multi-domain crawl evicts idle `rate.Limiter` and `robots.txt` entries via TTL/LRU — verify bounded map size in test.
- [ ] **Interruptible Backoff & Politeness:** `Pause()` and `Stop()` complete within milliseconds even when domains have `Crawl-delay: 30` or active backoff retries — verify deterministic pause/stop tests.
- [ ] **Retry State Persistence:** Pausing/checkpointing during an active backoff retry preserves `RetryCount` and `NextRetryAt` across `--resume` — verify recovery test.
- [ ] **Distributed Politeness:** Running 3+ worker nodes against one `httptest.Server` never exceeds the configured per-domain request rate — verify integration test.

## Recovery Strategies

| Pitfall | Recovery Cost | Recovery Steps |
|---------|---------------|----------------|
| IP/ASN banned due to missing `robots.txt` or distributed rate-limit multiplication | MEDIUM | Immediately pause/stop crawl; tighten `Crawl-delay` floor and enable `robots.txt` compliance; wait out origin cooldown; resume from last checkpoint |
| Corrupted stats / polluted `pages/` from 4xx/5xx HTML marked `completed` | LOW | Re-classify or purge non-2xx entries from storage/checkpoint; fix `Fetcher.Fetch` status check and re-crawl failed URLs |
| Stuck `in_progress` URLs after distributed worker crash | LOW | Expire stale worker leases via reaper/visibility timeout and transition `in_progress` → `pending` with incremented attempt count |
| OOM from unbounded per-domain limiters / in-memory `URLManager` | MEDIUM | Restart with `--resume` after enabling LRU/TTL eviction for limiters and externalizing URL frontier/seen-set |

## Pitfall-to-Phase Mapping

| Pitfall | Prevention Phase | Verification |
|---------|------------------|--------------|
| `robots.txt` stampede, 5xx fail-open, SSRF redirect bypass | Single-Node Politeness (`POLITE-01`) | `singleflight` request-count test (`== 1`), RFC 9309 4xx/5xx matrix test, SSRF redirect test under `-race` |
| Event-loop starvation & worker head-of-line blocking | Single-Node Rate Limiting (`POLITE-02`) | Multi-domain test: slow domain (`Crawl-delay: 5s`) does not block fast domain; `Pause()`/`Stop()` latency < 100ms |
| Unbounded limiter/cache memory leak | Single-Node Politeness & Rate Limiting (`POLITE-01`/`02`) | Eviction/LRU unit test verifying bounded map size |
| 4xx/5xx marked `completed`, early exit during backoff, retry storms | Single-Node Resilience (`POLITE-03`) | `404`/`500`/`429`/`503` tests with `Retry-After`, jittered backoff, and checkpoint/resume across pending retries |
| `O(N)` `GetStats()`, sync checkpoint stall, `www.` mismatch, `MaxDepth == 0` | Single-Node Hardening (before `DIST-01`) | Benchmark + `-race` suite with 10k+ URLs |
| Distributed politeness multiplication, pop-vs-push dedup race, lost leases | Distributed Architecture & Workers (`DIST-01`) | Multi-node integration test verifying global per-domain rate limit, zero duplicate fetches, and worker-kill lease recovery |

## Sources

- CrawlSync codebase & concerns audit: `.planning/PROJECT.md`, `.planning/codebase/CONCERNS.md`
- RFC 9309: *Robots Exclusion Protocol* (status code semantics: 4xx allow-all, 5xx temporary disallow, 500 KiB size cap, 24h max cache TTL, 5-redirect limit)
- Go `golang.org/x/sync/singleflight` & `golang.org/x/time/rate` concurrency and memory-eviction patterns
- Distributed crawler architecture (Mercator URL Frontier: front priority queues + back politeness queues, domain-hashed partitioning, atomic push-time deduplication, lease-based fault recovery)

---
*Pitfalls research for: CrawlSync (Polite Single-Node & Distributed Go Web Crawler)*
*Researched: 2026-12-12*
