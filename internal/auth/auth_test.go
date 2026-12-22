package auth

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/argon2"
)

func TestHashAndVerify(t *testing.T) {
	t.Parallel()

	const password = "correct horse battery staple"
	hash, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=1,p=4$") {
		t.Errorf("hash %q doesn't carry the current parameters", hash)
	}
	if strings.Contains(hash, password) {
		t.Error("the hash contains the password")
	}

	ok, needsRehash, err := VerifyPassword(hash, password)
	if err != nil || !ok || needsRehash {
		t.Errorf("VerifyPassword = %v, %v, %v; want true, false, nil", ok, needsRehash, err)
	}
	ok, needsRehash, err = VerifyPassword(hash, "wrong password")
	if err != nil || ok || needsRehash {
		t.Errorf("VerifyPassword(wrong) = %v, %v, %v; want false, false, nil", ok, needsRehash, err)
	}

	// Two hashes of the same password differ, by their salts.
	other, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if other == hash {
		t.Error("two hashes of one password are equal; the salt isn't random")
	}
}

func TestVerifyNeedsRehash(t *testing.T) {
	t.Parallel()

	// A hash made with different parameters than the current ones.
	password := "rehash me"
	salt := base64.RawStdEncoding.EncodeToString(make([]byte, saltLen))
	weak := weakHash(password, salt, "m=1024,t=1,p=1")
	ok, needsRehash, err := VerifyPassword(weak, password)
	if err != nil || !ok || !needsRehash {
		t.Errorf("VerifyPassword(weak) = %v, %v, %v; want true, true, nil", ok, needsRehash, err)
	}
}

// weakHash is the PHC string of a password hashed with 1 MiB, one pass
// and one thread, so the test doesn't wait for real work.
func weakHash(password, salt, params string) string {
	raw, err := base64.RawStdEncoding.DecodeString(salt)
	if err != nil {
		panic(err)
	}
	key := argon2.IDKey([]byte(password), raw, 1, 1024, 1, keyLen)
	return "$argon2id$v=19$" + params + "$" + salt + "$" + base64.RawStdEncoding.EncodeToString(key)
}

func TestVerifyMalformedHashes(t *testing.T) {
	t.Parallel()

	salt := base64.RawStdEncoding.EncodeToString(make([]byte, saltLen))
	key := base64.RawStdEncoding.EncodeToString(make([]byte, keyLen))
	good := "$argon2id$v=19$m=65536,t=1,p=4$" + salt + "$" + key

	tests := []struct {
		name, stored string
	}{
		{"empty", ""},
		{"not a PHC string", "hunter2"},
		{"too few fields", "$argon2id$v=19$m=65536,t=1,p=4$" + salt},
		{"too many fields", good + "$"},
		{"wrong algorithm", "$argon2i$v=19$m=65536,t=1,p=4$" + salt + "$" + key},
		{"wrong version", "$argon2id$v=16$m=65536,t=1,p=4$" + salt + "$" + key},
		{"parameters out of order", "$argon2id$v=19$t=1,m=65536,p=4$" + salt + "$" + key},
		{"a missing parameter", "$argon2id$v=19$m=65536,t=1$" + salt + "$" + key},
		{"an unknown parameter", "$argon2id$v=19$m=65536,t=1,p=4,x=1$" + salt + "$" + key},
		{"memory over the bound", "$argon2id$v=19$m=2097152,t=1,p=4$" + salt + "$" + key},
		{"memory under the bound", "$argon2id$v=19$m=0,t=1,p=4$" + salt + "$" + key},
		{"time over the bound", "$argon2id$v=19$m=65536,t=11,p=4$" + salt + "$" + key},
		{"threads over the bound", "$argon2id$v=19$m=65536,t=1,p=17$" + salt + "$" + key},
		{"a parameter that isn't a number", "$argon2id$v=19$m=big,t=1,p=4$" + salt + "$" + key},
		{"a padded salt", "$argon2id$v=19$m=65536,t=1,p=4$" + base64.StdEncoding.EncodeToString(make([]byte, saltLen)) + "$" + key},
		{"a short salt", "$argon2id$v=19$m=65536,t=1,p=4$" + base64.RawStdEncoding.EncodeToString(make([]byte, 4)) + "$" + key},
		{"a long salt", "$argon2id$v=19$m=65536,t=1,p=4$" + base64.RawStdEncoding.EncodeToString(make([]byte, 100)) + "$" + key},
		{"a short hash", "$argon2id$v=19$m=65536,t=1,p=4$" + salt + "$" + base64.RawStdEncoding.EncodeToString(make([]byte, 8))},
		{"whitespace in a field", strings.Replace(good, salt, " "+salt[1:], 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ok, _, err := VerifyPassword(tt.stored, "anything")
			if err == nil || !errors.Is(err, ErrMalformedHash) {
				t.Errorf("VerifyPassword(%q) = ok %v, err %v; want an ErrMalformedHash", tt.stored, ok, err)
			}
		})
	}
}

func TestVerifyDummy(t *testing.T) {
	t.Parallel()

	if VerifyDummy("anything") {
		t.Error("the dummy hash matched a password")
	}
	// The second call takes the same path with the same cost.
	if VerifyDummy("anything else") {
		t.Error("the dummy hash matched a password")
	}
}

func TestCheckPasswordPolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		password  string
		minLength int
		wantErr   bool
	}{
		{"the minimum", strings.Repeat("a", 12), 12, false},
		{"one short", strings.Repeat("a", 11), 12, true},
		{"empty", "", 12, true},
		{"runes not bytes", "sèslongpass", 11, false},
		{"a space is a character", strings.Repeat(" ", 12), 12, false},
		{"the maximum bytes", strings.Repeat("a", 1024), 12, false},
		{"one byte over", strings.Repeat("a", 1023) + "é", 12, true},
		{"a newline", "twelve\ncharacters", 12, true},
		{"a nul", "twelve\x00characters", 12, true},
		{"a C1 control", "twelve\u0085characters", 12, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := CheckPasswordPolicy(tt.password, tt.minLength)
			if (err != nil) != tt.wantErr {
				t.Errorf("CheckPasswordPolicy(%q, %d) = %v; want error: %v", tt.password, tt.minLength, err, tt.wantErr)
			}
		})
	}
}

func TestTokens(t *testing.T) {
	t.Parallel()

	token, tokenHash, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 43 || strings.ContainsAny(token, "+/=") {
		t.Errorf("token %q isn't 43 characters of unpadded URL-safe base64", token)
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != tokenBytes {
		t.Errorf("token %q doesn't decode to %d bytes: %v", token, tokenBytes, err)
	}
	if tokenHash != TokenHash(token) {
		t.Error("NewToken's hash differs from TokenHash")
	}
	if len(tokenHash) != 64 || strings.ToLower(tokenHash) != tokenHash || strings.ContainsAny(tokenHash, "ghijklmnopqrstuvwxyz") {
		t.Errorf("hash %q isn't 64 lowercase hex digits", tokenHash)
	}

	other, _, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if other == token {
		t.Error("two tokens are equal; the randomness is broken")
	}
	if TokenHash("") == tokenHash {
		t.Error("TokenHash of the empty token collides with a real token")
	}
}
