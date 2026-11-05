# CrawlSync Performance Benchmarking Suite (Phase 9)

This directory contains the automated performance benchmarking harness for **CrawlSync**. It experimentally measures how varying the worker goroutine pool size ($N \in \{1, 2, 4, 8\}$) affects crawler performance under different artificial network latency conditions ($20\text{ ms}$ and $100\text{ ms}$).

---

## 1. Directory Structure

```text
benchmarks/
├── run_benchmarks.py           # Automated benchmark harness
├── results/
│   ├── raw_results.csv         # Individual run measurements (48 total runs)
│   ├── summary_results.csv     # Calculated aggregate metrics (mean, median, std dev, speedup, efficiency)
│   ├── benchmark_metadata.json # Machine environment, parameters, and structured JSON results
│   └── figures/                # Publication-quality Matplotlib figures (300 DPI)
│       ├── crawl_time_vs_workers.png
│       ├── throughput_vs_workers.png
│       ├── speedup_vs_workers.png
│       └── efficiency_vs_workers.png
└── README.md                   # This reproduction and guide document
```

---

## 2. Methodology & Experimental Design

### Matrix of Configurations
The experiment evaluates 8 distinct configurations:

| Configuration ID | Worker Count ($N$) | Server Delay | Measured Runs | Warm-up Runs |
| :--- | :---: | :---: | :---: | :---: |
| **B1-20** | 1 | 20 ms | 5 | 1 |
| **B2-20** | 2 | 20 ms | 5 | 1 |
| **B3-20** | 4 | 20 ms | 5 | 1 |
| **B4-20** | 8 | 20 ms | 5 | 1 |
| **B1-100** | 1 | 100 ms | 5 | 1 |
| **B2-100** | 2 | 100 ms | 5 | 1 |
| **B3-100** | 4 | 100 ms | 5 | 1 |
| **B4-100** | 8 | 100 ms | 5 | 1 |

- **Total Runs:** 48 executions (8 warm-up runs + 40 measured runs).
- **Target Test Site:** Local Python `ThreadingHTTPServer` (`testsite/server.py`) serving 37 interconnected HTML pages (discovering 42 total unique URLs: 38 completed + 4 simulated 404 links).

### Isolation Protocol
To ensure measurement integrity:
1. Each run executes sequentially (no concurrent crawler runs).
2. Each run writes to a unique temporary directory (`scratch/bench_runs/<run_id>/`) with isolated `pages/` and `checkpoints/` directories.
3. No checkpoints are reused across runs (`--resume` is omitted).
4. All runs begin from the root homepage (`http://127.0.0.1:9000/`) with identical maximum page limits (100) and depth limits (6).

---

## 3. How to Run the Benchmarks

### Prerequisites
- **Go:** Version 1.22+ (`go version`)
- **Python:** Version 3.8+ (`python --version`) with `matplotlib` and `numpy`:
  ```bash
  pip install matplotlib numpy
  ```

### Execution
From the root repository directory:

```bash
# Windows PowerShell
python benchmarks/run_benchmarks.py

# Linux / macOS
python3 benchmarks/run_benchmarks.py
```

The script automatically:
1. Re-compiles `crawlsync.exe` from source.
2. Spawns the multithreaded test server on port 9000 with the specified delay.
3. Iterates through all 8 configurations, running warm-ups and 5 measured runs each.
4. Calculates means, medians, standard deviations, speedup factors, and parallel efficiency percentages.
5. Saves `raw_results.csv`, `summary_results.csv`, and `benchmark_metadata.json`.
6. Generates high-resolution PNG charts in `benchmarks/results/figures/`.
7. Tears down test servers and temporary run directories cleanly.

---

## 4. Key Formulas

1. **Throughput (Pages per Second):**
   $$\text{Throughput} = \frac{\text{Completed Pages}}{\text{Total Wall-Clock Duration (s)}}$$
2. **Speedup:**
   $$\text{Speedup}(N) = \frac{\text{Average Duration}(1\text{ worker})}{\text{Average Duration}(N\text{ workers})}$$
3. **Parallel Efficiency:**
   $$\text{Efficiency}(N) = \left(\frac{\text{Speedup}(N)}{N}\right) \times 100\%$$

---

## 5. Summary Results Table

Measured on **13th Gen Intel(R) Core(TM) i5-13420H** (8 Cores, 12 Logical Processors, 16 GB RAM, Windows 11):

| Delay | Workers | Avg Duration (s) | Median (s) | Std Dev | Throughput | Speedup | Efficiency |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: | :---: |
| **20 ms** | 1 | 1.213 s | 1.227 s | 0.038 s | 31.35 p/s | 1.00x | 100.0% |
| **20 ms** | 2 | 0.675 s | 0.650 s | 0.058 s | 56.61 p/s | 1.80x | 89.9% |
| **20 ms** | 4 | 0.395 s | 0.389 s | 0.031 s | 96.76 p/s | 3.07x | 76.9% |
| **20 ms** | 8 | 0.250 s | 0.247 s | 0.017 s | 152.75 p/s | 4.86x | 60.7% |
| **100 ms** | 1 | 4.747 s | 4.740 s | 0.054 s | 8.01 p/s | 1.00x | 100.0% |
| **100 ms** | 2 | 2.568 s | 2.518 s | 0.124 s | 14.82 p/s | 1.85x | 92.4% |
| **100 ms** | 4 | 1.397 s | 1.389 s | 0.055 s | 27.22 p/s | 3.40x | 84.9% |
| **100 ms** | 8 | 0.844 s | 0.841 s | 0.013 s | 45.03 p/s | 5.62x | 70.3% |

For a deep academic analysis of these results, Amdahl's Law, and Operating Systems interpretations, refer to [`docs/PERFORMANCE_BENCHMARK.md`](file:///d:/College/Sem%205/CrawlSync/docs/PERFORMANCE_BENCHMARK.md).

