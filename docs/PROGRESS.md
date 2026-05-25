# Progress

> The single source of truth for "where are we right now". Update after every meaningful work session. Cross-session continuity depends on this file being current.

**Format rules:**
- Top section: current state in 1-2 paragraphs
- Active milestone section: checklist with [x] / [ ] state
- Decisions log: dated, terse, append-only
- Open questions: things blocking progress

---

## Current state

**Phase:** M1 (Live tick ingest) — **CODE DONE, awaits live data smoke test**

**Last session:** 2026-05-25 — M1 executed via 3 parallel sub-agents after sequential foundation work:
- Shared types `internal/feed/types.go` + `symbol.go` written and tested
- NATS subjects `internal/bus/subjects.go` written
- Agent A: `internal/feed/databento/` — dbn-go wrapper implementing `feed.Feed` interface (parent symbology, message conversion, OSI symbol parser, instrumentMeta cache for hot path)
- Agent B: `internal/bus/publisher.go` — JetStream publisher with hand-rolled 90-byte zero-alloc encoder + sync.Pool
- Agent C: `internal/store/archive.go` + migration 000002 — TimescaleDB hypertable + COPY FROM batched writer (5000 batch / 1s flush / 50000 buffer) with Prometheus metrics
- Orchestrator: `cmd/ingest/main.go` wires all three with hot-path dispatch loop (NATS publish + archive write per tick), heartbeat logging every 10s, graceful shutdown

All build clean, vet clean, tests pass. Dry-run startup chain verified (config → NATS connected → archive running → Databento connect attempted → expected auth fail with dummy key → graceful shutdown).

**Next concrete action:** User runs `./bin/ingest.exe` with real `DATABENTO_API_KEY` during US market hours to confirm live tick flow. Verify:
1. NATS messages on `ticks.spx.>` and `ticks.ndx.>` (use `nats sub` CLI or compute service in M2)
2. Postgres `ticks` table accumulating rows
3. Prometheus metrics on :9091/metrics show `flowgreeks_archive_ticks_written_total` increasing

**Blockers:** None for M2 start. Live verification can happen in parallel with M2 work (Greeks engine).

---

## Active milestone: M1 — CODE DONE, awaits live verification

See full DoD in [ROADMAP.md](ROADMAP.md#m1--live-tick-ingest-2-3-weeks).

- [x] Read Databento Go SDK landscape — no official Go SDK, **chose dbn-go community library** (NimbleMarkets, Apache-2.0, v0.9.1 active)
- [x] Implement Databento Live client wrapper (`internal/feed/databento/`) using dbn-go LiveClient — parent symbology, OSI symbol parser, message visitor with instrumentMeta cache
- [x] DBN messages already typed by dbn-go (Mbp1Msg, Mbp0Msg/Trade) — **no SBE decoder work needed**
- [x] Symbol filter at subscription layer (parent symbology = vendor handles filter)
- [x] Normalizer: DBN msg → internal `feed.Tick` struct (in `internal/feed/databento/convert.go`)
- [x] NATS publisher: `ticks.<symbol>` subject hierarchy (90-byte zero-alloc binary encoder, sync.Pool buffer reuse)
- [ ] Throughput test: replay 1 hour of historical OPRA at 5x speed (deferred — needs real key + during off-hours, not blocking M2)
- [ ] Latency test: p99 < 5ms wire to NATS publish (deferred — same)
- [x] Archive writer: separate worker, batched 1s flushes via COPY FROM to TimescaleDB
- [ ] Backfill script: load 1y historical OPRA archive into TS (deferred to later — can run anytime, not on critical path)
- [x] `cmd/ingest/main.go` orchestrator wiring all three components
- [x] Build clean, vet clean, all tests pass
- [x] Dry-run startup chain verified

**Time spent on M1:** ~3 hours (with 3 parallel agents). Without parallel = est. 8-10 hours. **Speedup ~3x.**

---

## Next milestone: M2 — Greeks + dealer engine

See [ROADMAP.md M2](ROADMAP.md#m2--greeks--dealer-engine-2-3-weeks). Recommended approach with parallel agents:

1. **Sequential first:** Define `ComputedState` types in `internal/dealer/types.go` (already spec'd in DATA_MODEL.md). Define `internal/greeks` interface contracts.
2. **Then parallel:**
   - Agent A: BS pricing + Brent IV solver (`internal/greeks/`)
   - Agent B: Analytical Greeks (delta/gamma/theta/vega/charm/vanna)
   - Agent C: Dealer position estimator + Lee-Ready aggressor classifier
   - Agent D: Flow Pulse aggregator (gamma/charm/vanna pulse decomposition)
   - Agent E: Basis tracker (ES/NQ front month subscription consumer)
3. **Wire compute binary** (`cmd/compute/main.go`): subscribe to NATS ticks → run components → publish state.

Pre-requisite for M2 start: defined Greeks/Dealer types + per-component contracts.

---

## Decisions log

Append-only. Date · context · decision.

- **2026-05-25** — Backend language. Chose **Go 1.22+** over Rust. Rationale: solo-dev velocity, lower context cost when pairing with Claude, performance is sufficient for sub-100ms targets. Rust reserved for hot-path bottleneck functions only if profiler points there.
- **2026-05-25** — Storage. Chose **TimescaleDB + Redis**. SQL-compatible analytics, single-binary ops vs ClickHouse, 7GB/year capacity for SPX+NDX is trivial.
- **2026-05-25** — Message bus. Chose **NATS JetStream** over Kafka. Sub-ms latency, single binary, sufficient durability for our needs.
- **2026-05-25** — Microservices boundaries. **Process-level, not network-level.** Four binaries on one host communicating via NATS over loopback. Horizontal split deferred until needed.
- **2026-05-25** — Hosting recommendation. Bare-metal at Hetzner/OVH (€120-200/mo) over cloud. 3-5x cheaper, predictable performance for tick processing.
- **2026-05-25** — Tickers locked to **SPX + NDX only**. Explicitly NOT supporting RUT, equity options, futures options, crypto, FX. No 3,500-ticker bloat.
- **2026-05-25** — Frontend deferred until M5. Production frontend choice (SvelteKit vs Next.js) made at M5 kickoff.
- **2026-05-25** — **Desktop only**, no mobile by user mandate. UI assumes 1920×1080+, terminal-grade aesthetic.
- **2026-05-25** — Color palette locked: red `#E0183C/#A81030/#780A22/#500614` and teal `#063830/#0A6858/#18B09A/#40E0D0` on black `#000`.
- **2026-05-25** — **Spot/Futures view toggle.** All compute happens in spot space. Backend tracks live ES/NQ basis (EWMA-smoothed). Frontend applies `+ basis_smooth` shift to all displayed levels when user is in FUTURES view. Toggle is per-user pref (with optional per-symbol override). Spec'd in COMPUTE_MODEL.md §11. Backend work slated for M2, frontend work for M5.
- **2026-05-25** — **Timezone is a frontend concern.** Backend always emits UTC nanosecond timestamps. Frontend converts via `Intl.DateTimeFormat` with user-selected IANA TZ. Default to browser-detected. Common defaults: `America/New_York` (US traders), `Asia/Jakarta` (WIB, +7), `Europe/London`, `Asia/Singapore`, `Asia/Tokyo`. Slated for M5.
- **2026-05-25** — **Flow Pulse (HIRO-style oscillator, decomposed)** approved. Differentiator vs SpotGamma HIRO: 3-line decomposition (gamma / charm / vanna pulse) — show user WHICH greek drives the move. 0DTE-only. Spec'd in COMPUTE_MODEL.md §10. Backend slated M3, frontend M5.
- **2026-05-25** — **Color discipline rule:** mayoritas UI monochrome. Color (red/teal palette) hanya untuk hal yang carry semantic meaning (live values dengan direction, active state, critical alerts, key levels). Card titles, labels, axes, borders, navigation default = grayscale. User feedback "norak" untuk mockup awal yang colorful — koreksi diterapkan untuk semua mockup baru.
- **2026-05-25** — **Go 1.26.3 installed** via winget (latest stable, newer than 1.22 spec'd). `go.mod` declares `go 1.22` for compat — won't use 1.26-only features unless explicitly approved.
- **2026-05-25** — **Module path: `flowgreeks`** (local, no GitHub prefix). User will push manually later. `go mod` works fine without remote path.
- **2026-05-25** — **API_LISTEN_ADDR default `:8080`**. Smoke test ran on `:8089` to avoid conflicts but production default stays 8080.
- **2026-05-25** — **Databento Go SDK choice**: no official Go client exists. Selected `github.com/NimbleMarkets/dbn-go` (Apache-2.0, v0.9.1, active maintenance). Wrapped behind `internal/feed.Feed` interface for swappability.
- **2026-05-25** — **Tick wire format**: hand-rolled 90-byte fixed-layout binary encoder (LittleEndian) over NATS, NOT gob/JSON. Zero-alloc on hot path via sync.Pool. Decode is in same package.
- **2026-05-25** — **Archive writer uses COPY FROM** (pgx) not batched INSERT. Default batch 5000 / flush 1s / buffer 50k. Backpressure: drop on overflow with counter, never block hot path.
- **2026-05-25** — **`ticks` table allows NULL for option-specific columns** (expiry, strike, side) so the same hypertable holds futures rows. New `instrument_id BIGINT` column carries vendor instrument id for futures contract disambiguation. DATA_MODEL.md updated to match.
- **2026-05-25** — **Throughput + latency stress tests deferred from M1 to "before launch"** — they need real Databento key during US market hours and are not blocking M2 (Greeks engine) work.

---

## Open questions

- [ ] Hosting decision: Hetzner AX102 vs OVH equivalent vs other? (Decide before M1 ingest deploy)
- [ ] Vendor's exact OPRA delivery format (SBE direct, or PCAP, or normalized JSON)? Affects M1 decoder work
- [ ] Does the OPRA archive include NBBO already, or do we synthesize from quotes? Affects backfill ingest path
- [ ] CME MDP3 access — same vendor or separate?
- [ ] Domain name registered yet? (`flowgreeks.com`, `.io`, etc.)
- [ ] Discord vs other community platform for beta users (M6)

---

## Workstream status (per-area)

### Backend services
- ingest: ✅ M1 wired (databento adapter + NATS publisher + archive writer + dispatch orchestrator). Awaits live key smoke test.
- compute: not started
- api: ✅ M0 skeleton (health + metrics + slog + chi + graceful shutdown)
- replay: not started

### Data
- TS schema: defined ([DATA_MODEL.md](DATA_MODEL.md)), migrations 000001 (schema_version) + 000002 (ticks hypertable + compression + retention) **APPLIED**
- Backfill: not started (deferred — non-blocking)
- Live ingest: ✅ wired, awaits key

### Models
- IV solver: spec'd ([COMPUTE_MODEL.md](COMPUTE_MODEL.md)), not coded
- Greeks: spec'd, not coded
- DPI: spec'd, not coded
- Charm Clock: spec'd, not coded
- Pin engine: spec'd, not coded
- What-If simulator: spec'd, not coded
- Flow Pulse: spec'd, not coded
- Basis tracker: spec'd, not coded

### Frontend
- Mockups: ✅ done in `../flowgreeks-mockup/` (HTML/CSS reference, dashboard redesigned with monochrome discipline)
- Production app: not started (M5+)

### Ops
- Hosting: not chosen
- CI/CD: not set up
- Monitoring: ✅ /metrics endpoint live (no Prometheus server yet)
- Backups: not set up
- Local dev stack: docker-compose written, not yet verified running

---

## Session resume protocol

When Claude Code starts a fresh session:

1. Read `CLAUDE.md` (project root)
2. Read this file (`docs/PROGRESS.md`)
3. If active milestone has unchecked items, work on the next unchecked one
4. If milestone complete, run a check: read its DoD in ROADMAP.md, verify, then advance to next milestone
5. After meaningful work, **update this file's "Current state" + relevant checkbox + decisions log**
6. Commit with message format: `<area>: <imperative summary>` (e.g. `ingest: add OPRA SBE decoder skeleton`)
