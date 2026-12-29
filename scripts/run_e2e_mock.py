#!/usr/bin/env python3
"""
CrawlSync Mock-Site End-to-End Integration Suite
================================================
Runs deterministic end-to-end verification against the local Python mock site
(`testsite/server.py`) in isolated temporary directories:

  1. Mock site health check (all 37 HTML files -> 200, missing -> 404)
  2. Full 37-page CLI crawl (42 discovered URLs, valid checkpoint.json)
  3. Duplicate-detection fixture crawl (4 workers -> 1 shared.html record & file)
  4. Server-mode Pause -> Checkpoint -> Resume -> Completed lifecycle

Flags:
  --strict-http-errors   Assert 4xx/5xx pages are marked failed (enable in Phase 1+)
"""

import argparse
import glob
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


def find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def wait_for_http(url: str, timeout: float = 10.0) -> None:
    deadline = time.monotonic() + timeout
    last_err = None
    while time.monotonic() < deadline:
        try:
            with urllib.request.urlopen(url, timeout=2) as resp:
                if resp.status < 500:
                    return
        except Exception as exc:
            last_err = exc
        time.sleep(0.1)
    raise RuntimeError(f"Timed out waiting for {url}: {last_err}")


def http_json(method: str, url: str, payload: dict | None = None) -> tuple[int, dict]:
    data = None
    headers = {}
    if payload is not None:
        data = json.dumps(payload).encode("utf-8")
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=5) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as err:
        body = err.read().decode("utf-8", errors="replace")
        try:
            return err.code, json.loads(body)
        except json.JSONDecodeError:
            return err.code, {"raw": body}


def stop_process(proc: subprocess.Popen) -> None:
    if proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=5)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=5)


def start_mock_server(root_dir: str, port: int, delay: float) -> subprocess.Popen:
    server_py = os.path.join(root_dir, "testsite", "server.py")
    proc = subprocess.Popen(
        [sys.executable, server_py, "--port", str(port), "--delay", str(delay)],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        cwd=root_dir,
    )
    wait_for_http(f"http://127.0.0.1:{port}/", timeout=10.0)
    return proc


def check_mock_site_health(root_dir: str, port: int) -> None:
    print("[1/4] Verifying mock site health...")
    testsite_dir = os.path.join(root_dir, "testsite")
    html_files = sorted(glob.glob(os.path.join(testsite_dir, "*.html")))
    assert len(html_files) == 37, f"Expected 37 HTML files in testsite/, found {len(html_files)}"

    for filepath in html_files:
        filename = os.path.basename(filepath)
        with urllib.request.urlopen(f"http://127.0.0.1:{port}/{filename}", timeout=5) as resp:
            assert resp.status == 200, f"{filename} returned {resp.status}"

    try:
        urllib.request.urlopen(f"http://127.0.0.1:{port}/nonexistent-page.html", timeout=5)
        raise AssertionError("Expected 404 for nonexistent-page.html")
    except urllib.error.HTTPError as err:
        assert err.code == 404, f"Expected 404, got {err.code}"
        ct = err.headers.get("Content-Type", "")
        assert "text/html" in ct, f"Expected text/html Content-Type for 404, got {ct!r}"

    try:
        urllib.request.urlopen(f"http://127.0.0.1:{port}/status-500", timeout=5)
        raise AssertionError("Expected 500 for /status-500")
    except urllib.error.HTTPError as err:
        assert err.code == 500, f"Expected 500, got {err.code}"
        ct = err.headers.get("Content-Type", "")
        assert "text/html" in ct, f"Expected text/html Content-Type for 500, got {ct!r}"
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/robots.txt", timeout=5) as resp:
        assert resp.status == 200, f"/robots.txt returned {resp.status}"
        ct = resp.headers.get("Content-Type", "")
        assert "text/plain" in ct, f"Expected text/plain Content-Type for /robots.txt, got {ct!r}"
        robots_body = resp.read().decode("utf-8")
        assert "Disallow: /robots-blocked.html" in robots_body, (
            f"Expected 'Disallow: /robots-blocked.html' in /robots.txt, got {robots_body!r}"
        )

    with urllib.request.urlopen(f"http://127.0.0.1:{port}/robots-blocked.html", timeout=5) as resp:
        assert resp.status == 200, f"/robots-blocked.html returned {resp.status}"
        ct = resp.headers.get("Content-Type", "")
        assert "text/html" in ct, f"Expected text/html Content-Type for /robots-blocked.html, got {ct!r}"

    print("  PASS: 37 HTML pages -> 200 OK, missing route -> 404 (text/html), /status-500 -> 500 (text/html), /robots.txt -> 200 (text/plain), /robots-blocked.html -> 200 (text/html)")


def check_full_cli_crawl(binary: str, port: int, work_dir: str, strict_http_errors: bool) -> None:
    print("[2/4] Running full 37-page mock site CLI crawl (4 workers)...")
    pages_dir = os.path.join(work_dir, "full_pages")
    cp_dir = os.path.join(work_dir, "full_cp")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(cp_dir, exist_ok=True)

    cmd = [
        binary,
        "-url", f"http://127.0.0.1:{port}/",
        "-workers", "4",
        "-max-pages", "100",
        "-max-depth", "6",
        "-domain-delay", "0",
        "-allow-local",
        "-dir", pages_dir,
        "-checkpoint-dir", cp_dir,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=60)
    assert res.returncode == 0, f"CLI crawl failed ({res.returncode}):\n{res.stdout}\n{res.stderr}"

    cp_path = os.path.join(cp_dir, "checkpoint.json")
    assert os.path.isfile(cp_path), "checkpoint.json was not created"
    with open(cp_path, "r", encoding="utf-8") as f:
        cp = json.load(f)

    urls = cp.get("urls", [])
    completed = [u for u in urls if u.get("status") == "completed"]
    failed = [u for u in urls if u.get("status") == "failed"]

    assert len(urls) == 42, f"Expected 42 discovered URLs, got {len(urls)}"
    assert len(completed) + len(failed) == 42, (
        f"Expected all 42 URLs terminal, got completed={len(completed)} failed={len(failed)}"
    )

    if strict_http_errors:
        assert len(completed) == 38 and len(failed) == 4, (
            f"Strict HTTP check failed: expected completed=38 failed=4, "
            f"got completed={len(completed)} failed={len(failed)}"
        )

    print(f"  PASS: discovered={len(urls)}, completed={len(completed)}, failed={len(failed)}")


def check_duplicate_detection(binary: str, port: int, work_dir: str) -> None:
    print("[3/4] Running duplicate-detection fixture E2E (4 workers)...")
    pages_dir = os.path.join(work_dir, "dup_pages")
    cp_dir = os.path.join(work_dir, "dup_cp")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(cp_dir, exist_ok=True)

    cmd = [
        binary,
        "-url", f"http://127.0.0.1:{port}/fixtures/duplicate-test/index.html",
        "-workers", "4",
        "-max-pages", "20",
        "-max-depth", "4",
        "-domain-delay", "0",
        "-allow-local",
        "-dir", pages_dir,
        "-checkpoint-dir", cp_dir,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
    assert res.returncode == 0, f"Duplicate crawl failed ({res.returncode}):\n{res.stdout}\n{res.stderr}"

    with open(os.path.join(cp_dir, "checkpoint.json"), "r", encoding="utf-8") as f:
        cp = json.load(f)

    urls = cp.get("urls", [])
    shared = [u for u in urls if u.get("normalized", "").endswith("/fixtures/duplicate-test/shared.html")]
    assert len(shared) == 1, f"Expected exactly 1 URL record for shared.html, got {len(shared)}"
    assert shared[0].get("status") == "completed", f"Expected shared.html completed, got {shared[0].get('status')}"

    saved_files = [
        u.get("saved_path") for u in shared if u.get("saved_path") and os.path.isfile(u["saved_path"])
    ]
    assert len(saved_files) == 1, f"Expected 1 saved file for shared.html, got {saved_files}"
    print("  PASS: shared.html scheduled, fetched, and persisted exactly once")


def check_strict_http_500(binary: str, port: int, work_dir: str) -> None:
    print("[3b/4] Verifying strict HTTP 500 handling (/status-500)...")
    pages_dir = os.path.join(work_dir, "http500_pages")
    cp_dir = os.path.join(work_dir, "http500_cp")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(cp_dir, exist_ok=True)

    cmd = [
        binary,
        "-url", f"http://127.0.0.1:{port}/status-500",
        "-max-pages", "1",
        "-domain-delay", "0",
        "-max-retries", "0",
        "-allow-local",
        "-dir", pages_dir,
        "-checkpoint-dir", cp_dir,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
    assert res.returncode == 0, f"HTTP 500 crawl failed ({res.returncode}):\n{res.stdout}\n{res.stderr}"

    cp_path = os.path.join(cp_dir, "checkpoint.json")
    assert os.path.isfile(cp_path), "checkpoint.json was not created for /status-500"
    with open(cp_path, "r", encoding="utf-8") as f:
        cp = json.load(f)

    urls = cp.get("urls", [])
    assert len(urls) == 1, f"Expected 1 URL record for /status-500, got {len(urls)}"
    assert urls[0].get("status") == "failed", f"Expected status='failed', got {urls[0].get('status')!r}"
    assert urls[0].get("status_code") == 500, f"Expected status_code=500, got {urls[0].get('status_code')!r}"

    saved_html = glob.glob(os.path.join(pages_dir, "**", "*.html"), recursive=True)
    assert len(saved_html) == 0, f"Expected 0 saved .html files for /status-500, found {saved_html}"
    print("  PASS: /status-500 marked failed (status_code=500) with 0 saved HTML files")


def check_robots_compliance(binary: str, port: int, work_dir: str) -> None:
    print("[3c/4] Verifying RFC 9309 robots.txt compliance (default block & -ignore-robots)...")
    cases = [
        {
            "name": "default-block",
            "extra_flags": [],
            "expected_status": "failed",
            "expected_respect_robots": True,
            "expected_robots_blocked": 1,
            "expected_saved_html": 0,
            "expected_status_code": None,
            "expected_error_prefix": "robots.txt disallowed",
        },
        {
            "name": "ignore-robots",
            "extra_flags": ["-ignore-robots"],
            "expected_status": "completed",
            "expected_respect_robots": False,
            "expected_robots_blocked": 0,
            "expected_saved_html": 1,
            "expected_status_code": 200,
            "expected_error_prefix": None,
        },
    ]

    for case in cases:
        pages_dir = os.path.join(work_dir, f"robots_{case['name']}_pages")
        cp_dir = os.path.join(work_dir, f"robots_{case['name']}_cp")
        os.makedirs(pages_dir, exist_ok=True)
        os.makedirs(cp_dir, exist_ok=True)

        cmd = [
            binary,
            "-url", f"http://127.0.0.1:{port}/robots-blocked.html",
            "-max-pages", "1",
            "-domain-delay", "0",
            "-allow-local",
            "-dir", pages_dir,
            "-checkpoint-dir", cp_dir,
            *case["extra_flags"],
        ]
        res = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
        assert res.returncode == 0, (
            f"Robots crawl ({case['name']}) failed ({res.returncode}):\n{res.stdout}\n{res.stderr}"
        )

        cp_path = os.path.join(cp_dir, "checkpoint.json")
        assert os.path.isfile(cp_path), f"checkpoint.json was not created for robots {case['name']}"
        with open(cp_path, "r", encoding="utf-8") as f:
            cp = json.load(f)

        urls = cp.get("urls", [])
        assert len(urls) == 1, f"[{case['name']}] Expected 1 URL record, got {len(urls)}"
        assert urls[0].get("status") == case["expected_status"], (
            f"[{case['name']}] Expected status={case['expected_status']!r}, got {urls[0].get('status')!r}"
        )
        if case["expected_error_prefix"] is not None:
            err_msg = urls[0].get("error_message", "")
            assert err_msg.startswith(case["expected_error_prefix"]), (
                f"[{case['name']}] Expected error_message prefix {case['expected_error_prefix']!r}, got {err_msg!r}"
            )
        if case["expected_status_code"] is not None:
            assert urls[0].get("status_code") == case["expected_status_code"], (
                f"[{case['name']}] Expected status_code={case['expected_status_code']}, got {urls[0].get('status_code')!r}"
            )

        assert cp.get("stats", {}).get("robots_blocked") == case["expected_robots_blocked"], (
            f"[{case['name']}] Expected stats.robots_blocked={case['expected_robots_blocked']}, got {cp.get('stats', {})}"
        )
        assert cp.get("config", {}).get("respectRobots") is case["expected_respect_robots"], (
            f"[{case['name']}] Expected config.respectRobots={case['expected_respect_robots']}, got {cp.get('config', {})}"
        )
        expected_line = f"Robots Blocked:  {case['expected_robots_blocked']}"
        assert expected_line in res.stdout, (
            f"[{case['name']}] Expected {expected_line!r} in CLI stdout:\n{res.stdout}"
        )

        saved_html = glob.glob(os.path.join(pages_dir, "**", "*.html"), recursive=True)
        assert len(saved_html) == case["expected_saved_html"], (
            f"[{case['name']}] Expected {case['expected_saved_html']} saved .html files, found {saved_html}"
        )

    print("  PASS: /robots-blocked.html blocked by default (robots_blocked=1, 0 files) and fetched with -ignore-robots (200, 1 file)")


def check_retry_backoff_and_429(binary: str, port: int, work_dir: str) -> None:
    print("[3d/4] Verifying retry/backoff recovery (/flaky-503) and Retry-After adherence (/rate-limited-429)...")

    # Sub-check A: /flaky-503 (503 x2 -> 200 OK)
    flaky_pages = os.path.join(work_dir, "flaky503_pages")
    flaky_cp = os.path.join(work_dir, "flaky503_cp")
    os.makedirs(flaky_pages, exist_ok=True)
    os.makedirs(flaky_cp, exist_ok=True)

    cmd_503 = [
        binary,
        "-url", f"http://127.0.0.1:{port}/flaky-503",
        "-max-pages", "1",
        "-allow-local",
        "-domain-delay", "0",
        "-max-retries", "3",
        "-dir", flaky_pages,
        "-checkpoint-dir", flaky_cp,
    ]
    res_503 = subprocess.run(cmd_503, capture_output=True, text=True, timeout=30)
    assert res_503.returncode == 0, f"/flaky-503 crawl failed ({res_503.returncode}):\n{res_503.stdout}\n{res_503.stderr}"

    cp_503_path = os.path.join(flaky_cp, "checkpoint.json")
    assert os.path.isfile(cp_503_path), "checkpoint.json was not created for /flaky-503"
    with open(cp_503_path, "r", encoding="utf-8") as f:
        cp_503 = json.load(f)

    urls_503 = cp_503.get("urls", [])
    assert len(urls_503) == 1, f"Expected 1 URL record for /flaky-503, got {len(urls_503)}"
    assert urls_503[0].get("status") == "completed", f"Expected status='completed', got {urls_503[0].get('status')!r}"
    assert urls_503[0].get("status_code") == 200, f"Expected status_code=200, got {urls_503[0].get('status_code')!r}"
    assert urls_503[0].get("retry_count") == 2, f"Expected retry_count=2, got {urls_503[0].get('retry_count')!r}"
    assert urls_503[0].get("error_message", "") == "", (
        f"Expected empty error_message after recovery, got {urls_503[0].get('error_message')!r}"
    )
    assert cp_503.get("stats", {}).get("retrying") == 0, f"Expected stats.retrying=0, got {cp_503.get('stats', {})}"
    assert cp_503.get("stats", {}).get("failed") == 0, f"Expected stats.failed=0, got {cp_503.get('stats', {})}"
    saved_503 = glob.glob(os.path.join(flaky_pages, "**", "*.html"), recursive=True)
    assert len(saved_503) == 1, f"Expected 1 saved .html file for /flaky-503, found {saved_503}"

    # Sub-check B: /rate-limited-429 (429 Retry-After: 1 -> 200 OK)
    rl_pages = os.path.join(work_dir, "rl429_pages")
    rl_cp = os.path.join(work_dir, "rl429_cp")
    os.makedirs(rl_pages, exist_ok=True)
    os.makedirs(rl_cp, exist_ok=True)

    cmd_429 = [
        binary,
        "-url", f"http://127.0.0.1:{port}/rate-limited-429",
        "-max-pages", "1",
        "-allow-local",
        "-domain-delay", "0",
        "-max-retries", "3",
        "-dir", rl_pages,
        "-checkpoint-dir", rl_cp,
    ]
    t0 = time.monotonic()
    res_429 = subprocess.run(cmd_429, capture_output=True, text=True, timeout=30)
    elapsed_429 = time.monotonic() - t0
    assert res_429.returncode == 0, f"/rate-limited-429 crawl failed ({res_429.returncode}):\n{res_429.stdout}\n{res_429.stderr}"
    assert elapsed_429 >= 0.9, f"Expected >= 0.9s elapsed for Retry-After: 1, got {elapsed_429:.3f}s"

    cp_429_path = os.path.join(rl_cp, "checkpoint.json")
    assert os.path.isfile(cp_429_path), "checkpoint.json was not created for /rate-limited-429"
    with open(cp_429_path, "r", encoding="utf-8") as f:
        cp_429 = json.load(f)

    urls_429 = cp_429.get("urls", [])
    assert len(urls_429) == 1, f"Expected 1 URL record for /rate-limited-429, got {len(urls_429)}"
    assert urls_429[0].get("status") == "completed", f"Expected status='completed', got {urls_429[0].get('status')!r}"
    assert urls_429[0].get("status_code") == 200, f"Expected status_code=200, got {urls_429[0].get('status_code')!r}"
    assert urls_429[0].get("retry_count") == 1, f"Expected retry_count=1, got {urls_429[0].get('retry_count')!r}"
    assert urls_429[0].get("error_message", "") == "", (
        f"Expected empty error_message after 429 recovery, got {urls_429[0].get('error_message')!r}"
    )
    saved_429 = glob.glob(os.path.join(rl_pages, "**", "*.html"), recursive=True)
    assert len(saved_429) == 1, f"Expected 1 saved .html file for /rate-limited-429, found {saved_429}"

    print(f"  PASS: /flaky-503 recovered (retry_count=2) and /rate-limited-429 respected Retry-After: 1 ({elapsed_429:.2f}s, retry_count=1)")


def check_domain_rate_pacing(binary: str, port: int, work_dir: str) -> None:
    print("[3e/4] Verifying multi-worker per-domain rate pacing (/paced-index.html)...")
    paced_pages = os.path.join(work_dir, "paced_pages")
    paced_cp = os.path.join(work_dir, "paced_cp")
    os.makedirs(paced_pages, exist_ok=True)
    os.makedirs(paced_cp, exist_ok=True)

    cmd = [
        binary,
        "-url", f"http://127.0.0.1:{port}/paced-index.html",
        "-workers", "4",
        "-max-pages", "5",
        "-max-depth", "1",
        "-ignore-robots",
        "-allow-local",
        "-domain-delay", "300ms",
        "-dir", paced_pages,
        "-checkpoint-dir", paced_cp,
    ]
    t0 = time.monotonic()
    res = subprocess.run(cmd, capture_output=True, text=True, timeout=30)
    elapsed = time.monotonic() - t0
    assert res.returncode == 0, f"Rate pacing crawl failed ({res.returncode}):\n{res.stdout}\n{res.stderr}"

    cp_path = os.path.join(paced_cp, "checkpoint.json")
    assert os.path.isfile(cp_path), "checkpoint.json was not created for /paced-index.html"
    with open(cp_path, "r", encoding="utf-8") as f:
        cp = json.load(f)

    urls = cp.get("urls", [])
    assert len(urls) == 5, f"Expected 5 URLs for paced crawl, got {len(urls)}"
    completed = [u for u in urls if u.get("status") == "completed"]
    assert len(completed) == 5, f"Expected all 5 URLs completed, got {len(completed)}"
    assert cp.get("config", {}).get("domainDelayMs") == 300, (
        f"Expected config.domainDelayMs=300, got {cp.get('config', {})}"
    )
    assert elapsed >= 0.50, f"Expected >= 0.50s elapsed for 5 requests with 300ms delay & burst 3, got {elapsed:.3f}s"

    print(f"  PASS: 5 pages across 4 workers paced at 300ms ({elapsed:.2f}s >= 0.50s, domainDelayMs=300)")


def check_server_pause_resume(binary: str, root_dir: str, work_dir: str) -> None:
    print("[4/4] Running server-mode Pause -> Checkpoint -> Resume E2E...")
    site_port = find_free_port()
    api_port = find_free_port()
    pages_dir = os.path.join(work_dir, "srv_pages")
    cp_dir = os.path.join(work_dir, "srv_cp")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(cp_dir, exist_ok=True)

    mock_proc = start_mock_server(root_dir, site_port, delay=0.12)
    srv_proc = subprocess.Popen(
        [
            binary,
            "-serve",
            "-host", "127.0.0.1",
            "-port", str(api_port),
            "-dir", pages_dir,
            "-checkpoint-dir", cp_dir,
            "-allow-local",
        ],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        cwd=root_dir,
    )
    try:
        base_api = f"http://127.0.0.1:{api_port}"
        wait_for_http(f"{base_api}/api/crawl/status", timeout=10.0)

        status, body = http_json("POST", f"{base_api}/api/crawl/start", {
            "url": f"http://127.0.0.1:{site_port}/",
            "workers": 2,
            "max_pages": 20,
            "max_depth": 3,
            "domain_delay_ms": 0,
        })
        assert status in (200, 202), f"Start failed ({status}): {body}"

        # Wait briefly until RUNNING
        deadline = time.monotonic() + 5.0
        state = ""
        while time.monotonic() < deadline:
            _, st = http_json("GET", f"{base_api}/api/crawl/status")
            state = st.get("data", {}).get("state", "")
            if state == "RUNNING":
                break
            time.sleep(0.05)
        assert state == "RUNNING", f"Expected RUNNING, got {state}"

        status, body = http_json("POST", f"{base_api}/api/crawl/pause")
        assert status == 200, f"Pause failed ({status}): {body}"

        status, body = http_json("POST", f"{base_api}/api/crawl/checkpoint")
        assert status == 200, f"Manual checkpoint failed ({status}): {body}"
        assert os.path.isfile(os.path.join(cp_dir, "checkpoint.json")), "Manual checkpoint missing"

        status, body = http_json("POST", f"{base_api}/api/crawl/resume")
        assert status == 200, f"Resume failed ({status}): {body}"

        deadline = time.monotonic() + 30.0
        while time.monotonic() < deadline:
            _, st = http_json("GET", f"{base_api}/api/crawl/status")
            state = st.get("data", {}).get("state", "")
            if state == "COMPLETED":
                break
            time.sleep(0.1)
        assert state == "COMPLETED", f"Expected COMPLETED after resume, got {state}"
        print("  PASS: Server Start -> Pause -> Checkpoint -> Resume -> Completed")
    finally:
        stop_process(srv_proc)
        stop_process(mock_proc)


def check_coordinator_fail_closed(binary: str, work_dir: str) -> None:
    print("[5a/5] Verifying coordinator fail-closed on non-loopback bind without token...")
    bad_port = find_free_port()
    env = os.environ.copy()
    env.pop("CRAWLSYNC_CLUSTER_TOKEN", None)
    res = subprocess.run(
        [
            binary,
            "-mode", "coordinator",
            "-host", "0.0.0.0",
            "-port", str(bad_port),
            "-dir", os.path.join(work_dir, "fc_pages"),
            "-checkpoint-dir", os.path.join(work_dir, "fc_cp"),
        ],
        capture_output=True,
        text=True,
        timeout=10,
        env=env,
    )
    combined = (res.stdout or "") + "\n" + (res.stderr or "")
    assert res.returncode != 0, (
        f"Expected coordinator on 0.0.0.0 without token to exit non-zero, got 0:\n{combined}"
    )
    assert "token" in combined.lower(), (
        f"Expected config error mentioning token, got:\n{combined}"
    )
    print("  PASS: Coordinator refused non-loopback bind without cluster token")


def check_distributed_cluster(binary: str, work_dir: str) -> None:
    check_coordinator_fail_closed(binary, work_dir)
    print("[5b/5] Running distributed cluster E2E (1 Coordinator + 2 Workers + crash reclaim)...")

    api_port = find_free_port()
    pages_dir = os.path.join(work_dir, "dist_pages")
    cp_dir = os.path.join(work_dir, "dist_cp")
    os.makedirs(pages_dir, exist_ok=True)
    os.makedirs(cp_dir, exist_ok=True)

    lock = threading.Lock()
    events: list[tuple[float, str, str, int]] = []
    slow_started = threading.Event()
    slow_release = threading.Event()
    slow_hits = 0

    paced_paths = [f"/p{i}.html" for i in range(1, 7)]
    all_expected_paths = ["/", *paced_paths, "/slow.html"]

    class TrackingHandler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args) -> None:
            return

        def _send(self, code: int, content_type: str, body_str: str) -> None:
            body = body_str.encode("utf-8")
            self.send_response(code)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Connection", "close")
            self.end_headers()
            try:
                self.wfile.write(body)
            except OSError:
                pass

        def do_GET(self) -> None:
            nonlocal slow_hits
            path = self.path.split("?", 1)[0]
            ts = time.monotonic()
            client_port = self.client_address[1] if self.client_address else 0
            is_first_slow = False

            with lock:
                events.append((ts, self.command, path, client_port))
                if path == "/slow.html":
                    slow_hits += 1
                    is_first_slow = slow_hits == 1

            self.close_connection = True

            if path == "/robots.txt":
                self._send(200, "text/plain; charset=utf-8", "User-agent: *\nAllow: /\nDisallow: /blocked.html\n")
                return

            if path == "/":
                links = "".join(f'<li><a href="{p}">{p}</a></li>' for p in [*paced_paths, "/slow.html", "/blocked.html"])
                html = f"<!DOCTYPE html><html><body><h1>Cluster Seed</h1><ul>{links}</ul></body></html>"
                self._send(200, "text/html; charset=utf-8", html)
                return

            if path == "/slow.html":
                if is_first_slow:
                    slow_started.set()
                    slow_release.wait(timeout=2.5)
                else:
                    time.sleep(0.05)
                self._send(200, "text/html; charset=utf-8", "<!DOCTYPE html><html><body><h1>Slow Page</h1></body></html>")
                return

            if path in paced_paths:
                self._send(200, "text/html; charset=utf-8", f"<!DOCTYPE html><html><body><h1>{path}</h1></body></html>")
                return

            if path == "/blocked.html":
                self._send(200, "text/html; charset=utf-8", "<!DOCTYPE html><html><body><h1>Blocked</h1></body></html>")
                return

            self._send(404, "text/html; charset=utf-8", "<!DOCTYPE html><html><body><h1>404</h1></body></html>")

    mock_server = ThreadingHTTPServer(("127.0.0.1", 0), TrackingHandler)
    site_port = mock_server.server_address[1]
    mock_thread = threading.Thread(target=mock_server.serve_forever, daemon=True)
    mock_thread.start()

    log_files: list = []
    coord_proc: subprocess.Popen | None = None
    worker_procs: dict[str, subprocess.Popen] = {}

    def open_log(name: str):
        fh = open(os.path.join(work_dir, f"{name}.log"), "w", encoding="utf-8", errors="replace")
        log_files.append(fh)
        return fh

    def read_logs() -> str:
        chunks = []
        for name in ("coordinator", "worker-1", "worker-2"):
            log_path = os.path.join(work_dir, f"{name}.log")
            if os.path.isfile(log_path):
                with open(log_path, "r", encoding="utf-8", errors="replace") as f:
                    content = f.read().strip()
                if content:
                    chunks.append(f"--- {name}.log ---\n{content[-1500:]}")
        return "\n".join(chunks)

    try:
        base_api = f"http://127.0.0.1:{api_port}"
        coord_log = open_log("coordinator")
        coord_proc = subprocess.Popen(
            [
                binary,
                "-mode", "coordinator",
                "-host", "127.0.0.1",
                "-port", str(api_port),
                "-dir", pages_dir,
                "-checkpoint-dir", cp_dir,
                "-allow-local",
                "-lease-ttl", "4s",
                "-heartbeat-interval", "1s",
                "-domain-delay", "300ms",
                "-max-retries", "1",
            ],
            stdout=coord_log,
            stderr=subprocess.STDOUT,
        )
        wait_for_http(f"{base_api}/api/cluster/status", timeout=10.0)

        for wid in ("worker-1", "worker-2"):
            wlog = open_log(wid)
            worker_procs[wid] = subprocess.Popen(
                [
                    binary,
                    "-mode", "worker",
                    "-coordinator", base_api,
                    "-worker-id", wid,
                    "-workers", "2",
                    "-allow-local",
                ],
                stdout=wlog,
                stderr=subprocess.STDOUT,
            )

        # Wait until both workers register as online
        deadline = time.monotonic() + 10.0
        cluster_data = {}
        while time.monotonic() < deadline:
            code, resp = http_json("GET", f"{base_api}/api/cluster/status")
            if code == 200:
                cluster_data = resp.get("data", {})
                if cluster_data.get("mode") == "coordinator" and cluster_data.get("online_workers") == 2:
                    break
            time.sleep(0.1)
        assert cluster_data.get("online_workers") == 2, (
            f"Expected 2 online workers, got {cluster_data}\n{read_logs()}"
        )

        # Start distributed crawl
        status, body = http_json("POST", f"{base_api}/api/crawl/start", {
            "url": f"http://127.0.0.1:{site_port}/",
            "workers": 4,
            "max_pages": 20,
            "max_depth": 2,
            "domain_delay_ms": 300,
        })
        assert status in (200, 202), f"Distributed crawl start failed ({status}): {body}\n{read_logs()}"

        # Wait until /slow.html arrives at the mock server
        assert slow_started.wait(timeout=15.0), f"Timed out waiting for /slow.html request\n{read_logs()}"

        # Deterministically select a worker with active_leases > 0 and kill it mid-crawl
        victim_id = None
        pick_deadline = time.monotonic() + 2.0
        while time.monotonic() < pick_deadline and victim_id is None:
            code, resp = http_json("GET", f"{base_api}/api/cluster/status")
            if code == 200:
                workers = resp.get("data", {}).get("workers", [])
                active_workers = [w for w in workers if w.get("active_leases", 0) > 0 and w.get("worker_id") in worker_procs]
                if active_workers:
                    active_workers.sort(key=lambda w: w.get("active_leases", 0), reverse=True)
                    victim_id = active_workers[0]["worker_id"]
                    break
            time.sleep(0.05)
        assert victim_id is not None, f"Failed to find a worker with active_leases > 0 while /slow.html in flight\n{read_logs()}"

        victim_proc = worker_procs[victim_id]
        victim_proc.kill()
        victim_proc.wait(timeout=5)
        slow_release.set()

        # Wait for surviving worker to finish crawl cleanly after lease reclaim
        finish_deadline = time.monotonic() + 30.0
        crawl_state = ""
        while time.monotonic() < finish_deadline:
            code, st = http_json("GET", f"{base_api}/api/crawl/status")
            if code == 200:
                crawl_state = st.get("data", {}).get("state", "")
                if crawl_state == "COMPLETED":
                    break
            time.sleep(0.15)
        assert crawl_state == "COMPLETED", (
            f"Expected COMPLETED after killing {victim_id}, got {crawl_state!r}\n{read_logs()}"
        )

        # Fetch final cluster status and URL list
        code, final_cluster_resp = http_json("GET", f"{base_api}/api/cluster/status")
        assert code == 200, f"GET /api/cluster/status failed ({code}): {final_cluster_resp}"
        final_cluster = final_cluster_resp.get("data", {})
        reclaimed = final_cluster.get("reclaimed_leases", 0)
        assert reclaimed >= 1, (
            f"Expected reclaimed_leases >= 1 after killing {victim_id}, got {final_cluster}\n{read_logs()}"
        )

        with lock:
            recorded = list(events)

        robots_reqs = [e for e in recorded if e[2] == "/robots.txt"]
        blocked_reqs = [e for e in recorded if e[2] == "/blocked.html"]
        page_reqs = [e for e in recorded if e[2] in all_expected_paths]

        assert len(robots_reqs) == 1, f"Expected exactly 1 /robots.txt request, got {len(robots_reqs)}"
        assert len(blocked_reqs) == 0, f"Expected 0 /blocked.html requests, got {len(blocked_reqs)}"

        # Check zero duplicate completed URLs in checkpoint.json
        cp_path = os.path.join(cp_dir, "checkpoint.json")
        assert os.path.isfile(cp_path), f"Expected checkpoint.json at {cp_path}"
        with open(cp_path, "r", encoding="utf-8") as f:
            cp = json.load(f)

        cp_urls = cp.get("urls", [])
        norm_urls = [u.get("normalized", "") for u in cp_urls]
        assert len(norm_urls) == len(set(norm_urls)), f"Duplicate normalized URLs found in checkpoint: {norm_urls}"

        completed_paths = {
            (u.get("normalized", "").split(f":{site_port}", 1)[-1] or "/")
            for u in cp_urls
            if u.get("status") == "completed"
        }
        missing_pages = [p for p in all_expected_paths if p not in completed_paths]
        assert not missing_pages, f"Expected all pages completed, missing={missing_pages}, completed={sorted(completed_paths)}"

        # Verify no un-reclaimed page was fetched more than once
        counts: dict[str, int] = {}
        for _, _, p, _ in page_reqs:
            counts[p] = counts.get(p, 0) + 1
        extra_fetches = sum(max(0, c - 1) for c in counts.values())
        assert extra_fetches <= reclaimed, (
            f"Unexpected duplicate fetches beyond reclaimed leases: extra_fetches={extra_fetches}, "
            f"reclaimed={reclaimed}, counts={counts}"
        )

        # Multi-worker per-domain pacing across >= 6 paced URLs (8 total non-robots pages, burst=3, delay=300ms)
        page_timestamps = sorted(e[0] for e in page_reqs)
        elapsed_span = page_timestamps[-1] - page_timestamps[0]
        assert elapsed_span >= 0.80, (
            f"Expected multi-worker pacing span >= 0.80s for {len(all_expected_paths)} pages at 300ms delay, "
            f"got {elapsed_span:.3f}s"
        )

        print(
            f"  PASS: 1x /robots.txt, 0x /blocked.html, 0 duplicate records "
            f"(extra_fetches={extra_fetches}, reclaimed_leases={reclaimed}), "
            f"pacing_span={elapsed_span:.2f}s >= 0.80s, killed={victim_id} -> COMPLETED"
        )
    finally:
        slow_release.set()
        for proc in worker_procs.values():
            stop_process(proc)
        if coord_proc is not None:
            stop_process(coord_proc)
        mock_server.shutdown()
        mock_server.server_close()
        mock_thread.join(timeout=5)
        for fh in log_files:
            try:
                fh.close()
            except OSError:
                pass


def main() -> int:
    parser = argparse.ArgumentParser(description="Run CrawlSync mock-site E2E suite")
    parser.add_argument(
        "--strict-http-errors",
        action="store_true",
        help="Require HTTP 4xx/5xx responses to be marked failed (Phase 1+)",
    )
    args = parser.parse_args()

    root_dir = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
    work_dir = tempfile.mkdtemp(prefix="crawlsync_e2e_")
    binary_name = "crawlsync.exe" if os.name == "nt" else "crawlsync"
    binary_path = os.path.join(work_dir, binary_name)

    try:
        print("Building crawlsync binary...")
        build = subprocess.run(
            ["go", "build", "-o", binary_path, "./cmd/crawlsync"],
            cwd=root_dir,
            capture_output=True,
            text=True,
        )
        assert build.returncode == 0, f"go build failed:\n{build.stdout}\n{build.stderr}"

        port = find_free_port()
        mock_proc = start_mock_server(root_dir, port, delay=0.0)
        try:
            check_mock_site_health(root_dir, port)
            check_full_cli_crawl(binary_path, port, work_dir, args.strict_http_errors)
            check_duplicate_detection(binary_path, port, work_dir)
            if args.strict_http_errors:
                check_strict_http_500(binary_path, port, work_dir)
            check_robots_compliance(binary_path, port, work_dir)
            check_retry_backoff_and_429(binary_path, port, work_dir)
            check_domain_rate_pacing(binary_path, port, work_dir)
        finally:
            stop_process(mock_proc)

        check_server_pause_resume(binary_path, root_dir, work_dir)
        check_distributed_cluster(binary_path, work_dir)
        print("\nALL MOCK-SITE & DISTRIBUTED E2E CHECKS PASSED.")
        return 0
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
