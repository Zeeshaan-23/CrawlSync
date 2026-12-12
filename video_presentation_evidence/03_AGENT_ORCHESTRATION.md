# 03. AI Agent Orchestration & The 6 Research Subagents
> **Presentation Slide / On-Screen Reference**  
> **Event:** Turns 29–30 in Antigravity Parent Session  
> **Target:** Exhaustive Ground-Truth Audit for `docs/REPORT_FACTS.md`  
> **Key Pattern:** Parallel Read-Only Fact Extraction vs. Monolithic Context Degradation  

---

## 1. Why Subagents Were Launched
In Turn 29, before executing the 48 empirical benchmarks, we needed a 100% verified ground-truth inventory of the entire codebase: exact line numbers, channel buffer sizes, lock types, test counts, and boundary invariants.

A standard LLM conversation context degrades when forced to read 20+ large files sequentially:
- Context bloat causes forgetfulness and hallucinations.
- Attention mechanisms dilute across thousands of tokens of boilerplate.

To solve this, Antigravity's parent coordinator executed a **parallel fan-out of 6 read-only research subagents**.

---

## 2. The 6 Parallel Subagents Roster

```
                                  ┌──────────────────────────────┐
                                  │      Parent Coordinator      │
                                  │     (Turn 29-30 Planner)     │
                                  └──────────────┬───────────────┘
                                                 │
            ┌───────────────────┬────────────────┼───────────────────┬───────────────────┐
            ▼                   ▼                ▼                   ▼                   ▼
    ┌───────────────┐   ┌───────────────┐┌───────────────┐   ┌───────────────┐   ┌───────────────┐
    │  Subagent 1   │   │  Subagent 2   ││  Subagent 3   │   │  Subagent 4   │   │  Subagent 5   │
    │  CID: 9cff28  │   │  CID: a92690  ││  CID: e24cde  │   │  CID: 5d4326  │   │  CID: 7d932a  │
    │  Controller & │   │  URLManager & ││  Checkpoint & │   │  HTTP Server  │   │  Test Suite   │
    │  Worker Pool  │   │  Normalizer   ││  Recovery     │   │  & API Layer  │   │  Inventory    │
    └───────┬───────┘   └───────┬───────┘└───────┬───────┘   └───────┬───────┘   └───────┬───────┘
            │                   │                │                   │                   │
            │                   └────────────────┼───────────────────┘                   │
            │                                    │ Verified Code Artifacts               │
            ▼                                    ▼                                       ▼
    ┌────────────────────────────────────────────────────────────────────────────────────────────┐
    │                   Consolidated Synthesis: docs/REPORT_FACTS.md                             │
    │                   (100% Ground-Truth Technical Verification Matrix)                        │
    └────────────────────────────────────────────────────────────────────────────────────────────┘
```

### Subagent Verification Roster

| # | Conversation ID (CID) | Assigned Role | Files Audited | Key Ground-Truth Facts Delivered |
| :---: | :---: | :--- | :--- | :--- |
| **1** | [`9cff28ab`](file:///C:/Users/Zeeshaan/.gemini/antigravity/brain/9cff28ab-1aab-4bac-aef9-b0021f86e499/.system_generated/logs/transcript.jsonl) | Controller & Worker Researcher | `internal/controller/controller.go`<br>`internal/controller/worker.go` | Confirmed unbuffered `jobsChan` (rendezvous), buffered `resultsChan` (cap 100), dynamic `sendChan = nil` pause gating, and two-stage result-draining loop. |
| **2** | [`a926900d`](file:///C:/Users/Zeeshaan/.gemini/antigravity/brain/a926900d-8cd9-41a6-8600-3ce0f6a68f85/.system_generated/logs/transcript.jsonl) | URLManager & Utils Researcher | `internal/urlmanager/manager.go`<br>`internal/urlmanager/normalize.go` | Audited `sync.RWMutex` protecting visited URL map, verified atomic test-and-set in `TrySchedule()`, and checked RFC 3986 query sorting. |
| **3** | [`e24cde0d`](file:///C:/Users/Zeeshaan/.gemini/antigravity/brain/e24cde0d-2cae-48f9-85c9-276837ef5fce/.system_generated/logs/transcript.jsonl) | Checkpoint & Recovery Researcher | `internal/state/checkpoint.go`<br>`internal/state/recovery.go` | Verified atomic file commit pattern: write `.tmp` $\to$ call `f.Sync()` $\to$ `os.Rename` with rotation to `checkpoint.prev.json`. |
| **4** | [`5d4326a0`](file:///C:/Users/Zeeshaan/.gemini/antigravity/brain/5d4326a0-b5c3-4dfc-8d1b-0163947f8fde/.system_generated/logs/transcript.jsonl) | Server Layer Researcher | `internal/server/server.go`<br>`internal/server/service.go` | Checked REST routes (`/api/start`, `/pause`, `/resume`, `/status`), verified JSON struct marshalling, confirmed controller proxy thread-safety. |
| **5** | [`7d932a33`](file:///C:/Users/Zeeshaan/.gemini/antigravity/brain/7d932a33-5019-4162-a793-c541967fa1d1/.system_generated/logs/transcript.jsonl) | Test Inventory Researcher | All `*_test.go` files across `internal/` | Cataloged exact test metrics: 15 test files, 129 top-level tests, 31 subtests (160 total executions), verified 0 data races. |
| **6** | [`d688cbe1`](file:///C:/Users/Zeeshaan/.gemini/antigravity/brain/d688cbe1-beee-4d24-b224-7ec658dbe009/.system_generated/logs/transcript.jsonl) | Documentation Researcher | `PROJECT_CONTEXT.md`<br>Historical notes | Confirmed stated architecture requirements, confirmed GAP-1 explicit exclusion status, extracted configuration limits. |

---

## 3. Parallel Research vs. Sequential Tool Execution
- **Parallel Subagents (Read-Only):** Each subagent was given an isolated prompt and read-only tools to explore specific files. They ran simultaneously in independent contexts, extracting AST facts in under 90 seconds without polluting each other's memory.
- **Parent Synthesis:** The parent coordinator waited for all 6 subagent reports, cross-verified their claims, and synthesized `docs/REPORT_FACTS.md`.
- **Contrast with Coding:** Subagents were NOT used for writing code in parallel on the same repository (which would cause file write collisions and git conflicts). All code edits remained centralized and sequential under direct human supervision.

---

## 4. Spoken Summary (What to Say While Showing This)
> *"One of the most powerful agentic patterns in this project occurred during Phase 8. When preparing our technical facts report, instead of having a single agent read 20 files sequentially—which leads to context hallucination—Antigravity fanned out six parallel research subagents.  
> Each subagent had one dedicated role: Subagent 1 audited the controller channels, Subagent 2 audited URL deduplication, Subagent 3 checked atomic checkpointing, and so on. They ran simultaneously, returned verified facts with exact line numbers, and the parent agent synthesized them into our master facts sheet."*
