---
phase: "4"
slug: "distributed-interfaces-storage-decoupling"
status: validated
nyquist_compliant: true
wave_0_complete: true
created: "2026-12-29"
---

# Phase 4 — Validation Strategy

> Per-phase validation contract for feedback sampling during execution.

---

## Test Infrastructure

| Property | Value |
|----------|-------|
| **Framework** | Go standard library `testing` (with `-race`) + Python E2E (`scripts/run_e2e_mock.py`) |
| **Config file** | `go.mod` (`go 1.27.3`), `scripts/ci.ps1` |
| **Quick run command** | `go test -count=1 -race ./internal/urlmanager ./internal/state ./internal/controller ./internal/server` |
| **Full suite command** | `go vet ./...; go test -count=1 -race ./...` (plus `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` for phase gate) |
| **Estimated runtime** | ~25 seconds (unit/race), ~45 seconds (full CI with mock-site E2E) |

---

## Sampling Rate

- **After every task commit:** Run `go test -count=1 -race` on the touched package(s)
- **After every plan wave:** Run `go test -count=1 -race ./internal/urlmanager ./internal/state ./internal/controller ./internal/server`
- **Before `/gsd-verify-work`:** Full suite (`go vet ./...`, `go test -count=1 -race ./...`, `scripts/ci.ps1 -StrictHttpErrors`) must be green
- **Max feedback latency:** 45 seconds

---

## Per-Task Verification Map

| Task ID | Plan | Wave | Requirement | Threat Ref | Secure Behavior | Test Type | Automated Command | File Exists | Status |
|---------|------|------|-------------|------------|-----------------|-----------|-------------------|-------------|--------|
| 04-01-01 | 01 | 1 | PERF-01 | T-04-04 / T-04-07 | Incremental `stats` parity (incl. `MarkFailed(err==nil)` & `RobotsBlockedErrorPrefix`) and DoS-safe `bySeq map[int64]*URLItem` | unit + race + bench | `go test -count=1 -race -run "TestURLManager_(IncrementalStatsParity|BySequenceIndex)" ./internal/urlmanager` | ✅ added in 04-01 | ✅ green (11.48 ns/op `GetStats`, 83.52 ns/op `GetBySequence`) |
| 04-01-02 | 01 | 1 | PREP-02 | T-04-01 / T-04-02 | `ValidateSavedPath` accepts depth-0 flat and depth-1 `[0-9a-f]{2}` shards; rejects invalid depth/hex, `..`, trailing slash, symlink/dangling-symlink escapes | unit + race | `go test -count=1 -race -run "TestValidateSavedPath_ShardedAndSecurity" ./internal/urlmanager` | ✅ added in 04-01 | ✅ green |
| 04-01-03 | 01 | 1 | PREP-02 | T-04-01 / T-04-02 | `state.ValidateForRecovery` & `Manager.Restore` resume legacy flat and 1-level sharded checkpoints in-place | integration + race | `go test -count=1 -race -run "TestRecovery_ShardedAndLegacyLayouts" ./internal/state` | ✅ added in 04-01 | ✅ green |
| 04-02-01 | 02 | 2 | PREP-01 / PREP-02 | T-04-03 / T-04-05 / T-04-06 | `PageStore` + `LocalPageStore` atomic sharded writes (`WriteAtomic(shardDir, ...)`), pre-save validation, validated `Read` | unit + race | `go test -count=1 -race -run "TestLocalPageStore" ./internal/controller` | ✅ added in 04-02 | ✅ green |
| 04-02-02 | 02 | 2 | PREP-01 / PERF-01 | — | Consumer-defined `Frontier`, `URLStore`, `SessionStore` interfaces, backward-compatible `NewControllerWithDeps` (typed-nil safe), pre-loop `MaxPages` check in `scheduleDiscoveredLinks`, updated `filepath.WalkDir` assertions | unit + race | `go test -count=1 -race -run "TestController_(WithDepsAndPageStore|ScheduleDiscoveredLinks_MaxPagesNoLoopScan|CompleteGraphCrawl|ShutdownResultDraining|RobotsCompliance)" ./internal/controller` | ✅ updated + added in 04-02 | ✅ green |
| 04-03-01 | 03 | 3 | PREP-01 | — | Narrow read-only `server.URLStore` seam in `CrawlerService` with compile-time assertion and fake-store test | unit + race | `go test -count=1 -race -run "TestService_URLStoreInterface" ./internal/server` | ✅ added in 04-03 | ✅ green |
| 04-03-02 | 03 | 3 | PREP-01 / PREP-02 / PERF-01 | — | Full static check, race suite, and mock-site E2E gate | gate | `powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors` | ✅ (`scripts/ci.ps1`) | ✅ green |

*Status: ⬜ pending · ✅ green · ❌ red · ⚠️ flaky*

---

## Wave 0 Requirements

Existing Go `testing` infrastructure and `scripts/ci.ps1` cover all phase requirements. No Wave 0 install or framework scaffolding is required.

---

## Manual-Only Verifications

All phase behaviors have automated verification.

---

## Validation Sign-Off

- [x] All tasks have `<automated>` verify commands
- [x] Sampling continuity: no 3 consecutive tasks without automated verify
- [x] Wave 0 covers all MISSING references (none needed)
- [x] No watch-mode flags
- [x] Feedback latency < 60s (full `-race` suite ~54s; `internal/urlmanager` ~2.1s)
- [x] `nyquist_compliant: true` set in frontmatter

**Approval:** passed 2026-12-29 (user-executed `go vet ./...`, `go test -count=1 -race ./...`, benchmarks, and `scripts/ci.ps1 -StrictHttpErrors`)
