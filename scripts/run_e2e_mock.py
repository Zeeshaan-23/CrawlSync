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
    print("  PASS: 37 HTML pages -> 200 OK, missing route -> 404 (text/html), /status-500 -> 500 (text/html)")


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
        finally:
            stop_process(mock_proc)

        check_server_pause_resume(binary_path, root_dir, work_dir)
        print("\nALL MOCK-SITE E2E CHECKS PASSED.")
        return 0
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


if __name__ == "__main__":
    sys.exit(main())
