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
import time
import urllib.error
import urllib.request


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
        print("\nALL MOCK-SITE E2E CHECKS PASSED.")
        return 0
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
