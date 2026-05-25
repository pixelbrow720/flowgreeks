# FlowGreeks

**Read the Dealer.** Real-time options flow and dealer positioning intelligence for 0DTE SPX & NDX.

This is a backend-first solo project. Build status, milestones, and architecture docs live under [`docs/`](docs/).

## Quick links

- [CLAUDE.md](CLAUDE.md) — primary entry point for AI-assisted development sessions
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — system design
- [docs/STACK.md](docs/STACK.md) — tech choices and rationale
- [docs/DATA_MODEL.md](docs/DATA_MODEL.md) — storage schemas
- [docs/COMPUTE_MODEL.md](docs/COMPUTE_MODEL.md) — math and dealer models
- [docs/ROADMAP.md](docs/ROADMAP.md) — phased milestones M0 → M9
- [docs/PROGRESS.md](docs/PROGRESS.md) — current state (live)

## What's different

Other tools show **dealer state**. FlowGreeks shows **dealer action** — the forced flow they must execute next, in dollar notional, before the move happens.

## Status

Phase 0 — backend foundation. See [docs/PROGRESS.md](docs/PROGRESS.md) for current milestone.
