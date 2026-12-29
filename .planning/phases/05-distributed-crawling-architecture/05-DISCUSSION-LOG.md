# Phase 5: Distributed Crawling Architecture — Discussion Log

**Date:** 2026-12-29
**Mode:** Default interactive discussion (`ask_question`)

## Selected Gray Areas
- Cluster Topology & Transport (plus quick lock-in of Coordinator Authority, Lease/Heartbeat/Auth defaults, and CLI/Dashboard observability)

## Decisions Recorded

### Q1 — Cluster Topology & Transport
- **Options presented:**
  1. *(Recommended)* Pure Go Coordinator + Workers over HTTP/JSON (zero external infra or codegen; reuses `net/http` and Phase 4 interfaces; multi-process CI & local demos work out of the box on Windows).
  2. gRPC + Protobuf (strongly typed RPC and streaming, adds protobuf toolchain and heavier deps).
  3. External Broker (Redis ZSET / NATS JetStream) — adds Docker/broker dependency in local dev and GitHub Actions CI.
- **User selection:** Option 1 — Pure Go Coordinator + Workers over HTTP/JSON.

### Q2 — Host Partitioning, Shared RobotsCache & Page Storage
- **Options presented:**
  1. *(Recommended)* Single Coordinator authority — Coordinator owns `HostFrontier`, `URLStore`, `RobotsCache`, and sharded `PageStore`; workers are stateless fetch+parse runners sending links + HTML back over HTTP/JSON (zero duplicate `/robots.txt`, exact per-domain pacing, no shared disk required).
  2. Coordinator owns `Frontier` + `URLStore`; workers write directly to shared disk and keep local `RobotsCache`.
  3. Coordinator owns `Frontier` + `URLStore` + `RobotsCache`; workers write directly to shared disk.
- **User selection:** Option 1 — Single Coordinator authority.

### Q3 — Task Leases, Heartbeats & Cluster Auth
- **Options presented:**
  1. *(Recommended)* Pull-based leases (`30s` TTL, `10s` heartbeat) + `ACK`/`NACK` + stale-lease reaper + optional `-cluster-token` (required when binding non-loopback).
  2. Longer leases (`60s` TTL, `15s` heartbeat) + no token requirement.
  3. Strict mandatory bearer token on all cluster endpoints even on `127.0.0.1`.
- **User selection:** Option 1 — Pull-based leases (`30s` TTL, `10s` heartbeat) + `ACK`/`NACK` + stale-lease reaper + optional `-cluster-token` (fail closed on non-loopback without token).

### Q4 — CLI Packaging & Dashboard Observability
- **Options presented:**
  1. *(Recommended)* Single binary with `-mode standalone|coordinator|worker` (default `standalone`) + minimal Cluster section in existing matte graphite dashboard (workers table, heartbeat age, active/reclaimed leases).
  2. Separate `cmd/crawlsync-worker` binary + full dedicated Cluster tab/page with per-host queue tables.
  3. Single binary (`-mode`) with API-only cluster endpoints (`/api/cluster/status`) and no UI changes yet.
- **User selection:** Option 1 — Single binary `-mode standalone|coordinator|worker` + minimal Cluster section in existing matte graphite dashboard.
