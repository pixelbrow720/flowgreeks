package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// fakeStore is an in-memory Store for handler/middleware tests.
type fakeStore struct {
	mu   sync.Mutex
	rows map[string]*User
	id   int64
}

func newFakeStore() *fakeStore {
	return &fakeStore{rows: map[string]*User{}}
}

func (s *fakeStore) CreateUser(_ context.Context, email, hash string, tier Tier) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	em := strings.ToLower(strings.TrimSpace(email))
	if _, ok := s.rows[em]; ok {
		return User{}, ErrEmailTaken
	}
	s.id++
	u := User{ID: s.id, Email: em, PasswordHash: hash, Tier: tier,
		CreatedAt: time.Now(), UpdatedAt: time.Now()}
	s.rows[em] = &u
	return u, nil
}

func (s *fakeStore) GetUserByEmail(_ context.Context, email string) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.rows[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return *u, nil
}

func (s *fakeStore) GetUserByID(_ context.Context, id int64) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.rows {
		if u.ID == id {
			return *u, nil
		}
	}
	return User{}, ErrUserNotFound
}

func (s *fakeStore) TouchLastLogin(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.rows {
		if u.ID == id {
			now := time.Now()
			u.LastLoginAt = &now
			return nil
		}
	}
	return ErrUserNotFound
}

func (s *fakeStore) RecordLoginFailure(_ context.Context, id int64, now time.Time) (int, *time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.rows {
		if u.ID == id {
			u.FailedLoginCount++
			if u.FailedLoginCount >= LockoutThreshold {
				lock := now.Add(LockoutDuration)
				u.LockedUntil = &lock
			}
			return u.FailedLoginCount, u.LockedUntil, nil
		}
	}
	return 0, nil, ErrUserNotFound
}

func (s *fakeStore) RecordLoginSuccess(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.rows {
		if u.ID == id {
			u.FailedLoginCount = 0
			u.LockedUntil = nil
			return nil
		}
	}
	return ErrUserNotFound
}

func TestHashAndVerify(t *testing.T) {
	if _, err := HashPassword("short"); err != ErrPasswordTooShort {
		t.Errorf("expected ErrPasswordTooShort, got %v", err)
	}
	hash, err := HashPassword("supersecret")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPassword(hash, "supersecret"); err != nil {
		t.Errorf("verify should succeed, got %v", err)
	}
	if err := VerifyPassword(hash, "wrong"); err != ErrInvalidCredentials {
		t.Errorf("verify should ErrInvalidCredentials, got %v", err)
	}
}

func TestIssuerRoundTrip(t *testing.T) {
	iss := NewIssuer("test-secret")
	now := time.Now()
	u := User{ID: 42, Email: "a@b.com", Tier: TierEdge}
	tok, err := iss.Issue(u, now)
	if err != nil {
		t.Fatal(err)
	}
	c, err := iss.Verify(tok)
	if err != nil {
		t.Fatal(err)
	}
	if c.UserID != 42 || c.Tier != TierEdge {
		t.Errorf("claims mismatch: %+v", c)
	}
}

func TestIssuerExpired(t *testing.T) {
	iss := NewIssuer("s")
	tok, _ := iss.Issue(User{ID: 1, Tier: TierFree}, time.Now().Add(-TokenTTL-time.Hour))
	if _, err := iss.Verify(tok); err != ErrInvalidToken {
		t.Errorf("expected ErrInvalidToken on expired token, got %v", err)
	}
}

func TestIssuerBadSecret(t *testing.T) {
	iss := NewIssuer("s")
	tok, _ := iss.Issue(User{ID: 1}, time.Now())
	other := NewIssuer("different")
	if _, err := other.Verify(tok); err != ErrInvalidToken {
		t.Errorf("expected ErrInvalidToken on bad secret, got %v", err)
	}
}

// helper: serve the handlers behind a chi router so test routes match
// production wiring.
func serve(t *testing.T, h *Handlers, iss *Issuer) *httptest.Server {
	t.Helper()
	r := chi.NewRouter()
	h.Mount(r)
	r.With(Middleware(iss)).Get("/auth/me", h.me)
	r.With(Middleware(iss)).Get("/protected", func(w http.ResponseWriter, r *http.Request) {
		c, _ := FromContext(r.Context())
		_ = json.NewEncoder(w).Encode(map[string]any{"uid": c.UserID})
	})
	r.With(Middleware(iss), RequireTier(TierEdge)).Get("/edge", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return httptest.NewServer(r)
}

func TestSignupAndLoginFlow(t *testing.T) {
	store := newFakeStore()
	iss := NewIssuer("test-secret")
	h := &Handlers{Store: store, Issuer: iss}
	srv := serve(t, h, iss)
	defer srv.Close()

	// Signup OK
	body, _ := json.Marshal(credentials{Email: "a@b.com", Password: "supersecret"})
	resp, _ := http.Post(srv.URL+"/auth/signup", "application/json", bytes.NewReader(body))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("signup expected 200, got %d", resp.StatusCode)
	}
	var sr sessionResp
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if sr.Token == "" {
		t.Error("empty token")
	}

	// Duplicate email → 409
	resp, _ = http.Post(srv.URL+"/auth/signup", "application/json", bytes.NewReader(body))
	if resp.StatusCode != http.StatusConflict {
		t.Errorf("expected 409 on duplicate, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Login OK
	resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(body))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("login expected 200, got %d", resp.StatusCode)
	}
	var sr2 sessionResp
	_ = json.NewDecoder(resp.Body).Decode(&sr2)
	resp.Body.Close()

	// Login wrong password → 401
	bad, _ := json.Marshal(credentials{Email: "a@b.com", Password: "wrongwrong"})
	resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(bad))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("login wrong pwd: expected 401, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Login unknown email → 401 (not 404; constant-time-ish)
	unk, _ := json.Marshal(credentials{Email: "x@y.com", Password: "supersecret"})
	resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(unk))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("login unknown: expected 401, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Protected route requires bearer
	resp, _ = http.Get(srv.URL + "/protected")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("missing token expected 401, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Protected route with valid bearer
	req, _ := http.NewRequest("GET", srv.URL+"/protected", nil)
	req.Header.Set("Authorization", "Bearer "+sr2.Token)
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("protected with token expected 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// /auth/me returns user info
	req, _ = http.NewRequest("GET", srv.URL+"/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+sr2.Token)
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/auth/me expected 200, got %d", resp.StatusCode)
	}
	var u userOut
	_ = json.NewDecoder(resp.Body).Decode(&u)
	resp.Body.Close()
	if u.Email != "a@b.com" {
		t.Errorf("me email mismatch: %v", u.Email)
	}
}

func TestRequireTier(t *testing.T) {
	store := newFakeStore()
	iss := NewIssuer("s")
	h := &Handlers{Store: store, Issuer: iss}
	srv := serve(t, h, iss)
	defer srv.Close()

	// Free user signup → tier=free
	body, _ := json.Marshal(credentials{Email: "free@x.com", Password: "supersecret"})
	resp, _ := http.Post(srv.URL+"/auth/signup", "application/json", bytes.NewReader(body))
	var sr sessionResp
	_ = json.NewDecoder(resp.Body).Decode(&sr)
	resp.Body.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/edge", nil)
	req.Header.Set("Authorization", "Bearer "+sr.Token)
	resp, _ = http.DefaultClient.Do(req)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("free user on /edge: expected 403, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestSignupBadEmailAndPassword(t *testing.T) {
	store := newFakeStore()
	iss := NewIssuer("s")
	h := &Handlers{Store: store, Issuer: iss}
	srv := serve(t, h, iss)
	defer srv.Close()

	body, _ := json.Marshal(credentials{Email: "not-an-email", Password: "supersecret"})
	resp, _ := http.Post(srv.URL+"/auth/signup", "application/json", bytes.NewReader(body))
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad email expected 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	body, _ = json.Marshal(credentials{Email: "a@b.com", Password: "short"})
	resp, _ = http.Post(srv.URL+"/auth/signup", "application/json", bytes.NewReader(body))
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("short pwd expected 400, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

// TestLogin_AccountLockoutAfterRepeatedFails confirms that hammering
// the wrong password locks the account after LockoutThreshold attempts
// and that subsequent attempts (even with the correct password) are
// rejected with 429 + Retry-After until the lock window expires.
func TestLogin_AccountLockoutAfterRepeatedFails(t *testing.T) {
	store := newFakeStore()
	iss := NewIssuer("s")
	h := &Handlers{Store: store, Issuer: iss}
	srv := serve(t, h, iss)
	defer srv.Close()

	// Seed account.
	body, _ := json.Marshal(credentials{Email: "victim@x.com", Password: "supersecret"})
	resp, _ := http.Post(srv.URL+"/auth/signup", "application/json", bytes.NewReader(body))
	resp.Body.Close()

	// Hit the wrong password LockoutThreshold times.
	bad, _ := json.Marshal(credentials{Email: "victim@x.com", Password: "wrong-pwd"})
	for i := 0; i < LockoutThreshold; i++ {
		resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(bad))
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, resp.StatusCode)
		}
		resp.Body.Close()
	}

	// One more bad attempt — must now be 429 (locked).
	resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(bad))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("post-lock attempt expected 429, got %d", resp.StatusCode)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Error("Retry-After header missing on 429")
	}
	resp.Body.Close()

	// Even the CORRECT password must be locked out — this is the
	// canonical attacker-defense behavior. They guessed the password
	// after the lock tripped; we still refuse until the window passes.
	resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(body))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("correct password during lock expected 429, got %d", resp.StatusCode)
	}
	resp.Body.Close()
}

// TestLogin_SuccessClearsFailureCounter confirms a good password reset
// the failure tally so a forgetful real user never accidentally trips
// the lock across normal use.
func TestLogin_SuccessClearsFailureCounter(t *testing.T) {
	store := newFakeStore()
	iss := NewIssuer("s")
	h := &Handlers{Store: store, Issuer: iss}
	srv := serve(t, h, iss)
	defer srv.Close()

	good, _ := json.Marshal(credentials{Email: "ok@x.com", Password: "supersecret"})
	resp, _ := http.Post(srv.URL+"/auth/signup", "application/json", bytes.NewReader(good))
	resp.Body.Close()

	// 9 fails (one short of threshold).
	bad, _ := json.Marshal(credentials{Email: "ok@x.com", Password: "wrong-pwd"})
	for i := 0; i < LockoutThreshold-1; i++ {
		resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(bad))
		resp.Body.Close()
	}

	// Successful login resets the count.
	resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(good))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("good login expected 200, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// Now 9 more bad attempts must NOT lock.
	for i := 0; i < LockoutThreshold-1; i++ {
		resp, _ = http.Post(srv.URL+"/auth/login", "application/json", bytes.NewReader(bad))
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("attempt %d expected 401, got %d", i+1, resp.StatusCode)
		}
		resp.Body.Close()
	}
}
