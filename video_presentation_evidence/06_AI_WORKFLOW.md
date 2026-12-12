# 06. Multi-Tool AI Workflow & Context Architecture
> **Presentation Slide / On-Screen Reference**  
> **The Stack:** ChatGPT + Claude + Antigravity + Human Architect  
> **Key Innovation:** `PROJECT_CONTEXT.md` as the Immutable Bridge Across AI Tools  

---

## 1. How We Divided Work Between Tools

Rather than relying on a single prompt window, each AI tool was assigned tasks matching its strengths:

```
┌────────────────────────┐      ┌────────────────────────┐      ┌────────────────────────┐
│        ChatGPT         │      │         Claude         │      │       Antigravity      │
│     (o1 / GPT-4o)      │      │      (Sonnet 3.5)      │      │   (DeepMind Agent)     │
│ ────────────────────── │      │ ────────────────────── │      │ ────────────────────── │
│ • Initial Ideation     │      │ • Architectural Design │      │ • Repository Tooling   │
│ • OS Syllabus Mapping  │ ───► │ • Threading Blueprint  │ ───► │ • Code Implementation  │
│ • Constraint Scoping   │      │ • Invariant Definition │      │ • Subagent Fan-out     │
│ • viva Boundaries      │      │ • Edge Case Modeling   │      │ • Test & Benchmark Run │
└────────────────────────┘      └───────────┬────────────┘      └───────────▲────────────┘
                                            │                               │
                                            └──────► [PROJECT_CONTEXT.md] ──┘
                                                     (Immutable Truth Anchor)
```

1. **ChatGPT (o1 / GPT-4o):**
   - High-level ideation and syllabus requirements alignment.
   - Identified core OS topics: producer-consumer worker pools, mutual exclusion, checkpointing, and deadlock avoidance.
2. **Claude (Sonnet 3.5):**
   - Systems Architect role.
   - Designed the CSP channel architecture and interface contracts (`Fetcher`, `URLManager`, `StateStore`).
   - Authored the master [`PROJECT_CONTEXT.md`](file:///d:/College/Sem%205/CrawlSync/PROJECT_CONTEXT.md) prompt contract.
3. **Antigravity (Google DeepMind Agent):**
   - Primary **In-Repo Implementation & Execution Engine**.
   - Operating directly inside the workspace with terminal and filesystem tools.
   - Implemented Go source files, executed compiler builds, debugged runtime panics, orchestrated subagent research, and performed benchmark data collection.

---

## 2. `PROJECT_CONTEXT.md` as the Truth Anchor

The single greatest failure mode in multi-turn AI coding is **context drift**: an agent in Turn 15 forgets the architectural rules laid down in Turn 1 and starts inventing dependencies or modifying public interfaces.

To prevent this, `PROJECT_CONTEXT.md` acted as an immutable contract anchored in the repository.

### Key Rules Codified in `PROJECT_CONTEXT.md`:
- **Standard Library Only:** Explicitly forbidden from importing external database drivers or HTTP frameworks.
- **Worker Isolation:** Workers must NEVER interact with disk persistence or call `URLManager` state mutations directly; all state transitions flow through the central Controller.
- **Mandatory Turn Prefix:** Every single prompt sent to Antigravity began with:
  > *"Follow PROJECT_CONTEXT.md"*

This strict discipline kept Antigravity grounded and prevented scope creep over 60 conversation turns.

---

## 3. Human-in-the-Loop Governance: Three Real Examples

AI tools generate high-velocity syntax, but they lack holistic system awareness. Here are three concrete examples of where human review changed the project's direction:

1. **Catching the Shutdown Race (Turn 8):**
   - *AI:* Thought closing `jobsChan` and waiting on `sync.WaitGroup` was sufficient.
   - *Human:* Pointed out that in-flight workers send results into `resultsChan` that would be lost. Mandated a two-stage draining loop.
2. **Rejecting Busy-Waiting (Turn 13):**
   - *AI:* Drafted a pause mechanism using `time.Sleep()` polling.
   - *Human:* Rejected sleeping in an OS project; mandated Go's native `nil`-channel select gating.
3. **Purging Academic Hallucinations (Turn 56):**
   - *AI:* Used buzzwords like "Two-Phase Commit" and "Chandy-Lamport" to describe atomic file renaming and channel quiescence.
   - *Human:* Stripped the buzzwords and enforced rigorous, accurate OS filesystem semantics.

---

## 4. Spoken Summary (What to Say While Showing This)
> *"A crucial takeaway from this project is that successful AI development requires a multi-tool strategy and strict governance.  
> I used ChatGPT for high-level syllabus mapping, Claude to draft our architecture blueprint and the master contract—PROJECT_CONTEXT.md—and Antigravity as my lead implementation engine with full terminal and filesystem access.  
> PROJECT_CONTEXT.md was our truth anchor: by prefixing every prompt with 'Follow PROJECT_CONTEXT.md', we prevented context drift across 60 turns. Most importantly, I remained the Chief Architect, catching race conditions and preventing AI hallucinations."*
