# 02. Chronological Project Timeline & Role Division
> **Presentation Slide / On-Screen Reference**  
> **Evolution:** 10 Phases across 60 Conversation Turns and 16 Git Commits on `main`  
> **Core Theme:** Human Architect & Reviewer + AI Implementation & Auditor  

---

## 1. Development Phases Summary Table

| Phase | Git Commits & Range | Subsystem Built | Antigravity AI Responsibility | Human Decision & Architectural Correction |
| :--- | :--- | :--- | :--- | :--- |
| **Phase 1–3: Core Primitives** | `9b5cd39` $\to$ `36c4f0b`<br>*(Turns 1–7)* | URL Normalization, `URLManager`, Fetcher, HTML Parser, Worker goroutines. | Implemented RFC 3986 canonicalization, HTTP fetcher, and worker loops. | **Enforced standard library only:** Rejected external HTTP/HTML packages; mandated unbuffered channels for strict worker rendezvous. |
| **Phase 4: Orchestration** | `f81ef4d` $\to$ `e9662e2`<br>*(Turns 8–12)* | Central `Controller` event loop, channel lifecycle, job dispatch, shutdown signals. | Drafted `select` loop and `sync.WaitGroup` worker shutdown logic. | **Caught Critical Shutdown Race:** AI closed channels while workers were in-flight, dropping results. Directed two-stage result-draining loop. |
| **Phase 5: State Persistence** | `3f68d6f` $\to$ `a5f84d6`<br>*(Turns 13–20)* | Atomic Checkpoint serialization (`.tmp` $\to$ `Sync()` $\to$ `Rename`), crash recovery, pause/resume. | Wrote checkpoint serializer and JSON state recovery logic. | **Rejected Busy-Waiting in Pause:** Demanded mathematical proof of 0 CPU waste; directed implementation of dynamic `nil`-channel select gating. |
| **Phase 6–7: API & UI** | `16d610b` $\to$ `a67512d`<br>*(Turns 21–28)* | REST API endpoints (`/api/start`, `/pause`, `/status`), responsive HTML5 dashboard. | Built HTTP handlers, embedded UI templates, and polling scripts. | **Identified Service Mutex Deadlock Hazard:** AI held controller lock during blocking start operations. Decoupled HTTP mutex from controller channels. |
| **Phase 8: Test Hardening** | `e0d9709` $\to$ `7897c86`<br>*(Turns 29–48)* | Expanded test suite (160 executions), ThreadSanitizer race verification, ground-truth audit. | Generated test cases, ran `-race` tests, spawned 6 parallel subagents for `REPORT_FACTS.md`. | **Directed Subagent Audit:** Required ground-truth verification of all AST files before running empirical benchmarks. |
| **Phase 9: Empirical Benchmarks** | `156fcba` $\to$ `c3df7d2`<br>*(Turns 49–54)* | 48 automated benchmark runs ($W \in \{1,2,4,8\}$, 20ms & 100ms delays), CSV metric extraction. | Executed automated runs, calculated durations and throughput across configurations. | **Caught 37 vs. 38 URL Anomaly:** Discovered throughput table calculated 38 pages on 37-page fixture. Traced to `/` vs `/index.html` duplicate path semantics. |
| **Phase 10: Academic Cleansing** | `a7f8977` $\to$ `c1381ec`<br>*(Turns 55–60)* | 14-chapter academic report, dedicated duplicate detection fixture, clean Git state. | Drafted formal report text, diagrams, and theoretical sections. | **Purged AI Hallucinations:** Eradicated false claims of "Two-Phase Commit", "Chandy-Lamport", and "0% CPU". Enforced rigorous OS terminology. |

---

## 2. Key Handoffs in the Workflow

```
[ ChatGPT (o1/4o) ]
  • Explored OS syllabus concepts
  • Defined core requirements & boundaries
       │
       ▼
[ Claude (Sonnet 3.5) ]
  • Drafted detailed architecture contract
  • Codified PROJECT_CONTEXT.md
       │
       ▼
[ Antigravity (DeepMind Agent) ]
  • Cloned repo & initiated filesystem tool execution
  • Implemented Go packages phase-by-phase
  • Ran tests, CLI benchmarks, and subagent audits
       │
       ▼
[ Human Architectural Review ]
  • Checked race conditions & lock boundaries
  • Caught logic bugs (shutdown race, pause busy-wait, URL mismatch)
  • Commanded fixes & verified Git commits
```

---

## 3. Spoken Summary (What to Say While Showing This)
> *"Developing CrawlSync was not a single prompt generation. It was a structured 10-phase engineering journey across 60 turns. I established strict phases: first the concurrent primitives, then the controller loop, state persistence, the API dashboard, and finally automated benchmarking and academic verification.  
> Crucially, Antigravity handled the implementation velocity and test executions, but every critical architectural decision, synchronization fix, and race condition check came from my active code review."*
