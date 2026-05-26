package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// Handlers wires login + signup + me on the api router.
type Handlers struct {
	Store   Store
	Issuer  *Issuer
	Limiter *RateLimiter // optional; nil = no rate limit
	Now     func() time.Time // injectable for tests; defaults to time.Now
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
	Token string `json:"token"`
	User  userOut `json:"user"`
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
		writeErr(w, http.StatusBadRequest, ErrInvalidEmail.Error())
		return
	}
	hash, err := HashPassword(c.Password)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), LookupTimeout)
	defer cancel()
	u, err := h.Store.CreateUser(ctx, c.Email, hash, TierFree)
	if err != nil {
		switch err {
		case ErrEmailTaken:
			writeErr(w, http.StatusConflict, err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	h.respondWithToken(w, u)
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
	u, err := h.Store.GetUserByEmail(ctx, c.Email)
	if err != nil {
		// Constant-time-ish: 401 even when user not found.
		writeErr(w, http.StatusUnauthorized, ErrInvalidCredentials.Error())
		return
	}
	if err := VerifyPassword(u.PasswordHash, c.Password); err != nil {
		writeErr(w, http.StatusUnauthorized, ErrInvalidCredentials.Error())
		return
	}
	_ = h.Store.TouchLastLogin(ctx, u.ID)
	h.respondWithToken(w, u)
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

func (h *Handlers) respondWithToken(w http.ResponseWriter, u User) {
	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	token, err := h.Issuer.Issue(u, now)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "token: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(sessionResp{
		Token: token,
		User:  userOut{ID: u.ID, Email: u.Email, Tier: u.Tier.String()},
	})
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
