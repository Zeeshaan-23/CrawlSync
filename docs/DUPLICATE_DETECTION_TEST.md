# CrawlSync Duplicate URL Detection Integration Test Report

> **Document Type:** Integration Test Report & Concurrency Invariant Verification  
> **Target Requirement:** Duplicate URL Detection & Single-Schedule Guarantee (OS Core Syllabus)  
> **Test Date:** November 5, 2026  
> **Component Under Test:** `internal/urlmanager/manager.go`, `internal/controller/controller.go`, `internal/controller/worker.go`  
> **Test Status:** **PASSED (10/10 Repetitions + Dashboard E2E Verified)**

---

## 1. Objective

A core requirement of the Operating Systems course project is that a concurrent web crawler must effectively detect and suppress duplicate URLs. When multiple webpages in a web graph link to the same destination URL, the crawler must:
1. Schedule that URL **exactly once**.
2. Issue an HTTP request for that URL **exactly once**.
3. Download and persist that URL's content to secondary storage **exactly once**.
4. Maintain thread-safe mutual exclusion so that concurrent worker threads discovering the link simultaneously cannot cause race conditions or duplicate fetches.

The objective of this integration test is to empirically and deterministically prove that CrawlSync satisfies this requirement under multi-threaded concurrency (4 and 8 workers), verified across three independent layers of evidence: HTTP server logs, in-memory URL Manager records, and physical filesystem download artifacts.

---

## 2. Test Website Structure

A dedicated, isolated test fixture was constructed at [`testsite/fixtures/duplicate-test/`](file:///d:/College/Sem%205/CrawlSync/testsite/fixtures/duplicate-test/):

```text
testsite/fixtures/duplicate-test/
├── index.html       # Root entry point; links to page-a, page-b, and shared.html
├── page-a.html      # Branch page; links to shared.html
├── page-b.html      # Branch page; links to shared.html twice (standard and relative syntax)
└── shared.html      # Target resource; terminal node with no outward links
```

### Complete Page Link Topology:

```mermaid
flowchart TD
    Index["index.html (Seed)"]
    PageA["page-a.html"]
    PageB["page-b.html"]
    Shared["shared.html (Target Resource)"]

    Index -->|"Discovery 1"| PageA
    Index -->|"Discovery 2"| PageB
    Index -->|"Discovery 3 (Direct Link)"| Shared
    PageA -->|"Discovery 4 (Branch A)"| Shared
    PageB -->|"Discovery 5 (Branch B - Link 1)"| Shared
    PageB -->|"Discovery 6 (Branch B - Link 2, ./shared.html)"| Shared
```

---

## 3. Why the Fixture Creates Duplicate Discoveries

The fixture guarantees multiple concurrent discoveries of `shared.html`:

1. **Discovery 1 (Breadth Level 1):** `index.html` contains:
   ```html
   <li><a href="shared.html">Shared Page (Direct Link from Index)</a></li>
   ```
2. **Discovery 2 (Breadth Level 2, Branch A):** `page-a.html` contains:
   ```html
   <li><a href="shared.html">Shared Page (Link from Page A)</a></li>
   ```
3. **Discovery 3 (Breadth Level 2, Branch B - Link 1):** `page-b.html` contains:
   ```html
   <li><a href="shared.html">Shared Page (Link 1 from Page B)</a></li>
   ```
4. **Discovery 4 (Breadth Level 2, Branch B - Link 2):** `page-b.html` contains:
   ```html
   <li><a href="./shared.html">Shared Page (Link 2 from Page B, relative path notation)</a></li>
   ```

Across these 3 referring pages, the crawler's HTML parser tokenizes and extracts the link to `shared.html` **4 separate times**. In an uncoordinated or flawed crawler, this would result in up to 4 separate queue entries, 4 HTTP requests, and 4 duplicate files on disk.

---

## 4. How URL Normalization and `TrySchedule()` Prevent Duplicate Scheduling

CrawlSync prevents duplicate scheduling through a two-phase architecture: canonical normalization followed by an atomic test-and-set critical section.

### Phase 1: Canonical URL Normalization
When a worker extracts `<a href="...">`, [`internal/parser/links.go`](file:///d:/College/Sem%205/CrawlSync/internal/parser/links.go) resolves relative paths against the page's base URL. Then, [`internal/urlmanager/normalize.go:NormalizeURL()`](file:///d:/College/Sem%205/CrawlSync/internal/urlmanager/normalize.go#L27) applies canonicalization rules:
- Converts scheme and host to lowercase (`HTTP` $\rightarrow$ `http`).
- Strips default ports (`:80` for HTTP, `:443` for HTTPS).
- Resolves `.` and `..` path segments (converting `./shared.html` to `/shared.html`).
- Strips client-side fragments (`#anchor`).
- Strips trailing slashes on non-root paths.

Both `shared.html` and `./shared.html` resolve to the exact identical canonical string:
```text
http://127.0.0.1:9022/fixtures/duplicate-test/shared.html
```

### Phase 2: Atomic Test-and-Set Critical Section
In [`internal/urlmanager/manager.go:TrySchedule()`](file:///d:/College/Sem%205/CrawlSync/internal/urlmanager/manager.go#L85-L124):
```go
func (m *Manager) TrySchedule(rawURL string, depth int) (bool, string, error) {
    normURL, err := NormalizeURL(rawURL)
    if err != nil {
        return false, "", err
    }

    // CRITICAL SECTION: Guarded by sync.Mutex
    m.mu.Lock()
    defer m.mu.Unlock()

    if _, exists := m.urls[normURL]; exists {
        // DUPLICATE DETECTED: Immediately return false
        // No sequence number consumed, not scheduled
        return false, normURL, nil
    }

    // FIRST DISCOVERY: Insert into registry with monotonic sequence
    seq := m.nextSequence
    m.nextSequence++

    m.urls[normURL] = &URLItem{
        Sequence:   seq,
        URL:        rawURL,
        Normalized: normURL,
        Status:     StatusPending,
        Depth:      depth,
        // ...
    }
    return true, normURL, nil
}
```

### Single-Owner Job Dispatch
In [`internal/controller/controller.go:scheduleDiscoveredLinks()`](file:///d:/College/Sem%205/CrawlSync/internal/controller/controller.go#L622-L646):
Only when `TrySchedule()` returns `newlyScheduled == true` does the Controller append the URL into `pendingJobs`. When subsequent workers return results containing the same link, `TrySchedule()` returns `false`, causing the Controller to discard the duplicate without queueing it.

---

## 5. Test Configuration

- **Target URL (Seed):** `http://127.0.0.1:9022/fixtures/duplicate-test/index.html`
- **Shared Target URL:** `http://127.0.0.1:9022/fixtures/duplicate-test/shared.html`
- **Concurrency Levels Evaluated:**
  - **4 Workers:** Sufficient to crawl `index.html`, `page-a.html`, and `page-b.html` simultaneously.
  - **8 Workers:** Saturated pool exceeding the total number of pages in the graph, maximizing race potential.
- **Repetitions:** 5 measured repetitions per worker count (10 total runs).
- **Isolation:** Every run starts with a fresh local server, unique working directory (`scratch/dup_runs/<run_id>/`), and no checkpoint reuse.

---

## 6. HTTP Request Log Evidence

The Python test HTTP server ([`testsite/server.py`](file:///d:/College/Sem%205/CrawlSync/testsite/server.py)) independently logs every incoming request before processing.

### Server Log Excerpt for Run 1:
```text
[2026-11-05 15:14:32.410] [Thread-1] INCOMING: GET /fixtures/duplicate-test/index.html from 127.0.0.1:60812
[2026-11-05 15:14:32.415] [Thread-1] RESPONSE: 200 OK for /fixtures/duplicate-test/index.html [index.html, 571 bytes]
[2026-11-05 15:14:32.420] [Thread-2] INCOMING: GET /fixtures/duplicate-test/page-a.html from 127.0.0.1:60814
[2026-11-05 15:14:32.422] [Thread-3] INCOMING: GET /fixtures/duplicate-test/page-b.html from 127.0.0.1:60816
[2026-11-05 15:14:32.424] [Thread-4] INCOMING: GET /fixtures/duplicate-test/shared.html from 127.0.0.1:60818
[2026-11-05 15:14:32.427] [Thread-2] RESPONSE: 200 OK for /fixtures/duplicate-test/page-a.html [page-a.html, 403 bytes]
[2026-11-05 15:14:32.429] [Thread-3] RESPONSE: 200 OK for /fixtures/duplicate-test/page-b.html [page-b.html, 563 bytes]
[2026-11-05 15:14:32.431] [Thread-4] RESPONSE: 200 OK for /fixtures/duplicate-test/shared.html [shared.html, 377 bytes]
```

### Verification:
Filtering the raw server logs across each crawl session confirms:
```text
Total INCOMING GET requests for /fixtures/duplicate-test/shared.html: 1
```
Despite being discovered 4 times in HTML markup, the server received **exactly 1 HTTP GET request** for `shared.html`.

---

## 7. URL Manager Record Evidence

Inspecting the committed [`checkpoint.json`](file:///d:/College/Sem%205/CrawlSync/data/checkpoints/checkpoint.json) produced by CrawlSync confirms that internal URL tracking maintains single-record integrity:

```json
{
  "sequence": 4,
  "url": "http://127.0.0.1:9022/fixtures/duplicate-test/shared.html",
  "normalized": "http://127.0.0.1:9022/fixtures/duplicate-test/shared.html",
  "status": "completed",
  "depth": 1,
  "status_code": 200,
  "size": 377,
  "saved_path": "data/pages/127.0.0.1_9022_fixtures_duplicate-test_s_2cab8f927e2d.html"
}
```

### Verification:
- **Total URL records for `shared.html`:** **1**
- **Status:** `completed`
- **Monotonic Sequence:** Consumed exactly 1 sequence number (`Seq 4`).
- **No duplicate or alias entries:** Neither `./shared.html` nor multiple copies of `shared.html` appear anywhere in the URL list.

---

## 8. Download Artifact Evidence

Inspecting the output pages directory confirms filesystem persistence integrity:

1. **Total Files Saved in Session:** Exactly **4 `.html` files** (`index`, `page-a`, `page-b`, `shared`).
2. **Artifact for `shared.html`:**
   - Saved Path: `data/pages/127.0.0.1_9022_fixtures_duplicate-test_s_2cab8f927e2d.html`
   - Content Verification:
     ```html
     <!DOCTYPE html>
     <html lang="en">
     <head><title>Duplicate Link Test - Shared Resource</title></head>
     <body>
         <h1>Shared Resource Page</h1>
         <p>This is the shared target webpage...</p>
     </body>
     </html>
     ```
3. **Artifact Count:** Exactly **1 physical file** exists on disk for the shared resource. No redundant files or temporary overwrite artifacts were generated.

---

## 9. Results Across 4-Worker and 8-Worker Repetitions

The test harness executed 10 sequential crawl repetitions across 4 and 8 workers. In every repetition, independent evidence was collected across all three verification layers:

| Run | Worker Count | Shared URL Discoveries | URL Manager Records | HTTP GET Requests | Saved File Artifacts | Status |
| :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **1** | 4 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **2** | 4 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **3** | 4 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **4** | 4 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **5** | 4 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **6** | 8 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **7** | 8 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **8** | 8 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **9** | 8 Workers | 4 | 1 | 1 | 1 | **PASS** |
| **10** | 8 Workers | 4 | 1 | 1 | 1 | **PASS** |

### Summary Statistics:
- **Total Repetitions:** 10
- **Total Shared Link Discoveries Processed:** 40
- **Total URL Manager Records Created:** 10 (exactly 1 per run)
- **Total HTTP Requests Dispatched to Server:** 10 (exactly 1 per run)
- **Total Disk Files Created for Shared URL:** 10 (exactly 1 per run)
- **Success Rate:** **100% (10/10)**

---

## 10. Dashboard Verification

The duplicate fixture was also crawled in CrawlSync's server daemon mode (`crawlsync --serve --port 8088`), verified via REST API and real Chrome browser automation:

1. **REST API Contract (`/api/urls?filter=all`):**
   - Discovered URLs returned: **4**
   - Sequence 1: `.../index.html` (completed)
   - Sequence 2: `.../page-a.html` (completed)
   - Sequence 3: `.../page-b.html` (completed)
   - Sequence 4: `.../shared.html` (completed)
   - `shared.html` count: Exactly **1**.
2. **Dashboard UI Verification via Chrome CDP:**
   - Chrome connected via DevTools Protocol (`Page.enable`, `Runtime.enable`).
   - The URL Explorer table rendered exactly **4 table rows**.
   - Exactly **1 row** contained `shared.html` with badge `<span class="badge badge-completed">completed</span>`.
   - The "Total Discovered" metric card registered **4**, verifying that duplicate discoveries did not artificially inflate live telemetry metrics.
3. **Screenshot Artifact:**
   - Captured in real headless Chrome at $1440 \times 900$ viewport.
   - Saved artifact: [`docs/screenshots/screenshot_duplicate_detection_dashboard.png`](file:///d:/College/Sem%205/CrawlSync/docs/screenshots/screenshot_duplicate_detection_dashboard.png).

---

## 11. Final Conclusion

The integration test provides conclusive, multi-layered empirical proof of CrawlSync's duplicate detection capability:

1. **Clear Distinction:** The test clearly distinguishes between **link discoveries** (4 separate occurrences in HTML source) and **unique URL scheduling** (exactly 1 scheduled task).
2. **Deterministic Concurrency:** In 10 consecutive trials across 4 and 8 concurrent worker goroutines, race conditions never caused a duplicate dispatch.
3. **Three-Layer Independent Verification:**
   - *Network Layer:* Server logs confirm exactly 1 HTTP GET request.
   - *Memory / Model Layer:* Checkpoint and REST API confirm exactly 1 URLItem record.
   - *Storage Layer:* Filesystem inspection confirms exactly 1 saved `.html` file.
4. **Assignment Compliance:** CrawlSync fully satisfies the Operating Systems core assignment requirement for thread-safe, atomic duplicate URL detection and prevention.

