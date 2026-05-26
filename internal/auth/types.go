// Package auth implements user accounts, password hashing, and JWT
// session tokens for FlowGreeks.
//
// Session model: short-lived access JWT (1h) + long-lived refresh
// token (30d). Access tokens are HS256-signed and stateless. Refresh
// tokens are stored as SHA-256 digests in `refresh_tokens` and
// rotated on each use, so a leaked refresh token is invalidated as
// soon as the legitimate client refreshes.
//
// Password storage: bcrypt cost 10 (Go default for /x/crypto/bcrypt).
package auth

import (
	"errors"
	"time"
)

// Tier identifies the subscription level for access control.
type Tier int16

const (
	TierFree  Tier = 0
	TierRecon Tier = 1 // $49/mo
	TierEdge  Tier = 2 // $129/mo (default landing tier)
	TierQuant Tier = 3 // $299/mo (API access, backtest unlimited)
)

// String returns the tier label for diagnostic / API responses.
func (t Tier) String() string {
	switch t {
	case TierRecon:
		return "recon"
	case TierEdge:
		return "edge"
	case TierQuant:
		return "quant"
	default:
		return "free"
	}
}

// User is the persisted account record. PasswordHash is a bcrypt digest;
// callers must never see the plaintext beyond the signup/login boundary.
type User struct {
	ID                int64
	Email             string
	PasswordHash      string
	Tier              Tier
	CreatedAt         time.Time
	UpdatedAt         time.Time
	LastLoginAt       *time.Time
	FailedLoginCount  int
	LockedUntil       *time.Time
}

// IsLocked reports whether the account is currently in a lockout
// window. Caller is expected to compare against wall-clock now to
// avoid trusting clock skew across replicas.
func (u User) IsLocked(now time.Time) bool {
	return u.LockedUntil != nil && now.Before(*u.LockedUntil)
}

// LockoutThreshold is the number of consecutive failed login attempts
// before the account is locked. Tuned for "real human typo" tolerance:
// a fast attacker hits this in <1s, a forgetful user has plenty of room.
const LockoutThreshold = 10

// LockoutDuration is how long an account stays locked after the
// threshold is crossed. Short enough that a real user can wait; long
// enough that a credential-stuffing attacker bails.
const LockoutDuration = 15 * time.Minute

// Errors surfaced to handlers.
var (
	ErrUserNotFound         = errors.New("auth: user not found")
	ErrInvalidCredentials   = errors.New("auth: invalid credentials")
	ErrEmailTaken           = errors.New("auth: email already registered")
	ErrPasswordTooShort     = errors.New("auth: password must be at least 8 characters")
	ErrInvalidEmail         = errors.New("auth: invalid email")
	ErrInvalidToken         = errors.New("auth: invalid or expired token")
	ErrRefreshTokenNotFound = errors.New("auth: refresh token not found")
	ErrRefreshTokenInactive = errors.New("auth: refresh token revoked or expired")
	ErrAccountLocked        = errors.New("auth: account temporarily locked due to repeated failures")
)
