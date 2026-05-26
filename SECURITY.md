# Security policy

## Reporting a vulnerability

If you believe you've found a security issue in FlowGreeks, please **do not open a public GitHub issue**. Email the maintainer directly at the address in the repository owner's profile, with:

- A description of the issue and its impact
- Steps to reproduce (or proof-of-concept code)
- Any relevant logs / payloads

Expect an acknowledgement within 72 hours and an initial assessment within 7 days.

## Supported versions

This project is pre-1.0. Only the `main` branch is supported. Security fixes land on `main` and ship in the next tagged release.

## Defense-in-depth posture

The api binary applies six layered defenses for inbound traffic. None of them are sufficient on their own; together they make the surface very expensive to attack:

| Layer | What it protects against | Where it lives |
|---|---|---|
| Per-IP rate limit on `/auth/*` | Brute-force from a single IP | `internal/auth/ratelimit.go` |
| Per-user rate limit on protected REST | Single-account-DoS via concurrent /api/simulate, /api/backtest | `auth.RateLimiter.MiddlewareKeyed` in `cmd/api/main.go` |
| Account lockout after 10 failed logins | Distributed credential-stuffing rotating IPs against the same email | `internal/auth/store.go`, migration 0007 |
| Refresh-token family revocation | Replay of a leaked refresh token | `internal/auth/refresh.go`, migration 0006 |
| HTTP body cap (1 MiB) + WS read limits | Hostile clients pinning server memory | `internal/api/bodylimit.go`, `c.SetReadLimit` in WS handlers |
| Security response headers (HSTS / CSP / nosniff / DENY-frame) | Browser-side attacks (clickjack, MIME confusion, mixed-content) | `internal/api/security_headers.go` |

## Auth model

- **Access tokens** — JWT HS256, pinned to issuer `flowgreeks`, 1h TTL. Stateless verification.
- **Refresh tokens** — opaque 32-byte random hex, server-stores SHA-256 hash only. 30d TTL with rotation on every use. Replay of a rotated token revokes the entire family (force-logout the legitimate user; canonical OAuth2 defense).
- **Passwords** — bcrypt at default cost. Plaintext never logged or returned beyond the signup/login boundary.

## Audit + telemetry

Every security-relevant event is emitted twice:

1. **slog audit log** — structured records with `kind`, `user_id`, `email`, `ip`, `user_agent`, `detail`. WARN level for `refresh.reuse_detected`, `login.locked_trip`, `login.locked_out`. INFO otherwise.
2. **Prometheus counters** — `flowgreeks_auth_{login,signup,refresh}_attempts_total{result=...}`, `flowgreeks_auth_account_lockouts_total`. Bounded cardinality (no per-user labels).

Pair with the `deploy/prometheus/flowgreeks.rules.yml` rules — `AuthLoginFailureBurst`, `AuthLockoutTripBurst`, and `AuthRefreshReuseDetected` will page on suspicious patterns.

## Outbound safety

- **Webhook delivery** — `internal/alerts/delivery.go` validates URLs at sink construction. `http(s)` only; blocks loopback, RFC 1918, link-local (incl. cloud metadata `169.254.169.254`), CGNAT, IPv6 ULA, and site-local ranges. Hostile alert rules fail on save, not on first fire.

## Continuous verification

Every PR runs:

- `go build ./...` + `go test -race ./...`
- `golangci-lint` (gosec / gocritic / bodyclose / etc.)
- `staticcheck ./...`
- `govulncheck ./...`
- A docker-compose smoke job that boots the demo stack and runs `scripts/smoke/e2e`

Nightly:

- 1000-concurrent-client `ws_stress` against the demo stack (`scripts/ws_stress`)

See `.github/workflows/test.yml` and `.github/workflows/nightly.yml`.

## Production prerequisites

The `cmd/api` binary refuses to boot under `APP_ENV=production` if any of the following are true (`internal/config/config.go`):

- `JWT_SECRET` is empty, the dev placeholder, or shorter than 32 chars
- `POSTGRES_PASSWORD` is the dev default
- `LOG_LEVEL` is `debug`
- `API_CORS_ORIGINS` is empty (would default-deny everything anyway, but the explicit refusal catches misconfigured deploys)

Generate a real JWT secret via `go run ./scripts/jwt_secret -raw`.

## Out of scope

We have not yet engaged a third-party pentester; that is recommended pre-public-launch and tracked in `docs/REVIEW.md` deferred items. Until then, the posture above is internal-review level.
