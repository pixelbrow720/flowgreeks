# Progress

> The single source of truth for "where are we right now". Update after every meaningful work session. Cross-session continuity depends on this file being current.

**Format rules:**
- Top section: current state in 1-2 paragraphs
- Active milestone section: checklist with [x] / [ ] state
- Decisions log: dated, terse, append-only
- Open questions: things blocking progress

---

## Current state

**Phase:** M0 (Project foundation) — **CODE DONE, awaits docker stack verification**

**Last session:** 2026-05-25 — M0 executed end-to-end. Repo initialized on `main`. Go module created (Go 1.26 installed via winget; module declared `go 1.22` for compat). All foundation files written: `Makefile`, `.golangci.yml`, `.gitignore`, `.env.example`, `docker-compose.yml`, first migration, `internal/config/config.go` typed loader, `internal/logger/logger.go` slog wrapper, `cmd/api/main.go` with chi router, slog request logger, graceful shutdown, `/health` and `/metrics` endpoints. **Smoke test passed**: `go build` clean, binary runs, `curl /health` returned `{"status":"ok"}`, `/metrics` exposed prometheus output.

**Next concrete action:** User starts Docker Desktop, then runs `make up` to spin postgres/redis/nats. Once green, install `migrate` CLI and run first migration. Then begin M1.

**Blockers:** Docker Desktop must be running for docker-compose stack. Solo manual step.

---

## Active milestone: M0

See full DoD in [ROADMAP.md](ROADMAP.md#m0--project-foundation-1-2-weeks).

- [x] Init git repo + `.gitignore` (Go template + IDE files + secrets)
- [x] `go mod init flowgreeks` (local module, no GitHub path yet)
- [x] Wire `golangci-lint` config + Makefile
- [x] `cmd/api/main.go` with chi router serving `/health`
- [x] Docker compose: Postgres+Timescale, Redis, NATS — config written
- [ ] Docker compose verified RUNNING (waiting on user to start Docker Desktop)
- [x] golang-migrate migration `000001_init.up.sql` — creates schema_version + enables timescaledb
- [ ] Migration applied to live DB (waiting on docker stack)
- [x] `log/slog` JSON handler wired in api binary
- [x] Prometheus `/metrics` endpoint on api binary
- [ ] First commit + push to private GitHub repo (user does manual push)

**Time spent:** ~2 hours. **Time remaining:** docker verification + first commit (5-10 min once Docker Desktop is up).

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
- ingest: not started
- compute: not started
- api: ✅ M0 skeleton (health + metrics + slog + chi + graceful shutdown)
- replay: not started

### Data
- TS schema: defined ([DATA_MODEL.md](DATA_MODEL.md)), first migration written, NOT YET APPLIED
- Backfill: not started
- Live ingest: not started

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
