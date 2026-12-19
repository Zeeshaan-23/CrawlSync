---
phase: "03"
slug: "per-domain-rate-limiting-retry-backoff-scheduler"
status: draft
nyquist_compliant: false
wave_0_complete: false
created: "2026-12-16"
---

# Phase 03 — Validation Strategy

> Per-phase validation contract for feedback sampling during execution.

---

## Test Infrastructure

| Property | Value |
|----------|-------|
| **Framework** | Go `testing` (`go test -race`) + Python 3 E2E harness (`scripts/run_e2e_mock.py`) |
| **Config file** | `scripts/ci.ps1` (local CI), `.github/workflows/ci.yml` (GitHub Actions CI) |
| **Quick run command** | `go test -count=1 -race ./internal/fetcher ./internal/urlmanager ./internal/state ./internal/controller ./internal/server` |
| **Full suite command** | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` |
| **Estimated runtime** | ~22 seconds |

---

## Sampling Rate

- **After every task commit:** Run `go test -count=1 -race ./internal/<pkg>` (under 6 seconds)
- **After every plan wave:** Run `go vet ./...` and `go test -count=1 -race ./...` (~22 seconds total)
- **Before `/gsd-verify-work`:** `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` must be green
- **Max feedback latency:** 25 seconds

---

## Per-Task Verification Map

| Task ID | Plan | Wave | Requirement | Threat Ref | Secure Behavior | Test Type | Automated Command | File Exists | Status |
|---------|------|------|-------------|------------|-----------------|-----------|-------------------|-------------|--------|
| 03-01-01 | 01 | 1 | SCHED-03 | T-03-01 / — | `Retry-After` parsing with overflow safety; timeout/EOF retryable; `errSSRFBlocked` / cross-domain / `context.Canceled` never retried | unit (`-race`) | `go test -count=1 -race ./internal/fetcher` | ✅ (`fetcher_test.go`) | ⬜ pending |
| 03-02-01 | 02 | 1 | SCHED-03 | T-03-02 / — | `StatusRetrying` 5th status, `RetryCount` + deep-copied `NextRetryAt`, `-retry-failed` reset, negative bounds validation | unit (`-race`) | `go test -count=1 -race ./internal/urlmanager ./internal/state` | ✅ (`manager_test.go`, `recovery_test.go`) | ⬜ pending |
| 03-03-01 | 03 | 2 | SCHED-01, SCHED-02 | T-03-03 / — | `HostFrontier` round-robin, `rate.Limiter` `max(userDelay, crawlDelay)` + burst `min(workers,3)`, `backoff.FullJitter` cap, bounded idle eviction | unit (`-race`) | `go test -count=1 -race ./internal/controller -run "TestHostFrontier_\|TestBackoff_"` | ❌ Wave 0 (`frontier_test.go`, `backoff_test.go`) | ⬜ pending |
| 03-03-02 | 03 | 2 | SCHED-01, SCHED-02, SCHED-03 | T-03-04 / — | `Controller.Run` non-blocking `politenessTimer`, host-wide 429 cooldown vs per-URL 5xx retry, `Pause()` freeze & `Resume()` shift, checkpoint `-resume` | unit + integration (`-race`) | `go test -count=1 -race ./internal/controller` | ✅ (`controller_test.go`, `recovery_test.go`) | ⬜ pending |
| 03-04-01 | 04 | 3 | SCHED-02, SCHED-03 | T-03-05 / — | REST DTO validation (`domain_delay_ms < 0`, `max_retries < 0`), `status=retrying`, `retrying` stats, SSRF `allow_local` exclusion preserved | unit + integration (`-race`) | `go test -count=1 -race ./internal/server ./cmd/crawlsync` | ✅ (`handlers_test.go`, `service_test.go`) | ⬜ pending |
| 03-05-01 | 05 | 4 | SCHED-01, SCHED-02, SCHED-03 | — | `/flaky-503` recovery, `/rate-limited-429` `Retry-After` honoring, multi-worker pacing, 37 static HTML / 42 URL invariant | E2E | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` | ✅ (`server.py`, `run_e2e_mock.py`) | ⬜ pending |

*Status: ⬜ pending · ✅ green · ❌ red · ⚠️ flaky*

---

## Wave 0 Requirements

- [ ] `internal/controller/frontier_test.go` — `HostFrontier` unit tests (round-robin, non-blocking slow host, `rate.Limiter` + `CrawlDelay` composition, `ShiftBackoffs`, idle eviction)
- [ ] `internal/controller/backoff_test.go` — `FullJitter` `[0, min(60s, 1s*2^attempt)]` bounds, shift overflow safety, `Retry-After > 60s` immediate failure
- [ ] Extend `internal/fetcher/fetcher_test.go`, `internal/urlmanager/manager_test.go`, `internal/state/recovery_test.go`, `internal/controller/controller_test.go`, `internal/controller/recovery_test.go`, `internal/server/handlers_test.go`, `internal/server/service_test.go`

---

## Manual-Only Verifications

All core Phase 3 scheduler, rate-limiting, retry/backoff, persistence, and API behaviors have automated unit, `-race`, and mock-site E2E verification. Optional post-phase browser sanity check can confirm the `Retrying` badge/filter and Start modal `Domain Delay` / `Max Retries` inputs visually in `web/`.

---

## Validation Sign-Off

- [ ] All tasks have `<automated>` verify or Wave 0 dependencies
- [ ] Sampling continuity: no 3 consecutive tasks without automated verify
- [ ] Wave 0 covers all MISSING references
- [ ] No watch-mode flags
- [ ] Feedback latency < 25s
- [ ] `nyquist_compliant: true` set in frontmatter

**Approval:** pending
