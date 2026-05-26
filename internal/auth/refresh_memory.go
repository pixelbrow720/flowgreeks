package auth

import (
	"context"
	"sync"
	"time"
)

// MemoryRefreshTokenStore is an in-memory RefreshTokenStore for tests.
// Production code uses PgRefreshTokenStore.
type MemoryRefreshTokenStore struct {
	mu    sync.Mutex
	rows  []RefreshToken
	nextID int64
}

func NewMemoryRefreshTokenStore() *MemoryRefreshTokenStore {
	return &MemoryRefreshTokenStore{nextID: 1}
}

func (s *MemoryRefreshTokenStore) Create(_ context.Context, userID, familyID int64, hash []byte, expiresAt time.Time) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID
	s.nextID++
	if familyID == 0 {
		familyID = id
	}
	s.rows = append(s.rows, RefreshToken{
		ID:        id,
		UserID:    userID,
		FamilyID:  familyID,
		TokenHash: append([]byte(nil), hash...),
		ExpiresAt: expiresAt,
		CreatedAt: time.Now(),
	})
	return id, familyID, nil
}

func (s *MemoryRefreshTokenStore) Lookup(_ context.Context, hash []byte) (RefreshToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if equalBytes(r.TokenHash, hash) {
			return r, nil
		}
	}
	return RefreshToken{}, ErrRefreshTokenNotFound
}

func (s *MemoryRefreshTokenStore) Revoke(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID == id && s.rows[i].RevokedAt == nil {
			now := time.Now()
			s.rows[i].RevokedAt = &now
		}
	}
	return nil
}

// ConsumeForRotation matches the Pg semantics: atomic CAS-style consume.
// On Inactive, returns the offending row so callers can run reuse
// detection (revoke its entire family).
func (s *MemoryRefreshTokenStore) ConsumeForRotation(_ context.Context, hash []byte, now time.Time) (RefreshToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if !equalBytes(s.rows[i].TokenHash, hash) {
			continue
		}
		if s.rows[i].RevokedAt != nil || !now.Before(s.rows[i].ExpiresAt) {
			return s.rows[i], ErrRefreshTokenInactive
		}
		pre := s.rows[i]
		t := now
		s.rows[i].RevokedAt = &t
		return pre, nil
	}
	return RefreshToken{}, ErrRefreshTokenNotFound
}

// RevokeFamily marks every active row sharing familyID as revoked.
// Used by the reuse-detection kill switch.
func (s *MemoryRefreshTokenStore) RevokeFamily(_ context.Context, familyID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for i := range s.rows {
		if s.rows[i].FamilyID == familyID && s.rows[i].RevokedAt == nil {
			t := now
			s.rows[i].RevokedAt = &t
		}
	}
	return nil
}

func (s *MemoryRefreshTokenStore) RevokeAllForUser(_ context.Context, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for i := range s.rows {
		if s.rows[i].UserID == userID && s.rows[i].RevokedAt == nil {
			t := now
			s.rows[i].RevokedAt = &t
		}
	}
	return nil
}

func (s *MemoryRefreshTokenStore) TouchLastUsed(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.rows {
		if s.rows[i].ID == id {
			now := time.Now()
			s.rows[i].LastUsedAt = &now
		}
	}
	return nil
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
