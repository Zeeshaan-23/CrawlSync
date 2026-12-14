---
phase: 02-rfc-9309-robots-txt-compliance
plan: 05
subsystem: cli-e2e
tags: [robots-txt, rfc-9309, cli, mock-site, e2e, ci, go, python]

# Dependency graph
requires:
  - phase: 02-rfc-9309-robots-txt-compliance
    provides: Controller.Config.RespectRobots and EffectiveRespectRobots() from 02-03; server.ServiceOptions.DefaultRespectRobots and CrawlStatsResponseDTO.RobotsBlocked from 02-04
provides:
  - "-ignore-robots CLI flag, RespectRobots new/resume/serve wiring, Respect Robots startup banner, and Robots Blocked CLI summary line in cmd/crawlsync/main.go"
  - "Dynamic GET/HEAD /robots.txt and /robots-blocked.html routes in testsite/server.py preserving the 37 static HTML files and 42 discovered URLs invariant"
  - "Mock-site health assertions for /robots.txt and /robots-blocked.html plus check_robots_compliance E2E test in scripts/run_e2e_mock.py"
affects: [03-per-domain-rate-limiting-retry, 04-observability-verification]

# Actuals (#2632)
actuals:
  tokens: 4085
  tasks: 3
  commits: 0
  plan_head_before: eef86102116e372fb4da06501c5f3a8251386661
  plan_head_after: eef86102116e372fb4da06501c5f3a8251386661

# Tech tracking
tech-stack:
  added: []
  patterns:
    - "Explicit flag override check (explicitFlags[\"ignore-robots\"]) preserving checkpoint RespectRobots across CLI -resume unless overridden while keeping AllowLocal strictly CLI-controlled"
    - "Dynamic mock-server routes intercepted prior to _resolve_page to test RFC 9309 disallow without altering static HTML file counts or crawl link graphs"

key-files:
  created: []
  modified:
    - cmd/crawlsync/main.go
    - testsite/server.py
    - scripts/run_e2e_mock.py

key-decisions:
  - "Added respectRobots bool parameter to runServerMode passing DefaultRespectRobots: &respectRobots into server.ServiceOptions so -serve defaults RespectRobots to true and respects -ignore-robots while allowing per-request REST overrides."
  - "Extracted DelayedCrawlTestHandler._send_bytes in testsite/server.py to keep GET/HEAD response headers and body handling uniform across /status-500, /robots.txt, /robots-blocked.html, 404, and 200 responses."

patterns-established:
  - "CLI policy override precedence: explicit -ignore-robots flag > saved checkpoint RespectRobots on -resume > safe-by-default true"
  - "Mock-site E2E robots verification using dynamic server routes isolated from the 37-page / 42-URL link graph"

requirements-completed:
  - POLITE-01
  - POLITE-02

# Coverage metadata (#1602)
coverage:
  - id: D1
    description: "CLI entrypoint exposes -ignore-robots, defaults RespectRobots to true in new/resume/serve modes, inherits checkpoint RespectRobots on -resume unless -ignore-robots is explicitly passed, keeps AllowLocal strictly CLI-scoped, and prints Respect Robots and Robots Blocked summary lines"
    requirement: POLITE-02
    verification:
      - kind: other
        ref: "go test -count=1 -vet=all ./cmd/crawlsync"
        status: pass
      - kind: e2e
        ref: "scripts/run_e2e_mock.py#check_robots_compliance"
        status: pass
    human_judgment: false
  - id: D2
    description: "testsite/server.py serves dynamic GET/HEAD /robots.txt (200 text/plain Disallow: /robots-blocked.html) and /robots-blocked.html (200 text/html) before _resolve_page while preserving exactly 37 static .html files and 42 discovered URLs"
    requirement: POLITE-01
    verification:
      - kind: integration
        ref: "testsite/server.py GET/HEAD /robots.txt and /robots-blocked.html + 37-file assertion"
        status: pass
      - kind: e2e
        ref: "scripts/run_e2e_mock.py#check_mock_site_health"
        status: pass
    human_judgment: false
  - id: D3
    description: "scripts/run_e2e_mock.py verifies /robots.txt and /robots-blocked.html health, confirms default crawl blocks /robots-blocked.html (failed, robots.txt disallowed prefix, stats.robots_blocked=1, 0 saved HTML files), and confirms -ignore-robots crawls it (completed, 200, stats.robots_blocked=0, 1 saved HTML file)"
    requirement: POLITE-02
    verification:
      - kind: e2e
        ref: "scripts/run_e2e_mock.py#check_robots_compliance"
        status: pass
    human_judgment: false
  - id: D4
    description: "Full local CI (go vet ./..., go test -count=1 -race ./..., and python scripts/run_e2e_mock.py --strict-http-errors) passes with exit code 0 after final edits"
    requirement: POLITE-01
    verification:
      - kind: e2e
        ref: "powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors"
        status: pass
    human_judgment: false

# Metrics
duration: 2min
completed: 2026-12-14
status: complete
---

# Phase 02 Plan 05: CLI Flag, Mock-Site Routes & End-to-End Compliance Verification Summary

**CLI `-ignore-robots` opt-out and `Robots Blocked:` observability (`cmd/crawlsync/main.go`), dynamic `/robots.txt` and `/robots-blocked.html` mock-server routes (`testsite/server.py`), and end-to-end compliance verification passing full `scripts/ci.ps1 -StrictHttpErrors`.**

## Performance

- **Duration:** 2 min
- **Started:** 2026-12-14T14:12:06Z
- **Completed:** 2026-12-14T14:14:04Z
- **Tasks:** 3
- **Files modified:** 3 (`cmd/crawlsync/main.go`, `testsite/server.py`, `scripts/run_e2e_mock.py`)

## Accomplishments

- Added `-ignore-robots` flag (`default false`) to `cmd/crawlsync/main.go`, wired `RespectRobots` (`default true`) across new crawls, `-resume` recovery (inheriting `cp.Config.RespectRobots` when non-nil and overriding only when `explicitFlags["ignore-robots"]` is set, while keeping `AllowLocal` strictly from `*allowLocal`), and `-serve` mode (`DefaultRespectRobots: &respectRobots`), plus `Respect Robots:` startup logging and `Robots Blocked:  %d` final summary output.
- Added dynamic GET/HEAD `/robots.txt` (`200 text/plain; charset=utf-8`, `User-agent: *\nDisallow: /robots-blocked.html\n`) and `/robots-blocked.html` (`200 text/html; charset=utf-8`) handlers in `DelayedCrawlTestHandler._handle_request` before `_resolve_page`, keeping `testsite/` at strictly 37 static `.html` files and 42 discovered URLs.
- Extended `scripts/run_e2e_mock.py` with `/robots.txt` and `/robots-blocked.html` health assertions in `check_mock_site_health` and added `check_robots_compliance`, verifying both default blocking (`status='failed'`, `error_message` prefix `'robots.txt disallowed'`, `stats.robots_blocked == 1`, `config.respectRobots is True`, `"Robots Blocked:  1"` in CLI stdout, 0 saved HTML files) and `-ignore-robots` opt-out (`status='completed'`, `status_code == 200`, `stats.robots_blocked == 0`, `config.respectRobots is False`, `"Robots Blocked:  0"` in CLI stdout, 1 saved HTML file).
- Executed `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` after all edits, passing `go vet ./...`, `go test -count=1 -race ./...` across all packages, and all mock-site E2E checks (`[1/4]`..`[4/4]`, `[3b/4]`, `[3c/4]`) with exit code `0`.

## Task Commits

Per `.planning/PROJECT.md` and orchestrator instructions ("manual commits only — do NOT run `git commit` or `git push`"), all changes were verified and left uncommitted on the working tree:

1. **Task 1: Add -ignore-robots CLI flag, RespectRobots wiring, and Robots Blocked stats print in cmd/crawlsync/main.go (D-01, D-02)** - _uncommitted_ (`cmd/crawlsync/main.go`)
2. **Task 2: Add dynamic /robots.txt and /robots-blocked.html routes in testsite/server.py (D-04)** - _uncommitted_ (`testsite/server.py`)
3. **Task 3: Extend scripts/run_e2e_mock.py with robots.txt E2E checks and pass full CI suite (POLITE-01, POLITE-02, D-04)** - _uncommitted_ (`scripts/run_e2e_mock.py`)

## Files Created/Modified

- `cmd/crawlsync/main.go` - Registered `-ignore-robots`, wired `RespectRobots` across new, `-resume`, and `-serve` (`runServerMode`) paths, printed `Respect Robots:` banners and `Robots Blocked:` summary line.
- `testsite/server.py` - Added `_send_bytes` helper and dynamic `/robots.txt` and `/robots-blocked.html` routes in `DelayedCrawlTestHandler._handle_request` prior to `_resolve_page`.
- `scripts/run_e2e_mock.py` - Extended `check_mock_site_health` for `/robots.txt` and `/robots-blocked.html`, added `check_robots_compliance`, and invoked it in `main()`.

## Decisions Made

- Passed `respectRobots bool` into `runServerMode` so `server.ServiceOptions.DefaultRespectRobots` honors `-ignore-robots` while preserving checkpoint values on `-resume` and allowing per-session REST `respect_robots` overrides.
- Extracted `DelayedCrawlTestHandler._send_bytes` in `testsite/server.py` so `/status-500`, `/robots.txt`, `/robots-blocked.html`, `404`, and `200` share identical `Content-Length`, `Connection: close`, and `is_head` handling without code duplication.

## Deviations from Plan

### Process & Alignment Adjustments

**1. [Project Rule] Omitted `git commit`, `git push`, and `STATE.md` / `ROADMAP.md` updates**
- **Reason:** `.planning/PROJECT.md` mandates manual git commits until explicit user approval, and the orchestrator updates `STATE.md` and `ROADMAP.md` centrally.
- **Impact:** All Task 1–3 edits remain cleanly uncommitted on the working tree; no `git commit`, `git push`, `STATE.md`, or `ROADMAP.md` edits were performed.

---

**Total deviations:** 0 code deviations; manual-commit and central-state workflow compliance only.
**Impact on plan:** Plan executed exactly as specified with all acceptance criteria and full `scripts/ci.ps1 -StrictHttpErrors` passing.

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness

- Phase 2 (`RFC 9309 robots.txt Compliance`) is complete end-to-end across `internal/fetcher`, `internal/urlmanager`, `internal/state`, `internal/controller`, `internal/server`, `cmd/crawlsync`, `testsite/server.py`, and `scripts/run_e2e_mock.py`.
- `CrawlResult.CrawlDelay` (capped at `30s`) is surfaced and ready for Phase 3's non-blocking `HostFrontier` scheduler and per-domain rate limiting/retry implementation.

## Self-Check: PASSED

- Files verified present on disk:
  - `cmd/crawlsync/main.go`
  - `testsite/server.py`
  - `scripts/run_e2e_mock.py`
  - `.planning/phases/02-rfc-9309-robots-txt-compliance/02-05-SUMMARY.md`
  - `testsite/*.html` count verified at `37` static HTML files.
- Verification commands executed after final code edits (all exited `0`):
  - `go build ./cmd/crawlsync`, `go vet ./cmd/crawlsync`, and `go test -count=1 -vet=all ./cmd/crawlsync` — exited `0` (`?   	crawlsync/cmd/crawlsync	[no test files]`).
  - `testsite/server.py` GET and HEAD probes on `/robots.txt` (`200 text/plain; charset=utf-8`, `Disallow: /robots-blocked.html`) and `/robots-blocked.html` (`200 text/html; charset=utf-8`) with 37 static HTML file count assertion — exited `0`.
  - `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` — exited `0` in `21s`:
    - `[1/3] go vet ./...` — `PASS: go vet clean.`
    - `[2/3] go test -count=1 -race ./...` — `ok` across `internal/controller` (`6.271s`), `internal/fetcher` (`4.550s`), `internal/parser` (`1.740s`), `internal/server` (`5.235s`), `internal/state` (`2.780s`), `internal/urlmanager` (`2.222s`).
    - `[3/3] python scripts/run_e2e_mock.py --strict-http-errors` — `[1/4]` health check, `[2/4]` full 37-page crawl (`discovered=42, completed=38, failed=4`), `[3/4]` duplicate detection, `[3b/4]` `/status-500`, `[3c/4]` `check_robots_compliance` (default block + `-ignore-robots`), and `[4/4]` server pause/checkpoint/resume all `PASS`.
- Zero `git commit` / `git push` executed; `STATE.md` and `ROADMAP.md` untouched by executor.

---
*Phase: 02-rfc-9309-robots-txt-compliance*
*Completed: 2026-12-14*
