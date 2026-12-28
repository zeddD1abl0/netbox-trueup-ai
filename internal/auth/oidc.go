package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OpenID Connect sign-in: discovery, the authorization code flow with PKCE,
// and ID token verification
// (docs/adr/0046-sign-in-methods-and-proxy-authentication.md,
// docs/adr/0047-sessions-and-openid-connect-library.md). This is the one part
// of the package that does I/O; the state, username and claim helpers stay
// pure.

const (
	// oidcRequestTimeout bounds discovery, the token exchange and the JWKS
	// fetch.
	oidcRequestTimeout = 10 * time.Second
	// maxOIDCResponseBytes is the most TrueUp reads of a discovery, JWKS or
	// token response.
	maxOIDCResponseBytes = 1 << 20
	// maxOIDCGroups is the most groups a groups claim may list.
	maxOIDCGroups = 1000
)

// OIDCConfig is what TrueUp needs to sign people in with an OpenID Connect
// provider.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       []string
	GroupsClaim  string
	RedirectURL  string
	// HTTPClient, if set, is used for discovery, the token exchange and the
	// JWKS fetch. Only tests set it.
	HTTPClient *http.Client
	// Now, if set, returns the current time. Only tests set it.
	Now func() time.Time
}

// OIDC is an OpenID Connect client for one provider. Discovery runs on the
// first use and is cached; a failure isn't cached, so the next attempt tries
// again.
type OIDC struct {
	cfg      OIDCConfig
	client   *http.Client
	now      func() time.Time
	stateKey []byte

	mu       sync.Mutex
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	oauth2   *oauth2.Config
}

// NewOIDC checks cfg and returns a client for it. It does no network I/O.
func NewOIDC(cfg OIDCConfig) (*OIDC, error) {
	if err := validateOIDCConfig(cfg); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := randRead(key); err != nil {
		return nil, fmt.Errorf("generate the OpenID Connect state key: %w", err)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: oidcRequestTimeout,
			// A redirect from a discovery, JWKS or token endpoint could send
			// the client secret elsewhere; refuse it.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     &limitTransport{base: http.DefaultTransport, limit: maxOIDCResponseBytes},
		}
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &OIDC{cfg: cfg, client: client, now: now, stateKey: key}, nil
}

// validateOIDCConfig checks the settings the client itself relies on, so
// that a caller that skipped configuration validation still can't send the
// client secret over plain HTTP or to a malformed endpoint.
func validateOIDCConfig(cfg OIDCConfig) error {
	switch {
	case cfg.Issuer == "":
		return errors.New("OpenID Connect needs an issuer")
	case cfg.ClientID == "":
		return errors.New("OpenID Connect needs a client ID")
	case cfg.ClientSecret == "":
		return errors.New("OpenID Connect needs a client secret")
	case cfg.RedirectURL == "":
		return errors.New("OpenID Connect needs a redirect URL")
	case cfg.GroupsClaim == "":
		return errors.New("OpenID Connect needs a groups claim")
	}
	if problem := oidcURLProblem(cfg.Issuer, true); problem != "" {
		return fmt.Errorf("OpenID Connect issuer: %s", problem)
	}
	if problem := oidcURLProblem(cfg.RedirectURL, false); problem != "" {
		return fmt.Errorf("OpenID Connect redirect URL: %s", problem)
	}
	if len(cfg.ClientID) > 512 || hasSpaceOrControl(cfg.ClientID) {
		return errors.New("OpenID Connect client ID must be at most 512 characters with no white space or control characters")
	}
	if len(cfg.ClientSecret) > 4096 || strings.ContainsFunc(cfg.ClientSecret, unicode.IsControl) {
		return errors.New("OpenID Connect client secret must be at most 4096 bytes with no control characters")
	}
	if len(cfg.GroupsClaim) > 128 || hasSpaceOrControl(cfg.GroupsClaim) {
		return errors.New("OpenID Connect groups claim must be at most 128 characters with no white space or control characters")
	}
	hasOpenID := false
	for _, scope := range cfg.Scopes {
		if scope == "" || len(scope) > 128 || hasSpaceOrControl(scope) {
			return fmt.Errorf("OpenID Connect scope %q must be one word of at most 128 characters", scope)
		}
		if scope == oidc.ScopeOpenID {
			hasOpenID = true
		}
	}
	if !hasOpenID {
		return errors.New("OpenID Connect scopes must include openid")
	}
	return nil
}

// oidcURLProblem returns what is wrong with an OpenID Connect URL, or "".
// The issuer must be https, or http on this machine; the redirect URL may
// be http too, since a test or a local deployment may use it.
func oidcURLProblem(raw string, issuer bool) string {
	u, err := url.Parse(raw)
	scheme := strings.ToLower(u.Scheme)
	switch {
	case err != nil || u.Opaque != "" || u.Hostname() == "" || (scheme != "https" && scheme != "http"):
		return "must be an absolute https URL"
	case issuer && scheme == "http" && !isLoopbackHost(u.Hostname()):
		return "must use https: http is allowed only on this machine"
	case u.User != nil:
		return "must not contain a user name or password"
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		return "must not have a query or fragment"
	case hasSpaceOrControl(raw):
		return "must not contain white space or control characters"
	}
	return ""
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func hasSpaceOrControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
}

// Issuer returns the provider's issuer URL.
func (o *OIDC) Issuer() string { return o.cfg.Issuer }

// providerAndConfig returns the discovered provider's OAuth2 config and ID
// token verifier, discovering the provider on first use.
func (o *OIDC) providerAndConfig(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil {
		return o.oauth2, o.verifier, nil
	}
	ctx, cancel := context.WithTimeout(ctx, oidcRequestTimeout)
	defer cancel()
	ctx = oidc.ClientContext(ctx, o.client)
	p, err := oidc.NewProvider(ctx, o.cfg.Issuer)
	if err != nil {
		return nil, nil, fmt.Errorf("discover the OpenID Connect provider: %w", err)
	}
	o.provider = p
	o.verifier = p.Verifier(&oidc.Config{ClientID: o.cfg.ClientID, Now: o.now})
	o.oauth2 = &oauth2.Config{
		ClientID:     o.cfg.ClientID,
		ClientSecret: o.cfg.ClientSecret,
		RedirectURL:  o.cfg.RedirectURL,
		Scopes:       o.cfg.Scopes,
		Endpoint:     p.Endpoint(),
	}
	return o.oauth2, o.verifier, nil
}

// AuthCodeURL returns the provider's authorization URL for a sign-in, with
// the state, nonce and PKCE S256 challenge.
func (o *OIDC) AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	cfg, _, err := o.providerAndConfig(ctx)
	if err != nil {
		return "", err
	}
	return cfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)), nil
}

// Exchange trades an authorization code for an ID token, verifies the token
// (signature, issuer, audience, expiry) and checks its nonce, returning the
// claims TrueUp uses.
func (o *OIDC) Exchange(ctx context.Context, code, verifier, nonce string) (OIDCClaims, error) {
	cfg, tokenVerifier, err := o.providerAndConfig(ctx)
	if err != nil {
		return OIDCClaims{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, oidcRequestTimeout)
	defer cancel()
	ctx = oidc.ClientContext(ctx, o.client)
	token, err := cfg.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("exchange the authorization code: %w", err)
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok || raw == "" {
		return OIDCClaims{}, errors.New("the token response has no id_token")
	}
	idToken, err := tokenVerifier.Verify(ctx, raw)
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("verify the ID token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return OIDCClaims{}, errors.New("the ID token's nonce doesn't match")
	}
	if idToken.Subject == "" {
		return OIDCClaims{}, errors.New("the ID token has no subject")
	}
	return o.claims(idToken)
}

// OIDCClaims are the claims TrueUp takes from a verified ID token.
type OIDCClaims struct {
	Subject           string
	Email             string
	Name              string
	PreferredUsername string
	// Groups are the normalized group names from the groups claim, sorted.
	Groups []string
	// IgnoredGroups are the claim's names that aren't valid group names.
	IgnoredGroups []string
}

// claims reads the claims TrueUp uses from a verified ID token.
func (o *OIDC) claims(t *oidc.IDToken) (OIDCClaims, error) {
	var raw map[string]json.RawMessage
	if err := t.Claims(&raw); err != nil {
		return OIDCClaims{}, fmt.Errorf("read the ID token's claims: %w", err)
	}
	c := OIDCClaims{
		Subject:           t.Subject,
		Email:             rawString(raw["email"]),
		Name:              rawString(raw["name"]),
		PreferredUsername: rawString(raw["preferred_username"]),
	}
	groups, ignored, err := ParseGroups(raw[o.cfg.GroupsClaim], maxOIDCGroups)
	if err != nil {
		return OIDCClaims{}, err
	}
	c.Groups, c.IgnoredGroups = groups, ignored
	return c, nil
}

// rawString returns the JSON string in raw, or "" if it isn't one.
func rawString(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// ParseGroups reads a groups claim: a JSON array of strings or a single
// string. Names are trimmed and lowercased; names that aren't valid group
// names are returned in ignored, and more than max names is an error.
func ParseGroups(raw json.RawMessage, max int) (groups, ignored []string, err error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil, nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		var one string
		if err := json.Unmarshal(raw, &one); err != nil {
			return nil, nil, errors.New("the groups claim isn't a string or an array of strings")
		}
		names = []string{one}
	}
	if len(names) > max {
		return nil, nil, fmt.Errorf("the groups claim lists %d groups, more than %d", len(names), max)
	}
	seen := map[string]bool{}
	for _, name := range names {
		n := strings.ToLower(strings.TrimSpace(name))
		if !validGroupName(n) {
			ignored = append(ignored, name)
			continue
		}
		if !seen[n] {
			seen[n] = true
			groups = append(groups, n)
		}
	}
	slices.Sort(groups)
	slices.Sort(ignored)
	return groups, ignored, nil
}

// limitTransport caps the size of the identity provider's responses.
type limitTransport struct {
	base  http.RoundTripper
	limit int64
}

func (t *limitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &limitedBody{r: resp.Body, c: resp.Body, left: t.limit}
	return resp, nil
}

var errOIDCResponseTooLarge = errors.New("the identity provider's response is too large")

// limitedBody reads at most left bytes and fails if the body holds more.
type limitedBody struct {
	r    io.Reader
	c    io.Closer
	left int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.left <= 0 {
		var one [1]byte
		n, err := b.r.Read(one[:])
		if n > 0 {
			return 0, errOIDCResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.left {
		p = p[:int(b.left)]
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	return n, err
}

func (b *limitedBody) Close() error { return b.c.Close() }
