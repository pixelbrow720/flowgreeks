package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// RefreshTokenStore persists refresh-token records. Backed by Postgres
// in production; an in-memory variant is exposed via NewMemoryRefreshStore
// for tests.
type RefreshTokenStore interface {
	// Create stores a token with the given hash for user. Returns the
	// row id so callers can reference the record later.
	Create(ctx context.Context, userID int64, tokenHash []byte, expiresAt time.Time) (int64, error)
	// Lookup returns the token row matching tokenHash, or
	// ErrRefreshTokenNotFound when none exists. Revoked or expired
	// tokens still come back from the lookup — caller is responsible
	// for the freshness check, so the engine can distinguish "expired"
	// from "never existed" in the returned error.
	Lookup(ctx context.Context, tokenHash []byte) (RefreshToken, error)
	// Revoke marks the row revoked. Idempotent.
	Revoke(ctx context.Context, id int64) error
	// ConsumeForRotation atomically revokes the row matching tokenHash
	// IF it is still active (not revoked, not expired) at the moment
	// of the UPDATE. Returns the row pre-revocation on success;
	// ErrRefreshTokenNotFound when nothing matches; ErrRefreshTokenInactive
	// when the row exists but was already revoked or expired.
	//
	// This is the canonical replay-detection point: two concurrent
	// /auth/refresh calls with the same token can both pass Lookup,
	// but only one CAS succeeds here — the loser sees Inactive.
	ConsumeForRotation(ctx context.Context, tokenHash []byte, now time.Time) (RefreshToken, error)
	// RevokeAllForUser is used on password change / explicit logout-all.
	RevokeAllForUser(ctx context.Context, userID int64) error
	// TouchLastUsed bumps the last_used_at timestamp. Best-effort; a
	// failure should not block the refresh flow itself.
	TouchLastUsed(ctx context.Context, id int64) error
}

// RefreshToken is the row shape used by the store.
type RefreshToken struct {
	ID         int64
	UserID     int64
	TokenHash  []byte
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

// IsActive reports whether the token can still be exchanged. Both
// conditions must hold: not revoked AND not past expiry.
func (r RefreshToken) IsActive(now time.Time) bool {
	if r.RevokedAt != nil {
		return false
	}
	return now.Before(r.ExpiresAt)
}

// PgRefreshTokenStore is the production implementation against the
// refresh_tokens table created by migration 0005.
type PgRefreshTokenStore struct {
	Pool *pgxpool.Pool
}

func NewPgRefreshTokenStore(p *pgxpool.Pool) *PgRefreshTokenStore {
	return &PgRefreshTokenStore{Pool: p}
}

func (s *PgRefreshTokenStore) Create(ctx context.Context, userID int64, tokenHash []byte, expiresAt time.Time) (int64, error) {
	const q = `
		INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id
	`
	var id int64
	if err := s.Pool.QueryRow(ctx, q, userID, tokenHash, expiresAt).Scan(&id); err != nil {
		return 0, fmt.Errorf("create refresh token: %w", err)
	}
	return id, nil
}

func (s *PgRefreshTokenStore) Lookup(ctx context.Context, tokenHash []byte) (RefreshToken, error) {
	const q = `
		SELECT id, user_id, token_hash, expires_at, revoked_at, created_at, last_used_at
		FROM refresh_tokens WHERE token_hash = $1
	`
	var r RefreshToken
	err := s.Pool.QueryRow(ctx, q, tokenHash).Scan(
		&r.ID, &r.UserID, &r.TokenHash, &r.ExpiresAt,
		&r.RevokedAt, &r.CreatedAt, &r.LastUsedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RefreshToken{}, ErrRefreshTokenNotFound
		}
		return RefreshToken{}, fmt.Errorf("lookup refresh token: %w", err)
	}
	return r, nil
}

func (s *PgRefreshTokenStore) Revoke(ctx context.Context, id int64) error {
	const q = `UPDATE refresh_tokens SET revoked_at = NOW() WHERE id = $1 AND revoked_at IS NULL`
	_, err := s.Pool.Exec(ctx, q, id)
	return err
}

// ConsumeForRotation is the atomic check-and-revoke replay-defense path.
// A single UPDATE … WHERE not-revoked AND not-expired RETURNING means
// only one of N concurrent rotation attempts on the same token wins.
//
// Returns:
//   - the pre-revocation row on success
//   - ErrRefreshTokenNotFound when no row matches the hash
//   - ErrRefreshTokenInactive when the row exists but was already
//     revoked/expired (the loser of a race or a re-use after logout).
func (s *PgRefreshTokenStore) ConsumeForRotation(ctx context.Context, tokenHash []byte, now time.Time) (RefreshToken, error) {
	const q = `
		UPDATE refresh_tokens
		   SET revoked_at = $2
		 WHERE token_hash = $1
		   AND revoked_at IS NULL
		   AND expires_at > $2
		RETURNING id, user_id, token_hash, expires_at, revoked_at, created_at, last_used_at
	`
	var r RefreshToken
	err := s.Pool.QueryRow(ctx, q, tokenHash, now).Scan(
		&r.ID, &r.UserID, &r.TokenHash, &r.ExpiresAt,
		&r.RevokedAt, &r.CreatedAt, &r.LastUsedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Either the token was never minted, or it was already
			// revoked/expired — distinguish via a follow-up Lookup.
			row, lerr := s.Lookup(ctx, tokenHash)
			if lerr != nil {
				return RefreshToken{}, ErrRefreshTokenNotFound
			}
			_ = row
			return RefreshToken{}, ErrRefreshTokenInactive
		}
		return RefreshToken{}, fmt.Errorf("consume refresh: %w", err)
	}
	return r, nil
}

func (s *PgRefreshTokenStore) RevokeAllForUser(ctx context.Context, userID int64) error {
	const q = `UPDATE refresh_tokens SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL`
	_, err := s.Pool.Exec(ctx, q, userID)
	return err
}

func (s *PgRefreshTokenStore) TouchLastUsed(ctx context.Context, id int64) error {
	const q = `UPDATE refresh_tokens SET last_used_at = NOW() WHERE id = $1`
	_, err := s.Pool.Exec(ctx, q, id)
	return err
}

// generateRefreshSecret produces a 32-byte cryptographically random
// secret encoded as hex (64 chars). Length matters: at this size the
// chance of collision across the entire user base is negligible.
func generateRefreshSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// hashRefreshSecret returns the SHA-256 of the secret. We store only
// this digest server-side, never the secret itself, so a database
// snapshot on its own can't be used to forge sessions. Constant-time
// equality is provided by the unique-index lookup itself.
func hashRefreshSecret(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}
