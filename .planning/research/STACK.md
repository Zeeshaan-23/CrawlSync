# Stack Research

**Domain:** Polite Single-Node & Distributed Web Crawling in Go (`crawlsync`, Go `1.27.3`)
**Researched:** 2026-12-12
**Confidence:** HIGH (verified against `pkg.go.dev` module versions and Go `1.27.3` / `1.22+` stdlib)

## Recommended Stack

CrawlSync's stack is split into two incremental tiers matching the project roadmap:
1. **Tier 1 (Single-Node Politeness & Resilience):** Minimal, race-free additions to the existing stdlib + `golang.org/x/net` core (`robots.txt`, per-domain rate limiting, HTTP status classification, and jittered exponential backoff).
2. **Tier 2 (Distributed Crawling):** Go-native distributed primitives for domain-sharded crawling, durable work queues, and shared deduplication without JVM operational overhead.

### Core Technologies

| Technology | Version | Purpose | Why Recommended |
|------------|---------|---------|-----------------|
| `github.com/temoto/robotstxt` | `v1.1.2` | `robots.txt` parsing & path matching | De facto Go standard for `robots.txt`. Unlike strict RFC 9309-only parsers that drop unofficial directives, it natively parses **`Crawl-delay`** and `Sitemap` alongside `Allow`/`Disallow` wildcard rules and Google-style HTTP status fallbacks (`2xx` parse, `4xx` allow-all, `5xx` disallow-all). |
| `golang.org/x/time/rate` | `v0.16.0` | Per-domain token-bucket rate limiting | Official Go extended-stdlib package. `limiter.Wait(ctx)` respects `context.Context` cancellation (critical for CrawlSync's Pause/Shutdown gating) and avoids blocking other domains under a shared mutex. |
| Go stdlib (`net/http`, `math/rand/v2`, `time`) | Go `1.27.3` | HTTP status classification & jittered backoff | Zero-dependency retry/backoff loop integrated directly with CrawlSync's worker/scheduler state machine, `Retry-After` header parsing (`strconv.Atoi` / `http.ParseTime`), and `context.Context` cancellation. |
| `github.com/nats-io/nats.go` (NATS JetStream) | `v1.56.0` | Distributed work queue & event backbone (Tier 2) | Single Go binary server with zero JVM/ZooKeeper dependencies. JetStream provides durable URL work queues with explicit `Ack()`/`Nak()` redelivery on worker crash, plus built-in Key-Value buckets for lightweight cluster state. |
| `google.golang.org/grpc` | `v1.85.0` | Internal coordinator/worker control plane (Tier 2) | Strongly typed Protobuf contracts for worker registration, bidirectional heartbeats, topology/hash-ring updates, and graceful drain signals—superior to ad-hoc JSON polling for internal node-to-node RPC. |
| `github.com/redis/go-redis/v9` | `v9.24.1` | Shared URL frontier & exact/approximate dedup (Tier 2) | Industry-standard Go Redis client. Supports Sorted Sets (`ZSET`) for politeness-scheduled URL frontiers (`score = next_eligible_timestamp`) and `SET`/RedisBloom for cluster-wide URL deduplication. |

### Supporting Libraries

| Library | Version | Purpose | When to Use |
|---------|---------|---------|-------------|
| `github.com/cenkalti/backoff/v5` | `v5.0.3` | Standalone exponential backoff policy | Use if retry logic is extracted into a reusable package and you want battle-tested `ExponentialBackOff` + `backoff.Permanent(err)` + `backoff.Retry(ctx, ...)` instead of a hand-rolled `math/rand/v2` full-jitter loop. |
| `github.com/buraksezer/consistent` | `v1.1.0` | Consistent hashing ring (Tier 2) | Use in a **domain-sharded** distributed architecture to route all URLs for a given host to the same crawler node—keeping `robots.txt` caches and `rate.Limiter` instances local to one node without cross-node Redis rate-limit roundtrips. |
| `github.com/bits-and-blooms/bloom/v3` | `v3.7.1` | Memory-bounded Bloom filter (Tier 2) | Use when the seen-URL set outgrows in-memory `map[string]struct{}` capacity (millions+ of URLs) and a small false-positive rate is acceptable before hitting Redis/disk. |
| `go.etcd.io/etcd/client/v3` | `v3.7.x` | Coordinator leader election & membership (Tier 2) | Use **only** if deploying a multi-coordinator HA control plane requiring Raft-backed leader election and watchable node membership. Do **not** use for URL frontiers or seen-URL storage. |

### Development Tools

| Tool | Purpose | Notes |
|------|---------|-------|
| `go test -count=1 -race ./...` | Race-free concurrency verification | Mandatory gate for all per-domain limiter maps, `robots.txt` cache, and retry state changes. |
| `buf` / `protoc-gen-go` + `protoc-gen-go-grpc` | Protobuf codegen (Tier 2) | Required only when introducing gRPC control-plane `.proto` definitions. |
| `docker compose` | Local distributed cluster testing (Tier 2) | Spin up NATS JetStream, Redis, and multi-node `crawlsync` workers locally for integration/fault-injection tests. |

## Installation

```bash
# Tier 1: Single-Node Politeness & Resilience (immediate)
go get github.com/temoto/robotstxt@v1.1.2
go get golang.org/x/time@v0.16.0

# Optional Tier 1 (if not using stdlib math/rand/v2 backoff loop)
go get github.com/cenkalti/backoff/v5@v5.0.3

# Tier 2: Distributed Crawling (install when starting distributed phase)
go get github.com/nats-io/nats.go@v1.56.0
go get google.golang.org/grpc@v1.85.0
go get github.com/redis/go-redis/v9@v9.24.1
go get github.com/buraksezer/consistent@v1.1.0
```

## Alternatives Considered

| Recommended | Alternative | When to Use Alternative |
|-------------|-------------|-------------------------|
| `github.com/temoto/robotstxt` | `github.com/0x51-dev/robots` (strict RFC 9309) | Use strict RFC 9309 parser only if you have no need for `Crawl-delay` or parse `Crawl-delay` with a separate header/line pre-pass. For general web crawling, `temoto/robotstxt` is more practical. |
| `golang.org/x/time/rate` + stdlib retry | `github.com/hashicorp/go-retryablehttp` | Use `go-retryablehttp` for simple REST API clients where opaque retry middleware is fine. **Avoid** in CrawlSync because it hides retry attempts from controller telemetry, ignores pause gating, and cannot reschedule URLs back into a priority frontier. |
| NATS JetStream (`nats.go`) | Apache Kafka (`segmentio/kafka-go` / `franz-go`) | Use Kafka only if your organization already operates Kafka and needs multi-day log replay for downstream analytics pipelines. For CrawlSync's Go-native frontier/work queue, NATS JetStream is far simpler to embed and operate. |
| gRPC (`google.golang.org/grpc`) | `connectrpc.com/connect` or HTTP/JSON | Keep HTTP/JSON (`net/http` `ServeMux`) for the external REST dashboard API (`internal/server/`). Use ConnectRPC if you want HTTP/1.1+gRPC dual compatibility; use standard gRPC for pure internal Go worker-to-coordinator streaming. |
| Consistent Hashing (`buraksezer/consistent`) + local limiters | Centralized Redis rate limiting (`INCR`+`EXPIRE`) | Use centralized Redis rate limiting only if workers are completely stateless and any worker can fetch any domain. Consistent hashing avoids a Redis network roundtrip on every single HTTP request. |

## What NOT to Use

| Avoid | Why | Use Instead |
|-------|-----|-------------|
| `hashicorp/go-retryablehttp` | Wraps `net/http.Client` opaquely; bypasses CrawlSync's Pause/Resume `nil`-channel responsiveness, hides per-attempt error classification from stats/dashboard, and blocks a worker goroutine during long `Retry-After` waits instead of re-queueing. | Explicit status classifier in `Fetcher` + `math/rand/v2` backoff (or `cenkalti/backoff/v5`) + frontier re-scheduling for long `Retry-After` delays. |
| `time.Sleep` inside `sync.Mutex` for rate limiting | Serializes all domains behind a single lock and ignores `context.Context` cancellation during Pause/Shutdown. | Per-host `*rate.Limiter` (`golang.org/x/time/rate`) with `Wait(ctx)` and lock-free waiting after token reservation. |
| Unbounded `map[string]*rate.Limiter` / `robots.txt` cache | Broad crawls across thousands of hosts will leak memory indefinitely without eviction. | Bounded LRU or TTL-evicted map (e.g., periodic sweep or fixed-size ring/LRU) for both `robots.txt` entries and per-host limiters. |
| Apache Kafka + ZooKeeper | Heavy JVM footprint, complex partition rebalancing, and high operational overhead for a Go binary project. | `github.com/nats-io/nats.go` (NATS JetStream) — single Go binary, sub-millisecond dispatch, native Go client. |
| `etcd` as a URL frontier or dedup store | Raft consensus is built for small cluster metadata (< few GB), not high-churn URL queues or millions of seen-URL keys; write amplification will stall the cluster. | Redis (`ZSET` frontier + `SET`/Bloom dedup) or Consistent Hashing + NATS JetStream. |

## Stack Patterns by Variant

**If completing Single-Node Politeness & Resilience (Immediate Next Phases):**
- Add `github.com/temoto/robotstxt` (`internal/fetcher/robots.go`) with bounded TTL cache and `Crawl-delay` extraction.
- Add `golang.org/x/time/rate` per-domain limiter registry (`internal/fetcher/ratelimit.go` or `internal/controller/`) enforcing `max(defaultRate, 1/CrawlDelay)`.
- Keep retry/backoff in Go stdlib (`math/rand/v2` full jitter + `Retry-After` parsing) or `cenkalti/backoff/v5` so retries remain visible to `CrawlerStats` and respect `ctx.Done()`.

**If scaling to Distributed Crawling (Tier 2 — Domain-Sharded / Coordinator+Workers):**
- **Recommended topology:** Coordinator (or NATS JetStream + Consistent Hash Ring) assigns each domain to a specific worker node (`buraksezer/consistent`), keeping `robots.txt` cache and `rate.Limiter` local to the owning node, while `redis/go-redis/v9` (or NATS KV + Bloom filter) provides durable global dedup and checkpointed frontier state, and `google.golang.org/grpc` handles node registration/heartbeats.
- Keep `internal/server/` HTTP/JSON + embedded `web/` dashboard as the unified external control/monitoring UI on the coordinator.

## Version Compatibility

| Package A | Compatible With | Notes |
|-----------|-----------------|-------|
| `golang.org/x/time@v0.16.0` | Go `1.27.3` (`1.22+`) | Pure stdlib dependency; zero transitive bloat. |
| `github.com/temoto/robotstxt@v1.1.2` | Go `1.27.3` (`1.18+`) | Pure Go, no external runtime dependencies; safe under `-race` when cached `RobotsData` is read-only after parse. |
| `github.com/cenkalti/backoff/v5@v5.0.3` | Go `1.27.3` (`1.21+`) | `v5` changed `Retry` signature to take `context.Context` directly (`backoff.Retry(ctx, operation, ...)`), replacing `v4`'s `backoff.WithContext`. |
| `github.com/nats-io/nats.go@v1.56.0` | NATS Server `2.10+` | Use the `jetstream` subpackage (`github.com/nats-io/nats.go/jetstream`) for the modern JetStream API rather than legacy `js` context. |

## Sources

- `pkg.go.dev/github.com/temoto/robotstxt` (`v1.1.2`) — `Crawl-delay`, `FindGroup`, `FromResponse` status fallback behavior (HIGH confidence)
- `pkg.go.dev/golang.org/x/time/rate` (`v0.16.0`) — Context-aware token bucket rate limiter (HIGH confidence)
- `pkg.go.dev/github.com/cenkalti/backoff/v5` (`v5.0.3`) — Context-native exponential backoff with jitter (HIGH confidence)
- `pkg.go.dev/github.com/nats-io/nats.go` (`v1.56.0`) — NATS JetStream Go client (HIGH confidence)
- `pkg.go.dev/google.golang.org/grpc` (`v1.85.0`) — Go gRPC runtime (HIGH confidence)
- `pkg.go.dev/github.com/redis/go-redis/v9` (`v9.24.1`) — Go Redis client (HIGH confidence)
- `pkg.go.dev/github.com/buraksezer/consistent` (`v1.1.0`) — Consistent hashing with bounded loads (HIGH confidence)
- `pkg.go.dev/github.com/bits-and-blooms/bloom/v3` (`v3.7.1`) — Go Bloom filter (HIGH confidence)

---
*Stack research for: CrawlSync (Go Polite Single-Node & Distributed Web Crawler)*
*Researched: 2026-12-12*
