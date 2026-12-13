# Phase 2: RFC 9309 robots.txt Compliance - Context

**Gathered:** 2026-12-12
**Status:** Ready for planning

<domain>
## Phase Boundary

Deliver `POLITE-01` and `POLITE-02`:
1. Implement `RobotsCache` (`internal/fetcher/robots.go`) using `github.com/temoto/robotstxt` (or RFC 9309 compliant parser), `golang.org/x/sync/singleflight` for request coalescing, a 24-hour TTL bounded LRU cache, 500 KiB response body cap, and `Fetcher`'s SSRF-safe `http.Client` transport (reusing `Proxy: nil` when `!AllowLocal` and redirect safety).
2. Enforce `Allow`/`Disallow` path matching per RFC 9309 (`4xx` `/robots.txt` = allow-all, `5xx`/timeout/network error = fail-closed temporary disallow).
3. Extract and cap `Crawl-delay` directives at `30s`, surfacing `CrawlDelay` on `CrawlResult` (ready for Phase 3's non-blocking `HostFrontier`) and surfacing `robots.txt`-blocked URLs cleanly.
4. Keep the downstream **Phase 6 target** (Any-Site $\to$ Markdown + Images ZIP export web app) in mind: `RobotsCache.Check(ctx, rawURL)` must be path-agnostic (`http`/`https` URLs including future image/asset paths) and safe by default (`RespectRobots: true`).
5. Add `/robots.txt` and a disallowed test route to `testsite/server.py` + `scripts/run_e2e_mock.py` so CI verifies `robots.txt` compliance end-to-end.

Out of scope for Phase 2: Per-domain `HostFrontier` sleep/token-bucket pacing and `Retry-After` backoff execution (Phase 3).

</domain>

<decisions>
## Implementation Decisions

### Blocked URL Status & Observability (POLITE-02)
- **D-01:** When a URL is blocked by `robots.txt`, mark it `StatusFailed` (`"failed"`) in `URLManager` with a standardized `ErrorMessage` prefix (`"robots.txt disallowed"`) and track a `RobotsBlocked` counter in stats/logs—preserving full backward compatibility with the existing `URLStatus` schema, checkpoints, and dashboard UI.

### Default Politeness & Override Flag
- **D-02:** `RespectRobots` defaults to `true` across CLI (`cmd/crawlsync/main.go`), `Controller.Config`, and `CrawlerService` (ensuring safe-by-default crawling for arbitrary sites in Phase 6). Provide an opt-out `-ignore-robots` CLI flag and `respect_robots` DTO field (`*bool`, default `true`) for controlled local benchmarks/tests.

### `Crawl-delay` Cap & Mock-Site E2E
- **D-03:** Cap parsed `Crawl-delay` values at `30s` (`MaxCrawlDelay = 30 * time.Second`) so hostile directives cannot stall crawls. Return the parsed `CrawlDelay` in `FetchResult` / `CrawlResult` so Phase 3's `HostFrontier` enforces it without blocking workers.
- **D-04:** Add `/robots.txt` (with a `Disallow: /robots-blocked.html` rule) and `/robots-blocked.html` to `testsite/server.py` (keeping the 37 static `.html` files and 42 discovered URLs invariant intact) and add a dedicated `robots.txt` E2E verification check in `scripts/run_e2e_mock.py`.

### Agent's Discretion
- Exact LRU cache capacity (e.g., 1,024 hosts), `singleflight` key normalization (`scheme://host`), and whether `temoto/robotstxt` + `golang.org/x/sync/singleflight` are added to `go.mod` cleanly.

</decisions>

<canonical_refs>
## Canonical References

- `.planning/REQUIREMENTS.md` — `POLITE-01`, `POLITE-02`
- `.planning/ROADMAP.md` — Phase 2 goal and success criteria
- `.planning/research/SUMMARY.md` & `ARCHITECTURE.md` — `RobotsCache` + `WorkerPool` integration pattern
- `internal/fetcher/fetcher.go` — SSRF-hardened `http.Client` / `Transport`
- `internal/controller/worker.go` — `processJob` (pre-fetch `robots.txt` check)
- `testsite/server.py` & `scripts/run_e2e_mock.py` — Mock-site E2E verification

</canonical_refs>

<deferred>
## Deferred Ideas

- Non-blocking `Crawl-delay` pacing & `HostFrontier` scheduler — Phase 3 (`SCHED-01`, `SCHED-02`)
- `Sitemap:` extraction from `robots.txt` — `v2` (`POLITE-03`)
- Any-Site $\to$ Markdown + Images ZIP export web app — planned Phase 6 target

</deferred>

---
*Phase: 02-rfc-9309-robots-txt-compliance*
*Context gathered: 2026-12-12*
