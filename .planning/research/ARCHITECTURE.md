# Architecture Research

**Domain:** Polite Single-Node Web Crawler evolving into a Distributed Web Crawler (Go)
**Researched:** 2026-12-12
**Confidence:** HIGH (grounded in CrawlSync's mapped codebase and established Mercator/Frontera crawler patterns)

---

## Standard Architecture

### Target Single-Node Polite & Resilient Architecture

The core architectural rule for CrawlSync is preserving `Controller.Run` (`internal/controller/controller.go`) as a **non-blocking, single-owner event loop** while moving per-host politeness scheduling into a dedicated `Frontier` abstraction and keeping network I/O (`robots.txt` fetch + page `GET`) in `WorkerPool` / `Fetcher`.

```
┌──────────────────────────────────────────────────────────────────────────────┐
│                        HTTP API & Service Layer                              │
│  `CrawlerService` (`internal/server/service.go`) / CLI (`cmd/crawlsync`)     │
└──────────────────────────────────────┬───────────────────────────────────────┘
                                       │ controlChan / Start / Stop
                                       ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                     Single-Owner Scheduler (`Controller.Run`)                │
│                                                                              │
│  ┌──────────────────────┐    ┌─────────────────────┐    ┌─────────────────┐  │
│  │   `Frontier`         │    │  `urlmanager`       │    │ `CheckpointMgr` │  │
│  │  (Per-Host Queues,   │◄──►│  (Dedup, Status,    │    │ (Async Snapshot │  │
│  │   Cooldown Min-Heap, │    │   O(1) Counters)    │    │  & Atomic Save) │  │
│  │   Retry-After/Backoff│    └─────────────────────┘    └─────────────────┘  │
│  └──────────┬───────────┘                                                    │
│             │ Ready Job (sendChan = jobsChan when host ready, else nil)      │
└─────────────┼────────────────────────────────────────────────────────────────┘
              ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                     Stateless Execution (`WorkerPool`)                       │
│                                                                              │
│  Job ──► `RobotsCache.IsAllowed` (singleflight + TTL cache, SSRF-safe)       │
│            │ allowed                                                         │
│            ▼                                                                 │
│          `Fetcher.Fetch` (SSRF dialer, 5MB cap, HTTP 2xx/4xx/5xx classify)   │
│            │ 2xx HTML                                                        │
│            ▼                                                                 │
│          `savePageToDisk` ──► `parser.ExtractLinks` ──► `CrawlResult`        │
└──────────────────────────────────────┬───────────────────────────────────────┘
                                       │ resultsChan (buffered)
                                       ▼
                        `Controller.handleCrawlResult`
                 (updates host cooldown, retries or marks state)
```

### Target Distributed Architecture Evolution

Because `WorkerPool` + `Fetcher` + `Parser` never mutate `pendingJobs` or `URLManager` directly, CrawlSync can evolve into a distributed crawler by replacing the in-process `Frontier` and `URLManager` implementations behind interfaces—without rewriting worker fetch/parse logic.

```
┌──────────────────────────────────────────────────────────────────────────────┐
│                      Control & Observability Plane                           │
│  API Gateway / Dashboard (`internal/server`) ──► Distributed Job Registry    │
└──────────────────────────────────────┬───────────────────────────────────────┘
                                       │
                                       ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                  Coordinator / Partitioned Frontier Tier                     │
│                                                                              │
│  Consistent Hash: `hash(host) % NumShards`                                   │
│  ┌─────────────────────────┐          ┌─────────────────────────┐            │
│  │  Frontier Shard 0       │          │  Frontier Shard N       │            │
│  │  - Per-Host Back-Queues │          │  - Per-Host Back-Queues │            │
│  │  - Host Cooldown Heap   │          │  - Host Cooldown Heap   │            │
│  │  - Seen-Set / Dedup     │          │  - Seen-Set / Dedup     │            │
│  └───────────┬─────────────┘          └───────────┬─────────────┘            │
│              │ Lease Job (gRPC / Queue)           │                          │
└──────────────┼────────────────────────────────────┼──────────────────────────┘
               ▼                                    ▼
┌──────────────────────────────────────────────────────────────────────────────┐
│                      Stateless Worker Nodes (1..M)                           │
│                                                                              │
│  ┌───────────────────┐   ┌───────────────────┐   ┌───────────────────┐       │
│  │ Worker Node A     │   │ Worker Node B     │   │ Shared Infra      │       │
│  │ - WorkerPool      │   │ - WorkerPool      │   │ - Redis (Robots   │       │
│  │ - Fetcher (SSRF)  │   │ - Fetcher (SSRF)  │   │   Cache + Leases) │       │
│  │ - Parser          │   │ - Parser          │   │ - S3/Obj Storage  │       │
│  └───────────────────┘   └───────────────────┘   └───────────────────┘       │
└──────────────────────────────────────────────────────────────────────────────┘
```

### Component Responsibilities

| Component | Responsibility | Single-Node Implementation | Distributed Evolution |
|-----------|----------------|----------------------------|-----------------------|
| `Controller` (`internal/controller`) | Single-owner event loop; multiplexes `Frontier`, `resultsChan`, `controlChan`, and `politenessTimer` | In-process CSP loop (`controller.go`) | Becomes Coordinator Shard or per-node Worker Agent loop |
| `Frontier` (`internal/controller/frontier.go` — new) | Per-host queues, `nextAllowedAt` cooldown heap, retry/backoff scheduling, host concurrency cap | In-memory `HostFrontier` owned exclusively by `Controller.Run` | Partitioned by `hash(host)` across Coordinator shards or Redis Sorted Sets |
| `RobotsCache` (`internal/fetcher/robots.go` — new) | Fetches, parses, and caches `/robots.txt` (`Allow`, `Disallow`, `Crawl-delay`) with `singleflight` | In-memory `sync.RWMutex` map + TTL, using `Fetcher`'s SSRF-safe client | Backed by Redis/shared cache so workers share `robots.txt` rules per host |
| `Fetcher` (`internal/fetcher/fetcher.go`) | SSRF-safe HTTP `GET`, proxy/redirect validation, status classification (`2xx` vs retryable `429`/`5xx` vs permanent `4xx`) | `http.Client` with custom `DialContext` and `Retry-After` parsing | Unchanged; remains stateless on worker nodes |
| `WorkerPool` (`internal/controller/worker.go`) | Executes `RobotsCache` check, `Fetcher.Fetch`, disk/object write, and `parser.ExtractLinks` | Fixed goroutine pool (`1–20`+ workers) | Pulls leased jobs from Coordinator/Broker instead of local `jobsChan` |
| `urlmanager.Manager` (`internal/urlmanager`) | Canonical URL normalization, atomic `TrySchedule()` deduplication, status tracking, stats | In-memory `sync.RWMutex` map + `O(1)` counters | Backed by PostgreSQL / sharded Redis / Bloom filter + metadata DB |
| `CheckpointManager` (`internal/state`) | Crash-consistent state persistence | Async snapshot writer + atomic `.tmp` + `fsync` + `os.Rename` | Replaced by durable Frontier/DB state + lease visibility timeouts |

---

## Recommended Project Structure

```
CrawlSync/
├── cmd/crawlsync/
│   └── main.go                     # CLI / server bootstrap
├── internal/
│   ├── controller/
│   │   ├── controller.go           # Single-owner CSP loop + politenessTimer select
│   │   ├── frontier.go             # NEW: Per-host queues, cooldown heap, retry scheduling
│   │   ├── worker.go               # Stateless worker execution (robots -> fetch -> save -> parse)
│   │   └── backoff.go              # NEW: Exponential backoff + full jitter + Retry-After parser
│   ├── fetcher/
│   │   ├── fetcher.go              # SSRF-safe HTTP client + status classification (2xx/4xx/5xx)
│   │   └── robots.go               # NEW: robots.txt parser, TTL cache, singleflight fetch
│   ├── parser/
│   │   └── links.go                # Streaming HTML link extraction (+ <base href> fix)
│   ├── urlmanager/
│   │   ├── manager.go              # Thread-safe URL state, O(1) counters, sequence index
│   │   └── normalize.go            # RFC 3986 normalization (+ consistent www. policy)
│   ├── state/
│   │   ├── checkpoint.go           # Atomic checkpoint writer
│   │   └── recovery.go             # Untrusted recovery validation (+ DNS cache, IPv6 fix)
│   └── server/
│       ├── service.go              # CrawlerService lifecycle monitor
│       ├── handlers.go             # REST API endpoints
│       └── models.go               # DTOs
└── web/                            # Embedded SPA dashboard
```

### Structure Rationale

- **Politeness scheduling in `internal/controller/frontier.go`, not `internal/fetcher`:** Sleeping inside `Fetcher` or `WorkerPool` blocks worker goroutines and prevents immediate `Pause()`/`Stop()`. Keeping per-host cooldowns in `Frontier` inside `Controller.Run` means workers are only dispatched *ready* jobs.
- **`robots.txt` in `internal/fetcher/robots.go`:** `robots.txt` fetching is network I/O and must inherit `Fetcher`'s dial-time SSRF protection, `User-Agent`, and timeout configuration. Keeping it in `internal/fetcher` avoids circular imports (`controller` -> `fetcher`, never `fetcher` -> `controller`).
- **Acyclic Dependency Graph Preserved:** `server` -> `controller` -> `{fetcher, parser, state, urlmanager}`; `state` -> `{parser, urlmanager}`.

---

## Architectural Patterns

### Pattern 1: Non-Blocking Per-Host Politeness Frontier (Mercator Back-Queues)

**What:** Instead of a single flat `pendingJobs []Job` slice in `Controller.Run`, `Frontier` groups pending jobs by `host` (`url.Hostname()`). Each host maintains its own FIFO queue, `inFlight` count, `crawlDelay`, and `nextAllowedAt` timestamp. A min-heap ordered by `nextAllowedAt` tracks cooling-down hosts.

**When to use:** Always for polite crawling with >1 worker, and directly transferable to distributed host-partitioned queues.

**Trade-offs:**
- (+) Workers never sleep on rate limits; if `hostA.com` is in cooldown, workers immediately crawl `hostB.com`.
- (+) `Controller.Run` remains 100% responsive to `Pause()`, `Resume()`, `Stop()`, and `resultsChan`.
- (-) Slightly more complex than a flat slice (~150 lines in `frontier.go`).

**Example:**
```go
// Inside Controller.Run event loop (single-owner, lock-free):
var sendChan chan<- Job
var nextJob Job
var hasReady bool

if !paused {
    nextJob, hasReady = frontier.PeekReady(time.Now())
    if hasReady {
        sendChan = jobsChan
    } else if wakeAt, waiting := frontier.NextWakeTime(); waiting {
        resetTimer(politenessTimer, time.Until(wakeAt))
    }
}

select {
case sendChan <- nextJob:
    frontier.PopDispatched(nextJob)
    urlManager.MarkInProgress(nextJob.URL)
case res := <-resultsChan:
    c.handleCrawlResult(res) // updates frontier.RecordCompletion(host, res.CrawlDelay, res.RetryAfter)
case <-politenessTimer.C:
    // Loop re-evaluates frontier.PeekReady(time.Now())
case req := <-controlChan:
    // Pause/Resume/Stop/Checkpoint remain instantaneous
}
```

### Pattern 2: Singleflight `robots.txt` Cache with Fail-Open/Fail-Closed Policy

**What:** Workers call `robotsCache.Check(ctx, targetURL)` before `Fetcher.Fetch`. `RobotsCache` stores parsed rules per `scheme://host:port` with a TTL (e.g., 24h). Concurrent workers hitting the same uncached host coalesce onto a single `/robots.txt` HTTP fetch via per-host flight deduplication.

**When to use:** Whenever multiple workers can concurrently encounter a new host.

**Trade-offs:**
- (+) Prevents thundering-herd `/robots.txt` requests on crawl start.
- (+) Reuses `Fetcher`'s SSRF-safe `http.Client` (no separate unguarded HTTP client).
- (-) Requires explicit status policy: `404` = allow all; `5xx`/timeout = configurable (default fail-open with conservative default `Crawl-delay`, or retry); `401`/`403` on `robots.txt` = disallow all per RFC 9309.

### Pattern 3: Status Classification & Scheduler-Driven Exponential Backoff

**What:** `Fetcher.Fetch` inspects `resp.StatusCode` before reading/saving the body:
- `200–299`: Success (check `Content-Type`, read up to 5 MB).
- `429`, `500`, `502`, `503`, `504`, network timeouts: Return a `FetchError{Retryable: true, RetryAfter: ...}`.
- `400`, `401`, `403`, `404`, `410`, SSRF blocks, non-HTML: Return `FetchError{Retryable: false}`.

`Controller.handleCrawlResult` checks `res.Retryable && job.Attempt < maxRetries`. If true, it re-enqueues `Job{URL, Depth, Attempt: job.Attempt + 1}` into `Frontier` with `backoff = min(maxBackoff, base * 2^attempt) + jitter` (or `res.RetryAfter` if larger).

**When to use:** All HTTP fetches, single-node and distributed.

**Trade-offs:**
- (+) Prevents 404/500 HTML error pages from polluting `data/pages/` or being marked `completed`.
- (+) Prevents worker starvation during long `429 Retry-After` windows.
- (-) Must handle `MaxPages` accounting carefully: a retrying URL is still `in_progress` (or `pending`), not `failed`, until retries are exhausted.

---

## Data Flow

### Single-Node Polite Crawl Flow

```
[Frontier (Host Queues)]
    │ 1. Host ready (now >= nextAllowedAt && inFlight == 0)
    ▼
[Controller.Run] ──(jobsChan)──► [WorkerPool.runWorker]
                                     │ 2. RobotsCache.Check(url)
                                     │    (cache miss -> SSRF-safe GET /robots.txt)
                                     ▼
                                 [Fetcher.Fetch]
                                     │ 3. HTTP GET + Status Classification
                                     ├── 2xx HTML ──► savePageToDisk ──► ExtractLinks
                                     ├── 429/5xx  ──► RetryableError(RetryAfter)
                                     └── 4xx/SSRF ──► PermanentError
                                     │
[Controller.handleCrawlResult] ◄─(resultsChan)─┘
    │
    ├─ 2xx: MarkCompleted, Frontier.RecordSuccess(host, crawlDelay), TrySchedule(newLinks)
    ├─ Retryable & Attempt < MaxRetries: Frontier.ScheduleRetry(job, backoff)
    └─ Permanent or Retries Exhausted: MarkFailed, Frontier.RecordFailure(host)
```

### Distributed Evolution Data Flow (Phase 2+ / `DIST-01`)

1. **Link Discovery -> Partitioned Frontier:** When a worker extracts links, it normalizes them and routes `(URL, Depth)` to the Frontier shard owning `hash(host) % NumShards`.
2. **Lease & Politeness:** The owning Frontier shard enforces per-host `nextAllowedAt` and `Crawl-delay`, leasing ready jobs to stateless workers with a visibility timeout (`leaseDuration`).
3. **Shared `robots.txt` & Storage:** Workers check a shared Redis `RobotsCache` (falling back to SSRF-safe fetch on miss), write HTML payloads to hash-sharded object storage (S3/MinIO), and report `CrawlResult` (status, `CrawlDelay`, discovered links) back to the owning Frontier shard.
4. **Crash Recovery:** If a worker dies mid-fetch, the Frontier shard's lease timer expires and re-queues the URL automatically—replacing single-node `checkpoint.json` polling.

---

## Scaling Considerations

| Scale | Architecture Adjustments |
|-------|--------------------------|
| **Single-Node Polite** (1–50 workers, <100K URLs) | In-memory `HostFrontier` + `RobotsCache` in `Controller`/`Fetcher`; fix `O(N)` `URLManager.GetStats()` counters; move `CheckpointManager` serialization/fsync to a background writer goroutine. |
| **Single-Node High-Volume** (100K–5M URLs) | Swap `URLManager` in-memory map for embedded KV/SQLite (e.g., BoltDB/SQLite) and shard `data/pages/` into hash-prefix subdirectories (`data/pages/ab/cd/`). |
| **Distributed Multi-Node** (5M+ URLs, multi-IP) | Extract `Frontier` and `URLManager` into consistent-hashed Coordinator shards (or Redis + PostgreSQL); workers become stateless binaries pulling leases over gRPC/NATS/Redis; store pages in S3-compatible object storage. |

### Scaling Priorities

1. **First bottleneck (Immediate):** `URLManager.GetStats()` `O(N)` full-map scan called per discovered link (`O(L * N)` per page) and synchronous `CheckpointManager.Save()` blocking `Controller.Run`. Fix both during single-node hardening.
2. **Second bottleneck (Multi-Node):** Single-node `in-memory map` RAM ceiling and flat `data/pages/` directory limits. Fix by introducing `Frontier` and `URLStore` interfaces before distributed implementation.

---

## Anti-Patterns

### Anti-Pattern 1: Sleeping Inside Workers or `Fetcher.Fetch` for Rate Limits / Backoff
**What people do:** Put `time.Sleep(crawlDelay)` or retry loops with `time.Sleep` inside `WorkerPool.runWorker` or `Fetcher.Fetch`.
**Why it's wrong:** Exhausts the fixed worker pool on a single slow/rate-limited domain, breaks instant `Pause()`/`Stop()` responsiveness, and creates a pattern that cannot translate to stateless distributed workers.
**Do this instead:** Return `CrawlDelay` / `RetryAfter` in `CrawlResult` and let `Controller`'s `Frontier` defer the host using `politenessTimer`.

### Anti-Pattern 2: Blocking `Controller.Run` on `robots.txt` Network I/O
**What people do:** Call `http.Get(host + "/robots.txt")` inside `Controller.scheduleDiscoveredLinks` before pushing to `pendingJobs`.
**Why it's wrong:** Halts the entire single-owner event loop (pausing all other hosts, `resultsChan` draining, and `controlChan` commands) for up to `RequestTimeout` (10s) on every new domain.
**Do this instead:** Perform `RobotsCache` lookup/fetch inside `WorkerPool` using `Fetcher`'s SSRF-safe client and singleflight deduplication.

### Anti-Pattern 3: Global Queue Without Host Partitioning in Distributed Mode
**What people do:** Push all URLs into one shared RabbitMQ/Kafka topic and let N worker nodes pull randomly.
**Why it's wrong:** Multiple worker nodes will simultaneously hit the same host, violating `Crawl-delay` and triggering IP bans unless you add expensive distributed locks on every single request.
**Do this instead:** Partition by `hash(host)` so each host has a single owning Frontier queue/shard enforcing politeness locally.

---

## Suggested Build Order (Roadmap Dependencies)

1. **Phase A — Fetcher Correctness & Security Hardening (`internal/fetcher`, `internal/state`):**
   - Classify HTTP status codes (`2xx` vs retryable `429`/`5xx` vs permanent `4xx`) in `Fetcher.Fetch`.
   - Fix SSRF proxy bypass (`Proxy: nil` when `!AllowLocal`), redirect hostname resolution, and `ValidateForRecovery` IPv6 parsing.
   - *Why first:* Prevents garbage 404/500 pages from entering the pipeline and secures the transport before adding `robots.txt` fetches.
2. **Phase B — `robots.txt` Compliance (`internal/fetcher/robots.go`, `internal/controller/worker.go`):**
   - Implement RFC 9309 `robots.txt` parser (`Allow`, `Disallow`, `Crawl-delay`), TTL cache, and per-host `singleflight` using `Fetcher`'s SSRF-safe client.
   - Wire into `WorkerPool` before page `GET`; propagate `CrawlDelay` and `ErrDisallowedByRobots` in `CrawlResult`.
   - *Why second:* Depends on Phase A's SSRF-safe `Fetcher` and status classification (`404` vs `403` vs `5xx` on `/robots.txt`).
3. **Phase C — Per-Host Politeness `Frontier` & Retry/Backoff (`internal/controller/frontier.go`, `backoff.go`):**
   - Implement `HostFrontier` (per-host queues + cooldown min-heap) and `politenessTimer` in `Controller.Run`.
   - Implement exponential backoff with jitter + `Retry-After` rescheduling in `Controller.handleCrawlResult`.
   - Fix `URLManager` `O(1)` incremental counters and async checkpoint writing so `Controller.Run` stays fast.
   - *Why third:* Consumes `CrawlDelay` from Phase B and `RetryableError`/`RetryAfter` from Phase A.
4. **Phase D — Interface Extraction & Distributed Crawling (`DIST-01`):**
   - Extract `Frontier` and `URLStore` interfaces from `Controller` and `URLManager`; add hash-sharded storage.
   - Implement Coordinator (host-partitioned Frontier + shared `RobotsCache`) and stateless Worker binary.
   - *Why last:* Builds directly on the verified polite single-node `WorkerPool` + `Fetcher` + `Frontier` boundaries.

---

## Sources

- CrawlSync Codebase Architecture & Concerns: `.planning/codebase/ARCHITECTURE.md`, `.planning/codebase/CONCERNS.md`
- CrawlSync Project Context: `.planning/PROJECT.md`
- Mercator / IRLbot Host-Partitioned Frontier & Back-Queue Politeness Pattern (standard distributed crawler architecture)
- RFC 9309: Robots Exclusion Protocol (status code handling: 2xx, 4xx, 5xx)

---
*Architecture research for: CrawlSync (Polite Single-Node & Distributed Web Crawler)*
*Researched: 2026-12-12*
