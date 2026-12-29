# Phase 4: Distributed Interfaces & Storage Decoupling - Discussion Log

> **Audit trail only.** Do not use as input to planning, research, or execution agents.
> Decisions are captured in CONTEXT.md — this log preserves the alternatives considered.

**Date:** 2026-12-29
**Phase:** 04-distributed-interfaces-storage-decoupling
**Areas discussed:** PERF-01 roadmap scope, Page sharding & ValidateSavedPath (PREP-02), Interface package layout & PageStore seam (PREP-01), Checkpoint & migration compatibility

---

## Initial Gray-Area Selection

| Option | Description | Selected |
|--------|-------------|----------|
| PERF-01 scope | Pull O(1) URLManager stats / MaxPages fix into Phase 4 now, or leave deferred to v2? | |
| Page sharding & ValidateSavedPath (PREP-02) | Shard depth (`ab/` vs `ab/cd/`), flat legacy checkpoint resume, and symlink checking across shard subdirs | |
| Interface seams & package layout (PREP-01) | Exact `Frontier`/`URLStore`/`SessionStore` boundaries, `PageStore`/`BlobStore` seam for Phase 6, and constructor compatibility | |
| Checkpoint & migration compatibility | Keep `SchemaVersion = 1` and existing flat files readable in-place vs migrating old flat files on resume | |

**User's choice:** "You know best; go with what you recommend."
**Notes:** Confirmed the three key scope/contract choices in one follow-up turn before locking `04-CONTEXT.md`.

---

## PERF-01 Roadmap Scope

| Option | Description | Selected |
|--------|-------------|----------|
| Move PERF-01 into Phase 4 now | O(1) status counters + MaxPages check — updates `ROADMAP.md` & `REQUIREMENTS.md` | ✓ |
| Keep PERF-01 deferred to v2 | Only fix MaxPages scan inside `scheduleDiscoveredLinks` later | |

**User's choice:** (Recommended) Move PERF-01 into Phase 4 now (O(1) status counters + MaxPages check) — updates ROADMAP.md & REQUIREMENTS.md
**Notes:** Audit verified `scheduleDiscoveredLinks` (`internal/controller/controller.go:782`) calls `GetStats()` per link when `MaxPages > 0`, and `GetStats()` scans all of `m.urls` (`internal/urlmanager/manager.go:265`).

---

## Page Sharding Layout & Legacy Checkpoint Compatibility (PREP-02)

| Option | Description | Selected |
|--------|-------------|----------|
| 1-level 2-hex-char shard | `data/pages/ab/<slug>_<hash>.html` (256 dirs), keep flat legacy checkpoints resumable in-place without migrating files | ✓ |
| 2-level shard | `data/pages/ab/cd/<slug>_<hash>.html` (65,536 dirs), keep flat legacy checkpoints resumable in-place | |

**User's choice:** (Recommended) 1-level 2-hex-char shard (data/pages/ab/<slug>_<hash>.html, 256 dirs), keep flat legacy checkpoints resumable in-place without migrating files
**Notes:** Audit verified `ValidateSavedPath` (`internal/urlmanager/manager.go:345`) enforces `filepath.Dir(absSaved) != absStorage`, which must be updated alongside `savePageToDisk` (`internal/controller/worker.go:275-307`) with symlink checks across intermediate shard directories.

---

## Interface Package Placement & PageStore Seam (PREP-01)

| Option | Description | Selected |
|--------|-------------|----------|
| Consumer-defined minimal interfaces + PageStore seam | Prepare for Phase 6 S3/R2, keep existing `NewController` signature intact and add optional deps constructor | ✓ |
| Dedicated `internal/store` package | `Frontier`, `URLStore`, `SessionStore` only (no `PageStore` yet) | |

**User's choice:** (Recommended) Consumer-defined minimal interfaces + PageStore seam (for Phase 6 S3/R2), keep existing NewController signature intact and add optional deps constructor
**Notes:** Preserves existing acyclic package dependency flow and keeps current constructors backward-compatible.

---

## Agent's Discretion

- Exact interface method groupings matching consumer call sites
- Exact `LocalPageStore` package placement avoiding import cycles
- Exact `O(1)` sequence-index structure inside `urlmanager.Manager`
- Exact placement of `[0-9a-f]{2}` shard validation helper

## Deferred Ideas

- `PERF-02`: Asynchronous background checkpoint writer (`v2`)
- `POLITE-03`: `Sitemap:` discovery & `<base href>` / `www.` alignment (`v2`)
- `SEC-01`: Optional API auth middleware (`v2`)
- `DIST-01`: Distributed Coordinator/Workers topology (Phase 5)
- S3/R2 blob backend & Markdown + Images ZIP export (Phase 6)
