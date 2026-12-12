---
last_mapped_commit: c1381ec7216606e1d7e4d5882910512de6795ca4
last_mapped_at: 2026-12-12
---
# External Integrations

**Analysis Date:** 2026-12-12

## APIs & External Services

**Target Web Servers (Outbound HTTP):**
- Arbitrary HTTP/HTTPS target websites crawled by worker goroutines
  - SDK/Client: Go stdlib `net/http` with custom `http.Transport` (`internal/fetcher/fetcher.go`)
  - Safety/SSRF Guard: Custom `DialContext` resolves DNS and blocks private, loopback, and link-local IP ranges unless `-allow-local` is enabled (`internal/fetcher/fetcher.go`)
  - Body Limit & UA: 5 MB default max response body (`DefaultMaxBodySize`), `CrawlSync/1.0 (academic project)` User-Agent (`internal/fetcher/fetcher.go`)

**Frontend CDN Assets:**
- jsDelivr CDN - Serves `Chart.js` `4.4.1` (`https://cdn.jsdelivr.net/npm/chart.js@4.4.1/dist/chart.umd.min.js`) in `web/index.html`
- Google Fonts - Serves `Inter` and `JetBrains Mono` stylesheets (`https://fonts.googleapis.com`) in `web/index.html`

**Internal REST API (Exposed by CrawlSync `-serve`):**
- JSON-over-HTTP REST API consumed by the web dashboard (`web/js/api.js`) and external clients (`internal/server/handlers.go`):
  - `POST /api/crawl/start`, `POST /api/crawl/pause`, `POST /api/crawl/resume`, `POST /api/crawl/stop`, `POST /api/crawl/checkpoint`
  - `GET /api/crawl/status`, `GET /api/crawl/stats`, `GET /api/workers`, `GET /api/urls`, `GET /api/urls/{id}`

## Data Storage

**Databases:**
- None (no SQL/NoSQL database; all runtime state is held in memory and persisted as JSON checkpoints on disk)

**File Storage:**
- Local filesystem only:
  - Downloaded HTML pages: `data/pages/` (configurable via `-dir`, written by `internal/controller/`)
  - Atomic crash-safe checkpoints: `data/checkpoints/checkpoint.json` and backup `checkpoint.prev.json` (configurable via `-checkpoint-dir`, written via temp file + `fsync` + `os.Rename` in `internal/state/checkpoint.go`)

**Caching:**
- None (in-memory deduplication and URL state tracking in `internal/urlmanager/manager.go`)

## Authentication & Identity

**Auth Provider:**
- None (no built-in user authentication or API token enforcement)
  - Implementation: Server binds to `127.0.0.1:8080` by default; `cmd/crawlsync/main.go` logs a security warning if bound to a non-localhost interface without external access control/reverse proxy authentication
  - CORS: Restrictive origin whitelist configured via `ServerConfig.CORSOrigins` in `internal/server/middleware.go` (wildcard `*` disabled)

## Monitoring & Observability

**Error Tracking:**
- None (no external error tracking service such as Sentry)

**Logs:**
- Standard Go `log` package writing to stdout/stderr
- HTTP request logging middleware (`requestLoggingMiddleware`) and panic recovery (`panicRecoveryMiddleware`) in `internal/server/middleware.go`
- Dashboard polls `GET /api/crawl/status`, `GET /api/crawl/stats`, `GET /api/workers`, and `GET /api/urls` at ~1 Hz (`web/js/dashboard.js`)

## CI/CD & Deployment

**Hosting:**
- Local execution / self-hosted single binary (`go build -o crawlsync.exe ./cmd/crawlsync`)

**CI Pipeline:**
- None (no `.github/workflows`, `Dockerfile`, or `Makefile` present)

## Environment Configuration

**Required env vars:**
- None required; configuration is supplied via CLI flags (`cmd/crawlsync/main.go`) or `POST /api/crawl/start` JSON payload (`internal/server/models.go`).
- Standard `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` environment variables are honored via `http.ProxyFromEnvironment` (`internal/fetcher/fetcher.go`).

**Secrets location:**
- Not applicable (no API keys, credentials, or `.env` files exist in the repository)

## Webhooks & Callbacks

**Incoming:**
- None

**Outgoing:**
- None

---

*Integration audit: 2026-12-12*
