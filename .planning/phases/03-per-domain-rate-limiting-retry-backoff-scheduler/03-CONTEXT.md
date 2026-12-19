# Phase 3: Per-Domain Rate Limiting & Retry/Backoff Scheduler - Context

**Gathered:** 2026-12-16
**Status:** Ready for planning

<domain>
## Phase Boundary

Deliver `SCHED-01`, `SCHED-02`, and `SCHED-03`:
1. Replace `Controller.Run`'s flat `pendingJobs` slice with a single-owner non-blocking `HostFrontier` scheduler (per-host FIFO queues, round-robin ready host selection, cooldown tracking, and `politenessTimer`) so slow, rate-limited, or backing-off domains never block unrelated domains or `Pause()`/`Stop()` responsiveness.
2. Enforce per-domain token-bucket rate limiting (`golang.org/x/time/rate`) across concurrent workers (`1–20`) with a polite default spacing (`500 ms` / `2 req/s`), `Crawl-delay` composition (`max(userDelay, crawlDelay)`), and a small per-host burst allowance (`2` or `min(workers, 3)`).
3. Classify transient network timeouts alongside HTTP `429` and `5xx` as retryable, implement `Retry-After` honoring (delta-seconds and HTTP-date) plus capped full-jitter exponential backoff (`1s` base, `60s` cap), add the 5th `URLStatus` (`"retrying"`), and persist retry state (`RetryCount`, `NextRetryAt`, pacing config) safely across `Pause()`/`Resume()` and checkpoint recovery.
4. Expose configuration and observability cleanly across CLI flags, REST DTOs, checkpoint recovery, dashboard UI (`web/`), and `testsite/server.py` + `scripts/run_e2e_mock.py` E2E verification.

Out of scope for Phase 3: Distributed storage/frontier interface extraction & page directory sharding (`PREP-01`, `PREP-02` in Phase 4), `O(1)` incremental `URLManager.GetStats()` (`PERF-01` in `v2`), async background checkpoint writer (`PERF-02` in `v2`), and adaptive latency circuit breakers (`v2`).

</domain>

<decisions>
## Implementation Decisions

### Per-Domain Rate Defaults & Configuration (`SCHED-02`)
- **D-01:** Default per-domain pacing is **500 ms** (`2 req/s`) when `robots.txt` does not specify a `Crawl-delay`, with `0` explicitly disabling user pacing (`unthrottled`). This keeps external crawling (and downstream Phase 6 exports) polite by default while allowing local benchmarks and bulk CI tests to pass an explicit `0` override.
- **D-02:** Express and expose the pacing setting as a delay duration (`-domain-delay` CLI flag defaulting to `500ms`, `domain_delay_ms` pointer/integer field on `StartCrawlRequestDTO` and status/session DTOs, `DomainDelay` / `domainDelayMs` in `CheckpointConfig`). Persist it in checkpoints alongside existing `Config` fields (`omitempty` for legacy v1 checkpoint backward compatibility).
- **D-03:** When `RespectRobots` is enabled and `RobotsCache` returns a `CrawlDelay > 0` (already capped at `30s` by Phase 2), compute the host's effective minimum spacing as **`max(userDelay, crawlDelay)`**. When `-ignore-robots` (`respect_robots: false`) is active, ignore `Crawl-delay` and honor `userDelay` alone (so `0` with `-ignore-robots` runs unthrottled).
- **D-04:** Configure each host's `golang.org/x/time/rate` limiter with a **small burst allowance** (`2`, or `min(workers, 3)`) rather than strict `burst = 1`, permitting brief initial/post-idle bursts across workers while regulating steady-state frequency at `1 / effectiveDelay`.

### Retry Policy, Backoff Bounds & URL Status (`SCHED-03`)
- **D-05:** Retain Phase 1's HTTP retry classification (**`429` and all `5xx` `500–599`** set `Retryable = true`) and extend `Fetcher.Fetch` so transient network/timeout errors (e.g., `net.Error` timeouts, connection resets/EOFs) also set `Retryable = true`, while **never** retrying `errSSRFBlocked`, request-construction failures, invalid schemes/hosts, or parent `context.Canceled`.
- **D-06:** Default retry budget is **`max_retries = 3`**, configurable via **`-max-retries`** CLI flag (`0` = disable automatic retries), **`max_retries`** on `StartCrawlRequestDTO` and status/session DTOs, and **`maxRetries`** on `CheckpointConfig` (`omitempty` backward compatible).
- **D-07:** Use **full-jitter exponential backoff** with **`base = 1s`** and **`max_backoff = 60s`** (`rand[0, min(60s, 1s * 2^attempt)]`), and parse HTTP `Retry-After` (delta-seconds or HTTP-date) in `Fetcher.Fetch`. If a server returns **`Retry-After > 60s`**, do **not** silently truncate the wait—mark the URL `StatusFailed` immediately (`Retry-After exceeds max backoff`) so protocol expectations are never under-waited.
- **D-08:** Add a **5th `URLStatus`: `StatusRetrying` (`"retrying"`)** to distinguish URLs waiting in retry backoff from fresh `StatusPending` URLs — **Reversibility:** `costly` — adds a status enum value across `urlmanager.URLStatus`, `URLManager.Stats` / `handlers_url.go` `validStatuses`, `state.ValidateForRecovery`, checkpoint serialization, and `web/` dashboard filters/charts/badges. Add `RetryCount int` (`retry_count`) and `NextRetryAt *time.Time` (`next_retry_at,omitempty`) on `URLItem`. Transition to `StatusFailed` only once retries exhaust (`RetryCount >= maxRetries`) or an unretryable error / excessive `Retry-After` occurs.

### HostFrontier Scheduling, Cooldown Scope & Lifecycle (`SCHED-01`, `SCHED-03`)
- **D-09:** Use **round-robin dispatching across ready hosts** (preserving FIFO discovery order within each host's queue) so one large or rate-limited host cannot starve other ready domains and multi-domain crawls maximize worker concurrency.
- **D-10:** Apply a **host-wide cooldown** whenever any URL on that host returns **`HTTP 429` or any `Retry-After` header** (halting sibling dispatches to that host until cooldown expiry while sibling domains proceed unaffected). Apply **per-URL retry delay only** (via `NextRetryAt`) for other retryable `5xx` or network timeout errors so healthy sibling endpoints on the host keep pacing normally.
- **D-11:** When **`Pause()`** is invoked, disable `politenessTimer` / job dispatch and **freeze remaining backoff/cooldown durations** by recording pause timestamp in `Controller.Run`, then on **`Resume()`** shift active `HostFrontier` host cooldowns, pending retry `NextRetryAt`s, and `URLManager` `StatusRetrying` `NextRetryAt` values forward by the elapsed pause duration so remaining retry waits are not lost during administrative pauses.
- **D-12:** On checkpoint recovery (`-resume`), **preserve `StatusRetrying` items and their `RetryCount`**, re-queuing them into `HostFrontier` so future `NextRetryAt` timestamps continue waiting for remaining wall-clock time while elapsed `NextRetryAt` timestamps dispatch immediately. When **`-retry-failed`** (`retry_failed: true`) demotes previously terminal `StatusFailed` items back to `StatusPending`, **reset `RetryCount = 0`** and clear `NextRetryAt` so recovered URLs receive a fresh retry budget.

### API, Dashboard & Mock-Site E2E (`SCHED-01`, `SCHED-02`, `SCHED-03`)
- **D-13:** Update REST DTOs (`StartCrawlRequestDTO`, `CrawlStatusResponseDTO`, `CrawlSessionResponseDTO`, `CrawlStatsResponseDTO`), `validStatuses` in `internal/server/handlers_url.go`, and the embedded dashboard (`web/index.html`, `web/js/components.js`, `web/js/dashboard.js`, `web/js/app.js`, `web/js/api.js`) to support `retrying` in stats/chart/status-filter/badges, display `retry_count` / `next_retry_at` in URL Explorer details, and configure `domain_delay_ms` / `max_retries` cleanly without cluttering the matte graphite layout.
- **D-14:** Add deterministic dynamic test routes in `testsite/server.py` (such as `/flaky-503` returning `503` N times before `200`, and `/rate-limited-429` returning `429` with `Retry-After: 1` before `200`) while strictly preserving the **37 static `.html` files and 42 discovered URLs** on `/`. Add Phase 3 verification checks to `scripts/run_e2e_mock.py` (verifying `429`/`503` recovery, `Retry-After` adherence, and multi-worker rate pacing) while updating existing bulk E2E checks to pass `-domain-delay 0` / `"domain_delay_ms": 0` so CI execution stays fast.

### Agent's Discretion
- Exact choice between fixed burst `2` vs `min(workers, 3)` when initializing per-host `rate.NewLimiter` (ensure deterministic unit tests validate multi-worker rate pacing accurately).
- Internal `HostFrontier` data structure design (e.g., ready host ring/FIFO + cooldown min-heap via `container/heap` + next-ready wake timer coalescing inside `Controller.Run`).
- Exact `Retry-After` HTTP-date/delta parsing implementation and dashboard styling details for the `Retrying` badge/chart slice.

</decisions>

<canonical_refs>
## Canonical References

**Downstream agents MUST read these before planning or implementing.**

### Project & Phase Planning
- `.planning/REQUIREMENTS.md` — `SCHED-01`, `SCHED-02`, `SCHED-03` requirement definitions
- `.planning/ROADMAP.md` — Phase 3 goal and success criteria
- `.planning/phases/01-fetcher-correctness-ssrf-hardening/01-CONTEXT.md` — Phase 1 HTTP retryability contract (`429`/`5xx` vs `4xx`)
- `.planning/phases/02-rfc-9309-robots-txt-compliance/02-CONTEXT.md` — Phase 2 `CrawlDelay` propagation & `RespectRobots` precedence

### Orchestration, Fetcher & State Code
- `internal/controller/controller.go` — Current `Controller.Run` CSP event loop, `pendingJobs`, `handleCrawlResult`, pause/resume & shutdown draining
- `internal/controller/worker.go` — `WorkerPool.processJob`, `CrawlResult` (carries `CrawlDelay`, will forward `Retryable`/`RetryAfter`)
- `internal/fetcher/fetcher.go` — `FetchResult` (`Retryable`, `RetryAfter`, `CrawlDelay`), `Fetcher.Fetch` HTTP & network error classification
- `internal/fetcher/robots.go` — `RobotsCache`, `MaxCrawlDelay` (`30s`), `RobotsDecision.CrawlDelay`
- `internal/urlmanager/manager.go` — `URLStatus`, `URLItem`, `Stats`, `Restore`, `GetPendingItems`
- `internal/state/checkpoint.go` & `internal/state/recovery.go` — `CheckpointConfig`, v1 schema validation, recovery rules

### CLI, Server, Dashboard & E2E
- `cmd/crawlsync/main.go` — CLI flags, `-resume`, `-retry-failed`, `-serve` initialization
- `internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`, `internal/server/handlers_url.go` — REST DTOs, validation, `validStatuses`, session lifecycle
- `web/index.html`, `web/js/api.js`, `web/js/app.js`, `web/js/components.js`, `web/js/dashboard.js` — Dashboard status KPIs, chart datasets, filter dropdown, Start modal inputs
- `testsite/server.py` & `scripts/run_e2e_mock.py` — Mock test site routes & automated CI E2E suite

</canonical_refs>

<code_context>
## Existing Code Insights

### Reusable Assets
- `internal/fetcher/fetcher.go` (`FetchResult`): Already declares `Retryable bool`, `RetryAfter time.Duration`, and `CrawlDelay time.Duration`; `Fetcher.Fetch` already sets `Retryable = true` for `429` and `500–599`.
- `internal/controller/worker.go` (`CrawlResult`): Already propagates `CrawlDelay time.Duration` from `RobotsCache.Check` / `FetchResult` back to `Controller.Run`.
- `internal/fetcher/robots.go`: Caps `Crawl-delay` at `MaxCrawlDelay` (`30s`) and returns it without sleeping inside workers.
- `cmd/crawlsync/main.go` (`explicitFlags`): Already tracks which CLI flags were explicitly supplied on the command line for clean resume override semantics.

### Established Patterns
- **Single-Owner Event Loop (`Controller.Run`):** All queue state, dispatch channel gating (`sendChan = nil` while paused or empty), result handling, and checkpoint snapshots run on one controller goroutine with zero blocking sleeps in `WorkerPool` or `Controller.Run`.
- **Server Lock Discipline (`CrawlerService`):** `s.mu` is never held across blocking calls (`Stop`, `CreateCheckpoint`, `Resume`) or network I/O.
- **Backward-Compatible Schema Evolution:** Optional `CheckpointConfig` / `URLItem` JSON fields use `omitempty` under `SchemaVersion = 1` so existing checkpoints remain loadable.
- **Deterministic Mock-Site E2E:** Keep the 37 static HTML / 42 URL graph intact on `/` while isolating dynamic error/politeness endpoints (`/status-500`, `/robots.txt`, `/robots-blocked.html`) for targeted assertions in `scripts/run_e2e_mock.py`.

### Integration Points
- `Controller.Run` (`internal/controller/controller.go`): Replace `pendingJobs []Job` + `var sendChan chan Job` dispatch with `HostFrontier` + multiplexed `politenessTimer.C` channel in the main `select` loop; maintain accurate completion invariant (`ready == 0 && delayed == 0 && inFlight == 0`).
- `WorkerPool.processJob` (`internal/controller/worker.go`): Copy `fetchRes.Retryable` and `fetchRes.RetryAfter` onto `CrawlResult`.
- `Fetcher.Fetch` (`internal/fetcher/fetcher.go`): Parse `Retry-After` response headers and mark transient network/timeout errors (`!errors.Is(err, errSSRFBlocked) && !errors.Is(err, context.Canceled)`) as `Retryable = true`.
- `URLManager` / `Checkpoint` / `Server` / `Web UI`: Add `StatusRetrying`, retry metadata, `domain_delay_ms`/`max_retries` config plumbing, and recovery handling.

</code_context>

<specifics>
## Specific Ideas

- Never silently wait less than a requested `Retry-After`: if `Retry-After > 60s`, fail the URL immediately rather than clamping to `60s`.
- Pausing during retry cooldowns must freeze remaining wait time rather than letting cooldowns silently elapse while paused, making pauses both accurate and clearly observable during manual/dashboard demos.
- Existing bulk E2E and duplicate-detection checks in `scripts/run_e2e_mock.py` (including `check_server_pause_resume`) should opt into fast local pacing (`-domain-delay 0` / `"domain_delay_ms": 0`) so default `500ms` politeness does not slow down unrelated CI checks.

</specifics>

<deferred>
## Deferred Ideas

- Incremental `O(1)` `URLManager.GetStats()` counters (`PERF-01` — `v2`)
- Asynchronous background checkpoint writer (`PERF-02` — `v2`)
- `Sitemap:` discovery from `robots.txt` & `<base href>`/`www.` alignment (`POLITE-03` — `v2`)
- Adaptive per-domain latency circuit breakers (`v2`)
- Phase 4 storage interfaces (`Frontier`, `URLStore`, `SessionStore`) & sharded `data/pages/`
- Phase 6 downstream target: Any-Site $\to$ Markdown + Images ZIP export web app

</deferred>

---

*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Context gathered: 2026-12-16*
