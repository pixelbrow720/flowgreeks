package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/bcrypt"
)

// Store is the persistence interface auth depends on. Backed by Postgres
// in production, can be faked in tests.
type Store interface {
	CreateUser(ctx context.Context, email, passwordHash string, tier Tier) (User, error)
	GetUserByEmail(ctx context.Context, email string) (User, error)
	GetUserByID(ctx context.Context, id int64) (User, error)
	TouchLastLogin(ctx context.Context, id int64) error
}

// PgStore is a pgxpool-backed implementation of Store.
type PgStore struct {
	Pool *pgxpool.Pool
}

// NewPgStore wraps a pool. The pool must be configured to talk to the
// database with the `users` migration applied.
func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{Pool: pool}
}

// CreateUser inserts a new row with the supplied bcrypt hash. Returns
// ErrEmailTaken on unique violation.
func (s *PgStore) CreateUser(ctx context.Context, email, passwordHash string, tier Tier) (User, error) {
	const q = `
		INSERT INTO users (email, password_hash, tier)
		VALUES ($1, $2, $3)
		RETURNING id, email, password_hash, tier, created_at, updated_at, last_login_at
	`
	var u User
	err := s.Pool.QueryRow(ctx, q, normalizeEmail(email), passwordHash, int16(tier)).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.Tier,
		&u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return User{}, ErrEmailTaken
		}
		return User{}, err
	}
	return u, nil
}

// GetUserByEmail fetches a user by normalized email. Returns
// ErrUserNotFound when no row matches.
func (s *PgStore) GetUserByEmail(ctx context.Context, email string) (User, error) {
	const q = `
		SELECT id, email, password_hash, tier, created_at, updated_at, last_login_at
		FROM users WHERE email = $1
	`
	var u User
	err := s.Pool.QueryRow(ctx, q, normalizeEmail(email)).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.Tier,
		&u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUserNotFound
		}
		return User{}, err
	}
	return u, nil
}

// GetUserByID fetches by primary key. Used by AuthMiddleware on every
// request — must stay cheap. Add caching here if it becomes a hot path.
func (s *PgStore) GetUserByID(ctx context.Context, id int64) (User, error) {
	const q = `
		SELECT id, email, password_hash, tier, created_at, updated_at, last_login_at
		FROM users WHERE id = $1
	`
	var u User
	err := s.Pool.QueryRow(ctx, q, id).Scan(
		&u.ID, &u.Email, &u.PasswordHash, &u.Tier,
		&u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, ErrUserNotFound
		}
		return User{}, err
	}
	return u, nil
}

// TouchLastLogin updates last_login_at and updated_at to NOW().
func (s *PgStore) TouchLastLogin(ctx context.Context, id int64) error {
	const q = `
		UPDATE users
		SET last_login_at = NOW(), updated_at = NOW()
		WHERE id = $1
	`
	_, err := s.Pool.Exec(ctx, q, id)
	return err
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// isUniqueViolation matches pg's "duplicate key" SQLSTATE 23505 via
// the typed pgconn.PgError. Previous string-match implementation broke
// when locale-translated error messages arrived from non-English server
// builds.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == pgerrcode.UniqueViolation
	}
	return false
}

// HashPassword returns a bcrypt digest at the default cost. Returns
// ErrPasswordTooShort if the input is < 8 chars.
func HashPassword(plain string) (string, error) {
	if len(plain) < 8 {
		return "", ErrPasswordTooShort
	}
	b, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// VerifyPassword checks a plaintext against the stored hash. Returns
// ErrInvalidCredentials on mismatch (other errors propagate).
func VerifyPassword(hash, plain string) error {
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)); err != nil {
		if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
			return ErrInvalidCredentials
		}
		return err
	}
	return nil
}

// LookupTimeout caps DB calls from the auth middleware.
const LookupTimeout = 3 * time.Second
