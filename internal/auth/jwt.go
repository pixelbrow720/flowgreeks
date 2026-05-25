package auth

import (
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// TokenTTL is the lifetime of a freshly-issued session token.
const TokenTTL = 7 * 24 * time.Hour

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

// Issue mints a new token for a user. now is injectable for testing.
func (i *Issuer) Issue(u User, now time.Time) (string, error) {
	claims := Claims{
		UserID: u.ID,
		Tier:   u.Tier,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strNum(u.ID),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(TokenTTL)),
			Issuer:    "flowgreeks",
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString(i.Secret)
}

// Verify parses + validates a token string. Returns ErrInvalidToken
// for any failure (malformed, bad sig, expired).
func (i *Issuer) Verify(token string) (Claims, error) {
	parsed, err := jwt.ParseWithClaims(token, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return i.Secret, nil
	})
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
