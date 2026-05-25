# FlowGreeks — Read the Dealer

> **For Claude Code in any future session:** Read this file FIRST. Then read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/PROGRESS.md](docs/PROGRESS.md). Everything else is reference material.

## What is FlowGreeks?

FlowGreeks is a real-time options flow + dealer positioning intelligence platform, **laser-focused on 0DTE SPX & NDX**. Tagline: **"Read the Dealer."**

Differentiator vs SpotGamma / GEXBot / MenthorQ:
- **Predictive forced-flow** — translates dealer state into "what dealers MUST do next" in dollar notional
- **Charm Clock** — visualizes intraday charm decay window with directional bias
- **0DTE-only** — no 3,500-ticker bloat; deliberately narrow surface
- **Replay + Backtest** — time machine for any historical session, plus signal backtest engine
- **Desktop-only** — terminal-grade aesthetic, no mobile compromise

See competitor breakdown in personal memory: `flowgreeks_competitor_landscape.md`.

## Project status

Currently in **PHASE 0: Backend foundation**. Frontend mockups already done in [../flowgreeks-mockup/](../flowgreeks-mockup/) — those are reference UI only, not the production frontend yet.

Next concrete milestone: M1 (live tick ingest + normalize, see [docs/ROADMAP.md](docs/ROADMAP.md)).

## Solo dev context

- Solo dev pairing with Claude (Code + chat). No team.
- Data feeds owned: **OPRA Pillar** (US options, all-strikes) + **CME Globex MDP 3.0** (futures incl. ES/NQ for hedging proxy + RTH/ETH session marks). 1 year of historical archive available.
- Hosting not yet decided. See [docs/STACK.md](docs/STACK.md) for recommendation.
- Latency target: best-effort sub-100ms wire-to-WebSocket, acceptable up to 1-2s for MVP.

## Tech stack (committed)

- **Backend language:** Go 1.22+ (rationale in [docs/STACK.md](docs/STACK.md))
- **Tick archive:** TimescaleDB (Postgres extension) — hypertables on tick + minute-bar tables
- **Live state cache:** Redis 7+ — sliding window state for DPI / charm / walls
- **Frontend (later):** SvelteKit or Next.js (tbd in M5)
- **Message bus (internal):** NATS JetStream for fanout between ingest → compute → distribute
- **Observability:** Prometheus + Grafana (self-hosted)

## Directory layout

```
flowgreeks/
├── CLAUDE.md               ← you are here
├── README.md               ← human-facing readme
├── docs/
│   ├── ARCHITECTURE.md     ← system design + diagrams
│   ├── STACK.md            ← tech choices + why
│   ├── DATA_MODEL.md       ← schemas: ticks, bars, snapshots
│   ├── COMPUTE_MODEL.md    ← math: DPI, charm clock, simulator, pin
│   ├── ROADMAP.md          ← M0 → M9 phased milestones
│   └── PROGRESS.md         ← live state of build (UPDATE OFTEN)
├── cmd/                    ← binary entrypoints (one per service)
│   ├── ingest/             ← OPRA + MDP3 tick consumer
│   ├── compute/            ← greeks + DPI + charm engine
│   ├── api/                ← REST + WebSocket server
│   └── replay/             ← historical replay worker
├── internal/               ← private packages
│   ├── feed/               ← OPRA Pillar + MDP3 protocol parsers
│   ├── greeks/             ← Black-Scholes, IV solver, charm/vanna analytic
│   ├── dealer/             ← dealer positioning models, DPI, simulator
│   ├── store/              ← Timescale + Redis adapters
│   ├── bus/                ← NATS publish/subscribe wrappers
│   └── ws/                 ← WebSocket fanout server
├── pkg/                    ← public packages (future SDK use)
├── scripts/                ← migrations, backfill, ops scripts
└── deploy/                 ← Dockerfiles, compose, k8s manifests
```

## Working agreements (for Claude Code sessions)

- **Always update [docs/PROGRESS.md](docs/PROGRESS.md)** after meaningful work — that's the cross-session source of truth
- **Read before write** — verify file/code state before editing; never assume from memory
- **Match Go conventions** — `go fmt`, `go vet`, idiomatic error handling, no panic in hot path
- **Test the hot path** — Greeks computation, dealer model, WebSocket fanout: must have unit + benchmark
- **Hot path = no allocations in steady state** — pre-allocate buffers, reuse structs, `sync.Pool` where applicable
- **Latency budget per stage:** ingest 5ms, normalize 2ms, compute 30ms, fanout 10ms — total p99 < 100ms wire to WS
- **No premature abstractions** — write concrete first, extract interface only when the second concrete consumer exists
- **Comment discipline** — only when WHY is non-obvious. The user explicitly hates diff-narrating comments

## How to resume in a fresh session

1. Read `CLAUDE.md` (this file) end-to-end
2. Read `docs/PROGRESS.md` to find the active milestone and last completed task
3. Read the milestone's section in `docs/ROADMAP.md`
4. Read any relevant module docs (e.g. compute model if working on DPI)
5. Run `git log --oneline -20` to see recent commits
6. Resume from the last unchecked task in PROGRESS.md
