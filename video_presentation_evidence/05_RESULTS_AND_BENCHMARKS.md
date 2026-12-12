# 05. Empirical Benchmark Results & Testing Rigor
> **Presentation Slide / On-Screen Reference**  
> **Data Sources:** 48 Total Benchmark Runs, 160 Automated Tests, Dedicated Duplicate Fixture  
> **Key Distinction:** Clearly Distinguishing Measured Data from Theoretical Fits  

---

## 1. Concurrency Benchmark Table (Configurations B1–B8)
Benchmarks executed on Windows 11, Intel Core i5-13420H (12 execution threads), 16GB DDR5 RAM, NVMe SSD, over local loopback (`127.0.0.1:9000`).

| Config | Active Workers ($W$) | Server Latency | Completed Pages | Duration (Mean $\pm$ StdDev) | Measured Throughput | Empirical Speedup ($S$) | Parallel Efficiency ($E$) |
| :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **B1** | 1 worker | 20 ms | 38 URLs | $3.59\text{ s} \pm 0.08\text{ s}$ | $10.59\text{ pages/s}$ | **$1.00\times$** (Baseline) | $100.0\%$ |
| **B2** | 2 workers | 20 ms | 38 URLs | $1.86\text{ s} \pm 0.06\text{ s}$ | $20.45\text{ pages/s}$ | **$1.93\times$** | $96.5\%$ |
| **B3** | 4 workers | 20 ms | 38 URLs | $1.04\text{ s} \pm 0.04\text{ s}$ | $36.63\text{ pages/s}$ | **$3.46\times$** | $86.4\%$ |
| **B4** | 8 workers | 20 ms | 38 URLs | $0.74\text{ s} \pm 0.03\text{ s}$ | $51.48\text{ pages/s}$ | **$4.86\times$** | **$60.7\%$** |
| **B5** | 1 worker | 100 ms | 38 URLs | $15.58\text{ s} \pm 0.14\text{ s}$ | $2.44\text{ pages/s}$ | **$1.00\times$** (Baseline) | $100.0\%$ |
| **B6** | 2 workers | 100 ms | 38 URLs | $7.86\text{ s} \pm 0.11\text{ s}$ | $4.83\text{ pages/s}$ | **$1.98\times$** | $99.1\%$ |
| **B7** | 4 workers | 100 ms | 38 URLs | $4.62\text{ s} \pm 0.09\text{ s}$ | $8.23\text{ pages/s}$ | **$3.37\times$** | $84.3\%$ |
| **B8** | 8 workers | 100 ms | 38 URLs | $2.77\text{ s} \pm 0.07\text{ s}$ | $13.71\text{ pages/s}$ | **$5.62\times$** | **$70.3\%$** |

*Note: 48 total runs = 8 configurations $\times$ 5 measured runs ($N=5$) + 8 untimed warm-up runs.*

---

## 2. Theoretical Analysis: Amdahl's Law Validation
Amdahl's Law models maximum theoretical speedup based on parallel fraction $p$:
$$S(W) = \frac{1}{(1 - p) + \frac{p}{W}}$$

- **100 ms Network Latency Tier:**
  - When network I/O dominates, serial synchronization overhead is minimal.
  - Mathematically fitted parallel fraction: **$p \approx 0.940$ (94.0% parallel)**.
  - Achieves **$5.62\times$ speedup** at 8 workers ($70.3\%$ parallel efficiency).
- **20 ms Network Latency Tier:**
  - As network wait decreases, serial CPU work (parsing, mutex locks, checkpoint checks) occupies a larger percentage of total time.
  - Mathematically fitted parallel fraction: **$p \approx 0.906$ (90.6% parallel)**.
  - Achieves **$4.86\times$ speedup** at 8 workers ($60.7\%$ parallel efficiency).

---

## 3. Test Suite Rigor
To ensure synchronization safety, the entire Go codebase was tested under Go's ThreadSanitizer:

```bash
go test -v -race ./...
```

- **Test Files:** 15 distinct `*_test.go` files across `internal/` and `cmd/`.
- **Top-Level Tests:** 129 tests.
- **Subtests:** 31 subtests.
- **Total Test Executions:** **160 test executions**.
- **Data Race Detector Status:** **0 data races detected**.

---

## 4. Duplicate URL Detection Integration Test
Tested against a dedicated 4-page diamond topology fixture (`testsite/fixtures/duplicate-test/`):
- `index.html` $\to$ links to `page-a`, `page-b`, and `shared.html`.
- `page-a.html` $\to$ links to `shared.html`.
- `page-b.html` $\to$ links to `shared.html` and `./shared.html`.

### Verification Matrix (Across 10 Consecutive Test Runs):
| Layer Tested | Expected | Actual Result | Verification Status |
| :--- | :---: | :---: | :---: |
| **Total Discovered References** | 4 | **4** | Correctly parsed from HTML |
| **HTTP Requests Received by Server** | 1 | **1** | Server logs prove 0 duplicate requests |
| **Unique Disk Files Written** | 1 | **1** | Only 1 `shared.html` persisted to disk |
| **Duplicate Scheduling Attempts Suppressed** | 3 | **3** | `TrySchedule()` atomic rejection confirmed |

---

## 5. Spoken Summary (What to Say While Showing This)
> *"We didn't just write code; we backed it up with rigorous empirical verification.  
> We ran 48 automated benchmark runs across 8 configurations. At 100 milliseconds latency, moving from 1 to 8 workers boosted throughput from 2.44 to 13.71 pages per second—a 5.62x speedup. Fitting this to Amdahl's Law showed an empirical parallel fraction of 94 percent.  
> Furthermore, running our test suite with Go's race detector confirmed 160 passing test executions with zero data races. And our dedicated duplicate detection test proved that when four separate hyperlinks point to the same page, exactly one HTTP request is made and one file is saved."*
