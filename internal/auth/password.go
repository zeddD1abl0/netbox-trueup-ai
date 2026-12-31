// Package auth turns passwords into verifiable hashes and sign-in tokens
// into the values the store keeps. Passwords are hashed with argon2id and
// stored as PHC strings, so a stored hash carries the parameters that
// made it and can be checked and re-hashed as the parameters change
// (docs/adr/0047-sessions-and-openid-connect-library.md). Nothing here
// does I/O; the store keeps the strings.
package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/crypto/argon2"
)

// The current hashing parameters: argon2id, v19, 64 MiB, one pass, four
// threads, a 16-byte salt and a 32-byte key. A hash made with anything
// else verifies and reports that it needs rehashing.
const (
	version   = 19
	memory    = 65536 // KiB
	argonTime = 1
	threads   = 4
	keyLen    = 32
	saltLen   = 16
)

// Bounds a parsed hash may ask for, so a corrupt or hostile hash can't
// make verification allocate or spin without limit.
const (
	minMemory  = 1       // KiB
	maxMemory  = 1 << 20 // KiB, 1 GiB
	minTime    = 1
	maxTime    = 10
	minThreads = 1
	maxThreads = 16
	minSalt    = 8
	maxSalt    = 64
	minKey     = 16
	maxKey     = 64
)

// maxPasswordBytes is the longest password TrueUp accepts; argon2's own
// limits are higher, and nobody should type more than this.
const maxPasswordBytes = 1024

// ErrMalformedHash says a stored password hash isn't one TrueUp can
// check: not a PHC string, not argon2id v19, or outside the bounds.
var ErrMalformedHash = errors.New("malformed password hash")

// HashPassword returns the PHC string of the password, hashed with the
// current parameters and a fresh random salt. It never returns the
// password or the salt other than inside the hash.
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltLen)
	if _, err := randRead(salt); err != nil {
		return "", fmt.Errorf("generate a password salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argonTime, memory, threads, keyLen)
	return format(salt, key), nil
}

// VerifyPassword checks the password against a stored PHC string. It
// reports whether the password matches, and whether the hash was made
// with parameters other than the current ones, so a successful sign-in
// can re-hash in the same transaction. A malformed hash matches nothing
// and returns an error that is safe to log and never shows the password.
func VerifyPassword(stored, password string) (ok, needsRehash bool, err error) {
	p, err := parse(stored)
	if err != nil {
		return false, false, err
	}
	// parse bounds threads to 1..16, so the narrowing can't overflow.
	key := argon2.IDKey([]byte(password), p.salt, p.time, p.memory, uint8(p.threads), uint32(len(p.key))) //nolint:gosec // G115: threads is bounded to 1..16 by parse
	ok = subtle.ConstantTimeCompare(key, p.key) == 1
	needsRehash = p.version != version || p.memory != memory || p.time != argonTime || p.threads != threads || len(p.key) != keyLen || len(p.salt) != saltLen
	return ok, needsRehash, nil
}

// VerifyDummy checks the password against a hash of a password nobody
// knows, so checking a username that isn't there, a disabled account, or
// a wrong password takes about the same time. It always reports that the
// password matches nothing.
func VerifyDummy(password string) bool {
	dummyOnce.Do(func() {
		// A hash of random bytes, with the current parameters; only its
		// cost matters, not what it is a hash of.
		seed := make([]byte, 32)
		if _, err := randRead(seed); err != nil {
			panic(fmt.Sprintf("auth: generate the dummy password: %v", err))
		}
		salt := make([]byte, saltLen)
		if _, err := randRead(salt); err != nil {
			panic(fmt.Sprintf("auth: generate the dummy salt: %v", err))
		}
		key := argon2.IDKey(seed, salt, argonTime, memory, threads, keyLen)
		dummy = format(salt, key)
	})
	ok, _, _ := VerifyPassword(dummy, password)
	return ok
}

var (
	dummyOnce sync.Once
	dummy     string
)

// CheckPasswordPolicy reports whether the password is one TrueUp will
// accept: at least minLength runes, at most 1024 bytes, and no control
// characters. It doesn't trim: leading and trailing spaces are part of
// the password (docs/handoff/decisions/step30-auth-decisions.md).
func CheckPasswordPolicy(password string, minLength int) error {
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("the password is longer than %d bytes", maxPasswordBytes)
	}
	if n := len([]rune(password)); n < minLength {
		return fmt.Errorf("the password is shorter than %d characters", minLength)
	}
	for _, r := range password {
		if unicode.IsControl(r) {
			return errors.New("the password contains a control character")
		}
	}
	return nil
}

// parsed is a decoded PHC string.
type parsed struct {
	version      int
	memory, time uint32
	threads      uint32
	salt, key    []byte
}

// format writes the PHC string of a salt and key with the current
// parameters: $argon2id$v=19$m=65536,t=1,p=4$<salt>$<key>, with
// unpadded standard base64 for the salt and key.
func format(salt, key []byte) string {
	return "$argon2id$v=" + strconv.Itoa(version) +
		"$m=" + strconv.Itoa(memory) + ",t=" + strconv.Itoa(argonTime) + ",p=" + strconv.Itoa(threads) +
		"$" + base64.RawStdEncoding.EncodeToString(salt) +
		"$" + base64.RawStdEncoding.EncodeToString(key)
}

// parse reads a PHC string strictly: exactly the fields, the argon2id
// algorithm and version 19, the m, t and p parameters in that order with
// nothing unknown or repeated, and every part within its bounds.
func parse(stored string) (*parsed, error) {
	fields := strings.Split(stored, "$")
	if len(fields) != 6 || fields[0] != "" || fields[1] != "argon2id" {
		return nil, fmt.Errorf("%w: not an argon2id PHC string", ErrMalformedHash)
	}
	if fields[2] != "v=19" {
		return nil, fmt.Errorf("%w: version %q, want v=19", ErrMalformedHash, fields[2])
	}
	p := &parsed{version: 19}
	if err := parseParams(p, fields[3]); err != nil {
		return nil, err
	}
	var err error
	if p.salt, err = decode(fields[4], minSalt, maxSalt, "salt"); err != nil {
		return nil, err
	}
	if p.key, err = decode(fields[5], minKey, maxKey, "hash"); err != nil {
		return nil, err
	}
	return p, nil
}

// parseParams reads "m=...,t=...,p=..." in that order, with no unknown
// or repeated parameters.
func parseParams(p *parsed, params string) error {
	want := []struct {
		name string
		lo   uint64
		hi   uint64
		out  *uint32
	}{
		{"m", minMemory, maxMemory, &p.memory},
		{"t", minTime, maxTime, &p.time},
		{"p", minThreads, maxThreads, &p.threads},
	}
	parts := strings.Split(params, ",")
	if len(parts) != len(want) {
		return fmt.Errorf("%w: %d parameters, want m, t and p", ErrMalformedHash, len(parts))
	}
	for i, part := range parts {
		name, value, ok := strings.Cut(part, "=")
		if !ok || name != want[i].name {
			return fmt.Errorf("%w: parameter %q, want %s", ErrMalformedHash, part, want[i].name)
		}
		n, err := strconv.ParseUint(value, 10, 32)
		if err != nil || n < want[i].lo || n > want[i].hi {
			return fmt.Errorf("%w: %s=%q is out of bounds", ErrMalformedHash, name, value)
		}
		*want[i].out = uint32(n)
	}
	return nil
}

// decode reads unpadded standard base64 of a salt or a hash, rejecting
// padding, whitespace, and lengths outside the bounds.
func decode(field string, lo, hi int, what string) ([]byte, error) {
	raw, err := base64.RawStdEncoding.DecodeString(field)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is not base64: %w", ErrMalformedHash, what, err)
	}
	if len(raw) < lo || len(raw) > hi {
		return nil, fmt.Errorf("%w: %s of %d bytes, want %d to %d", ErrMalformedHash, what, len(raw), lo, hi)
	}
	return raw, nil
}

// hashToken returns the lowercase hex SHA-256 of a session token, which
// is what the store keeps: reading the database can't sign anyone in.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	const hex = "0123456789abcdef"
	out := make([]byte, 0, 2*len(sum))
	for _, b := range sum {
		out = append(out, hex[b>>4], hex[b&0x0f])
	}
	return string(out)
}
