# 07 — Defense in depth

> Validated against commit `fb3ab84`.

Seven layers, none sufficient on its own. The ranking is hostile-traffic order: the further left a request gets, the more layers it has bypassed.

```
                        ┌────────────────────────────────────────────────┐
                        │                client traffic                   │
                        └────────────────────────────────────────────────┘
                                                 │
   ── Layer 1 ────────────────────────────────────────────────────────────
                       Per-IP rate limit on /auth/*
                       (5-burst, ~12s refill)
                                                 │
   ── Layer 2 ────────────────────────────────────────────────────────────
                       Per-user rate limit on protected REST
                       (60/min, burst 30; falls through to per-IP for anon)
                                                 │
   ── Layer 3 ────────────────────────────────────────────────────────────
                       Account lockout after 10 failed logins
                       (15-min temporary lock; correct password also refused)
                                                 │
   ── Layer 4 ────────────────────────────────────────────────────────────
                       Refresh-token family revocation
                       (replay of rotated token kills entire family)
                                                 │
   ── Layer 5 ────────────────────────────────────────────────────────────
                       HTTP body cap (1 MiB) + WS read limits (1–4 KiB)
                       (a hostile client can't pin server memory)
                                                 │
   ── Layer 6 ────────────────────────────────────────────────────────────
                       Security response headers
                       (HSTS, CSP, nosniff, DENY-frame, no-referrer, CORP)
                                                 │
   ── Layer 7 ────────────────────────────────────────────────────────────
                       Audit log + Prometheus metrics + alert rules
                       (paged escalation on suspicious patterns)
                                                 │
                                              handler
```

## Layer 1 — Per-IP rate limit on `/auth/*`

```
Source:   internal/auth/ratelimit.go (RateLimiter)
Wired:    cmd/api/main.go setupAuth — h.Limiter = NewRateLimiter(1.0/12.0, 5)
Applies:  /auth/signup, /auth/login   (Handlers.rateLimited middleware)
```

Token-bucket per remote IP. 5-burst with ~12s refill — generous enough that a real human never trips it; trips a brute-force attack on the second guess. Returns `429 Too Many Requests` + `Retry-After`.

Janitor goroutine evicts inactive buckets every 5 min ([`ratelimit.go:108`](../../internal/auth/ratelimit.go#L108)) so memory stays bounded.

## Layer 2 — Per-user rate limit on protected REST

```
Source:   internal/auth/ratelimit.go (MiddlewareKeyed + UserKeyOrIP)
Wired:    cmd/api/main.go — apiLimiter on the protected chi sub-router
Applies:  /api/simulate, /api/alerts/*, /api/backtest/run
```

Token-bucket keyed by JWT user id when claims are present, falls through to IP otherwise. 60/min, burst 30. Why a separate limit? Because `/api/backtest/run` carries a 30s server-side deadline; without per-user gating, a single account could fan out N concurrent backtest calls and saturate compute.

Anonymous traffic (no claims, e.g. `AUTH_ENABLED=false`) inherits per-IP isolation as a fallback ([`ratelimit.go`](../../internal/auth/ratelimit.go) `UserKeyOrIP`).

## Layer 3 — Account lockout

```
Source:   internal/auth/store.go (RecordLoginFailure / RecordLoginSuccess)
Wired:    Handlers.login enforces u.IsLocked(now) gate before VerifyPassword
Schema:   migration 0007 — failed_login_count + locked_until
Constants: LockoutThreshold=10, LockoutDuration=15min   (types.go)
```

Backstop for distributed credential-stuffing that rotates IPs against the same email. The per-IP limiter sees fresh IPs every attempt, so it never trips; the per-account counter accumulates regardless of source IP. After 10 failures the account is locked for 15 min; even the correct password is refused during the window. Audit + metrics emit `auth.login.locked_trip` (WARN) on the failing attempt that crossed the threshold, then `auth.login.locked_out` (WARN) on every subsequent attempt during the window.

Fire ordering: lockout check fires **before** `VerifyPassword`:
- avoids wasting bcrypt CPU on a locked account
- denies the attacker a timing oracle that distinguishes "locked" from "wrong password"

See [`02-auth.md`](02-auth.md) §"Login flow with lockout gate".

## Layer 4 — Refresh-token family revocation

```
Source:   internal/auth/refresh.go (ConsumeForRotation + RevokeFamily)
Wired:    Handlers.refresh — Inactive branch revokes family + audit reuse_detected
Schema:   migration 0006 — refresh_tokens.family_id
```

Canonical OAuth2 reuse-detection. Each refresh token carries `family_id` copied from its parent at rotation. `ConsumeForRotation` is a single `UPDATE … RETURNING` CAS — two concurrent calls with the same secret can both pass an earlier `Lookup`, but only one wins.

When the loser sees `ErrRefreshTokenInactive` (or any later replayer presents an already-revoked token), the handler revokes the **entire family** via `RevokeFamily(family_id)`. The legitimate user is forced to log in again — the right outcome when a leak is suspected, since neither the attacker nor the legitimate holder can know which side has the leaked copy.

Pages on `AuthRefreshReuseDetected` Prometheus alert (immediate, severity=page).

See [`02-auth.md`](02-auth.md) §"Refresh rotation + reuse detection" for the CAS diagram.

## Layer 5 — HTTP body + WS read limits

```
Source:
  internal/api/bodylimit.go             — global HTTP body cap (1 MiB)
  internal/api/ws.go                    — /ws/live SetReadLimit(4096)
  internal/replay/ws.go                 — /ws/replay SetReadLimit(1024)
Wired:    cmd/api/main.go — chi.Use(api.BodyLimit) on root router
```

Three caps. The HTTP cap is global; the WS caps are per-handler because the `coder/websocket` library exposes `SetReadLimit` after the upgrade.

| Surface | Cap | Why that number |
|---|---|---|
| HTTP request body (any chi route) | 1 MiB | Largest legitimate payload is `alerts.Rule` JSON, well under 16 KiB. 1 MiB is a wide guard. |
| `/ws/live` inbound | 4 KiB | Inbound shapes are subscribe / unsubscribe JSON. |
| `/ws/replay` inbound | 1 KiB | Inbound shapes are pause/resume/set_speed JSON. Even smaller. |

Each handler also imposes its own tighter `io.LimitReader` (4–16 KiB on the auth + alerts paths) — defence-in-defence. Layer 5 is a fallback for any future route that forgets to set its own.

`http.MaxBytesReader` returns `*http.MaxBytesError` on overflow, which the JSON decoder surfaces as a 400 Bad Request — visible to the client; not silently truncated.

## Layer 6 — Security response headers

```
Source:   internal/api/security_headers.go
Wired:    cmd/api/main.go — chi.Use(api.SecurityHeaders) before BodyLimit
```

| Header | Value | Protects against |
|---|---|---|
| `X-Content-Type-Options` | `nosniff` | MIME-type confusion attacks |
| `X-Frame-Options` | `DENY` | Clickjacking via iframe |
| `Referrer-Policy` | `no-referrer` | Token leakage in `Referer` to outbound links |
| `Content-Security-Policy` | `default-src 'none'; frame-ancestors 'none'` | Backs up X-Frame for modern browsers; api emits JSON only, no client-side execution context needed |
| `Cross-Origin-Resource-Policy` | `same-origin` | Backstop on cross-origin embed attempts |
| `Strict-Transport-Security` | `max-age=31536000; includeSubDomains` (only when TLS) | Browser pin to HTTPS |

HSTS is gated on `r.TLS != nil || X-Forwarded-Proto == "https"` so reverse-proxy deployments still flip it on, but local dev (`http://localhost`) doesn't get a header that would lock the browser into HTTPS for that hostname forever.

CSP `default-src 'none'` is correct **for the api binary** — the api never serves HTML or executable content, only JSON. If a future binary serves a SPA, override there.

## Layer 7 — Audit + metrics + alert rules

```
Source:
  internal/auth/audit.go        — AuditEvent + AuditSink + SlogAuditSink
  internal/auth/metrics.go      — Prometheus counters
  deploy/prometheus/flowgreeks.rules.yml — alert rules
```

Every security-relevant event lands in three places:

1. **slog audit log** (structured) — `kind`, `user_id`, `email`, `ip`, `user_agent`, `detail`, `occurred_at`. WARN on `refresh.reuse_detected`, `login.locked_trip`, `login.locked_out`. INFO otherwise.
2. **Prometheus counter** — bounded cardinality (no per-user labels). Counter + result label only.
3. **Prometheus alert rule** — pages humans on rate-of-change thresholds.

| Event | Audit kind | Counter | Alert rule |
|---|---|---|---|
| Login OK | `auth.login.ok` | `flowgreeks_auth_login_attempts_total{result=ok}` | — |
| Login fail | `auth.login.fail` | `…{result=fail}` | `AuthLoginFailureBurst` (warn, > 5/s for 2m) |
| Login lock trip | `auth.login.locked_trip` | `flowgreeks_auth_account_lockouts_total` | `AuthLockoutTripBurst` (page, > 0.5/s for 5m) |
| Login locked-out | `auth.login.locked_out` | `…{result=locked}` | (rolls into LoginFailureBurst) |
| Refresh reuse detected | `auth.refresh.reuse_detected` | `flowgreeks_auth_refresh_attempts_total{result=reuse_detected}` | `AuthRefreshReuseDetected` (page, immediate) |
| Webhook async error | — | `flowgreeks_alerts_webhook_async_errors_total` | (operator-defined SIEM rule) |

The slog log is the audit trail (WHAT + WHO + WHEN); the metrics are the alert surface (HOW MUCH); the rules turn metrics into pages.

## Outbound — SSRF guard

Not a request-side layer, but the same defense-in-depth posture for outbound traffic.

```
Source:   internal/alerts/delivery.go (NewWebhookSink validateWebhookURL)
Applied:  POST /api/alerts/rules with a webhook config — fails at sink construction
```

Refuses webhook URLs that resolve to:

```
loopback                    127.0.0.0/8, ::1
private (RFC 1918)          10.0.0.0/8, 172.16/12, 192.168/16
link-local unicast          169.254.0.0/16   ← cloud metadata!
link-local multicast        224.0.0.0/24-ish
interface-local multicast
unspecified                 0.0.0.0
CGNAT                       100.64.0.0/10
IPv6 ULA                    fc00::/7
site-local
```

Returns `ErrWebhookBlockedTarget` from `NewWebhookSink` so a hostile rule fails on `POST /api/alerts/rules` (400), not on first fire. The failure is immediate and visible to the rule author.

## Production refusals

Not a runtime layer, but worth listing here. `cmd/api` refuses to boot under `APP_ENV=production` if any of the following hold ([`internal/config/config.go`](../../internal/config/config.go)):

- `JWT_SECRET` empty, dev placeholder, or shorter than 32 chars
- `POSTGRES_PASSWORD` is the dev default
- `LOG_LEVEL=debug`
- `API_CORS_ORIGINS` empty (would default-deny everything anyway, but the explicit refusal catches misconfigured deploys)

`go run ./scripts/jwt_secret -raw` produces a real 32-byte secret to satisfy the guard.

## What this section does **not** cover

- Per-handler validation logic (input shape checks, etc) → grep handler files directly.
- TLS termination — that's the deployment layer's responsibility (reverse proxy / ingress); this binary doesn't terminate TLS itself.
- Kubernetes NetworkPolicy / cloud security groups — operator concern.

## Test coverage map

Layer-specific tests:

| Test | Covers |
|---|---|
| `TestRateLimiter_*` | Layer 1 + Layer 2 |
| `TestLogin_AccountLockoutAfterRepeatedFails` | Layer 3 |
| `TestLogin_SuccessClearsFailureCounter` | Layer 3 |
| `TestRefresh_ReuseDetectionRevokesFamily` | Layer 4 |
| `TestRefresh_DistinctLoginsHaveDistinctFamilies` | Layer 4 isolation |
| HTTP body limit — implicit via `chi` middleware test, no dedicated test | Layer 5 |
| `TestSecurityHeaders_BasicSet` | Layer 6 |
| `TestSecurityHeaders_HSTSOnHTTPSForwarded` | Layer 6 TLS gate |
| `TestNewWebhookSink_*` | SSRF guard |
| `TestProductionConfigGuard_*` (in `internal/config`) | Production refusals |
