# Phase 3: Per-Domain Rate Limiting & Retry/Backoff Scheduler - Discussion Log

> **Audit trail only.** Do not use as input to planning, research, or execution agents.
> Decisions are captured in CONTEXT.md — this log preserves the alternatives considered.

**Date:** 2026-12-16
**Phase:** 3-Per-Domain Rate Limiting & Retry/Backoff Scheduler
**Areas discussed:** Per-domain rate defaults & config, Retry policy, bounds & URL status, Host-wide vs per-URL backoff & Pause, API metrics & mock-site E2E

---

## Per-domain rate defaults & config

### Q1: Default pacing policy when `robots.txt` omits `Crawl-delay`

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Polite 2 req/s (500ms) default + explicit override | Safe for external sites by default; local E2E/benchmarks override it for fast runs (mirrors -ignore-robots) | ✓ |
| Conservative 1 req/s (1s) default + explicit override | Classic 1 req/s etiquette out of the box, requiring an override flag for fast local testing | |
| Unthrottled unless Crawl-delay or explicit limit is set | Preserves full worker speed unless robots.txt specifies Crawl-delay or user sets a limit | |
| You decide | Pick a sensible default based on single-node politeness and test ergonomics | |

**User's choice:** `(Recommended) Polite 2 req/s (500ms) default + explicit override`

### Q2: Rate setting expression and config surface

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Delay duration (`-domain-delay` / `domain_delay_ms`, default 500ms, 0 = unthrottled) across CLI, API DTO, and Checkpoint | Mirrors Crawl-delay and -checkpoint-interval intuition while still feeding `golang.org/x/time/rate` | ✓ |
| Requests-per-second float (`-rate-limit` / `rate_limit_rps`, default 2.0, 0 = unlimited) across CLI, API DTO, and Checkpoint | Maps directly to `rate.Limit(rps)`, though less intuitive for >1s intervals like 5s Crawl-delay | |
| CLI-only override (`-domain-delay` / `-rate-limit`) + Checkpoint persistence; keep `StartCrawlRequestDTO` unchanged | Fewer REST fields, though API/dashboard clients cannot override pacing per run | |

**User's choice:** `(Recommended) Delay duration (-domain-delay / domain_delay_ms, default 500ms, 0 = unthrottled) across CLI, API DTO, and Checkpoint`

### Q3: Precedence between `Crawl-delay` and `-domain-delay`

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Use `max(userDelay, crawlDelay)` when `RespectRobots` is true | Honors the stricter of `Crawl-delay` (up to 30s) and user setting; `0` skips user pacing unless `Crawl-delay` applies | ✓ |
| `Crawl-delay` overrides `userDelay` only as fallback | Means a fast `Crawl-delay` (e.g. 100ms) could speed up past a slower user setting | |
| You decide | Choose the safest standard precedence between user delay and `robots.txt` `Crawl-delay` | |

**User's choice:** `(Recommended) Use max(userDelay, crawlDelay) when RespectRobots is true`

### Q4: Token-bucket burst allowance per host

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Strict burst = 1 per host | Guarantees 1–20 concurrent workers never fire concurrent bursts at the same host, matching Mercator politeness | |
| Small burst = 2 (or `min(workers, 3)`) per host | Allows slight concurrency burst after idle time at the cost of simultaneous initial hits on a host | ✓ |
| You decide | Balance strict politeness vs burst efficiency | |

**User's choice:** `Small burst = 2 (or min(workers, 3)) per host`

---

## Retry policy, bounds & URL status

### Q1: Failure types triggering retries

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Keep HTTP 429 + all 5xx (already set in Phase 1) and add network timeout/transient I/O errors (never retrying SSRF blocks or ctx cancellation) | Preserves existing `fetcher_test.go` HTTP 500/503 tests while adding timeout recovery | ✓ |
| Narrow HTTP retries strictly to 429, 502, 503, 504 + timeouts (fail HTTP 500 immediately) | Avoids retrying deterministic 500 crashes, though requires updating Phase 1 fetcher tests | |
| Retry only HTTP 429 and 503 (`+ Retry-After`); fail other errors immediately | Minimal scope focused purely on rate-limit and maintenance responses | |

**User's choice:** `(Recommended) Keep HTTP 429 + all 5xx (already set in Phase 1) and add network timeout/transient I/O errors (never retrying SSRF blocks or ctx cancellation)`

### Q2: Retry budget and configurability

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Default `max_retries = 3`, configurable via `-max-retries` / `max_retries` (0 = disabled) and persisted in Checkpoint | Matches `-domain-delay` pattern and keeps tests/benchmarks flexible | ✓ |
| Fixed internal limit of 3 retries (no new CLI/API flags) | Smaller config surface, though users and tests cannot tune retry attempts per crawl | |
| Higher default `max_retries = 5`, configurable via `-max-retries` / `max_retries` | Better for unstable servers, though terminal failures take longer to settle | |

**User's choice:** `(Recommended) Default max_retries = 3, configurable via -max-retries / max_retries (0 = disabled) and persisted in Checkpoint`

### Q3: Exponential backoff bounds and `Retry-After` cap

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Base 1s, max backoff 30s (full jitter), and cap `Retry-After` at 30s | Aligns with Phase 2's 30s `MaxCrawlDelay` so hostile headers cannot hang a session | |
| Base 1s, max backoff 60s (full jitter), and fail URL immediately if `Retry-After > 60s` | Avoids silently under-waiting when a server asks for a long backoff | ✓ |
| Base 500ms, max backoff 15s (full jitter), cap `Retry-After` at 15s | Faster failure resolution, better for tight local timeouts | |
| You decide | Choose safe standard full-jitter backoff and `Retry-After` cap bounds | |

**User's choice:** `Base 1s, max backoff 60s (full jitter), and fail URL immediately if Retry-After > 60s`

### Q4: URL status representation while awaiting retry

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Keep `Status = "pending"` while awaiting retry (with `RetryCount`, `NextRetryAt`, and last error recorded); transition to `"failed"` only when retries exhaust | Preserves the 4-state `URLStatus` schema and existing dashboard UI/filters (mirrors Phase 2 D-01) | |
| Add a 5th `URLStatus` (`"retrying"`) for queued backoff URLs | Distinguishes waiting retries from fresh pending URLs in URL Explorer, requiring dashboard UI and recovery filter updates | ✓ |
| Keep `Status = "in_progress"` until terminal completion or failure | Avoids transitioning back to pending, though blurs active worker execution vs sleeping backoff state | |

**User's choice:** `Add a 5th URLStatus ("retrying") for queued backoff URLs`

---

## Host-wide vs per-URL backoff & Pause

### Q1: Cooldown scope (host-wide vs URL-only)

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Host-wide cooldown on HTTP 429 or any `Retry-After` header; per-URL delay for other 5xx/timeouts | Halts sibling dispatches when a domain throttles us, without slowing an entire host for one flaky 500 page | ✓ |
| Host-wide cooldown for all retryable failures (429, 5xx, timeouts) | Simplest single host backoff state, though one broken page slows down healthy URLs on the same domain | |
| Per-URL backoff only (only the failed URL waits for `NextRetryAt`; sibling URLs keep normal domain pacing) | Maximizes host throughput, though other workers may hit a domain during a 429 `Retry-After` window | |

**User's choice:** `(Recommended) Host-wide cooldown on HTTP 429 or any Retry-After header; per-URL delay for other 5xx/timeouts`

### Q2: `NextRetryAt` timer behavior during `Pause()`/`Resume()`

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Keep absolute UTC `NextRetryAt` wall-clock timestamps (disable dispatch timer while paused, resume remaining wait on Resume) | Works identically across `Pause`/`Resume` and process crashes without drift | |
| Freeze remaining backoff duration while paused and extend `NextRetryAt` by pause duration on Resume | Prevents backoff from expiring during pauses, adding pause-offset tracking complexity | ✓ |
| You decide | Choose the cleaner timer semantics across `Pause`/`Resume` and checkpoint recovery | |

**User's choice:** `Freeze remaining backoff duration while paused and extend NextRetryAt by pause duration on Resume`

### Q3: Checkpoint recovery (`-resume`) & `-retry-failed` interaction

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Preserve `StatusRetrying` + `RetryCount` on resume (honoring remaining future `NextRetryAt`, dispatching elapsed immediately), and reset `RetryCount = 0` on `-retry-failed` | Prevents skipping recent backoff after fast crashes while giving explicit `-retry-failed` URLs a full retry budget | ✓ |
| Shift `NextRetryAt` forward relative to checkpoint `CreatedAt` on resume | Guarantees the full remaining backoff sleeps even after process downtime | |
| Demote all `StatusRetrying` items back to `StatusPending` immediately on resume | Restarts retries right away after recovery without waiting for old backoff timestamps | |

**User's choice:** `(Recommended) Preserve StatusRetrying + RetryCount on resume (honoring remaining future NextRetryAt, dispatching elapsed immediately), and reset RetryCount = 0 on -retry-failed`

### Q4: Multi-host scheduling order in `HostFrontier`

| Option | Description | Selected |
|--------|-------------|----------|
| (Recommended) Round-robin across ready hosts (FIFO discovery order within each host) | Prevents a single large domain from starving other ready hosts and maximizes cross-domain worker concurrency | ✓ |
| Strict global sequence/BFS order across all hosts (lowest `Sequence` ready URL first) | Preserves cross-domain BFS order, though one slow or rate-limited host only blocks itself while ready queues reorder by heap | |
| You decide | Choose the most suitable multi-host scheduling order for single-node and Phase 5/6 readiness | |

**User's choice:** `(Recommended) Round-robin across ready hosts (FIFO discovery order within each host)`

---

## API metrics & mock-site E2E

Applied recommended solution per user instruction ("go with your recommended solution"):
- Extend REST DTOs (`StartCrawlRequestDTO`, `CrawlStatusResponseDTO`, `CrawlSessionResponseDTO`, `CrawlStatsResponseDTO`), `validStatuses` in `internal/server/handlers_url.go`, and URL records with `domain_delay_ms`, `max_retries`, `retrying`, `retry_count`, and `next_retry_at`.
- Update the matte graphite dashboard (`web/`) to display `retrying` in stats/chart/status-filter/badges, show retry metadata in URL Explorer details, and support `domain_delay_ms`/`max_retries` inputs.
- Add deterministic dynamic endpoints in `testsite/server.py` (e.g., `/flaky-503`, `/rate-limited-429`) without altering the 37 static HTML / 42 discovered URL graph on `/`, and add Phase 3 assertions to `scripts/run_e2e_mock.py` (using `0` ms domain delay on existing fast bulk checks).

---

## Agent's Discretion

- Exact burst size choice (`2` vs `min(workers, 3)`) per host in `golang.org/x/time/rate` initialization.
- Internal `HostFrontier` data structure and `politenessTimer` wake-coalescing details inside `Controller.Run`.
- `Retry-After` HTTP-date/delta parsing implementation and dashboard CSS/chart styling for `"retrying"`.

## Deferred Ideas

None — discussion stayed within Phase 3 scope (`v2` items carried over from earlier phases remain tracked in `.planning/REQUIREMENTS.md` and `.planning/PROJECT.md`).
