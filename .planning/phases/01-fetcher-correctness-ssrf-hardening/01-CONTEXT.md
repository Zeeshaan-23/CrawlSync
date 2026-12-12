# Phase 1: Fetcher Correctness & SSRF Hardening - Context

**Gathered:** 2026-12-12
**Status:** Ready for planning

<domain>
## Phase Boundary

Deliver `FETCH-01`, `FETCH-02`, and `FETCH-03`:
1. Accurate HTTP status code classification in `Fetcher.Fetch` (never saving or marking `4xx`/`5xx` HTML error pages as `completed`, while distinguishing permanent `4xx` from retryable `429`/`5xx`).
2. SSRF proxy and redirect hardening in `Fetcher` (`Proxy: nil` when `!AllowLocal`, DNS-resolved IP checks in `CheckRedirect`, plus same-domain redirect enforcement when `SameDomainOnly` is enabled).
3. Portless IPv6 literal parsing fix in `isDisallowedHostname` (`internal/state/recovery.go`).
4. Mock-site HTML 404/500 test route in `testsite/server.py` and enabling `--strict-http-errors` in CI.

Out of scope for Phase 1: `O(1)` `URLManager.GetStats()` counters (`PERF-01`), async background checkpointing (`PERF-02`), `robots.txt` (`Phase 2`), and per-domain rate limiting/backoff execution (`Phase 3`).

</domain>

<decisions>
## Implementation Decisions

### HTTP Status Classification (FETCH-01)
- **D-01:** Only `2xx` (`200 <= StatusCode < 300`) is treated as fetch success. `429` and `5xx` (`500..599`) are classified as retryable errors (carrying retryability metadata on `FetchResult` for Phase 3), and other `4xx` / non-2xx codes are classified as permanent errors (`Error != nil`, never saved to disk or marked `completed`).

### SSRF Proxy & Redirect Hardening (FETCH-02)
- **D-02:** When `AllowLocal` is `false`, `http.Transport.Proxy` must be explicitly `nil` (ignoring `HTTP_PROXY`/`HTTPS_PROXY` environment variables so proxies cannot bypass `DialContext` IP checks).
- **D-03:** `CheckRedirect` must resolve target hostnames via `net.DefaultResolver.LookupIP` and block private/loopback/link-local/unspecified IPs before following a redirect (not just `host == "localhost"` and IP literals).
- **D-04:** When `SameDomainOnly` is enabled on the crawl, `CheckRedirect` must also reject cross-domain redirects (consistent with `parser.IsSameDomain` / seed domain scope). Note: `FetcherConfig` or `Fetcher.Fetch` will need to know the `SameDomainOnly` / seed host boundary cleanly without breaking existing `Fetcher` callers.

### IPv6 Recovery Fix (FETCH-03)
- **D-05:** In `internal/state/recovery.go` (`isDisallowedHostname`), parse IP literals (`net.ParseIP(strings.Trim(h, "[]"))`) before attempting `net.SplitHostPort`, so portless IPv6 literals (`::1`, `2001:db8::1`, `fe80::1`) are evaluated accurately instead of failing `SplitHostPort`.

### Mock-Site & CI Verification
- **D-06:** Add an HTML `404`/`500` test route to `testsite/server.py` and enable `--strict-http-errors` in `scripts/ci.ps1` and `.github/workflows/ci.yml` so CI verifies `FETCH-01` end-to-end on the mock site.

### Agent's Discretion
- Exact struct fields on `FetchResult` for retryability (`Retryable bool`, `RetryAfter time.Duration`, or typed error) and how `SameDomainOnly` + initial host are passed to `Fetcher` while preserving backward-compatible `NewFetcher(cfg)` tests.

</decisions>

<canonical_refs>
## Canonical References

- `.planning/REQUIREMENTS.md` — `FETCH-01`, `FETCH-02`, `FETCH-03`
- `.planning/ROADMAP.md` — Phase 1 goal and success criteria
- `internal/fetcher/fetcher.go` — `NewFetcher`, `Transport`, `CheckRedirect`, `Fetch`
- `internal/state/recovery.go` — `isDisallowedHostname`
- `internal/controller/worker.go` — `processJob` (consumes `FetchResult`)
- `testsite/server.py` & `scripts/run_e2e_mock.py` — Mock-site E2E verification

</canonical_refs>

<deferred>
## Deferred Ideas

- `O(1)` `URLManager.GetStats()` counters (`PERF-01`) — deferred to `v2`
- Async background checkpointing (`PERF-02`) — deferred to `v2`
- Actual retry scheduling & `Retry-After` backoff execution — Phase 3 (`SCHED-03`)

</deferred>

---
*Phase: 01-fetcher-correctness-ssrf-hardening*
*Context gathered: 2026-12-12*
