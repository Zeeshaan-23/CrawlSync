---
phase: 05-distributed-crawling-architecture
plan: 01
subsystem: core-prerequisites
tags: [urlmanager, controller, fetcher, distributed, prerequisites]
requires: []
provides:
  - "urlmanager.Manager.MarkPending(normURL string) error with O(1) incremental stats parity"
  - "controller.NormalizeHostKey(rawURL string) string exported helper"
  - "fetcher.FetchResult.ContentType populated from HTTP Content-Type header"
affects:
  - internal/urlmanager
  - internal/controller
  - internal/fetcher
tech-stack:
  added: []
  patterns:
    - "Remove-before-mutate / add-after-mutate applyStatusDelta bracketing for O(1) stats parity"
    - "Thin unexported wrapper delegating to exported helper to avoid internal churn"
key-files:
  created: []
  modified:
    - internal/urlmanager/manager.go
    - internal/urlmanager/manager_test.go
    - internal/controller/frontier.go
    - internal/fetcher/fetcher.go
    - internal/fetcher/fetcher_test.go
key-decisions:
  - "Keep controller.URLStore unchanged; Phase 5 Coordinator will embed it and require MarkPending locally."
  - "Preserve RetryCount and ErrorMessage in MarkPending so shutdown releases and stale-lease reclaims do not consume retry budget."
  - "Populate FetchResult.ContentType before the non-HTML check so both accepted HTML and rejected non-HTML 2xx responses report Content-Type."
  - "Zero new dependencies added; go.mod and go.sum remain completely untouched."
status: complete
actuals:
  tasks: 2
  commits: 0
plan_head_before: "N/A (no commits created; commit_docs: false)"
plan_head_after: "N/A (no commits created; commit_docs: false)"
completed: 2026-12-29
---

# Phase 05 Plan 01: Core Prerequisites Summary

Implemented the three minimal, non-breaking core prerequisites required by the Phase 5 `internal/cluster` package while keeping `controller.URLStore`, `go.mod`, and `go.sum` completely unchanged.

## Tasks Completed

### Task 1: Add `urlmanager.Manager.MarkPending` with O(1) incremental stats parity
- **Modified:** `internal/urlmanager/manager.go`
  - Added `func (m *Manager) MarkPending(normURL string) error` adjacent to `MarkInProgress`.
  - Acquires `m.mu.Lock()` with `defer m.mu.Unlock()`; returns `fmt.Errorf("url not found: %s", normURL)` if absent.
  - Brackets mutation with `applyStatusDelta(&m.stats, item.Status, item.ErrorMessage, -1)` before and `applyStatusDelta(&m.stats, item.Status, item.ErrorMessage, 1)` after.
  - Sets `item.Status = StatusPending`, `item.NextRetryAt = nil`, `item.UpdatedAt = time.Now()`.
  - Preserves `item.RetryCount` and `item.ErrorMessage` (note: `applyStatusDelta` counts `RobotsBlocked` only when `Status == StatusFailed`, so stats stay exact).
- **Modified:** `internal/urlmanager/manager_test.go`
  - Added `TestURLManager_MarkPending` covering:
    1. `in_progress -> pending` (status, cleared `NextRetryAt`, updated `UpdatedAt`, `InProgress -1` / `Pending +1`, oracle parity).
    2. `retrying -> pending` (`RetryCount == 2` and `ErrorMessage` preserved, `NextRetryAt == nil`, `Retrying -1` / `Pending +1`, oracle parity).
    3. Unknown URL returns error containing `"url not found"` without altering `Stats`.
    4. Robots-blocked `failed -> pending` decrements `Failed` and `RobotsBlocked` cleanly, preserves `ErrorMessage`, and matches `scanStatsOracle`.
- **Untouched:** `internal/controller/interfaces.go` (`controller.URLStore` unchanged).

### Task 2: Export `controller.NormalizeHostKey` and populate `fetcher.FetchResult.ContentType`
- **Modified:** `internal/controller/frontier.go`
  - Exported `func NormalizeHostKey(rawURL string) string` with the existing scheme-agnostic normalization logic (lowercasing, trimming, stripping `:80` for `http` and `:443` for `https`, preserving non-default ports, returning `""` on blank input).
  - Kept unexported `func normalizeHostKey(rawURL string) string` as a one-line wrapper delegating to `NormalizeHostKey(rawURL)`.
  - Zero mutexes added to `HostFrontier`.
- **Modified:** `internal/fetcher/fetcher.go`
  - Added `ContentType string` field to `FetchResult`.
  - Assigned `res.ContentType = contentType` immediately after `contentType := resp.Header.Get("Content-Type")` and before `!isHTMLContentType(contentType)`.
  - Left HTTP status classification, SSRF dial/redirect checks, and `DefaultMaxBodySize` unchanged.
- **Modified:** `internal/fetcher/fetcher_test.go`
  - Extended `TestFetcher_HTMLSuccess` to assert `res.ContentType == "text/html; charset=utf-8"`.
  - Extended `TestFetcher_NonHTMLRejected` to assert `res.ContentType == "application/json"`.
- **Untouched:** `go.mod`, `go.sum`.

## Verification Status

**Shell Verification:** **PASS** (user-executed 2026-12-29: `go vet ./...` clean; `go test -count=1 -race ./...` green — `urlmanager` 2.312s, `controller` 27.369s, `fetcher` 4.476s).

Run manually when shell is available:
```powershell
go vet ./...
go test -count=1 -race ./internal/urlmanager ./internal/controller ./internal/fetcher
git status --short
```

### Manual Code, Import & Type Review

- **`internal/urlmanager/manager.go`:** All referenced identifiers (`fmt`, `time`, `m.mu`, `m.urls`, `m.stats`, `applyStatusDelta`, `StatusPending`) exist with matching types and imports. Lock covers lookup, delta removal, field updates, and delta addition. `RetryCount` and `ErrorMessage` are preserved.
- **`internal/urlmanager/manager_test.go`:** Uses existing helpers (`NewManager`, `assertStatsParity`, `scanStatsOracle`) and existing imports (`errors`, `fmt`, `strings`, `testing`, `time`). No unused variables or redeclarations; covers all 4 required test cases.
- **`internal/controller/frontier.go`:** `NormalizeHostKey` uses existing imports (`net/url`, `strings`). `normalizeHostKey` delegates cleanly with identical signature. No `sync.Mutex` or `sync.RWMutex` present in `HostFrontier`.
- **`internal/controller/interfaces.go`:** Untouched.
- **`internal/fetcher/fetcher.go`:** `FetchResult.ContentType` is `string`, matching `resp.Header.Get("Content-Type")`. Assigned on 2xx responses before the HTML content-type check. No new imports or logic changes to status/SSRF/size limits.
- **`internal/fetcher/fetcher_test.go`:** Both new assertions match the `Content-Type` headers set by the respective `httptest.NewServer` handlers.
- **`go.mod` / `go.sum`:** Untouched.

## Deviations from Plan

None — code changes follow `05-01-PLAN.md` strictly. Note that `controller.NormalizeHostKey` unit tests were not added because `internal/controller/frontier_test.go` was not listed in `files_modified`; shell test/vet verification is marked `PENDING` due to environment exit code `-1073741502`.

## Git Policy Compliance

- No `git commit` or `git push` commands were executed (`commit_docs: false`, user approval required).

## Known Stubs

None.

## Self-Check: PASSED (Manual Review; Shell Tests PENDING)

- [x] `internal/urlmanager/manager.go` contains `func (m *Manager) MarkPending(normURL string) error`
- [x] `internal/urlmanager/manager_test.go` contains `TestURLManager_MarkPending`
- [x] `internal/controller/frontier.go` exports `func NormalizeHostKey(rawURL string) string` with `normalizeHostKey` delegating to it
- [x] `internal/fetcher/fetcher.go` defines `FetchResult.ContentType` and sets it before `!isHTMLContentType(contentType)`
- [x] `internal/fetcher/fetcher_test.go` asserts `res.ContentType` for HTML and non-HTML responses
- [x] `internal/controller/interfaces.go`, `go.mod`, and `go.sum` were not modified
- [x] Summary written to `.planning/phases/05-distributed-crawling-architecture/05-01-SUMMARY.md`
- [ ] Shell verification (`go vet`, `go test -race`, `git status`) — `PENDING (run_command exited -1073741502)`
