# 02 — Auth

> Validated against commit `7e4cee3`.
>
> Source files referenced throughout:
> - [`internal/auth/handlers.go`](../../internal/auth/handlers.go) — HTTP handlers
> - [`internal/auth/jwt.go`](../../internal/auth/jwt.go) — Issuer + Verify
> - [`internal/auth/store.go`](../../internal/auth/store.go) — `users` persistence
> - [`internal/auth/refresh.go`](../../internal/auth/refresh.go) — refresh token persistence + `ConsumeForRotation`
> - [`internal/auth/audit.go`](../../internal/auth/audit.go) — `AuditEvent` + `AuditSink`
> - [`internal/auth/metrics.go`](../../internal/auth/metrics.go) — Prometheus counters
> - [`internal/auth/ratelimit.go`](../../internal/auth/ratelimit.go) — per-IP + per-user limiter

## Session model

```
                                        access JWT (HS256, issuer=flowgreeks, 1h TTL)
                                        ────────────────────────────────────────────► stateless
                                        ────────────────────────────────────────────► used as Bearer
                                                                                      verified by
                                                                                      auth.Middleware
                                        ▲
                                        │
                            issued by   │
                            Issuer.Issue (jwt.go)
                                        │
                                        │
client ──── login/signup/refresh ──────►┤
                                        │
                            issued by   │
                            generateRefreshSecret (refresh.go:170)
                                        │
                                        ▼
                                        refresh secret (32 random bytes hex, 30d TTL)
                                        ────────────────────────────────────────────► stored as
                                                                                      SHA-256 hash in
                                                                                      refresh_tokens
                                                                                      with family_id

                                        carries family_id from prior token (or
                                        own row id when first in family)
```

Two TTL constants in [`jwt.go`](../../internal/auth/jwt.go):

```
AccessTokenTTL  = 1 * time.Hour
RefreshTokenTTL = 30 * 24 * time.Hour
```

## Sign-up flow

```
POST /auth/signup
  body: {email, password}
       │
       ▼
Handlers.signup
  - validate looksLikeEmail
  - HashPassword (bcrypt cost 10)
  - Store.CreateUser (returns ErrEmailTaken if duplicate)
  - audit AuditSignupOK | AuditSignupFail
  - metrics: flowgreeks_auth_signup_attempts_total{result=ok|fail}
       │
       ▼
respondWithToken
  - issue access JWT
  - if RefreshStore != nil: generate secret + store SHA-256 + hand back to client
       │
       ▼
200 {token, refresh_token, expires_in, user}
```

Citation: [`handlers.go:78`](../../internal/auth/handlers.go#L78).

## Login flow with lockout gate

```
POST /auth/login
  body: {email, password}
       │
       ▼
Handlers.login
  - GetUserByEmail
       │
       ├─ user not found? ──► AuditLoginFail + metric "fail" + 401
       │
       │ user found
       ▼
  - u.IsLocked(now)?
       │
       ├─ locked ──► Retry-After header
       │            AuditLoginLockedOut + metric "locked" + 429
       │
       │ not locked
       ▼
  - VerifyPassword(hash, plain)
       │
       ├─ mismatch ──► RecordLoginFailure (UPDATE failed_login_count + 1)
       │              if count >= LockoutThreshold (10):
       │                   set locked_until = now + 15min
       │                   AuditLoginLockedTrip
       │                   metric account_lockouts++
       │              else AuditLoginFail
       │              metric "fail" + 401
       │
       │ password ok
       ▼
  - RecordLoginSuccess  (UPDATE failed_login_count=0, locked_until=NULL)
  - TouchLastLogin
  - AuditLoginOK + metric "ok"
       │
       ▼
respondWithToken (same as signup) → 200
```

Constants ([`types.go`](../../internal/auth/types.go)):

```
LockoutThreshold  = 10
LockoutDuration   = 15 * time.Minute
```

Implementation: [`handlers.go:119`](../../internal/auth/handlers.go#L119). The `RecordLoginFailure` UPDATE is atomic ([`store.go`](../../internal/auth/store.go)) — concurrent failures from credential stuffing can't undercount.

The lockout gate fires **before** `VerifyPassword`, so:
- a locked account doesn't waste DB load on bcrypt comparison
- the attacker doesn't get a timing oracle that distinguishes "locked" from "wrong password"
- a guess-after-lockout (the exact case we're protecting against) gets rejected even if the password is now correct

## Refresh rotation + reuse detection

```
POST /auth/refresh
  body: {refresh_token: "<hex secret>"}
       │
       ▼
Handlers.refresh
  - hashRefreshSecret (SHA-256 of secret)
  - RefreshStore.ConsumeForRotation(hash, now)

      ┌──────────────────────────────────────────────┐
      │  UPDATE refresh_tokens                       │
      │     SET revoked_at = $now                    │
      │   WHERE token_hash = $hash                   │
      │     AND revoked_at IS NULL                   │
      │     AND expires_at > $now                    │
      │   RETURNING id, user_id, family_id, ...      │
      └──────────────────────────────────────────────┘

  Three outcomes:
       │
       ├─ row updated (won the CAS) ─────► happy path
       │
       ├─ no row matched + nothing in Lookup ──► ErrRefreshTokenNotFound
       │                                          metric "fail" + 401
       │
       └─ no row matched + Lookup returns row ─► ErrRefreshTokenInactive
                                                  ┌────────────────────────┐
                                                  │ REUSE DETECTED         │
                                                  │ - RevokeFamily(family) │
                                                  │ - audit reuse_detected │
                                                  │   (WARN level)         │
                                                  │ - metric reuse_detected│
                                                  │ - 401                  │
                                                  └────────────────────────┘
                                                  legitimate user is now
                                                  force-logged-out

  on happy path:
  - GetUserByID(rec.UserID)
  - audit AuditRefreshOK + metric "ok"
       │
       ▼
respondWithToken(u, familyID = rec.FamilyID)
  - new access JWT
  - new refresh secret
  - RefreshStore.Create with familyID copied from parent
       │
       ▼
200 {token, refresh_token, expires_in, user}
```

`ConsumeForRotation` is the **single point of atomicity**. Two concurrent calls with the same refresh secret can both pass an earlier `Lookup`, but only one wins the CAS — the loser sees `ErrRefreshTokenInactive` with `rec.FamilyID` populated, which the handler uses to revoke the family. Citation: [`refresh.go:154`](../../internal/auth/refresh.go#L154).

## Family lifecycle (refresh tokens)

```
                  login
                    │
                    ▼
            ┌───────────────┐
            │ token A       │
            │ family_id = A │   (first row → set family_id = id)
            └───────┬───────┘
                    │ rotation
                    ▼
            ┌───────────────┐
            │ token A revoked
            │ token B issued│
            │ family_id = A │
            └───────┬───────┘
                    │ rotation
                    ▼
            ┌───────────────┐
            │ token B revoked
            │ token C issued│
            │ family_id = A │
            └───────┬───────┘
                    │
                    │ ATTACKER replays token B
                    ▼
            ┌───────────────────────────────────┐
            │ ConsumeForRotation(B) → Inactive  │
            │   (B is revoked)                  │
            │ rec.FamilyID = A                  │
            │ RevokeFamily(A) →                 │
            │   marks A, B, C as revoked        │
            └───────────────────────────────────┘
                    │
                    ▼
       legitimate client tries to use C → 401
       attacker also rejected
       audit reuse_detected fires PagerDuty via
       AuthRefreshReuseDetected Prometheus alert
       user must re-login
```

## Logout

```
POST /auth/logout
  body: {refresh_token} | empty
       │
       ▼
Handlers.logout
  - empty body? → 204 (idempotent)
  - Lookup hash → if found, Revoke that single row
  - audit AuditLogout + metric logouts_total
       │
       ▼
204 No Content
```

Logout is **single-token revoke**, not family-revoke. The intent is "this device's session, not all my devices." For the all-devices kill switch, a future `/auth/logout-all` would call `RevokeAllForUser` (not yet wired — see TODO in [`handlers.go:307`](../../internal/auth/handlers.go#L307)).

## Middleware + tier gate

```
                                         /auth/me
                                         /api/simulate
                                         /api/alerts/*
                                         /api/backtest/run
                                              │
                                              ▼
                          ┌─────────────────────────────────────┐
                          │ chi middleware stack:               │
                          │   RequestID                         │
                          │   RealIP                            │
                          │   Recoverer                         │
                          │   traceMiddleware                   │
                          │   requestLogger                     │
                          │   SecurityHeaders                   │
                          │   corsMiddleware                    │
                          │   BodyLimit (1 MiB)                 │
                          │   MetricsMiddleware                 │
                          └─────────────────────────────────────┘
                                              │
                                              ▼
                          ┌─────────────────────────────────────┐
                          │ protected sub-router:               │
                          │   if AUTH_ENABLED:                  │
                          │     auth.Middleware(issuer)         │
                          │       - parse Bearer                │
                          │       - issuer.Verify (HS256 only)  │
                          │       - put Claims in context       │
                          │   apiLimiter.MiddlewareKeyed        │
                          │     keyFn = UserKeyOrIP             │
                          │       - "u:<uid>" if Claims         │
                          │       - "ip:<remote>" else          │
                          │     60 req/min, burst 30            │
                          └─────────────────────────────────────┘
                                              │
                                              ▼
                                          handler
```

Wiring at [`cmd/api/main.go`](../../cmd/api/main.go) around lines 140-160.

`Issuer.Verify` ([`jwt.go`](../../internal/auth/jwt.go)) pins `jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()})` and `jwt.WithIssuer("flowgreeks")` — alg-confusion downgrade is closed; tokens minted by another service sharing the secret can't authenticate here.

## Audit + metrics dual telemetry

Every event is emitted twice:

| Event | Audit kind (slog) | Prometheus counter | Level |
|---|---|---|---|
| Login OK | `auth.login.ok` | `flowgreeks_auth_login_attempts_total{result=ok}` | INFO |
| Login fail | `auth.login.fail` | `…{result=fail}` | INFO |
| Login locked-out (already) | `auth.login.locked_out` | `…{result=locked}` | **WARN** |
| Login lock trip | `auth.login.locked_trip` | `flowgreeks_auth_account_lockouts_total` | **WARN** |
| Signup OK | `auth.signup.ok` | `flowgreeks_auth_signup_attempts_total{result=ok}` | INFO |
| Signup fail | `auth.signup.fail` | `…{result=fail}` | INFO |
| Refresh OK | `auth.refresh.ok` | `flowgreeks_auth_refresh_attempts_total{result=ok}` | INFO |
| Refresh fail | `auth.refresh.fail` | `…{result=fail}` | INFO |
| Refresh reuse detected | `auth.refresh.reuse_detected` | `…{result=reuse_detected}` | **WARN** |
| Logout | `auth.logout` | `flowgreeks_auth_logouts_total` | INFO |

Pair with the Prometheus rules ([`deploy/prometheus/flowgreeks.rules.yml`](../../deploy/prometheus/flowgreeks.rules.yml)):

- `AuthLoginFailureBurst` — > 5/s for 2m — distributed brute force
- `AuthLockoutTripBurst` — > 0.5 lockouts/s for 5m — credential-stuffing run
- `AuthRefreshReuseDetected` — page on any reuse_detected event — leaked token

## Schema (migrations 0003, 0005, 0006, 0007)

```
users
─────────────────────────────────────
  id                 BIGSERIAL PK
  email              CITEXT UNIQUE
  password_hash      TEXT (bcrypt)
  tier               SMALLINT (0=free, 1=recon, 2=edge, 3=quant)
  created_at         TIMESTAMPTZ
  updated_at         TIMESTAMPTZ
  last_login_at      TIMESTAMPTZ NULL
  failed_login_count INTEGER NOT NULL DEFAULT 0      -- mig 0007
  locked_until       TIMESTAMPTZ NULL                 -- mig 0007

refresh_tokens
─────────────────────────────────────
  id            BIGSERIAL PK
  user_id       BIGINT FK users.id
  family_id     BIGINT NOT NULL                       -- mig 0006
  token_hash    BYTEA (SHA-256 of secret)
  expires_at    TIMESTAMPTZ
  revoked_at    TIMESTAMPTZ NULL
  created_at    TIMESTAMPTZ
  last_used_at  TIMESTAMPTZ NULL
  index on (token_hash) UNIQUE
  index on (family_id)
```

The plaintext refresh secret never lives at rest — only its SHA-256 digest. A snapshot of `refresh_tokens` is useless for forging sessions on its own.

## Test coverage map

| Test | Covers |
|---|---|
| `TestSignupAndLoginFlow` | signup, duplicate, login, wrong-pwd, /auth/me |
| `TestRefresh_RotatesToken` | happy path |
| `TestRefresh_OldTokenRevokedAfterRotation` | rotated token can't be used twice |
| `TestRefresh_ReuseDetectionRevokesFamily` | replay → family kill |
| `TestRefresh_DistinctLoginsHaveDistinctFamilies` | family isolation |
| `TestRefresh_ExpiredTokenRejects` | expiry path |
| `TestLogin_AccountLockoutAfterRepeatedFails` | 10-fail trip + 429 + correct-password-still-locked |
| `TestLogin_SuccessClearsFailureCounter` | good login resets counter |
| `TestRateLimiter_KeyedMiddleware_PerUser` | per-user isolation |
| `TestRateLimiter_KeyedMiddleware_AnonymousFallthrough` | IP fallback |

All in `internal/auth/auth_test.go`, `refresh_test.go`, `ratelimit_test.go`.
