---
phase: "02"
slug: "rfc-9309-robots-txt-compliance"
status: ready
nyquist_compliant: true
wave_0_complete: false
created: "2026-12-13"
---

# Phase 02 — Validation Strategy

> Per-phase validation contract for feedback sampling during execution.

---

## Test Infrastructure

| Property | Value |
|----------|-------|
| **Framework** | Go `testing` (`go test`) + Python 3 E2E harness (`scripts/run_e2e_mock.py`) |
| **Config file** | `scripts/ci.ps1` (local CI), `.github/workflows/ci.yml` (GitHub Actions CI) |
| **Quick run command** | `go test -count=1 -race ./internal/fetcher ./internal/controller ./internal/urlmanager ./internal/state ./internal/server` |
| **Full suite command** | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` |
| **Estimated runtime** | ~20 seconds |

---

## Sampling Rate

- **After every task commit:** Run the task's `<verify><automated>` command
- **After every plan wave:** Run `go vet ./...` and `go test -count=1 -race ./...`
- **Before `/gsd-verify-work`:** Full suite (`powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors`) must be green
- **Max feedback latency:** 25 seconds

---

## Per-Task Verification Map

| Task ID | Plan | Wave | Requirement | Threat Ref | Secure Behavior | Test Type | Automated Command | File Exists | Status |
|---------|------|------|-------------|------------|-----------------|-----------|-------------------|-------------|--------|
| 02-01-01 | 01 | 1 | POLITE-01 | T-02-01 / T-02-03 / T-02-SC | `RobotsCache` tracer coalesces concurrent host fetches via `singleflight`, extracts/caps `CrawlDelay` (`<= 30s`), shares `Fetcher.Transport()` & `newCheckRedirect` | unit (`-race`) | `go test -count=1 -race ./internal/fetcher -run "TestFetcher_\|TestRobotsCache_Tracer\|TestRobotsCache_Singleflight"` | ❌ W0 | ⬜ pending |
| 02-01-02 | 01 | 1 | POLITE-01, POLITE-02 | T-02-01 / T-02-02 / T-02-03 | `RobotsCache` enforces `500 KiB` newline-trimmed cap, `1,024`-host LRU, `24h`/`5m` TTL, 5-hop SSRF redirects, RFC 9309 status/path rules, and `CrawlDelay` clamping | unit (`-race`) | `go test -count=1 -race ./internal/fetcher` | ❌ W0 | ⬜ pending |
| 02-02-01 | 02 | 2 | POLITE-02 | T-02-05 | `URLManager` tracks `RobotsBlocked` under `StatusFailed` (`"robots.txt disallowed"`) consistently across `GetStats()`, `Snapshot()`, and `Restore(RetryFailed)` | unit (`-race`) | `go test -count=1 -race ./internal/urlmanager` | ✅ extend | ⬜ pending |
| 02-02-02 | 02 | 2 | POLITE-02 | T-02-04 | `CheckpointConfig.RespectRobots` (`*bool`, `omitempty`) preserves legacy v1 default (`nil` -> `true`) and explicit `&false` across `Save` & `LoadWithFallback` | unit (`-race`) | `go test -count=1 -race ./internal/state` | ✅ extend | ⬜ pending |
| 02-03-01 | 03 | 3 | POLITE-01, POLITE-02 | T-02-06 / T-02-07 | `WorkerPool.processJob` enforces `RobotsCache.Check` pre-fetch, propagates `CrawlDelay` without sleeping, preserves `context.Canceled`, and `Controller.Run` closes `RobotsCache` before `wg.Wait()` | unit (`-race`) | `go test -count=1 -race ./internal/controller -run "TestController_ActiveDownloadCancellation\|TestController_CompleteGraphCrawl"` | ✅ extend | ⬜ pending |
| 02-03-02 | 03 | 3 | POLITE-01, POLITE-02 | T-02-06 / T-02-07 | Controller integration tests verify default disallow, `RespectRobots: false` opt-out, `5xx` fail-closed, `30s`-capped `CrawlDelay`, cancellation preservation, and `TestController_MaxPages_SeedOnly` | unit (`-race`) | `go test -count=1 -race ./internal/controller` | ✅ extend | ⬜ pending |
| 02-04-01 | 04 | 4 | POLITE-02 | T-02-08 / T-02-09 | `StartCrawlRequestDTO`, `CrawlStatusResponseDTO`, `CrawlSessionResponseDTO`, `CrawlStatsResponseDTO`, and `CrawlerService` wire `respect_robots` and `robots_blocked` while keeping `allow_local` omitted | unit (`-race`) | `go test -count=1 -race ./internal/server -run "TestHandlers_SuccessfulResponses\|TestHandlers_MaxDepthZeroAndUnlimited\|TestService_ResumePreservesMaxDepthZeroAndUnlimited"` | ✅ extend | ⬜ pending |
| 02-04-02 | 04 | 4 | POLITE-02 | T-02-08 / T-02-09 | Server HTTP & service tests verify default `respect_robots: true`, explicit `false` serialization + resume persistence, `robots_blocked` stats, and `allow_local` rejection (`400`) | unit (`-race`) | `go test -count=1 -race ./internal/server` | ✅ extend | ⬜ pending |
| 02-05-01 | 05 | 5 | POLITE-02 | T-02-10 | CLI `-ignore-robots` flag wires `RespectRobots` across new, `-resume`, and `-serve` modes and prints `Robots Blocked:` summary | build+vet | `go test -count=1 -vet=all ./cmd/crawlsync` | ✅ extend | ⬜ pending |
| 02-05-02 | 05 | 5 | POLITE-01 | T-02-SC | `testsite/server.py` serves dynamic `/robots.txt` and `/robots-blocked.html` while keeping 37 static HTML files intact | smoke | `python -c "import glob, http.client, subprocess, sys, time; assert len(glob.glob('testsite/*.html')) == 37; ..."` | ✅ extend | ⬜ pending |
| 02-05-03 | 05 | 5 | POLITE-01, POLITE-02 | T-02-10 / T-02-SC | `scripts/run_e2e_mock.py` verifies default `/robots-blocked.html` blocking, `-ignore-robots` opt-out, 37-page/42-URL invariant, and full `scripts/ci.ps1 -StrictHttpErrors` pass | E2E + CI | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` | ✅ extend | ⬜ pending |

*Status: ⬜ pending · ✅ green · ❌ red · ⚠️ flaky*

---

## Wave 0 Requirements

- [ ] `internal/fetcher/robots_test.go` — `singleflight`, TTL/negative TTL, bounded LRU, `500 KiB` cap, SSRF & 5-hop redirect guard, `4xx`/`5xx`/timeout/`ParseError`, `Crawl-delay` cap
- [ ] `internal/urlmanager/manager_test.go` — `RobotsBlocked` count, `Snapshot` parity, `RetryFailed` reset
- [ ] `internal/state/recovery_test.go` — v1 `nil` vs explicit `false` `RespectRobots` checkpoint recovery & `Stats.RobotsBlocked`
- [ ] `internal/controller/controller_test.go` — `WorkerPool` pre-fetch blocking, `CrawlDelay` propagation, cancellation preservation (`Close()`), update `TestController_MaxPages_SeedOnly` for `RespectRobots` default
- [ ] `internal/server/handlers_test.go` & `internal/server/service_test.go` — `respect_robots` default/opt-out, resume persistence, `/api/crawl/stats` `robots_blocked`, `allow_local` rejection
- [ ] Extend `testsite/server.py` and `scripts/run_e2e_mock.py` (`check_robots_compliance`)

---

## Manual-Only Verifications

*All phase behaviors have automated verification.*

---

## Validation Sign-Off

- [x] All tasks have `<automated>` verify or Wave 0 dependencies
- [x] Sampling continuity: no 3 consecutive tasks without automated verify
- [x] Wave 0 covers all MISSING references
- [x] No watch-mode flags
- [x] Feedback latency < 25s
- [x] `nyquist_compliant: true` set in frontmatter

**Approval:** ready
