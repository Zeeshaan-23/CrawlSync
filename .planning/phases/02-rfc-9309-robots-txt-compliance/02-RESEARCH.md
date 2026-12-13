# Phase 2: RFC 9309 robots.txt Compliance - Research

**Researched:** 2026-12-13
**Domain:** RFC 9309 Robots Exclusion Protocol, `singleflight` coalescing, SSRF-safe HTTP fetching, bounded LRU TTL caching (Go)
**Confidence:** HIGH

<user_constraints>
## User Constraints (from CONTEXT.md)

### Locked Decisions
- **D-01:** When a URL is blocked by `robots.txt`, mark it `StatusFailed` (`"failed"`) in `URLManager` with a standardized `ErrorMessage` prefix (`"robots.txt disallowed"`) and track a `RobotsBlocked` counter in stats/logs—preserving full backward compatibility with the existing `URLStatus` schema, checkpoints, and dashboard UI.
- **D-02:** `RespectRobots` defaults to `true` across CLI (`cmd/crawlsync/main.go`), `Controller.Config`, and `CrawlerService` (ensuring safe-by-default crawling for arbitrary sites in Phase 6). Provide an opt-out `-ignore-robots` CLI flag and `respect_robots` DTO field (`*bool`, default `true`) for controlled local benchmarks/tests.
- **D-03:** Cap parsed `Crawl-delay` values at `30s` (`MaxCrawlDelay = 30 * time.Second`) so hostile directives cannot stall crawls. Return the parsed `CrawlDelay` in `FetchResult` / `CrawlResult` so Phase 3's `HostFrontier` enforces it without blocking workers.
- **D-04:** Add `/robots.txt` (with a `Disallow: /robots-blocked.html` rule) and `/robots-blocked.html` to `testsite/server.py` (keeping the 37 static `.html` files and 42 discovered URLs invariant intact) and add a dedicated `robots.txt` E2E verification check in `scripts/run_e2e_mock.py`.

### Agent's Discretion
- Exact LRU cache capacity (e.g., 1,024 hosts), `singleflight` key normalization (`scheme://host`), and whether `temoto/robotstxt` + `golang.org/x/sync/singleflight` are added to `go.mod` cleanly.

### Deferred Ideas (OUT OF SCOPE)
- Non-blocking `Crawl-delay` pacing & `HostFrontier` scheduler — Phase 3 (`SCHED-01`, `SCHED-02`)
- `Sitemap:` extraction from `robots.txt` — `v2` (`POLITE-03`)
- Any-Site $\to$ Markdown + Images ZIP export web app — planned Phase 6 target
</user_constraints>

<phase_requirements>
## Phase Requirements

| ID | Description | Research Support |
|----|-------------|------------------|
| POLITE-01 | `RobotsCache` (`internal/fetcher/robots.go`) fetches, parses (RFC 9309 via `temoto/robotstxt`), and caches `robots.txt` per host (24h TTL, bounded LRU, 500 KiB body cap, `singleflight` dedup, SSRF-safe transport) | Verified `github.com/temoto/robotstxt@v1.1.2` + `golang.org/x/sync@v0.25.0` (`singleflight`), stdlib `container/list` LRU (`1024` hosts, `24h` TTL / `5m` negative TTL), `io.LimitReader` `500 * 1024` bytes cap, shared `Fetcher` `*http.Transport` + SSRF `checkRedirect` capped at 5 hops |
| POLITE-02 | Crawler enforces `Disallow`/`Allow` path rules (`4xx` = allow-all, `5xx` = fail-closed temporary disallow) and bounded `Crawl-delay` directives | Pre-fetch `RobotsCache.Check(ctx, job.URL)` in `WorkerPool.processJob` using `parsedURL.RequestURI()`, `FromStatusAndBytes` semantics (`4xx` allow-all, `5xx`/network timeout fail-closed), `MaxCrawlDelay = 30 * time.Second` cap on `CrawlDelay`, `StatusFailed` + `"robots.txt disallowed"` prefix + `RobotsBlocked` stats counter |
</phase_requirements>

## Project Constraints

Neither `./GEMINI.md` nor `./.agents/GEMINI.md` exists in the repository (verified by directory inspection). Project-level operational constraints from `.planning/PROJECT.md`, `PROJECT_CONTEXT.md`, and `NOTES.md`:
- **Git workflow:** Manual commits only — do NOT run `git commit` or `git push` without explicit user approval `[VERIFIED: .planning/PROJECT.md:46]`, `[VERIFIED: NOTES.md:4]`.
- **Language & dependency discipline:** Go `1.27.3` (`1.22+` compatible) with minimal dependencies; stdlib preferred where clean `[VERIFIED: go.mod:1-5]`, `[VERIFIED: .planning/PROJECT.md:47]`.
- **Concurrency correctness:** Never hold a mutex during network or file I/O; workers never mutate `URLManager` directly; all changes must pass `go vet ./...` and `go test -count=1 -race ./...` `[VERIFIED: .planning/PROJECT.md:48]`, `[VERIFIED: PROJECT_CONTEXT.md:72-78]`.
- **Testing focus:** Prioritize deterministic verification on `testsite/` mock site and `scripts/run_e2e_mock.py` `[VERIFIED: NOTES.md:5]`, `[VERIFIED: MISSION.md:14]`.

## Summary

Phase 2 adds RFC 9309 `robots.txt` compliance across the fetcher, worker execution, configuration, stats observability, and mock-site E2E suite without introducing blocking sleeps into workers or breaking existing checkpoint/API contracts. In CrawlSync's current CSP architecture, `Controller.Run` dispatches `Job` items over an unbuffered `jobsChan` to `WorkerPool`, where `WorkerPool.processJob` calls `Fetcher.Fetch` and returns a `CrawlResult` to `Controller.handleCrawlResult` `[VERIFIED: internal/controller/controller.go:243-358]`, `[VERIFIED: internal/controller/worker.go:164-208]`. Inserting `RobotsCache.Check(ctx, job.URL)` at the start of `WorkerPool.processJob` keeps all `/robots.txt` network I/O off the `Controller.Run` event loop, preserves instantaneous `Pause()`/`Stop()` responsiveness, and keeps `Fetcher.Fetch` clean and path-agnostic for future non-HTML assets (Phase 6).

Two new minimal Go dependencies (`github.com/temoto/robotstxt@v1.1.2` and `golang.org/x/sync@v0.25.0`) plus Go stdlib `container/list` provide RFC 9309 rule matching, `Crawl-delay` parsing, `singleflight.DoChan` request coalescing, and bounded LRU eviction with zero framework bloat. Directly inspecting `temoto/robotstxt@v1.1.2` and `golang.org/x/sync@v0.25.0` source code exposed several subtle integration hazards that planning must address explicitly: calling `RobotsData.FindGroup().Test()` instead of `RobotsData.TestAgent()` silently bypasses `5xx` `disallowAll` enforcement; `temoto/robotstxt` returns `*ParseError` on malformed directives; `singleflight` fetches must use a cache-level context (canceled by `RobotsCache.Close()` on shutdown) rather than a single caller's `ctx`; and defaulting `Controller.Config.RespectRobots` to `true` requires `*bool` (mirroring `StartCrawlRequest.SameDomain` and `MaxDepth`) so zero-value Go structs, legacy v1 checkpoints, and existing unit tests behave safely and predictably.

**Primary recommendation:** Implement `RobotsCache` in `internal/fetcher/robots.go` using `temoto/robotstxt@v1.1.2`, `golang.org/x/sync/singleflight.Group.DoChan`, a mutex-guarded `container/list` LRU (`1,024` hosts, `24h` TTL / `5m` negative TTL), `500 KiB` body cap, and `Fetcher`'s shared SSRF `*http.Transport` + 5-hop SSRF `checkRedirect`; enforce it in `WorkerPool.processJob` when `RespectRobots` (`*bool`, default `true`) is enabled.

## Architectural Responsibility Map

| Capability | Primary Tier | Secondary Tier | Rationale |
|------------|-------------|----------------|-----------|
| `/robots.txt` fetch, SSRF dial/redirect guard, 500 KiB read cap, `singleflight` dedup, LRU cache | Fetcher (`internal/fetcher/robots.go`, `fetcher.go`) | — | Network I/O and SSRF boundaries live exclusively in `internal/fetcher`; prevents circular imports (`controller` -> `fetcher`) and reuses `Fetcher`'s hardened transport `[VERIFIED: internal/fetcher/fetcher.go:85-166]` |
| Pre-fetch `robots.txt` check & `CrawlDelay` extraction | Worker Execution (`internal/controller/worker.go`) | — | Keeps blocking `/robots.txt` I/O off `Controller.Run`'s single-owner CSP loop `[VERIFIED: internal/controller/controller.go:281-365]` |
| Blocked URL status marking (`StatusFailed`), `RobotsBlocked` stats aggregation, checkpoint persistence | URLManager & State (`internal/urlmanager/manager.go`, `internal/state/checkpoint.go`) | Controller (`internal/controller/controller.go`) | `Controller` remains the sole mutator of `URLManager`; `URLManager` owns canonical `Stats` and `Snapshot` consistency `[VERIFIED: internal/urlmanager/manager.go:199-266]` |
| `CrawlDelay` propagation for future per-host pacing | Worker -> Controller (`FetchResult`, `CrawlResult`) | — | Surfaced on `CrawlResult` in Phase 2 (`MaxCrawlDelay = 30s`); consumed by Phase 3 `HostFrontier` without worker sleeping `[VERIFIED: .planning/phases/02-rfc-9309-robots-txt-compliance/02-CONTEXT.md:30]` |
| `-ignore-robots` CLI flag, `respect_robots` API DTO, `robots_blocked` stats DTO | CLI & API (`cmd/crawlsync/main.go`, `internal/server/`) | Dashboard (`web/`, optional) | Operator/client configuration enters via CLI flags and strict `StartCrawlRequestDTO` JSON decoding `[VERIFIED: internal/server/handlers.go:185-188]` |

## Standard Stack

### Core
| Library | Version | Purpose | Why Standard |
|---------|---------|---------|--------------|
| `github.com/temoto/robotstxt` | `v1.1.2` | `robots.txt` parsing, `Allow`/`Disallow` matching, `Crawl-delay` extraction, `2xx`/`4xx`/`5xx` helpers | De facto Go `robots.txt` library; parses `Crawl-delay` floats natively alongside Google/RFC 9309 rule matching and status helpers `[VERIFIED: go list -m -json -versions]`, `[CITED: pkg.go.dev/github.com/temoto/robotstxt]` |
| `golang.org/x/sync` (`singleflight`) | `v0.25.0` | Per-host `/robots.txt` request coalescing (`DoChan`) | Official Go extended stdlib; prevents thundering-herd `/robots.txt` stampedes across 1–20 concurrent workers `[VERIFIED: go list -m -json -versions]`, `[CITED: pkg.go.dev/golang.org/x/sync/singleflight]` |
| Go stdlib (`container/list`, `net/http`, `io`, `sync`) | Go `1.27.3` | Bounded LRU cache (`1024` hosts), `500 KiB` `io.LimitReader`, SSRF transport reuse | Zero external LRU dependency; simple doubly-linked list + map guarded by `sync.Mutex` `[VERIFIED: go version]` |

### Supporting
| Library | Version | Purpose | When to Use |
|---------|---------|---------|-------------|
| `net/http/httptest` (stdlib) | Go `1.27.3` | Deterministic mock origin servers in unit/race tests | Testing `singleflight` request count `== 1`, `4xx`/`5xx`/timeout/redirect matrices, 500 KiB truncation, `Crawl-delay` capping |
| Python 3 stdlib (`testsite/server.py`, `scripts/run_e2e_mock.py`) | Python `3.14.5` | Local mock HTTP site & E2E verification harness | End-to-end verification of `/robots.txt` disallow and `-ignore-robots` opt-out in CI |

### Alternatives Considered
| Instead of | Could Use | Tradeoff |
|------------|-----------|----------|
| `github.com/temoto/robotstxt@v1.1.2` | `github.com/jimsmart/grobotstxt` or `0x51-dev/robots` or custom parser | Strict RFC 9309 parsers omit `Crawl-delay` (requiring a custom pre-pass); custom parsing risks edge-case bugs with BOM, comments, wildcards, `$`, and group merging |
| Stdlib `container/list` + `map` LRU | `github.com/hashicorp/golang-lru/v2` | Adding another external dependency for a ~40-line mutex-protected LRU contradicts CrawlSync's minimal-dependency preference `[VERIFIED: .planning/PROJECT.md:47]` |

**Installation:**
```bash
go get github.com/temoto/robotstxt@v1.1.2
go get golang.org/x/sync@v0.25.0
```

**Version verification:**
- `github.com/temoto/robotstxt`: `v1.1.2` (`2021-03-31T21:06:27Z`, Go `1.11+`), verified via `go list -m -json -versions github.com/temoto/robotstxt@latest` `[VERIFIED: go list -m -json -versions]`.
- `golang.org/x/sync`: `v0.25.0` (`2026-10-15T16:17:03Z`, Go `1.26.0`), verified via `go list -m -json -versions golang.org/x/sync@latest` `[VERIFIED: go list -m -json -versions]`. Note: `golang.org/x/sync/singleflight` has zero non-stdlib transitive dependencies (`go.mod` in `golang.org/x/sync@v0.25.0` requires no external packages).

## Package Legitimacy Audit

> Note on seam verification: `gsd-tools query package-legitimacy check` currently supports `--ecosystem <npm|pypi|crates>` only and returned `Error: Usage: gsd-tools package-legitimacy check --ecosystem <npm|pypi|crates> <pkg1> ...` for `--ecosystem go`. Legitimacy for Go modules was verified directly against the official Go module proxy (`go list -m -json -versions`), `pkg.go.dev` search, and by downloading and reading the module source files in `GOMODCACHE`.

| Package | Registry | Published | Downloads / Provenance | Source Repo / Origin | Verdict | Disposition |
|---------|----------|-----------|------------------------|----------------------|---------|-------------|
| `github.com/temoto/robotstxt` (`v1.1.2`) | Go Module Proxy / `pkg.go.dev` | `2021-03-31` | Standard Go robots.txt library; referenced in `02-CONTEXT.md` & `REQUIREMENTS.md` (`POLITE-01`) | `github.com/temoto/robotstxt` (source inspected in `GOMODCACHE`) | Verified (`go.mod`-free pure Go) | Approved |
| `golang.org/x/sync` (`v0.25.0`) | Go Module Proxy / `pkg.go.dev` | `2026-10-15` | Official Go project extended-stdlib (`golang.org/x/*`); referenced in `02-CONTEXT.md` | `https://go.googlesource.com/sync` (`Origin` verified by `go mod download -json`) | Verified (official Go team) | Approved |

**Packages removed due to SLOP verdict:** none  
**Packages flagged as suspicious SUS:** none

## Architecture Patterns

### System Architecture Diagram

```
[Controller.Run] (single-owner CSP loop)
   │  dispatches Job{URL, Depth} via unbuffered jobsChan
   ▼
[WorkerPool.processJob]
   │
   ├─► respectRobots == false ───────────────────────────────────────────┐
   │                                                                     │
   └─► respectRobots == true                                             │
         ▼                                                               │
   [RobotsCache.Check(ctx, rawURL)]                                      │
     │  1. Normalize authority key: scheme://host (strip :80 / :443)     │
     │  2. Check mutex-protected LRU cache (valid & !expired)            │
     │     ├─ HIT  ──► release lock ──► evaluate TestAgent + CrawlDelay  │
     │     └─ MISS ──► singleflight.DoChan(key, fetchAndCache)           │
     │                   │ (one goroutine fetches GET /robots.txt        │
     │                   │  via Fetcher's SSRF Transport + 5-hop         │
     │                   │  checkRedirect + 500 KiB LimitReader)         │
     │                   ├─ 2xx ──► FromBytes (TTL 24h)                  │
     │                   ├─ 4xx / >5 redirects ──► allowAll (TTL 24h)    │
     │                   ├─ 5xx / timeout / net err ──► fail-closed (5m) │
     │                   └─ SSRF block / caller ctx.Err() ──► error      │
     │                                                                   │
     ├─ Allowed == false (rule or 5xx/timeout fail-closed)               │
     │     └─► return CrawlResult{Error: "robots.txt disallowed: ..."}   │
     │           ▼                                                       │
     │     [Controller.handleCrawlResult]                                │
     │       └─► URLManager.MarkFailed (StatusFailed, RobotsBlocked++)   │
     │                                                                   │
     └─ Allowed == true (captures CrawlDelay capped at MaxCrawlDelay 30s)│
           ▼                                                             │
     [Fetcher.Fetch(ctx, job.URL)] ◄─────────────────────────────────────┘
           │
           ▼
     savePageToDisk ──► parser.ExtractLinks ──► CrawlResult{CrawlDelay, ...}
```

### Recommended Project Structure

```
internal/
├── fetcher/
│   ├── fetcher.go          # Add CrawlDelay to FetchResult; extract shared SSRF checkRedirect helper
│   ├── fetcher_test.go     # Existing HTTP/SSRF tests
│   ├── robots.go           # NEW: RobotsCache, RobotsConfig, RobotsDecision, bounded LRU + singleflight
│   └── robots_test.go      # NEW: Concurrency/singleflight, RFC 9309 status, LRU, TTL, 500 KiB, SSRF tests
├── controller/
│   ├── controller.go       # Config.RespectRobots (*bool), RobotsCache lifecycle (defer Close), checkpoint cfg
│   ├── worker.go           # CrawlResult.CrawlDelay, WorkerPool pre-fetch RobotsCache.Check
│   └── controller_test.go  # New robots integration tests + fix TestController_MaxPages_SeedOnly expectation
├── urlmanager/
│   ├── manager.go          # Stats.RobotsBlocked, RobotsBlockedErrorPrefix constant, GetStats/Snapshot aggregation
│   └── manager_test.go     # RobotsBlocked counting & Restore(RetryFailed) tests
├── state/
│   ├── checkpoint.go       # CheckpointConfig.RespectRobots (*bool, omitempty for v1 compatibility)
│   └── recovery_test.go    # Legacy v1 checkpoint (nil RespectRobots) & explicit false recovery tests
├── server/
│   ├── models.go           # StartCrawlRequestDTO.RespectRobots (*bool), CrawlStatsResponseDTO.RobotsBlocked, status/session DTOs
│   ├── service.go          # ServiceOptions.DefaultRespectRobots (*bool), StartCrawlRequest.RespectRobots (*bool), status/session propagation
│   ├── handlers.go         # Wire respect_robots & robots_blocked in handleCrawlStart / handleCrawlStats / handleCrawlStatus
│   └── handlers_test.go    # DTO validation, default true, opt-out false, stats exposure tests
cmd/crawlsync/
│   └── main.go             # -ignore-robots flag, RespectRobots wiring (new + resume + serve), CLI stats print
testsite/
│   └── server.py           # Dynamic /robots.txt and /robots-blocked.html routes (before _resolve_page)
scripts/
    └── run_e2e_mock.py     # Health assertions + check_robots_compliance (blocked by default + allowed with -ignore-robots)
```

### Pattern 1: Singleflight-Coalesced `RobotsCache` with Decoupled Fetch Context & Bounded LRU

**What:** Coalesce concurrent `/robots.txt` fetches per `scheme://host` using `singleflight.Group.DoChan`, store parsed `*robotstxt.RobotsData` (or temporary disallow marker) in a bounded `container/list` LRU cache under `sync.Mutex`, and reuse `Fetcher`'s SSRF-hardened `*http.Transport` and redirect validator.  
**When to use:** Always when `RespectRobots` is `true` (default).  

**Key design details:**
1. **Normalized authority key (`scheme://host`):**
   - Lowercase `scheme` (`http` or `https`) and `host`.
   - Strip default ports (`:80` for `http`, `:443` for `https`); preserve non-default ports (critical for `127.0.0.1:<port>` in `testsite` and `httptest.Server`).
   - Strip userinfo (`u.User`) when constructing `<scheme>://<host>/robots.txt`.
2. **Thread-safe LRU (`sync.Mutex`, NOT `RLock`):**
   - Cache hits call `lruList.MoveToFront(elem)`, which mutates list pointers. Using `sync.Mutex` around the short in-memory map/list lookup prevents data races under `-race`.
   - Capacity default `1,024` hosts (`DefaultRobotsCacheCapacity = 1024`), evicting `lruList.Back()` on overflow.
3. **Two-tier TTL (`TTL = 24h`, `NegativeTTL = 5m`):**
   - `2xx` parsed rules, `4xx` allow-all, and `>5` redirects allow-all expire after `24 * time.Hour` (RFC 9309 maximum cache duration).
   - `5xx` responses and non-SSRF transport timeouts/network errors cache a fail-closed temporary disallow entry for `5 * time.Minute` (`NegativeTTL`), preventing origin hammering while allowing transient recovery without stalling a host for 24 hours.
4. **Decoupled `DoChan` fetch context + `Close()`:**
   - Inside `singleflight.DoChan(key, fn)`, `fn` derives `fetchCtx, cancel := context.WithTimeout(rc.baseCtx, rc.timeout)` rather than inheriting Worker 1's `ctx`. Each caller selects on `<-ctx.Done()` vs `<-ch`.
   - `RobotsCache.Close()` cancels `rc.baseCtx`, which `Controller.Run` invokes via `defer` (and on `ctx.Done()` before returning) so `Controller.Stop()` immediately aborts in-flight `/robots.txt` HTTP handlers and `httptest.Server.Close()` never hangs.
   - Store the cache entry inside `fn` **before** returning from `singleflight`, eliminating any miss window between `singleflight` map cleanup and cache insertion.

### Pattern 2: Shared SSRF Transport & 5-Hop Cross-Host `/robots.txt` Redirects

**What:** Extract redirect validation in `internal/fetcher/fetcher.go` into a shared helper parameterized by `(maxRedirects int, sameDomainOnly bool, tooManyErr error)`.  
**Why:** `Fetcher`'s current `CheckRedirect` caps at 10 redirects and enforces `cfg.SameDomainOnly` against `cfg.SeedHost` `[VERIFIED: internal/fetcher/fetcher.go:123-166]`. Per RFC 9309 §2.3.1.2, `/robots.txt` crawlers should follow at least 5 consecutive redirects (including cross-authority redirects, e.g., to a CDN) and treat `> 5` redirects as unavailable (allow-all). Reusing `f.client.Transport` (`Proxy: nil` when `!AllowLocal`, dial-time DNS + `isDisallowedIP` check) `[VERIFIED: internal/fetcher/fetcher.go:80-118]` and sharing SSRF redirect validation (`http`/`https` only, `!AllowLocal` host/IP/DNS validation) guarantees zero SSRF bypass while honoring RFC 9309 cross-host `/robots.txt` redirects.

### Pattern 3: `RespectRobots *bool` Across Config, DTOs, and Checkpoints

**What:** Mirror CrawlSync's existing `SameDomain *bool` and `MaxDepth *int` pointer conventions (`StartCrawlRequestDTO`, `StartCrawlRequest`, `c90faf6`) using `RespectRobots *bool` in `controller.Config`, `state.CheckpointConfig`, `server.ServiceOptions` (`DefaultRespectRobots *bool`), `server.StartCrawlRequest`, and `server.StartCrawlRequestDTO`.  
**Why:**
- Go's zero value for `bool` is `false`, which would silently disable `robots.txt` compliance whenever a struct literal omits the field (violating D-02) and would decode legacy v1 checkpoints (which lack `"respectRobots"`) as `false`!
- Using `*bool` makes `nil` unambiguously mean "inherit default (`true`) or checkpoint setting on resume", while `&false` explicitly serializes `"respectRobots": false` even with `json:"respectRobots,omitempty"`.
- Output DTOs (`CrawlStatusResponseDTO`, `CrawlSessionResponseDTO`, `CrawlStatusInfo`, `CrawlSessionInfo`) expose resolved `RespectRobots bool` **without** `omitempty` (matching `SameDomain` and `MaxDepth` after `c90faf6`) so `false` is always visible in API JSON responses `[VERIFIED: internal/server/models.go:46-82]`.

### Pattern 4: Backward-Compatible `RobotsBlocked` Accounting in `URLManager`

**What:** Keep `URLStatus` strictly `{StatusPending = "pending", StatusInProgress = "in_progress", StatusCompleted = "completed", StatusFailed = "failed"}` (`StatusPending URLStatus = "pending"`, `StatusInProgress URLStatus = "in_progress"`, `StatusCompleted URLStatus = "completed"`, `StatusFailed URLStatus = "failed"` `[VERIFIED: internal/urlmanager/manager.go:17-22]`). When `RobotsCache` disallows a URL, `WorkerPool.processJob` returns an error wrapped/prefixed with `"robots.txt disallowed"` (`RobotsBlockedErrorPrefix = "robots.txt disallowed"`). `Controller.handleCrawlResult` calls `c.urlManager.MarkFailed(res.URL, res.StatusCode, res.Error)` (`c.urlManager.MarkFailed(res.URL, res.StatusCode, res.Error)` `[VERIFIED: internal/controller/controller.go:497]`). `URLManager.GetStats()` and `URLManager.Snapshot()` increment `stats.Failed++` AND, when `strings.HasPrefix(item.ErrorMessage, RobotsBlockedErrorPrefix)`, increment `stats.RobotsBlocked++`.  
**Why:** Preserves `TotalDiscovered == Pending + InProgress + Completed + Failed`, keeps `state.ValidateForRecovery`'s status switch (`case urlmanager.StatusPending, urlmanager.StatusInProgress, urlmanager.StatusCompleted, urlmanager.StatusFailed:` `[VERIFIED: internal/state/recovery.go:141-146]`) and `server/handlers_url.go`'s `validStatuses` (`string(urlmanager.StatusPending)`, `StatusInProgress`, `StatusCompleted`, `StatusFailed` `[VERIFIED: internal/server/handlers_url.go:14-19]`) untouched, preserves `RobotsBlocked` counts across checkpoint save/load, and works cleanly with `RestoreOptions{RetryFailed: true}` (`item.ErrorMessage = ""` `[VERIFIED: internal/urlmanager/manager.go:378-384]`).

### Pattern 5: Dynamic Mock-Site Routes Without Disturbing E2E Invariants

**What:** Handle `/robots.txt` and `/robots-blocked.html` (plus optionally `/robots-test.html` linking to `/robots-blocked.html` and `/page1.html` for link-discovery E2E testing) as dynamic routes inside `DelayedCrawlTestHandler._handle_request` before `self._resolve_page(requested_path)` (`if requested_path.split("?", 1)[0] == "/status-500":` `[VERIFIED: testsite/server.py:204-219]`), matching Phase 1's `/status-500` pattern.  
**Why:** `scripts/run_e2e_mock.py` asserts `assert len(html_files) == 37` in `check_mock_site_health` and `assert len(urls) == 42` / `assert len(completed) == 38 and len(failed) == 4` in `check_full_cli_crawl` `[VERIFIED: scripts/run_e2e_mock.py:96, 150-159]`. Dynamic routes keep on-disk `.html` files at 37 and keep the 42-URL link graph untouched, while allowing `run_e2e_mock.py` to test both default blocking and `-ignore-robots` opt-out cleanly.

### Anti-Patterns to Avoid
- **Sleeping inside workers or `RobotsCache` on `Crawl-delay`:** Phase 2 only extracts and caps `CrawlDelay` (`<= 30s`) into `FetchResult` / `CrawlResult` (D-03); sleeping inside workers exhausts the pool and breaks `Pause()`/`Stop()`. Phase 3 enforces delays in `HostFrontier`.
- **Creating a separate `&http.Client{}` in `RobotsCache`:** Bypasses `Fetcher`'s `Proxy: nil` (`!AllowLocal`) and dial-time SSRF IP pinning `[VERIFIED: internal/fetcher/fetcher.go:80-112]`.
- **Calling `RobotsCache` inside `Controller.Run`:** Network I/O on the single-owner CSP goroutine stalls `Pause()`, `Stop()`, `resultsChan` draining, and unrelated domains for up to `RequestTimeout` (10s).
- **Mutating `URLManager` from `WorkerPool`:** Workers must remain stateless and report `CrawlResult` back through `resultsChan` `[VERIFIED: internal/controller/worker.go:151]`.

## Don't Hand-Roll

| Problem | Don't Build | Use Instead | Why |
|---------|-------------|-------------|-----|
| `robots.txt` directive tokenization & wildcard/path matching | Custom line/regex parser | `github.com/temoto/robotstxt@v1.1.2` | Handles UTF-8 BOM, `#` comments, multi-`User-agent` group merging, `*` and `$` wildcards, `Crawl-delay` floats, empty `Disallow:` |
| Concurrent `/robots.txt` deduplication | Per-host `sync.Mutex` map or `chan struct{}` wait map | `golang.org/x/sync/singleflight.Group` (`DoChan`) | Panic recovery, clean flight teardown, exact `Shared` indicator, wait-on-channel cancellation |
| Bounded response reading & SSRF transport | Unbounded `io.ReadAll` or new `http.Transport` | `io.LimitReader(resp.Body, 500*1024+1)` + `Fetcher`'s `Transport` | Prevents 100 MB response OOM and guarantees identical SSRF dial/proxy boundaries |

**Key insight:** Standard `robotstxt` + `singleflight` eliminate concurrency stampedes and parser edge cases while keeping the cache/eviction layer trivial (~150–200 lines total in `internal/fetcher/robots.go`).

## Common Pitfalls

### Pitfall 1: `RobotsData.FindGroup().Test()` Silently Bypasses `5xx` `disallowAll`
**What goes wrong:** In `github.com/temoto/robotstxt@v1.1.2`, `FromStatusAndBytes(500, nil)` returns `&RobotsData{disallowAll: true}` with `groups == nil` `[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/github.com/temoto/robotstxt@v1.1.2/robotstxt.go:59-81]`. Calling `r.FindGroup(ua)` on `disallowAll` returns `emptyGroup`, whose `.Test(path)` returns **`true` (allow)** `[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/github.com/temoto/robotstxt@v1.1.2/robotstxt.go:158-189]`!  
**Why it happens:** `disallowAll` and `allowAll` are private flags checked inside `RobotsData.TestAgent(path, agent)` (`robotstxt.go:136-149`), NOT inside `FindGroup`.  
**How to avoid:** Always evaluate access using `robotsData.TestAgent(targetPath, userAgent)` (or store an explicit `disallowAll bool` field on the cache entry) and use `robotsData.FindGroup(userAgent).CrawlDelay` separately only for `CrawlDelay` extraction.  
**Warning signs:** `500`/`503` `/robots.txt` tests unexpectedly permit page fetches.

### Pitfall 2: `temoto/robotstxt` `*ParseError` & Equal-Length Tie-Breaking Quirks
**What goes wrong:**
1. Inspecting `temoto/robotstxt@v1.1.2/parser.go` reveals that `FromBytes` / `FromStatusAndBytes` returns `nil, *ParseError` if `Crawl-delay:` has a non-numeric/negative value (`parser.go:239-245`) or if `Allow:`/`Disallow:`/`Crawl-delay:` appears before any `User-agent:` line (`parser.go:88-131`) `[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/github.com/temoto/robotstxt@v1.1.2/parser.go:88-131]`.
2. In `Group.findRule`, prefix lengths compare with strict `>` (`if l := len(r.path); l > prefixLen`) rather than resolving equal-length `Allow` vs `Disallow` ties in favor of `Allow` per RFC 9309 §2.2.2 `[VERIFIED: C:/Users/Zeeshaan/go/pkg/mod/github.com/temoto/robotstxt@v1.1.2/robotstxt.go:201-226]`.  
**How to avoid:** On `2xx` `*robotstxt.ParseError`, log a warning and fall back to allow-all (cached for `TTL`) rather than failing an entire site due to one typo line in its `robots.txt`; match URLs using `parsedURL.RequestURI()` so query strings (`?id=...`) are included per RFC 9309. Document equal-length exact-tie behavior in `robots_test.go` (or if strict RFC 9309 equal-length `Allow`-wins-ties is tested, avoid testing ambiguous equal-length contradictions unless pre-checking or accepting `temoto/robotstxt` behavior).  
**Warning signs:** Real-world sites with `Crawl-delay: none` or orphan `Disallow:` fail to crawl any URLs.

### Pitfall 3: `Controller.Stop()` `IsInterruptedError` Misclassifying `/robots.txt` Errors or Hanging `httptest.Server.Close()`
**What goes wrong:**
1. `Controller.handleCrawlResult` checks `if IsInterruptedError(res.Error)` (`return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)`) to preserve `in_progress` URLs instead of calling `c.urlManager.MarkFailed(res.URL, res.StatusCode, res.Error)` `[VERIFIED: internal/controller/controller.go:492-500]`, `[VERIFIED: internal/controller/worker.go:273-275]`. If `RobotsCache.Check` turns caller `ctx.Err()` (`context.Canceled`) into `"robots.txt disallowed"`, stopping a crawl marks in-flight URLs `failed` instead of preserving them for checkpoint recovery! Conversely, if `/robots.txt` hits an origin `http.Client.Timeout` (which wraps `context.DeadlineExceeded`) while the crawl itself is still running, returning raw `context.DeadlineExceeded` would falsely match `IsInterruptedError` and leave the URL stuck `in_progress`!
2. If `singleflight` detaches from caller `ctx` via `context.WithoutCancel(ctx)` without a cache-level cancelable `baseCtx`, canceling `Controller.Run` in tests like `TestController_ActiveDownloadCancellation` (`controller_test.go:296-304`) or `service_test.go:735-742` leaves the `/robots.txt` handler blocked on `<-r.Context().Done()` and causes `defer ts.Close()` to hang until HTTP client timeout!  
**How to avoid:**
- Give `RobotsCache` an internal cancelable `baseCtx` (`context.WithCancel(context.Background())`) and `Close()` method; `Controller.Run` calls `defer c.robotsCache.Close()` (and closes before returning on `<-ctx.Done()`).
- In `RobotsCache.Check(ctx, rawURL)`: if `ctx.Err() != nil` (caller canceled), return `ctx.Err()` directly without negative-caching. If `ctx.Err() == nil` and `/robots.txt` fails with HTTP timeout / network error / `5xx`, negative-cache fail-closed and return `Allowed: false` (mapped by worker to `ErrRobotsDisallowed` — **not** wrapping `context.DeadlineExceeded`).  
**Warning signs:** `TestController_ActiveDownloadCancellation` hangs for `RequestTimeout` (5s) or marks interrupted URLs `failed`.

### Pitfall 4: `sync.RWMutex.RLock()` Data Race on LRU `MoveToFront`
**What goes wrong:** Calling `lruList.MoveToFront(elem)` inside an `RLock()` cache read mutates doubly-linked list pointers concurrently across worker goroutines, triggering `go test -race` failures.  
**How to avoid:** Use `sync.Mutex` (`Lock()`/`Unlock()`) for all `RobotsCache` map/list operations (purely in-memory, nanoseconds, zero I/O under lock).

### Pitfall 5: `TestController_MaxPages_SeedOnly` Fails When `RespectRobots` Defaults to `true`
**What goes wrong:** `TestController_MaxPages_SeedOnly` (`internal/controller/controller_test.go:151-215`) records every incoming HTTP path into `requestedPages[r.URL.Path]++` and asserts `if len(requestedPages) != 1 || requestedPages["/"] != 1` `[VERIFIED: internal/controller/controller_test.go:162-164, 212-214]`. When `Controller.Config` defaults `RespectRobots` to `true`, the test server receives `"/robots.txt"` in addition to `"/"`, making `len(requestedPages) == 2`.  
**How to avoid:** Update `TestController_MaxPages_SeedOnly` either to set `RespectRobots: boolPtr(false)` (testing seed-only page cap in isolation) or filter `"/robots.txt"` out of `requestedPages` (while adding dedicated tests verifying `RespectRobots` default `true`!).  
**Warning signs:** Existing `TestController_MaxPages_SeedOnly` fails immediately on `got: map[/robots.txt:1 /:1]`.

### Pitfall 6: `500 KiB` Truncation Cutting a Rule Line Mid-Path
**What goes wrong:** Truncating a >500 KiB `/robots.txt` strictly at byte `512000` can split `Disallow: /secret-admin` into `Disallow: /sec`, accidentally blocking unrelated paths like `/sections`!  
**How to avoid:** Read `io.LimitReader(resp.Body, maxBodySize+1)`. When `int64(len(body)) > maxBodySize`, slice `body = body[:maxBodySize]` and trim back to the last `\n` (`bytes.LastIndexByte(body, '\n')`) so only complete lines within the 500 KiB limit are parsed.

### Pitfall 7: `Fetcher.CheckRedirect` Blocking RFC 9309 Cross-Host `/robots.txt` Redirects
**What goes wrong:** When `SameDomainOnly: true`, `Fetcher`'s `CheckRedirect` blocks cross-domain redirects (`!parser.IsSameDomain(baseHost, req.URL.Hostname())`) and allows up to 10 hops `[VERIFIED: internal/fetcher/fetcher.go:124-141]`. RFC 9309 §2.3.1.2 explicitly permits `/robots.txt` to redirect across hosts (up to 5 hops).  
**How to avoid:** Parameterize redirect validation (`sameDomainOnly = false`, `maxRedirects = 5`) for `RobotsCache`'s HTTP client while keeping identical SSRF checks (`http`/`https` scheme and `!AllowLocal` host/IP/DNS blocking) and returning a distinct sentinel error when `len(via) >= 5` (so >5 redirects map to unavailable/allow-all, whereas SSRF blocks fail closed).

## Code Examples

Verified patterns aligning with existing codebase signatures:

### 1. `RobotsCache` Authority Key Normalization & Redirect Policy (`internal/fetcher/robots.go`)
```go
// Key normalization mirrors internal/urlmanager/normalize.go:39-57
func normalizeAuthority(rawURL string) (cacheKey string, robotsURL string, targetPath string, err error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", "", "", fmt.Errorf("invalid URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", "", fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}
	host := strings.ToLower(u.Host)
	if host == "" {
		return "", "", "", fmt.Errorf("missing host in URL")
	}
	if scheme == "http" && strings.HasSuffix(host, ":80") {
		host = strings.TrimSuffix(host, ":80")
	} else if scheme == "https" && strings.HasSuffix(host, ":443") {
		host = strings.TrimSuffix(host, ":443")
	}
	cacheKey = scheme + "://" + host
	robotsURL = cacheKey + "/robots.txt"
	targetPath = u.RequestURI() // preserves Path + ?RawQuery; returns "/" when empty
	return cacheKey, robotsURL, targetPath, nil
}
```

### 2. `Fetcher` Shared Redirect Validator (`internal/fetcher/fetcher.go`)
```go
// Extracted from Fetcher.New (internal/fetcher/fetcher.go:123-166)
func newCheckRedirect(allowLocal, sameDomainOnly bool, seedHost string, maxRedirects int, tooManyErr error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return tooManyErr
		}
		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("redirect to unsupported scheme blocked: %s", req.URL.Scheme)
		}
		if sameDomainOnly {
			baseHost := seedHost
			if baseHost == "" && len(via) > 0 {
				baseHost = via[0].URL.Hostname()
			}
			if baseHost != "" && !parser.IsSameDomain(baseHost, req.URL.Hostname()) {
				return fmt.Errorf("cross-domain redirect blocked: %s -> %s", baseHost, req.URL.Hostname())
			}
		}
		if !allowLocal {
			host := strings.ToLower(req.URL.Hostname())
			if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") {
				return fmt.Errorf("redirect to disallowed host blocked: %s", host)
			}
			if ip := net.ParseIP(host); ip != nil {
				if isDisallowedIP(ip) {
					return fmt.Errorf("redirect to private IP blocked: %s", ip.String())
				}
				return nil
			}
			ips, err := net.DefaultResolver.LookupIP(req.Context(), "ip", host)
			if err != nil {
				return fmt.Errorf("redirect dns resolution failed for %s: %w", host, err)
			}
			for _, ip := range ips {
				if isDisallowedIP(ip) {
					return fmt.Errorf("redirect to private/local IP blocked: %s (%s)", host, ip.String())
				}
			}
		}
		return nil
	}
}
```
*Note on `len(via) >= maxRedirects` vs `> maxRedirects`:* Go `net/http` invokes `CheckRedirect` *before* following each redirect (`len(via)` is the number of prior requests made, so on the 1st redirect `len(via) == 1`; on the 5th redirect `len(via) == 5`; on the 6th redirect `len(via) == 6`). Using `len(via) > maxRedirects` when `maxRedirects == 5` allows up to 5 consecutive redirects per RFC 9309 §2.3.1.2 and stops on the 6th redirect! (For `Fetcher`, `len(via) >= 10` matches existing behavior `[VERIFIED: internal/fetcher/fetcher.go:124]`).

### 3. `WorkerPool.processJob` Pre-Fetch Check (`internal/controller/worker.go`)
```go
if wp.respectRobots && wp.robotsCache != nil {
	decision, err := wp.robotsCache.Check(ctx, job.URL)
	if err != nil {
		res.Error = err // Preserves context.Canceled for IsInterruptedError and SSRF errors
		return res
	}
	res.CrawlDelay = decision.CrawlDelay
	if !decision.Allowed {
		res.Error = fmt.Errorf("%s: %s", fetcher.RobotsDisallowedPrefix, decision.Reason)
		return res
	}
}
```

### 4. `URLManager` `RobotsBlocked` Counting (`internal/urlmanager/manager.go`)
```go
const RobotsBlockedErrorPrefix = "robots.txt disallowed"

// Inside GetStats() and Snapshot() status loops:
case StatusFailed:
	stats.Failed++
	if strings.HasPrefix(item.ErrorMessage, RobotsBlockedErrorPrefix) {
		stats.RobotsBlocked++
	}
```

## State of the Art

| Old Approach | Current Approach | When Changed | Impact |
|--------------|------------------|--------------|--------|
| `robots.txt` informal Google/1994 spec (undefined 5xx/redirect/size behavior) | RFC 9309 (Robots Exclusion Protocol) | September 2022 | Standardizes `4xx` allow-all, `5xx` disallow, `>= 5` redirects, `>= 500 KiB` size cap, `<= 24h` cache TTL |
| `singleflight.Do(key, fn)` sharing caller `ctx` | `singleflight.DoChan` + decoupled timeout context (`Close()` on shutdown) | Modern Go concurrency idiom | Prevents one canceled/timed-out goroutine from aborting all waiting peers |

## Assumptions Log

| # | Claim | Section | Risk if Wrong |
|---|-------|---------|---------------|
| A1 | Default LRU cache capacity of `1,024` hosts (`DefaultRobotsCacheCapacity = 1024`) | Summary, Pattern 1 | Minimal — explicitly under Agent's Discretion in `02-CONTEXT.md`; easily configurable via `RobotsConfig.Capacity` |
| A2 | Default negative-cache TTL of `5 * time.Minute` for `5xx`/network timeouts (`DefaultRobotsNegativeTTL = 5 * time.Minute`) | Summary, Pattern 1 | Low — prevents hammering failing origin servers while allowing transient recovery within a long crawl; configurable via `RobotsConfig.NegativeTTL` |
| A3 | Treating `2xx` `*robotstxt.ParseError` as allow-all (with log warning) instead of failing the site | Pattern 1, Pitfall 2 | Low — aligns with RFC 9309 lenient line-ignoring intent, though if a malformed file contained both a valid `Disallow: /admin` and an invalid `Crawl-delay: fast`, `temoto/robotstxt` rejects the entire parse (`FromBytes` returns `nil, *ParseError`) |

## Open Questions (RESOLVED)

1. **Dashboard UI (`web/`) Updates in Phase 2**
   - **Status:** RESOLVED — Keep `web/` untouched in Phase 2 (`D-01` preserves full backward compatibility with the existing dashboard UI while exposing `robots_blocked` and `respect_robots` cleanly in backend server DTOs and CLI stats output). UI enhancements remain deferred to Phase 5/6.

2. **`MaxPages` Accounting When URLs Are Blocked by `robots.txt`**
   - **Status:** RESOLVED — Keep `robots.txt`-blocked URLs as `StatusFailed` with `ErrorMessage` prefix `"robots.txt disallowed"` so they count consistently in `TotalDiscovered`, `Failed`, and `RobotsBlocked` alongside HTTP `404`/`5xx` failures, preserving `MaxPages` ceiling accounting.

## Environment Availability

| Dependency | Required By | Available | Version | Fallback |
|------------|------------|-----------|---------|----------|
| Go toolchain (`go`, `go vet`, `-race`) | Build, unit tests, race detector | ✓ | `go1.27.3 windows/amd64` `[VERIFIED: go version]` | — |
| Python 3 | `testsite/server.py`, `scripts/run_e2e_mock.py` | ✓ | `Python 3.14.5` `[VERIFIED: python --version]` | — |
| Git | Version control & inspection | ✓ | Available `[VERIFIED: git log]` | — |
| Go module proxy access (`proxy.golang.org`) | Downloading `temoto/robotstxt` and `golang.org/x/sync` | ✓ | Cached locally in `GOMODCACHE` `[VERIFIED: go mod download]` | — |

## Validation Architecture

### Test Framework
| Property | Value |
|----------|-------|
| Framework | Go `testing` (`go test`) + Python 3 E2E harness (`scripts/run_e2e_mock.py`) |
| Config file | `scripts/ci.ps1` (local CI), `.github/workflows/ci.yml` (GitHub Actions CI) |
| Quick run command | `go test -count=1 -race ./internal/fetcher ./internal/controller ./internal/urlmanager ./internal/state ./internal/server` |
| Full suite command | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1` (runs `go vet ./...`, `go test -count=1 -race ./...`, `python scripts/run_e2e_mock.py --strict-http-errors`) |

Baseline run verified in this session: `go test -count=1 -race ./...` passed all 6 tested Go packages (`controller`, `fetcher`, `parser`, `server`, `state`, `urlmanager`) in 15s.

### Phase Requirements → Test Map
| Req ID | Behavior | Test Type | Automated Command | File Exists? |
|--------|----------|-----------|-------------------|-------------|
| POLITE-01 | `singleflight` coalescing (20 workers -> 1 `/robots.txt` GET) | unit (`-race`) | `go test -count=1 -race ./internal/fetcher -run TestRobotsCache_Singleflight` | ❌ Wave 0 (`internal/fetcher/robots_test.go`) |
| POLITE-01 | 24h TTL expiry & 5m negative TTL expiry via injected `Now` clock | unit (`-race`) | `go test -count=1 -race ./internal/fetcher -run TestRobotsCache_TTLExpiration` | ❌ Wave 0 (`internal/fetcher/robots_test.go`) |
| POLITE-01 | Bounded LRU eviction (capacity overflow evicts LRU host) | unit (`-race`) | `go test -count=1 -race ./internal/fetcher -run TestRobotsCache_LRUEviction` | ❌ Wave 0 (`internal/fetcher/robots_test.go`) |
| POLITE-01 | 500 KiB body cap truncation without OOM or mid-line corruption | unit (`-race`) | `go test -count=1 -race ./internal/fetcher -run TestRobotsCache_BodyCap500KiB` | ❌ Wave 0 (`internal/fetcher/robots_test.go`) |
| POLITE-01 | SSRF protection (`Proxy: nil`, `!AllowLocal` dial & 5-hop redirect guard, >5 redirect allow-all) | unit (`-race`) | `go test -count=1 -race ./internal/fetcher -run TestRobotsCache_SSRFAndRedirects` | ❌ Wave 0 (`internal/fetcher/robots_test.go`) |
| POLITE-02 | RFC 9309 path rules (`Allow`/`Disallow` longest match, query params, `4xx` allow-all, `5xx`/timeout fail-closed, `ParseError` fallback) | unit (`-race`) | `go test -count=1 -race ./internal/fetcher -run TestRobotsCache_StatusAndPathRules` | ❌ Wave 0 (`internal/fetcher/robots_test.go`) |
| POLITE-02 | `Crawl-delay` extraction & `30s` `MaxCrawlDelay` cap (`FetchResult` & `CrawlResult`) | unit (`-race`) | `go test -count=1 -race ./internal/fetcher ./internal/controller -run Test.*CrawlDelay` | ❌ Wave 0 (`robots_test.go`, `controller_test.go`) |
| POLITE-02 | Blocked URLs marked `StatusFailed` (`"robots.txt disallowed"`), `RobotsBlocked` stats & checkpoint/resume | unit (`-race`) | `go test -count=1 -race ./internal/controller ./internal/urlmanager ./internal/state -run Test.*Robots` | ❌ Wave 0 (`controller_test.go`, `manager_test.go`, `recovery_test.go`) |
| POLITE-02 | `RespectRobots` default `true`, `-ignore-robots` / `respect_robots: false` override, `/api/crawl/stats` `robots_blocked` | unit (`-race`) | `go test -count=1 -race ./internal/server -run Test.*Robots` | ❌ Wave 0 (`handlers_test.go`, `service_test.go`) |
| POLITE-01, POLITE-02 | Mock-site `/robots.txt` blocking `/robots-blocked.html` + `-ignore-robots` opt-out + 37-file/42-URL invariant | E2E | `python scripts/run_e2e_mock.py --strict-http-errors` | ✅ Extend `testsite/server.py` & `scripts/run_e2e_mock.py` |

### Sampling Rate
- **Per task commit:** `go test -count=1 -race ./internal/fetcher ./internal/controller ./internal/urlmanager ./internal/state ./internal/server`
- **Per wave merge:** `go vet ./...` and `go test -count=1 -race ./...`
- **Phase gate:** `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1` green (includes `--strict-http-errors` and `robots.txt` E2E verification) before `/gsd-verify-work`

### Wave 0 Gaps
- [ ] `internal/fetcher/robots_test.go` — unit & race suite for `RobotsCache` (`POLITE-01`, `POLITE-02`)
- [ ] New `robots.txt` test cases in `internal/controller/controller_test.go`, `internal/urlmanager/manager_test.go`, `internal/state/recovery_test.go`, `internal/server/handlers_test.go`, and `internal/server/service_test.go`
- [ ] Update `TestController_MaxPages_SeedOnly` (`internal/controller/controller_test.go:151-215`) for default `RespectRobots: true`
- [ ] Extend `testsite/server.py` and `scripts/run_e2e_mock.py` (`check_robots_compliance`)

## Security Domain

### Applicable ASVS Categories

| ASVS Category | Applies | Standard Control |
|---------------|---------|-----------------|
| V2 Authentication | no | Single-node crawler without user accounts (local operator server) |
| V3 Session Management | no | Crawl session IDs are local operational identifiers, not auth tokens |
| V4 Access Control | yes | Server-side `AllowLocal` stays strictly operator-controlled (excluded from `StartCrawlRequestDTO`); `respect_robots` cannot bypass `AllowLocal` SSRF dial/redirect checks |
| V5 Input Validation | yes | Strict JSON decoding (`DisallowUnknownFields`, 1 MB body limit) in `internal/server/handlers.go`; URL scheme (`http`/`https`) validation in `RobotsCache`; `500 KiB` `io.LimitReader` cap; `MaxCrawlDelay = 30s` ceiling; HTML escaping in dashboard error display |
| V6 Cryptography | no | No new cryptographic primitives introduced |

### Known Threat Patterns for Go Web Crawler (`robots.txt` Layer)

| Pattern | STRIDE | Standard Mitigation |
|---------|--------|---------------------|
| SSRF via `/robots.txt` HTTP redirect to `127.0.0.1` / `169.254.169.254` / `HTTP_PROXY` | Elevation of Privilege / Info Disclosure | Reuse `Fetcher`'s `*http.Transport` (`Proxy: nil` when `!AllowLocal`, DNS-pinned `DialContext`) and SSRF `checkRedirect` on all `/robots.txt` hops `[VERIFIED: internal/fetcher/fetcher.go:80-166]` |
| Memory exhaustion / DoS via huge `/robots.txt` or millions of unique hosts | Denial of Service | `500 KiB` `io.LimitReader` + clean newline truncation; `1,024`-host bounded LRU cache with `24h` TTL |
| Crawl stall via malicious `Crawl-delay: 86400` | Denial of Service | Clamp `CrawlDelay` to `MaxCrawlDelay = 30 * time.Second` (D-03) |
| Thundering-herd amplification on `/robots.txt` | Denial of Service | `singleflight.Group.DoChan` keyed by normalized `scheme://host` |
| Unauthenticated `respect_robots: false` SSRF | Tampering | Keep `AllowLocal` decoupled from `StartCrawlRequestDTO` (`// Note: allow_local is intentionally omitted to maintain server-side SSRF safety.` `[VERIFIED: internal/server/models.go:30-41]`); `RobotsCache` shares `Fetcher`'s `AllowLocal` setting |

## Sources

### Primary (HIGH confidence)
- `github.com/temoto/robotstxt@v1.1.2` (`robotstxt.go`, `parser.go`, `scanner.go`, `robotstxt_test.go`, `google_test.go`) — inspected downloaded source in `GOMODCACHE` + `go list -m -json -versions` + `pkg.go.dev` search
- `golang.org/x/sync@v0.25.0` (`singleflight/singleflight.go`) — inspected downloaded source in `GOMODCACHE` + `go list -m -json -versions` + `pkg.go.dev` search
- Codebase source files read directly: `internal/fetcher/fetcher.go`, `internal/fetcher/fetcher_test.go`, `internal/controller/controller.go`, `internal/controller/worker.go`, `internal/controller/controller_test.go`, `internal/controller/pause_deterministic_test.go`, `internal/controller/recovery_test.go`, `internal/urlmanager/manager.go`, `internal/urlmanager/normalize.go`, `internal/urlmanager/manager_test.go`, `internal/state/checkpoint.go`, `internal/state/recovery.go`, `internal/state/checkpoint_test.go`, `internal/state/recovery_test.go`, `internal/server/models.go`, `internal/server/service.go`, `internal/server/handlers.go`, `internal/server/handlers_url.go`, `internal/server/handlers_test.go`, `internal/server/service_test.go`, `internal/server/pause_http_test.go`, `cmd/crawlsync/main.go`, `testsite/server.py`, `scripts/run_e2e_mock.py`, `scripts/ci.ps1`, `.github/workflows/ci.yml`, `web/index.html`, `web/js/api.js`, `web/js/components.js`, `web/js/dashboard.js`, `web/js/app.js`

### Secondary (MEDIUM confidence)
- [RFC 9309: Robots Exclusion Protocol](https://www.rfc-editor.org/rfc/rfc9309) — verified via `search_web` (`4xx` unavailable/allow-all, `5xx` unreachable/disallow-all, `>= 5` consecutive redirects, `>= 500 KiB` parsing limit, `<= 24h` max cache TTL)

### Tertiary (LOW confidence)
- None (all behavioral claims grounded in inspected Go module sources, codebase files, or RFC 9309).

## Metadata

**Confidence breakdown:**
- Standard stack: HIGH — exact module versions, provenance, and source behavior verified via `go list -m` and `GOMODCACHE` inspection
- Architecture: HIGH — mapped line-by-line to CrawlSync's CSP `Controller`, `WorkerPool`, `Fetcher`, `URLManager`, `CheckpointConfig`, `CrawlerService`, CLI, and `testsite/` invariants
- Pitfalls: HIGH — critical bugs (`FindGroup.Test` vs `TestAgent`, `ParseError`, `IsInterruptedError`, `TestController_MaxPages_SeedOnly`, `singleflight` context cancellation) directly verified in source

**Research date:** 2026-12-13  
**Valid until:** 2027-01-12 (30 days — stable RFC 9309 and Go module APIs)
