---
last_mapped_commit: c1381ec7216606e1d7e4d5882910512de6795ca4
last_mapped_at: 2026-12-12
---
# Technology Stack

**Analysis Date:** 2026-12-12

## Languages

**Primary:**
- Go `1.27.3` (`go.mod` specifies `go 1.27.3`; tested on `go1.27.3 windows/amd64`) - Core crawler engine, worker pool, URL manager, atomic checkpointing, HTTP server, and CLI (`cmd/crawlsync/main.go`, `internal/**`)

**Secondary:**
- JavaScript (ES2020+ / Vanilla JS, no build step) - Interactive web monitoring dashboard (`web/js/api.js`, `web/js/app.js`, `web/js/components.js`, `web/js/dashboard.js`)
- HTML5 / CSS3 - Dashboard UI markup and dark-themed styling (`web/index.html`, `web/css/styles.css`, `web/assets/logo.svg`)
- Python `3.14.5` - Local multithreaded test HTTP server and automated benchmark harness (`testsite/server.py`, `test_server.py`, `benchmarks/run_benchmarks.py`)

## Runtime

**Environment:**
- Go runtime (`go1.27.3 windows/amd64`) - Single native binary (`crawlsync.exe` / `crawlsync`) embedding static web assets via `embed.FS` (`web/fs.go`)
- Browser runtime (modern ES6+ browser) - Executes the dashboard UI served by the Go HTTP server
- Python 3 runtime (`3.14.5`) - Executes local test HTTP server and benchmark scripts

**Package Manager:**
- Go Modules (`go.mod`)
- Lockfile: `go.sum` (present)
- Frontend/Python: No `package.json` or `requirements.txt`; frontend uses CDN scripts and Python scripts use standard library + system-installed packages (`numpy`, `matplotlib` in `benchmarks/run_benchmarks.py`)

## Frameworks

**Core:**
- Go Standard Library (`net/http`, `sync`, `sync/atomic`, `context`, `os`, `encoding/json`, `embed`, `flag`) - HTTP client/server, Go 1.22+ method-aware `http.ServeMux` routing, concurrency primitives, and embedded asset serving (`cmd/crawlsync/main.go`, `internal/server/handlers.go`, `web/fs.go`)
- Vanilla JS / Web Platform APIs (`fetch`, `AbortController`, `localStorage`) - Zero-framework frontend dashboard (`web/js/api.js`, `web/js/dashboard.js`)

**Testing:**
- Go `testing` & `net/http/httptest` (stdlib) - Unit, concurrency, recovery, and HTTP handler integration tests (`internal/**/*_test.go`)

**Build/Dev:**
- `go build` / `go test` - Native compilation (`go build -o crawlsync.exe ./cmd/crawlsync` in `benchmarks/run_benchmarks.py`) and test execution
- Python `http.server.ThreadingHTTPServer` - Local test site server with configurable artificial latency (`testsite/server.py`, `test_server.py`)

## Key Dependencies

**Critical:**
- `golang.org/x/net` `v0.62.0` (`golang.org/x/net/html`) - Streaming HTML tokenizer used for memory-efficient `<a href="...">` link extraction (`internal/parser/links.go`)

**Frontend (CDN):**
- `Chart.js` `4.4.1` (`https://cdn.jsdelivr.net/npm/chart.js@4.4.1/dist/chart.umd.min.js`) - Real-time throughput and progress charts in the dashboard (`web/index.html`)
- Google Fonts (`Inter` and `JetBrains Mono`) - Dashboard typography (`web/index.html`)

**Benchmarking (Python):**
- `numpy` - Statistical aggregation in `benchmarks/run_benchmarks.py`
- `matplotlib` (`Agg` backend) - Generates PNG performance figures in `benchmarks/results/figures/` (`benchmarks/run_benchmarks.py`)

## Configuration

**Environment:**
- No `.env` files detected in the repository.
- CLI flags (`cmd/crawlsync/main.go`) control runtime configuration: `-url`, `-workers` (1-20), `-max-pages`, `-max-depth`, `-timeout`, `-checkpoint-interval`, `-allow-local`, `-resume`, `-retry-failed`, `-dir`, `-checkpoint-dir`, `-serve`, `-host`, `-port`.
- HTTP proxy settings are respected via `http.ProxyFromEnvironment` in `internal/fetcher/fetcher.go`.
- Dashboard API base URL is persisted in browser `localStorage` under `crawlsync_api_base` (`web/js/api.js`).

**Build:**
- `go.mod` and `go.sum` at repository root (`crawlsync` module).
- `web/fs.go` uses `//go:embed assets css js index.html` to bundle frontend assets into the Go binary; in development, `internal/server/handlers.go` prefers on-disk `web/index.html` if running from the repo root.

## Platform Requirements

**Development:**
- Go `1.22+` (module targets `1.27.3`) for `http.ServeMux` method-aware routing (`POST /api/...`, `GET /api/...`)
- Python 3 (optional, for `test_server.py` / `testsite/server.py` and `benchmarks/run_benchmarks.py` with `numpy` and `matplotlib`)

**Production:**
- Single compiled Go binary (`crawlsync` / `crawlsync.exe`) with read/write filesystem access to `data/pages/` and `data/checkpoints/` (or configured `-dir` / `-checkpoint-dir`)
- Outbound TCP/HTTP(S) network access for target crawling; inbound TCP access on configured `-host:-port` (default `127.0.0.1:8080`) when running with `-serve`

---

*Stack analysis: 2026-12-12*
