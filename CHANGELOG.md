# Changelog

All notable changes are recorded here in reverse chronological order. Format inspired by [Keep a Changelog](https://keepachangelog.com/), with semver-shaped headers once the project tags its first release.

## [Unreleased]

### Pipeline foundation (M0–M9)

- **M0 + M1** — Project foundation, Databento `dbn-go` adapter, OPRA + GLBX live tick ingest, NATS publisher (90-byte fixed-layout encoder, zero-alloc hot path), TimescaleDB archive writer (batched COPY FROM, drop-on-full backpressure)
- **M2** — Black-Scholes pricing, Brent IV solver with warm-start, analytical Greeks, dealer position tracker, Lee-Ready aggressor classifier, GEX aggregator (NetGEX + walls + regime), ES/NQ basis tracker
- **M3** — DPI 5-component composite + EWMA smoothing, Charm Clock zone classifier (WEAK / RISING / PEAK / FADING / PIN), Flow Pulse 3-line oscillator (gamma / charm / vanna decomposed), synthetic SPX chain generator
- **M4** — REST `/api/{snapshot,levels}/{symbol}`, WebSocket `/ws/live` with subscribe / unsubscribe + heartbeat + drop-on-slow-client, in-process Cache + Broker
- **M7 phase 1** — `cmd/replay` binary with reader pacing (1× / N× / unpaced), session manager
- **M8** — What-If Dealer Simulator (forced-flow notional, top contributing strikes), `POST /api/simulate/{symbol}`, Pin Probability Engine
- **M9** — Rule-based narrative engine, compute integration, NATS `narrative.<sym>` fan-out, api WS bridge

### Post-M9 tracks (A–H)

- **A** — WebSocket replay control plane: `/ws/replay/{session_id}`, pause / resume / seek / speed
- **B** — Backtest engine: predicate-driven strategy validation, Sharpe / Sortino / max drawdown
- **C** — Alerts engine: rule evaluator + delivery sinks + REST CRUD + WS bridge
- **D** — End-to-end pipeline integration test (full M2 + M3 wired through synthetic SPX chain)
- **E** — Auth scaffolding: JWT HS256 issuer, bcrypt password store, middleware, `/auth/{signup,login,me}`, `pgxpool`-backed user store
- **F** — `dealer_state_1s` cold-path archive: migration 0004 hypertable + 7d compression + 14mo retention, `store.StateWriter` (batched COPY FROM), compute aggregator wiring
- **G** — `POST /api/backtest/run`: reads `dealer_state_1s` archive over a `[from, to)` window, replays through backtest engine using `alerts.Rule` predicate triple, 30s deadline, 31d max range, returns full trade list + summary metrics
- **H** — GitHub Actions CI workflow: build + vet + test (with race + tidy-drift guard), golangci-lint

### Ops / security follow-ups (post-H)

- **synth_state publisher** (`scripts/synth_state`) — emits realistic `state.<sym>.gex` + `narrative.<sym>` at 1 Hz so frontend can be exercised without Databento
- **Docker compose end-to-end** — multi-stage distroless `Dockerfile` shared by all four binaries, three compose profiles (default infra, `app` full stack, `demo` infra + api + synth_state), migration sidecar gates startup
- **OpenAPI 3.1 spec** (`docs/openapi.yaml`) — every REST route documented, codegen-ready
- **golangci-lint v2 config** — migrated from legacy v1, dropped `gosimple` / `prealloc`, added `gosec` / `gocritic` / `bodyclose`
- **Auth gate wiring** — `Handlers.MountPublic` (snapshot, levels) vs `MountProtected` (simulate, alerts CRUD, backtest); when `AUTH_ENABLED=true` protected group runs behind `auth.Middleware`
- **WebSocket stress test** (`scripts/ws_stress`) — N concurrent clients, p50 / p95 / p99 / max latency report, exits non-zero on failure for CI gating
- **HTTP metrics middleware** — per-route Prometheus histograms + counters keyed by chi route pattern (bounded cardinality)
- **Auth rate limit** — per-IP token bucket on `/auth/{signup,login}`, 5 burst with ~12s refill, `429 Retry-After`
- **`/health/ready` readiness probe** — checks NATS connection state + Postgres reachability with 2s budget; per-dependency JSON; 200 / 503
- **State writer metrics** — `flowgreeks_state_rows_{written,dropped}_total`, flush duration histogram, flush errors counter
- **Historical backfill skeleton** (`scripts/backfill`) — dry-run-by-default; real `dbn_hist.GetRange` glue lands on Databento unlock
- **Production config guard** — refuses to boot under `APP_ENV=production` with weak defaults (dev DB password, short / placeholder JWT secret, empty CORS, debug log level); dev / staging / test bypass
- **WebSocket broker metrics** — subscribers gauge, publish + drop counters by symbol / kind
- **Compute pipeline metrics** — ticks processed by symbol / tick_type, IV solver attempts + failures, aggregator iterations + duration, active-strike gauge
- **Grafana starter dashboard** (`deploy/grafana/flowgreeks-pipeline.json`) — 10 panels covering ingest, compute, api, archives, WS broker
- **JetStream setup helper** (`scripts/jetstream_setup`) — idempotently creates / updates TICKS, STATE, FLOW streams to spec
- **Prometheus alert rules** (`deploy/prometheus/flowgreeks.rules.yml`) — 9 rules across pipeline-liveness, backpressure, http, quote-quality
- **Replay manager + session metrics** — sessions active gauge, created / rejected / finished counters, ticks published, publish errors
- **Alerts engine metrics** — rules gauge, evaluations, fired by kind, cooldown-suppressed by kind, deliveries + delivery errors by sink
- **Webhook async error metric** (`flowgreeks_alerts_webhook_async_errors_total`) — surfaces background POST failures the engine couldn't see (marshal / build / transport / 4xx-5xx)
- **Ingest dispatch metrics** — published total by tick_type, publish errors, feed adapter errors
- **Prometheus + Grafana wiring in compose** — `obs` profile (also auto-on for `app` and `demo`); scrape config covers api/ingest/compute; Grafana auto-provisions Prometheus DS + dashboard JSON; bound on host port 3001
- **End-to-end smoke test** (`scripts/smoke/e2e`) — walks /health, /health/ready, /metrics, snapshot/levels/simulate, /ws/live; exits non-zero on any failure for CI gating
- **OpenAPI spec updates** — `/health/ready` + `/metrics` documented with `ReadinessResponse` schema
- **JWT secret generator** (`scripts/jwt_secret`) — crypto/rand 32-byte hex output to satisfy production guard
- **README quickstart** — three on-ramps (demo / app / local-dev) with curl examples + production checklist + repo layout map
- **Makefile helpers** — `demo-up`, `demo-down`, `synth-state`, `ws-stress`, `backfill-plan`, `jetstream-setup`, `smoke-e2e`

### Hot-path benchmarks (zero-alloc)

| Component | Target | Achieved |
|---|---|---|
| Black-Scholes | < 200ns | 105ns |
| Greeks (all five) | < 500ns | 259ns |
| IV solver | < 5µs | 1.03µs |
| GEX aggregator (200 strikes) | < 50µs | 5.2µs |
| Lee-Ready classifier | < 100ns | 71ns |
| Position Apply | < 100ns | 49ns |
| Basis Update | < 200ns | 156ns |

### Live data status

- **GLBX.MDP3** (futures) — end-to-end verified: Databento → ingest → NATS → archive → Postgres
- **OPRA.PILLAR** (options) — blocked on Databento account unlock; bootstrap path verified against Python reference

### Known gaps (deferred)

- Frontend (M5) — separate shadcn track owned by user
- Stripe billing (M6)
- Stress test 1000 WS clients in CI (`scripts/ws_stress` exists, not wired to a CI gate yet)
- Backfill execute path (skeleton only — needs Databento unlock)
- Cross-binary distributed trace IDs (slog has request_id today)
