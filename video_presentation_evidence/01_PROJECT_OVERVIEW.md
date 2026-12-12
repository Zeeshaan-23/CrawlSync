# 01. CrawlSync — Project Overview & Architecture
> **Presentation Slide / On-Screen Reference**  
> **Course:** Operating Systems (Semester 5 End-Term Project)  
> **Repository:** `d:\College\Sem 5\CrawlSync` (Clean Git commit `c1381ec`)  

---

## 1. Project Goal & Motivation
CrawlSync is a high-performance, concurrency-safe web crawler developed in **Go** to demonstrate core Operating Systems principles in an I/O-intensive network application:
- **Thread Synchronization & Mutual Exclusion:** Coordinating concurrent workers without race conditions.
- **Deadlock-Free State Control:** Real-time, non-blocking **Pause**, **Resume**, and **Graceful Teardown**.
- **Crash Durability & Atomicity:** Guaranteeing that mid-crawl power loss or aborts leave uncorrupted state on disk, allowing seamless resume without re-downloading finished pages.
- **Atomic Duplicate Detection:** Ensuring that identical URLs discovered simultaneously by multiple workers are downloaded **exactly once**.

---

## 2. Core Non-Negotiable Constraints
To ensure complete academic defensibility during oral examination (*viva*), strict constraints were set from Day 1:
1. **Zero External Databases:** No Redis, SQLite, MongoDB, PostgreSQL, or message brokers. All coordination and state persistence are built purely with the **Go standard library** (`net/http`, `sync`, `os`).
2. **Viva-Explainable Code:** Every mutex, channel communication, and file system call maps directly to fundamental OS synchronization and storage concepts.
3. **Fail-Safe Checkpointing:** Checkpoints must be atomically committed to disk (`.tmp` staging $\to$ `file.Sync()` $\to$ atomic rename).
4. **Explicit Scope Boundaries:** GAP-1 (crawling error responses with HTML bodies) was deliberately placed out of scope to focus 100% on concurrency, scheduling, and crash recovery.

---

## 3. High-Level Architecture

```
                          ┌──────────────────────────────────────┐
                          │     REST API & Web Dashboard         │
                          │   (/api/start, /pause, /status)      │
                          └──────────────────┬───────────────────┘
                                             │ Channel Signals
                                             ▼
┌────────────────────────────────────────────────────────────────────────────────────────┐
│                                 CRAWLER CONTROLLER                                     │
│                                                                                        │
│   ┌───────────────────────────┐                 ┌──────────────────────────────────┐   │
│   │        URLManager         │                 │      Checkpoint & Recovery       │   │
│   │ ───────────────────────── │                 │ ──────────────────────────────── │   │
│   │ • Atomic TrySchedule()    │                 │ • Atomic Temp File Staging       │   │
│   │ • RFC 3986 Normalization  │                 │ • fsync Directory Commits        │   │
│   │ • In-Memory Deduplication │                 │ • Fallback Checkpoint Rotation   │   │
│   └─────────────▲─────────────┘                 └────────────────▲─────────────────┘   │
│                 │                                                │                     │
│                 │ Push Discovered URLs                           │ Periodic Sync       │
│                 │                                                │                     │
│   ┌─────────────┴────────────────────────────────────────────────┴─────────────────┐   │
│   │                     Central Event Loop (Select Multiplexing)                  │   │
│   │                     • Dynamic nil-channel dispatch gating                     │   │
│   │                     • Safe Result Draining & WaitGroup Teardown               │   │
│   └───────────────────────┬──────────────────────────────▲────────────────────────┘   │
│                           │                              │                             │
└───────────────────────────┼──────────────────────────────┼─────────────────────────────┘
                 Dispatch   │ Jobs                         │ Crawl Results
                 (Unbuffered│ Channel)                     │ (Buffered Channel)
                            ▼                              │
            ┌──────────────────────────────────────────────┴────────────────┐
            │                     WORKER POOL (1 .. W)                      │
            │                                                               │
            │   ┌───────────────┐   ┌───────────────┐   ┌───────────────┐   │
            │   │ Worker 1 (G1) │   │ Worker 2 (G2) │   │ Worker W (GW) │   │
            │   │ ───────────── │   │ ───────────── │   │ ───────────── │   │
            │   │ HTTP Fetcher  │   │ HTTP Fetcher  │   │ HTTP Fetcher  │   │
            │   │ HTML Parser   │   │ HTML Parser   │   │ HTML Parser   │   │
            │   │ Link Extractor│   │ Link Extractor│   │ Link Extractor│   │
            │   └───────────────┘   └───────────────┘   └───────────────┘   │
            └───────────────────────────────────────────────────────────────┘
```

---

## 4. Key Subsystems

| Subsystem | Package / File | Core OS Concept Implemented |
| :--- | :--- | :--- |
| **Central Controller** | [`internal/controller/controller.go`](file:///d:/College/Sem%205/CrawlSync/internal/controller/controller.go) | **Single-Owner Actor Pattern & CSP:** Central event multiplexer managing job queues, worker dispatch, and non-blocking pause via `nil`-channel select gating. |
| **Worker Pool** | [`internal/controller/worker.go`](file:///d:/College/Sem%205/CrawlSync/internal/controller/worker.go) | **M:N Threading:** Lightweight goroutines executing unbuffered channel rendezvous to receive crawl tasks and emit parsed results. |
| **URL Manager** | [`internal/urlmanager/manager.go`](file:///d:/College/Sem%205/CrawlSync/internal/urlmanager/manager.go) | **Atomic Test-and-Set:** Mutex-protected hash set ensuring TOCTOU-free deduplication and RFC 3986 URL canonicalization. |
| **Checkpoint & Recovery** | [`internal/state/checkpoint.go`](file:///d:/College/Sem%205/CrawlSync/internal/state/checkpoint.go) | **Atomic File Replacement & Durability:** Staging JSON writes in `.tmp`, executing kernel `f.Sync()`, and performing atomic `os.Rename` with `.bak` fallback. |
| **REST Server & Dashboard** | [`internal/server/`](file:///d:/College/Sem%205/CrawlSync/internal/server/) | **User Instrumentation:** Single-page dashboard embedded into binary using Go `embed`, providing real-time controls and status polling. |
