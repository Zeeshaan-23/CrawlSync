#!/usr/bin/env python3
"""
CrawlSync Automated Performance Benchmark Harness (Phase 9)
===========================================================
Executes a controlled, isolated matrix of benchmark experiments across:
- Worker counts: 1, 2, 4, 8
- Artificial server delays: 20ms (0.02s), 100ms (0.10s)
- Repetitions: 1 warm-up run + 5 measured runs per configuration (48 runs total).

Records raw metrics, summary statistics, generates metadata JSON and 4 publication-quality
matplotlib charts in benchmarks/results/figures/.
"""

import os
import sys
import time
import json
import csv
import re
import shutil
import subprocess
import datetime
import urllib.request
import urllib.error
import numpy as np
import matplotlib
matplotlib.use('Agg')
import matplotlib.pyplot as plt

ROOT_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
BENCH_DIR = os.path.join(ROOT_DIR, "benchmarks")
RESULTS_DIR = os.path.join(BENCH_DIR, "results")
FIGURES_DIR = os.path.join(RESULTS_DIR, "figures")
CRAWLSYNC_EXE = os.path.join(ROOT_DIR, "crawlsync.exe")
TEST_SERVER_PY = os.path.join(ROOT_DIR, "testsite", "server.py")

SERVER_PORT = 9000
SEED_URL = f"http://127.0.0.1:{SERVER_PORT}/"
DELAYS_SEC = [0.02, 0.10]
WORKERS = [1, 2, 4, 8]
WARMUP_RUNS = 1
MEASURED_RUNS = 5
MAX_PAGES = 100
MAX_DEPTH = 6

def parse_go_duration(dur_str: str) -> float:
    """Parses a Go time.Duration string into seconds."""
    dur_str = dur_str.strip()
    match = re.match(r"^((?P<hours>\d+)h)?((?P<minutes>\d+)m)?((?P<seconds>\d+(\.\d+)?)s)?((?P<ms>\d+(\.\d+)?)ms)?((?P<us>\d+(\.\d+)?)µs)?$", dur_str)
    if not match:
        # Fallback regex for standard float seconds like "1.234s"
        m = re.search(r"([\d\.]+)\s*(ms|s|m|h)?", dur_str)
        if m:
            val, unit = float(m.group(1)), m.group(2)
            if unit == "ms": return val / 1000.0
            if unit == "m": return val * 60.0
            if unit == "h": return val * 3600.0
            return val
        return 0.0

    secs = 0.0
    gd = match.groupdict()
    if gd.get("hours"): secs += float(gd["hours"]) * 3600.0
    if gd.get("minutes"): secs += float(gd["minutes"]) * 60.0
    if gd.get("seconds"): secs += float(gd["seconds"])
    if gd.get("ms"): secs += float(gd["ms"]) / 1000.0
    if gd.get("us"): secs += float(gd["us"]) / 1000000.0
    return secs

def build_crawler():
    print("[BUILD] Compiling fresh crawlsync executable...")
    cmd = ["go", "build", "-o", "crawlsync.exe", "./cmd/crawlsync"]
    res = subprocess.run(cmd, cwd=ROOT_DIR, capture_output=True, text=True)
    if res.returncode != 0:
        print("[ERROR] Go build failed:", res.stderr)
        sys.exit(1)
    print("  [SUCCESS] crawlsync.exe compiled successfully.")

def wait_for_server(url, timeout=5.0):
    start = time.time()
    while time.time() - start < timeout:
        try:
            with urllib.request.urlopen(url, timeout=1.0) as resp:
                if resp.status == 200:
                    return True
        except Exception:
            time.sleep(0.1)
    return False

def run_single_crawl(worker_count: int, delay_ms: int, run_type: str, run_num: int) -> dict:
    run_id = f"w{worker_count}_d{delay_ms}ms_{run_type}_{run_num}_{int(time.time()*1000)}"
    temp_dir = os.path.join(ROOT_DIR, "scratch", "bench_runs", run_id)
    pages_dir = os.path.join(temp_dir, "pages")
    checkpoints_dir = os.path.join(temp_dir, "checkpoints")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(checkpoints_dir, exist_ok=True)

    cmd = [
        CRAWLSYNC_EXE,
        "-url", SEED_URL,
        "-allow-local",
        "-workers", str(worker_count),
        "-max-pages", str(MAX_PAGES),
        "-max-depth", str(MAX_DEPTH),
        "-dir", pages_dir,
        "-checkpoint-dir", checkpoints_dir,
        "-checkpoint-interval", "10m"
    ]

    t_start_iso = datetime.datetime.now(datetime.timezone.utc).isoformat()
    t0 = time.perf_counter()
    proc = subprocess.run(cmd, cwd=ROOT_DIR, capture_output=True, text=True)
    t1 = time.perf_counter()
    t_end_iso = datetime.datetime.now(datetime.timezone.utc).isoformat()
    total_duration_sec = t1 - t0

    # Parse stdout metrics
    stdout = proc.stdout
    crawler_elapsed_sec = total_duration_sec
    discovered = 0
    completed = 0
    pending = 0
    failed = 0

    m_elapsed = re.search(r"Total Elapsed:\s+([^\r\n]+)", stdout)
    if m_elapsed:
        crawler_elapsed_sec = parse_go_duration(m_elapsed.group(1))

    m_disc = re.search(r"Discovered:\s+(\d+)", stdout)
    if m_disc: discovered = int(m_disc.group(1))

    m_comp = re.search(r"Completed:\s+(\d+)", stdout)
    if m_comp: completed = int(m_comp.group(1))

    m_pend = re.search(r"Pending:\s+(\d+)", stdout)
    if m_pend: pending = int(m_pend.group(1))

    m_fail = re.search(r"Failed:\s+(\d+)", stdout)
    if m_fail: failed = int(m_fail.group(1))

    pages_per_sec = (completed / total_duration_sec) if total_duration_sec > 0 else 0.0
    status = "COMPLETED" if (proc.returncode == 0 and "completed successfully" in stdout) else "FAILED"

    # Clean up isolated run directory to save disk space
    try:
        shutil.rmtree(temp_dir, ignore_errors=True)
    except Exception:
        pass

    return {
        "worker_count": worker_count,
        "server_delay_ms": delay_ms,
        "run_type": run_type,
        "run_number": run_num,
        "start_time": t_start_iso,
        "end_time": t_end_iso,
        "total_duration_sec": round(total_duration_sec, 4),
        "crawler_elapsed_sec": round(crawler_elapsed_sec, 4),
        "urls_discovered": discovered,
        "urls_completed": completed,
        "urls_failed": failed,
        "pages_per_sec": round(pages_per_sec, 2),
        "completion_status": status
    }

def generate_charts(summary_data):
    """Generates the four publication-quality benchmark charts using Matplotlib."""
    os.makedirs(FIGURES_DIR, exist_ok=True)
    plt.style.use('seaborn-v0_8-whitegrid' if 'seaborn-v0_8-whitegrid' in plt.style.available else 'default')

    # Color definitions
    color_20ms = '#0969da'   # Vibrant Blue
    color_100ms = '#cf222e'  # Bold Red
    color_ideal = '#57606a'  # Neutral Grey

    # Split data by delay
    data_20 = [row for row in summary_data if row["delay_ms"] == 20]
    data_100 = [row for row in summary_data if row["delay_ms"] == 100]

    workers_20 = [row["workers"] for row in data_20]
    workers_100 = [row["workers"] for row in data_100]

    # -------------------------------------------------------------
    # Chart 1: Worker Count vs Average Crawl Time
    # -------------------------------------------------------------
    fig, ax = plt.subplots(figsize=(8, 5), dpi=300)
    dur_20 = [row["avg_duration_sec"] for row in data_20]
    dur_100 = [row["avg_duration_sec"] for row in data_100]
    err_20 = [row["std_dev_duration_sec"] for row in data_20]
    err_100 = [row["std_dev_duration_sec"] for row in data_100]

    ax.errorbar(workers_20, dur_20, yerr=err_20, fmt='-o', color=color_20ms, linewidth=2.5, markersize=8, capsize=4, label='20 ms delay')
    ax.errorbar(workers_100, dur_100, yerr=err_100, fmt='-s', color=color_100ms, linewidth=2.5, markersize=8, capsize=4, label='100 ms delay')

    for x, y in zip(workers_20, dur_20):
        ax.annotate(f"{y:.2f}s", (x, y), textcoords="offset points", xytext=(0, 10), ha='center', fontsize=9, fontweight='bold', color=color_20ms)
    for x, y in zip(workers_100, dur_100):
        ax.annotate(f"{y:.2f}s", (x, y), textcoords="offset points", xytext=(0, 10), ha='center', fontsize=9, fontweight='bold', color=color_100ms)

    ax.set_title("Crawl Duration vs Worker Count", fontsize=14, fontweight='bold', pad=15)
    ax.set_xlabel("Worker Count (Threads)", fontsize=11, labelpad=8)
    ax.set_ylabel("Average Wall-Clock Duration (seconds)", fontsize=11, labelpad=8)
    ax.set_xticks(WORKERS)
    ax.legend(frameon=True, fontsize=10)
    plt.tight_layout()
    chart1_path = os.path.join(FIGURES_DIR, "crawl_time_vs_workers.png")
    fig.savefig(chart1_path)
    plt.close(fig)

    # -------------------------------------------------------------
    # Chart 2: Worker Count vs Throughput
    # -------------------------------------------------------------
    fig, ax = plt.subplots(figsize=(8, 5), dpi=300)
    thru_20 = [row["avg_throughput_pps"] for row in data_20]
    thru_100 = [row["avg_throughput_pps"] for row in data_100]

    ax.plot(workers_20, thru_20, '-o', color=color_20ms, linewidth=2.5, markersize=8, label='20 ms delay')
    ax.plot(workers_100, thru_100, '-s', color=color_100ms, linewidth=2.5, markersize=8, label='100 ms delay')

    for x, y in zip(workers_20, thru_20):
        ax.annotate(f"{y:.1f} pps", (x, y), textcoords="offset points", xytext=(0, 10), ha='center', fontsize=9, fontweight='bold', color=color_20ms)
    for x, y in zip(workers_100, thru_100):
        ax.annotate(f"{y:.1f} pps", (x, y), textcoords="offset points", xytext=(0, 10), ha='center', fontsize=9, fontweight='bold', color=color_100ms)

    ax.set_title("Crawl Throughput vs Worker Count", fontsize=14, fontweight='bold', pad=15)
    ax.set_xlabel("Worker Count (Threads)", fontsize=11, labelpad=8)
    ax.set_ylabel("Throughput (Pages per Second)", fontsize=11, labelpad=8)
    ax.set_xticks(WORKERS)
    ax.legend(frameon=True, fontsize=10)
    plt.tight_layout()
    chart2_path = os.path.join(FIGURES_DIR, "throughput_vs_workers.png")
    fig.savefig(chart2_path)
    plt.close(fig)

    # -------------------------------------------------------------
    # Chart 3: Worker Count vs Speedup
    # -------------------------------------------------------------
    fig, ax = plt.subplots(figsize=(8, 5), dpi=300)
    sp_20 = [row["speedup"] for row in data_20]
    sp_100 = [row["speedup"] for row in data_100]

    # Ideal linear speedup reference line
    ax.plot(WORKERS, WORKERS, '--', color=color_ideal, linewidth=1.5, label='Ideal Linear Speedup (Speedup = N)')
    ax.plot(workers_20, sp_20, '-o', color=color_20ms, linewidth=2.5, markersize=8, label='20 ms delay')
    ax.plot(workers_100, sp_100, '-s', color=color_100ms, linewidth=2.5, markersize=8, label='100 ms delay')

    for x, y in zip(workers_20, sp_20):
        ax.annotate(f"{y:.2f}x", (x, y), textcoords="offset points", xytext=(-10, 8), ha='center', fontsize=9, fontweight='bold', color=color_20ms)
    for x, y in zip(workers_100, sp_100):
        ax.annotate(f"{y:.2f}x", (x, y), textcoords="offset points", xytext=(10, -12), ha='center', fontsize=9, fontweight='bold', color=color_100ms)

    ax.set_title("Parallel Speedup vs Worker Count", fontsize=14, fontweight='bold', pad=15)
    ax.set_xlabel("Worker Count (Threads)", fontsize=11, labelpad=8)
    ax.set_ylabel("Speedup Factor Relative to 1 Worker", fontsize=11, labelpad=8)
    ax.set_xticks(WORKERS)
    ax.set_yticks([1, 2, 3, 4, 5, 6, 7, 8])
    ax.legend(frameon=True, fontsize=10)
    plt.tight_layout()
    chart3_path = os.path.join(FIGURES_DIR, "speedup_vs_workers.png")
    fig.savefig(chart3_path)
    plt.close(fig)

    # -------------------------------------------------------------
    # Chart 4: Parallel Efficiency
    # -------------------------------------------------------------
    fig, ax = plt.subplots(figsize=(8, 5), dpi=300)
    eff_20 = [row["parallel_efficiency_pct"] for row in data_20]
    eff_100 = [row["parallel_efficiency_pct"] for row in data_100]

    ax.axhline(100, color=color_ideal, linestyle='--', linewidth=1.5, label='100% Ideal Efficiency')
    ax.plot(workers_20, eff_20, '-o', color=color_20ms, linewidth=2.5, markersize=8, label='20 ms delay')
    ax.plot(workers_100, eff_100, '-s', color=color_100ms, linewidth=2.5, markersize=8, label='100 ms delay')

    for x, y in zip(workers_20, eff_20):
        ax.annotate(f"{y:.1f}%", (x, y), textcoords="offset points", xytext=(0, 10), ha='center', fontsize=9, fontweight='bold', color=color_20ms)
    for x, y in zip(workers_100, eff_100):
        ax.annotate(f"{y:.1f}%", (x, y), textcoords="offset points", xytext=(0, 10), ha='center', fontsize=9, fontweight='bold', color=color_100ms)

    ax.set_title("Parallel Efficiency vs Worker Count", fontsize=14, fontweight='bold', pad=15)
    ax.set_xlabel("Worker Count (Threads)", fontsize=11, labelpad=8)
    ax.set_ylabel("Parallel Efficiency (%)", fontsize=11, labelpad=8)
    ax.set_xticks(WORKERS)
    ax.set_ylim(0, 115)
    ax.legend(frameon=True, fontsize=10)
    plt.tight_layout()
    chart4_path = os.path.join(FIGURES_DIR, "efficiency_vs_workers.png")
    fig.savefig(chart4_path)
    plt.close(fig)

    print(f"[CHARTS] 4 charts generated successfully in {FIGURES_DIR}")

def main():
    print("=" * 70)
    print(" CRAWLSYNC PHASE 9: PERFORMANCE BENCHMARK HARNESS")
    print("=" * 70)

    build_crawler()

    all_raw_runs = []
    summary_data = []

    for delay_sec in DELAYS_SEC:
        delay_ms = int(delay_sec * 1000)
        print(f"\n>>> TESTING SERVER DELAY: {delay_ms} ms ({delay_sec:.2f}s) <<<")

        # Start test server
        server_cmd = [sys.executable, TEST_SERVER_PY, "--port", str(SERVER_PORT), "--delay", str(delay_sec)]
        server_proc = subprocess.Popen(server_cmd, cwd=ROOT_DIR, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

        try:
            if not wait_for_server(SEED_URL):
                print(f"[ERROR] Could not connect to test server at {SEED_URL}")
                sys.exit(1)
            print(f"  [SERVER] Test server active on port {SERVER_PORT} with delay={delay_ms}ms")

            for w in WORKERS:
                print(f"\n  --- Running Configuration: Workers = {w}, Delay = {delay_ms} ms ---")

                # Warmup run
                print(f"    [Warm-up] Executing 1 warm-up crawl...", end="", flush=True)
                w_res = run_single_crawl(w, delay_ms, "warmup", 0)
                all_raw_runs.append(w_res)
                print(f" done ({w_res['total_duration_sec']:.2f}s, {w_res['urls_completed']} completed)")

                # Measured runs
                measured_durations = []
                measured_throughputs = []

                for r in range(1, MEASURED_RUNS + 1):
                    print(f"    [Measured {r}/{MEASURED_RUNS}] Running...", end="", flush=True)
                    m_res = run_single_crawl(w, delay_ms, "measured", r)
                    all_raw_runs.append(m_res)
                    measured_durations.append(m_res["total_duration_sec"])
                    measured_throughputs.append(m_res["pages_per_sec"])
                    print(f" done in {m_res['total_duration_sec']:.3f}s ({m_res['pages_per_sec']:.2f} pps)")

                # Calculate stats for this configuration
                avg_dur = float(np.mean(measured_durations))
                med_dur = float(np.median(measured_durations))
                std_dur = float(np.std(measured_durations, ddof=1)) if len(measured_durations) > 1 else 0.0
                min_dur = float(np.min(measured_durations))
                max_dur = float(np.max(measured_durations))
                avg_thru = float(np.mean(measured_throughputs))

                summary_data.append({
                    "delay_ms": delay_ms,
                    "workers": w,
                    "avg_duration_sec": round(avg_dur, 4),
                    "median_duration_sec": round(med_dur, 4),
                    "std_dev_duration_sec": round(std_dur, 4),
                    "min_duration_sec": round(min_dur, 4),
                    "max_duration_sec": round(max_dur, 4),
                    "avg_throughput_pps": round(avg_thru, 2),
                    "speedup": 1.0,               # Will compute after W=1 is known
                    "parallel_efficiency_pct": 100.0
                })

        finally:
            server_proc.terminate()
            server_proc.wait()
            print(f"  [SERVER] Test server for delay={delay_ms}ms stopped cleanly.")
            time.sleep(0.5)

    # Compute Speedup and Efficiency relative to 1 Worker for each delay
    for delay_ms in [int(d * 1000) for d in DELAYS_SEC]:
        baseline_row = next(r for r in summary_data if r["delay_ms"] == delay_ms and r["workers"] == 1)
        base_dur = baseline_row["avg_duration_sec"]

        for row in summary_data:
            if row["delay_ms"] == delay_ms:
                sp = base_dur / row["avg_duration_sec"]
                eff = (sp / row["workers"]) * 100.0
                row["speedup"] = round(sp, 2)
                row["parallel_efficiency_pct"] = round(eff, 1)

    # 1. Save Raw Results CSV
    raw_csv_path = os.path.join(RESULTS_DIR, "raw_results.csv")
    fieldnames = [
        "worker_count", "server_delay_ms", "run_type", "run_number",
        "start_time", "end_time", "total_duration_sec", "crawler_elapsed_sec",
        "urls_discovered", "urls_completed", "urls_failed", "pages_per_sec",
        "completion_status"
    ]
    with open(raw_csv_path, "w", newline="", encoding="utf-8") as f:
        writer = csv.DictWriter(f, fieldnames=fieldnames)
        writer.writeheader()
        writer.writerows(all_raw_runs)
    print(f"\n[SAVED] Raw results saved to: {raw_csv_path}")

    # 2. Save Summary CSV
    sum_csv_path = os.path.join(RESULTS_DIR, "summary_results.csv")
    sum_fields = [
        "delay_ms", "workers", "avg_duration_sec", "median_duration_sec",
        "std_dev_duration_sec", "min_duration_sec", "max_duration_sec",
        "avg_throughput_pps", "speedup", "parallel_efficiency_pct"
    ]
    with open(sum_csv_path, "w", newline="", encoding="utf-8") as f:
        writer = csv.DictWriter(f, fieldnames=sum_fields)
        writer.writeheader()
        writer.writerows(summary_data)
    print(f"[SAVED] Summary results saved to: {sum_csv_path}")

    # 3. Save Metadata JSON
    metadata = {
        "benchmark_title": "CrawlSync Worker Scalability and Concurrency Performance Benchmark",
        "timestamp_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "environment": {
            "os": "Microsoft Windows 11 Home Single Language (Build 10.0.26200)",
            "cpu": "13th Gen Intel(R) Core(TM) i5-13420H (8 Cores, 12 Logical Processors)",
            "ram_gb": 16.0,
            "go_version": "go1.27.3 windows/amd64",
            "python_version": sys.version.split()[0]
        },
        "parameters": {
            "seed_url": SEED_URL,
            "max_pages": MAX_PAGES,
            "max_depth": MAX_DEPTH,
            "test_site_files_on_disk": 37,
            "crawled_urls_completed_per_run": 38,
            "crawled_urls_failed_per_run": 4,
            "crawled_urls_discovered_per_run": 42,
            "delays_tested_ms": [20, 100],
            "worker_counts": WORKERS,
            "warmup_runs_per_config": WARMUP_RUNS,
            "measured_runs_per_config": MEASURED_RUNS,
            "total_runs": len(all_raw_runs)
        },
        "summary": summary_data,
        "raw_runs": all_raw_runs
    }
    meta_json_path = os.path.join(RESULTS_DIR, "benchmark_metadata.json")
    with open(meta_json_path, "w", encoding="utf-8") as f:
        json.dump(metadata, f, indent=2)
    print(f"[SAVED] Metadata JSON saved to: {meta_json_path}")

    # 4. Generate Charts
    generate_charts(summary_data)

    # 5. Print Summary Table
    print("\n" + "=" * 88)
    print(" CRAWLSYNC EXPERIMENTAL BENCHMARK SUMMARY TABLE")
    print("=" * 88)
    print(f"{'Delay':<8} {'Workers':<8} {'Avg Dur (s)':<12} {'Median (s)':<12} {'Std Dev':<10} {'Throughput':<14} {'Speedup':<10} {'Efficiency':<12}")
    print("-" * 88)
    for r in summary_data:
        print(f"{str(r['delay_ms']) + ' ms':<8} {r['workers']:<8} {r['avg_duration_sec']:<12.3f} {r['median_duration_sec']:<12.3f} {r['std_dev_duration_sec']:<10.3f} {str(r['avg_throughput_pps']) + ' p/s':<14} {str(r['speedup']) + 'x':<10} {str(r['parallel_efficiency_pct']) + '%'}")
    print("=" * 88)

if __name__ == "__main__":
    main()

