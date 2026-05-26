package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRateLimiter_AllowsBurst(t *testing.T) {
	rl := NewRateLimiter(1.0, 5)
	defer rl.Close()
	for i := 0; i < 5; i++ {
		ok, _ := rl.Allow("1.1.1.1")
		if !ok {
			t.Fatalf("burst hit %d should pass", i)
		}
	}
	ok, retry := rl.Allow("1.1.1.1")
	if ok {
		t.Fatal("6th call should be denied")
	}
	if retry <= 0 {
		t.Fatalf("expected positive retry, got %s", retry)
	}
}

func TestRateLimiter_PerKeyIsolation(t *testing.T) {
	rl := NewRateLimiter(1.0, 2)
	defer rl.Close()
	for i := 0; i < 2; i++ {
		if ok, _ := rl.Allow("1.1.1.1"); !ok {
			t.Fatalf("hit %d on a should pass", i)
		}
	}
	if ok, _ := rl.Allow("1.1.1.1"); ok {
		t.Fatal("a third call should be denied")
	}
	// Different key, fresh budget.
	if ok, _ := rl.Allow("2.2.2.2"); !ok {
		t.Fatal("different key should not share budget")
	}
}

func TestRateLimiter_Refills(t *testing.T) {
	rl := NewRateLimiter(100.0, 1) // 1 burst, refills 100/s
	defer rl.Close()
	if ok, _ := rl.Allow("k"); !ok {
		t.Fatal("first call should pass")
	}
	if ok, _ := rl.Allow("k"); ok {
		t.Fatal("second call within ms should be denied")
	}
	time.Sleep(15 * time.Millisecond)
	if ok, _ := rl.Allow("k"); !ok {
		t.Fatal("after refill window, call should pass")
	}
}

func TestRateLimiter_Middleware429(t *testing.T) {
	rl := NewRateLimiter(0.01, 1) // very tight: 1 burst, ~100s refill
	defer rl.Close()

	called := 0
	h := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	}))

	mk := func() *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/auth/login", nil)
		r.RemoteAddr = "9.9.9.9:1234"
		return r
	}

	w1 := httptest.NewRecorder()
	h.ServeHTTP(w1, mk())
	if w1.Code != http.StatusOK {
		t.Fatalf("first call: expected 200, got %d", w1.Code)
	}

	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, mk())
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("second call: expected 429, got %d", w2.Code)
	}
	if w2.Header().Get("Retry-After") == "" {
		t.Error("Retry-After header missing on 429")
	}
	if called != 1 {
		t.Errorf("expected handler to fire once, got %d", called)
	}
}

// TestRateLimiter_KeyedMiddleware_PerUser confirms two authenticated
// users share no budget when keyed via UserKeyOrIP — one user blowing
// the budget can't starve another.
func TestRateLimiter_KeyedMiddleware_PerUser(t *testing.T) {
	rl := NewRateLimiter(0.01, 2)
	defer rl.Close()

	called := 0
	h := rl.MiddlewareKeyed(UserKeyOrIP)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusOK)
	}))

	mk := func(uid int64) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/simulate/SPX", nil)
		r.RemoteAddr = "1.1.1.1:1"
		ctx := context.WithValue(r.Context(), ctxKey{}, Claims{UserID: uid, Tier: TierFree})
		return r.WithContext(ctx)
	}

	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, mk(42))
		if w.Code != http.StatusOK {
			t.Fatalf("user 42 call %d: expected 200, got %d", i, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, mk(42))
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("user 42 over budget: expected 429, got %d", w.Code)
	}
	// Different user shares the IP but has its own budget.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, mk(99))
	if w.Code != http.StatusOK {
		t.Fatalf("user 99 must have fresh budget, got %d", w.Code)
	}
}

// TestRateLimiter_KeyedMiddleware_AnonymousFallthrough confirms requests
// with no claims use the IP fallback (so anonymous traffic still gets
// limited, just per IP).
func TestRateLimiter_KeyedMiddleware_AnonymousFallthrough(t *testing.T) {
	rl := NewRateLimiter(0.01, 1)
	defer rl.Close()
	h := rl.MiddlewareKeyed(UserKeyOrIP)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	mk := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.RemoteAddr = "5.5.5.5:1"
		return r
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, mk())
	if w.Code != http.StatusOK {
		t.Fatalf("first call: %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, mk())
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second call must 429 via ip key, got %d", w.Code)
	}
}
