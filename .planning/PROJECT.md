# CrawlSync

## What This Is

CrawlSync is a concurrency-safe web crawler written in Go with a single-owner CSP controller, fixed worker pool, atomic URL deduplication, crash-safe checkpoint/recovery, and an embedded real-time web dashboard. It is transitioning from a completed Operating Systems single-node prototype to a production-ready polite single-node crawler, followed by a distributed crawling architecture.

## Core Value

Correct, race-free, crash-recoverable URL scheduling and crawling—first as a polite, resilient single-node crawler, and then as a scalable distributed system.

## Requirements

### Validated

- ✓ **CORE-01**: Fixed-size worker goroutine pool (`1–20` workers) with unbuffered job dispatch and buffered result collection — existing (`internal/controller/controller.go`, `worker.go`)
- ✓ **CORE-02**: Non-blocking Pause/Resume via dynamic `nil`-channel select gating and graceful shutdown with result draining — existing (`internal/controller/controller.go`)
- ✓ **CORE-03**: RFC 3986 URL normalization and atomic `TrySchedule()` deduplication protected by `sync.RWMutex` — existing (`internal/urlmanager/`)
- ✓ **CORE-04**: Atomic checkpoint serialization (`.tmp` + `fsync` + `os.Rename` with `.prev.json` backup) and recovery validation — existing (`internal/state/`)
- ✓ **CORE-05**: Dial-time SSRF protection, 5 MB body cap, and streaming HTML link extraction — existing (`internal/fetcher/`, `internal/parser/`)
- ✓ **CORE-06**: REST API and embedded vanilla JS monitoring dashboard (`-serve`) — existing (`internal/server/`, `web/`)

### Active

- [ ] **POLITE-01**: `robots.txt` fetching, caching, `Disallow` path matching, and `Crawl-delay` enforcement (`internal/fetcher/robots.go` per `PROJECT_CONTEXT.md`)
- [ ] **POLITE-02**: Per-domain rate limiting so concurrent workers do not hammer a single host
- [ ] **POLITE-03**: HTTP status code classification (distinguishing 2xx success from 4xx/5xx errors) and transient retry with exponential backoff (`429`, `503`, timeouts)
- [ ] **DIST-01**: Distributed crawling architecture (architecture to be decided during distributed phase discussion after single-node completion)

### Out of Scope

- **Multi-tenant SaaS auth/billing** — CrawlSync is a developer/research crawling engine, not a hosted SaaS product
- **Headless browser JS rendering (Chromium/Playwright)** — Static HTML streaming parser (`golang.org/x/net/html`) keeps resource footprint minimal

## Context

- **Brownfield Codebase:** Mapped in `.planning/codebase/` (15 Go test files, 160 test executions passing under `-race`, 48-run benchmark suite completed).
- **Single-Node Gaps Identified (`.planning/codebase/CONCERNS.md`):**
  - `robots.txt` compliance and per-domain rate limiting/retry are missing despite being specified in `PROJECT_CONTEXT.md`.
  - `Fetcher.Fetch` currently marks HTTP 4xx/5xx responses with HTML bodies as `completed` instead of failing/retrying.
  - Known edge-case bugs/tech debt exist around IPv6 recovery SSRF parsing, `MaxDepth == 0`, `<base href>`, `www.` mismatch, `O(N)` `GetStats()`, and single-session `CrawlerService` state.
- **Distributed Endeavour:** User wants to complete the single-node politeness & resilience implementation properly first, then research and design the distributed crawling architecture.
- **Downstream Phase 6 Target:** Any-Site $\to$ Markdown + Images ZIP export web app (SQLite/PostgreSQL metadata + local disk or S3/R2 blob storage), so Phases 2–5 should preserve path-agnostic politeness, clean `SessionStore`/`URLStore` seams, and safe-by-default crawling.

## Constraints

- **Git Workflow**: Manual commits only — do NOT run `git commit` without explicit user approval.
- **Language & Runtime**: Go (`go 1.27.3` / `1.22+` compatible) with minimal dependencies (`golang.org/x/net` for HTML tokenization; stdlib preferred for single-node core).
- **Correctness**: All concurrency changes must pass `go test -count=1 -race ./...` with zero data races.

## Key Decisions

| Decision | Rationale | Outcome |
|----------|-----------|---------|
| Complete single-node politeness & resilience (`robots.txt`, rate limiting, retry/backoff + status classification) before distributed crawling | Distributed workers will amplify politeness/error-handling bugs if the single-node fetcher/scheduler isn't compliant and resilient first | — Pending |
| Defer distributed architecture choice (Coordinator+Workers vs P2P vs Broker) until after domain research and single-node completion | Allows informed architectural choice grounded in distributed crawling patterns and single-node learnings | — Pending |
| Keep all git commits manual until explicit user approval | User preference for full review control before committing | ✓ Active |

## Evolution

This document evolves at phase transitions and milestone boundaries.

**After each phase transition** (via `/gsd-transition`):
1. Requirements invalidated? → Move to Out of Scope with reason
2. Requirements validated? → Move to Validated with phase reference
3. New requirements emerged? → Add to Active
4. Decisions to log? → Add to Key Decisions
5. "What This Is" still accurate? → Update if drifted

**After each milestone** (via `/gsd-complete-milestone`):
1. Full review of all sections
2. Core Value check — still the right priority?
3. Audit Out of Scope — reasons still valid?
4. Update Context with current state

---
*Last updated: 2026-12-12 after initialization*
