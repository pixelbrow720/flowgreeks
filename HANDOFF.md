# HANDOFF — 2026-05-27

> Read this before doing anything in a new Claude Code session.
> Source of truth ranking: this file > [PROGRESS.md](docs/PROGRESS.md) > [REVIEW.md](docs/REVIEW.md) > [CHANGELOG.md](CHANGELOG.md) > git log.

## TL;DR

Backend is **structurally production-ready** AND **production-proven** for everything that doesn't require live OPRA data. The next concrete blocker is the Databento OPRA account unlock — until that lands, we cannot do live verification, calibration, or sustained load tests.

While waiting, the **frontend track (mockup2/)** is the most useful work. The mockup is in a parallel repo `flowgreeks-mockup/mockup2/` (9 HTML pages, monochrome shadcn aesthetic per user preference).

## Where we are

**Phase:** M0–M9 backend + post-M9 hardening (A–H) + observability + production-readiness + deep review + production-proven hardening — **all complete**.

**Last commit on `main`:**
```
91a5dab test(store): cover StateWriter lifecycle paths offline
afb7831 fix: deep-OTM IV widen + synth recenter + bump protobuf + CI security
3b1358a feat(api): per-user rate limit on protected surface + alert audit
4100e7f feat(auth): refresh-token reuse detection + audit log
6e56041 docs: sweep CHANGELOG + PROGRESS + REVIEW + openapi for production-readiness + deep-review pass
```

**Test state:** `go test ./...` green across cmd/api + 14 internal packages. `go vet ./...` clean. `staticcheck ./...` clean. `govulncheck ./...` clean. CI runs `-race` on every PR.

## What was done in the latest session (2026-05-27)

User asked to close every gap from the deep-review "deferred" pile that didn't require live OPRA data. Result:

| # | Gap (from deep review) | Resolution | Commit |
|---|---|---|---|
| 1 | Refresh-token reuse detection missing | Added `family_id` (mig 0006) + `RevokeFamily` on inactive-token replay; legitimate user gets force-logged-out on a leak (canonical OAuth2 defense). 2 new tests. | `4100e7f` |
| 2 | No audit log on auth + alerts | `auth.AuditEvent` + `auth.AuditSink` + slog backend; reuse_detected at WARN. Same sink wired into `AlertHandlers`. | `4100e7f`, `3b1358a` |
| 3 | Per-user rate limit only on `/auth/*` | New `MiddlewareKeyed` + `UserKeyOrIP`. `/api/{simulate,alerts,backtest}` now 60/min, burst 30 per user. | `3b1358a` |
| 4 | Deep-OTM IV solver "no bracket" for σ > 5.0 | `ImpliedVol` widens once when residuals share sign at both ends. New `TestImpliedVol_HighVolAutoWiden`. | `afb7831` |
| 5 | Synthetic generator drifts off ATM on long runs | `strikeFor` now anchors on `g.Spot()` (current) instead of `cfg.Spot` (initial). | `afb7831` |
| 6 | No staticcheck / govulncheck in CI | New `security` CI job. Bumped protobuf 1.32.0 → 1.36.11 (clears GO-2024-2611). Cleared all staticcheck dead-code findings. | `afb7831` |
| 7 | Store coverage near zero | Added offline `state_writer_test.go` (buffer-full, post-close-write reject, closeOnce guard, single-Run guard, derefF nil-safety). | `91a5dab` |

## What is still blocked

**Hard-blocked on Databento OPRA unlock** (vendor-side, manual support recovery — Claude triggered the lock during prior debug session, sudah diakui):

- Live OPRA verification (verify SPX/NDX option strikes populate end-to-end)
- DPI / Charm Clock / Pin Probability calibration vs realised 0DTE flow (math is correct; thresholds + EWMA weights are intuition-based)
- Backtest signal validation against real `dealer_state_1s` data
- Backfill execute path (skeleton only; `dbn_hist.GetRange` glue waits on unlock)

**Doable but punted (post-launch / nice-to-have):**

- `ws_stress` wired into a nightly CI gate (needs long-running api in runner)
- External pentest (recommended pre-public-launch)
- CSRF token (REST is bearer-token only today, dampak rendah)
- `dealer.Aggregate` sort.Slice closure alloc / `cmd/compute` map clone per tick (profiler hasn't flagged)
- `replay.Session` error subscriber return signal (tooling-noise only)

## What to do next session

Pick one of:

### Option A — Frontend track (most useful)

User's stated focus: mockup2/. shadcn aesthetic, monochrome, color only when earned. 9 HTML pages already exist in `flowgreeks-mockup/mockup2/` (separate repo).

User feedback ground rules from prior sessions (in personal memory):
- **Desktop only** — never suggest mobile responsive
- **Color discipline** — monochrome default, accent only for semantic meaning. User said early color attempts felt "norak" (gaudy)
- **shadcn-deep** — user prefers shadcn's restraint over decorated alternatives
- **GEX viz** — wants two panels (vertical spine + horizontal ladder), not single SVG bar chart
- **Tickers locked** — SPX + NDX only

If user picks this track: read `flowgreeks-mockup/mockup2/DESIGN_SYSTEM.md` (or whatever's current), then start iterating per page. Don't generate the production frontend yet — that's M5 and waits on framework choice (SvelteKit vs Next.js TBD).

### Option B — Wait for OPRA, productively

Things that move when Databento unlocks:
1. Bring up demo stack via `docker compose --profile demo up -d --build`
2. Switch ingest from synthetic to real OPRA + GLBX
3. Run sustained ingest during US market hours (late night WIB — see `user_timezone_wib.md`)
4. Verify `dealer_state_1s` populates with non-zero rows
5. Run `POST /api/backtest/run` against the populated archive
6. Calibrate DPI weights / Charm thresholds / Pin probability priors against actual 0DTE behaviour

### Option C — Defensive backend follow-ups

If user wants more hardening before frontend:
- Write `internal/feed/databento/bootstrap_test.go` against a stub Databento HTTP server (no real account needed)
- Wire `ws_stress` into a nightly job in `.github/workflows/test.yml`
- Add Postgres row-level encryption for refresh-token hashes (defense-in-depth)
- Add account-lockout-after-N-failed-logins (currently rate-limited per IP only)

## Repo orientation

- `CLAUDE.md` — read this every session, always
- `docs/PROGRESS.md` — current phase + commit log
- `docs/REVIEW.md` — 30-finding deep review + 5 hardening additions, status per item
- `CHANGELOG.md` — chronological reference
- `docs/openapi.yaml` — API contract (auth refresh + paginated alerts already in)
- `scripts/migrations/` — `0001` users → `0006` refresh_token_family

## User constraints (durable, restate every session)

- "fully autonomous, jangan minta izin izin lagi" — execute, don't ask
- "mau apapun itu gas aja sampe kelar" — push through
- B. Indonesia preferred for casual chat; English in code/docs
- No mobile, no responsive
- Color discipline applies to ALL future UI work
- Solo dev; user pushes manually (don't `git push`)
- Module path is `flowgreeks` (local); module path stays `flowgreeks/`
- Tickers locked to SPX + NDX

## Memory pointers (from `~/.claude/projects/.../memory/`)

- `project_flowgreeks.md` — project overview
- `flowgreeks_competitor_landscape.md` — SpotGamma / GEXBot / etc gap analysis
- `flowgreeks_color_palette.md` — exact hex codes
- `flowgreeks_tech_stack.md` — Go + TimescaleDB + Redis + NATS
- `flowgreeks_frontend_direction.md` — shadcn LOCKED, 9-page mockup2
- `feedback_flowgreeks_no_mobile.md` — desktop only
- `feedback_vendor_rate_limit_debug.md` — when debugging vendor APIs, rate-limit auth attempts (Databento incident)
- `user_timezone_wib.md` — Asia/Jakarta UTC+7

## Quick-start checklist for the next Claude

1. Read `CLAUDE.md`
2. Read this file (`HANDOFF.md`)
3. Read `docs/PROGRESS.md` Current state section
4. `git log --oneline -20`
5. Ask user: "Lanjut frontend mockup2/, nunggu OPRA, atau hardening lain?"
6. Don't start work until user picks a direction.
