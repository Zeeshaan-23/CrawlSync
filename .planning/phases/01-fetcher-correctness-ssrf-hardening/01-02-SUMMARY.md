---
phase: 01-fetcher-correctness-ssrf-hardening
plan: 02
subsystem: mock-site-and-ci
tags: [mock-server, e2e, ci, http-status, strict-http-errors]
requires:
  - phase: 01-fetcher-correctness-ssrf-hardening
    plan: 01
    provides: "2xx-only fetch success in Fetcher.Fetch"
provides:
  - "HTML 404 responses and dynamic /status-500 HTML route in testsite/server.py"
  - "Health check and strict /status-500 verification in scripts/run_e2e_mock.py"
  - "--strict-http-errors enabled by default in scripts/ci.ps1 and .github/workflows/ci.yml"
affects:
  - testsite/server.py
  - scripts/run_e2e_mock.py
  - scripts/ci.ps1
  - .github/workflows/ci.yml
tech-stack:
  added: []
  patterns:
    - "Dynamic /status-500 handler before static file resolution (preserves 37-file and 42-URL invariants)"
    - "Strict HTTP error enforcement in both local and GitHub Actions CI"
key-files:
  created: []
  modified:
    - testsite/server.py
    - scripts/run_e2e_mock.py
    - scripts/ci.ps1
    - .github/workflows/ci.yml
decisions:
  - "Kept -StrictHttpErrors switch in scripts/ci.ps1 for CLI compatibility while always passing --strict-http-errors to run_e2e_mock.py"
  - "Used Python stdlib html.escape for reflected path in 404 HTML response body"
status: complete
completed: 2026-12-12
---

# Phase 1 Plan 02: Mock-Site HTML 404/500 & Strict CI Verification Summary

**HTML 404/500 error responses on the mock test server with `--strict-http-errors` and `/status-500` E2E verification enforced in both local and GitHub Actions CI**

## Performance

- **Tasks:** 2/2 completed
- **Files modified:** 4

## Accomplishments

1. **Mock Server HTML 404 & `/status-500` Route (`D-06`, Task 1):**
   - Updated `DelayedCrawlTestHandler._handle_request` in `testsite/server.py` to handle `/status-500` (matching `requested_path.split("?", 1)[0] == "/status-500"`) before `_resolve_page`, returning `500 Internal Server Error` with `Content-Type: text/html; charset=utf-8` and an HTML error body while respecting `is_head`.
   - Updated the `if body is None:` 404 branch in `testsite/server.py` from `text/plain; charset=utf-8` to `Content-Type: text/html; charset=utf-8` with an HTML 404 document body (escaping `requested_path` with stdlib `html.escape`).
   - Preserved the 37 static `.html` files in `testsite/` and the 42 discovered URLs invariant (no static 500 file or link added).

2. **Strict E2E & CI Enforcement (`FETCH-01`, `D-06`, Task 2):**
   - Updated `check_mock_site_health` in `scripts/run_e2e_mock.py` to assert `404` with `text/html` `Content-Type` on `/nonexistent-page.html` and `500` with `text/html` `Content-Type` on `/status-500`.
   - Added `check_strict_http_500(binary, port, work_dir)` in `scripts/run_e2e_mock.py` (executed when `--strict-http-errors` is passed) to crawl `/status-500` with `-max-pages 1 -allow-local`, verifying `checkpoint.json` records 1 URL with `status == "failed"` and `status_code == 500`, and 0 `.html` files saved in `pages_dir`.
   - Updated `scripts/ci.ps1` to always invoke `python scripts/run_e2e_mock.py --strict-http-errors` while preserving `param([switch]$StrictHttpErrors)`.
   - Updated `.github/workflows/ci.yml` to run `python3 scripts/run_e2e_mock.py --strict-http-errors`.

## Deviations from Plan

None - plan executed as written (commits omitted per orchestrator instruction).

## Verification Results

- **Task 1 `<verify>` (`testsite/server.py`):** PASS (exit code 0; `/nonexistent-page.html` returned `404` with `text/html`, `/status-500` returned `500` with `text/html`, `Total HTML Pages: 37 pages available on disk`).
- **`powershell -ExecutionPolicy Bypass -File scripts/ci.ps1`:** PASS (exit code 0, 19s)
  - `go vet ./...`: PASS
  - `go test -count=1 -race ./...`: PASS (`controller` 5.723s, `fetcher` 4.147s, `parser` 1.969s, `server` 5.127s, `state` 2.497s, `urlmanager` 1.952s)
  - `python scripts/run_e2e_mock.py --strict-http-errors`:
    - `[1/4]`: 37 HTML pages -> 200 OK, missing route -> 404 (`text/html`), `/status-500` -> 500 (`text/html`)
    - `[2/4]`: `discovered=42, completed=38, failed=4`
    - `[3/4]`: `shared.html` scheduled, fetched, and persisted exactly once
    - `[3b/4]`: `/status-500` marked `failed` (`status_code=500`) with 0 saved HTML files
    - `[4/4]`: Server Start -> Pause -> Checkpoint -> Resume -> Completed
- **`powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors`:** PASS (exit code 0, 21s; all Go vet, race tests, and all 5 E2E checks passed).

## Self-Check: PASSED

- All 4 modified files exist on disk and all verification commands passed after the final edit.
- No `git commit` or `git push` was executed.
