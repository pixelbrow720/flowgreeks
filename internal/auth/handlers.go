package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// Handlers wires login + signup + me + refresh + logout on the api router.
type Handlers struct {
	Store        Store
	RefreshStore RefreshTokenStore // optional; nil = refresh flow disabled
	Issuer       *Issuer
	Limiter      *RateLimiter // optional; nil = no rate limit
	Audit        AuditSink    // optional; nil = audit logging disabled
	Now          func() time.Time // injectable for tests; defaults to time.Now
}

// Mount registers the auth REST surface on r. The middleware lives
// separately — see Middleware.
type RouterLike interface {
	Post(pattern string, h http.HandlerFunc)
	Get(pattern string, h http.HandlerFunc)
}

func (h *Handlers) Mount(r RouterLike) {
	r.Post("/auth/signup", h.rateLimited(h.signup))
	r.Post("/auth/login", h.rateLimited(h.login))
	r.Post("/auth/refresh", h.refresh)
	r.Post("/auth/logout", h.logout)
	// /auth/me is mounted separately by the api wiring because it
	// needs to live behind the JWT middleware.
}

// rateLimited wraps a handler with the configured RateLimiter, if any.
// Per-IP limit applies before any database work so brute-force traffic
// can't tie up Postgres connections.
func (h *Handlers) rateLimited(next http.HandlerFunc) http.HandlerFunc {
	if h.Limiter == nil {
		return next
	}
	wrapped := h.Limiter.Middleware(next)
	return wrapped.ServeHTTP
}

// MeHandler returns the /auth/me HTTP handler. Caller is expected to
// wrap it with Middleware so claims are present in context.
func (h *Handlers) MeHandler() http.HandlerFunc {
	return h.me
}

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type sessionResp struct {
	Token        string  `json:"token"`
	RefreshToken string  `json:"refresh_token,omitempty"`
	ExpiresIn    int     `json:"expires_in"` // access token lifetime in seconds
	User         userOut `json:"user"`
}

type refreshReq struct {
	RefreshToken string `json:"refresh_token"`
}

type userOut struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
	Tier  string `json:"tier"`
}

func (h *Handlers) signup(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	defer r.Body.Close()
	var c credentials
	if err := json.Unmarshal(body, &c); err != nil {
		writeErr(w, http.StatusBadRequest, "decode: "+err.Error())
		return
	}
	if !looksLikeEmail(c.Email) {
		recordSignup("fail")
		h.audit(r, AuditSignupFail, 0, c.Email, "invalid email")
		writeErr(w, http.StatusBadRequest, ErrInvalidEmail.Error())
		return
	}
	hash, err := HashPassword(c.Password)
	if err != nil {
		recordSignup("fail")
		h.audit(r, AuditSignupFail, 0, c.Email, "password too short")
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), LookupTimeout)
	defer cancel()
	u, err := h.Store.CreateUser(ctx, c.Email, hash, TierFree)
	if err != nil {
		switch err {
		case ErrEmailTaken:
			recordSignup("fail")
			h.audit(r, AuditSignupFail, 0, c.Email, "email taken")
			writeErr(w, http.StatusConflict, err.Error())
		default:
			recordSignup("fail")
			h.audit(r, AuditSignupFail, 0, c.Email, err.Error())
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	recordSignup("ok")
	h.audit(r, AuditSignupOK, u.ID, u.Email, "")
	h.respondWithToken(w, r, u, 0)
}

func (h *Handlers) login(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	defer r.Body.Close()
	var c credentials
	if err := json.Unmarshal(body, &c); err != nil {
		writeErr(w, http.StatusBadRequest, "decode: "+err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), LookupTimeout)
	defer cancel()
	now := h.now()
	u, err := h.Store.GetUserByEmail(ctx, c.Email)
	if err != nil {
		// Constant-time-ish: 401 even when user not found.
		recordLogin("fail")
		h.audit(r, AuditLoginFail, 0, c.Email, "unknown user")
		writeErr(w, http.StatusUnauthorized, ErrInvalidCredentials.Error())
		return
	}
	// Lockout gate: account is in a temporary lock window. Refuse
	// without comparing the password — both to short-circuit DB load
	// and to deny the attacker timing oracles. 429 with Retry-After
	// is the closest semantic match: "you've been told to wait".
	if u.IsLocked(now) {
		retry := time.Until(*u.LockedUntil).Round(time.Second)
		if retry < time.Second {
			retry = time.Second
		}
		w.Header().Set("Retry-After", strNum(int64(retry.Seconds())))
		recordLogin("locked")
		h.audit(r, AuditLoginLockedOut, u.ID, u.Email, "locked until "+u.LockedUntil.Format(time.RFC3339))
		writeErr(w, http.StatusTooManyRequests, ErrAccountLocked.Error())
		return
	}
	if err := VerifyPassword(u.PasswordHash, c.Password); err != nil {
		count, lockedUntil, _ := h.Store.RecordLoginFailure(ctx, u.ID, now)
		detail := "bad password"
		if lockedUntil != nil && lockedUntil.After(now) && count >= LockoutThreshold {
			detail = "bad password; account locked until " + lockedUntil.Format(time.RFC3339)
			recordLockoutTrip()
			h.audit(r, AuditLoginLockedTrip, u.ID, u.Email, detail)
		} else {
			h.audit(r, AuditLoginFail, u.ID, u.Email, detail)
		}
		recordLogin("fail")
		writeErr(w, http.StatusUnauthorized, ErrInvalidCredentials.Error())
		return
	}
	_ = h.Store.RecordLoginSuccess(ctx, u.ID)
	_ = h.Store.TouchLastLogin(ctx, u.ID)
	recordLogin("ok")
	h.audit(r, AuditLoginOK, u.ID, u.Email, "")
	h.respondWithToken(w, r, u, 0)
}

// now returns the current time, allowing tests to inject a clock.
func (h *Handlers) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handlers) me(w http.ResponseWriter, r *http.Request) {
	c, ok := FromContext(r.Context())
	if !ok {
		writeErr(w, http.StatusUnauthorized, "no claims in context")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), LookupTimeout)
	defer cancel()
	u, err := h.Store.GetUserByID(ctx, c.UserID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(userOut{ID: u.ID, Email: u.Email, Tier: u.Tier.String()})
}

func (h *Handlers) respondWithToken(w http.ResponseWriter, r *http.Request, u User, familyID int64) {
	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	access, err := h.Issuer.Issue(u, now)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token: "+err.Error())
		return
	}
	resp := sessionResp{
		Token:     access,
		ExpiresIn: int(AccessTokenTTL.Seconds()),
		User:      userOut{ID: u.ID, Email: u.Email, Tier: u.Tier.String()},
	}
	if h.RefreshStore != nil {
		secret, err := generateRefreshSecret()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "refresh secret: "+err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), LookupTimeout)
		defer cancel()
		if _, _, err := h.RefreshStore.Create(ctx, u.ID, familyID, hashRefreshSecret(secret), now.Add(RefreshTokenTTL)); err != nil {
			writeErr(w, http.StatusInternalServerError, "refresh persist: "+err.Error())
			return
		}
		resp.RefreshToken = secret
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// refresh exchanges a refresh token for a fresh access token + a NEW
// refresh token. The presented refresh token is revoked atomically so a
// stolen token cannot be used twice — a clean rotation defeats replay.
//
// Reuse detection: if the presented token exists but is already revoked
// or expired, the chain it belongs to is treated as compromised and
// the entire family is revoked. The legitimate user will see their
// next refresh fail and have to log in again — which is the right
// outcome when a leak is suspected.
//
// On rotation failure (token unknown / revoked / expired) we 401, never
// 200, so a leaked token can't degrade silently.
func (h *Handlers) refresh(w http.ResponseWriter, r *http.Request) {
	if h.RefreshStore == nil {
		writeErr(w, http.StatusNotImplemented, "refresh disabled: no store configured")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	defer r.Body.Close()
	var req refreshReq
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "decode: "+err.Error())
		return
	}
	if strings.TrimSpace(req.RefreshToken) == "" {
		writeErr(w, http.StatusBadRequest, "refresh_token required")
		return
	}
	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	ctx, cancel := context.WithTimeout(r.Context(), LookupTimeout)
	defer cancel()
	rec, err := h.RefreshStore.ConsumeForRotation(ctx, hashRefreshSecret(req.RefreshToken), now)
	if err != nil {
		switch err {
		case ErrRefreshTokenInactive:
			// rec carries the offending row — kill its family and audit
			// loud. This is the canonical reuse-detection branch.
			if rec.FamilyID != 0 {
				_ = h.RefreshStore.RevokeFamily(ctx, rec.FamilyID)
			}
			recordRefresh("reuse_detected")
			h.audit(r, AuditRefreshReuseDetected, rec.UserID, "",
				"family revoked: id="+strNum(rec.FamilyID))
			writeErr(w, http.StatusUnauthorized, ErrRefreshTokenInactive.Error())
		default:
			recordRefresh("fail")
			h.audit(r, AuditRefreshFail, 0, "", err.Error())
			writeErr(w, http.StatusUnauthorized, ErrInvalidToken.Error())
		}
		return
	}
	u, err := h.Store.GetUserByID(ctx, rec.UserID)
	if err != nil {
		recordRefresh("fail")
		h.audit(r, AuditRefreshFail, rec.UserID, "", "user gone")
		writeErr(w, http.StatusUnauthorized, "user not found")
		return
	}
	recordRefresh("ok")
	h.audit(r, AuditRefreshOK, u.ID, u.Email, "")
	h.respondWithToken(w, r, u, rec.FamilyID)
}

// logout revokes the presented refresh token. The access token, being
// stateless, will continue to work until its 1h TTL — clients should
// drop it from local state immediately. For full session kill on a
// stolen device, use POST /auth/logout-all (TODO when frontend lands).
func (h *Handlers) logout(w http.ResponseWriter, r *http.Request) {
	if h.RefreshStore == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	defer r.Body.Close()
	// Idempotent — empty body still succeeds so frontend logout
	// flow doesn't error on "already logged out".
	if len(bytes.TrimSpace(body)) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req refreshReq
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "decode: "+err.Error())
		return
	}
	if strings.TrimSpace(req.RefreshToken) == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), LookupTimeout)
	defer cancel()
	rec, err := h.RefreshStore.Lookup(ctx, hashRefreshSecret(req.RefreshToken))
	if err == nil {
		_ = h.RefreshStore.Revoke(ctx, rec.ID)
		h.audit(r, AuditLogout, rec.UserID, "", "")
	}
	recordLogout()
	w.WriteHeader(http.StatusNoContent)
}

// audit emits an event to the configured sink, if any. Always
// non-blocking from the handler's perspective — sink implementations
// are responsible for not stalling the request.
func (h *Handlers) audit(r *http.Request, kind AuditKind, userID int64, email, detail string) {
	if h.Audit == nil {
		return
	}
	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	h.Audit.Emit(r.Context(), AuditEvent{
		Kind:       kind,
		UserID:     userID,
		Email:      strings.ToLower(strings.TrimSpace(email)),
		IP:         clientIP(r),
		UserAgent:  r.UserAgent(),
		Detail:     detail,
		OccurredAt: now,
	})
}

// clientIP picks a sensible best-effort IP from the request. Honours
// X-Forwarded-For first hop when present (the LB / ingress puts the
// real client there); falls back to RemoteAddr.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	if ra := r.RemoteAddr; ra != "" {
		// Strip trailing :port — IPv6 brackets handled.
		if ra[0] == '[' {
			if end := strings.IndexByte(ra, ']'); end > 0 {
				return ra[1:end]
			}
		}
		if i := strings.LastIndexByte(ra, ':'); i > 0 {
			return ra[:i]
		}
		return ra
	}
	return ""
}

func looksLikeEmail(e string) bool {
	e = strings.TrimSpace(e)
	if len(e) < 3 || !strings.Contains(e, "@") || !strings.Contains(e, ".") {
		return false
	}
	return true
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]string{"error": msg})
	_, _ = w.Write(b)
}
