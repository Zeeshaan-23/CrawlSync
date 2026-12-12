---
last_mapped_commit: c1381ec7216606e1d7e4d5882910512de6795ca4
last_mapped_at: 2026-12-12
---
# Testing Patterns

**Analysis Date:** 2026-12-12

## Test Framework

**Runner:**
- Go standard library `testing` package (`go 1.27.3` in `go.mod`).
- Config: None (uses default Go test toolchain).

**Assertion Library:**
- Standard Go `testing.T` (`t.Fatalf`, `t.Errorf`, `t.Fatal`, `t.Logf`, `t.Helper()`). No third-party assertion libraries (no `testify`, etc.).

**Run Commands:**
```bash
go test ./...                    # Run all Go unit and integration tests
go test -v ./...                 # Verbose test output
go test -cover ./internal/...    # Run tests with statement coverage per package
go test -race ./internal/...     # Run tests with Go race detector
```

## Test File Organization

**Location:**
- Co-located with implementation files in every `internal/*` package.
- `cmd/crawlsync` and `web` have no `*_test.go` files.
- Frontend JS (`web/js/*.js`) has no automated unit test suite.

**Naming:**
- `<feature>_test.go` matching the subject under test:
  - `internal/controller/controller_test.go`, `internal/controller/pause_deterministic_test.go`, `internal/controller/recovery_test.go`
  - `internal/fetcher/fetcher_test.go`
  - `internal/parser/links_test.go`
  - `internal/server/handlers_test.go`, `internal/server/pause_http_test.go`, `internal/server/recovery_server_test.go`, `internal/server/server_test.go`, `internal/server/service_test.go`
  - `internal/state/checkpoint_test.go`, `internal/state/recovery_test.go`
  - `internal/urlmanager/manager_test.go`, `internal/urlmanager/normalize_test.go`, `internal/urlmanager/query_test.go`

**Structure:**
```
internal/
├── controller/
│   ├── controller.go
│   ├── controller_test.go
│   ├── pause_deterministic_test.go
│   └── recovery_test.go
├── fetcher/
│   ├── fetcher.go
│   └── fetcher_test.go
├── parser/
│   ├── links.go
│   └── links_test.go
├── server/
│   ├── handlers.go
│   ├── handlers_test.go
│   ├── pause_http_test.go
│   ├── recovery_server_test.go
│   ├── server.go
│   ├── server_test.go
│   ├── service.go
│   └── service_test.go
├── state/
│   ├── checkpoint.go
│   ├── checkpoint_test.go
│   ├── recovery.go
│   └── recovery_test.go
└── urlmanager/
    ├── manager.go
    ├── manager_test.go
    ├── normalize.go
    ├── normalize_test.go
    └── query_test.go
```

## Test Structure

**Suite Organization:**
Tests use standard `Test<Component>_<Behavior>` naming, table-driven slices with `t.Run`, or multi-step scenario functions:
```go
// Table-driven pattern from internal/urlmanager/normalize_test.go
func TestNormalizeURL(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
		wantErr  bool
	}{
		{
			name:     "Lowercase scheme and host",
			input:    "HTTP://EXAMPLE.COM/path",
			expected: "http://example.com/path",
			wantErr:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := NormalizeURL(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("NormalizeURL(%q) err = %v, wantErr = %v", tc.input, err, tc.wantErr)
			}
			if !tc.wantErr && actual != tc.expected {
				t.Errorf("NormalizeURL(%q) = %q, expected %q", tc.input, actual, tc.expected)
			}
		})
	}
}
```

**Patterns:**
- **Setup helpers:** Package-level helpers call `t.Helper()` and register cleanup via `t.Cleanup(...)` or `defer os.RemoveAll(tempDir)` (e.g., `setupTestHandler` in `internal/server/handlers_test.go`, `waitForState` in `internal/server/service_test.go`).
- **Temporary directories:** Tests use `os.MkdirTemp("", "crawlsync_*")` with `defer os.RemoveAll(tempDir)` or `t.Cleanup(...)` for isolated page storage and checkpoint directories.
- **Polling for async state:** Service/handler tests poll with short `time.Sleep(5 * time.Millisecond)` loops bounded by a `time.Now().Add(timeout)` deadline (`waitForState` in `internal/server/service_test.go`).

## Mocking

**Framework:** Standard library `net/http/httptest` (`httptest.NewServer`, `httptest.NewRequest`, `httptest.NewRecorder`) — no external mocking frameworks.

**Patterns:**
```go
// Local HTTP test server pattern from internal/fetcher/fetcher_test.go
ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprint(w, "<html><body>Hello CrawlSync</body></html>")
}))
defer ts.Close()

// Must set AllowLocal: true because httptest.Server binds to 127.0.0.1
f := New(Config{
	Timeout:    2 * time.Second,
	AllowLocal: true,
})
```

```go
// HTTP handler testing pattern from internal/server/handlers_test.go
req := httptest.NewRequest(http.MethodPost, "/api/crawl/start", strings.NewReader(startBody))
req.Header.Set("Content-Type", "application/json")
rec := httptest.NewRecorder()
handler.ServeHTTP(rec, req)
```

**What to Mock:**
- External web servers and link graphs via `httptest.NewServer` (`createTestHTTPSite` in `internal/server/service_test.go`, `internal/controller/controller_test.go`).
- HTTP requests/responses to API endpoints via `httptest.NewRequest` and `httptest.NewRecorder`.

**What NOT to Mock:**
- `urlmanager.Manager`, `state.CheckpointManager`, `fetcher.Fetcher`, `controller.Controller`, and filesystem persistence are exercised with real implementations against temporary directories (`os.MkdirTemp`).

## Fixtures and Factories

**Test Data:**
- Inline HTML strings and `switch r.URL.Path` mock sites inside test files (`internal/parser/links_test.go`, `internal/controller/controller_test.go`, `createTestHTTPSite` in `internal/server/service_test.go`).
- Static multi-page test site in `testsite/` served by `testsite/server.py` / `test_server.py` for manual E2E testing and automated benchmarks (`benchmarks/run_benchmarks.py`).

**Location:**
- Test fixtures and factory helpers are defined directly in `*_test.go` files within each package; there is no shared `testdata/` or `testutil/` package.

## Coverage

**Requirements:** None enforced in CI; statement coverage is measured via `go test -cover ./internal/...`.

**Observed Statement Coverage (`go test -cover ./internal/...`):**
- `crawlsync/internal/parser`: 86.7%
- `crawlsync/internal/server`: 86.4%
- `crawlsync/internal/controller`: 85.4%
- `crawlsync/internal/state`: 71.3%
- `crawlsync/internal/urlmanager`: 63.1%
- `crawlsync/internal/fetcher`: 61.5%
- `crawlsync/cmd/crawlsync`: no test files
- `crawlsync/web`: no test files

**View Coverage:**
```bash
go test -cover ./internal/...
```

## Test Types

**Unit Tests:**
- URL normalization, deduplication, state transitions, snapshot deep-copy independence, and query filtering (`internal/urlmanager/*_test.go`).
- HTML link extraction and domain matching (`internal/parser/links_test.go`).
- HTTP fetcher content-type filtering, body size caps, and SSRF IP blocking (`internal/fetcher/fetcher_test.go`).
- Checkpoint serialization, backup rotation, and recovery validation (`internal/state/*_test.go`).

**Integration Tests:**
- Full multi-worker graph crawl, cycle detection, and deterministic pause/resume/stop lifecycle using `httptest.NewServer` and channel barriers (`internal/controller/controller_test.go`, `internal/controller/pause_deterministic_test.go`, `internal/controller/recovery_test.go`).
- Full HTTP API lifecycle, middleware, CORS, error mapping, and recovery endpoints (`internal/server/*_test.go`).

**E2E Tests:**
- No automated browser/E2E framework (Playwright/Cypress) is used; manual E2E and performance benchmarking are supported via `test_server.py` / `testsite/` and `benchmarks/run_benchmarks.py`.

## Common Patterns

**Concurrency & Synchronization Testing:**
Tests use `sync.WaitGroup`, `sync/atomic`, and barrier channels (`startBarrier := make(chan struct{})`, `workersReached`, `releaseInFlight`) to force deterministic contention and verify race-free execution without flaky sleeps (`internal/urlmanager/manager_test.go`, `internal/controller/pause_deterministic_test.go`):
```go
// Start-barrier concurrency pattern from internal/urlmanager/manager_test.go
startBarrier := make(chan struct{})
for i := 0; i < numGoroutines; i++ {
	go func(idx int) {
		defer wg.Done()
		<-startBarrier
		scheduled, _, err := mgr.TrySchedule(rawURL, 1)
		// ...
	}(i)
}
close(startBarrier)
wg.Wait()
```

**Error Testing:**
Tests assert both non-nil errors and specific error values (`errors.Is` / equality with sentinel errors like `ErrNoActiveCrawl`) or substrings (`strings.Contains(res.Error.Error(), "...")`), and HTTP handlers assert both status codes and JSON `APIErrorResponse` codes.

---

*Testing analysis: 2026-12-12*
