# 08. Screen-Recording Master Run Sheet (10–12 Minutes)
> **THIS IS YOUR PRIMARY RECORDING COMPANION.**  
> **Rule:** Never navigate the original 60-turn conversation during the video. Follow this script sequentially. Everything is accessible directly within this folder or the clean codebase.

---

## Pre-Recording Checklist (Complete 2 Minutes Before Hitting Record)
1. **Terminal 1 (Test Server):** Open PowerShell in project root (`d:\College\Sem 5\CrawlSync`), ready with command:  
   `python testsite/server.py --port 9000` *(Do not run yet)*
2. **Terminal 2 (CrawlSync Runner):** Open PowerShell in project root, ready with command:  
   `go run cmd/crawler/main.go --serve --port 8080` *(Do not run yet)*
3. **Terminal 3 (Test Runner):** Open PowerShell in project root, ready with command:  
   `go test -v -race ./internal/urlmanager/` *(Do not run yet)*
4. **Browser:** Chrome open with bookmarks/tabs ready for:  
   - Tab 1: `http://localhost:8080` (Dashboard — will connect once crawler runs)
5. **VS Code / Editor:** Open workspace `d:\College\Sem 5\CrawlSync` with files open in tabs:
   - `video_presentation_evidence/01_PROJECT_OVERVIEW.md`
   - `video_presentation_evidence/02_PROJECT_TIMELINE.md`
   - `video_presentation_evidence/03_AGENT_ORCHESTRATION.md`
   - `video_presentation_evidence/04_ENGINEERING_CHALLENGES.md`
   - `video_presentation_evidence/05_RESULTS_AND_BENCHMARKS.md`
   - `video_presentation_evidence/06_AI_WORKFLOW.md`
   - `video_presentation_evidence/07_20X_WORKFLOW.md`
   - `internal/controller/controller.go` (navigate to line 280)
   - `internal/urlmanager/manager.go` (navigate to line 92)

---

## Segment-by-Segment Run Sheet

### Segment 1: Motivation, Requirements & Constraints (00:00 – 01:15)
- **Target Duration:** 1 min 15 sec
- **Application:** VS Code / Markdown Preview
- **File to Open:** `video_presentation_evidence/01_PROJECT_OVERVIEW.md`
- **What is Visible:** Section 1 ("Project Goal & Motivation") and Section 2 ("Core Constraints").
- **What to Say (Spoken Script):**
  > *"Hi everyone. Today I'm presenting our Semester 5 Operating Systems project, CrawlSync, and specifically how I engineered it using a multi-agent AI development workflow.  
  > Web crawling is an I/O-heavy problem that demands concurrency. But concurrency brings classic OS challenges: race conditions, deadlocks during pause and resume, and work duplication if the process crashes.  
  > From Day 1, I established strict non-negotiable rules: zero external databases like Redis or SQLite. Every lock, channel select, and atomic file operation had to be built purely from the Go standard library so that every line of code is completely explainable during our viva."*
- **Transition:** Switch tab to `02_PROJECT_TIMELINE.md`.

---

### Segment 2: Planning & Phased Development Timeline (01:15 – 02:15)
- **Target Duration:** 1 min 00 sec
- **Application:** VS Code / Markdown Preview
- **File to Open:** `video_presentation_evidence/02_PROJECT_TIMELINE.md`
- **What is Visible:** Section 1 (Table of Phases 1 to 10).
- **What to Say (Spoken Script):**
  > *"Rather than attempting to generate the entire crawler in a single prompt, I structured development into ten disciplined phases across 60 turns and 16 Git commits.  
  > We built the core primitives first: URL normalization and the thread-safe URLManager. Next, the central controller and worker pool, followed by atomic checkpointing and crash recovery. Once the engine was robust, we added the REST API and embedded dashboard, before concluding with empirical benchmarking and test suite hardening.  
  > The key pattern throughout was role division: AI gave us implementation velocity, but every critical architectural decision and bug catch was driven by human review."*
- **Transition:** Switch tab to `06_AI_WORKFLOW.md`.

---

### Segment 3: Multi-Tool AI Workflow & Context Architecture (02:15 – 03:30)
- **Target Duration:** 1 min 15 sec
- **Application:** VS Code / Markdown Preview
- **File to Open:** `video_presentation_evidence/06_AI_WORKFLOW.md`  
  *(Briefly split screen or switch tab to [`PROJECT_CONTEXT.md`](file:///d:/College/Sem%205/CrawlSync/PROJECT_CONTEXT.md))*
- **What is Visible:** The 3-tier diagram (ChatGPT $\to$ Claude $\to$ Antigravity) and `PROJECT_CONTEXT.md` rules.
- **What to Say (Spoken Script):**
  > *"To execute this, I didn't rely on just one AI model. I used a three-tier toolchain.  
  > I used ChatGPT for initial scoping and syllabus mapping. I used Claude Sonnet as the Systems Architect to design our CSP concurrency model and write our master contract: PROJECT_CONTEXT.md.  
  > Then, I used Antigravity—Google DeepMind's agent—as the lead implementation engine inside the workspace. Antigravity had direct access to the terminal, filesystem, and Go compiler.  
  > Crucially, PROJECT_CONTEXT.md served as our immutable truth anchor. By prefixing every prompt with 'Follow PROJECT_CONTEXT.md', we completely prevented context drift across 60 turns."*
- **Transition:** Switch tab to `03_AGENT_ORCHESTRATION.md`.

---

### Segment 4: Agent Orchestration — The 6 Parallel Subagents (03:30 – 04:45)
- **Target Duration:** 1 min 15 sec
- **Application:** VS Code / Markdown Preview
- **File to Open:** `video_presentation_evidence/03_AGENT_ORCHESTRATION.md`
- **What is Visible:** Section 2 ("The 6 Parallel Subagents Roster" table with CIDs).
- **What to Say (Spoken Script):**
  > *"The most sophisticated agentic pattern occurred in Phase 8. Before benchmarking, we needed a complete, ground-truth inventory of the codebase for our technical facts report.  
  > Instead of having a single agent read 20 files sequentially—which causes context bloat and hallucinations—Antigravity fanned out six parallel research subagents in isolated contexts.  
  > As you see here: Subagent 1 audited our controller channels; Subagent 2 inspected URLManager mutexes; Subagent 3 checked atomic checkpointing; Subagents 4, 5, and 6 verified the API layer, test suite counts, and project constraints.  
  > They ran in parallel, returned verified line numbers in under 90 seconds, and the parent agent synthesized them. This delivered speed without polluting memory."*
- **Transition:** Switch tab to `04_ENGINEERING_CHALLENGES.md`.

---

### Segment 5: Three Critical Engineering Challenges (04:45 – 07:30)
- **Target Duration:** 2 min 45 sec total (~55 sec per challenge)
- **Application:** Split Screen: `04_ENGINEERING_CHALLENGES.md` on Left, Source Code on Right.

#### Story 5.1: The Shutdown Result-Draining Race (04:45 – 05:40)
- **Navigate to File:** [`internal/controller/controller.go#L295-L312`](file:///d:/College/Sem%205/CrawlSync/internal/controller/controller.go#L295-L312)
- **What is Visible:** The `select { case <-ctx.Done(): ... for select { case res := <-resultsChan: ... } }` block.
- **What to Say:**
  > *"Now let's examine three real engineering moments where human oversight was essential.  
  > First, the shutdown race condition. Antigravity initially closed the jobs channel and called WaitGroup Wait. But workers finishing their last fetch were pushing crawl results into resultsChan. Because the controller loop had stopped, those results were orphaned, and links were lost.  
  > I caught this in review and directed the fix: we added a dedicated draining loop right after WaitGroup Wait to exhaust the results buffer and update the URL manager before serializing the final checkpoint."*

#### Story 5.2: Non-Blocking Pause via Nil-Channel Gating (05:40 – 06:35)
- **Navigate to File:** [`internal/controller/controller.go#L282-L287`](file:///d:/College/Sem%205/CrawlSync/internal/controller/controller.go#L282-L287) and line 350.
- **What is Visible:** `var sendChan chan Job; if !paused ... sendChan = jobsChan` and `select { case sendChan <- nextJob: ... }`.
- **What to Say:**
  > *"Second, the pause mechanism. The AI's initial instinct was a loop checking a boolean flag with time.Sleep(). In an OS project, that's unacceptable busy-waiting.  
  > I demanded a zero-CPU solution. We implemented Go's idiomatic nil-channel select gating. In Go, sending to a nil channel is never selected. When paused, sendChan evaluates to nil, and the runtime scheduler parks the controller goroutine with zero CPU cycles consumed until an unpause command arrives."*

#### Story 5.3: The 37 vs. 38 URL Benchmark Anomaly (06:35 – 07:30)
- **Navigate to:** `video_presentation_evidence/04_ENGINEERING_CHALLENGES.md#challenge-3-the-37-vs-38-url-benchmark-anomaly`
- **What is Visible:** The explanation of `/` vs `/index.html` URL path semantics.
- **What to Say:**
  > *"Third, during our 48 automated benchmark runs, the test website had 37 HTML files, but the calculated throughput reported 38 completed pages.  
  > Rather than dismissing it, I forced an audit. We discovered that the crawler was seeded with root slash, while internal links pointed to slash index.html. By RFC 3986, these are separate URLs, so the crawler made 38 HTTP requests. But on disk, they saved to the same file. Catching this ensured our throughput numbers accurately reflect network I/O, not disk artifacts."*
- **Transition:** Switch to Browser / Running System Demo.

---

### Segment 6: What We Built & Live System Demonstration (07:30 – 09:30)
- **Target Duration:** 2 min 00 sec
- **Application:** Terminal 1, Terminal 2, and Browser (`http://localhost:8080`)
- **Step-by-Step Execution:**
  1. **Terminal 1:** Run `python testsite/server.py --port 9000` *(Server starts)*
  2. **Terminal 2:** Run `go run cmd/crawler/main.go --serve --port 8080` *(Server starts on 8080)*
  3. **Browser:** Switch to `http://localhost:8080` *(Show CrawlSync Dashboard)*
  4. **Action:** Enter Seed URL `http://127.0.0.1:9000/`, set Workers = 4, click **Start Crawl**.
  5. **Action:** Watch URL counter and queue progress.
  6. **Action:** Click **Pause** button! Point to screen: status changes to *Paused*, active workers drop, queue halts.
  7. **Action:** Click **Resume** button! Crawl resumes instantly.
  8. **Action (Crash Recovery Demo):** In Terminal 2, hit `Ctrl+C` to kill the process. Show checkpoint saved in logs.
  9. **Action:** Relaunch in Terminal 2: `go run cmd/crawler/main.go --serve --port 8080 --resume`. Show crawler restoring completed URLs from `checkpoint.json` without re-downloading!
- **What to Say (Spoken Script):**
  > *"Here is the running system. We have our embedded dashboard communicating with the Go backend over REST endpoints.  
  > When I click Start, the controller dispatches jobs across 4 concurrent worker goroutines. Notice the throughput meter.  
  > Now I'll hit Pause. The workers halt immediately via nil-channel gating with zero busy-waiting.  
  > I hit Resume, and execution continues smoothly.  
  > Now watch this crash recovery: I terminate the process mid-crawl with Ctrl+C. The controller catches the signal and commits an atomic checkpoint to disk. When I restart with the resume flag, CrawlSync loads the snapshot, verifies its integrity, and continues without downloading previously completed pages."*
- **Transition:** Switch tab to `video_presentation_evidence/05_RESULTS_AND_BENCHMARKS.md`.

---

### Segment 7: Benchmark Results, Amdahl's Law & Race Testing (09:30 – 10:30)
- **Target Duration:** 1 min 00 sec
- **Application:** VS Code / Markdown Preview
- **File to Open:** `video_presentation_evidence/05_RESULTS_AND_BENCHMARKS.md`
- **What is Visible:** Section 1 (Table B1–B8) and Section 3 (Test Suite Rigor).
- **What to Say (Spoken Script):**
  > *"To validate performance, we executed 48 benchmark runs across 8 configurations.  
  > As you can see in this table, under 100 milliseconds latency, moving from 1 to 8 workers increased throughput from 2.44 to 13.71 pages per second—a 5.62x speedup.  
  > We fitted this to Amdahl's Law, yielding a measured parallel fraction of 94 percent.  
  > In addition, our automated test suite comprises 15 test files and 160 executions. We ran the entire suite under Go's race detector with zero data races detected. And our dedicated duplicate test proved that four concurrent links to the same page produce exactly one HTTP request."*
- **Transition:** Switch tab to `07_20X_WORKFLOW.md`.

---

### Segment 8: The 20X Scaling Strategy & Human Governance (10:30 – 11:30)
- **Target Duration:** 1 min 00 sec
- **Application:** VS Code / Markdown Preview
- **File to Open:** `video_presentation_evidence/07_20X_WORKFLOW.md`
- **What is Visible:** The 4 Pillars flowchart and comparison table.
- **What to Say (Spoken Script):**
  > *"Finally, if I had to scale this workflow to build a distributed system 20 times larger, how would it evolve?  
  > You cannot just throw more prompts at a single agent. Scaling requires four pillars:  
  > First, Contract-First design: human architects must write the gRPC schemas and Go interfaces before any agent writes code.  
  > Second, Workspace Isolation: each agent must work in its own ephemeral Git worktree on an independent branch to prevent merge conflicts.  
  > Third, Automated CI/CD Gates: race detection and chaos tests must act as the filter, rejecting bad code automatically.  
  > And fourth, Human Architectural Control: AI provides raw velocity, but the human must remain Chief Architect, reviewing pull requests, enforcing invariants, and rejecting hallucinations."*
- **Transition:** Face camera or show Project Overview slide for wrap-up.

---

### Segment 9: Conclusion & Sign-Off (11:30 – 12:00)
- **Target Duration:** 30 sec
- **Application:** VS Code showing `video_presentation_evidence/01_PROJECT_OVERVIEW.md`
- **What to Say (Spoken Script):**
  > *"In conclusion, CrawlSync demonstrated that building reliable systems with AI isn't about passive prompting. It's about active engineering: defining strict constraints, orchestrating parallel research agents, using context contracts like PROJECT_CONTEXT.md, and verifying every concurrency invariant with empirical data.  
  > Thank you for watching!"*

---

## Contingency Backups (If Live Demo Glitches)
If you don't want to run the live servers during recording:
- **Screenshots Available in `video_presentation_evidence/screenshots/`:**
  - `screenshot_running_controls.png` $\to$ Show active crawl dashboard.
  - `screenshot_paused_controls.png` $\to$ Show paused state with controls.
  - `screenshot_duplicate_detection_dashboard.png` $\to$ Show 100% deduplication test.
  - `screenshot_1440px_desktop_expanded.png` $\to$ Show desktop full metrics view.
