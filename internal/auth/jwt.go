package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// AccessTokenTTL is the lifetime of an access JWT. Short on purpose —
// rotation is handled by the refresh token flow (POST /auth/refresh).
const AccessTokenTTL = 1 * time.Hour

// RefreshTokenTTL is how long a refresh token stays valid before the
// user has to log in fresh.
const RefreshTokenTTL = 30 * 24 * time.Hour

// TokenTTL is kept as an alias for backwards compat. New code should
// reference AccessTokenTTL or RefreshTokenTTL explicitly.
const TokenTTL = AccessTokenTTL

// Claims carries the user identity and tier in the JWT payload.
type Claims struct {
	UserID int64 `json:"uid"`
	Tier   Tier  `json:"tier"`
	jwt.RegisteredClaims
}

// Issuer constructs and validates JWTs against a single shared secret.
// Caller is responsible for keeping the secret out of git.
type Issuer struct {
	Secret []byte
}

// NewIssuer wraps a secret. Panics on empty secret to avoid silently
// shipping an unauthenticated build.
func NewIssuer(secret string) *Issuer {
	if strings.TrimSpace(secret) == "" {
		panic("auth: jwt secret is empty")
	}
	return &Issuer{Secret: []byte(secret)}
}

// Issue mints a new access token for a user. now is injectable for testing.
// Each call gets a fresh random jti so rapid back-to-back issues — e.g.
// login → refresh in the same second — produce distinct tokens.
func (i *Issuer) Issue(u User, now time.Time) (string, error) {
	var jtiBytes [8]byte
	if _, err := rand.Read(jtiBytes[:]); err != nil {
		return "", err
	}
	claims := Claims{
		UserID: u.ID,
		Tier:   u.Tier,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        hex.EncodeToString(jtiBytes[:]),
			Subject:   strNum(u.ID),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(AccessTokenTTL)),
			Issuer:    "flowgreeks",
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString(i.Secret)
}

// Verify parses + validates a token string. Returns ErrInvalidToken
// for any failure (malformed, bad sig, expired, wrong issuer, wrong alg).
//
// Pinned to HS256: accepting any *SigningMethodHMAC would let an
// attacker downgrade a token signed with HS512 to HS256 (alg-confusion).
// Issuer "flowgreeks" is also enforced so tokens minted by another
// service sharing the secret can't authenticate here.
func (i *Issuer) Verify(token string) (Claims, error) {
	parsed, err := jwt.ParseWithClaims(token, &Claims{},
		func(t *jwt.Token) (any, error) {
			if t.Method != jwt.SigningMethodHS256 {
				return nil, errors.New("unexpected signing method")
			}
			return i.Secret, nil
		},
		jwt.WithIssuer("flowgreeks"),
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	)
	if err != nil {
		return Claims{}, ErrInvalidToken
	}
	c, ok := parsed.Claims.(*Claims)
	if !ok || !parsed.Valid {
		return Claims{}, ErrInvalidToken
	}
	return *c, nil
}

func strNum(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	pos := len(buf)
	for n > 0 {
		pos--
		buf[pos] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}
