# Phase 3: Per-Domain Rate Limiting & Retry/Backoff Scheduler - Research

**Researched:** 2026-12-16
**Domain:** Single-owner non-blocking CSP domain frontier, token-bucket rate limiting (`golang.org/x/time/rate`), `Retry-After` & jittered exponential backoff, checkpointed retry recovery (Go)
**Confidence:** HIGH

<user_constraints>
## User Constraints (from CONTEXT.md)

### Locked Decisions
- **D-01:** Default per-domain pacing is **500 ms** (`2 req/s`) when `robots.txt` does not specify a `Crawl-delay`, with `0` explicitly disabling user pacing (`unthrottled`). This keeps external crawling (and downstream Phase 6 exports) polite by default while allowing local benchmarks and bulk CI tests to pass an explicit `0` override.
- **D-02:** Express and expose the pacing setting as a delay duration (`-domain-delay` CLI flag defaulting to `500ms`, `domain_delay_ms` pointer/integer field on `StartCrawlRequestDTO` and status/session DTOs, `DomainDelay` / `domainDelayMs` in `CheckpointConfig`). Persist it in checkpoints alongside existing `Config` fields (`omitempty` for legacy v1 checkpoint backward compatibility).
- **D-03:** When `RespectRobots` is enabled and `RobotsCache` returns a `CrawlDelay > 0` (already capped at `30s` by Phase 2), compute the host's effective minimum spacing as **`max(userDelay, crawlDelay)`**. When `-ignore-robots` (`respect_robots: false`) is active, ignore `Crawl-delay` and honor `userDelay` alone (so `0` with `-ignore-robots` runs unthrottled).
- **D-04:** Configure each host's `golang.org/x/time/rate` limiter with a **small burst allowance** (`2`, or `min(workers, 3)`) rather than strict `burst = 1`, permitting brief initial/post-idle bursts across workers while regulating steady-state frequency at `1 / effectiveDelay`.
- **D-05:** Retain Phase 1's HTTP retry classification (**`429` and all `5xx` `500–599`** set `Retryable = true`) and extend `Fetcher.Fetch` so transient network/timeout errors (e.g., `net.Error` timeouts, connection resets/EOFs) also set `Retryable = true`, while **never** retrying `errSSRFBlocked`, request-construction failures, invalid schemes/hosts, or parent `context.Canceled`.
- **D-06:** Default retry budget is **`max_retries = 3`**, configurable via **`-max-retries`** CLI flag (`0` = disable automatic retries), **`max_retries`** on `StartCrawlRequestDTO` and status/session DTOs, and **`maxRetries`** on `CheckpointConfig` (`omitempty` backward compatible).
- **D-07:** Use **full-jitter exponential backoff** with **`base = 1s`** and **`max_backoff = 60s`** (`rand[0, min(60s, 1s * 2^attempt)]`), and parse HTTP `Retry-After` (delta-seconds or HTTP-date) in `Fetcher.Fetch`. If a server returns **`Retry-After > 60s`**, do **not** silently truncate the wait—mark the URL `StatusFailed` immediately (`Retry-After exceeds max backoff`) so protocol expectations are never under-waited.
- **D-08:** Add a **5th `URLStatus`: `StatusRetrying` (`"retrying"`)** to distinguish URLs waiting in retry backoff from fresh `StatusPending` URLs — **Reversibility:** `costly` — adds a status enum value across `urlmanager.URLStatus`, `URLManager.Stats` / `handlers_url.go` `validStatuses`, `state.ValidateForRecovery`, checkpoint serialization, and `web/` dashboard filters/charts/badges. Add `RetryCount int` (`retry_count`) and `NextRetryAt *time.Time` (`next_retry_at,omitempty`) on `URLItem`. Transition to `StatusFailed` only once retries exhaust (`RetryCount >= maxRetries`) or an unretryable error / excessive `Retry-After` occurs.
- **D-09:** Use **round-robin dispatching across ready hosts** (preserving FIFO discovery order within each host's queue) so one large or rate-limited host cannot starve other ready domains and multi-domain crawls maximize worker concurrency.
- **D-10:** Apply a **host-wide cooldown** whenever any URL on that host returns **`HTTP 429` or any `Retry-After` header** (halting sibling dispatches to that host until cooldown expiry while sibling domains proceed unaffected). Apply **per-URL retry delay only** (via `NextRetryAt`) for other retryable `5xx` or network timeout errors so healthy sibling endpoints on the host keep pacing normally.
- **D-11:** When **`Pause()`** is invoked, disable `politenessTimer` / job dispatch and **freeze remaining backoff/cooldown durations** by recording pause timestamp in `Controller.Run`, then on **`Resume()`** shift active `HostFrontier` host cooldowns, pending retry `NextRetryAt`s, and `URLManager` `StatusRetrying` `NextRetryAt` values forward by the elapsed pause duration so remaining retry waits are not lost during administrative pauses.
- **D-12:** On checkpoint recovery (`-resume`), **preserve `StatusRetrying` items and their `RetryCount`**, re-queuing them into `HostFrontier` so future `NextRetryAt` timestamps continue waiting for remaining wall-clock time while elapsed `NextRetryAt` timestamps dispatch immediately. When **`-retry-failed`** (`retry_failed: true`) demotes previously terminal `StatusFailed` items back to `StatusPending`, **reset `RetryCount = 0`** and clear `NextRetryAt` so recovered URLs receive a fresh retry budget.
- **D-13:** Update REST DTOs (`StartCrawlRequestDTO`, `CrawlStatusResponseDTO`, `CrawlSessionResponseDTO`, `CrawlStatsResponseDTO`), `validStatuses` in `internal/server/handlers_url.go`, and the embedded dashboard (`web/index.html`, `web/js/components.js`, `web/js/dashboard.js`, `web/js/app.js`, `web/js/api.js`) to support `retrying` in stats/chart/status-filter/badges, display `retry_count` / `next_retry_at` in URL Explorer details, and configure `domain_delay_ms` / `max_retries` cleanly without cluttering the matte graphite layout.
- **D-14:** Add deterministic dynamic test routes in `testsite/server.py` (such as `/flaky-503` returning `503` N times before `200`, and `/rate-limited-429` returning `429` with `Retry-After: 1` before `200`) while strictly preserving the **37 static `.html` files and 42 discovered URLs** on `/`. Add Phase 3 verification checks to `scripts/run_e2e_mock.py` (verifying `429`/`503` recovery, `Retry-After` adherence, and multi-worker rate pacing) while updating existing bulk E2E checks to pass `-domain-delay 0` / `"domain_delay_ms": 0` so CI execution stays fast.

### Agent's Discretion
- Exact choice between fixed burst `2` vs `min(workers, 3)` when initializing per-host `rate.NewLimiter` (ensure deterministic unit tests validate multi-worker rate pacing accurately).
- Internal `HostFrontier` data structure design (e.g., ready host ring/FIFO + cooldown min-heap via `container/heap` + next-ready wake timer coalescing inside `Controller.Run`).
- Exact `Retry-After` HTTP-date/delta parsing implementation and dashboard styling details for the `Retrying` badge/chart slice.

### Deferred Ideas (OUT OF SCOPE)
- Incremental `O(1)` `URLManager.GetStats()` counters (`PERF-01` — `v2`)
- Asynchronous background checkpoint writer (`PERF-02` — `v2`)
- `Sitemap:` discovery from `robots.txt` & `<base href>`/`www.` alignment (`POLITE-03` — `v2`)
- Adaptive per-domain latency circuit breakers (`v2`)
- Phase 4 storage interfaces (`Frontier`, `URLStore`, `SessionStore`) & sharded `data/pages/`
- Phase 6 downstream target: Any-Site $\to$ Markdown + Images ZIP export web app
</user_constraints>

<phase_requirements>
## Phase Requirements

| ID | Description | Research Support |
|----|-------------|------------------|
| SCHED-01 | `Controller.Run` replaces flat `pendingJobs` with a single-owner `HostFrontier` (per-host queues + cooldown min-heap + `politenessTimer`) so per-domain pacing never blocks `Pause()`/`Stop()` or unrelated domains | Replace `var pendingJobs []Job` (`internal/controller/controller.go:241`) with `HostFrontier` (`internal/controller/frontier.go`) owned exclusively by `Controller.Run` (round-robin ready host queue + `container/heap` delayed host min-heap + per-host FIFO/retry queues + Go 1.23+ `time.NewTimer` multiplexed into `select`). Completion invariant becomes `frontier.Len() == 0 && inFlight == 0`. |
| SCHED-02 | Per-domain token-bucket rate limiting (`golang.org/x/time/rate`) prevents concurrent workers (`1–20`) from hammering a single host | Add `golang.org/x/time@v0.16.0` (`rate` subpackage). Use `rate.NewLimiter(rate.Every(effectiveDelay), burst)` (`rate.Inf` when `effectiveDelay == 0`), non-mutating `TokensAt(t)` to compute exact wake times for `politenessTimer`, `AllowN(now, 1)` **only** when `jobsChan <- nextJob` succeeds, and `SetLimitAt(now, rate.Every(max(userDelay, crawlDelay)))` on `CrawlResult.CrawlDelay`. |
| SCHED-03 | Transient errors (`429`, `502`, `503`, `504`, network timeouts) are rescheduled with `Retry-After` honoring and capped full-jitter exponential backoff, with `RetryCount`/`NextRetryAt` persisted in checkpoints | Extend `Fetcher.Fetch` (`internal/fetcher/fetcher.go`) to parse `Retry-After` (`strconv.ParseInt` / `http.ParseTime`) and classify transient `net.Error` timeouts / EOF / resets (`ctx.Err() == nil` and not `errSSRFBlocked`/redirect errors) as `Retryable = true` without wrapping `context.DeadlineExceeded`; implement `backoff.go` (`base=1s`, `cap=60s`, fail immediately if `Retry-After > 60s`), `StatusRetrying` (`"retrying"`) + `RetryCount`/`NextRetryAt` across `urlmanager`, `state`, `server`, `web/`, and `Pause()`/`Resume()` shifting. |
</phase_requirements>

## Project Constraints

Neither `./GEMINI.md` nor `./.agents/GEMINI.md` exists in the repository (verified by directory inspection and `read_file`). Project-level operational directives from `.planning/PROJECT.md`:
- **Git Workflow:** "Manual commits only — do NOT run `git commit` without explicit user approval." `[VERIFIED: .planning/PROJECT.md:45]`
- **Language & Runtime:** "Go (`go 1.27.3` / `1.22+` compatible) with minimal dependencies (`golang.org/x/net`, `github.com/temoto/robotstxt`, `golang.org/x/sync/singleflight`; stdlib preferred elsewhere)." `[VERIFIED: .planning/PROJECT.md:46]`
- **Correctness:** "All concurrency changes must pass `go test -count=1 -race ./...` with zero data races." `[VERIFIED: .planning/PROJECT.md:47]`
- **Server Lock Discipline & SSRF Safety:** `startSessionInternal` keeps `AllowLocal` strictly operator-controlled ("`// Note: allow_local is intentionally omitted to maintain server-side SSRF safety.`" `[VERIFIED: internal/server/models.go:30]`), and `CrawlerService` never holds `s.mu` across blocking controller calls (`// Mutexes are NEVER held during blocking Controller calls` `[VERIFIED: internal/server/service.go:108-109]`).

## Summary

Phase 3 replaces `Controller.Run`'s flat `pendingJobs` slice (`var pendingJobs []Job` `[VERIFIED: internal/controller/controller.go:241]`) with a single-owner, lock-free-within-CSP `HostFrontier` scheduler that manages per-host FIFO discovery queues, per-host retry queues, host-wide `429`/`Retry-After` cooldowns, and `golang.org/x/time/rate` token buckets (`@v0.16.0`) inside `Controller.Run`. Because workers (`1–20` goroutines) still pull jobs strictly from an unbuffered `jobsChan` and never sleep on rate limits or retry backoffs, slow or cooling-down domains never stall unrelated hosts, and `Pause()`, `Resume()`, `CreateCheckpoint()`, and `Stop()` remain instantaneous.

Directly inspecting the existing Go codebase and `golang.org/x/time@v0.16.0/rate/rate.go` uncovered five subtle hazards that planning must address explicitly:
1. **Per-request HTTP timeouts vs shutdown interruption (`IsInterruptedError`):** Currently `WorkerPool.IsInterruptedError` (`return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)` `[VERIFIED: internal/controller/worker.go:304-306]`) treats **any** `context.DeadlineExceeded` as a worker shutdown interruption (`Controller.handleCrawlResult` leaves it `StatusInProgress` forever without marking failed or retrying). Because `http.Client.Timeout` returns an error wrapping `context.DeadlineExceeded` even when the controller's `ctx` is healthy (`ctx.Err() == nil`), `Fetcher.Fetch` MUST check `ctx.Err()` first and wrap `Client.Timeout` errors without `%w` on `context.DeadlineExceeded` (matching the pattern `RobotsCache` established in Phase 2), setting `Retryable = true` only when `ctx.Err() == nil`.
2. **Non-consuming token-bucket peek on an unbuffered `jobsChan`:** Calling `rate.Limiter.AllowN` or `ReserveN` inside `PeekReady` before `select { case sendChan <- nextJob: ... }` would spuriously burn tokens whenever workers are busy or `Pause()` wins the `select`. Instead, inspect `limiter.TokensAt(now)` (pure read, zero mutation) to decide readiness or compute `wakeAt`, and call `limiter.AllowN(now, 1)` **only** inside `case sendChan <- nextJob:` once a worker actually accepts the job.
3. **Host key granularity for local multi-server tests:** Keying `HostFrontier` by normalized `u.Host` (lowercased, `:80`/`:443` stripped, non-default ports preserved—matching `urlmanager.NormalizeURL` `host := strings.ToLower(u.Host)` / `strings.TrimSuffix(host, ":80")` `[VERIFIED: internal/urlmanager/normalize.go:46-57]` and `RobotsCache.normalizeAuthority` `cacheKey = scheme + "://" + host` `[VERIFIED: internal/fetcher/robots.go:352-363]`) rather than `u.Hostname()` ensures `http://example.com` and `https://example.com` share domain limits while distinct `httptest.Server` instances on `127.0.0.1:<portA>` and `127.0.0.1:<portB>` act as independent domains.
4. **Pointer fields for `0`-safe backward compatibility & deep-copy safety:** In `CheckpointConfig` and `controller.Config`, `DomainDelay` and `MaxRetries` MUST use pointer types (`*int64` / `*time.Duration` and `*int`) so explicit `0` overrides (`-domain-delay 0`, `-max-retries 0`) serialize despite `omitempty` and remain distinguishable from omitted legacy v1 checkpoint fields (`nil` -> `500ms`, `3`). Adding `NextRetryAt *time.Time` to `URLItem` requires deep-copying `NextRetryAt` in `URLManager.Snapshot()` / `GetStatus()` / `GetBySequence()` / `GetFilteredURLs()` to preserve pointer isolation under `-race`.
5. **Pause-freeze consistency across in-flight completions and checkpoints:** Tracking `pausedAt` inside `Controller.Run` (including `isInitiallyPaused` when `PauseOnStart` is true) and shifting `HostFrontier` + `URLManager` `StatusRetrying` timestamps both on `Resume()`, before `doSaveCheckpoint()` while paused, and before `handleCrawlResult()` when an in-flight worker completes while paused guarantees zero timer drift.

**Primary recommendation:** Add `golang.org/x/time@v0.16.0` (`rate`), implement `HostFrontier` (`internal/controller/frontier.go`) and `backoff.go` (`internal/controller/backoff.go`), update `Fetcher.Fetch` / `WorkerPool` / `Controller` / `URLManager` / `CheckpointConfig` / `CrawlerService` / CLI / `web/` dashboard, and extend `testsite/server.py` + `scripts/run_e2e_mock.py` with `/flaky-503` and `/rate-limited-429`.

## Architectural Responsibility Map

| Capability | Primary Tier | Secondary Tier | Rationale |
|------------|-------------|----------------|-----------|
| `Retry-After` header parsing & transient network/HTTP error classification | Fetcher (`internal/fetcher/fetcher.go`) | — | Network I/O, HTTP header parsing, and distinguishing `http.Client.Timeout` from parent `ctx.Err()` belong in `Fetcher.Fetch` (`func (f *Fetcher) Fetch(ctx context.Context, rawURL string) FetchResult` `[VERIFIED: internal/fetcher/fetcher.go:214]`) |
| Forwarding `Retryable`, `RetryAfter`, `CrawlDelay`, `RetryCount` without sleeping | Worker Execution (`internal/controller/worker.go`) | — | `WorkerPool.processJob` stays stateless and non-blocking (`res.CrawlDelay = decision.CrawlDelay` `[VERIFIED: internal/controller/worker.go:187]`) |
| Per-host queues, round-robin dispatch, `rate.Limiter` pacing, host-wide `429`/`Retry-After` cooldowns, retry min-heap, `politenessTimer`, `Pause()`/`Resume()` timer shifting | Scheduler (`internal/controller/frontier.go`, `backoff.go`, `controller.go`) | — | Single-owner CSP event loop avoids mutex contention, prevents head-of-line blocking, and keeps `Pause()`/`Stop()` instantaneous (`// CrawlSync prevents this deadlock using an internal pending slice combined with a dynamic select multiplexer.` `[VERIFIED: internal/controller/controller.go:87-89]`) |
| `StatusRetrying`, `RetryCount`, `NextRetryAt`, `Stats.Retrying`, `Restore` & `ShiftRetryingNextRetryAt` | URL Store (`internal/urlmanager/manager.go`) | State (`internal/state/checkpoint.go`, `recovery.go`) | `URLManager` owns canonical `URLItem` transitions, `Snapshot()`, and `Restore()` (`StatusPending`, `StatusInProgress`, `StatusCompleted`, `StatusFailed` `[VERIFIED: internal/urlmanager/manager.go:18-21]`); `state` enforces untrusted recovery bounds (`func ValidateForRecovery(cp *Checkpoint, opts RecoveryValidationOptions) error` `[VERIFIED: internal/state/recovery.go:89]`) |
| `-domain-delay` / `-max-retries` CLI flags, REST DTOs (`domain_delay_ms`, `max_retries`, `retrying`, `retry_count`, `next_retry_at`), `validStatuses`, Dashboard UI | CLI & Server (`cmd/crawlsync/main.go`, `internal/server/`) | Browser UI (`web/`) | Strict JSON validation (`dec.DisallowUnknownFields()` `[VERIFIED: internal/server/handlers.go:187]`) and matte graphite SPA (`web/index.html`) expose configuration and telemetry |

## Standard Stack

### Core
| Library | Version | Purpose | Why Standard |
|---------|---------|---------|--------------|
| `golang.org/x/time` (`rate` subpackage) | `v0.16.0` | Per-domain token-bucket rate limiting (`NewLimiter`, `Every`, `TokensAt`, `AllowN`, `SetLimitAt`, `Inf`) | Official Go extended-stdlib module with zero external `go.mod` dependencies (`go 1.26.0` `[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/golang.org/x/time@v0.16.0/go.mod:1-3]`); `type Limiter struct` methods (`NewLimiter`, `Every`, `TokensAt`, `AllowN`, `SetLimitAt`, `Inf`) verified directly in `rate.go` (`[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/golang.org/x/time@v0.16.0/rate/rate.go:22-332]`) |
| Go stdlib `container/heap` | Go `1.27.3` | Min-heap for delayed hosts (`delayedHeap`) and per-host retry scheduling (`retryHeap`) ordered by `time.Time` | Standard `O(log H)` / `O(log R)` priority queue with `heap.Fix` and `heap.Remove` for O(log N) cooldown updates `[VERIFIED: go version]` |
| Go stdlib `math/rand/v2` | Go `1.27.3` | Full-jitter exponential backoff (`rand.Int64N`) | Concurrency-safe global CSPRNG/PCG without manual seed locks `[VERIFIED: go doc math/rand/v2.Int64N]` |
| Go stdlib `time` (`time.Timer`) | Go `1.27.3` | Multiplexed `politenessTimer` wake-up in `Controller.Run` | Go 1.23+ guarantees `Reset()` and `Stop()` leave zero stale ticks on `t.C` `[VERIFIED: go doc time.Timer.Reset]`, `[VERIFIED: go doc time.Timer.Stop]` |
| Go stdlib `net/http` (`http.ParseTime`) + `strconv` | Go `1.27.3` | `Retry-After` parsing (`delay-seconds` + RFC 9110 HTTP-date formats) | `http.ParseTime` handles IMF-fixdate, RFC850, and ANSIC formats directly `[VERIFIED: go doc net/http.ParseTime]`, `[CITED: rfc-editor.org/rfc/rfc9110#section-10.2.3]` |

### Supporting
| Library | Version | Purpose | When to Use |
|---------|---------|---------|-------------|
| `net/http/httptest` + `testing` | Go `1.27.3` | Deterministic HTTP `429`/`503`/timeout/`Retry-After` unit and `-race` tests | All `fetcher`, `controller`, `server` tests |
| `Chart.js` (CDN already loaded) | `4.4.1` | 5-slice URL distribution doughnut chart (adding `Retrying` slice) | Already embedded via `<script src="https://cdn.jsdelivr.net/npm/chart.js@4.4.1/dist/chart.umd.min.js"></script>` `[VERIFIED: web/index.html:15]` |
| Python 3 stdlib (`http.server`, `urllib`) | Python `3.14.5` (CI `3.12`) | Mock site `/flaky-503` & `/rate-limited-429` routes + E2E assertions | `testsite/server.py` and `scripts/run_e2e_mock.py` |

### Alternatives Considered
| Instead of | Could Use | Tradeoff |
|------------|-----------|----------|
| `golang.org/x/time/rate` via `TokensAt` + `AllowN` inside `Controller.Run` | Calling `rate.Limiter.Wait(ctx)` inside `WorkerPool` | Calling `Wait(ctx)` in `WorkerPool` stalls up to all 20 workers on a single slow domain, creates head-of-line blocking against unrelated domains, and breaks instant `Pause()` responsiveness `[VERIFIED: .planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-CONTEXT.md:10]` |
| Custom `backoff.go` (~50 LOC) with `math/rand/v2` + `http.ParseTime` | `github.com/cenkalti/backoff/v5` | `cenkalti/backoff/v5` drives synchronous in-goroutine retry loops, whereas CrawlSync retries asynchronously across `HostFrontier`, `URLManager`, `Pause()`/`Resume()`, and JSON checkpoints — a custom pure-Go helper is cleaner and adds zero dependencies |
| Delay duration (`-domain-delay`, `domain_delay_ms`) | Requests-per-second float (`-rate`) | Locked by D-02 (`-domain-delay`, `domain_delay_ms`, `DomainDelay`/`domainDelayMs`) for lossless `max(userDelay, crawlDelay)` composition with `RobotsCache.CrawlDelay` (`time.Duration`) |

**Installation:**
```bash
go get golang.org/x/time@v0.16.0
```

**Version verification:**
- `golang.org/x/time`: `v0.16.0` (`Time: 2026-08-19T17:16:18Z`, `GoVersion: 1.26.0`), verified via `go list -m -json -versions golang.org/x/time@latest` against the Go module proxy. `go.mod` inside `golang.org/x/time@v0.16.0` declares `module golang.org/x/time` / `go 1.26.0` with zero external dependencies (`[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/golang.org/x/time@v0.16.0/go.mod:1-3]`).

## Package Legitimacy Audit

> Note on seam verification: `gsd-tools query package-legitimacy check` currently supports `--ecosystem <npm|pypi|crates>` only (`Error: Usage: gsd-tools package-legitimacy check --ecosystem <npm|pypi|crates> <pkg1> ...`). Legitimacy for Go modules was verified directly against the official Go module proxy (`go list -m -json -versions`), `pkg.go.dev` search, and by inspecting the downloaded module files in `GOMODCACHE`.

| Package | Registry | Published | Downloads / Provenance | Source Repo / Origin | Verdict | Disposition |
|---------|----------|-----------|------------------------|----------------------|---------|-------------|
| `golang.org/x/time` (`v0.16.0`) | Go Module Proxy / `pkg.go.dev` | `2026-08-19` | Official Go project extended-stdlib (`golang.org/x/*`); explicitly required by `REQUIREMENTS.md` (`SCHED-02`) and `03-CONTEXT.md` (D-04) | `go.googlesource.com/time` (source inspected in `C:\Users\Zeeshaan\go\pkg\mod\golang.org\x\time@v0.16.0\rate\rate.go`) | Verified (official Go team, zero transitive deps) | Approved |

**Packages removed due to SLOP verdict:** none  
**Packages flagged as suspicious SUS:** none

## Architecture Patterns

### System Architecture Diagram

```
[Controller.Run] (Single-Owner CSP Loop — owns HostFrontier, pausedAt, politenessTimer)
  │
  ├─► !paused: frontier.PeekReady(now) -> (nextJob, nextHost, fromRetry, ok, wakeAt)
  │     ├─► ready host H (now >= cooldownUntil && TokensAt(now) >= 1.0 && item ready):
  │     │     └─► sendChan = jobsChan ──(rendezvous)──► [WorkerPool.processJob]
  │     │           └─► ConfirmDispatched(H, fromRetry, now): pops exact peeked sub-queue,
  │     │               consumes limiter.AllowN(now, 1), rotates H to back of readyHosts (D-09), URLManager.MarkInProgress
  │     └─► no ready host, delayedHostHeap non-empty:
  │           └─► sendChan = nil; politenessTimer.Reset(nextWake - now)
  │
  ├─► paused: sendChan = nil; politenessTimer.Stop() (D-11 freezes remaining waits)
  │
  ├─► case res := <-resultsChan:
  │     ├─► if paused: shiftPausedTimers(now) first (keeps remaining wait exact)
  │     ├─► if IsInterruptedError(res.Error): keep StatusInProgress
  │     ├─► if res.Error == nil:
  │     │     MarkCompletedWithMetadata + ObserveCrawlDelay + scheduleDiscoveredLinks -> frontier.Enqueue
  │     └─► if res.Error != nil:
  │           ├─► ObserveCrawlDelay (if RespectRobots && res.CrawlDelay > 0)
  │           ├─► if !res.Retryable || RetryCount >= maxRetries || RetryAfter > 60s:
  │           │     MarkFailed; if allowNewPending && (429 || RetryAfter <= 60s): SetHostCooldown (D-10)
  │           └─► if res.Retryable && RetryCount < maxRetries && RetryAfter <= 60s:
  │                 newCount = RetryCount + 1
  │                 delay = RetryAfter (if HasRetryAfter) else FullJitter(1s, 60s, RetryCount)
  │                 nextAt = now + delay
  │                 MarkRetrying(url, code, err, newCount, nextAt)
  │                 frontier.ScheduleRetry(Job{URL, Depth, RetryCount: newCount}, nextAt, now)
  │                 if StatusCode == 429 || HasRetryAfter: frontier.SetHostCooldown(host, nextAt, now) (D-10)
  │
  └─► case req := <-controlChan:
        ├─► cmdPause: paused=true, pausedAt=now, politenessTimer.Stop()
        ├─► cmdResume: shiftPausedTimers(now), paused=false
        ├─► cmdCheckpoint: if paused { shiftPausedTimers(now) }; doSaveCheckpoint()
        └─► cmdStop: cancel()
```

### Recommended Project Structure

```
internal/
├── fetcher/
│   ├── fetcher.go          # Add Retry-After parser, HasRetryAfter bool on FetchResult, transient network/timeout Retryable=true
│   └── fetcher_test.go     # Add Retry-After (delta + HTTP-date), timeout/EOF Retryable, SSRF/cancel non-retryable tests
├── controller/
│   ├── backoff.go          # NEW: BackoffPolicy (Base=1s, Max=60s, full jitter), Retry-After > MaxBackoff check
│   ├── frontier.go         # NEW: HostFrontier (per-host FIFO + retry heap + delayed host heap + rate.Limiter + round-robin + ShiftBackoffs)
│   ├── frontier_test.go    # NEW: Multi-host round-robin, head-of-line non-blocking, rate pacing, 429 host cooldown vs 5xx per-URL retry, ShiftBackoffs
│   ├── worker.go           # Job.RetryCount, CrawlResult.RetryCount/Retryable/RetryAfter/HasRetryAfter
│   ├── controller.go       # Config.DomainDelay/MaxRetries, HostFrontier + politenessTimer in Run, Pause/Resume freeze/shift, handleCrawlResult retry/fail
│   ├── controller_test.go  # Update TestController_HandleCrawlResult_DrainPolicy + add Phase 3 integration/pause/rate tests
│   └── recovery_test.go    # Add StatusRetrying preservation, elapsed vs future NextRetryAt, RetryFailed RetryCount=0 reset tests
├── urlmanager/
│   ├── manager.go          # StatusRetrying ("retrying"), URLItem.RetryCount/NextRetryAt, Stats.Retrying, MarkRetrying, GetRetryingItems, ShiftRetryingNextRetryAt, Restore update, cloneURLItem
│   └── manager_test.go     # StatusRetrying lifecycle, Stats/Snapshot isolation, Restore preserve vs RetryFailed reset
├── state/
│   ├── checkpoint.go       # CheckpointConfig.DomainDelay (*int64 domainDelayMs, omitempty) & MaxRetries (*int maxRetries, omitempty)
│   └── recovery.go         # Accept StatusRetrying in ValidateForRecovery; validate non-negative DomainDelay/MaxRetries/RetryCount
│   └── recovery_test.go    # Legacy v1 omitempty compatibility + explicit 0 round-trip + StatusRetrying checkpoint recovery
├── server/
│   ├── models.go           # DTO fields: domain_delay_ms, max_retries, retrying, retry_count, next_retry_at
│   ├── service.go          # ServiceOptions/StartCrawlRequest/Status/Session precedence & resolution
│   ├── handlers.go         # Map & validate domain_delay_ms >= 0, max_retries >= 0, retrying stat
│   ├── handlers_url.go     # Add "retrying" to validStatuses; populate retry_count & next_retry_at in toURLItemDTO
│   └── handlers_test.go / service_test.go  # Validation, zero-value serialization, resume override, retrying filter tests
cmd/crawlsync/
│   └── main.go             # -domain-delay (500ms default), -max-retries (3 default), -resume precedence, -serve wiring, summary print
web/
│   ├── index.html          # 6th Retrying stat card, retrying status filter option, domain_delay_ms & max_retries modal inputs, session config rows
│   ├── css/styles.css      # 6-col responsive .stats-grid, .badge-url-retrying, .stat-card-retrying styling
│   └── js/                 # api.js, app.js, components.js, dashboard.js updates for retrying & config
testsite/
│   └── server.py           # Dynamic /flaky-503 & /rate-limited-429 routes (37 static HTML / 42 URL invariant preserved)
scripts/
    └── run_e2e_mock.py     # Pass -domain-delay 0 / domain_delay_ms:0 on bulk checks; add Phase 3 E2E retry/429/pacing checks
```

### Pattern 1: Non-Blocking `HostFrontier` with Non-Consuming Token Peek

**What:** Group jobs by normalized host key (`scheme`-agnostic `u.Host` with `:80`/`:443` stripped and non-default ports retained). Maintain per-host FIFO `pending []Job` and min-heap `retrying` (ordered by `NextRetryAt`, tie-breaking by sequence/insertion order), a round-robin slice/ring `readyHosts` of hosts ready right now, and a min-heap `delayedHeap` (`container/heap`) of waiting hosts ordered by `earliestReadyAt`.  
**When to use:** Always inside `Controller.Run`'s single-owner event loop.  
**Critical details:**
1. **`PeekReady(now time.Time)` is read-only on `rate.Limiter`:** Never call `AllowN` or `ReserveN` during `PeekReady`! Instead, evaluate `h.earliestReadyAt(now)`:
   ```go
   readyAt := now
   if h.cooldownUntil.After(readyAt) {
       readyAt = h.cooldownUntil
   }
   if len(h.pending) == 0 && len(h.retrying) > 0 && h.retrying[0].nextRetryAt.After(readyAt) {
       readyAt = h.retrying[0].nextRetryAt
   }
   if h.limiter.Limit() != rate.Inf {
       if tok := h.limiter.TokensAt(readyAt); tok < 1.0 {
           readyAt = readyAt.Add(durationToOneToken(h.limiter.Limit(), tok))
       }
   }
   ```
   If `!readyAt.After(now)` (i.e., `readyAt <= now`), return the front ready job (`fromRetry = true` if `!now.Before(h.retrying[0].nextRetryAt)` so retries do not starve behind newly discovered pages, otherwise `fromRetry = false` with `pending[pendingHead]`).
2. **`ConfirmDispatched(hostKey string, fromRetry bool, now time.Time)` commits consumption:** Called **only** inside `case sendChan <- nextJob:` after a worker receives `nextJob`. It pops strictly from `h.retrying` (when `fromRetry` is true, guarding `len(h.retrying) > 0`) or `h.pending` (when `fromRetry` is false) so wall-clock advance between `PeekReady` and `ConfirmDispatched` never mismatches sub-queues, calls `h.limiter.AllowN(now, 1)` (using `now` >= peek time, or `max(now, peekTime)`), removes `h` from `readyHosts`, and if `h` still has work, either appends `h` to the **back** of `readyHosts` (round-robin!) if ready or pushes `h` into `delayedHeap`.
3. **Float64 rounding guard in `durationToOneToken(limit rate.Limit, tokens float64)`:** In IEEE-754 arithmetic, `rate.Every(d)` computes `1 / d.Seconds()`. Computing `ceil(((1.0 - tokens) / float64(limit)) * float64(time.Second))` and clamping to `>= 1*time.Nanosecond` prevents spinning on `0ns` when `tokens == 0.9999999999999999`. Adding a `1 * time.Microsecond` safety floor (or `max(1*time.Millisecond, waitDur)` only when resetting `politenessTimer` if `waitDur <= 0`) guarantees `TokensAt(wakeAt) >= 1.0` on wakeup.
4. **Idle host memory bound:** Keep at most e.g. `maxTrackedHosts = 4096` idle hosts (evicting only hosts with `len(pending)==0 && len(retrying)==0 && !now.Before(cooldownUntil)` whose bucket is full or oldest last-seen) so broad cross-domain crawls never leak memory while active/cooling-down hosts keep their limiter and `CrawlDelay` state.

### Pattern 2: `Retry-After` Parsing & Transient Error Classification in `Fetcher.Fetch`

**What:** Classify both HTTP `429`/`5xx` and transient network/timeout failures (`ctx.Err() == nil`) as `Retryable = true` in `Fetcher.Fetch`, while parsing `Retry-After`.  
**Critical details (verified against `internal/fetcher/fetcher.go:214-296` and `internal/controller/worker.go:304-306`):**
1. Define sentinel errors in `internal/fetcher/fetcher.go`:
   - `errSSRFBlocked` (already exists at line 42)
   - `errCrossDomainRedirect` (replace ad-hoc `fmt.Errorf("cross-domain redirect blocked...")` at line 176 with `fmt.Errorf("%w: ...", errCrossDomainRedirect)`)
   - `errTooManyRedirects` (extract `errors.New("stopped after 10 redirects")` from line 81 into package var)
2. In `Fetcher.Fetch` when `f.client.Do(req)` or `io.ReadAll(limitReader)` returns `err != nil`:
   - First check `if ctxErr := ctx.Err(); ctxErr != nil`: set `res.Retryable = false`, `res.Error = ctxErr` (preserves parent `context.Canceled` / parent `context.DeadlineExceeded` so `WorkerPool.IsInterruptedError` preserves `StatusInProgress`).
   - Next check permanent policy errors: `errors.Is(err, errSSRFBlocked) || errors.Is(err, errCrossDomainRedirect) || errors.Is(err, errTooManyRedirects)` -> `res.Retryable = false`, `res.Error = err`.
   - Next check `http.Client.Timeout` (`errors.Is(err, context.DeadlineExceeded)` while `ctx.Err() == nil`!): set `res.Retryable = true` and `res.Error = fmt.Errorf("request timeout: %v", err)` (formatting with `%v` instead of `%w` so `IsInterruptedError(res.Error)` returns `false`!).
   - All other `f.client.Do` / `io.ReadAll` network errors (e.g., `net.Error`, `net.OpError`, `io.EOF`, `io.ErrUnexpectedEOF`, connection reset) when `ctx.Err() == nil`: set `res.Retryable = true`, `res.Error = err`.
3. In `Fetcher.Fetch` when `resp.StatusCode == 429 || (resp.StatusCode >= 500 && resp.StatusCode <= 599)`:
   - Call `retryAfter, hasRA := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())`
   - Store `res.RetryAfter = retryAfter` and `res.HasRetryAfter = hasRA` (boolean distinguishes `"Retry-After: 0"` or past HTTP-date from an absent header for D-10 host-wide cooldown!).

### Pattern 3: Retry Decision, Host-Wide Cooldown Scope, & Pause-Freeze Timer Math

**What:** Implement `backoff.go` and wire `Controller.handleCrawlResult` to distinguish host-wide cooldown (`429` or any `Retry-After`) from per-URL backoff (`5xx` without `Retry-After` / timeouts) and fail immediately if `Retry-After > 60s`.  
**Decision tree in `handleCrawlResult` (`allowNewPending` may be `true` during normal run or `false` during drain):**
1. If `res.Error == nil`: `MarkCompletedWithMetadata`, `ObserveCrawlDelay` (if `EffectiveRespectRobots() && res.CrawlDelay > 0`), `scheduleDiscoveredLinks`.
2. If `IsInterruptedError(res.Error)`: leave `StatusInProgress`.
3. If `EffectiveRespectRobots() && res.CrawlDelay > 0`: `frontier.ObserveCrawlDelay(hostKey, res.CrawlDelay, now)` (even on errors like `429`/`503` if `robots.txt` was fetched first).
4. If `res.HasRetryAfter && res.RetryAfter > maxBackoff` (`60s`):
   - Per D-07: `MarkFailed(res.URL, res.StatusCode, fmt.Errorf("%w: Retry-After %v exceeds max backoff %v", res.Error, res.RetryAfter, maxBackoff))` immediately. Do NOT retry.
5. Else if `res.Retryable && res.RetryCount < maxRetries`:
   - `nextRetryCount := res.RetryCount + 1`
   - `delay`: if `res.HasRetryAfter`, `delay = res.RetryAfter` (honors server `Retry-After` without under-waiting!); else `delay = backoff.FullJitter(res.RetryCount)` (`rand[0, min(60s, 1s * 2^attempt)]`).
   - `nextRetryAt := now.Add(delay)`
   - `c.urlManager.MarkRetrying(res.URL, res.StatusCode, res.Error, nextRetryCount, nextRetryAt)`
   - If `allowNewPending`: `frontier.ScheduleRetry(Job{URL: res.URL, Depth: res.Depth, RetryCount: nextRetryCount}, nextRetryAt, now)`
   - If `allowNewPending && (res.StatusCode == http.StatusTooManyRequests || res.HasRetryAfter)`:
     `frontier.SetHostCooldown(hostKey, nextRetryAt, now)` (D-10 host-wide cooldown!).
6. Else (permanent error or `res.RetryCount >= maxRetries`):
   - `c.urlManager.MarkFailed(res.URL, res.StatusCode, res.Error)`

### Pattern 4: Freeze & Shift Remaining Backoffs Across `Pause()` / `Checkpoint` / `Resume()`

**What:** Track `pausedAt time.Time` inside `Controller.Run` (single-owner local variable).  
**Exact invariants:**
- When entering pause (`cmdPause`, or `isInitiallyPaused` at start of `Run`): `paused = true`, `pausedAt = time.Now()`, `politenessTimer.Stop()`.
- Helper `shiftPausedTimers(now time.Time)`: computes `delta := now.Sub(pausedAt)`. If `delta > 0`, calls `frontier.ShiftBackoffs(delta)` (shifts `cooldownUntil` and every retry item's `nextRetryAt` across all hosts and rebuilds `delayedHeap` priorities) AND `c.urlManager.ShiftRetryingNextRetryAt(delta)` (shifts every `StatusRetrying` item's `NextRetryAt` in `URLManager`). Sets `pausedAt = now`.
- Call `shiftPausedTimers(now)` on:
  1. `cmdResume` (before setting `paused = false`)
  2. Before `doSaveCheckpoint` whenever `paused == true` (manual `cmdCheckpoint`, periodic `<-checkpointChan`, and `<-ctx.Done()` shutdown while paused) so checkpoint JSON `next_retry_at` timestamps preserve full remaining wait rather than decaying while paused!
  3. Before `handleCrawlResult` whenever `paused == true` so an in-flight worker returning a retryable failure while paused schedules `now + delay` *after* older timers have already been shifted up to `now`.

### Anti-Patterns to Avoid
- **Using `time.Sleep` inside `WorkerPool` or `Fetcher`:**Exhausts worker pool goroutines, blocks `Pause()`/`Stop()`, and prevents unrelated hosts from progressing.
- **Calling `rate.Limiter.Allow` / `Reserve` before `jobsChan <- nextJob` succeeds:** Consumes burst tokens while workers are busy or `Pause()` arrives.
- **Wrapping `http.Client.Timeout` with `%w` preserving `context.DeadlineExceeded`:** Causes `IsInterruptedError` to mistake per-request timeouts for controller shutdown, stranding URLs in `StatusInProgress`.
- **Non-pointer `int64`/`int` fields with `omitempty` for `DomainDelay`/`MaxRetries`:** Drops explicit `0` overrides in `checkpoint.json`, breaking unthrottled (`-domain-delay 0`) and zero-retry (`-max-retries 0`) recovery.
- **Using `host = u.Hostname()` instead of `host = normalized u.Host`:** Collides multiple local `httptest.Server` instances on `127.0.0.1:<port1>` vs `127.0.0.1:<port2>` into one rate-limit bucket.

## Don't Hand-Roll

| Problem | Don't Build | Use Instead | Why |
|---------|-------------|-------------|-----|
| Token-bucket pacing & dynamic rate updates | Custom timestamp arithmetic with burst refill bugs | `golang.org/x/time/rate` (`v0.16.0`) | Handles burst accumulation, sub-millisecond fractional tokens, `rate.Inf` unthrottled mode, and `SetLimitAt` smoothly `[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/golang.org/x/time@v0.16.0/rate/rate.go:25-332]` |
| HTTP-date `Retry-After` parsing | Custom date format string layouts | `net/http.ParseTime` | Parses all three RFC 9110 / HTTP/1.1 date formats (`IMF-fixdate`, `RFC850`, `ANSIC`) `[VERIFIED: go doc net/http.ParseTime]` |
| Min-heap priority queue | Linear slice scans on every select loop | `container/heap` | Clean `O(log N)` push/pop/fix/remove for delayed host wakeups and retry items |
| Concurrent PRNG for jitter | Global `math/rand.Seed` + mutex | `math/rand/v2` (`rand.Int64N`) | Lock-free concurrent-safe PRNG in Go 1.22+ stdlib `[VERIFIED: go doc math/rand/v2.Int64N]` |

**Key insight:** Token-bucket rate math, HTTP-date parsing, and heap maintenance have subtle edge cases (sub-second rounding, RFC850/ANSIC dates, thread-safe PRNG). Relying on `golang.org/x/time/rate` + Go stdlib keeps `frontier.go` and `backoff.go` compact, readable, and deterministic.

## Common Pitfalls

### Pitfall 1: `IsInterruptedError` Stranding Timed-Out Requests as `StatusInProgress`
**What goes wrong:** `http.Client.Timeout` wraps `context.DeadlineExceeded`. `Controller.handleCrawlResult` checks `IsInterruptedError(res.Error)` (`return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)` `[VERIFIED: internal/controller/worker.go:304-306]`) and skips both `MarkRetrying` and `MarkFailed`, leaving timed-out URLs stuck in `StatusInProgress` until the crawl hits an inconsistent state or exits.  
**Why it happens:** `WorkerPool.IsInterruptedError` cannot tell whether `context.DeadlineExceeded` came from `http.Client.Timeout` (per-request timeout) or `parentCtx` deadline expiration.  
**How to avoid:** In `Fetcher.Fetch`, inspect `ctx.Err()` first; only return `ctx.Err()` when the parent/worker `ctx` itself ended. When `ctx.Err() == nil` and `errors.Is(err, context.DeadlineExceeded)`, construct `fmt.Errorf("request timeout: %v", err)` (NOT `%w`) and set `res.Retryable = true`.  
**Warning signs:** Timeout retry unit test hangs or ends with `InProgress == 1`, `Retrying == 0`, `Failed == 0`.

### Pitfall 2: Existing `TestController_HandleCrawlResult_DrainPolicy` Breakage & Tight CI Timeouts
**What goes wrong:**
1. `TestController_HandleCrawlResult_DrainPolicy` (`ctrl.handleCrawlResult(successRes, &pendingJobs, false)` `[VERIFIED: internal/controller/controller_test.go:705]`) calls `handleCrawlResult` with `&pendingJobs`, which will fail to compile once `pendingJobs *[]Job` changes to `*HostFrontier`.
2. Default `DomainDelay = 500ms` slows multi-page mock tests: `scripts/run_e2e_mock.py`'s `check_full_cli_crawl` crawls 42 URLs (~21s at 500ms vs <1s at 0ms), `check_strict_http_500` would retry `/status-500` 3 times with random jitter up to 7s, and `TestController_RuntimePause_DeterministicMultiWorker` (`const workerCount = 3` waiting on `case <-workersReached: ... case <-time.After(3 * time.Second):` `[VERIFIED: internal/controller/pause_deterministic_test.go:38,116-120]`) waits for 3 concurrent workers on 1 host within 3s and completion of 8 URLs within 5s after resume.  
**How to avoid:**
- Update `TestController_HandleCrawlResult_DrainPolicy` to instantiate `*HostFrontier` and assert `frontier.Len() == 0`.
- Update `scripts/run_e2e_mock.py` bulk checks (`check_full_cli_crawl`, `check_duplicate_detection`, `check_server_pause_resume`) to pass `-domain-delay 0` / `"domain_delay_ms": 0` (per D-14), and pass `-domain-delay 0 -max-retries 0` in `check_strict_http_500`.
- Audit `TestController_RuntimePause_DeterministicMultiWorker` and `TestServer_RuntimePause_DeterministicOverHTTP` under `-race` (either pass explicit `DomainDelay: 0` in non-pacing deterministic pause tests or verify generous timing margins with `burst = min(workers, 3)`).  
**Warning signs:** Compilation failure on `controller_test.go:705`, or intermittent 3s/5s timeouts under `go test -race`.

### Pitfall 3: `Snapshot()` / `GetStatus()` Shallow Copy Pointer Aliasing on `NextRetryAt *time.Time`
**What goes wrong:** `URLManager.Snapshot()` currently documents `urlsCopy = append(urlsCopy, *item) // Value copy: item is a struct with non-pointer fields` (`[VERIFIED: internal/urlmanager/manager.go:249]`). Adding `NextRetryAt *time.Time` creates a pointer field shared between internal map entries and returned copies.  
**How to avoid:** Extract `cloneURLItem(item *URLItem) URLItem` that allocates a fresh `time.Time` copy whenever `item.NextRetryAt != nil`, and call it in `Snapshot`, `GetStatus`, `GetAllItems`, `GetBySequence`, `GetPendingItems`, `GetRetryingItems`, `GetFilteredURLs`, and `Restore`.  

### Pitfall 4: Early Termination When `inFlight == 0` While `StatusRetrying` or Rate-Limited Items Wait
**What goes wrong:** Leaving `len(pendingJobs) == 0 && inFlight == 0` or checking only `GetPendingItems()` on `-resume` causes `Controller.Run` to exit immediately while retries are waiting in backoff (`NextRetryAt` in the future) or hosts are cooling down (`429`).  
**How to avoid:**
- Termination condition in `Controller.Run` MUST be `frontier.Len() == 0 && inFlight == 0` (where `frontier.Len()` counts both queued `pending` AND `retrying` jobs across both ready and delayed hosts).
- On `-resume`, `Controller.Run` MUST load BOTH `c.urlManager.GetPendingItems()` AND `c.urlManager.GetRetryingItems()` before checking `if frontier.Len() == 0`.

### Pitfall 5: Legacy v1 Checkpoints & Explicit `0` (`-domain-delay 0`, `-max-retries 0`) Loss
**What goes wrong:** Using plain `int64`/`int` with `json:",omitempty"` causes `"domainDelayMs": 0` and `"maxRetries": 0` to be omitted from `checkpoint.json`, making resumed runs revert to `500ms` / `3`. Meanwhile, omitting `omitempty` breaks distinguishing legacy v1 checkpoints (which lacked both fields and should default to `500ms` / `3`).  
**How to avoid:** Use `*int64` (`json:"domainDelayMs,omitempty"`) and `*int` (`json:"maxRetries,omitempty"`) on `CheckpointConfig`, `*time.Duration` and `*int` on `controller.Config` and `ServiceOptions`/`StartCrawlRequest`, and `*int64`/`*int` on `StartCrawlRequestDTO` (while response DTOs `CrawlStatusResponseDTO` and `CrawlSessionResponseDTO` use non-pointer `int64` / `int` WITHOUT `omitempty`, mirroring `MaxDepth int \`json:"max_depth"\`` and `RespectRobots bool \`json:"respect_robots"\`` `[VERIFIED: internal/server/models.go:53-55,79-81]`).

### Pitfall 6: HTTP-date `Retry-After` 1-Second Truncation in Unit Tests & JS `0 || 500` Falsy Bug
**What goes wrong:**
1. `http.TimeFormat` has 1-second granularity (no milliseconds), so `time.Now().Add(2*time.Second).UTC().Format(http.TimeFormat)` can parse as `1.01s` later instead of `2.0s`. Unit tests asserting `Retry-After` HTTP-date delays must account for whole-second truncation (e.g., use injected `now` or `>= 1*time.Second` / `+65*time.Second` for the `> 60s` test).
2. In `web/js/app.js`, `parseInt(val, 10) || 500` silently turns valid `0` (`domain_delay_ms: 0` or `max_retries: 0`) into `500` / `3`! Always use `const parsed = parseInt(val ?? '500', 10); const v = Number.isNaN(parsed) ? 500 : parsed;` (mirroring `const parsedDepth = parseInt(inputMaxDepth?.value ?? '2', 10);` `[VERIFIED: web/js/app.js:251-254]`).

### Pitfall 7: `ValidateForRecovery` Rejecting `StatusRetrying` Checkpoints
**What goes wrong:** `ValidateForRecovery` (`case urlmanager.StatusPending, urlmanager.StatusInProgress, urlmanager.StatusCompleted, urlmanager.StatusFailed:` `[VERIFIED: internal/state/recovery.go:141-146]`) switches strictly on the 4 existing statuses and returns `unknown status "retrying"`, causing `LoadWithFallback` to quarantine a valid Phase 3 checkpoint as corrupt!  
**How to avoid:** Add `urlmanager.StatusRetrying` to `ValidateForRecovery`'s status switch and validate `item.RetryCount >= 0`, `DomainDelay == nil || *DomainDelay >= 0`, `MaxRetries == nil || *MaxRetries >= 0`.

## Code Examples

Verified patterns grounded in `golang.org/x/time@v0.16.0/rate/rate.go`, Go `1.27.3` stdlib docs, and CrawlSync's codebase:

### Non-Consuming `rate.Limiter` Peek & Dispatch Commit (`internal/controller/frontier.go`)
```go
// Source: golang.org/x/time@v0.16.0/rate/rate.go (TokensAt, AllowN, Every, SetLimitAt, Inf)
func newHostLimiter(delay time.Duration, burst int) *rate.Limiter {
	if burst < 1 {
		burst = 1
	}
	return rate.NewLimiter(rate.Every(delay), burst) // rate.Every(0) returns rate.Inf
}

func durationToOneToken(lim *rate.Limiter, at time.Time) time.Duration {
	if lim.Limit() == rate.Inf {
		return 0
	}
	tok := lim.TokensAt(at)
	if tok >= 1.0 {
		return 0
	}
	deficit := 1.0 - tok
	secs := deficit / float64(lim.Limit())
	d := time.Duration(math.Ceil(secs * float64(time.Second)))
	if d <= 0 {
		return time.Nanosecond
	}
	return d
}
```

### `Retry-After` Parser & Capped Full-Jitter Backoff (`internal/fetcher/fetcher.go`, `internal/controller/backoff.go`)
```go
// Source: Go stdlib net/http.ParseTime + strconv.ParseInt (RFC 9110 §10.2.3)
func parseRetryAfter(header string, now time.Time) (time.Duration, bool) {
	val := strings.TrimSpace(header)
	if val == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(val, 10, 64); err == nil {
		if secs < 0 {
			return 0, false
		}
		const maxSecs = math.MaxInt64 / int64(time.Second)
		if secs > maxSecs {
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(val); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// Full-jitter exponential backoff: rand[0, min(maxBackoff, base * 2^attempt)]
func fullJitterDelay(base, maxBackoff time.Duration, attempt int, randInt64N func(int64) int64) time.Duration {
	if base <= 0 || maxBackoff <= 0 {
		return 0
	}
	window := base
	for i := 0; i < attempt; i++ {
		if window >= maxBackoff/2 {
			window = maxBackoff
			break
		}
		window *= 2
	}
	if window > maxBackoff {
		window = maxBackoff
	}
	if randInt64N == nil {
		randInt64N = rand.Int64N // math/rand/v2
	}
	return time.Duration(randInt64N(int64(window) + 1))
}
```

### Go 1.23+ `politenessTimer` in `Controller.Run` (`internal/controller/controller.go`)
```go
// Source: go doc time.Timer.Reset / Stop (Go 1.23+ guarantees no stale tick on Reset/Stop)
politenessTimer := time.NewTimer(time.Hour)
politenessTimer.Stop()
defer politenessTimer.Stop()

for {
	if frontier.Len() == 0 && inFlight == 0 {
		break
	}

	var sendChan chan Job
	var timerChan <-chan time.Time
	var nextJob Job

	if !paused {
		now := time.Now()
		var fromRetry bool
		var ok bool
		var wakeAt time.Time
		nextJob, nextHost, fromRetry, ok, wakeAt = frontier.PeekReady(now)
		if ok {
			politenessTimer.Stop()
			sendChan = jobsChan
		} else if !wakeAt.IsZero() {
			waitDur := wakeAt.Sub(now)
			if waitDur < time.Millisecond {
				waitDur = time.Millisecond
			}
			politenessTimer.Reset(waitDur)
			timerChan = politenessTimer.C
		} else {
			politenessTimer.Stop()
		}
	} else {
		politenessTimer.Stop()
	}
	// select handles <-ctx.Done(), <-c.controlChan, sendChan <- nextJob, res := <-resultsChan, <-timerChan, <-checkpointChan
}
```

## State of the Art

| Old Approach | Current Approach | When Changed | Impact |
|--------------|------------------|--------------|--------|
| Pre-Go 1.23 `if !t.Stop() { select { case <-t.C: default: } }` before `t.Reset` | Go 1.23+ (`go 1.27.3` here) guarantees `Stop()` and `Reset()` clear stale timer ticks | Go 1.23 (Aug 2024) `[VERIFIED: go doc time.Timer.Reset]` | `politenessTimer` inside `Controller.Run` is race-free and concise without stale-tick races |
| `math/rand` global seeded RNG (lock contention / race hazard) | `math/rand/v2` (`rand.Int64N`) | Go 1.22 (Feb 2024) `[VERIFIED: go doc math/rand/v2.Int64N]` | Concurrency-safe, zero-boilerplate jitter generation |
| Flat `pendingJobs []Job` FIFO slice (`pendingJobs[1:]`) | Per-host queues + delayed min-heap + round-robin `HostFrontier` | Phase 3 | Eliminates head-of-line blocking across hosts and backing-array slice leak |

**Deprecated/outdated:**
- `math/rand.Seed`: deprecated in favor of `math/rand/v2`.
- Manual timer channel draining after `Stop()`: obsolete on unbuffered `NewTimer` channels in Go `>= 1.23`.

## Assumptions Log

| # | Claim | Section | Risk if Wrong |
|---|-------|---------|---------------|
| A1 | Selecting `burst = min(workers, 3)` (clamped `>= 1`) rather than fixed `2` (within Agent's Discretion per `03-CONTEXT.md`) | Standard Stack / Patterns | Very low — `03-CONTEXT.md` explicitly delegates fixed `2` vs `min(workers, 3)` to Agent's Discretion; `min(workers, 3)` ensures 1-worker runs pace strictly at `1 / effectiveDelay` while 2..20 worker runs permit brief 2–3 request bursts |
| A2 | Capping idle tracked host entries in `HostFrontier` at `4096` (evicting only idle, non-cooling-down hosts) prevents unbounded memory growth on large multi-domain crawls | Pattern 1 | Very low — normal single-domain crawls have 1 host; large crawls bound memory while keeping active/cooling-down hosts intact |

## Open Questions (RESOLVED)

1. **Wait: should a final permanent `429` or `Retry-After <= 60s` that fails due to `RetryCount >= maxRetries` (or `max_retries = 0`) still trigger a host-wide cooldown?**
   - **RESOLVED (Plan `03-04` Task 1):** Yes. Even when a URL exhausts `maxRetries` (or `max_retries == 0`) and is marked `StatusFailed`, `Controller.handleCrawlResult` calls `frontier.SetHostCooldown(hostKey, now.Add(cooldown), now)` whenever `allowNewPending && frontier != nil && (res.StatusCode == http.StatusTooManyRequests || (res.HasRetryAfter && !policy.ExceedsMax(res.RetryAfter)))` (using `res.RetryAfter` when `HasRetryAfter`, else `policy.FullJitter(res.RetryCount)`), ensuring sibling queued URLs on that host still respect D-10.
   - What we know: D-10 states "Apply a host-wide cooldown whenever any URL on that host returns `HTTP 429` or any `Retry-After` header (halting sibling dispatches to that host until cooldown expiry while sibling domains proceed unaffected)."

2. **Should `CrawlResult.Error` preserve `status_code` + `error_message` cleanly on `StatusRetrying` in `URLManager`?**
   - **RESOLVED (Plan `03-02` Task 1):** Yes. `URLManager.MarkRetrying` sets `StatusCode`, `ErrorMessage` (`err.Error()` when non-nil), `RetryCount`, and deep-copied UTC `NextRetryAt`, while `MarkCompletedWithMetadata` clears `item.ErrorMessage = ""` and `item.NextRetryAt = nil` (and `MarkInProgress` / `MarkFailed` clear `item.NextRetryAt = nil`) so recovered `200 OK` rows never display stale transient retry errors in URL Explorer.
   - What we know: `URLItem` displays `StatusCode` and `ErrorMessage` in URL Explorer (`web/js/components.js:240,244`).

## Environment Availability

| Dependency | Required By | Available | Version | Fallback |
|------------|------------|-----------|---------|----------|
| Go toolchain (`go`, `go vet`, `go test -race`) | Build, unit & race test suite | ✓ | `go1.27.3 windows/amd64` `[VERIFIED: go version]` | — |
| Python 3 (`python`) | `testsite/server.py`, `scripts/run_e2e_mock.py` | ✓ | `Python 3.14.5` (CI `3.12`) `[VERIFIED: python --version]` | — |
| PowerShell (`powershell`) | `scripts/ci.ps1` | ✓ | Windows PowerShell 5.1 `[VERIFIED: host shell]` | Individual `go` + `python` commands |
| Go Module Proxy (`golang.org/x/time@v0.16.0`) | Fetching/cached `golang.org/x/time` | ✓ | `v0.16.0` already in `GOMODCACHE` (`C:\Users\Zeeshaan\go\pkg\mod`) `[VERIFIED: go list -m]` | — |

**Missing dependencies with no fallback:** None.

## Validation Architecture

> `workflow.nyquist_validation` is `true` in `.planning/config.json`.

### Test Framework
| Property | Value |
|----------|-------|
| Framework | Go `testing` (`go test -race`) + Python 3 E2E harness (`scripts/run_e2e_mock.py`) |
| Config file | `scripts/ci.ps1` (local CI), `.github/workflows/ci.yml` (GitHub Actions CI) |
| Quick run command | `go test -count=1 -race ./internal/fetcher ./internal/urlmanager ./internal/state ./internal/controller ./internal/server` |
| Full suite command | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` |

### Phase Requirements → Test Map
| Req ID | Behavior | Test Type | Automated Command | File Exists? |
|--------|----------|-----------|-------------------|-------------|
| SCHED-01 | `HostFrontier` round-robin across ready hosts, non-blocking slow/cooling-down domains, `politenessTimer` wakeups, completion invariant `frontier.Len()==0 && inFlight==0`, instant `Pause()`/`Resume()`/`Stop()` | unit (`-race`) | `go test -count=1 -race ./internal/controller -run "TestHostFrontier_\|TestController_"` | ❌ Wave 0 (`frontier_test.go`) + ✅ (`controller_test.go`) |
| SCHED-02 | Per-domain token-bucket rate limiting across `1–20` workers (`500ms` default, `0` unthrottled, `max(userDelay, crawlDelay)` when `RespectRobots=true`, ignored when `RespectRobots=false`, burst `min(workers,3)`), `-domain-delay` & `domain_delay_ms` precedence | unit + integration (`-race`) + E2E | `go test -count=1 -race ./internal/controller ./internal/server ./cmd/crawlsync` + `python scripts/run_e2e_mock.py --strict-http-errors` | ❌ Wave 0 (new pacing tests) + ✅ (`handlers_test.go`, `service_test.go`, `run_e2e_mock.py`) |
| SCHED-03 | Transient errors (`429`, `5xx`, network timeouts, EOF/reset) retry; `errSSRFBlocked`/redirect/`context.Canceled` never retry; `Retry-After` (delta + HTTP-date, `>60s` immediate fail); full-jitter backoff (`1s..60s`); host-wide cooldown (`429`/`Retry-After`) vs per-URL retry (`5xx`/timeout); `StatusRetrying`; `Pause()`/`Resume()` timer shifting; checkpoint persistence & `-resume` / `-retry-failed` (`RetryCount=0`); `/flaky-503` & `/rate-limited-429` E2E | unit + integration (`-race`) + E2E | `go test -count=1 -race ./internal/fetcher ./internal/urlmanager ./internal/state ./internal/controller ./internal/server` + `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` | ✅ (existing test files extended in Wave 0) + ❌ Wave 0 (`backoff_test.go` / `frontier_test.go`) |

### Sampling Rate
- **Per task commit:** Targeted `go test -count=1 -race ./internal/<pkg>` (under 6 seconds)
- **Per wave merge:** `go vet ./...` and `go test -count=1 -race ./...` (~6 seconds per package; verified total baseline ~22s)
- **Phase gate:** Full `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` green before `/gsd-verify-work`

### Wave 0 Gaps
- [ ] `internal/controller/frontier_test.go` — `HostFrontier` unit tests (round-robin order, slow/cooling-down host isolation, `rate.Limiter` pacing & `CrawlDelay` composition, `ShiftBackoffs`, idle eviction)
- [ ] `internal/controller/backoff_test.go` — `FullJitter` bounds `[0, min(60s, 1s*2^attempt)]`, overflow safety, `Retry-After > 60s` fail behavior
- [ ] Update `internal/controller/controller_test.go` (`TestController_HandleCrawlResult_DrainPolicy` signature, plus timeout retry, host-wide 429 cooldown vs 5xx per-URL retry, pause-freeze duration accuracy)
- [ ] Update `internal/controller/recovery_test.go`, `internal/state/recovery_test.go`, `internal/urlmanager/manager_test.go` (StatusRetrying preservation, elapsed vs future `NextRetryAt`, `-retry-failed` reset `RetryCount=0`, legacy v1 & explicit `0` round-trip)
- [ ] Update `internal/fetcher/fetcher_test.go` (`Retry-After` delta/HTTP-date/overflow parsing, `http.Client.Timeout` retryable without `context.DeadlineExceeded` wrap, EOF/reset retryable, SSRF/cross-domain/`context.Canceled` non-retryable)
- [ ] Update `internal/server/handlers_test.go`, `internal/server/service_test.go` (`domain_delay_ms`, `max_retries`, `retrying` stats & `status=retrying` filter, `retry_count`/`next_retry_at` detail DTO, negative bounds 400 validation)
- [ ] Extend `testsite/server.py` (`/flaky-503`, `/rate-limited-429`) and `scripts/run_e2e_mock.py` (bulk `-domain-delay 0` + Phase 3 E2E checks)

## Security Domain

> `security_enforcement` is `true` in `.planning/config.json`.

### Applicable ASVS Categories

| ASVS Category | Applies | Standard Control |
|---------------|---------|-----------------|
| V2 Authentication | no | Single-node crawler without user accounts (local operator server) |
| V3 Session Management | no | Crawl session IDs are local operational identifiers, not auth tokens |
| V4 Access Control | yes | `AllowLocal` remains omitted from `StartCrawlRequestDTO` (`// Note: allow_local is intentionally omitted to maintain server-side SSRF safety.` `[VERIFIED: internal/server/models.go:30]`); `var errSSRFBlocked = errors.New("SSRF policy blocked")` (`[VERIFIED: internal/fetcher/fetcher.go:42]`) and `errCrossDomainRedirect` are never retried (D-05); `ValidateForRecovery` enforces SSRF checks on recovered `StatusRetrying` URLs as well |
| V5 Input Validation | yes | Reject negative `-domain-delay`, `-max-retries`, `domain_delay_ms < 0` (plus `time.Duration` overflow check), `max_retries < 0`, and negative checkpoint `DomainDelay`/`MaxRetries`/`RetryCount`; safely parse untrusted `Retry-After` headers without int64 overflow or panic; never truncate `Retry-After > 60s` (fail immediately per D-07); escape `error_message` / retry metadata via `Components.escapeHTML` (`escapeHTML(str)` `[VERIFIED: web/js/components.js:12-20]`, `${this.escapeHTML(item.error_message)}` `[VERIFIED: web/js/components.js:240]`) |
| V6 Cryptography | no | `math/rand/v2` jitter is non-cryptographic scheduling randomness |

### Known Threat Patterns for Go Web Crawler (Rate Limiting & Retry Layer)

| Pattern | STRIDE | Standard Mitigation |
|---------|--------|---------------------|
| Retry amplification / DoS against internal or SSRF-blocked targets | Denial of Service / Tampering | Never set `Retryable = true` on `errSSRFBlocked`, `errCrossDomainRedirect`, `errTooManyRedirects`, invalid schemes, or parent `context.Canceled` (D-05); bound retries to `max_retries` (default 3) |
| Infinite crawl stall via hostile `Retry-After: 99999999` or large HTTP-date | Denial of Service | Safely overflow-check `strconv.ParseInt` and mark `StatusFailed` immediately if `Retry-After > 60s` (`Retry-After exceeds max backoff`, D-07) |
| Bypassing rate limit or retry bounds via checkpoint tampering (`checkpoint.json`) | Tampering | `ValidateForRecovery` rejects negative `DomainDelay`, `MaxRetries`, and `RetryCount`, validates `StatusRetrying` URLs against `SameDomainOnly` and `isDisallowedHostname`, and enforces `const SchemaVersion = 1` (`[VERIFIED: internal/state/checkpoint.go:19]`, `[VERIFIED: internal/state/recovery.go:89-205]`) |
| Unbounded per-host limiter / queue memory growth on broad crawls | Denial of Service | Bounded idle host eviction in `HostFrontier` + existing `MaxPages` cap (`if stats.TotalDiscovered >= c.config.MaxPages { return }` `[VERIFIED: internal/controller/controller.go:622-626]`) |
| Integer overflow / crash on negative JSON `domain_delay_ms` / `max_retries` | Tampering / DoS | Strict decoding (`DisallowUnknownFields`) + explicit `< 0` and overflow guards in `handleCrawlStart` and `startSessionInternal` |

## Sources

### Primary (HIGH confidence)
- `golang.org/x/time@v0.16.0` (`rate/rate.go`, `go.mod`) — inspected directly in `C:\Users\Zeeshaan\go\pkg\mod\golang.org\x\time@v0.16.0` + verified via `go list -m -json -versions golang.org/x/time@latest`
- Go `1.27.3` stdlib docs verified via `go doc`: `time.Timer.Reset`, `time.Timer.Stop`, `net/http.ParseTime`, `math/rand/v2.Int64N`
- Codebase source files read directly in full:
  - `internal/controller/controller.go`, `internal/controller/worker.go`, `internal/controller/controller_test.go`, `internal/controller/pause_deterministic_test.go`, `internal/controller/recovery_test.go`
  - `internal/fetcher/fetcher.go`, `internal/fetcher/robots.go`, `internal/fetcher/fetcher_test.go`, `internal/fetcher/robots_test.go`
  - `internal/urlmanager/manager.go`, `internal/urlmanager/normalize.go`, `internal/urlmanager/manager_test.go`, `internal/urlmanager/query_test.go`
  - `internal/state/checkpoint.go`, `internal/state/recovery.go`, `internal/state/checkpoint_test.go`, `internal/state/recovery_test.go`
  - `internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`, `internal/server/handlers_url.go`, `internal/server/server.go`, `internal/server/middleware.go`, `internal/server/handlers_test.go`, `internal/server/service_test.go`, `internal/server/pause_http_test.go`, `internal/server/recovery_server_test.go`, `internal/server/server_test.go`
  - `cmd/crawlsync/main.go`, `internal/parser/links.go`, `web/index.html`, `web/fs.go`, `web/css/styles.css`, `web/js/api.js`, `web/js/app.js`, `web/js/components.js`, `web/js/dashboard.js`
  - `testsite/server.py`, `testsite/index.html`, `testsite/sitemap.html`, `scripts/run_e2e_mock.py`, `scripts/ci.ps1`, `.github/workflows/ci.yml`, `go.mod`, `.planning/PROJECT.md`, `.planning/REQUIREMENTS.md`, `.planning/ROADMAP.md`, `.planning/STATE.md`, `.planning/config.json`, `.planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-CONTEXT.md`
- Baseline test runs verified in session: `go vet ./...`, `go test -count=1 -race ./...` (all pass), `python scripts/run_e2e_mock.py --strict-http-errors` (all pass)

### Secondary (MEDIUM confidence)
- [RFC 9110 Section 10.2.3: Retry-After](https://www.rfc-editor.org/rfc/rfc9110) — verified via `search_web` (`HTTP-date` / `delay-seconds` `1*DIGIT` syntax)
- [pkg.go.dev/golang.org/x/time/rate](https://pkg.go.dev/golang.org/x/time/rate) — verified via `search_web`

### Tertiary (LOW confidence)
- None

## Metadata

**Confidence breakdown:**
- Standard stack: HIGH — `golang.org/x/time@v0.16.0` verified via Go module proxy and inspected directly in `GOMODCACHE`; Go 1.27.3 stdlib semantics verified via `go doc`
- Architecture: HIGH — mapped line-by-line across `Controller`, `WorkerPool`, `Fetcher`, `URLManager`, `CheckpointManager`, `CrawlerService`, CLI, `web/`, and `testsite/`/`scripts/`
- Pitfalls: HIGH — all critical integration hazards (`IsInterruptedError` vs `http.Client.Timeout`, non-consuming `TokensAt` peek, `u.Host` key vs `u.Hostname()`, `URLItem.NextRetryAt` deep copy, pointer `0`-preservation, existing test updates) directly verified in source

**Research date:** 2026-12-16  
**Valid until:** 2027-01-15 (30 days — stable Go module and stdlib APIs)
