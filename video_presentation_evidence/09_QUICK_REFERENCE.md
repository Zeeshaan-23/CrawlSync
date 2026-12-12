# 09. Presentation Quick Reference Cheat Sheet
> **Keep this one-page sheet open beside your recording monitor or on a tablet.**  
> **All key numbers, files, and commands at a single glance.**

---

## 1. Key Numbers to Speak
- **Total Benchmark Runs:** **48 runs** (8 configurations $\times$ 5 measured runs + 8 warm-up).
- **Peak Speedup:** **$5.62\times$** on 8 workers under 100ms latency ($70.3\%$ efficiency).
- **Amdahl's Parallel Fraction:** **$p = 0.940$ (94.0%)** at 100ms delay; **$p = 0.906$ (90.6%)** at 20ms delay.
- **Throughput Scaling:** **$2.44 \to 13.71\text{ pages/sec}$** (100ms); **$10.59 \to 51.48\text{ pages/sec}$** (20ms).
- **Automated Tests:** **15 test files**, **129 top-level tests**, **31 subtests**, **160 total executions**, **0 data races** (`-race`).
- **Duplicate Detection Test:** 4 hyperlink references in fixture $\to$ **1 HTTP request** $\to$ **1 file on disk** (3 duplicates dropped atomically).
- **Development Scope:** **10 phases**, **60 turns**, **16 Git commits**, **6 parallel research subagents**.
- **The URL Discrepancy:** **38 completed HTTP requests** vs. **37 physical files on disk** (due to `/` vs `/index.html` canonical path semantics).

---

## 2. File Navigation Cheat Sheet

| Time | Script Topic | File to Show on Screen | Key Section or Line Number |
| :---: | :--- | :--- | :--- |
| **00:00** | Motivation & Constraints | `video_presentation_evidence/01_PROJECT_OVERVIEW.md` | Sections 1 & 2 (No external DBs, Standard Library) |
| **01:15** | Phased Development | `video_presentation_evidence/02_PROJECT_TIMELINE.md` | Phases 1–10 Table & Commit History |
| **02:15** | Multi-Tool Workflow | `video_presentation_evidence/06_AI_WORKFLOW.md` | 3-Tier Workflow Diagram & `PROJECT_CONTEXT.md` |
| **03:30** | 6 Research Subagents | `video_presentation_evidence/03_AGENT_ORCHESTRATION.md` | Subagent Roster Table with CIDs & Roles |
| **04:45** | Challenge 1: Shutdown Race | `internal/controller/controller.go` | **Lines 295–312** (Two-stage draining loop) |
| **05:40** | Challenge 2: Pause Gating | `internal/controller/controller.go` | **Lines 282–287 & 350** (`sendChan = nil` gating) |
| **06:35** | Challenge 3: 37 vs 38 URLs | `video_presentation_evidence/04_ENGINEERING_CHALLENGES.md` | Challenge 3 (`/` vs `/index.html` explanation) |
| **07:30** | Live Demo (or Screenshots) | Browser (`http://localhost:8080`) or `screenshots/` | Start $\to$ Pause $\to$ Resume $\to$ Crash Recovery |
| **09:30** | Benchmarks & Amdahl | `video_presentation_evidence/05_RESULTS_AND_BENCHMARKS.md` | Table B1–B8, Speedup, 160 Tests, Race Detector |
| **10:30** | The 20X Scaling Vision | `video_presentation_evidence/07_20X_WORKFLOW.md` | 4 Pillars Flowchart & Governance Role |
| **11:30** | Conclusion | `video_presentation_evidence/01_PROJECT_OVERVIEW.md` | Wrap-up & Core Takeaway |

---

## 3. Demo Terminal Commands (In Execution Order)

```bash
# Terminal 1: Launch Local Synthetic Test Server
python testsite/server.py --port 9000

# Terminal 2: Launch CrawlSync Dashboard Server
go run cmd/crawler/main.go --serve --port 8080

# Browser: Open Dashboard
http://localhost:8080

# Terminal 2 (Recovery Test): Kill process with Ctrl+C, then restart with resume:
go run cmd/crawler/main.go --serve --port 8080 --resume

# Terminal 3 (Race Test): Prove zero data races
go test -v -race ./internal/urlmanager/
```

---

## 4. Key Terminology (To Sound Sharp in Presentation)
- **Do NOT say:** "Two-Phase Commit (2PC)", "Chandy-Lamport", "Distributed Consensus", "0% CPU".
- **DO say:** "Single-owner controller", "CSP channel multiplexing", "Dynamic `nil`-channel select gating", "Atomic test-and-set", "Atomic file staging via `.tmp`, `f.Sync()`, and `os.Rename`", "Amdahl's Law empirical parallel fraction ($p = 0.94$)", "ThreadSanitizer data race detection".
