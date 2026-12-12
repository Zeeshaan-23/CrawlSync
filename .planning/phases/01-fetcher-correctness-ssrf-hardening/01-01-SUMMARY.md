---
phase: 01-fetcher-correctness-ssrf-hardening
plan: 01
subsystem: fetcher-and-recovery
tags: [fetcher, ssrf, http-status, ipv6, redirect, proxy]
requires: []
provides:
  - "2xx-only fetch success with Retryable/RetryAfter metadata on FetchResult"
  - "Transport.Proxy = nil when !AllowLocal and DNS-resolved + SameDomainOnly CheckRedirect"
  - "Portless IPv6 literal parsing in isDisallowedHostname"
affects:
  - internal/fetcher
  - internal/controller
  - internal/state
tech-stack:
  added: []
  patterns:
    - "Pre-body HTTP status classification in Fetcher.Fetch"
    - "Fail-closed DNS resolution in CheckRedirect"
    - "IP literal parsing prior to SplitHostPort in recovery hostname validation"
key-files:
  created: []
  modified:
    - internal/fetcher/fetcher.go
    - internal/fetcher/fetcher_test.go
    - internal/controller/controller.go
    - internal/state/recovery.go
    - internal/state/recovery_test.go
decisions:
  - "Added Retryable bool and RetryAfter time.Duration to FetchResult for Phase 3 scheduler consumption"
  - "Added SameDomainOnly and SeedHost to fetcher.Config with via[0] fallback so existing New(Config{...}) callers remain compatible"
status: complete
completed: 2026-12-12
---

# Phase 1 Plan 01: Fetcher Correctness & SSRF Hardening Summary

**2xx-only HTTP status classification with retryability metadata, proxy/redirect SSRF hardening, and portless IPv6 recovery validation**

## Performance

- **Tasks:** 3/3 completed
- **Files modified:** 5

## Accomplishments

1. **HTTP Status Classification (`FETCH-01`, `D-01`):**
   - Added `Retryable bool` and `RetryAfter time.Duration` to `FetchResult` in `internal/fetcher/fetcher.go`.
   - Updated `Fetcher.Fetch` to check `resp.StatusCode < 200 || resp.StatusCode >= 300` immediately after setting `res.StatusCode` and before `isHTMLContentType` or `io.ReadAll`.
   - Classified `429` and `500..599` as `Retryable: true` (`retryable HTTP status %d`) and all other non-2xx statuses (including `404` HTML error pages) as `Retryable: false` (`HTTP status %d`), returning before reading the body or persisting to disk.
   - Added `TestFetcher_StatusClassification` in `internal/fetcher/fetcher_test.go`.

2. **SSRF Proxy & Redirect Hardening (`FETCH-02`, `D-02`, `D-03`, `D-04`):**
   - Added `SameDomainOnly bool` and `SeedHost string` to `fetcher.Config`.
   - Configured `http.Transport.Proxy` to `nil` when `!cfg.AllowLocal` (only enabling `http.ProxyFromEnvironment` when `cfg.AllowLocal` is true).
   - Hardened `CheckRedirect` to enforce `http`/`https` schemes, enforce `parser.IsSameDomain` against `cfg.SeedHost` (or `via[0].URL.Hostname()` fallback) when `cfg.SameDomainOnly` is true, and when `!cfg.AllowLocal`, reject empty/`localhost`/`.local` hosts, check IP literals via `isDisallowedIP`, and resolve hostnames via `net.DefaultResolver.LookupIP` (failing closed on DNS errors or any disallowed resolved IP).
   - Updated `NewController` in `internal/controller/controller.go` to parse `cfg.StartURL` and pass `SameDomainOnly` and `SeedHost` to `fetcher.New`.
   - Added `TestFetcher_ProxyDisabledWhenDisallowLocal`, `TestFetcher_RedirectSSRFBlocked`, and `TestFetcher_RedirectSameDomain` in `internal/fetcher/fetcher_test.go`.

3. **Portless IPv6 Recovery Fix (`FETCH-03`, `D-05`):**
   - Updated `isDisallowedHostname` in `internal/state/recovery.go` to normalize with `strings.ToLower(strings.TrimSpace(host))`, reject `""`, `"localhost"`, and `.local` suffixes, and evaluate `net.ParseIP(strings.Trim(h, "[]"))` before `net.SplitHostPort` so portless IPv6 literals (`::1`, `fe80::1`, `2001:db8::1`, `[::1]`) are handled accurately.
   - Added `TestIsDisallowedHostname` in `internal/state/recovery_test.go`.

## Deviations from Plan

None - plan executed as written (commits omitted per orchestrator instruction).

## Verification Results

- `go test -count=1 -race ./internal/fetcher -run TestFetcher_StatusClassification`: PASS (`ok crawlsync/internal/fetcher 1.959s`)
- `go test -count=1 -race ./internal/fetcher ./internal/controller`: PASS (`ok crawlsync/internal/fetcher 3.166s`, `ok crawlsync/internal/controller 4.483s`)
- `go test -count=1 -race ./internal/state -run TestIsDisallowedHostname`: PASS (`ok crawlsync/internal/state 2.202s`)
- `go vet ./...`: PASS (exit code 0)
- `go test -count=1 -race ./...`: PASS
  - `crawlsync/internal/controller`: ok (5.740s)
  - `crawlsync/internal/fetcher`: ok (3.638s)
  - `crawlsync/internal/parser`: ok (1.878s)
  - `crawlsync/internal/server`: ok (5.115s)
  - `crawlsync/internal/state`: ok (2.493s)
  - `crawlsync/internal/urlmanager`: ok (2.022s)

## Self-Check: PASSED

- All modified files exist on disk and all verification commands passed after the final edit.
- No `git commit` or `git push` was executed.
