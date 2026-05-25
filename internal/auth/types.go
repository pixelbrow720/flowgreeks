// Package auth implements user accounts, password hashing, and JWT
// session tokens for FlowGreeks. M6 layer; M5 frontend will pick this
// up once frontend integration starts.
//
// Session model: stateless JWT (HS256) carrying user id + tier + exp.
// Tokens are issued on POST /auth/login (or /auth/signup) and verified
// by the AuthMiddleware on protected routes. No refresh-token flow in
// v1 — tokens are 7-day TTL, frontend re-logs in on expiry.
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
	ID           int64
	Email        string
	PasswordHash string
	Tier         Tier
	CreatedAt    time.Time
	UpdatedAt    time.Time
	LastLoginAt  *time.Time
}

// Errors surfaced to handlers.
var (
	ErrUserNotFound      = errors.New("auth: user not found")
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrEmailTaken        = errors.New("auth: email already registered")
	ErrPasswordTooShort  = errors.New("auth: password must be at least 8 characters")
	ErrInvalidEmail      = errors.New("auth: invalid email")
	ErrInvalidToken      = errors.New("auth: invalid or expired token")
)
