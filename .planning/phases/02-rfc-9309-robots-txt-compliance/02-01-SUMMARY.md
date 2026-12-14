---
phase: 02-rfc-9309-robots-txt-compliance
plan: 01
subsystem: fetcher
tags: [robots-txt, rfc-9309, singleflight, lru-cache, ssrf, crawl-delay, go]

# Dependency graph
requires:
  - phase: 01-http-status-ssrf-hardening
    provides: SSRF-hardened *http.Transport (Proxy nil when !AllowLocal, DNS-pinned DialContext) and redirect IP/scheme checks in internal/fetcher/fetcher.go
provides:
  - RobotsCache (NewRobotsCache, Check, Close) with singleflight.DoChan coalescing, 500 KiB newline-safe cap, 1024-host LRU, 24h/5m TTLs, RFC 9309 status/redirect handling, and 30s-capped CrawlDelay
  - Shared newSSRFTransport, newCheckRedirect, (*Fetcher).Transport(), and FetchResult.CrawlDelay in internal/fetcher/fetcher.go
  - Direct module requirements github.com/temoto/robotstxt v1.1.2 and golang.org/x/sync v0.25.0
affects: [02-02, 02-03, 03-per-domain-rate-limiting-retry]

# Actuals (#2632)
actuals:
  tokens: 13959
  tasks: 2
  commits: 0
  plan_head_before: eef86102116e372fb4da06501c5f3a8251386661
  plan_head_after: eef86102116e372fb4da06501c5f3a8251386661

# Tech tracking
tech-stack:
  added:
    - github.com/temoto/robotstxt v1.1.2
    - golang.org/x/sync v0.25.0
  patterns:
    - singleflight.DoChan with cache-level baseCtx canceled only by RobotsCache.Close()
    - sync.Mutex-guarded map + container/list bounded LRU (zero locks held during network I/O)
    - Shared newSSRFTransport and parameterized newCheckRedirect (5 cross-host hops for robots.txt)

key-files:
  created:
    - internal/fetcher/robots.go
    - internal/fetcher/robots_test.go
  modified:
    - go.mod
    - go.sum
    - internal/fetcher/fetcher.go

key-decisions:
  - "Reused Fetcher's SSRF-hardened *http.Transport via Transport() / newSSRFTransport and extracted parameterized newCheckRedirect so RobotsCache allows up to 5 cross-host redirects while failing closed on errSSRFBlocked."
  - "Decoupled singleflight.DoChan fetch contexts from individual caller ctx via cache-level baseCtx canceled only by RobotsCache.Close(), returning caller context.Canceled verbatim without negative-caching."
  - "Guarded LRU map and container/list with sync.Mutex (never sync.RWMutex), evaluated paths via TestAgent(u.RequestURI(), ua), and clamped CrawlDelay (including int64-overflowed negative values) to MaxCrawlDelay (30s)."

patterns-established:
  - "Authority normalization (`scheme://host`, default `:80`/`:443` stripping, userinfo removal, RequestURI() query retention) for per-origin cache and singleflight keys"
  - "Newline-safe 500 KiB truncation (`bytes.LastIndexByte(body[:MaxBodySize], '\\n')`) preventing mid-path Disallow prefix corruption"
  - "Two-tier TTL caching (`24h` positive for 2xx/4xx/>5-redirect/ParseError-fallback, `5m` NegativeTTL for 5xx/timeouts) expiring strictly at `!now.Before(expiresAt)`"

requirements-completed:
  - POLITE-01
  - POLITE-02

# Coverage metadata (#1602)
coverage:
  - id: D1
    description: "Go dependencies github.com/temoto/robotstxt v1.1.2 and golang.org/x/sync v0.25.0 added cleanly to go.mod/go.sum and vetted"
    requirement: POLITE-01
    verification:
      - kind: other
        ref: "go vet ./internal/fetcher"
        status: pass
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_Tracer"
        status: pass
    human_judgment: false
  - id: D2
    description: "Fetcher SSRF transport/redirect helpers shared via newSSRFTransport, newCheckRedirect, (*Fetcher).Transport(), and FetchResult.CrawlDelay without regressions"
    requirement: POLITE-01
    verification:
      - kind: unit
        ref: "internal/fetcher/fetcher_test.go#TestFetcher_*"
        status: pass
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_SSRFAndRedirects"
        status: pass
    human_judgment: false
  - id: D3
    description: "Singleflight DoChan coalescing, :80/:443 authority normalization, caller cancel isolation, and RobotsCache.Close() cancellation"
    requirement: POLITE-01
    verification:
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_Singleflight"
        status: pass
    human_judgment: false
  - id: D4
    description: "Bounded 1024-host LRU eviction, strict 24h/5m TTL boundaries, and 500 KiB newline-safe body cap truncation"
    requirement: POLITE-01
    verification:
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_LRUEviction"
        status: pass
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_TTLExpiration"
        status: pass
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_BodyCap500KiB"
        status: pass
    human_judgment: false
  - id: D5
    description: "RFC 9309 Allow/Disallow longest-match, User-Agent specificity, query URI matching, 4xx/3xx/ParseError allow-all, 5xx/timeout fail-closed, and 30s CrawlDelay cap (including 1e15 overflow)"
    requirement: POLITE-02
    verification:
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_StatusAndPathRules"
        status: pass
      - kind: unit
        ref: "internal/fetcher/robots_test.go#TestRobotsCache_CrawlDelay"
        status: pass
    human_judgment: false

# Metrics
duration: 7min
completed: 2026-12-14
status: complete
---

# Phase 02 Plan 01: Core RFC 9309 RobotsCache Subsystem Summary

**RFC 9309 `RobotsCache` with `singleflight.DoChan` coalescing, shared `Fetcher` SSRF transport and 5-hop cross-host redirect guard, 500 KiB newline-safe body cap, 1024-host LRU with 24h/5m TTLs, and 30s-capped `CrawlDelay` extraction.**

## Performance

- **Duration:** 7 min
- **Started:** 2026-12-14T13:51:08Z
- **Completed:** 2026-12-14T13:57:39Z
- **Tasks:** 2
- **Files modified:** 5 (`go.mod`, `go.sum`, `internal/fetcher/fetcher.go`, `internal/fetcher/robots.go`, `internal/fetcher/robots_test.go`)

## Accomplishments

- Added `github.com/temoto/robotstxt v1.1.2` and `golang.org/x/sync v0.25.0` as direct dependencies in `go.mod` with verified checksums in `go.sum`.
- Refactored `internal/fetcher/fetcher.go` to expose `FetchResult.CrawlDelay`, `(*Fetcher).Transport()`, `newSSRFTransport`, `newCheckRedirect`, and `errSSRFBlocked` without altering existing `Fetcher` behavior (`TestFetcher_*` all pass).
- Implemented `RobotsCache` in `internal/fetcher/robots.go` featuring normalized `scheme://host` authority keys, `singleflight.DoChan` coalescing over a cache-level `baseCtx`, `sync.Mutex`-guarded `container/list` 1024-host LRU eviction, strict `!now.Before(expiresAt)` 24h/5m TTLs, 500 KiB (`512000` bytes) `io.LimitReader` with `bytes.LastIndexByte` newline trimming, RFC 9309 status/redirect classification (`4xx`/empty/malformed-`2xx`/`>5` redirects = allow-all; `5xx`/timeouts = fail-closed 5m negative cache; `errSSRFBlocked` / caller `context.Canceled` = uncached error), and `CrawlDelay` clamping to `MaxCrawlDelay` (`30s`, including negative `int64` overflows).
- Built comprehensive `-race`-clean test coverage in `internal/fetcher/robots_test.go` (`TestRobotsCache_Tracer`, `TestRobotsCache_Singleflight`, `TestRobotsCache_TTLExpiration`, `TestRobotsCache_LRUEviction`, `TestRobotsCache_BodyCap500KiB`, `TestRobotsCache_SSRFAndRedirects`, `TestRobotsCache_StatusAndPathRules`, `TestRobotsCache_CrawlDelay`).

## Task Commits

Per `.planning/PROJECT.md` and orchestrator instructions ("manual commits only — do NOT run `git commit` or `git push`"), all changes were verified and left uncommitted on the working tree:

1. **Task 1: Wire dependencies, share Fetcher SSRF transport/redirect guards, and build end-to-end RobotsCache tracer slice** - _uncommitted_ (`go.mod`, `go.sum`, `internal/fetcher/fetcher.go`, `internal/fetcher/robots.go`, `internal/fetcher/robots_test.go`)
2. **Task 2: Complete RFC 9309 status/redirect/truncation/LRU/TTL hardening and full unit test suite** - _uncommitted_ (`internal/fetcher/robots.go`, `internal/fetcher/robots_test.go`)

## Files Created/Modified

- `go.mod` - Added direct requires for `github.com/temoto/robotstxt v1.1.2` and `golang.org/x/sync v0.25.0`.
- `go.sum` - Recorded module cryptographic checksums via `go mod tidy`.
- `internal/fetcher/fetcher.go` - Added `FetchResult.CrawlDelay`, `errSSRFBlocked`, `newSSRFTransport`, `newCheckRedirect`, and `(*Fetcher).Transport()`.
- `internal/fetcher/robots.go` - Created `RobotsCache`, `RobotsConfig`, `RobotsDecision`, `robotsCacheEntry`, `normalizeAuthority`, LRU/TTL helpers, and RFC 9309 `fetchAndParse`.
- `internal/fetcher/robots_test.go` - Created unit and `-race` tests covering concurrency coalescing, `Close()`, TTL boundaries, LRU eviction, 500 KiB truncation, SSRF & 5-hop/6-hop redirects, RFC 9309 status matrix, and `Crawl-delay` clamping.

## Decisions Made

- Enforced `!allowLocal` disallowed-host checks (`""`, `"localhost"`, `.local`) with `errSSRFBlocked` inside `newSSRFTransport.DialContext` as well as `newCheckRedirect` so direct `http://printer.local/...` dials fail closed immediately without waiting on DNS/mDNS timeouts.
- Read `entry.disallowAll` explicitly inside `evaluateEntry` (`!entry.disallowAll && entry.data.TestAgent(...)`) as defense-in-depth alongside `temoto/robotstxt`'s `FromStatusAndBytes(500, nil)` `disallowAll` marker.
- Captured `rc.config.Now()` when constructing cache entries after `rc.client.Do(req)` completes so slow fetches do not consume entry TTL.

## Deviations from Plan

### Process & Alignment Adjustments

**1. [Project Rule] Omitted `git commit` and `STATE.md` / `ROADMAP.md` updates**
- **Reason:** `.planning/PROJECT.md` mandates manual git commits until explicit user approval, and the orchestrator manages `STATE.md` / `ROADMAP.md` centrally.
- **Impact:** All code and test changes remain cleanly on the working tree ready for user review and subsequent wave plans.

**2. [Rule 2 - Missing Critical] Added `""`/`localhost`/`.local` pre-DNS SSRF host check in `newSSRFTransport.DialContext`**
- **Found during:** Task 1 (`internal/fetcher/fetcher.go`)
- **Issue:** `newCheckRedirect` blocked `""`, `"localhost"`, and `*.local` with `errSSRFBlocked` prior to DNS lookup when `!allowLocal`, whereas `DialContext` ran `LookupIP` first (meaning unresolvable `.local` direct requests could look like transient DNS failures rather than SSRF blocks).
- **Fix:** Added the matching `lowerHost == "" || lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".local")` check wrapping `errSSRFBlocked` in `newSSRFTransport`'s `DialContext` when `!allowLocal`.
- **Files modified:** `internal/fetcher/fetcher.go`
- **Verification:** `go test -count=1 -race ./internal/fetcher` passed all `TestFetcher_*` and `TestRobotsCache_SSRFAndRedirects` checks.

---

**Total deviations:** 1 minor SSRF consistency hardening in `DialContext` + manual-commit workflow compliance.
**Impact on plan:** Zero scope creep; strengthened SSRF parity between dial-time and redirect-time guards.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness

- `internal/fetcher` now exposes `RobotsCache`, `RobotsConfig`, `RobotsDecision`, `MaxCrawlDelay`, `(*Fetcher).Transport()`, and `FetchResult.CrawlDelay` cleanly under `-race`.
- Ready for Wave 2 (`02-02`: `URLManager` `RobotsBlocked` accounting & `CheckpointConfig.RespectRobots`) and Wave 3 (`02-03`: `WorkerPool` / `Controller` integration).

## Self-Check: PASSED

- Files verified present on disk:
  - `go.mod`
  - `go.sum`
  - `internal/fetcher/fetcher.go`
  - `internal/fetcher/robots.go`
  - `internal/fetcher/robots_test.go`
  - `.planning/phases/02-rfc-9309-robots-txt-compliance/02-01-SUMMARY.md`
- Commands run after final code edit (all exited `0`):
  - `go vet ./...` — passed with zero warnings.
  - `go test -v -count=1 -race ./internal/fetcher` — `ok crawlsync/internal/fetcher 3.345s` (`TestFetcher_HTMLSuccess`, `TestFetcher_NonHTMLRejected`, `TestFetcher_SizeCapEnforced`, `TestFetcher_SSRFProtection`, `TestFetcher_StatusClassification`, `TestFetcher_ProxyDisabledWhenDisallowLocal`, `TestFetcher_RedirectSSRFBlocked`, `TestFetcher_RedirectSameDomain`, `TestRobotsCache_Tracer`, `TestRobotsCache_Singleflight`, `TestRobotsCache_TTLExpiration`, `TestRobotsCache_LRUEviction`, `TestRobotsCache_BodyCap500KiB`, `TestRobotsCache_SSRFAndRedirects`, `TestRobotsCache_StatusAndPathRules`, `TestRobotsCache_CrawlDelay` all PASS, zero data races).
- Zero `git commit` / `git push` executed; `STATE.md` and `ROADMAP.md` untouched by executor.

---
*Phase: 02-rfc-9309-robots-txt-compliance*
*Completed: 2026-12-14*
