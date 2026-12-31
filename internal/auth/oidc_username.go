package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// namePattern is what a username or group name must match, the same as
// store.ValidUsername and store.ValidRoleName: 1 to 64 lowercase letters,
// digits, dots, underscores and hyphens, starting with a letter or digit.
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// validGroupName reports whether name is one a group may have.
func validGroupName(name string) bool { return namePattern.MatchString(name) }

// DeriveUsername returns the username to provision for an OpenID Connect
// user: the preferred username, the email's local part or the subject,
// normalized to a username, or a hash of the subject if none of them is.
// The store suffixes it if another account already has it.
func DeriveUsername(c OIDCClaims) string {
	candidates := []string{c.PreferredUsername}
	if local, _, ok := strings.Cut(c.Email, "@"); ok {
		candidates = append(candidates, local)
	} else {
		candidates = append(candidates, c.Email)
	}
	candidates = append(candidates, c.Subject)
	for _, candidate := range candidates {
		if u := normalizeUsername(candidate); u != "" {
			return u
		}
	}
	sum := sha256.Sum256([]byte(c.Subject))
	return "oidc-" + hex.EncodeToString(sum[:6])
}

// normalizeUsername lowercases s, replaces runs of characters a username
// can't hold with "-", trims leading and trailing punctuation and cuts it to
// 64 characters. It returns "" if nothing is left.
func normalizeUsername(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
			dash = false
		case !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "._-")
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}
