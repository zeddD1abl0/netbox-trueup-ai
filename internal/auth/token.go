package auth

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

// tokenBytes is how much randomness a session token carries: 32 bytes,
// 43 characters of unpadded URL-safe base64 in the cookie.
const tokenBytes = 32

// randRead fills b with random bytes. A failure here means the operating
// system's randomness is broken, which no caller can recover from.
var randRead = rand.Read

// NewToken returns a fresh session token for a cookie, and its hash for
// the store. The token itself never reaches the database.
func NewToken() (token, tokenHash string, err error) {
	b := make([]byte, tokenBytes)
	if _, err := randRead(b); err != nil {
		return "", "", fmt.Errorf("generate a session token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

// TokenHash returns the store's hash of a cookie's token: the lowercase
// hex SHA-256. A cookie an attacker sends can be looked up, and a
// browser sends what it has whatever its length, so anything of the
// right shape is hashed as it is.
func TokenHash(token string) string {
	return hashToken(token)
}
