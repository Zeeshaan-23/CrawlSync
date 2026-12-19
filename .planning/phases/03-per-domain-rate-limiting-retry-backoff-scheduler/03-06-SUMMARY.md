---
phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
plan: 06
subsystem: ui
tags: [web, dashboard, chartjs, rate-limiting, retry-backoff, xss-safety]

# Dependency graph
requires:
  - phase: 03-per-domain-rate-limiting-retry-backoff-scheduler
    plan: 05
    provides: "StartCrawlRequestDTO, CrawlStatusResponseDTO, CrawlStatsResponseDTO, and URLItemResponseDTO fields (domain_delay_ms, max_retries, retrying, retry_count, next_retry_at) plus status=retrying filter"
provides:
  - "6th Retrying stat card (#stat-retrying-count), <option value=\"retrying\"> filter, #detail-domain-delay / #detail-max-retries session rows, and #input-crawl-domain-delay / #input-crawl-max-retries modal inputs in web/index.html"
  - "6-column responsive .stats-grid and matte graphite --color-retrying / .stat-dot-retrying / .badge-url-retrying / .url-retry-meta tokens in web/css/styles.css"
  - "Zero-safe Number.isNaN parsing for domain_delay_ms and max_retries in web/js/app.js"
  - "XSS-escaped retry_count and next_retry_at row telemetry (.url-retry-meta) and Retrying status badge in web/js/components.js"
  - "5-slice Chart.js URL distribution doughnut, stats.retrying tracking, and Session configuration formatting in web/js/dashboard.js"
affects: [03-07-cli-e2e]

# Actuals (#2632)
actuals:
  tokens: 3546
  tasks: 2
  commits: 0

# Tech tracking
tech-stack:
  added: []
  patterns:
    - "Strict Number.isNaN(parseInt(...)) input parsing in web/js/app.js so explicit 0 inputs (domain_delay_ms: 0 unthrottled, max_retries: 0 disabled) serialize verbatim instead of falling back via falsy ||"
    - "Single-pass Components.escapeHTML wrapping for all URL Explorer row error and retry metadata (retry_count, next_retry_at)"

key-files:
  created: []
  modified:
    - web/index.html
    - web/css/styles.css
    - web/js/api.js
    - web/js/app.js
    - web/js/components.js
    - web/js/dashboard.js

key-decisions:
  - "Kept retry metadata (attempt N and next retry timestamp when status === 'retrying') inline inside .col-url via .url-retry-meta so the 8-column URL Explorer table structure remains unchanged"
  - "Formatted domain_delay_ms === 0 as 'Unthrottled (0 ms)' in Session configuration while defaulting missing values via ?? 500"

patterns-established:
  - "Zero-preserving modal integer parsing using ?? fallback + Number.isNaN check rather than ||"

requirements-completed:
  - SCHED-02
  - SCHED-03

coverage:
  - id: D1
    description: "web/index.html and web/css/styles.css expose the 6th Retrying stat card (#stat-retrying-count), retrying status filter option, #detail-domain-delay / #detail-max-retries session rows, #input-crawl-domain-delay / #input-crawl-max-retries inputs, 6-column .stats-grid, and retrying CSS classes"
    requirement: SCHED-03
    verification:
      - kind: integration
        ref: "internal/server/handlers_test.go#TestServer_StaticFileServingAndPrecedence"
        status: pass
      - kind: other
        ref: "python DOM & CSS assertion check on web/index.html and web/css/styles.css"
        status: pass
    human_judgment: true
    rationale: "Automated checks confirm required DOM IDs, CSS classes, and Go embedded asset serving, while responsive visual alignment in the matte graphite layout requires browser inspection"
  - id: D2
    description: "web/js/app.js parses #input-crawl-domain-delay and #input-crawl-max-retries with Number.isNaN checks so explicit 0 inputs transmit as domain_delay_ms: 0 and max_retries: 0"
    requirement: SCHED-02
    verification:
      - kind: other
        ref: "node --check web/js/app.js"
        status: pass
    human_judgment: true
    rationale: "Syntax validation passed via node --check; live browser form submission with 0 values is not executed by an automated browser harness"
  - id: D3
    description: "web/js/components.js renders .badge-url-retrying and XSS-escaped .url-retry-meta (retry_count and next_retry_at) in renderURLTableRow without altering the 8-column table"
    requirement: SCHED-03
    verification:
      - kind: other
        ref: "node --check web/js/components.js"
        status: pass
    human_judgment: true
    rationale: "Syntax validation passed via node --check; live DOM rendering and XSS escaping behavior require browser/UAT inspection"
  - id: D4
    description: "web/js/dashboard.js tracks stats.retrying, updates #stat-retrying-count, formats #detail-domain-delay and #detail-max-retries, and renders a 5-slice Chart.js doughnut"
    requirement: SCHED-02
    verification:
      - kind: other
        ref: "node --check web/js/dashboard.js"
        status: pass
    human_judgment: true
    rationale: "Syntax validation passed via node --check; live Chart.js 5-slice rendering and polling telemetry updates require browser inspection"

# Metrics
duration: 2 min
completed: 2026-12-17
status: complete
---

# Phase 03 Plan 06: Embedded Dashboard Retrying & Rate/Retry UI Summary

**Updated CrawlSync's embedded matte graphite dashboard (`web/index.html`, `web/css/styles.css`, `web/js/*.js`) with the 6th `Retrying` KPI card, 5-slice Chart.js doughnut, `Retrying` filter/badge, escaped retry telemetry in URL Explorer rows, and zero-safe `domain_delay_ms` / `max_retries` controls**

## Performance

- **Duration:** ~2 min
- **Started:** 2026-12-17T04:59:45Z
- **Completed:** 2026-12-17T05:01:45Z
- **Tasks:** 2
- **Files modified:** 6

## Accomplishments
- Added the 6th `Retrying` stat card (`#stat-retrying-count`), `<option value="retrying">Retrying</option>` filter option, `Domain delay` (`#detail-domain-delay`) and `Max retries` (`#detail-max-retries`) session rows, and `#input-crawl-domain-delay` (min `0`, default `500`) / `#input-crawl-max-retries` (min `0`, default `3`) modal inputs in `web/index.html`.
- Added matte graphite `--color-retrying` / `--color-retrying-subtle` tokens, updated `.stats-grid` to `repeat(6, 1fr)` (preserving 3x2 at `<=1200px` and 2x3 at `<=992px`), and styled `.stat-dot-retrying`, `.badge-url-retrying`, and `.url-retry-meta` in `web/css/styles.css`.
- Updated `web/js/api.js` JSDoc contracts, added `Number.isNaN`-guarded `domain_delay_ms` and `max_retries` payload assembly in `web/js/app.js` so `0` inputs are never coerced to defaults, added `Retrying` badge + `Components.escapeHTML`-wrapped `retry_count`/`next_retry_at` row metadata in `web/js/components.js`, and wired `stats.retrying`, session detail formatting (`Unthrottled (0 ms)` vs `<N> ms`), and the 5-slice Chart.js doughnut in `web/js/dashboard.js`.

## Task Commits

Manual-commit policy in `.planning/PROJECT.md` prohibits automated `git add` / `git commit` — all verified edits remain in the working tree for user review (`commits: 0`):

1. **Task 1: Add Retrying stat card, filter option, session config rows, modal inputs, and matte graphite CSS rules** - uncommitted (`web/index.html`, `web/css/styles.css`)
2. **Task 2: Update web/js/{api,app,components,dashboard}.js for retrying telemetry, 5-slice chart, and zero-safe configuration** - uncommitted (`web/js/api.js`, `web/js/app.js`, `web/js/components.js`, `web/js/dashboard.js`)

## Files Created/Modified
- `web/index.html` - Added `#stat-retrying-count`, `#detail-domain-delay`, `#detail-max-retries`, `<option value="retrying">`, `#input-crawl-domain-delay`, and `#input-crawl-max-retries`.
- `web/css/styles.css` - Added `--color-retrying` tokens, 6-column `.stats-grid`, `.stat-dot-retrying`, `.badge-url-retrying`, and `.url-retry-meta`.
- `web/js/api.js` - Updated JSDoc annotations for `retrying` status/stats and `domain_delay_ms` / `max_retries` start config.
- `web/js/app.js` - Parsed `#input-crawl-domain-delay` and `#input-crawl-max-retries` via `Number.isNaN` so explicit `0` overrides transmit accurately.
- `web/js/components.js` - Added `retrying` case in `renderURLStatusBadge` and XSS-escaped `.url-retry-meta` detail rendering in `renderURLTableRow`.
- `web/js/dashboard.js` - Added `stats.retrying`, `statRetrying`, `sessionDomainDelay`, `sessionMaxRetries`, and 5-slice Chart.js dataset (`Completed`, `Crawling`, `Pending`, `Retrying`, `Failed`).

## Decisions Made
- Placed `retry_count` / `next_retry_at` inline under `.col-url` via `.url-retry-meta` alongside `error_message` to preserve the existing 8-column URL Explorer table geometry.
- Formatted `domain_delay_ms === 0` as `'Unthrottled (0 ms)'` in Session configuration while using nullish coalescing (`??`) so missing values default cleanly without masking `0`.

## Deviations from Plan

None - plan executed exactly as written.

## Verification Results

All plan verification commands ran after final edits and exited `0`:
- `python -c "html=open('web/index.html',encoding='utf-8').read(); css=open('web/css/styles.css',encoding='utf-8').read(); assert all(k in html for k in ['stat-retrying-count','detail-domain-delay','detail-max-retries','value=' + chr(34) + 'retrying' + chr(34),'input-crawl-domain-delay','input-crawl-max-retries']); assert all(k in css for k in ['repeat(6, 1fr)','stat-dot-retrying','badge-url-retrying','url-retry-meta'])"` — passed (`TASK1_OK`)
- `node --check` on `web/js/api.js`, `web/js/app.js`, `web/js/components.js`, `web/js/dashboard.js` — passed (`NODE_CHECK_OK`)
- `go test -count=1 -race ./internal/server -run TestServer_StaticFileServingAndPrecedence` — passed (`ok crawlsync/internal/server 3.378s`)
- `go test -count=1 -race ./internal/server` — passed (`ok crawlsync/internal/server 12.716s`)

## Issues Encountered

None.

## User Setup Required

None - no external service configuration required.

## Next Phase Readiness
- Wave 5 UI work is complete and embedded asset serving tests pass; ready for any remaining Phase 3 CLI/E2E plan (`03-07`) or phase verification.
- `STATE.md`, `ROADMAP.md`, and git history were left untouched for the orchestrator / manual commit workflow.

## Self-Check: PASSED
- Verified all 6 modified files exist on disk: `web/index.html`, `web/css/styles.css`, `web/js/api.js`, `web/js/app.js`, `web/js/components.js`, `web/js/dashboard.js`.
- Verified `python` DOM/CSS checks, `node --check` across all 4 JS files, `TestServer_StaticFileServingAndPrecedence` (`3.378s`), and full `./internal/server` `-race` suite (`12.716s`) passed after final edits.
- Verified zero stub markers (`TODO`, `FIXME`, `coming soon`, `not available`) in modified files and zero git commits made (`commits: 0`).

---
*Phase: 03-per-domain-rate-limiting-retry-backoff-scheduler*
*Completed: 2026-12-17*
