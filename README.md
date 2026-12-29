# CrawlSync

> **Concurrent and Distributed Web Crawler with Atomic Checkpointing and Fault Recovery**

[![Go Version](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go)](https://go.dev/)
[![Tests](https://img.shields.io/badge/Tests-Passing-success)](docs/TECHNICAL_AUDIT.md)
[![Race Detector](https://img.shields.io/badge/Race%20Detector-Clean-brightgreen)](docs/TECHNICAL_AUDIT.md)
[![Course](https://img.shields.io/badge/Course-Operating%20Systems-blue)]()

**Status:** All five roadmap phases are complete. CrawlSync runs from the command line, as a web dashboard, or as a distributed crawler with one coordinator and many workers.

**Want to try it?** The [Manual Testing Guide](docs/TESTING_GUIDE.md) lists every command in order and says which terminal to run it in.

| Phase | What it added | Status |
| :--- | :--- | :--- |
| 1 | Correct HTTP error handling and private-address (SSRF) protection | Complete |
| 2 | `robots.txt` compliance | Complete |
| 3 | Per-site speed limits and automatic retries | Complete |
| 4 | Swappable storage parts and sharded page folders | Complete |
| 5 | Coordinator and workers, cluster dashboard, token-protected controls | Complete |
| 6 | Any site to Markdown and images | Not started |

---

## 1. Project Introduction

### What is CrawlSync?
**CrawlSync** is a high-performance, concurrent web crawler built in Go. It discovers, downloads, normalizes, and indexes webpages across websites while giving users real-time visibility and control through both a command-line interface (CLI) and an interactive web dashboard.

### What Problem Does it Solve?
The World Wide Web is an enormous directed graph where webpages are nodes and hyperlinks are edges. Downloading pages one-by-one in a single-threaded loop is painfully slow because the computer spends over 95% of its time idling while waiting for remote web servers to respond over the network (I/O latency). 

CrawlSync solves this by executing multiple downloads concurrently, scheduling tasks dynamically across a pool of reusable worker threads, detecting and filtering duplicate links, and ensuring that no progress is lost if the crawler is paused, stopped, or interrupted by a system crash.

### Why Was it Developed?
CrawlSync was designed as an undergraduate **Operating Systems end-term project**. Rather than treating OS concepts as abstract textbook theory, CrawlSync serves as a working laboratory demonstrating fundamental operating system principles in real Go code:
- **Multithreading & Concurrency:** Overlapping network I/O across independent execution units.
- **Producer-Consumer Queues:** Channel-based task dispatching and results aggregation.
- **Mutual Exclusion & Critical Sections:** Thread-safe state synchronization without race conditions.
- **Deadlock Avoidance:** Strict unidirectional communication pipelines that eliminate circular wait.
- **Persistence & Crash Recovery:** Atomic file replacement and non-volatile state reconstruction.

### What Does it Mean for a Web Crawler to be Concurrent?
In a sequential crawler, downloading Page A blocks everything else until the response bytes arrive; only then does the crawler parse Page A, find a link to Page B, and download Page B.

In a **concurrent** crawler:
1. Worker 1 requests Page A. While waiting for the server to reply...
2. Worker 2 requests Page B. While waiting for the server to reply...
3. Worker 3 requests Page C.
4. As soon as any worker receives a response, it parses the HTML, discovers new hyperlinks, feeds them into a shared queue, and immediately grabs the next pending URL.

Throughput scales almost linearly with the number of worker threads until network bandwidth or target server capacity is reached.

### Why are Checkpoints and Recovery Useful?
Crawling thousands or millions of pages can take hours or days. If power cuts out, the network drops, or the user presses `Ctrl+C`, an ordinary crawler loses its entire in-memory state and must restart from scratch. 

CrawlSync periodically creates **atomic checkpoints** on disk. When restarted with `--resume`, CrawlSync inspects the checkpoint, reconstructs the list of completed and pending URLs, resets interrupted in-flight downloads, and resumes seamlessly without ever re-downloading previously completed pages.

---

## 2. Features

- **Concurrent Downloading:** Multiple worker goroutines download webpages simultaneously without blocking one another.
- **Worker Pool Management:** Bounded concurrency using a configurable pool of 1 to 20 workers, preventing memory and socket exhaustion.
- **Configurable Link Depth Control:** Supports bounded traversal (`--max-depth N`), seed-only single-page fetches (`--max-depth 0`), and unlimited depth traversal (`--max-depth -1`), selectable from both CLI flags and the web modal.
- **URL Discovery & State Tracking:** Tracks every URL through a strict state machine: `pending`, `in_progress`, `retrying`, `completed`, or `failed` (including `robots_blocked` attribution).
- **Atomic Duplicate Detection:** Canonical URL normalization (lowercasing, default port removal, fragment stripping, trailing-slash normalization) combined with thread-safe test-and-set to prevent redundant downloads and infinite spider traps.
- **RFC 9309 `robots.txt` Compliance:** Per-host `RobotsCache` with `singleflight` request deduplication, bounded 24-hour LRU caching (5-minute negative TTL), 500 KiB body cap, SSRF-safe transport, `Crawl-delay` propagation (capped at 30s), and `--ignore-robots` opt-out.
- **Per-Domain Rate Limiting & Retry/Backoff:** Non-blocking single-owner `HostFrontier` with per-host FIFO queues, round-robin dispatch, `golang.org/x/time/rate` token buckets (`--domain-delay`, default `500ms`; `0` unthrottled), `Retry-After` honoring, and capped full-jitter exponential backoff (`--max-retries`, default `3`) persisted across pauses and checkpoints.
- **Streaming HTML Tokenization:** High-speed streaming HTML tokenization using `golang.org/x/net/html` to extract links without loading entire document object models into memory.
- **HTTP Status Classification:** Distinguishes `2xx` successes from permanent `4xx` failures and retryable `429`/`5xx` responses (tracking `Retryable` / `RetryAfter` metadata), never saving HTTP error HTML bodies as completed pages.
- **Atomic Checkpointing & Backup Rollback:** Checkpoint snapshots are written to uniquely named temporary files, flushed to disk via `fsync`, staged cleanly with `checkpoint.prev.json` backup rotation (rolling back automatically if a rename fails), and swapped via atomic `os.Rename`.
- **Crash Recovery & Resume:** Restores past crawl sessions using `--resume`. Resets interrupted `in_progress` downloads to `pending`, normalizes cross-OS saved paths, and preserves completed/configuration state (including `max-depth` `0` and `-1`).
- **Runtime Pause & Resume:** Pause the crawl via nil-channel `select` gating to halt new job dispatch immediately while allowing in-flight downloads to finish cleanly. Resume dispatching at any time.
- **Graceful Shutdown:** Traps `SIGINT` (Ctrl+C) and `SIGTERM`, allows in-flight workers to conclude, drains results, and commits a final shutdown checkpoint before exiting cleanly.
- **Operational Web Dashboard:** Graphite-themed monitoring console (`--serve`) featuring adaptive telemetry polling, Chart.js outcome distribution, live worker goroutine status, paginated URL Explorer, and dynamic host/domain/depth configuration.
- **Distributed Crawling:** One coordinator and any number of stateless workers over HTTP, with leased tasks, heartbeats, and automatic requeueing when a worker disappears.
- **URL Explorer with Filtering & Pagination:** Browse discovered URLs by status (`all`, `completed`, `pending`, `failed`), depth, and sequence order without UI lag.
- **SSRF & Domain Boundary Defense:** Blocks requests to localhost, private RFC 1918/loopback subnets, and cloud metadata IPs by default (unless `--allow-local` is set), disables `HTTP_PROXY` env forwarding when local access is restricted, validates redirect target DNS IPs before following redirects, enforces `SameDomainOnly` across redirects, and handles portless IPv6 literals safely during recovery.

---

## 3. How It Works

### The Crawling Lifecycle
1. **Initiation:** The user supplies a starting seed URL (e.g., `http://127.0.0.1:9000/`) and configuration parameters (worker count, max pages, max depth).
2. **Scheduling:** The starting URL is normalized and scheduled into the thread-safe `URLManager` with status `pending`.
3. **Dispatch:** The centralized Controller pulls URLs from the internal pending queue and dispatches `Job` tasks over an unbuffered `jobsChan` rendezvous channel into the worker pool.
4. **Concurrent Fetch:** An idle worker goroutine receives the job, performs an SSRF-checked HTTP GET request with a timeout deadline, rejects non-2xx HTTP status codes (`4xx`/`5xx`) and non-HTML content types, and enforces response size caps (5 MB).
5. **Persistence Before Completion:** The worker writes the raw HTML to a temporary file on disk, invokes `f.Sync()`, and renames it to `data/pages/<ab>/<slug>_<hash>.html`, where `<ab>` is the first two hex characters of the URL hash. **Rule 1 Invariant:** A page is marked `completed` only *after* its HTML is safely on disk.
6. **Link Parsing:** The worker parses hyperlinks from the HTML stream, converts relative paths to absolute URLs, filters out external domains (if same-domain is enabled), and bundles discovered URLs into a `CrawlResult`.
7. **Results Aggregation:** The worker sends the `CrawlResult` over `resultsChan` back to the Controller. The Controller updates statistics and calls `TrySchedule()` on each newly discovered URL.
8. **Periodic Checkpoint:** At safe event loop boundaries, the Controller snapshots state and atomically commits `checkpoint.json`.
9. **Termination or Interruption:** Crawling terminates when `pending == 0 && in_progress == 0`, when `max_pages` is reached, or when the user issues a Pause/Stop command.

### System Architecture Diagram

```mermaid
flowchart TD
    subgraph UI ["User Interfaces"]
        CLI["CLI (Terminal)"]
        DASH["Web Dashboard (Browser)"]
    end

    subgraph ServerLayer ["Server & API Layer"]
        API["REST API Router (/api/crawl/*, /api/urls)"]
        SVC["Crawler Service"]
    end

    subgraph Core ["CrawlSync Core Engine"]
        CTRL["Crawler Controller (Event Loop)"]
        JOBS["jobsChan (Unbuffered Rendezvous)"]
        RESULTS["resultsChan (Buffered Result Stream)"]
        MGR["URL Manager (sync.RWMutex Monitor)"]
        WP["Worker Pool (1..N Goroutines)"]
        STATE["Checkpoint Manager (Atomic fsync & Rename)"]
    end

    subgraph Disk ["Non-Volatile Storage"]
        DISK_PAGES["data/pages/&lt;ab&gt;/*.html"]
        DISK_CP["data/checkpoints/checkpoint.json"]
        DISK_PREV["data/checkpoints/checkpoint.prev.json"]
    end

    CLI --> CTRL
    DASH --> API
    API --> SVC
    SVC --> CTRL
    CTRL <--> MGR
    CTRL -->|Dispatches Job| JOBS
    JOBS --> WP
    WP -->|Saves HTML| DISK_PAGES
    WP -->|Sends Result| RESULTS
    RESULTS --> CTRL
    CTRL -->|Snapshots State| STATE
    STATE -->|Atomic Swap| DISK_CP
    STATE -.->|Backup Rotation| DISK_PREV
```

---

## 4. Technology Stack

CrawlSync uses Go's standard library almost exclusively, avoiding unnecessary dependencies:

| Technology | Role in CrawlSync |
| :--- | :--- |
| **Go (1.27+)** | Core systems programming language providing type safety, memory safety, and high-performance compilation. |
| **Goroutines** | Lightweight user-space threads (starting at 2 KB stack) managed by Go's G-M-P runtime scheduler for high-concurrency downloads. |
| **Go Channels** | Thread-safe CSP communication pipelines (unbuffered `jobsChan` rendezvous + buffered `resultsChan`) inside `internal/controller/`. |
| **`sync.Mutex` & `sync.RWMutex`** | Mutual exclusion primitives safeguarding critical sections in the URL Manager, Worker Pool, and Checkpoint Manager. |
| **`sync.WaitGroup`** | Thread barrier synchronization ensuring all active worker goroutines drain cleanly before shutdown. |
| **`net/http` & `net/url`** | Production-grade HTTP client with TCP connection pooling (Keep-Alive), request timeouts, and RFC 3986 URI normalization. |
| **`golang.org/x/net/html`** | Streaming HTML tokenization parser used to extract `<a href>` links efficiently without memory-heavy DOM trees. |
| **`github.com/temoto/robotstxt`** | RFC 9309 `robots.txt` parser powering per-host Allow/Disallow and `Crawl-delay` enforcement. |
| **`golang.org/x/sync/singleflight`** | Coalesces concurrent `/robots.txt` fetches per host to prevent origin stampedes. |
| **`golang.org/x/time/rate`** | Per-domain token-bucket rate limiter pacing concurrent workers inside `HostFrontier`. |
| **`encoding/json`** | Serialization engine for structured checkpoint persistence and REST API payloads. |
| **`os` & `syscall`** | Low-level filesystem operations: `os.Rename` for atomic file replacement, `file.Sync()` for `fsync` disk durability, and OS signal trapping. |
| **Python Standard Library** | Provides `http.server.ThreadingHTTPServer` powering the local 37-page delayed test website (`testsite/server.py`) and automated E2E harness (`scripts/run_e2e_mock.py`). |
| **HTML5, CSS3, JavaScript** | Zero-framework, responsive graphite web dashboard with collapsible sidebar, docked action bar, mobile drawer, and keyboard shortcuts (`Ctrl+B`, `Escape`). |
| **Chart.js (v4.4.1)** | Client-side visualization library rendering real-time crawl progress donut charts without build steps. |

---

## 5. Project Structure

```
crawlsync/
├── cmd/
│   └── crawlsync/
│       └── main.go                  # CLI & Server entrypoint, flag parsing, signal handling
├── internal/
│   ├── cluster/
│   │   ├── coordinator.go           # Task leases, heartbeats, stale-lease reaper, page persistence
│   │   ├── worker.go                # Stateless worker: claim, fetch, report results
│   │   ├── protocol.go              # Coordinator/worker JSON messages and limits
│   │   └── auth.go                  # Cluster token check and safe-bind rule
│   ├── controller/
│   │   ├── controller.go            # Scheduler event loop, lifecycle state machine, pause/resume
│   │   ├── worker.go                # Worker pool management, HTML downloading, disk writing
│   │   └── controller_test.go       # Concurrency, worker pool, and shutdown integration tests
│   ├── fetcher/
│   │   ├── fetcher.go               # HTTP client, status classification, redirect & SSRF protection, 5 MB cap
│   │   └── fetcher_test.go          # Unit tests for HTTP status handling and SSRF/redirect filters
│   ├── parser/
│   │   ├── links.go                 # Streaming HTML tokenizer and relative URL resolution
│   │   └── links_test.go            # HTML link extraction tests
│   ├── server/
│   │   ├── handlers.go              # REST API route handlers (/api/crawl/*, /api/workers)
│   │   ├── cluster_handlers.go      # Coordinator endpoints for workers (/api/cluster/*)
│   │   ├── handlers_url.go          # Paginated, filtered, and sorted URL queries (/api/urls)
│   │   ├── models.go                # JSON request/response Data Transfer Objects (DTOs)
│   │   ├── service.go               # Thread-safe bridge between HTTP API and Crawler Controller
│   │   └── *_test.go                # HTTP handler, lifecycle pause/stop, and recovery tests
│   ├── state/
│   │   ├── checkpoint.go            # Atomic temp-file write, fsync, backup rotation, and rollback
│   │   ├── recovery.go              # Checkpoint loading, backup fallback, SSRF & depth validation
│   │   └── *_test.go                # Checkpoint rollback and recovery validation unit tests
│   └── urlmanager/
│       ├── manager.go               # URL registry monitor, status tracking, TrySchedule, path checks
│       ├── normalize.go             # Canonical URL normalization and trailing-slash rules
│       └── query.go                 # In-memory sorting, filtering, and pagination logic
├── web/                             # Embedded Web Dashboard
│   ├── index.html                   # Dashboard UI markup and start/settings modals
│   ├── css/styles.css               # Matte graphite theme, asymmetric monitoring grid, docked control bar
│   ├── js/
│   │   ├── api.js                   # REST API client with same-origin resolution
│   │   ├── app.js                   # UI event wiring, keyboard shortcuts (Ctrl+B, Escape), modal forms
│   │   ├── components.js            # SVG icons, status tags, worker cards, table row builders
│   │   └── dashboard.js             # Adaptive telemetry polling, Chart.js distribution, pagination
│   └── fs.go                        # Go embed.FS embedding dashboard files into the binary
├── scripts/                         # Automated CI & Mock-Site E2E Suite
│   ├── ci.ps1                       # Local CI runner (go vet, go test -race, mock E2E suite)
│   └── run_e2e_mock.py              # Mock-site health, CLI crawl, dedup, HTTP 500 & pause/resume checks
├── testsite/                        # Local Test Website (37 static HTML pages + dynamic error routes)
│   ├── server.py                    # Multithreaded Python HTTP server with delay & /status-500 route
│   ├── index.html                   # Testbed portal homepage
│   ├── sitemap.html                 # Comprehensive site directory
│   ├── fixtures/duplicate-test/     # Deterministic duplicate-discovery verification fixture
│   └── *.html                       # Academic OS topic pages and intentional 404 test links
├── data/                            # Runtime Storage (Excluded from Git)
│   ├── pages/                       # Downloaded HTML files, in hash-prefix folders (<ab>/*.html)
│   └── checkpoints/                 # Checkpoint snapshots (checkpoint.json, checkpoint.prev.json)
├── docs/                            # Documentation, Audits & Academic Reports
│   ├── TESTING_GUIDE.md             # Step-by-step manual test commands with terminal markers
│   ├── ARCHITECTURE.md              # Deep architectural specification
│   ├── OS_CONCEPTS.md               # OS concept mapping for academic viva preparation
│   ├── TECHNICAL_AUDIT.md           # Formal technical audit against course requirements
│   ├── PERFORMANCE_BENCHMARK.md     # Multi-worker benchmark analysis and charts
│   ├── DUPLICATE_DETECTION_TEST.md  # Duplicate URL prevention verification report
│   └── REPORT_FACTS.md              # Verified technical fact reference
├── .github/workflows/ci.yml         # Automated GitHub Actions workflow on push/PR to main
├── test_server.py                   # Root launcher for the Python test server
├── go.mod                           # Go module definition (Go 1.27.3)
└── README.md                        # This document
```

---

## 6. Prerequisites

Before running CrawlSync, ensure you have the following installed:

1. **Go:** Version 1.27.3 or newer. Go 1.21 to 1.27.2 downloads the right version automatically on the first build.
   - Verify installation:
     ```bash
     go version
     ```
2. **Python:** Version 3.8 or newer (required to run the local 37-page test website).
   - Verify installation:
     ```bash
     python --version    # or python3 --version
     ```
3. **Git:** (Optional, for cloning the repository).
   - Verify installation:
     ```bash
     git --version
     ```

---

## 7. Installation and Setup

### 1. Clone or Download the Repository
```bash
git clone https://github.com/Zeeshaan-23/CrawlSync.git
cd CrawlSync
```

### 2. Download Go Dependencies
CrawlSync uses standard Go modules with minimal focused dependencies (`golang.org/x/net`, `github.com/temoto/robotstxt`, `golang.org/x/sync`, `golang.org/x/time`):
```bash
go mod download
```

### 3. Verify Code Health
Run the entire test suite with the Go race detector enabled to verify clean operation on your system:
```bash
# Windows PowerShell
go test -count=1 -race ./...
go vet ./...

# Linux / macOS
go test -count=1 -race ./...
go vet ./...
```
*(All tests should report `ok` with zero race warnings).*

### 4. Build Standalone Executable (Optional)
You can compile a standalone, self-contained binary embedding the web dashboard:
```bash
# Windows PowerShell
go build -o crawlsync.exe ./cmd/crawlsync

# Linux / macOS
go build -o crawlsync ./cmd/crawlsync
```

---

## 8. Running the Local Test Website

CrawlSync includes an internal test website located in `testsite/` containing **37 interconnected HTML pages** on Operating Systems topics. It is powered by Python's `ThreadingHTTPServer` and supports artificial response latency for comfortable testing of concurrency, pauses, resumes, and checkpoints.

### Start the Test Server
In a separate terminal window, launch the test server:

```bash
# Windows PowerShell
python test_server.py

# Linux / macOS
python3 test_server.py
```

By default:
- **Server Address:** `http://127.0.0.1:9000/`
- **Artificial Delay:** `2.0` seconds per request.
- **Pages Available:** 37 static HTML pages plus intentional HTTP error routes (HTML `404` links such as `nonexistent-page.html` / `missing-document.html` and a dynamic `/status-500` route returning HTTP `500`).
- **Request Logging:** Every incoming request prints timestamps, client IPs, worker thread names, and response durations in real-time.

#### Customizing Test Server Options
```bash
# Set faster response delay (e.g. 0.2 seconds per page)
python test_server.py --port 9000 --delay 0.2

# Set custom bind address
python test_server.py --host 127.0.0.1 --port 9000 --delay 1.0
```

---

## 9. Example Usage

### Mode 1: CLI Crawler Mode

In CLI mode, CrawlSync outputs live crawl logs directly to your terminal.

> **Note on Localhost Crawling:** By default, CrawlSync blocks local IP addresses to prevent Server-Side Request Forgery (SSRF). When crawling `127.0.0.1` or `localhost`, always include the `--allow-local` flag.

#### 1. Start a New Crawl
Crawl the local test site using 4 concurrent workers, a maximum limit of 50 pages, and a maximum discovery depth of 4 (`0` crawls only the seed URL; `-1` disables the depth ceiling):
```bash
# Windows PowerShell
go run ./cmd/crawlsync --url http://127.0.0.1:9000/ --allow-local --workers 4 --max-pages 50 --max-depth 4

# Seed-only crawl (depth 0)
go run ./cmd/crawlsync --url http://127.0.0.1:9000/ --allow-local --max-depth 0

# Unlimited depth traversal (-1)
go run ./cmd/crawlsync --url http://127.0.0.1:9000/ --allow-local --max-pages 50 --max-depth -1

# Linux / macOS
go run ./cmd/crawlsync --url http://127.0.0.1:9000/ --allow-local --workers 4 --max-pages 50 --max-depth 4
```

#### 2. Gracefully Interrupt the Crawl
Press `Ctrl+C` while crawling is in progress. CrawlSync traps the interrupt signal, waits for active worker downloads to complete, flushes write buffers, commits an atomic shutdown checkpoint to `data/checkpoints/checkpoint.json`, and exits cleanly.

#### 3. Resume the Interrupted Crawl
Resume from the latest checkpoint without re-downloading previously completed pages:
```bash
go run ./cmd/crawlsync --resume --allow-local
```

#### 4. Resume and Retry Previously Failed URLs
If certain pages failed due to transient network drops, retry them during recovery:
```bash
go run ./cmd/crawlsync --resume --retry-failed --allow-local
```

---

### Mode 2: Web Dashboard Mode (Recommended)

When `--serve` is supplied, CrawlSync runs as an HTTP server and serves the interactive dashboard.

```bash
# Start server with local testbed crawling allowed
go run ./cmd/crawlsync --serve --allow-local --port 8080
```

Open your browser and navigate to:
```
http://127.0.0.1:8080/
```

#### Starting on a Custom Port
```bash
go run ./cmd/crawlsync --serve --allow-local --port 8081
```

### Mode 3: Distributed Mode (Coordinator + Workers)

The coordinator owns the queue, `robots.txt` rules, per-site pacing, and saved pages. Workers only fetch pages and report back, so you can add or remove them during a crawl.

```bash
# Machine A: coordinator and dashboard
go run ./cmd/crawlsync --mode coordinator --host 0.0.0.0 --port 8080 --cluster-token "<long-random-secret>"

# Machine B, C, ...: workers
go run ./cmd/crawlsync --mode worker --coordinator http://<machine-A>:8080 --workers 8 --cluster-token "<long-random-secret>"
```

Then open the dashboard on Machine A, enter the token under **API settings**, and start a crawl.

- **Token:** You can set `CRAWLSYNC_CLUSTER_TOKEN` instead of `--cluster-token`. A coordinator refuses to listen beyond localhost without a token.
- **What it protects:** All worker endpoints and the crawl controls (start, pause, resume, stop, checkpoint). Status pages and the list of crawled URLs are readable without it.
- **Leases:** Each URL is lent to a worker for `--lease-ttl` (default `30s`) and renewed by heartbeats (`--heartbeat-interval`, default `10s`). If a worker stops reporting a URL, the lease expires and the URL is requeued.
- **Websites table:** The dashboard's Cluster panel shows, for the 20 busiest websites, the wait before the next request, the spacing in use, and what is queued or waiting to be retried.
- **Upgrading:** Run the same CrawlSync version on the coordinator and all workers.

---

## 10. Dashboard Guide

The CrawlSync dashboard provides real-time visibility into the internal state of the crawler without needing to inspect terminal logs:

```
+------------------------------------------------------------------------------------+
|  [Logo] CrawlSync    [State: RUNNING]  Session: session_...  Uptime: 00:01:23     |
+------------------------------------------------------------------------------------+
| [Stat Cards]                                                                       |
|  Total Discovered: 42   Completed: 38 (90.5%)   Pending: 0   Failed: 4   Speed: 1.9 p/s
+------------------------------------------------------------------------------------+
| [Worker Monitor]                                                                   |
|  Worker 1: IDLE        Worker 2: DOWNLOADING http://127.0.0.1:9000/concurrency.html|
|  Worker 3: IDLE        Worker 4: IDLE                                              |
+------------------------------------------------------------------------------------+
| [URL Explorer]                                                                     |
|  Filter: [All / Completed / Pending / Failed]   Sort: [Sequence / Depth / Duration]|
|  --------------------------------------------------------------------------------- |
|  #1  http://127.0.0.1:9000/              [COMPLETED] 200 OK   7.8 KB  2012 ms      |
|  #2  http://127.0.0.1:9000/about.html    [COMPLETED] 200 OK   6.5 KB  2008 ms      |
|  #3  http://127.0.0.1:9000/nonexistent.html [FAILED] 404      0.1 KB  2004 ms      |
|  Showing 1 - 20 of 42 filtered (Total: 42)                  [<- Prev] [Next ->]    |
+------------------------------------------------------------------------------------+
|            [ Start ]   [ Pause ]   [ Resume ]   [ Stop ]   [ Checkpoint ]          |
+------------------------------------------------------------------------------------+
```

### Dashboard Components:
1. **Header & Status Badges:** Displays backend connection health, current crawler lifecycle state (`IDLE`, `RUNNING`, `PAUSED`, `STOPPED`, `COMPLETED`), active session ID, and uptime counter.
2. **Summary Stat Cards:** Live metrics showing total discovered URLs, completed downloads (with percentage), pending queue count, failed URL count, and real-time crawl speed (pages/sec).
3. **Crawl Progress & Chart.js Visualizer:** Donut chart reflecting the proportion of completed, in-progress, pending, and failed URLs.
4. **Worker Activity Monitor:** Real-time card for every worker thread displaying its current status (`IDLE` vs `DOWNLOADING`) and the exact URL currently being fetched.
5. **URL Explorer Table:** Comprehensive data grid displaying sequence numbers, URLs, status badges, HTTP status codes, payload sizes, download durations, and discovery depths.
6. **Cluster Panel (coordinator mode only):** Lists each worker with its heartbeat and active leases, and the 20 busiest websites with their request spacing, next request time, and retry queue.
7. **Server-Side Pagination:** When discovered URLs exceed 20 items, pagination controls (`← Prev` and `Next →`) allow smooth browsing across multiple pages without browser lag.
8. **Collapsible Sidebar:** Expand or collapse the navigation sidebar smoothly. Press `Ctrl+B` (or `Cmd+B` on macOS) to toggle via keyboard. Preferences are saved in `localStorage`.
9. **Mobile Off-Canvas Drawer:** On tablet and mobile screens ($\le 768\text{px}$), the sidebar transitions into a drawer with backdrop overlay.
10. **Docked Control Bar:** Persistent bottom action bar containing primary runtime actions:
   - **Start Crawl:** Opens the crawl configuration modal (URL, workers `1–20`, max pages, max depth `>= 0` or **Unlimited depth** `-1`, timeout, domain restriction, resume, and retry-failed options; press `Escape` to dismiss).
   - **Pause:** Temporarily halts job dispatching via nil-channel gating; in-flight downloads conclude cleanly.
   - **Resume:** Resumes job dispatching from the pending queue.
   - **Stop:** Issues a graceful termination signal, drains active workers, and commits a shutdown checkpoint.
   - **Save Checkpoint:** Triggers an immediate, on-demand atomic checkpoint to disk.

---

## 11. Checkpoint and Recovery

### What Gets Saved?
Checkpoints are serialized to clean, indented JSON format (`checkpoint.json`). Each snapshot records:
- `version`: Checkpoint schema version (currently `1`).
- `session_id`: Unique cryptographic session identifier (e.g. `session_1793855570_4679c9be0c49ad79`).
- `created_at`: UTC ISO-8601 timestamp.
- `sequence`: Monotonically increasing checkpoint sequence counter.
- `config`: Crawl parameters (start URL, worker count, max pages, max depth, timeout, storage directories).
- `stats`: Aggregate counts (total discovered, completed, in-progress, pending, failed).
- `urls`: Complete array of all URL records with metadata (status, HTTP code, payload size, duration, discovered depth, timestamp, and saved file path on disk).

### Where are Checkpoints Stored?
Checkpoints are saved inside the `data/checkpoints/` directory:
- `checkpoint.json`: The latest valid committed state.
- `checkpoint.prev.json`: The previous valid backup (for automatic rollback if a write fails).

### How Atomic Persistence Works
Writing directly to an existing file in-place is unsafe: an unexpected crash or power cut leaves the file truncated and unreadable. CrawlSync uses an atomic temp-file replacement and backup rotation sequence:
1. Serialize JSON and write completely to a uniquely named temporary file (`checkpoint-*.tmp`) or page temp file.
2. Call `tmpFile.Sync()` to flush the OS page cache toward physical storage (`fsync` / `FlushFileBuffers`).
3. Rotate existing `checkpoint.json` to `checkpoint.prev.json`, rolling back cleanly if moving the staged temp file fails.
4. Atomically swap the temporary file into `checkpoint.json` using `os.Rename`.

### How Recovery Works
When launching with `--resume`:
1. `state.LoadWithFallback()` parses `checkpoint.json`. If corrupted, it falls back to `checkpoint.prev.json`.
2. `urlManager.Restore()` reconstructs the internal state:
   - All `completed` URLs are restored into the visited map. They are **never** re-downloaded.
   - All `in_progress` URLs (downloads interrupted by the crash) are moved back to `pending`.
   - All `failed` URLs remain failed (or are retried if `--retry-failed` is passed).
3. The Controller repopulates the job queue and launches workers to continue where the crawl left off.

---

## 12. Testing & Continuous Integration

To test every feature by hand, follow the [Manual Testing Guide](docs/TESTING_GUIDE.md).

CrawlSync includes unit tests, race-detection suites, and an automated mock-site end-to-end verification pipeline (`scripts/ci.ps1` locally on Windows, and `.github/workflows/ci.yml` on GitHub Actions for every push and pull request targeting `main`):

```bash
# 1. Run all Go vet, race-detector unit/integration tests, and strict mock-site E2E checks (Windows PowerShell)
powershell -ExecutionPolicy Bypass -File scripts/ci.ps1 -StrictHttpErrors

# 2. Or run individual checks across any OS
go vet ./...
go test -count=1 -race ./...
node -c web/js/api.js web/js/app.js web/js/components.js web/js/dashboard.js
python scripts/run_e2e_mock.py --strict-http-errors
```

The automated mock-site E2E harness (`scripts/run_e2e_mock.py`) spins up `testsite/server.py` on an ephemeral port and verifies:
1. Health checks across all 37 static HTML pages (`200 OK`), missing routes (`404 text/html`), and `/status-500` (`500 text/html`).
2. Full 4-worker CLI crawl (`42` discovered URLs = `38` completed including `/` and `/index.html`, plus `4` failed).
3. Duplicate-detection fixture crawl (`shared.html` scheduled, fetched, and persisted once).
4. Strict HTTP error handling (confirming `/status-500` is marked `failed` with `0` saved error HTML files).
5. `robots.txt` blocking, and fetching the same page with `--ignore-robots`.
6. Retries after `503` and `429` responses, including `Retry-After`.
7. Per-site request spacing with several workers.
8. Server-mode lifecycle (`Start` $\to$ `Pause` $\to$ `Checkpoint` $\to$ `Resume` $\to$ `Completed`).
9. Distributed crawl with one coordinator and two workers, where one worker is killed and its URL is reclaimed.

### Dedicated Duplicate Detection & Single-Schedule Verification:
For complete methodology, HTTP request log analysis, unit concurrency barrier tests (100 goroutines), and multi-worker trial data proving that shared URLs are scheduled, requested, and downloaded exactly once, see:
- Duplicate URL Detection Test Report: [`docs/DUPLICATE_DETECTION_TEST.md`](docs/DUPLICATE_DETECTION_TEST.md)

### What These Tests Validate:
- **`internal/cluster`:** Task leases, heartbeats, lost-lease recovery, result retries, token checks, and per-website status.
- **`internal/controller`:** Worker pool dispatching, dynamic channel select multiplexing, empty queue termination, deterministic pause/resume semantics, and graceful shutdown.
- **`internal/fetcher`:** HTTP request timeout deadlines, response size caps (5 MB), non-HTML content-type rejection, and SSRF loopback/private IP blocking.
- **`internal/parser`:** `<a href>` extraction, relative-to-absolute URL resolution, malformed HTML resilience, and same-domain restrictions.
- **`internal/state`:** Checkpoint serialization, atomic replacement, hardware `fsync` flushing, backup rotation, and crash rollback.
- **`internal/urlmanager`:** Canonical URL normalization, atomic `TrySchedule` check-and-insert, TOCTOU race elimination, and in-memory sorting/pagination.
- **`internal/server`:** REST API contracts, Go 1.22 ServeMux routing, status code responses, CORS headers, and dashboard file serving.

---

## 13. Performance Benchmarking

CrawlSync includes an automated, statistically rigorous benchmarking harness to empirically measure how worker pool scaling affects crawl duration, throughput, speedup, and parallel efficiency.

The crawler was evaluated across 8 configurations (worker counts $W \in \{1, 2, 4, 8\}$ under $20\text{ ms}$ and $100\text{ ms}$ artificial server latencies per request) against the local test website (37 HTML files on disk, yielding 38 completed URLs per crawl including `/` and `/index.html`; 1 warm-up run + 5 measured runs per configuration, totaling 48 runs).

### Empirical Results Summary

| Workers ($W$) | Server Delay | Mean Duration | Throughput | Measured Speedup | Parallel Efficiency |
| :---: | :---: | :---: | :---: | :---: | :---: |
| **1** | 20 ms | 1.213 s | 31.35 PPS | 1.00x | 100.0% |
| **2** | 20 ms | 0.675 s | 56.61 PPS | 1.80x | 89.9% |
| **4** | 20 ms | 0.395 s | 96.76 PPS | 3.07x | 76.9% |
| **8** | 20 ms | 0.250 s | 152.75 PPS | 4.86x | 60.7% |
| **1** | 100 ms | 4.747 s | 8.01 PPS | 1.00x | 100.0% |
| **2** | 100 ms | 2.569 s | 14.82 PPS | 1.85x | 92.4% |
| **4** | 100 ms | 1.398 s | 27.22 PPS | 3.40x | 84.9% |
| **8** | 100 ms | 0.844 s | 45.03 PPS | 5.62x | 70.3% |

### Key Concurrency Takeaways:
1. **Concurrency Benefits I/O-Dominated Workloads:** Under 100 ms server latency, the duration of each request is dominated by network socket waiting. The Go runtime overlaps this idle wait time efficiently across goroutines, achieving **5.62x speedup** with 8 workers (vs. 4.86x at 20 ms).
2. **Near-Linear Initial Scaling:** Moving from 1 to 2 workers achieves near-linear acceleration (**89.9%** and **92.4%** parallel efficiency).
3. **Diminishing Returns (Amdahl's Law):** At 8 workers, efficiency settles at 60–70% due to serial bottlenecks (seed discovery ramp-up, queue drainage, and mutex synchronization in `URLManager`).

### How to Run the Benchmark Harness:
```bash
# Execute the complete automated benchmark suite
python benchmarks/run_benchmarks.py
```
This automatically manages test servers, executes isolated runs, exports raw and summary CSVs, generates JSON metadata, and plots 4 high-resolution charts in `benchmarks/results/figures/`.

For complete experimental details, mathematical derivations, and Operating Systems concept mappings, see:
- Full Benchmark Report: [`docs/PERFORMANCE_BENCHMARK.md`](docs/PERFORMANCE_BENCHMARK.md)
- Benchmark Suite Documentation: [`benchmarks/README.md`](benchmarks/README.md)

---

## 14. Troubleshooting

### 1. Port Already in Use (`bind: address already in use` / `WinError 10048`)
- **Cause:** Another instance of CrawlSync or an existing application is already using port `8080` (for the server) or port `9000` (for the test server).
- **Solution:** 
  - For CrawlSync: specify a different port using `--port <number>`:
    ```bash
    go run ./cmd/crawlsync --serve --port 8085
    ```
  - For the test server: specify a different port using `--port <number>`:
    ```bash
    python test_server.py --port 9005
    ```

### 2. Cannot Crawl Localhost (`connection to private/local IP blocked`)
- **Cause:** CrawlSync's built-in SSRF security filter prevents accidental connections to internal network addresses.
- **Solution:** Include the `--allow-local` flag:
  ```bash
  go run ./cmd/crawlsync --url http://127.0.0.1:9000/ --allow-local
  ```

### 3. Checkpoint Recovery Fails (`no valid checkpoint found`)
- **Cause:** You ran `--resume` but no prior crawl has created a `checkpoint.json` inside the checkpoint directory.
- **Solution:** Run a fresh crawl first without `--resume` to establish a baseline checkpoint.

### 4. Dashboard Displays "Cannot connect to CrawlSync server"
- **Cause:** The frontend cannot communicate with the Go backend (server is not running or port mismatch).
- **Solution:** Confirm that `go run ./cmd/crawlsync --serve` is actively running in a terminal. If running behind a custom port (e.g. `8085`), open the dashboard at `http://127.0.0.1:8085/`. The API client automatically resolves relative to the current port.

### 5. Python Test Server Times Out
- **Cause:** Default request delay is 2.0 seconds per page. If crawling with high worker counts or low timeouts, requests may queue up.
- **Solution:** Reduce the delay when testing high page volumes:
  ```bash
  python test_server.py --delay 0.1
  ```

---

## 15. Limitations

CrawlSync began as a single-node Operating Systems concurrency prototype and still has intentional scope limits:

1. **No JavaScript Execution:** CrawlSync downloads raw HTML over HTTP/HTTPS. It does not run a headless browser engine (such as Chromium) and cannot execute client-side single-page applications that render content dynamically via client-side JavaScript.
2. **No Built-in TLS:** The coordinator serves plain HTTP, so the cluster token and page contents are readable on the network path. Use a trusted network, a VPN, or a TLS reverse proxy.
3. **HTML-Only Fetcher Scope:** Today `Fetcher.Fetch` filters responses to HTML content (`text/html`, `application/xhtml+xml`) so non-HTML assets (images, PDFs, binaries) are skipped until asset-export milestones.
4. **Single Coordinator:** In distributed mode one coordinator owns the queue, deduplication, and page storage. If it stops, crawling stops until it is restarted with `--resume`.

---

## 16. Development Plan & Future Scope

Following the completed OS assignment prototype, CrawlSync was hardened into a polite single-node crawler and then scaled into a distributed crawler:

### Completed Hardening & Recent Improvements
- **HTTP Status & Error Correctness:** `Fetcher.Fetch` classifies `2xx` responses separately from permanent `4xx` failures and retryable `429`/`5xx` statuses (`Retryable` and `RetryAfter` metadata), preventing HTTP error pages from being persisted as completed crawls.
- **SSRF & Redirect Hardening:** Disables `HTTP_PROXY` environment forwarding when `--allow-local` is off, resolves redirect DNS targets against loopback/private IP ranges before following hops, enforces `SameDomainOnly` across HTTP redirects, and parses portless IPv6 literals cleanly during checkpoint recovery.
- **Concurrency & Recovery Reliability Audit:** Fixed an empty `storageDir` worker race in `NewWorkerPool`, decoupled supervision shutdown cancellation cleanly, made checkpoint backup rotation rollback-safe, normalized Windows/POSIX saved paths on restore, and consolidated duplicate service/lifecycle code paths.
- **Depth Semantics (`--max-depth`):** Added full support for `0` (seed-only single-page crawl) and `-1` (unlimited depth), preserved cleanly across checkpoint resume and exposed via the REST API and dashboard modal.
- **Refined Monitoring Console & Automated CI:** Redesigned the embedded dashboard around a calm graphite operational layout with accessible controls (`Escape` modal dismissal, dynamic host:port reporting) and established repeatable CI checks (`scripts/ci.ps1` and `.github/workflows/ci.yml`).

- **RFC 9309 `robots.txt` Compliance (Phase 2):** Per-host `RobotsCache` (`internal/fetcher/robots.go`) with `singleflight` request deduplication, bounded 1,024-host LRU caching (24h positive / 5m negative TTL), 500 KiB body cap, SSRF-safe transport, `Allow`/`Disallow` rule matching (`4xx` allow-all, `5xx`/timeout fail-closed), 30s-capped `Crawl-delay` extraction, `robots_blocked` stats/DTOs, and `--ignore-robots` opt-out.
- **Per-Domain Rate Limiting & Retry/Backoff Scheduler (Phase 3):** Single-owner `HostFrontier` (`internal/controller/frontier.go`) with per-host FIFO queues, round-robin dispatch, `golang.org/x/time/rate` token buckets (`--domain-delay`, default `500ms`), `Retry-After` honoring, capped full-jitter exponential backoff (`--max-retries`, default `3`), `retrying` URL status persisted across pause/resume and checkpoints, and dashboard KPI/chart/filter visibility.

- **Storage Decoupling & Sharding (Phase 4):** `Frontier`, `URLStore`, `SessionStore`, and `PageStore` interfaces, hash-prefixed page folders (older flat checkpoints still resume), and `O(1)` stats (`PERF-01`).
- **Distributed Crawling (Phase 5):** Coordinator and stateless workers with task leases, heartbeats, shared `robots.txt` and deduplication state, a cluster panel in the dashboard, and token-protected crawl controls (`SEC-01`).

### Planned Engineering Roadmap
1. **Long-Term Application & Optimization Goals:** Evolve the engine into a generalized **Any-Site to Markdown + Images ZIP** web exporter backed by persistent SQL (`SQLite`/`PostgreSQL`) metadata and object storage, alongside asynchronous background checkpointing (`PERF-02`) and `Sitemap:` discovery.

---

## 17. Academic Context: Operating Systems Concepts Demonstrated

| Operating Systems Concept | Real Implementation in CrawlSync |
| :--- | :--- |
| **Multithreading & Concurrency** | Bounded worker pool of goroutines executing overlapping network I/O in `internal/controller/worker.go`. |
| **Amdahl's Law & Speedup Limits** | Measured speedup plateaus at 4.86x–5.62x due to serial bottlenecks (seed discovery ramp-up, queue drainage, and mutex locking) documented in `docs/PERFORMANCE_BENCHMARK.md`. |
| **I/O-Bound Concurrency Scaling** | Demonstrated empirically: 100ms artificial network latency yields higher speedup (5.62x) and efficiency (70.3%) than 20ms latency (4.86x / 60.7%). |
| **Producer-Consumer Pattern** | Unbuffered `jobsChan` rendezvous and buffered `resultsChan` Go channels decoupling scheduling from execution in `internal/controller/controller.go`. |
| **Critical Sections & Mutual Exclusion** | `sync.Mutex` and `sync.RWMutex` protecting shared in-memory registries in `internal/urlmanager/manager.go`. |
| **Deadlock Avoidance** | Coffman circular wait eliminated by streaming discovered child URLs through a separate results pipeline. |
| **Thread Barriers & Synchronization** | `sync.WaitGroup` used to barrier-synchronize clean worker draining during shutdown in `controller.go:Run()`. |
| **Process State Persistence** | Serializing in-memory process memory to non-volatile secondary storage (`data/checkpoints/checkpoint.json`). |
| **Atomic File Operations** | Temp-file staging (`os.CreateTemp`), `os.Rename` swap, and rollback-safe backup rotation (`checkpoint.prev.json`). |
| **Filesystem Durability (fsync)** | Invoking `file.Sync()` before closing files to force write buffers from OS page cache onto physical media. |
| **Signal Interception & Graceful Termination** | Trapping `SIGINT`/`SIGTERM` via `signal.NotifyContext` to flush state and exit with code 0 without data corruption. |
| **Crash Recovery & Fault Tolerance** | Reconstructing execution state from disk, converting in-flight work back to pending, and avoiding duplicate work. |

---

## 18. Course Attribution

Developed for the **Operating Systems End-Term Project (Semester 5)**.  
Built for academic exploration of concurrent systems programming, synchronization, and storage durability.
