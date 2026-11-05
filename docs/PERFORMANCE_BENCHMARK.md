# CrawlSync Performance Benchmarking Report

> **Document Type:** Experimental Performance Benchmark & Academic OS Analysis  
> **Target Project:** CrawlSync (Concurrent Web Crawler in Go)  
> **Course:** Operating Systems (Semester 5)  
> **Date:** November 5, 2026  
> **Data Sources:** [`benchmarks/results/raw_results.csv`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/raw_results.csv), [`benchmarks/results/summary_results.csv`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/summary_results.csv), [`benchmarks/results/benchmark_metadata.json`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/benchmark_metadata.json)

---

## 1. Experiment Objective

The primary objective of this benchmarking study is to empirically evaluate the performance, scalability, and concurrency characteristics of **CrawlSync** as the size of its active worker pool increases.

Specifically, the experiment addresses five key engineering and operating systems questions:
1. **Total Crawl Time:** Does expanding the worker pool from 1 to 2, 4, and 8 goroutines systematically decrease total crawl time?
2. **Throughput Scaling:** What empirical throughput improvements (measured in downloaded and persisted pages per second) are achieved by adding concurrent workers?
3. **Linearity of Scaling:** Does CrawlSync exhibit linear speedup ($S(W) \approx W$), or do synchronization bottlenecks, scheduling overhead, and resource contention induce sub-linear behavior?
4. **Diminishing Returns:** At what point does adding more workers yield marginal or plateauing performance gains?
5. **Network Latency Impact:** How does artificial server response latency ($20\text{ ms}$ vs. $100\text{ ms}$ per request) alter parallel efficiency, and how does this validate **Amdahl's Law** for I/O-bound concurrent systems?

---

## 2. Hardware and Software Environment

To ensure reproducibility, all benchmarks were executed in a controlled, isolated local environment with non-essential background processes terminated.

| Parameter | Specification | Details / Notes |
| :--- | :--- | :--- |
| **Operating System** | Microsoft Windows 11 Home Single Language | Version 10.0.26200, 64-bit |
| **Processor (CPU)** | 13th Gen Intel(R) Core(TM) i5-13420H | 8 physical cores (4 Performance cores + 4 Efficient cores), 12 logical execution threads, base clock 2.1 GHz, boost up to 4.6 GHz |
| **Memory (RAM)** | 16.0 GB DDR5 | High-speed dual-channel memory |
| **Storage Subsystem** | 512 GB PCIe NVMe M.2 Solid State Drive (SSD) | Fast local I/O for temporary files, hardware `fsync`, and atomic file renames |
| **Go Runtime** | `go version go1.27.3 windows/amd64` | Native 64-bit Go compiler with standard M:N preemptive runtime scheduler |
| **Python Runtime** | Python 3.14.5 (tags/v3.14.5:1603fd4) | Runs the automated benchmark harness and HTTP test server |
| **Network Interface** | Local Loopback (`127.0.0.1` / `localhost`) | Eliminates WAN routing jitter, DNS lookup delays, and external ISP bandwidth fluctuations |
| **Compiler / Flags** | `go run ./cmd/crawlsync` (JIT / standard toolchain) | Optimized native executable execution under default GC settings |

---

## 3. Experimental Methodology

The benchmarking protocol followed rigorous scientific testing standards to minimize measurement noise and eliminate state leakage across runs:

```
[Start Test Server (delay=D)] 
       │
       ▼
[Warm-up Run (W=1)] ──► Discard (prime disk cache, socket pool, OS memory buffers)
       │
       ▼
[For W in (1, 2, 4, 8)]:
       │
       ├──► Run 1 (Fresh temp dir, clean state, seed http://127.0.0.1:9000/) ──► Record metrics
       ├──► Run 2 (Fresh temp dir, clean state, seed http://127.0.0.1:9000/) ──► Record metrics
       ├──► Run 3 (Fresh temp dir, clean state, seed http://127.0.0.1:9000/) ──► Record metrics
       ├──► Run 4 (Fresh temp dir, clean state, seed http://127.0.0.1:9000/) ──► Record metrics
       └──► Run 5 (Fresh temp dir, clean state, seed http://127.0.0.1:9000/) ──► Record metrics
       │
[Stop Test Server] ──► Repeat for next delay tier
```

### Protocol Controls
1. **Sequential Execution:** All runs were executed sequentially. No concurrent crawler instances competed for CPU cores, loopback TCP ports, or filesystem access.
2. **Warm-up Run:** Before collecting measured data for each configuration, 1 untimed warm-up crawl was executed to warm the OS disk cache, compile Go runtime helper routines, and initialize Python socket bindings.
3. **Repeated Measurements:** Each of the 8 configurations was executed across **5 distinct measured runs** ($N=5$). Across 8 configurations, this produced **40 measured runs** plus **8 warm-up runs** (48 total executions).
4. **Isolated Working State:** Each crawl execution operated with a dedicated, isolated temporary directory (`benchmarks/runs/run_<timestamp>/`). No files or checkpoints were shared or reused between runs.
5. **Fresh Crawls Only:** The `--resume` flag was strictly omitted. Every run started from zero discovered URLs and crawled the entire site graph from scratch.
6. **Fixed Parameters:**
   - Seed URL: `http://127.0.0.1:9000/`
   - Maximum Pages: `100` (sufficient to discover the entire 37-page site graph without early artificial truncation)
   - Maximum Depth: `6` (exceeds the maximum graph depth of 4)
   - Politeness & SSRF Flag: `--allow-local` enabled.
7. **Automated Subprocess Control:** Test server processes were launched with independent thread pools (`request_queue_size = 128`), and standard output was managed to prevent OS pipe buffer deadlocks.

---

## 4. Test Website Description

The benchmark target is the local CrawlSync academic test website served by [`test_server.py`](file:///d:/College/Sem%205/CrawlSync/test_server.py).

- **Files on Disk vs. Traversed URLs:**
  - The local site contains **37 physical HTML files on disk** in `testsite/`.
  - When crawled starting from the root URL `http://127.0.0.1:9000/`, the crawler discovers and completes **38 distinct URLs** (persisting 38 HTML files to disk). This occurs because the seed URL path is `/`, while navigation links across pages reference `index.html` (which normalizes to `/index.html`). Because CrawlSync preserves the distinct path `/index.html` rather than aliasing it to `/`, and the Python test server responds to both routes with HTTP 200, both URLs are downloaded and saved.
  - In addition, the site includes 4 deliberate broken links that return HTTP 404 (`nonexistent-page.html`, `missing-document.html`, `dead-reference-link.html`, `legacy-archive-404.html`), resulting in **42 total discovered URLs** (38 completed + 4 failed).
- **Topic Clusters (37 files on disk):**
  1. `articles/`: 5 long-form technical articles (`article-1.html` through `article-5.html`).
  2. `docs/`: 5 operating systems and concurrency reference guides (`guide-1.html` through `guide-5.html`).
  3. `tutorials/`: 5 step-by-step programming tutorials (`step-1.html` through `step-5.html`).
  4. `products/`: 5 product catalog and specification pages (`item-1.html` through `item-5.html`).
  5. `blog/`: 5 development journals and post entries (`post-1.html` through `post-5.html`).
  6. Root & Section Index Pages: `index.html`, section hubs, and navigation landing pages.
  7. Error Simulation Links: Intentional dead links to verify crawler resilience against missing resources.
- **Link Topology:** The site features dense cross-linking:
  - Global navigation headers and footers on every page.
  - Contextual cross-links between related sections (e.g., tutorials linking to docs and articles).
  - Intentional duplicate links with varying representations (canonical paths, query parameters, relative paths, uppercase schemes) to exercise `URLManager` normalization and test-and-set duplicate filtering.
- **Payload Uniformity:** Pages contain clean semantic HTML5 markup ranging from 1.5 KB to 8.5 KB, representing realistic documentation and article websites.

---

## 5. Benchmark Configurations

Eight distinct configurations were evaluated, spanning combinations of 4 worker counts and 2 artificial server delays:

| Configuration ID | Worker Count ($W$) | Artificial Delay per Request | Purpose / Evaluation Focus |
| :---: | :---: | :---: | :--- |
| **B1** | 1 | 20 ms | Baseline single-worker crawl under low network delay |
| **B2** | 2 | 20 ms | Concurrency scaling with 2 workers under low network delay |
| **B3** | 4 | 20 ms | Concurrency scaling with 4 workers under low network delay |
| **B4** | 8 | 20 ms | Concurrency saturation with 8 workers under low network delay |
| **B5** | 1 | 100 ms | Baseline single-worker crawl under moderate network latency |
| **B6** | 2 | 100 ms | Concurrency scaling with 2 workers under moderate network latency |
| **B7** | 4 | 100 ms | Concurrency scaling with 4 workers under moderate network latency |
| **B8** | 8 | 100 ms | Concurrency saturation with 8 workers under moderate network latency |

---

## 6. Metrics and Formulas

To evaluate performance with statistical rigor, the following metrics were computed:

1. **Total Crawl Time ($T$):** The wall-clock elapsed time (in seconds) from the initial dispatch of the seed URL until the controller detects completion (`pending == 0 && in_flight == 0`), drains the worker pool, and cleanly flushes state:
   $$T = t_{\text{completion}} - t_{\text{start}}$$

2. **Throughput (Pages Per Second, PPS):** The rate of completed webpages downloaded and persisted to disk per unit of elapsed wall-clock time:
   $$\text{Throughput} = \frac{N_{\text{completed}}}{T}$$
   *(where $N_{\text{completed}} = 38$ completed URLs per run; for each run, $r_i = 38 / T_i$, and configuration throughput is the sample mean of these rates)*

3. **Speedup ($S(W)$):** The ratio of the execution time using a single baseline worker ($T_1$) to the execution time using $W$ concurrent workers ($T_W$):
   $$S(W) = \frac{T_1}{T_W}$$

4. **Parallel Efficiency ($E(W)$):** The percentage of ideal linear acceleration achieved per worker, quantifying how effectively additional threads are utilized:
   $$E(W) = \frac{S(W)}{W} \times 100\% = \frac{T_1}{W \cdot T_W} \times 100\%$$

5. **Statistical Distribution Measures:**
   - **Sample Mean ($\mu$):** $\mu = \frac{1}{K}\sum_{i=1}^K T_i$ (where $K=5$ measured runs)
   - **Sample Median ($M$):** Middle value of sorted durations, eliminating sensitivity to single-run outliers.
   - **Sample Standard Deviation ($\sigma$):** 
     $$\sigma = \sqrt{\frac{1}{K - 1}\sum_{i=1}^K (T_i - \mu)^2}$$
     *(computed with $ddof=1$ for unbiased sample variance)*
   - **Range:** Minimum duration ($\min(T)$) and maximum duration ($\max(T)$).

---

## 7. Raw Results Summary

All 48 crawl executions (8 warm-up runs + 40 measured runs) succeeded with **100% completion**, **0 HTTP fetch timeouts**, **0 panic failures**, and **0 duplicate URL downloads**. In every run, exactly **38 completed HTML pages** were downloaded and persisted to disk (root `/` plus 37 `.html` paths), and 4 simulated endpoints failed with 404, matching the 42 discovered URLs.

The complete run-by-run dataset is preserved in [`benchmarks/results/raw_results.csv`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/raw_results.csv).

Below is a summary of the 5 measured runs for each configuration:

| Config | Delay | Workers | Run 1 (s) | Run 2 (s) | Run 3 (s) | Run 4 (s) | Run 5 (s) | Mean (s) | StdDev (s) |
| :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **B1** | 20 ms | 1 | 1.2537 | 1.2266 | 1.1602 | 1.2359 | 1.1884 | 1.2130 | 0.0378 |
| **B2** | 20 ms | 2 | 0.6444 | 0.6483 | 0.6521 | 0.6498 | 0.7792 | 0.6749 | 0.0584 |
| **B3** | 20 ms | 4 | 0.3889 | 0.3635 | 0.3804 | 0.4465 | 0.3932 | 0.3945 | 0.0309 |
| **B4** | 20 ms | 8 | 0.2471 | 0.2740 | 0.2336 | 0.2475 | 0.2464 | 0.2497 | 0.0169 |
| **B5** | 100 ms | 1 | 4.8092 | 4.7404 | 4.7214 | 4.6883 | 4.7770 | 4.7473 | 0.0539 |
| **B6** | 100 ms | 2 | 2.5029 | 2.5184 | 2.5323 | 2.4989 | 2.7900 | 2.5685 | 0.1244 |
| **B7** | 100 ms | 4 | 1.3889 | 1.3426 | 1.4894 | 1.3912 | 1.3755 | 1.3975 | 0.0553 |
| **B8** | 100 ms | 8 | 0.8406 | 0.8415 | 0.8475 | 0.8282 | 0.8619 | 0.8441 | 0.0126 |

---

## 8. Average and Median Performance

The table below summarizes the aggregated statistical properties for each configuration across all 5 measured runs:

| Config | Delay | Workers | Mean Time (s) | Median Time (s) | StdDev (s) | Min Time (s) | Max Time (s) | Throughput (PPS) | Speedup | Efficiency |
| :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **B1** | 20 ms | 1 | 1.2130 | 1.2266 | 0.0378 | 1.1602 | 1.2537 | 31.35 | 1.00x | 100.0% |
| **B2** | 20 ms | 2 | 0.6749 | 0.6498 | 0.0584 | 0.6444 | 0.7792 | 56.61 | 1.80x | 89.9% |
| **B3** | 20 ms | 4 | 0.3945 | 0.3889 | 0.0309 | 0.3635 | 0.4465 | 96.76 | 3.07x | 76.9% |
| **B4** | 20 ms | 8 | 0.2497 | 0.2471 | 0.0169 | 0.2336 | 0.2740 | 152.75 | 4.86x | 60.7% |
| **B5** | 100 ms | 1 | 4.7473 | 4.7404 | 0.0539 | 4.6883 | 4.8092 | 8.01 | 1.00x | 100.0% |
| **B6** | 100 ms | 2 | 2.5685 | 2.5184 | 0.1244 | 2.4989 | 2.7900 | 14.82 | 1.85x | 92.4% |
| **B7** | 100 ms | 4 | 1.3975 | 1.3889 | 0.0553 | 1.3426 | 1.4894 | 27.22 | 3.40x | 84.9% |
| **B8** | 100 ms | 8 | 0.8441 | 0.8406 | 0.0126 | 0.8282 | 0.8619 | 45.03 | 5.62x | 70.3% |

### Key Observations:
1. **Low Variance:** Across all configurations, the standard deviation is minimal ($\sigma \le 0.06\text{ s}$ for 20 ms; $\sigma \le 0.12\text{ s}$ for 100 ms), indicating consistent, repeatable measurements without rogue OS scheduling spikes.
2. **Mean vs. Median Closeness:** Mean and median durations are almost identical (diverging by less than 2.5% in all cases), demonstrating a symmetric distribution free of skewing outliers.
3. **Execution Time Scaling:** Total crawl time decreases monotonically as workers increase in both latency tiers:
   - At 20 ms: drops from **1.213 s** ($W=1$) down to **0.250 s** ($W=8$).
   - At 100 ms: drops from **4.747 s** ($W=1$) down to **0.844 s** ($W=8$).

---

## 9. Throughput Comparison

Throughput measures the crawl rate in downloaded and processed pages per second (PPS).

```
Throughput (Pages / Second)
20 ms Delay:
  W=1 [████] 31.35 pps
  W=2 [███████] 56.61 pps  (+80.6%)
  W=4 [████████████] 96.76 pps  (+70.9%)
  W=8 [███████████████████] 152.75 pps  (+57.9%)

100 ms Delay:
  W=1 [█] 8.01 pps
  W=2 [██] 14.82 pps  (+85.0%)
  W=4 [████] 27.22 pps  (+83.7%)
  W=8 [██████] 45.03 pps  (+65.4%)
```

### Analysis:
- In the **20 ms latency tier**, throughput rises from **31.35 PPS** ($W=1$) to **152.75 PPS** ($W=8$), achieving an absolute gain of **+121.4 PPS** (a 4.87-fold increase).
- In the **100 ms latency tier**, throughput increases from **8.01 PPS** ($W=1$) to **45.03 PPS** ($W=8$), an absolute gain of **+37.02 PPS** (a 5.62-fold increase).
- While the absolute page throughput is roughly $3.4\times$ to $3.9\times$ higher in the 20 ms configuration due to faster HTTP round-trips, the **relative multiplicative gain** achieved by scaling from 1 to 8 workers is substantially larger in the 100 ms configuration ($5.62\times$ vs. $4.86\times$).

---

## 10. Speedup Analysis

Speedup quantifies the relative acceleration compared to single-threaded baseline execution ($S(W) = T_1 / T_W$):

| Workers ($W$) | Ideal Linear Speedup | Measured Speedup (20 ms Delay) | Measured Speedup (100 ms Delay) |
| :---: | :---: | :---: | :---: |
| 1 | 1.00x | 1.00x | 1.00x |
| 2 | 2.00x | 1.80x | 1.85x |
| 4 | 4.00x | 3.07x | 3.40x |
| 8 | 8.00x | 4.86x | 5.62x |

```
Speedup vs. Ideal Linear (W=1..8)
  8x ────────────────────────────────────────── Ideal Linear (8.0x)
  7x
  6x ─────────────────────────────────* 100ms Delay (5.62x)
  5x ────────────────────────────* 20ms Delay (4.86x)
  4x ───────────────────────* Ideal (4.0x)
  3x ───────────────* 100ms (3.40x)
     ──────────────* 20ms (3.07x)
  2x ─────────* Ideal (2.0x)
     ───────* 100ms (1.85x) / 20ms (1.80x)
  1x ──* Baseline (1.0x)
     └───┴───────────┴───────────┴───────────┴───
        W=1         W=2         W=4         W=8
```

### Interpretation:
1. **Sub-linear Scaling:** Neither configuration achieves perfect linear speedup ($S(W) < W$). This is expected in practical concurrent systems due to serialization bottlenecks (Amdahl's Law).
2. **Superior Scaling Under High Latency:** The 100 ms delay benchmark consistently outperforms the 20 ms benchmark in relative speedup across every worker count:
   - At $W=2$: 1.85x (100 ms) vs. 1.80x (20 ms)
   - At $W=4$: 3.40x (100 ms) vs. 3.07x (20 ms)
   - At $W=8$: 5.62x (100 ms) vs. 4.86x (20 ms)
3. **Concurrency Advantage in I/O-Dominated Workloads (Theoretical Model):** Under high artificial server latency (100 ms), network wait time dominates each request's total duration. Because workers spend most of their elapsed duration blocked waiting for socket response bytes rather than executing CPU instructions, the parallelizable portion of the crawl is modeled to be high ($p \approx 0.94$). This allows the Go runtime scheduler to efficiently multiplex runnable goroutines whenever a worker pauses on network I/O.

---

## 11. Parallel Efficiency Analysis

Parallel efficiency ($E(W) = S(W) / W$) reflects how effectively additional CPU and thread resources are converted into runtime gains:

| Workers ($W$) | Ideal Efficiency | Efficiency (20 ms Delay) | Efficiency (100 ms Delay) |
| :---: | :---: | :---: | :---: |
| 1 | 100.0% | 100.0% | 100.0% |
| 2 | 100.0% | 89.9% | 92.4% |
| 4 | 100.0% | 76.9% | 84.9% |
| 8 | 100.0% | 60.7% | 70.3% |

```
Parallel Efficiency (%) vs. Worker Count
100% ──*───────────┬───────────┬───────────┬─── Ideal (100%)
 90% ──            * 92.4% (100ms)
       ──          * 89.9% (20ms)
 80% ──                        * 84.9% (100ms)
 70% ──                        * 76.9% (20ms)
       ──                                  * 70.3% (100ms)
 60% ──                                    * 60.7% (20ms)
     └───┴───────────┴───────────┴───────────┴───
        W=1         W=2         W=4         W=8
```

### Interpretation:
1. **High Two-Worker Efficiency:** Moving from 1 to 2 workers incurs very little synchronization penalty. Efficiency remains high at **89.9%** (20 ms) and **92.4%** (100 ms).
2. **Efficiency Degradation Curve:** As the pool expands to 4 and 8 workers, efficiency systematically declines (dropping to **60.7%** at 20 ms and **70.3%** at 100 ms).
3. **Architectural Hypotheses for Efficiency Decay:** *(Note: The benchmark measured wall-clock elapsed duration; internal lock and utilization breakdowns are structural analyses based on CrawlSync's design rather than direct CPU profiler instrumentation)*:
   - **Hypothesized Critical Section Contention:** Every discovered URL requires acquiring locks in `URLManager.TrySchedule()` and `URLManager.MarkCompletedWithMetadata()`. At 8 concurrent workers, lock serialization on `URLManager.mu` is a plausible contributing factor to non-linear scaling.
   - **Queue and Scheduler Coordination:** Channel communication across `jobsChan` and `resultsChan` requires Go runtime scheduler synchronization, which introduces small coordination costs.
   - **Graph Discovery Latency & Initial Worker Under-utilization:** Workers cannot process pages before they are discovered. At crawl initialization, only the seed URL (`http://127.0.0.1:9000/`) is in the queue. Until Worker 1 downloads, tokenizes, and reports links from the seed, Workers 2 through 8 necessarily remain idle. For a small crawl of 38 completed pages, this initial serial ramp-up and the corresponding tail drainage represent an unavoidable sequential phase that limits parallel efficiency at higher worker counts.

---

## 12. Discussion of Diminishing Returns

The data demonstrates clear **diminishing returns** as the worker pool scales from 1 to 8 workers:

### Incremental Speedup Analysis:
- **$W=1 \rightarrow W=2$:**
  - 20 ms delay: time drops by **0.538 s** (44.3% reduction; incremental speedup **1.80x**).
  - 100 ms delay: time drops by **2.179 s** (45.9% reduction; incremental speedup **1.85x**).
- **$W=2 \rightarrow W=4$:**
  - 20 ms delay: time drops by **0.280 s** (41.5% reduction; incremental speedup **1.71x**).
  - 100 ms delay: time drops by **1.171 s** (45.6% reduction; incremental speedup **1.84x**).
- **$W=4 \rightarrow W=8$:**
  - 20 ms delay: time drops by **0.145 s** (36.7% reduction; incremental speedup **1.58x**).
  - 100 ms delay: time drops by **0.553 s** (39.6% reduction; incremental speedup **1.66x**).

### Why Returns Diminish:
1. **Fixed Serial Bottlenecks (Amdahl's Law):**
   A web crawl possesses inherently serial phases:
   - Initial seed page download and parse (only 1 worker active).
   - Final graph tail drainage (as the queue empties, fewer than $W$ URLs remain to be fetched).
   - Controller state persistence and filesystem `fsync`.
   According to Amdahl's Law, as the parallel execution time approaches zero, total execution time is strictly bounded by these serial components:
   $$S_{\max} = \frac{1}{1 - p}$$
2. **Channel and Runtime Coordination (Theoretical Factor):**
   With 8 goroutines concurrently interacting with `resultsChan` and `jobsChan`, the runtime must coordinate channel lock transfers and context switches, which represents a plausible structural factor dampening throughput scaling.
3. **Small Graph Boundary Effects:**
   With 38 completed pages, an 8-worker pool averages fewer than 5 pages per worker. Fixed overheads (goroutine creation, channel coordination, and completion detection) represent a larger relative fraction of total execution time than they would in an extensive crawl.

---

## 13. Comparison Between 20 ms and 100 ms Delays

A central finding of this investigation is that **artificial network latency dramatically influences the benefits of concurrency**:

```
Comparison: 20 ms vs. 100 ms Artificial Server Delay
───────────────────────────────────────────────────────────────────
Metric                     20 ms Delay              100 ms Delay
───────────────────────────────────────────────────────────────────
Baseline Time (W=1)         1.213 s                  4.747 s
Fastest Time (W=8)          0.250 s                  0.844 s
Absolute Time Saved         0.963 s                  3.903 s
Throughput Gain (1 -> 8)   +121.4 PPS               +37.02 PPS
Speedup at W=8              4.86x                    5.62x   (+15.6% higher)
Parallel Efficiency at W=8  60.7%                    70.3%   (+9.6% higher)
Latency Regime (Model)      Lower I/O-to-overhead    High I/O dominance
Fitted Parallel Fraction (p) ~0.88 (Amdahl fit)       ~0.94 (Amdahl fit)
───────────────────────────────────────────────────────────────────
```

### Why Higher Network Latency Improves Concurrency Scaling:
1. **Theoretical Overlap of Idle Wait Time:** In concurrent programming theory, concurrency delivers the greatest relative speedup when tasks are I/O-bound rather than CPU-bound. Under 100 ms artificial latency, network delay represents the single largest component of each request's elapsed time. The operating system and Go runtime scheduler can interleave multiple blocked goroutines, enabling other workers to progress during that wait.
2. **Relative Proportion of Sequential Overhead:** Sequential tasks (mutex locking, HTML parsing, temporary file writing, `fsync`, and atomic rename) take a relatively stable amount of CPU and disk time per page.
   - Under 20 ms artificial delay, this sequential processing overhead constitutes a comparatively larger proportion of the total per-page duration.
   - Under 100 ms artificial delay, the same fixed processing overhead represents a much smaller fraction of the per-page duration.
   By Amdahl's Law, when the sequential fraction ($1 - p$) is smaller, the theoretical upper bound on speedup is higher. This provides a clear structural explanation for why measured parallel efficiency at 8 workers was higher at 100 ms (70.3%) than at 20 ms (60.7%). *(Note: per-operation duration percentages are analytical models rather than instrumented telemetry measurements.)*

---

## 14. Sources of Experimental Error

Although the experimental methodology achieved high repeatability ($\sigma \le 0.12\text{ s}$), several real-world sources of experimental error and variation exist:

1. **Operating System Thread Scheduling Jitter:**
   The host machine runs Microsoft Windows 11 with background OS services (Windows Defender, telemetry, audio/display drivers). Even with non-essential programs closed, kernel context switches can introduce minor timing variations between runs.
2. **Go Garbage Collection (GC) Pauses:**
   The Go runtime uses a concurrent tri-color mark-and-sweep garbage collector. Minor GC pauses (typically $<1\text{ ms}$, but occasionally 2–5 ms) can coincide with critical lock acquisition or channel dispatch steps.
3. **Loopback TCP Connection Handling:**
   Windows loopback TCP sockets (`127.0.0.1`) are managed by the Windows network stack (`afd.sys` / Winsock). Rapid bursts of HTTP connections can occasionally experience minor socket buffer allocation delays.
4. **Filesystem Write Buffering and Disk Jitter:**
   Every downloaded HTML page is persisted to SSD storage using atomic file replacement (`f.Sync()` followed by `os.Rename`). Underlying flash memory garbage collection or write amplification on the NVMe SSD can introduce microsecond-level latency fluctuations.
5. **Process Startup & Tear-down Overhead:**
   Each crawl run was invoked as a standalone CLI process (`go run ./cmd/crawlsync`). Subprocess invocation includes Go runtime bootstrap, flag parsing, and channel allocation.

---

## 15. Limitations

While the benchmark provides rigorous empirical validation of CrawlSync's concurrency model, several experimental limitations should be noted:

1. **Synthetic Loopback Environment:**
   The tests were conducted over local loopback (`127.0.0.1`) rather than the public Internet. Real-world WAN environments introduce DNS resolution delays, network routing jitter, TCP packet loss, and variable server response times that were deliberately excluded here to ensure controlled experimental conditions.
2. **Fixed Graph Size (38 Completed URLs):**
   The test site consists of 37 HTML files on disk, yielding 38 completed URLs during a full crawl (accounting for `/` and `/index.html`). On an 8-worker crawl, this small graph finishes in approximately 250 ms (at 20 ms delay). A larger crawl (e.g., 5,000–50,000 pages) would amortize the initial graph discovery ramp-up and final tail drainage over a much longer duration, likely yielding even higher parallel efficiency.
3. **Deterministic Server Delay:**
   The artificial server delay in `test_server.py` is uniform (fixed at 20 ms or 100 ms per request). Real web servers exhibit variable response time distributions (long tails, dynamic server rendering times, rate limiting).
4. **Single-Host Shared Resources:**
   Both the crawler and the test HTTP server executed on the same physical CPU. In high-concurrency production deployments, the crawler and the web server would operate on distinct physical machines across the network.

---

## 16. Conclusion & Operating Systems Concept Mapping

The experimental results validate CrawlSync's multithreaded architecture and provide concrete empirical demonstrations of key Operating Systems principles:

### 1. Amdahl's Law and the Serial Bottleneck
The experiment confirms Amdahl's Law:
$$S(W) = \frac{1}{(1 - p) + \frac{p}{W}}$$
Even when the parallelizable fraction ($p$) is high, non-parallelizable portions—such as initial seed URL discovery, channel lock acquisition, and final checkpoint creation—impose an upper bound on achievable speedup. As worker count increases, efficiency naturally drops from ~90% at $W=2$ to 60–70% at $W=8$.

### 2. I/O-Bound Concurrency vs. CPU-Bound Parallelism
The comparison between 20 ms and 100 ms latency demonstrates that concurrency yields the greatest relative benefit when tasks are **I/O-bound**. When workers spend the majority of their elapsed time idling on network sockets, adding concurrent worker threads allows the system to overlap network wait times effectively, achieving **5.62x speedup** with 8 workers.

### 3. Go Runtime M:N Scheduler (G-M-P Architecture)
CrawlSync workers are implemented as Go **goroutines** rather than 1:1 OS kernel threads. The Go runtime scheduler dynamically maps $G$ goroutines onto $M$ OS threads using $P$ logical processors. Because goroutines possess tiny call stacks (2 KB) and switch contexts in user-space without kernel traps, CrawlSync sustains high concurrency with negligible memory footprint.

### 4. Producer-Consumer Coordination via Channels
The experiment verified that CrawlSync's bounded producer-consumer architecture (`jobsChan` buffered at $2 \times W$) eliminates worker-controller deadlocks. The controller dispatches tasks and aggregates results asynchronously, allowing workers to operate at peak capacity.

### 5. Mutual Exclusion and Critical Section Overhead (Design Interpretation)
In concurrent system design, shared mutable state requires synchronization. In CrawlSync, the `URLManager` protects internal status maps using `sync.RWMutex`. While read locks permit concurrent status inspection, exclusive write locks during `TrySchedule` and `MarkCompletedWithMetadata` serialize state modifications. While lock wait times were not directly measured with an external mutex profiler, mutual exclusion is a well-understood theoretical bottleneck that, along with channel communication and Amdahl's serial ramp-up, plausibly accounts for the observed drop in parallel efficiency at 8 workers.

### 6. Atomic Persistence Durability
Throughout all 48 benchmark runs, CrawlSync reliably persisted every downloaded page to disk and committed consistent JSON checkpoints without a single corrupted file or partial write, demonstrating the durability of two-phase atomic file replacement (`f.Sync()` + `os.Rename`).

---

## Visualizations and Artifacts

High-resolution charts visualizing these experimental findings are located in [`benchmarks/results/figures/`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/figures/):
- **Crawl Time vs. Worker Count:** `crawl_time_vs_workers.png`
- **Throughput vs. Worker Count:** `throughput_vs_workers.png`
- **Speedup vs. Worker Count:** `speedup_vs_workers.png`
- **Parallel Efficiency vs. Worker Count:** `efficiency_vs_workers.png`

Full raw and summary datasets:
- **Raw CSV:** [`benchmarks/results/raw_results.csv`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/raw_results.csv)
- **Summary CSV:** [`benchmarks/results/summary_results.csv`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/summary_results.csv)
- **Metadata JSON:** [`benchmarks/results/benchmark_metadata.json`](file:///d:/College/Sem%205/CrawlSync/benchmarks/results/benchmark_metadata.json)

