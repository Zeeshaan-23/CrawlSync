# CrawlSync Phase Implementation Log

> Internal chronological log of phase decisions, scope changes, implementations, verifications, and commits for review.

---

## Project Initialization & Mapping (2026-12-12)

### Completed Actions
1. **Codebase Mapping (`/gsd-map-codebase`)** — Commit `be22078`
   - Audited existing single-node Go crawler across 4 parallel mapper agents (`tech`, `arch`, `quality`, `concerns`).
   - Produced `.planning/codebase/{STACK,INTEGRATIONS,ARCHITECTURE,STRUCTURE,CONVENTIONS,TESTING,CONCERNS}.md`.
   - Identified critical single-node gaps before distributed crawling: missing `robots.txt` compliance, missing per-domain rate limiting and retry/backoff, HTTP 4xx/5xx HTML responses marked `completed`, SSRF proxy/redirect/IPv6 edge cases, `O(N)` `GetStats()`, and synchronous checkpointing.

2. **Project Initialization & Domain Research (`/gsd-new-project`)**
   - Created `.planning/PROJECT.md` and `.planning/config.json` (`commit_docs: false` — manual commits only upon user approval).
   - Ran 4 parallel project researchers (`STACK.md`, `FEATURES.md`, `ARCHITECTURE.md`, `PITFALLS.md`) and synthesized `.planning/research/SUMMARY.md`.
   - **Scope Decision (User):**
     - Phase 1 kept strictly to **HTTP status classification + SSRF/IPv6 fixes** (`FETCH-01..03`).
     - `O(1)` `URLManager.GetStats()` counters and async background checkpointing deferred to `v2` (`PERF-01`, `PERF-02`).
     - Distributed topology (`DIST-01`) deferred to Phase 5 discussion (`/gsd-discuss-phase 5`).
   - Created `.planning/REQUIREMENTS.md` (11 v1 requirements mapped across 5 phases).

3. **Automated Testing & CI/CD Pipeline Setup**
   - Created `scripts/run_e2e_mock.py`: isolated mock-site E2E suite against `testsite/server.py` (37-page health check, 4-worker CLI crawl, duplicate-detection fixture crawl, and server-mode Start $\to$ Pause $\to$ Checkpoint $\to$ Resume $\to$ Completed lifecycle).
   - Created `scripts/ci.ps1`: one-command local verification (`go vet ./...`, `go test -count=1 -race ./...`, and `python scripts/run_e2e_mock.py`).
   - Created `.github/workflows/ci.yml`: GitHub Actions CI workflow running `gofmt`, `go vet`, `go test -count=1 -race ./...`, and `scripts/run_e2e_mock.py` on every push/PR to `main`.
   - Verified `scripts/ci.ps1` passed end-to-end (exit code 0, all 6 tested Go packages green under `-race`, all 4 mock-site E2E checks green).

4. **Phase 1 Discussion (`/gsd-discuss-phase 1`)**
   - Locked Phase 1 implementation decisions in `.planning/phases/01-fetcher-correctness-ssrf-hardening/01-CONTEXT.md`:
     - `FETCH-01`: `2xx` = success, `429`/`5xx` = retryable error, other `4xx` = permanent error (never saved/completed).
     - `FETCH-02`: `Proxy: nil` when `!AllowLocal`, DNS resolution in `CheckRedirect`, and blocking cross-domain redirects when `SameDomainOnly` is enabled.
     - `FETCH-03`: Parse IPv6 literals before `net.SplitHostPort` in `isDisallowedHostname`.
     - Mock-site CI: Add HTML `404`/`500` test route to `testsite/server.py` and enable `--strict-http-errors` in CI.

5. **Phase 1 Planning & Plan Verification (`/gsd-plan-phase 1`)**
   - Researched exact call sites in `.planning/phases/01-fetcher-correctness-ssrf-hardening/01-RESEARCH.md`.
   - Created 2-wave plan:
     - `01-01-PLAN.md` (Wave 1): `FETCH-01` status classification, `FETCH-02` SSRF proxy/redirect + `SameDomainOnly` redirect check, `FETCH-03` IPv6 recovery fix + Go unit tests.
     - `01-02-PLAN.md` (Wave 2): HTML 404/500 routes in `testsite/server.py` and `--strict-http-errors` E2E verification in `scripts/run_e2e_mock.py`, `scripts/ci.ps1`, and `.github/workflows/ci.yml`.
   - Verified by `gsd-plan-checker`: **PASS** (0 blockers, 0 warnings).

6. **Phase 1 Execution & Verification (`/gsd-execute-phase 1`)**
   - **Wave 1 (`01-01-SUMMARY.md`):**
     - `internal/fetcher/fetcher.go`: Added `Retryable bool` and `RetryAfter time.Duration` on `FetchResult`; classified `200..299` vs retryable `429`/`5xx` vs permanent `4xx`/non-2xx before `isHTMLContentType` / `io.ReadAll`; disabled `http.ProxyFromEnvironment` (`Proxy: nil`) when `!AllowLocal`; added fail-closed DNS IP resolution and `SameDomainOnly` (`parser.IsSameDomain`) enforcement in `CheckRedirect`.
     - `internal/controller/controller.go`: Passed `SameDomainOnly` and `SeedHost` from `NewController` into `fetcher.Config`.
     - `internal/state/recovery.go`: Parsed `net.ParseIP(strings.Trim(h, "[]"))` before `net.SplitHostPort` in `isDisallowedHostname`.
     - Added unit tests in `internal/fetcher/fetcher_test.go` and `internal/state/recovery_test.go`.
   - **Wave 2 (`01-02-SUMMARY.md`):**
     - `testsite/server.py`: Switched 404 responses to `text/html; charset=utf-8` and added dynamic `/status-500` HTML route (preserving 37 static `.html` files and 42 discovered URLs).
     - `scripts/run_e2e_mock.py`, `scripts/ci.ps1`, `.github/workflows/ci.yml`: Added `/status-500` E2E test (`status == "failed"`, `status_code == 500`, 0 saved `.html` files) and enabled `--strict-http-errors` in local and GitHub Actions CI.
   - **Verification (`01-VERIFICATION.md`):**
     - `gsd-verifier`: **PASS** (7/7 must-haves verified).
     - `scripts/ci.ps1`: **PASS** (`go vet ./...`, `go test -count=1 -race ./...` across all 6 tested packages, and all 5 E2E checks).
   - **Committed & Pushed:** `56254fb` on `main`; GitHub Actions run `48966510531` passed.

7. **Phase 2 Discussion (`/gsd-discuss-phase 2`)**
   - Locked Phase 2 decisions in `.planning/phases/02-rfc-9309-robots-txt-compliance/02-CONTEXT.md` (with downstream Phase 6 Markdown+Images ZIP web app goal recorded in `PROJECT.md`):
     - Blocked URLs marked `StatusFailed` with `"robots.txt disallowed"` prefix + `RobotsBlocked` counter.
     - `RespectRobots` defaults to `true`, with optional `-ignore-robots` / `respect_robots` override.
     - `Crawl-delay` capped at `30s`; `/robots.txt` + `/robots-blocked.html` added to `testsite/server.py` and `scripts/run_e2e_mock.py`.

8. **Pre-Phase 2 Ponytail Audit & Two-Pass Cleanup (`641b7db`, `9059381`, `e9211d5`)**
   - **Pass 1 (`641b7db` — Bugs #1–#5):** Fixed `NewWorkerPool` empty `storageDir` write race, removed leaked `sessionCancel` context, staged `checkpoint.prev.json` before rotation with unit test (`TestCommitFile_RotationFailurePreservesBackup`), used `absSaved` in `urlmanager.Restore` with unit test (`TestRestore_BackslashSavedPath`), and fixed dashboard host/domain/optional-API-base/path-truncation UI bugs (adding `same_domain` to `CrawlStatusResponseDTO`).
   - **Pass 2 (`9059381` — Refactors #6–#12):** Unified `WriteAtomic`/`CommitFileWithBackup` in `internal/state`, shared `urlmanager.ValidateSavedPath`, trimmed `isDisallowedIP`, deleted 6 verified zero-caller methods, merged `Pause`/`Resume` via `transitionControl`, consolidated lifecycle handlers and `web/js/app.js` bindings, and removed internal `json:` tags from `StartCrawlRequest`.
   - **Verification & Step 1 Follow-up (`e9211d5`):** Added `TestService_StopMidCrawl` (`internal/server/service_test.go`) and `tmp->target` double-rollback assertion in `TestCommitFile_RotationFailurePreservesBackup`. Passed `scripts/ci.ps1` and GitHub Actions run `49125589435` (`ubuntu-latest`, `25s`).

9. **Standalone `MaxDepth` Feature (`c90faf6`)**
   - Changed `Controller.scheduleDiscoveredLinks` to check `MaxDepth >= 0` so `0` crawls only the seed URL while `-1` disables depth limits and `<= -2` is rejected cleanly.
   - Switched `StartCrawlRequest.MaxDepth` to `*int` so omitted depth still defaults to `2` (fresh) or preserves checkpoint depth (`0`/`-1` on resume), removed `omitempty` on status `max_depth` JSON so `0` serializes explicitly, added CLI `-max-depth` validation, and added an **Unlimited depth** checkbox to the dashboard modal.
   - Added deterministic unit and HTTP handler tests across `controller`, `state`, and `server`; verified with `scripts/ci.ps1`.

10. **Phase 2 Planning (`/gsd-plan-phase 2`)**
    - Researched RFC 9309 + `singleflight` + bounded LRU integration in `.planning/phases/02-rfc-9309-robots-txt-compliance/02-RESEARCH.md`.
    - Mapped 19 files to existing codebase patterns in `02-PATTERNS.md` and generated `02-VALIDATION.md` plus executable plans (`02-01` through `02-05`).
    - Verified via `gsd-plan-checker` (PASS: `0` blockers, `0` warnings, `0` info) and post-planning coverage gates (`6/6` requirements/decisions covered).

11. **Dashboard Unslop & README Update (`9e27aea`, `554c726`, `eef8610`)**
    - Redesigned `web/` (`assets/logo.svg`, `index.html`, `css/styles.css`, `js/components.js`, `js/dashboard.js`, `js/app.js`) around a matte graphite palette, warm amber signal accent, uniform 1.5-stroke SVG icons, calm sentence-case copy, tabular numbers, asymmetric monitoring proportions, and grounded bottom controls.
    - Updated `README.md` with Phase 1 hardening, `MaxDepth` semantics (`0` / `-1`), CI/E2E suite details, accurate codebase inventory, and a high-level Development Plan & Future Scope overview.

12. **Phase 2 Execution & Verification (`/gsd-execute-phase 2` — 2026-12-14, `f77269b`)**
    - **Wave 1 (`02-01`):** Added `github.com/temoto/robotstxt v1.1.2` and `golang.org/x/sync v0.25.0`; extracted `newSSRFTransport`, `newCheckRedirect`, and `(*Fetcher).Transport()` in `internal/fetcher/fetcher.go`; built `RobotsCache` (`internal/fetcher/robots.go`) with `singleflight.DoChan`, `1,024`-host bounded LRU (`24h`/`5m` TTLs), `500 KiB` newline-safe truncation, 5-hop cross-host SSRF redirect handling, `TestAgent` enforcement (`4xx` allow-all, `5xx`/timeout fail-closed, `ParseError` fallback), and `MaxCrawlDelay` (`30s`) capping; added 8 unit/race tests in `internal/fetcher/robots_test.go`.
    - **Wave 2 (`02-02`):** Exported `RobotsBlockedErrorPrefix = "robots.txt disallowed"` and `Stats.RobotsBlocked` (`internal/urlmanager/manager.go`) keeping `URLStatus` strictly 4 states, and added `RespectRobots *bool` (`json:"respectRobots,omitempty"`) to `state.CheckpointConfig` with legacy v1 compatibility tests.
    - **Wave 3 (`02-03`):** Enforced pre-fetch `RobotsCache.Check` inside `WorkerPool.processJob` (propagating `CrawlDelay` without sleeping and preserving caller `context.Canceled`), wired `Config.RespectRobots` (`true` default) and `RobotsCache.Close()` before `wg.Wait()` in `Controller`, updated `TestController_MaxPages_SeedOnly`, and added controller compliance tests.
    - **Wave 4 (`02-04`):** Exposed `respect_robots` and `robots_blocked` across `internal/server` DTOs, `CrawlerService` precedence/resume logic, and HTTP handlers while keeping `allow_local` strictly omitted from client DTOs (`web/` untouched).
    - **Wave 5 (`02-05`):** Registered `-ignore-robots` and `Robots Blocked:` summary output in `cmd/crawlsync/main.go`, added dynamic `/robots.txt` + `/robots-blocked.html` routes in `testsite/server.py`, and extended `scripts/run_e2e_mock.py` with `check_robots_compliance`.
    - **Verification (`02-VERIFICATION.md`):** `gsd-verifier` passed `22/22` must-haves (`POLITE-01`, `POLITE-02`, `D-01`..`D-04`, all STRIDE mitigations); `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` passed end-to-end.

---

## Upcoming Phases
- **Phase 1:** Fetcher Correctness & SSRF Hardening (`FETCH-01`, `FETCH-02`, `FETCH-03`) — *Complete (`56254fb`)*
- **Phase 2:** RFC 9309 `robots.txt` Compliance (`POLITE-01`, `POLITE-02`) — *Complete (`f77269b`)*
- **Phase 3:** Per-Domain Rate Limiting & Retry/Backoff Scheduler (`SCHED-01`, `SCHED-02`, `SCHED-03`) — *Next*
- **Phase 4:** Distributed Interfaces & Storage Decoupling (`PREP-01`, `PREP-02`)
- **Phase 5:** Distributed Crawling Architecture (`DIST-01`)
