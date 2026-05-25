package auth

import (
	"context"
	"net/http"
	"strings"
)

type ctxKey struct{}

// FromContext extracts Claims set by Middleware. Returns ok=false when
// no claims are present (request not authenticated).
func FromContext(ctx context.Context) (Claims, bool) {
	v := ctx.Value(ctxKey{})
	if v == nil {
		return Claims{}, false
	}
	c, ok := v.(Claims)
	return c, ok
}

// Middleware verifies the bearer token in Authorization header and
// stashes claims in the request context. Calls 401 on any failure.
//
// Use as: r.Use(auth.Middleware(issuer)) on a chi sub-router that
// wraps the protected routes. Auth-optional handlers can call
// FromContext to discover whether the request is authenticated.
func Middleware(issuer *Issuer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok := bearerToken(r)
			if tok == "" {
				writeErr(w, http.StatusUnauthorized, "missing bearer token")
				return
			}
			c, err := issuer.Verify(tok)
			if err != nil {
				writeErr(w, http.StatusUnauthorized, err.Error())
				return
			}
			ctx := context.WithValue(r.Context(), ctxKey{}, c)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// OptionalMiddleware behaves like Middleware but does NOT 401 on
// missing/invalid token — it just leaves the context unauthenticated.
// Useful for routes that surface different content for logged-in users
// without forcing login (e.g. landing page meta).
func OptionalMiddleware(issuer *Issuer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tok := bearerToken(r)
			if tok != "" {
				if c, err := issuer.Verify(tok); err == nil {
					ctx := context.WithValue(r.Context(), ctxKey{}, c)
					r = r.WithContext(ctx)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireTier returns a middleware that enforces a minimum tier. Place
// after Middleware so the claim is already stashed.
func RequireTier(min Tier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, ok := FromContext(r.Context())
			if !ok {
				writeErr(w, http.StatusUnauthorized, "missing claims")
				return
			}
			if c.Tier < min {
				writeErr(w, http.StatusForbidden, "tier too low")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		return ""
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}
