---
phase: "5"
slug: "distributed-crawling-architecture"
status: validated
nyquist_compliant: true
wave_0_complete: true
created: "2026-12-29"
---

# Phase 5 — Validation Strategy

> Per-phase validation contract for feedback sampling during execution.

---

## Test Infrastructure

| Property | Value |
|----------|-------|
| **Framework** | Go standard library `testing` (`-race`) + Python 3 stdlib E2E (`scripts/run_e2e_mock.py`) |
| **Config file** | `go.mod` (`go 1.27.3`), `scripts/ci.ps1` |
| **Quick run command** | `go test -count=1 -race ./internal/cluster ./internal/server ./internal/urlmanager ./internal/controller ./internal/fetcher` |
| **Full suite command** | `go vet ./...; go test -count=1 -race ./...; powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` |
| **Estimated runtime** | ~35 seconds (unit/race), ~70 seconds (full CI with standalone + distributed mock-site E2E) |

---

## Sampling Rate

- **After every task commit:** Run `go test -count=1 -race` on the touched package(s)
- **After every plan wave:** Run `go test -count=1 -race ./internal/urlmanager ./internal/fetcher ./internal/controller ./internal/cluster ./internal/server`
- **Before `/gsd-verify-work`:** Full `scripts/ci.ps1 -StrictHttpErrors` (including multi-process distributed E2E) must pass green
- **Max feedback latency:** 75 seconds

---

## Per-Task Verification Map

| Task ID | Plan | Wave | Requirement | Threat Ref | Secure Behavior | Test Type | Automated Command | File Exists | Status |
|---------|------|------|-------------|------------|-----------------|-----------|-------------------|-------------|--------|
| 05-01-01 | 01 | 1 | DIST-01 | — | Minimal non-breaking prerequisites (`urlmanager.Manager.MarkPending`, exported `controller.NormalizeHostKey`, `fetcher.FetchResult.ContentType`) | unit + race | `go test -count=1 -race ./internal/urlmanager ./internal/controller ./internal/fetcher` | ✅ extended | ✅ green |
| 05-02-01 | 02 | 2 | DIST-01 | T-05-01 / T-05-02 / T-05-09 | `internal/cluster` protocol DTOs, `worker_id` validation, length-invariant SHA-256 + `subtle.ConstantTimeCompare` bearer auth, `IsLoopbackHost`, fail-closed non-loopback check | unit + race | `go test -count=1 -race -run "TestAuth|TestProtocol" ./internal/cluster` | ✅ added in 05-02 | ✅ green |
| 05-02-02 | 02 | 2 | DIST-01 | T-05-03 / T-05-04 / T-05-05 / T-05-06 / T-05-07 / T-05-08 | `Coordinator` lease/heartbeat/reaper state machine, 128-bit `crypto/rand` fencing tokens (`409`), bounded `DefaultMaxLeaseReclaims = 3`, off-lock `RobotsCache.Check` & `LocalPageStore.Save` with `inFlightOps`, re-validation of `SameDomainOnly`/`MaxDepth`/`MaxPages`, `crawlRunner` interface conformance | unit + race | `go test -count=1 -race -run "TestCoordinator" ./internal/cluster` | ✅ added in 05-02 | ✅ green |
| 05-02-03 | 02 | 2 | DIST-01 | T-05-06 | Stateless `Worker` HTTP client reusing `fetcher.Fetcher` & `parser.ExtractLinks`, per-session `SameDomainOnly` redirect safety (never overrides `-allow-local`), `409`/`404` handling, graceful `NACK` release on shutdown | integration (`httptest`) + race | `go test -count=1 -race -run "TestWorker" ./internal/cluster` | ✅ added in 05-02 | ✅ green |
| 05-03-01 | 03 | 3 | DIST-01 | T-05-01 / T-05-02 / T-05-03 / T-05-04 / T-05-07 / T-05-08 | `internal/server` `crawlRunner` reuse in `CrawlerService`, `decodeJSONBodyWithLimit` (`10 MiB` ACK / `64 KiB` control / `1 MiB` existing), `/api/cluster/*` routes + `postOnlyAPIRoutes`, bearer auth middleware, fail-closed non-loopback bind in `NewServer`, unauthenticated read-only `GET /api/cluster/status` | integration (`httptest`) + race | `go test -count=1 -race ./internal/server` | ✅ added in 05-03 | ✅ green |
| 05-04-01 | 04 | 4 | DIST-01 | T-05-01 | Single binary `-mode standalone|coordinator|worker` (default `standalone`), `-coordinator`, `-worker-id`, `-cluster-token` / `CRAWLSYNC_CLUSTER_TOKEN`, `-lease-ttl`, `-heartbeat-interval`, fail-closed non-loopback check, graceful `SIGINT`/`SIGTERM` shutdown | build + vet | `go vet ./...; go build ./cmd/crawlsync` | ✅ (`cmd/crawlsync/main.go`) | ✅ green |
| 05-04-02 | 04 | 4 | DIST-01 | T-05-09 | Minimal Cluster section in matte graphite dashboard (`web/index.html`, `web/css/styles.css`, `web/js/{api,components,dashboard,app}.js`) with `escapeHTML`, hiding worker table clutter in `standalone` mode | static + E2E | `go test -count=1 -race ./internal/server` | ✅ (`web/*`) | ✅ green |
| 05-04-03 | 04 | 4 | DIST-01 | — | Multi-process distributed E2E (`1 Coordinator + 2 Workers` against mock site): zero dupes, 1x `/robots.txt`, pacing, kill-1-worker mid-crawl lease reclaim & completion + standalone regression | E2E (multi-process) | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` | ✅ (extended `scripts/run_e2e_mock.py`) | ✅ green |

*Status: ⬜ pending · ✅ green · ❌ red · ⚠️ flaky*

---

## Wave 0 Requirements

No separate Wave 0 install or framework scaffolding is required. All test files are created directly inside their implementing plans using Go stdlib `testing` + `net/http/httptest` and existing Python 3 `scripts/run_e2e_mock.py`.

---

## Manual-Only Verifications

Visual inspection of the minimal **Cluster** section in `coordinator` mode (matte graphite tokens, responsive table layout, `Standalone` vs `Coordinator` badge cleanliness) may be optionally spot-checked in a browser during `/gsd-verify-work`.

---

## Validation Sign-Off

- [x] All tasks have `<automated>` verify commands
- [x] Sampling continuity: no 3 consecutive tasks without automated verify
- [x] Zero new external dependencies required
- [x] No watch-mode flags
- [x] Feedback latency < 75s (all 7 Go `-race` packages ~61s; full CI green)
- [x] `nyquist_compliant: true` set in frontmatter

**Approval:** passed 2026-12-29 (user-executed `go vet ./...`, `go build`, `go test -count=1 -race ./...`, and `scripts/ci.ps1 -StrictHttpErrors`)
