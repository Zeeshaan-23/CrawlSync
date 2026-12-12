# Phase 1: Fetcher Correctness & SSRF Hardening - Research

**Researched:** 2026-12-12
**Domain:** Go HTTP Client (`net/http`), SSRF Defense, IPv6 Literal Parsing, Mock-Site E2E Verification
**Confidence:** HIGH

<user_constraints>
## User Constraints (from CONTEXT.md)

### Locked Decisions
- **D-01:** Only `2xx` (`200 <= StatusCode < 300`) is treated as fetch success. `429` and `5xx` (`500..599`) are classified as retryable errors (carrying retryability metadata on `FetchResult` for Phase 3), and other `4xx` / non-2xx codes are classified as permanent errors (`Error != nil`, never saved to disk or marked `completed`).
- **D-02:** When `AllowLocal` is `false`, `http.Transport.Proxy` must be explicitly `nil` (ignoring `HTTP_PROXY`/`HTTPS_PROXY` environment variables so proxies cannot bypass `DialContext` IP checks).
- **D-03:** `CheckRedirect` must resolve target hostnames via `net.DefaultResolver.LookupIP` and block private/loopback/link-local/unspecified IPs before following a redirect (not just `host == "localhost"` and IP literals).
- **D-04:** When `SameDomainOnly` is enabled on the crawl, `CheckRedirect` must also reject cross-domain redirects (consistent with `parser.IsSameDomain` / seed domain scope). Note: `FetcherConfig` or `Fetcher.Fetch` will need to know the `SameDomainOnly` / seed host boundary cleanly without breaking existing `Fetcher` callers.
- **D-05:** In `internal/state/recovery.go` (`isDisallowedHostname`), parse IP literals (`net.ParseIP(strings.Trim(h, "[]"))`) before attempting `net.SplitHostPort`, so portless IPv6 literals (`::1`, `2001:db8::1`, `fe80::1`) are evaluated accurately instead of failing `SplitHostPort`.
- **D-06:** Add an HTML `404`/`500` test route to `testsite/server.py` and enable `--strict-http-errors` in `scripts/ci.ps1` and `.github/workflows/ci.yml` so CI verifies `FETCH-01` end-to-end on the mock site.

### the agent's Discretion
- Exact struct fields on `FetchResult` for retryability (`Retryable bool`, `RetryAfter time.Duration`, or typed error) and how `SameDomainOnly` + initial host are passed to `Fetcher` while preserving backward-compatible `NewFetcher(cfg)` tests.

### Deferred Ideas (OUT OF SCOPE)
- `O(1)` `URLManager.GetStats()` counters (`PERF-01`) — deferred to `v2`
- Async background checkpointing (`PERF-02`) — deferred to `v2`
- Actual retry scheduling & `Retry-After` backoff execution — Phase 3 (`SCHED-03`)
</user_constraints>

<phase_requirements>
## Phase Requirements

| ID | Description | Research Support |
|----|-------------|------------------|
| FETCH-01 | `Fetcher.Fetch` classifies HTTP status codes (`2xx` success vs permanent `4xx` vs retryable `429`/`5xx`), never saving or marking `4xx`/`5xx` HTML error pages as `completed` | `Fetcher.Fetch` (`internal/fetcher/fetcher.go:199-229`) currently ignores `resp.StatusCode`; `WorkerPool.processJob` (`internal/controller/worker.go:173-189`) already gates `savePageToDisk` on `fetchRes.Error == nil` and `Controller.handleCrawlResult` (`internal/controller/controller.go:532-546`) calls `MarkFailed` when `res.Error != nil`. |
| FETCH-02 | `Fetcher` disables `http.ProxyFromEnvironment` (`Proxy: nil`) when `AllowLocal` is false and resolves/validates redirect target hostnames in `CheckRedirect` before following redirects | `fetcher.New` (`internal/fetcher/fetcher.go:74-129`) currently sets `Proxy: http.ProxyFromEnvironment` unconditionally and only checks `host == "localhost"` + IP literals in `CheckRedirect`. `parser.IsSameDomain` (`internal/parser/links.go:101-105`) can be imported by `internal/fetcher` with zero import cycle. |
| FETCH-03 | Recovery SSRF check (`isDisallowedHostname` in `internal/state/recovery.go`) correctly parses portless IPv6 literals via `net.ParseIP` before calling `net.SplitHostPort` | `isDisallowedHostname` (`internal/state/recovery.go:237-266`) calls `net.SplitHostPort` whenever `strings.Contains(h, ":")`, causing `url.URL.Hostname()` IPv6 values like `"::1"` or `"2001:db8::1"` to fail `SplitHostPort` and return `true`. |
</phase_requirements>

## Summary

Phase 1 hardens the HTTP fetcher and checkpoint recovery SSRF boundary without altering scheduler architecture or introducing external dependencies. All changes are localized to `internal/fetcher/fetcher.go`, `internal/controller/controller.go`, `internal/state/recovery.go`, `testsite/server.py`, `scripts/run_e2e_mock.py`, `scripts/ci.ps1`, `.github/workflows/ci.yml`, and their corresponding unit tests.

Three key codebase findings shape the plan:
1. **`WorkerPool.processJob` already enforces Rule 1 (`Completed` only after disk write) on `fetchRes.Error != nil`:** When `Fetcher.Fetch` returns `Error != nil` for non-`2xx` status codes (before reading/saving the body), `worker.go:173-176` immediately returns `CrawlResult` with `Error` and `StatusCode` set, skipping `savePageToDisk`, and `controller.go:537` transitions the URL to `failed` via `urlManager.MarkFailed(res.URL, res.StatusCode, res.Error)`.
2. **`internal/parser` has no internal dependencies:** `internal/parser/links.go` only imports Go stdlib and `golang.org/x/net/html`, so `internal/fetcher` can import `crawlsync/internal/parser` directly to reuse `parser.IsSameDomain` in `CheckRedirect` without creating an import cycle.
3. **`testsite/server.py` and `scripts/run_e2e_mock.py` have strict count assertions:** `check_mock_site_health` asserts `len(html_files) == 37` on `testsite/*.html`, and `check_full_cli_crawl` asserts `len(urls) == 42` with `completed == 38, failed == 4` under `--strict-http-errors`. Changing `server.py`'s 404 handler from `text/plain` to `text/html` turns the 4 existing broken links into HTML 404 tests without changing file or URL counts, while adding a dynamic `/status-500` route in `server.py` (unlinked from the 37 static pages, tested explicitly in `run_e2e_mock.py`) verifies HTML `500` handling without breaking existing assertions.

**Primary recommendation:** Implement `FETCH-01`, `FETCH-02`, and `FETCH-03` in `internal/fetcher`, `internal/controller`, and `internal/state`, then switch `testsite/server.py` 404s to `text/html`, add `/status-500` in `server.py` + `run_e2e_mock.py`, and enable `--strict-http-errors` in CI.

## Architectural Responsibility Map

| Capability | Primary Tier | Secondary Tier | Rationale |
|------------|-------------|----------------|-----------|
| HTTP status classification (`2xx` vs `429`/`5xx` vs `4xx`) | `Fetcher` (`internal/fetcher`) | `WorkerPool` (`internal/controller/worker.go`) | `Fetcher.Fetch` owns HTTP protocol interpretation and sets `Error` + `Retryable`; `WorkerPool` refuses to persist body when `Error != nil`. |
| SSRF proxy & redirect hardening | `Fetcher` (`internal/fetcher`) | `Controller` (`internal/controller`) | `Controller` passes `AllowLocal`, `SameDomainOnly`, and `SeedHost` into `fetcher.Config`; `Fetcher` enforces `Proxy: nil`, DNS-resolved IP checks, and same-domain checks in `Transport`/`CheckRedirect`. |
| Checkpoint recovery IPv6 SSRF check | `State Recovery` (`internal/state/recovery.go`) | — | `ValidateForRecovery` validates untrusted checkpoint JSON before `Controller` or `URLManager` restores state. |
| HTML 404/500 mock verification | `Test Infrastructure` (`testsite/server.py`, `scripts/run_e2e_mock.py`) | CI (`scripts/ci.ps1`, `.github/workflows/ci.yml`) | Mock server serves realistic `text/html` 404/500 responses; E2E script and CI assert `--strict-http-errors`. |

## Standard Stack

### Core
| Library | Version | Purpose | Why Standard |
|---------|---------|---------|--------------|
| Go | `1.27.3` (`go.mod:3`, verified via `go version`) | Primary implementation language & stdlib (`net`, `net/http`, `net/url`, `io`, `strings`, `time`) | Existing project runtime; `net/http.Transport`, `net.DefaultResolver.LookupIP`, `net.ParseIP`, `net.SplitHostPort` provide all primitives needed. |
| `golang.org/x/net` | `v0.62.0` (`go.mod:5`) | HTML tokenization in `internal/parser` | Already in `go.mod`; no new Go dependencies required for Phase 1. |
| Python | `3.14.5` (verified via `python --version`) | Mock HTTP server (`testsite/server.py`) & E2E runner (`scripts/run_e2e_mock.py`) | Existing E2E test harness. |

### Supporting
No new external packages are introduced in Phase 1.

### Alternatives Considered
| Instead of | Could Use | Tradeoff |
|------------|-----------|----------|
| `FetchResult.Retryable bool` + `RetryAfter time.Duration` | Typed error only (`*HTTPStatusError`) | Struct fields on `FetchResult` are immediately inspectable by `WorkerPool`/`Controller` without `errors.As` unwrapping and remain backward-compatible with all existing `FetchResult` callers; we can also format a clear `Error` message (`http status 404: ...`). |

## Package Legitimacy Audit

No external packages are installed in Phase 1 (`go.mod` remains unchanged at `golang.org/x/net v0.62.0`).

## Exact Call Site & Configuration Map

### 1. `fetcher.New` Call Sites
- `internal/controller/controller.go:144-148`:
  ```go
  f := fetcher.New(fetcher.Config{
  	Timeout:     cfg.RequestTimeout,
  	AllowLocal:  cfg.AllowLocal,
  	MaxBodySize: 5 * 1024 * 1024,
  })
  ```
- `internal/fetcher/fetcher_test.go:21, 47, 71, 95`: 4 unit tests calling `New(Config{...})`.

### 2. `Fetcher.Fetch` Call Sites
- `internal/controller/worker.go:168`:
  ```go
  fetchRes := wp.fetcher.Fetch(ctx, job.URL)
  ```
- `internal/fetcher/fetcher_test.go:26, 52, 77, 100`: 4 unit tests calling `f.Fetch(context.Background(), ts.URL)`.

### 3. `NewWorkerPool` Call Sites
- `internal/controller/controller.go:150`:
  ```go
  wp := NewWorkerPool(cfg.WorkerCount, f, cfg.StorageDir, cfg.SameDomainOnly)
  ```

### 4. `SameDomainOnly` Configuration Chain
- `cmd/crawlsync/main.go:156` (fresh CLI crawl): `SameDomainOnly: true`
- `cmd/crawlsync/main.go:114` (resumed CLI crawl): `SameDomainOnly: cp.Config.SameDomainOnly`
- `internal/server/service.go:58, 199-202, 265-267, 298`: `StartCrawlRequest.SameDomain *bool` defaults to `true` when `nil`; on resume uses `cp.Config.SameDomainOnly` when `req.SameDomain == nil`; passed into `controller.Config.SameDomainOnly`.
- `internal/controller/controller.go:63, 82, 150, 569`: `Config.SameDomainOnly` (default `true` in `DefaultConfig`), passed to `NewWorkerPool`, persisted in `state.CheckpointConfig.SameDomainOnly`.
- `internal/controller/worker.go:65, 84, 194`: `WorkerPool.sameDomain` passed to `parser.ExtractLinks(..., parser.ParseOptions{SameDomainOnly: wp.sameDomain})`.
- `internal/parser/links.go:101-105`:
  ```go
  func IsSameDomain(baseHost, targetHost string) bool {
  	baseHost = strings.ToLower(strings.TrimPrefix(baseHost, "www."))
  	targetHost = strings.ToLower(strings.TrimPrefix(targetHost, "www."))
  	return baseHost == targetHost
  }
  ```

### 5. `isDisallowedHostname` Call Sites
- Definition: `internal/state/recovery.go:237-266`
- Callers:
  - `internal/state/recovery.go:122`: `if !opts.AllowLocal && isDisallowedHostname(startURL.Hostname())`
  - `internal/state/recovery.go:188`: `if !opts.AllowLocal && isDisallowedHostname(itemParsed.Hostname())`

## Architecture Patterns

### System Architecture Diagram

```
Controller (NewController)
  ├── builds fetcher.Config { Timeout, AllowLocal, SameDomainOnly, SeedHost }
  └── spawns WorkerPool (processJob)
        │
        ▼
Fetcher.Fetch(ctx, rawURL)
  ├── 1. url.Parse + scheme check (http/https)
  ├── 2. http.Client.Do(req)
  │     ├── CheckRedirect(req, via)
  │     │     ├── len(via) >= 10 -> block
  │     │     ├── scheme != http/https -> block
  │     │     ├── SameDomainOnly -> !parser.IsSameDomain(seedOrVia0Host, reqHost) -> block
  │     │     └── !AllowLocal -> localhost/.local + ParseIP + LookupIP -> isDisallowedIP -> block
  │     └── Transport
  │           ├── Proxy: nil when !AllowLocal (http.ProxyFromEnvironment when AllowLocal)
  │           └── DialContext: !AllowLocal -> LookupIP -> isDisallowedIP -> dial first safe IP
  ├── 3. Status Code Classification (BEFORE Content-Type / body read)
  │     ├── 200..299 -> continue to Content-Type & LimitReader body read
  │     ├── 429 or 500..599 -> return FetchResult{StatusCode, Retryable: true, Error: ...}
  │     └── other non-2xx -> return FetchResult{StatusCode, Retryable: false, Error: ...}
  └── 4. Content-Type HTML check + LimitReader(MaxBodySize+1)
        │
        ▼
WorkerPool.processJob
  ├── fetchRes.Error != nil -> return CrawlResult{Error} (NO savePageToDisk)
  └── fetchRes.Error == nil -> savePageToDisk -> parser.ExtractLinks -> return CrawlResult
        │
        ▼
Controller.handleCrawlResult
  ├── res.Error != nil (non-interrupted) -> urlManager.MarkFailed(URL, StatusCode, Error)
  └── res.Error == nil -> urlManager.MarkCompletedWithMetadata(...) + scheduleDiscoveredLinks
```

### Pattern 1: HTTP Status Classification in `Fetcher.Fetch` (`FETCH-01`)
**What:** Check `resp.StatusCode` immediately after `f.client.Do(req)` and before `isHTMLContentType(contentType)` or reading `resp.Body`.
**Why:** Non-2xx responses (whether `text/html` error pages or `text/plain` bodies) must never be read as crawlable content, saved to disk, or marked `completed`. Checking status before `isHTMLContentType` also ensures a `404` or `500` with `text/plain` reports the HTTP status error rather than `"rejected non-HTML Content-Type"`, while still populating `res.StatusCode`.
**Fields on `FetchResult`:**
```go
type FetchResult struct {
	URL        string
	StatusCode int
	Body       []byte
	Size       int64
	Duration   time.Duration
	Error      error
	Retryable  bool
	RetryAfter time.Duration
}
```
- `200 <= resp.StatusCode && resp.StatusCode < 300`: proceed to HTML Content-Type check and bounded body read.
- `resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode >= 500 && resp.StatusCode <= 599)`: set `res.Retryable = true`, `res.Error = fmt.Errorf("retryable HTTP status %d", resp.StatusCode)`, return `res`.
- Any other non-2xx status (`1xx`, unfollowed `3xx`, `4xx` other than `429`): set `res.Retryable = false`, `res.Error = fmt.Errorf("HTTP status %d", resp.StatusCode)`, return `res`.

### Pattern 2: SSRF-Safe `Transport` & `CheckRedirect` (`FETCH-02`)
**What:**
1. Set `Transport.Proxy = nil` when `!cfg.AllowLocal`, and `Transport.Proxy = http.ProxyFromEnvironment` when `cfg.AllowLocal`.
2. Add `SameDomainOnly bool` and `SeedHost string` to `fetcher.Config` (populated by `Controller.NewController` from `cfg.SameDomainOnly` and `parsedSeed.Hostname()`).
3. In `CheckRedirect(req *http.Request, via []*http.Request) error`:
   - Enforce `len(via) >= 10`.
   - Enforce `scheme == "http" || scheme == "https"`.
   - If `cfg.SameDomainOnly`: determine `baseHost := cfg.SeedHost`; if `baseHost == ""` and `len(via) > 0`, use `via[0].URL.Hostname()`. Reject if `!parser.IsSameDomain(baseHost, req.URL.Hostname())`.
   - If `!cfg.AllowLocal`:
     - Block `host == ""`, `host == "localhost"`, `strings.HasSuffix(host, ".local")`.
     - If `ip := net.ParseIP(host); ip != nil`, block if `isDisallowedIP(ip)`.
     - Otherwise resolve via `ips, err := net.DefaultResolver.LookupIP(req.Context(), "ip", host)`. If `err != nil`, return an error (fail closed on DNS failure during redirect). Check every `ip` in `ips` with `isDisallowedIP(ip)` and block if any is disallowed.

### Pattern 3: Portless IPv6 Literal Parsing in `isDisallowedHostname` (`FETCH-03`)
**What:** In `internal/state/recovery.go:237-266`, `url.URL.Hostname()` already strips brackets from `[::1]` to `::1` and strips ports from `[::1]:8080` to `::1`. However, `isDisallowedHostname` may also be called directly in unit tests with `[::1]`, `::1`, `[::1]:8080`, or `127.0.0.1:8080`.
**Order of operations:**
```go
func isDisallowedHostname(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || strings.HasSuffix(h, ".local") {
		return true
	}

	// Check IP literal first (handles portless IPv4, portless IPv6 like "::1",
	// and bracketed portless IPv6 like "[::1]" without failing net.SplitHostPort).
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return isDisallowedIP(ip)
	}

	if strings.Contains(h, ":") {
		var err error
		h, _, err = net.SplitHostPort(h)
		if err != nil {
			return true
		}
		if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
			return isDisallowedIP(ip)
		}
	}

	// Resolve hostname to inspect underlying IPs
	ips, err := net.LookupIP(h)
	if err != nil {
		return false
	}
	for _, resolvedIP := range ips {
		if isDisallowedIP(resolvedIP) {
			return true
		}
	}
	return false
}
```
Let's trace all cases:
- `"::1"` -> `net.ParseIP("::1")` non-nil -> `isDisallowedIP` -> `true` (blocked).
- `"2001:db8::1"` (public/documentation IPv6) -> `net.ParseIP("2001:db8::1")` non-nil -> `isDisallowedIP` -> `false` (allowed!). Previously failed `SplitHostPort` and returned `true`!
- `"fe80::1"` -> `net.ParseIP("fe80::1")` non-nil -> `isDisallowedIP` -> `true` (link-local, blocked).
- `"[::1]"` -> `strings.Trim("[::1]", "[]")` = `"::1"` -> `net.ParseIP` non-nil -> `true`.
- `"[::1]:8080"` -> `strings.Trim("[::1]:8080", "[]")` = `"::1]:8080"` -> `ParseIP` nil -> `SplitHostPort` yields `"::1"`, `"8080"` -> `ParseIP("::1")` -> `true`.
- `"127.0.0.1:8080"` -> `ParseIP` nil -> `SplitHostPort` yields `"127.0.0.1"` -> `ParseIP` -> `true`.

### Pattern 4: Mock-Site HTML 404/500 & Strict CI (`D-06`)
**What:**
1. In `testsite/server.py`:
   - Update the `body is None` 404 branch (`server.py:204-215`) to return `Content-Type: text/html; charset=utf-8` with a valid HTML 404 body instead of `text/plain`. This makes all 4 existing broken links (`nonexistent-page.html`, `missing-document.html`, `dead-reference-link.html`, `legacy-archive-404.html`) serve HTML 404 pages without changing the 37 `.html` file count or the 42 discovered URL count.
   - Add a dynamic `/status-500` route in `_handle_request` (before `_resolve_page`) that returns `500 Internal Server Error` with `Content-Type: text/html; charset=utf-8` and an HTML body. Because it is not a file in `testsite/*.html` and not linked from `index.html`/other pages, it does not affect `check_mock_site_health`'s 37-file check or `check_full_cli_crawl`'s 42-URL check.
2. In `scripts/run_e2e_mock.py`:
   - In `check_mock_site_health`, also verify `/status-500` returns HTTP 500 with `text/html`.
   - When `--strict-http-errors` is enabled, add an E2E check that crawls `http://127.0.0.1:{port}/status-500` with `-max-pages 1`, asserting `status == "failed"`, `status_code == 500`, and zero `.html` files saved in that run's `pages_dir`.
3. In `scripts/ci.ps1` and `.github/workflows/ci.yml`:
   - Run `python scripts/run_e2e_mock.py --strict-http-errors` (and `python3 scripts/run_e2e_mock.py --strict-http-errors` in `ci.yml`).

### Anti-Patterns to Avoid
- **Reading body before checking `StatusCode`:** Wastes memory/bandwidth and risks parsing error HTML if `StatusCode` check is ever bypassed.
- **Checking `IsSameDomain` only on `via[len(via)-1]`:** Always compare against `SeedHost` (or `via[0]`) so multi-hop redirects cannot drift across domains.
- **Adding a `.html` file to `testsite/` for 404/500:** Breaks `assert len(html_files) == 37` in `scripts/run_e2e_mock.py:96`.

## Don't Hand-Roll

| Problem | Don't Build | Use Instead | Why |
|---------|-------------|-------------|-----|
| Domain equivalence (`www.` stripping, case folding) | Custom string split in `fetcher` | `parser.IsSameDomain` (`internal/parser/links.go:101-105`) | Keeps redirect domain policy identical to link extraction and recovery validation. |
| IPv6 / IPv4 CIDR classification | Manual bitmasking for `127.0.0.0/8`, `fe80::/10`, `fc00::/7` | `net.ParseIP` + `isDisallowedIP` (`IsLoopback`, `IsPrivate`, `IsLinkLocalUnicast`, `IsLinkLocalMulticast`, `IsUnspecified`) | Already handles IPv4-mapped IPv6 and all RFC ranges in stdlib. |
| Proxy suppression | Unsetting `os.Setenv("HTTP_PROXY", "")` | `Transport.Proxy = nil` | Process-global env mutation is racy across goroutines and affects other tests/components; `Proxy: nil` on `http.Transport` is per-client and race-free. |

## Common Pitfalls

### Pitfall 1: Redirect to `http.Client` with `HTTP_PROXY` set in environment
**What goes wrong:** When `HTTP_PROXY=http://127.0.0.1:8888` is set, `http.Transport` with `Proxy: http.ProxyFromEnvironment` connects to the proxy instead of calling `DialContext` with the target host, bypassing `DialContext`'s `isDisallowedIP` check.
**How to avoid:** Set `Transport.Proxy = nil` whenever `!cfg.AllowLocal` (`D-02`). Test this explicitly in `fetcher_test.go` with `t.Setenv("HTTP_PROXY", proxyServer.URL)`.

### Pitfall 2: `CheckRedirect` returning `nil` on DNS failure
**What goes wrong:** If `net.DefaultResolver.LookupIP` fails in `CheckRedirect` and the error is swallowed, a redirect to an unresolvable or split-DNS internal host proceeds to `DialContext` (or leaks redirect metadata).
**How to avoid:** Return the DNS resolution error from `CheckRedirect` when `!cfg.AllowLocal` so redirects fail closed before sending a request to the redirect target.

### Pitfall 3: Breaking `check_full_cli_crawl` 42-URL / 38-completed / 4-failed invariant
**What goes wrong:** Adding a new broken link into `testsite/index.html` changes `len(urls)` from `42` to `43` and `len(failed)` from `4` to `5`, breaking `scripts/run_e2e_mock.py:140-149`.
**How to avoid:** Serve HTML `404` on existing missing routes in `testsite/server.py` and add `/status-500` as an unlinked dynamic route tested directly by `run_e2e_mock.py`.

## Environment Availability

| Dependency | Required By | Available | Version | Fallback |
|------------|------------|-----------|---------|----------|
| Go (`go`) | Unit/race tests & build | ✓ | `1.27.3` (`windows/amd64`) | — |
| Python (`python`) | `testsite/server.py`, `scripts/run_e2e_mock.py` | ✓ | `3.14.5` | — |

## Validation Architecture

### Test Framework
| Property | Value |
|----------|-------|
| Framework | Go `testing` (stdlib) + Python E2E (`scripts/run_e2e_mock.py`) |
| Config file | `go.mod` / `scripts/ci.ps1` |
| Quick run command | `go test -count=1 -race ./internal/fetcher ./internal/state ./internal/controller` |
| Full suite command | `go test -count=1 -race ./... ; python scripts/run_e2e_mock.py --strict-http-errors` |

### Phase Requirements → Test Map
| Req ID | Behavior | Test Type | Automated Command | File Exists? |
|--------|----------|-----------|-------------------|-------------|
| FETCH-01 | `2xx` succeeds; `4xx` (non-429) permanent error; `429`/`5xx` retryable error; HTML 404/500 never saved to disk or marked completed | unit + E2E | `go test -count=1 -race ./internal/fetcher -run TestFetcher_Status` | ❌ Wave 0 (add to `internal/fetcher/fetcher_test.go`) |
| FETCH-01 | End-to-end 404/500 HTML pages marked `failed`, never saved | E2E | `python scripts/run_e2e_mock.py --strict-http-errors` | ✅ (extend `scripts/run_e2e_mock.py`) |
| FETCH-02 | `Proxy: nil` ignores `HTTP_PROXY` when `!AllowLocal`; `CheckRedirect` blocks DNS-resolved private IP and cross-domain redirects | unit | `go test -count=1 -race ./internal/fetcher -run TestFetcher_(ProxyDisabled\|Redirect)` | ❌ Wave 0 (add to `internal/fetcher/fetcher_test.go`) |
| FETCH-03 | `isDisallowedHostname` blocks `::1`, `fe80::1`, `[::1]`, `[::1]:8080` and allows public portless IPv6 `2001:db8::1` | unit | `go test -count=1 -race ./internal/state -run TestIsDisallowedHostname` | ❌ Wave 0 (add to `internal/state/recovery_test.go`) |

### Sampling Rate
- **Per task commit:** `go test -count=1 -race ./internal/fetcher ./internal/state ./internal/controller`
- **Per wave merge:** `go vet ./...` and `go test -count=1 -race ./...`
- **Phase gate:** Full suite + `python scripts/run_e2e_mock.py --strict-http-errors` green before `/gsd-verify-work`

### Wave 0 Gaps
- [ ] `internal/fetcher/fetcher_test.go` — add tests for `FETCH-01` (200/404/429/500 HTML responses + `Retryable` field) and `FETCH-02` (`HTTP_PROXY` bypass blocked when `!AllowLocal`, redirect SSRF via DNS/IP, cross-domain redirect blocked when `SameDomainOnly: true`).
- [ ] `internal/state/recovery_test.go` — add tests for `FETCH-03` (`::1`, `fe80::1`, `2001:db8::1`, `[::1]`, `[::1]:8080`, `127.0.0.1:8080`).

## Security Domain

### Applicable ASVS Categories

| ASVS Category | Applies | Standard Control |
|---------------|---------|-----------------|
| V2 Authentication | no | — |
| V3 Session Management | no | — |
| V4 Access Control | no | — |
| V5 Input Validation | yes | `url.Parse` scheme validation (`http`/`https`), `net.ParseIP` before `net.SplitHostPort` |
| V6 Cryptography | no | — |
| V10 / SSRF Defense | yes | `Transport.Proxy = nil`, `DialContext` + `CheckRedirect` `LookupIP` + `isDisallowedIP`, `SameDomainOnly` redirect check |

### Known Threat Patterns for Go `net/http` Crawler

| Pattern | STRIDE | Standard Mitigation |
|---------|--------|---------------------|
| SSRF via `HTTP_PROXY` env var | Elevation of Privilege / Info Disclosure | Explicit `Proxy: nil` on `http.Transport` when `!AllowLocal` |
| SSRF via HTTP 301/302 redirect to internal DNS/IP | Information Disclosure | `CheckRedirect` resolves `req.URL.Hostname()` via `net.DefaultResolver.LookupIP` and blocks `isDisallowedIP` |
| Cross-domain scope escape via redirect | Tampering / Scope Bypass | `CheckRedirect` enforces `parser.IsSameDomain(seedHost, req.URL.Hostname())` when `SameDomainOnly` is true |
| Portless IPv6 literal misclassified in checkpoint recovery | Denial of Service / SSRF | `net.ParseIP(strings.Trim(h, "[]"))` before `net.SplitHostPort` |

## Sources

### Primary (HIGH confidence)
- `internal/fetcher/fetcher.go` — `Fetcher`, `Config`, `FetchResult`, `New`, `Fetch`, `isDisallowedIP`
- `internal/controller/worker.go` — `WorkerPool`, `NewWorkerPool`, `processJob`, `savePageToDisk`
- `internal/controller/controller.go` — `Config`, `NewController`, `handleCrawlResult`
- `internal/state/recovery.go` — `ValidateForRecovery`, `isDisallowedHostname`
- `internal/parser/links.go` — `IsSameDomain`
- `internal/server/service.go` & `cmd/crawlsync/main.go` — `SameDomainOnly` configuration flow
- `testsite/server.py` & `scripts/run_e2e_mock.py` — Mock-site routes and E2E assertions
- `scripts/ci.ps1` & `.github/workflows/ci.yml` — CI pipeline commands

## Metadata

**Confidence breakdown:**
- Standard stack: HIGH — verified in `go.mod` and local `go version` / `python --version`.
- Architecture: HIGH — all call sites and data flows read directly from source files.
- Pitfalls: HIGH — verified against `testsite/server.py` and `scripts/run_e2e_mock.py` assertions.

**Research date:** 2026-12-12
**Valid until:** 2027-01-11 (stable internal Go codebase)
