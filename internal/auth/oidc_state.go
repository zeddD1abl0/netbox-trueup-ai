package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// The OpenID Connect sign-in state: a short-lived, HMAC-signed cookie that
// carries the state, nonce, PKCE verifier and where to go afterwards
// (docs/handoff/decisions/step32-oidc-decisions.md). Nothing is stored on
// the server, so a restart or another replica invalidates a flow in flight.

const (
	// StateCookieName is the cookie that carries the signed state.
	StateCookieName = "trueup_oidc_state"
	// StateTTL is how long a sign-in flow may take from start to callback.
	StateTTL = 10 * time.Minute
	// stateRandomBytes is how much randomness the state and nonce carry.
	stateRandomBytes = 32
)

// ErrInvalidState means a state cookie is missing, malformed, tampered with
// or incomplete.
var ErrInvalidState = errors.New("invalid OpenID Connect state")

// ErrStateExpired means a state cookie is past its expiry.
var ErrStateExpired = errors.New("expired OpenID Connect state")

// OIDCState is what a sign-in flow carries from start to callback.
type OIDCState struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Next     string `json:"next"`
	// Expires is when the flow must finish, in Unix seconds.
	Expires int64 `json:"exp"`
}

// NewState starts a sign-in flow: it returns the state, nonce and PKCE
// verifier to use, and the signed cookie value that carries them.
func (o *OIDC) NewState(next string, now time.Time) (OIDCState, string, error) {
	state, err := randomStateValue()
	if err != nil {
		return OIDCState{}, "", fmt.Errorf("generate the OpenID Connect state: %w", err)
	}
	nonce, err := randomStateValue()
	if err != nil {
		return OIDCState{}, "", fmt.Errorf("generate the OpenID Connect nonce: %w", err)
	}
	st := OIDCState{
		State:    state,
		Nonce:    nonce,
		Verifier: oauth2.GenerateVerifier(),
		Next:     next,
		Expires:  now.Add(StateTTL).Unix(),
	}
	value, err := o.signState(st)
	if err != nil {
		return OIDCState{}, "", err
	}
	return st, value, nil
}

// ParseState checks a state cookie's signature and expiry and returns what
// it carries.
func (o *OIDC) ParseState(value string, now time.Time) (OIDCState, error) {
	payload, mac, ok := strings.Cut(value, ".")
	if !ok || payload == "" || mac == "" {
		return OIDCState{}, ErrInvalidState
	}
	gotMAC, err := base64.RawURLEncoding.DecodeString(mac)
	if err != nil {
		return OIDCState{}, ErrInvalidState
	}
	wantMAC := hmacSHA256(o.stateKey, []byte(payload))
	if !hmac.Equal(gotMAC, wantMAC) {
		return OIDCState{}, ErrInvalidState
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return OIDCState{}, ErrInvalidState
	}
	var st OIDCState
	if err := json.Unmarshal(raw, &st); err != nil {
		return OIDCState{}, ErrInvalidState
	}
	if st.State == "" || st.Nonce == "" || st.Verifier == "" {
		return OIDCState{}, ErrInvalidState
	}
	if now.Unix() >= st.Expires {
		return OIDCState{}, ErrStateExpired
	}
	return st, nil
}

// signState encodes st and signs it with the state key.
func (o *OIDC) signState(st OIDCState) (string, error) {
	raw, err := json.Marshal(st)
	if err != nil {
		return "", fmt.Errorf("encode the OpenID Connect state: %w", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmacSHA256(o.stateKey, []byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

func hmacSHA256(key, msg []byte) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write(msg)
	return m.Sum(nil)
}

func randomStateValue() (string, error) {
	b := make([]byte, stateRandomBytes)
	if _, err := randRead(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
