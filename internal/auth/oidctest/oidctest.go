// Package oidctest is a fake OpenID Connect provider for tests: discovery,
// JWKS, an authorization endpoint and a token endpoint, with a generated
// signing key and configurable claims and failures.
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Claims are the claims the provider puts in its ID tokens. Zero fields take
// the provider's defaults.
type Claims struct {
	Subject           string
	Email             string
	Name              string
	PreferredUsername string
	// Groups is the value of the groups claim: a []string, a string, or
	// anything else json.Marshal accepts. Nil omits the claim.
	Groups      any
	GroupsClaim string
	// Nonce, if set, replaces the nonce from the authorization request.
	Nonce string
	// Audience, if set, replaces the client ID.
	Audience any
	// Issuer, if set, replaces the provider's URL.
	Issuer string
	// Expiry, if set, replaces now plus five minutes.
	Expiry time.Time
	// SigningKey, if set, signs the token instead of the provider's key.
	SigningKey *rsa.PrivateKey
	// Kid, if set, replaces the key ID in the token's header.
	Kid string
	// Extra holds further claims, merged in last.
	Extra map[string]any
}

type code struct {
	nonce       string
	challenge   string
	redirectURI string
	clientID    string
	used        bool
}

// Provider is a fake OpenID Connect provider.
type Provider struct {
	server *httptest.Server
	issuer string
	key    *rsa.PrivateKey
	kid    string

	mu             sync.Mutex
	clientID       string
	clientSecret   string
	claims         Claims
	authorizeError string
	tokenError     string
	discoveryError bool
	codes          map[string]*code
	lastAuthorize  url.Values
	discoveryCount int
	tokenCount     int
}

// New starts a fake provider with a generated RSA key and default client
// credentials (trueup / example-secret). It closes the server when the test
// ends.
func New(tb testing.TB) *Provider {
	tb.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		tb.Fatalf("oidctest: generate a signing key: %v", err)
	}
	p := &Provider{
		key:          key,
		kid:          "test-key",
		clientID:     "trueup",
		clientSecret: "example-secret",
		codes:        map[string]*code{},
	}
	p.server = httptest.NewServer(http.HandlerFunc(p.serveHTTP))
	p.issuer = p.server.URL
	tb.Cleanup(p.Close)
	return p
}

// URL returns the provider's issuer URL.
func (p *Provider) URL() string { return p.issuer }

// Close stops the provider's server.
func (p *Provider) Close() { p.server.Close() }

// SetClient sets the client ID and secret the provider expects.
func (p *Provider) SetClient(id, secret string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clientID, p.clientSecret = id, secret
}

// SetClaims sets the claims the provider puts in its ID tokens.
func (p *Provider) SetClaims(c Claims) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.claims = c
}

// SetAuthorizeError makes the authorization endpoint redirect with an error.
func (p *Provider) SetAuthorizeError(code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.authorizeError = code
}

// SetTokenError makes the token endpoint answer with an error.
func (p *Provider) SetTokenError(code string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokenError = code
}

// SetDiscoveryError makes the discovery endpoint answer 500.
func (p *Provider) SetDiscoveryError(fail bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.discoveryError = fail
}

// LastAuthorize returns the query of the last authorization request.
func (p *Provider) LastAuthorize() url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := url.Values{}
	for k, v := range p.lastAuthorize {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// DiscoveryRequests returns how many discovery requests the provider has
// answered.
func (p *Provider) DiscoveryRequests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.discoveryCount
}

// TokenRequests returns how many token requests the provider has answered.
func (p *Provider) TokenRequests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tokenCount
}

func (p *Provider) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		p.handleDiscovery(w, r)
	case "/jwks":
		p.handleJWKS(w, r)
	case "/authorize":
		p.handleAuthorize(w, r)
	case "/token":
		p.handleToken(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (p *Provider) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	p.discoveryCount++
	fail := p.discoveryError
	p.mu.Unlock()
	if fail {
		http.Error(w, "discovery is down", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"issuer":                                p.issuer,
		"authorization_endpoint":                p.issuer + "/authorize",
		"token_endpoint":                        p.issuer + "/token",
		"jwks_uri":                              p.issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported":                      []string{"openid", "profile", "email"},
	})
}

func (p *Provider) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	n := base64.RawURLEncoding.EncodeToString(p.key.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(p.key.PublicKey.E)).Bytes())
	writeJSON(w, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": p.kid, "use": "sig", "alg": "RS256", "n": n, "e": e,
	}}})
}

func (p *Provider) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p.mu.Lock()
	p.lastAuthorize = q
	clientID := p.clientID
	authErr := p.authorizeError
	p.mu.Unlock()

	redirectURI := q.Get("redirect_uri")
	if redirectURI == "" {
		http.Error(w, "missing redirect_uri", http.StatusBadRequest)
		return
	}
	if !isValidRedirect(redirectURI) {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	if authErr != "" {
		redirectWithError(w, r, redirectURI, q.Get("state"), authErr)
		return
	}
	switch {
	case q.Get("response_type") != "code":
		http.Error(w, "response_type must be code", http.StatusBadRequest)
		return
	case q.Get("client_id") != clientID:
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	case !strings.Contains(" "+q.Get("scope")+" ", " openid "):
		http.Error(w, "scope must include openid", http.StatusBadRequest)
		return
	case q.Get("state") == "":
		http.Error(w, "missing state", http.StatusBadRequest)
		return
	case q.Get("nonce") == "":
		http.Error(w, "missing nonce", http.StatusBadRequest)
		return
	case q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256":
		http.Error(w, "PKCE S256 is required", http.StatusBadRequest)
		return
	}
	codeValue, err := randomValue()
	if err != nil {
		http.Error(w, "generate a code", http.StatusInternalServerError)
		return
	}
	p.mu.Lock()
	p.codes[codeValue] = &code{
		nonce: q.Get("nonce"), challenge: q.Get("code_challenge"),
		redirectURI: redirectURI, clientID: q.Get("client_id"),
	}
	p.mu.Unlock()
	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	v := u.Query()
	v.Set("code", codeValue)
	v.Set("state", q.Get("state"))
	u.RawQuery = v.Encode()
	//nolint:gosec // G710: the redirect target is the test client's registered redirect_uri
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func redirectWithError(w http.ResponseWriter, r *http.Request, redirectURI, state, code string) {
	if !isValidRedirect(redirectURI) {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	u, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	v := u.Query()
	v.Set("error", code)
	if state != "" {
		v.Set("state", state)
	}
	u.RawQuery = v.Encode()
	//nolint:gosec // G710: the redirect target is the test client's registered redirect_uri
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// isValidRedirect reports whether raw is an absolute http or https URL with
// a host and no user info, the shape of a test client's redirect_uri. It
// returns a bool so that CodeQL's go/unvalidated-url-redirection query
// recognises it as a redirect barrier guard; the fake provider is a test
// helper and redirects only to the client's registered redirect_uri.
func isValidRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func (p *Provider) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	p.mu.Lock()
	p.tokenCount++
	clientID, clientSecret := p.clientID, p.clientSecret
	tokenErr := p.tokenError
	claims := p.claims
	p.mu.Unlock()

	gotID, gotSecret, ok := r.BasicAuth()
	if !ok {
		gotID, gotSecret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	if gotID != clientID || gotSecret != clientSecret {
		w.Header().Set("WWW-Authenticate", `Basic realm="oidctest"`)
		writeJSONStatus(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	if tokenErr != "" {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": tokenErr})
		return
	}
	if r.PostFormValue("grant_type") != "authorization_code" {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
		return
	}
	codeValue := r.PostFormValue("code")
	p.mu.Lock()
	c, found := p.codes[codeValue]
	replay := found && c.used
	if found && !c.used {
		c.used = true
	}
	p.mu.Unlock()
	if !found || replay {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	if r.PostFormValue("redirect_uri") != c.redirectURI {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	verifier := r.PostFormValue("code_verifier")
	if verifier == "" || pkceChallenge(verifier) != c.challenge {
		writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	idToken, err := p.idToken(claims, c)
	if err != nil {
		http.Error(w, "sign the ID token", http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"access_token": "access-token",
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
	})
}

func (p *Provider) idToken(c Claims, req *code) (string, error) {
	now := time.Now()
	issuer := c.Issuer
	if issuer == "" {
		issuer = p.issuer
	}
	subject := c.Subject
	if subject == "" {
		subject = "user-1"
	}
	audience := c.Audience
	if audience == nil {
		audience = p.clientID
	}
	nonce := c.Nonce
	if nonce == "" {
		nonce = req.nonce
	}
	expiry := c.Expiry
	if expiry.IsZero() {
		expiry = now.Add(5 * time.Minute)
	}
	payload := map[string]any{
		"iss":   issuer,
		"sub":   subject,
		"aud":   audience,
		"exp":   expiry.Unix(),
		"iat":   now.Unix(),
		"nonce": nonce,
	}
	if c.Email != "" {
		payload["email"] = c.Email
	}
	if c.Name != "" {
		payload["name"] = c.Name
	}
	if c.PreferredUsername != "" {
		payload["preferred_username"] = c.PreferredUsername
	}
	if c.Groups != nil {
		claim := c.GroupsClaim
		if claim == "" {
			claim = "groups"
		}
		payload[claim] = c.Groups
	}
	for k, v := range c.Extra {
		payload[k] = v
	}
	key := c.SigningKey
	if key == nil {
		key = p.key
	}
	kid := c.Kid
	if kid == "" {
		kid = p.kid
	}
	return signRS256(payload, key, kid)
}

func signRS256(payload map[string]any, key *rsa.PrivateKey, kid string) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomValue() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func writeJSON(w http.ResponseWriter, v any) { writeJSONStatus(w, http.StatusOK, v) }

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
