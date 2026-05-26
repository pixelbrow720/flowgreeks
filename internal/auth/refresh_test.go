package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// fakeUserStore is a minimal Store impl for handler tests. Production
// uses PgStore; this avoids needing a live database for unit tests.
type fakeUserStore struct {
	mu    sync.Mutex
	users map[int64]User
	byEmail map[string]int64
	next  int64
}

func newFakeUserStore() *fakeUserStore {
	return &fakeUserStore{
		users:   make(map[int64]User),
		byEmail: make(map[string]int64),
		next:    1,
	}
}

func (s *fakeUserStore) CreateUser(_ context.Context, email, hash string, tier Tier) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byEmail[email]; ok {
		return User{}, ErrEmailTaken
	}
	id := s.next
	s.next++
	u := User{ID: id, Email: email, PasswordHash: hash, Tier: tier, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	s.users[id] = u
	s.byEmail[email] = id
	return u, nil
}

func (s *fakeUserStore) GetUserByEmail(_ context.Context, email string) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byEmail[email]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return s.users[id], nil
}

func (s *fakeUserStore) GetUserByID(_ context.Context, id int64) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return User{}, ErrUserNotFound
	}
	return u, nil
}

func (s *fakeUserStore) TouchLastLogin(_ context.Context, _ int64) error { return nil }

func (s *fakeUserStore) RecordLoginFailure(_ context.Context, id int64, now time.Time) (int, *time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return 0, nil, ErrUserNotFound
	}
	u.FailedLoginCount++
	if u.FailedLoginCount >= LockoutThreshold {
		lock := now.Add(LockoutDuration)
		u.LockedUntil = &lock
	}
	s.users[id] = u
	return u.FailedLoginCount, u.LockedUntil, nil
}

func (s *fakeUserStore) RecordLoginSuccess(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return ErrUserNotFound
	}
	u.FailedLoginCount = 0
	u.LockedUntil = nil
	s.users[id] = u
	return nil
}

// build wires a chi router with the auth handlers using in-memory stores.
func build(t *testing.T) (*chi.Mux, *Handlers, *fakeUserStore, *MemoryRefreshTokenStore) {
	t.Helper()
	users := newFakeUserStore()
	refresh := NewMemoryRefreshTokenStore()
	hash, err := HashPassword("a-real-password")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := users.CreateUser(context.Background(), "test@flowgreeks.com", hash, TierFree); err != nil {
		t.Fatalf("seed: %v", err)
	}
	h := &Handlers{
		Store:        users,
		RefreshStore: refresh,
		Issuer:       NewIssuer("0123456789abcdef0123456789abcdef"),
	}
	r := chi.NewMux()
	h.Mount(r)
	return r, h, users, refresh
}

func loginRoundtrip(t *testing.T, r http.Handler) sessionResp {
	t.Helper()
	body := []byte(`{"email":"test@flowgreeks.com","password":"a-real-password"}`)
	req := httptest.NewRequest(http.MethodPost, "/auth/login", bytes.NewReader(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login status %d: %s", w.Code, w.Body.String())
	}
	var resp sessionResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp
}

func TestLogin_IssuesAccessAndRefresh(t *testing.T) {
	r, _, _, _ := build(t)
	s := loginRoundtrip(t, r)
	if s.Token == "" {
		t.Error("access token missing")
	}
	if s.RefreshToken == "" {
		t.Error("refresh token missing")
	}
	if s.ExpiresIn != int(AccessTokenTTL.Seconds()) {
		t.Errorf("expires_in = %d, want %d", s.ExpiresIn, int(AccessTokenTTL.Seconds()))
	}
}

func TestRefresh_RotatesToken(t *testing.T) {
	r, _, _, _ := build(t)
	s1 := loginRoundtrip(t, r)

	body, _ := json.Marshal(refreshReq{RefreshToken: s1.RefreshToken})
	req := httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("refresh status %d: %s", w.Code, w.Body.String())
	}
	var s2 sessionResp
	if err := json.Unmarshal(w.Body.Bytes(), &s2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if s2.Token == s1.Token {
		t.Error("access token did not rotate")
	}
	if s2.RefreshToken == s1.RefreshToken {
		t.Error("refresh token did not rotate")
	}
	if s2.RefreshToken == "" {
		t.Error("new refresh token missing")
	}
}

func TestRefresh_OldTokenRevokedAfterRotation(t *testing.T) {
	r, _, _, _ := build(t)
	s1 := loginRoundtrip(t, r)

	// First refresh succeeds.
	body, _ := json.Marshal(refreshReq{RefreshToken: s1.RefreshToken})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("first refresh failed: %d", w.Code)
	}

	// Replay of the same token must now 401.
	body, _ = json.Marshal(refreshReq{RefreshToken: s1.RefreshToken})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("replay must 401, got %d: %s", w.Code, w.Body.String())
	}
}

// TestRefresh_ReuseDetectionRevokesFamily verifies the kill-switch:
// presenting a rotated (revoked) refresh token nukes the entire family,
// including the freshly-issued descendant the legitimate client holds.
// The legitimate user is forced to log in again, which is the correct
// outcome when a leak is suspected.
func TestRefresh_ReuseDetectionRevokesFamily(t *testing.T) {
	r, _, _, _ := build(t)
	s1 := loginRoundtrip(t, r)

	// Legitimate rotation: s1 -> s2.
	body, _ := json.Marshal(refreshReq{RefreshToken: s1.RefreshToken})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("first refresh failed: %d", w.Code)
	}
	var s2 sessionResp
	_ = json.Unmarshal(w.Body.Bytes(), &s2)

	// Attacker replays s1 (the rotated, revoked one). This must 401
	// AND kill s2 alongside.
	body, _ = json.Marshal(refreshReq{RefreshToken: s1.RefreshToken})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("reuse must 401, got %d", w.Code)
	}

	// s2 should now be poisoned by family revocation.
	body, _ = json.Marshal(refreshReq{RefreshToken: s2.RefreshToken})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("descendant must be revoked after reuse detection, got %d: %s", w.Code, w.Body.String())
	}
}

// TestRefresh_DistinctLoginsHaveDistinctFamilies confirms reuse detection
// only kills the offending family — a separate session (different login)
// must keep working.
func TestRefresh_DistinctLoginsHaveDistinctFamilies(t *testing.T) {
	r, _, _, _ := build(t)
	sA := loginRoundtrip(t, r)
	sB := loginRoundtrip(t, r) // different family

	// Rotate A.
	body, _ := json.Marshal(refreshReq{RefreshToken: sA.RefreshToken})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("rotate A failed: %d", w.Code)
	}

	// Replay A — kills A's family.
	body, _ = json.Marshal(refreshReq{RefreshToken: sA.RefreshToken})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("reuse on A must 401")
	}

	// B is in a different family — must still rotate cleanly.
	body, _ = json.Marshal(refreshReq{RefreshToken: sB.RefreshToken})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Errorf("B must survive A's poisoning, got %d: %s", w.Code, w.Body.String())
	}
}

func TestRefresh_UnknownTokenRejects(t *testing.T) {
	r, _, _, _ := build(t)
	body, _ := json.Marshal(refreshReq{RefreshToken: "not-a-real-token-just-junk"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestRefresh_EmptyBodyRejects(t *testing.T) {
	r, _, _, _ := build(t)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader([]byte(`{}`))))
	if w.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestRefresh_ExpiredTokenRejects(t *testing.T) {
	r, h, _, refreshStore := build(t)
	// Issue a session, then artificially expire its row.
	s := loginRoundtrip(t, r)
	rec, err := refreshStore.Lookup(context.Background(), hashRefreshSecret(s.RefreshToken))
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	refreshStore.mu.Lock()
	for i := range refreshStore.rows {
		if refreshStore.rows[i].ID == rec.ID {
			refreshStore.rows[i].ExpiresAt = time.Now().Add(-1 * time.Hour)
		}
	}
	refreshStore.mu.Unlock()

	body, _ := json.Marshal(refreshReq{RefreshToken: s.RefreshToken})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("expected 401 on expired, got %d: %s", w.Code, w.Body.String())
	}
	_ = h
}

func TestLogout_RevokesRefresh(t *testing.T) {
	r, _, _, _ := build(t)
	s := loginRoundtrip(t, r)

	body, _ := json.Marshal(refreshReq{RefreshToken: s.RefreshToken})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/logout", bytes.NewReader(body)))
	if w.Code != http.StatusNoContent {
		t.Fatalf("logout status %d", w.Code)
	}

	// Subsequent refresh must 401.
	body, _ = json.Marshal(refreshReq{RefreshToken: s.RefreshToken})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/refresh", bytes.NewReader(body)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("post-logout refresh must 401, got %d", w.Code)
	}
}

func TestLogout_EmptyBodyIsIdempotent(t *testing.T) {
	r, _, _, _ := build(t)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/auth/logout", bytes.NewReader([]byte(``))))
	if w.Code != http.StatusNoContent {
		t.Errorf("expected 204 on empty body, got %d", w.Code)
	}
}

// drainBody is a no-op helper kept for parity with other test packages
// that consume body content. Include here so test imports stay tidy
// when these are extended.
var _ = io.Discard
