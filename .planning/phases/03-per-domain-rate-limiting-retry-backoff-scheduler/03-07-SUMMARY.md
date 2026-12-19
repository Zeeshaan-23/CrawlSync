---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
plan: 07
subsystem: cli-e2e
tags: [cli, flags, resume-precedence, mock-server, e2e, ci, rate-limiting, retry-backoff]

# Dependency graph
requires:
  - phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
    plan: 05
    provides: "CrawlerService.ServiceOptions.DefaultDomainDelay/DefaultMaxRetries, REST DTOs, and HTTP validation"
  - phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
    plan: 06
    provides: "Dashboard UI support for domain_delay_ms, max_retries, and retrying stats/filters"
provides:
  - "CLI -domain-delay (default 500ms, 0 = unthrottled) and -max-retries (default 3, 0 = disabled) flags with negative validation, -resume explicitFlags precedence, server defaults pass-through, and Retrying stats print"
  - "Thread-safe dynamic mock-site routes /flaky-503, /rate-limited-429 (Retry-After: 1), and /paced-index.html + /paced-1..4.html preserving 37 static HTML files and 42 discovered URLs"
  - "Phase 3 E2E verification suite in scripts/run_e2e_mock.py (check_retry_backoff_and_429, check_domain_rate_pacing) and full scripts/ci.ps1 -StrictHttpErrors CI sign-off"
affects: [04-storage-abstraction]

# Actuals (#2632)
actuals:
  tokens: 5578
  tasks: 3
  commits: 0

# Tech tracking
tech-stack:
  added: []
  patterns:
    - "explicitFlags CLI override precedence on -resume for DomainDelayMs and MaxRetries while keeping AllowLocal strictly bound to -allow-local"
    - "Thread-safe per-route hit counter (CrawlTestServer.next_hit under threading.Lock) for deterministic dynamic retry/rate-limit E2E fixtures without touching static HTML files"

key-files:
  created: []
  modified:
    - cmd/crawlsync/main.go
    - testsite/server.py
    - scripts/run_e2e_mock.py

key-decisions:
  - "Preserved explicit -domain-delay 0 / -max-retries 0 and \"domain_delay_ms\": 0 overrides in bulk/status-500/pause-resume E2E checks while dedicating check_retry_backoff_and_429 and check_domain_rate_pacing to Phase 3 resilience and pacing"
  - "Isolated dynamic Phase 3 test routes (/flaky-503, /rate-limited-429, /paced-*) before _resolve_page in testsite/server.py without adding static files or links from index.html so the 37-file / 42-URL baseline remains invariant"

patterns-established:
  - "CrawlTestServer.next_hit(route) under threading.Lock for race-free stateful mock HTTP responses across concurrent ThreadingHTTPServer workers"

requirements-completed:
  - SCHED-01
  - SCHED-02
  - SCHED-03

coverage:
  - id: D1
    description: "CLI -domain-delay and -max-retries flag registration, negative validation, -resume explicitFlags precedence, runServerMode ServiceOptions wiring, and Retrying stats print"
    requirement: SCHED-02
    verification:
      - kind: other
        ref: "go test -count=1 -vet=all ./cmd/crawlsync"
        status: pass
      - kind: e2e
        ref: "scripts/run_e2e_mock.py#check_domain_rate_pacing"
        status: pass
    human_judgment: false
  - id: D2
    description: "Thread-safe dynamic /flaky-503, /rate-limited-429 (Retry-After: 1), and /paced-* mock routes preserving 37 static HTML files and 42 discovered URLs"
    requirement: SCHED-03
    verification:
      - kind: e2e
        ref: "testsite/server.py smoke test (/flaky-503 [503,503,200], /rate-limited-429 429 Retry-After:1 -> 200, 37 HTML files)"
        status: pass
    human_judgment: false
  - id: D3
    description: "Full local CI suite (go vet ./..., go test -count=1 -race ./..., and mock-site E2E checks including retry recovery, Retry-After adherence, and multi-worker rate pacing)"
    requirement: SCHED-01
    verification:
      - kind: e2e
        ref: "powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors"
        status: pass
    human_judgment: false

# Metrics
duration: 3 min
completed: 2026-12-17
status: complete
---

# Phase 03 Plan 07: CLI Integration, Mock-Site Routes & Full CI E2E Verification Summary

**Wired `-domain-delay` and `-max-retries` into `cmd/crawlsync/main.go`, added thread-safe `/flaky-503`, `/rate-limited-429`, and `/paced-*` routes to `testsite/server.py`, and verified all Phase 3 E2E and `-race` CI checks via `scripts/ci.ps1 -StrictHttpErrors`**

## Performance

- **Duration:** ~3 min
- **Started:** 2026-12-17T05:02:02Z
- **Completed:** 2026-12-17T05:05:10Z
- **Tasks:** 3
- **Files modified:** 3

## Accomplishments
- Added `-domain-delay` (default `500ms`, `0` = unthrottled) and `-max-retries` (default `3`, `0` = disabled) CLI flags in `cmd/crawlsync/main.go` with negative-value rejection (exit `1`), `-resume` checkpoint inheritance + `explicitFlags` override precedence (keeping `AllowLocal` strictly bound to `-allow-local`), `runServerMode` `ServiceOptions.DefaultDomainDelay` / `DefaultMaxRetries` pass-through, startup banner display, and `Retrying:` CLI stats output.
- Added thread-safe `CrawlTestServer.next_hit` (`threading.Lock`), `extra_headers` support on `_send_bytes`, and dynamic `/flaky-503` (`503` x2 -> `200`), `/rate-limited-429` (`429` with `Retry-After: 1` -> `200`), and `/paced-index.html` + `/paced-1..4.html` (`200`) routes in `testsite/server.py` while keeping all 37 static `.html` files and 42 discovered URLs on `/` untouched.
- Updated `scripts/run_e2e_mock.py` with `-domain-delay 0` / `-max-retries 0` / `"domain_delay_ms": 0` overrides on existing bulk/status-500/pause-resume checks and added `check_retry_backoff_and_429` and `check_domain_rate_pacing`, passing the complete `scripts/ci.ps1 -StrictHttpErrors` gate (`go vet ./...`, `go test -count=1 -race ./...`, and all mock-site E2E checks).

## Task Commits

Manual-commit policy in `.planning/PROJECT.md` prohibits automated `git add` / `git commit` — all verified edits remain in the working tree for user review:

1. **Task 1: Add -domain-delay and -max-retries CLI flags, resume precedence, and Retrying stats print** - uncommitted (`cmd/crawlsync/main.go`)
2. **Task 2: Add thread-safe /flaky-503, /rate-limited-429, and /paced-* dynamic routes** - uncommitted (`testsite/server.py`)
3. **Task 3: Update scripts/run_e2e_mock.py and pass full CI suite** - uncommitted (`scripts/run_e2e_mock.py`)

## Files Created/Modified
- `cmd/crawlsync/main.go` - Registered `-domain-delay` and `-max-retries`, added `< 0` validation, wired `-resume` `explicitFlags` precedence, updated `runServerMode` signature + `ServiceOptions` + banners, and printed `Retrying:` in final CLI stats.
- `testsite/server.py` - Added `CrawlTestServer._route_lock` / `next_hit`, `extra_headers` on `_send_bytes`, and dynamic `/flaky-503`, `/rate-limited-429`, `/paced-index.html`, and `/paced-1..4.html` routes before `_resolve_page`.
- `scripts/run_e2e_mock.py` - Added `-domain-delay 0` / `-max-retries 0` / `"domain_delay_ms": 0` on existing checks, plus `check_retry_backoff_and_429` and `check_domain_rate_pacing` Phase 3 E2E suites.

## Decisions Made
- Applied `-domain-delay 0` (and `-max-retries 0` on `/status-500`) on existing bulk, duplicate, robots, and server pause/resume E2E checks so CI runtime remains fast while `check_retry_backoff_and_429` and `check_domain_rate_pacing` specifically exercise backoff, `Retry-After`, and `300ms` multi-worker pacing.
- Placed dynamic Phase 3 test routes ahead of `_resolve_page` in `testsite/server.py` with zero new files or links in `testsite/` so the 37 static `.html` files and 42 discovered URLs on `/` invariant remains intact.

## Deviations from Plan

None - plan executed as written.

## Verification Results

All verification commands ran after final edits and passed with exit code `0`:
- `go test -count=1 -vet=all ./cmd/crawlsync` — exited `0` (`? crawlsync/cmd/crawlsync [no test files]`)
- `cmd/crawlsync` negative flag check (`-domain-delay -1ms`, `-max-retries -1`) — both exited `1` with `[Config ERROR]`
- `testsite/server.py` smoke test — exited `0` (37 `.html` files, `/flaky-503` `[503, 503, 200]`, `/rate-limited-429` `429` with `Retry-After: 1` then `200`)
- `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` — exited `0` (50s total):
  - `go vet ./...` — clean
  - `go test -count=1 -race ./...`:
    - `crawlsync/internal/controller`: `27.041s` PASS
    - `crawlsync/internal/fetcher`: `4.042s` PASS
    - `crawlsync/internal/parser`: `1.950s` PASS
    - `crawlsync/internal/server`: `19.560s` PASS
    - `crawlsync/internal/state`: `2.783s` PASS
    - `crawlsync/internal/urlmanager`: `2.179s` PASS
  - `python scripts/run_e2e_mock.py --strict-http-errors`:
    - `[1/4]` Mock site health (37 HTML -> 200, 404, `/status-500`, `/robots.txt`, `/robots-blocked.html`) — PASS
    - `[2/4]` Full 37-page CLI crawl (`discovered=42, completed=38, failed=4`) — PASS
    - `[3/4]` Duplicate-detection fixture E2E — PASS
    - `[3b/4]` Strict HTTP 500 handling (`/status-500`) — PASS
    - `[3c/4]` RFC 9309 robots.txt compliance (default block & `-ignore-robots`) — PASS
    - `[3d/4]` Retry/backoff recovery (`/flaky-503` `retry_count=2`) & `Retry-After: 1` adherence (`/rate-limited-429` `1.03s`, `retry_count=1`) — PASS
    - `[3e/4]` Multi-worker per-domain rate pacing (`/paced-index.html`, 5 pages across 4 workers at `300ms`, `0.63s >= 0.50s`, `domainDelayMs=300`) — PASS
    - `[4/4]` Server Start -> Pause -> Checkpoint -> Resume -> Completed — PASS

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness
- All 7 plans of Phase 3 (`03-01` through `03-07`) are now implemented and verified under `-race` and `--strict-http-errors`.
- Ready for orchestrator `STATE.md`/`ROADMAP.md` updates, Phase 3 verification, and manual user git review/commit.

## Self-Check: PASSED
- Verified all modified files exist on disk: `cmd/crawlsync/main.go`, `testsite/server.py`, `scripts/run_e2e_mock.py`, and `.planning/phases/03-per-domain-rate-limiting-retry-backoff-scheduler/03-07-SUMMARY.md`.
- Verified `testsite/` contains exactly 37 `.html` files and zero stub markers (`TODO`, `FIXME`, `placeholder`, `coming soon`) in modified files.
- Verified `scripts/ci.ps1 -StrictHttpErrors` exited `0` after all edits, zero git commits made (`commits: 0`), and `STATE.md`/`ROADMAP.md` left untouched.

---
*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Completed: 2026-12-17*
