package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth/oidctest"
)

func testOIDC(t *testing.T, p *oidctest.Provider) *OIDC {
	t.Helper()
	o, err := NewOIDC(OIDCConfig{
		Issuer:       p.URL(),
		ClientID:     "trueup",
		ClientSecret: "example-secret",
		Scopes:       []string{"openid", "profile", "email"},
		GroupsClaim:  "groups",
		RedirectURL:  "https://trueup.example.com/auth/oidc/callback",
	})
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	return o
}

// authorize runs an authorization request against the fake provider and
// returns the code and state it redirects with.
func authorize(t *testing.T, authURL string) (code, state string) {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, authURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("authorize Location: %v", err)
	}
	return loc.Query().Get("code"), loc.Query().Get("state")
}

func TestOIDCFlow(t *testing.T) {
	t.Parallel()
	p := oidctest.New(t)
	p.SetClaims(oidctest.Claims{
		Subject: "sub-1", Email: "alice@example.com", Name: "Alice",
		PreferredUsername: "alice", Groups: []string{"NetOps", "viewers", "bad group"},
	})
	o := testOIDC(t, p)
	now := time.Now()
	st, cookie, err := o.NewState("/admin/users", now)
	if err != nil {
		t.Fatalf("NewState: %v", err)
	}
	parsed, err := o.ParseState(cookie, now)
	if err != nil {
		t.Fatalf("ParseState: %v", err)
	}
	if parsed != st {
		t.Errorf("ParseState = %+v, want %+v", parsed, st)
	}
	authURL, err := o.AuthCodeURL(t.Context(), st.State, st.Nonce, st.Verifier)
	if err != nil {
		t.Fatalf("AuthCodeURL: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != "trueup" ||
		q.Get("redirect_uri") != "https://trueup.example.com/auth/oidc/callback" ||
		q.Get("scope") != "openid profile email" || q.Get("state") != st.State ||
		q.Get("nonce") != st.Nonce || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		t.Errorf("authorization URL query = %v", q)
	}
	code, state := authorize(t, authURL)
	if state != st.State || code == "" {
		t.Fatalf("authorize returned code %q, state %q; want state %q", code, state, st.State)
	}
	claims, err := o.Exchange(t.Context(), code, st.Verifier, st.Nonce)
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if claims.Subject != "sub-1" || claims.Email != "alice@example.com" || claims.Name != "Alice" || claims.PreferredUsername != "alice" {
		t.Errorf("claims = %+v", claims)
	}
	if diff := cmp.Diff([]string{"netops", "viewers"}, claims.Groups); diff != "" {
		t.Errorf("groups (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"bad group"}, claims.IgnoredGroups); diff != "" {
		t.Errorf("ignored groups (-want +got):\n%s", diff)
	}
	if got := DeriveUsername(claims); got != "alice" {
		t.Errorf("DeriveUsername = %q, want alice", got)
	}
	// The code is one-time.
	if _, err := o.Exchange(t.Context(), code, st.Verifier, st.Nonce); err == nil {
		t.Error("Exchange of a replayed code: want an error")
	}
}

func TestOIDCVerificationFailures(t *testing.T) {
	t.Parallel()
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		setup    func(*oidctest.Provider)
		exchange func(t *testing.T, o *OIDC, st OIDCState, code string) error
	}{
		{name: "wrong nonce", setup: func(p *oidctest.Provider) { p.SetClaims(oidctest.Claims{Nonce: "other"}) }},
		{name: "wrong audience", setup: func(p *oidctest.Provider) { p.SetClaims(oidctest.Claims{Audience: "other-client"}) }},
		{name: "wrong issuer", setup: func(p *oidctest.Provider) { p.SetClaims(oidctest.Claims{Issuer: "https://other.example.com"}) }},
		{name: "expired token", setup: func(p *oidctest.Provider) { p.SetClaims(oidctest.Claims{Expiry: time.Now().Add(-time.Hour)}) }},
		{name: "bad signature", setup: func(p *oidctest.Provider) { p.SetClaims(oidctest.Claims{SigningKey: otherKey}) }},
		{name: "unknown key id", setup: func(p *oidctest.Provider) { p.SetClaims(oidctest.Claims{Kid: "other-key"}) }},
		{name: "token endpoint error", setup: func(p *oidctest.Provider) { p.SetTokenError("invalid_grant") }},
		{name: "wrong PKCE verifier", exchange: func(t *testing.T, o *OIDC, st OIDCState, code string) error {
			_, err := o.Exchange(t.Context(), code, "wrong-verifier", st.Nonce)
			return err
		}},
		{name: "wrong nonce expected", exchange: func(t *testing.T, o *OIDC, st OIDCState, code string) error {
			_, err := o.Exchange(t.Context(), code, st.Verifier, "other-nonce")
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := oidctest.New(t)
			if tt.setup != nil {
				tt.setup(p)
			}
			o := testOIDC(t, p)
			st, _, err := o.NewState("", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			authURL, err := o.AuthCodeURL(t.Context(), st.State, st.Nonce, st.Verifier)
			if err != nil {
				t.Fatalf("AuthCodeURL: %v", err)
			}
			code, _ := authorize(t, authURL)
			if code == "" {
				t.Fatal("no code from authorize")
			}
			var exchangeErr error
			if tt.exchange != nil {
				exchangeErr = tt.exchange(t, o, st, code)
			} else {
				_, exchangeErr = o.Exchange(t.Context(), code, st.Verifier, st.Nonce)
			}
			if exchangeErr == nil {
				t.Error("Exchange succeeded, want an error")
			}
		})
	}
}

func TestOIDCDiscovery(t *testing.T) {
	t.Parallel()
	p := oidctest.New(t)
	o := testOIDC(t, p)
	// A discovery failure isn't cached: the next attempt tries again.
	p.SetDiscoveryError(true)
	if _, err := o.AuthCodeURL(t.Context(), "s", "n", "v"); err == nil {
		t.Fatal("AuthCodeURL with discovery down: want an error")
	}
	p.SetDiscoveryError(false)
	if _, err := o.AuthCodeURL(t.Context(), "s", "n", "v"); err != nil {
		t.Fatalf("AuthCodeURL after discovery recovers: %v", err)
	}
	if _, err := o.AuthCodeURL(t.Context(), "s", "n", "v"); err != nil {
		t.Fatalf("AuthCodeURL again: %v", err)
	}
	if got := p.DiscoveryRequests(); got != 2 {
		t.Errorf("discovery requests = %d, want 2 (one failure, one success cached)", got)
	}
}

func TestOIDCResponseLimit(t *testing.T) {
	t.Parallel()
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issuer":"` + strings.Repeat("x", maxOIDCResponseBytes+1) + `"}`))
	}))
	defer big.Close()
	o, err := NewOIDC(OIDCConfig{
		Issuer: big.URL, ClientID: "trueup", ClientSecret: "example-secret",
		Scopes: []string{"openid"}, GroupsClaim: "groups",
		RedirectURL: "https://trueup.example.com/auth/oidc/callback",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.AuthCodeURL(t.Context(), "s", "n", "v"); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("AuthCodeURL with an oversized discovery document = %v, want an error saying it is too large", err)
	}
}

func TestOIDCNoRedirects(t *testing.T) {
	t.Parallel()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example.com/.well-known/openid-configuration", http.StatusFound)
	}))
	defer redirect.Close()
	o, err := NewOIDC(OIDCConfig{
		Issuer: redirect.URL, ClientID: "trueup", ClientSecret: "example-secret",
		Scopes: []string{"openid"}, GroupsClaim: "groups",
		RedirectURL: "https://trueup.example.com/auth/oidc/callback",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.AuthCodeURL(t.Context(), "s", "n", "v"); err == nil {
		t.Error("AuthCodeURL following a redirect: want an error")
	}
}

func TestOIDCState(t *testing.T) {
	t.Parallel()
	p := oidctest.New(t)
	o := testOIDC(t, p)
	now := time.Now()
	st, value, err := o.NewState("/admin/users", now)
	if err != nil {
		t.Fatal(err)
	}
	if st.State == "" || st.Nonce == "" || st.Verifier == "" || st.State == st.Nonce {
		t.Errorf("NewState = %+v, want distinct state, nonce and verifier", st)
	}
	got, err := o.ParseState(value, now)
	if err != nil {
		t.Fatalf("ParseState: %v", err)
	}
	if got != st {
		t.Errorf("ParseState = %+v, want %+v", got, st)
	}
	payload, mac, _ := strings.Cut(value, ".")
	if _, err := o.ParseState(payload+"x."+mac, now); !errors.Is(err, ErrInvalidState) {
		t.Errorf("ParseState of a tampered payload = %v, want ErrInvalidState", err)
	}
	if _, err := o.ParseState(payload+"."+mac+"x", now); !errors.Is(err, ErrInvalidState) {
		t.Errorf("ParseState of a tampered MAC = %v, want ErrInvalidState", err)
	}
	if _, err := o.ParseState("not-a-cookie", now); !errors.Is(err, ErrInvalidState) {
		t.Errorf("ParseState of a malformed cookie = %v, want ErrInvalidState", err)
	}
	other := testOIDC(t, p)
	if _, err := other.ParseState(value, now); !errors.Is(err, ErrInvalidState) {
		t.Errorf("ParseState with another key = %v, want ErrInvalidState", err)
	}
	if _, err := o.ParseState(value, now.Add(StateTTL)); !errors.Is(err, ErrStateExpired) {
		t.Errorf("ParseState at expiry = %v, want ErrStateExpired", err)
	}
}

func TestNewOIDCValidation(t *testing.T) {
	t.Parallel()
	valid := OIDCConfig{
		Issuer: "https://idp.example.com", ClientID: "trueup", ClientSecret: "example-secret",
		Scopes: []string{"openid"}, GroupsClaim: "groups",
		RedirectURL: "https://trueup.example.com/auth/oidc/callback",
	}
	if _, err := NewOIDC(valid); err != nil {
		t.Fatalf("NewOIDC with a valid config: %v", err)
	}
	tests := []struct {
		name   string
		change func(*OIDCConfig)
	}{
		{name: "no issuer", change: func(c *OIDCConfig) { c.Issuer = "" }},
		{name: "issuer over plain http elsewhere", change: func(c *OIDCConfig) { c.Issuer = "http://idp.example.com" }},
		{name: "issuer with a query", change: func(c *OIDCConfig) { c.Issuer = "https://idp.example.com?x=1" }},
		{name: "issuer with a user name", change: func(c *OIDCConfig) { c.Issuer = "https://user@idp.example.com" }},
		{name: "no client ID", change: func(c *OIDCConfig) { c.ClientID = "" }},
		{name: "client ID with a space", change: func(c *OIDCConfig) { c.ClientID = "true up" }},
		{name: "no client secret", change: func(c *OIDCConfig) { c.ClientSecret = "" }},
		{name: "client secret with a control character", change: func(c *OIDCConfig) { c.ClientSecret = "secret\n" }},
		{name: "no redirect URL", change: func(c *OIDCConfig) { c.RedirectURL = "" }},
		{name: "relative redirect URL", change: func(c *OIDCConfig) { c.RedirectURL = "/auth/oidc/callback" }},
		{name: "redirect URL with a fragment", change: func(c *OIDCConfig) { c.RedirectURL = "https://trueup.example.com/auth/oidc/callback#x" }},
		{name: "no groups claim", change: func(c *OIDCConfig) { c.GroupsClaim = "" }},
		{name: "groups claim with a space", change: func(c *OIDCConfig) { c.GroupsClaim = "my groups" }},
		{name: "no openid scope", change: func(c *OIDCConfig) { c.Scopes = []string{"profile"} }},
		{name: "empty scope", change: func(c *OIDCConfig) { c.Scopes = []string{"openid", ""} }},
		{name: "scope with a space", change: func(c *OIDCConfig) { c.Scopes = []string{"openid", "profile email"} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := valid
			tt.change(&cfg)
			if _, err := NewOIDC(cfg); err == nil {
				t.Error("NewOIDC: want an error")
			}
		})
	}
}

func TestDeriveUsername(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		claims OIDCClaims
		want   string
	}{
		{name: "preferred username", claims: OIDCClaims{PreferredUsername: "Alice", Email: "bob@example.com", Subject: "sub"}, want: "alice"},
		{name: "email local part", claims: OIDCClaims{Email: "Bob.Smith+tag@example.com", Subject: "sub"}, want: "bob.smith-tag"},
		{name: "subject", claims: OIDCClaims{Subject: "User-123"}, want: "user-123"},
		{name: "normalized", claims: OIDCClaims{PreferredUsername: "  Alice / Ops  "}, want: "alice-ops"},
		{name: "leading punctuation", claims: OIDCClaims{PreferredUsername: "..alice"}, want: "alice"},
		{name: "too long", claims: OIDCClaims{PreferredUsername: strings.Repeat("a", 80)}, want: strings.Repeat("a", 64)},
		{name: "empty preferred falls back", claims: OIDCClaims{PreferredUsername: "!!!", Email: "carol@example.com"}, want: "carol"},
		{name: "all empty falls back to a hash", claims: OIDCClaims{Subject: "!!!"}, want: "oidc-" + hashPrefix("!!!")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := DeriveUsername(tt.claims); got != tt.want {
				t.Errorf("DeriveUsername(%+v) = %q, want %q", tt.claims, got, tt.want)
			}
		})
	}
}

func hashPrefix(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func TestParseGroups(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		raw         string
		max         int
		wantGroups  []string
		wantIgnored []string
		wantErr     bool
	}{
		{name: "absent", raw: ""},
		{name: "null", raw: "null"},
		{name: "array", raw: `["NetOps","viewers"]`, wantGroups: []string{"netops", "viewers"}},
		{name: "single string", raw: `"NetOps"`, wantGroups: []string{"netops"}},
		{name: "duplicates and spaces", raw: `[" netops ","netops","NETOPS"]`, wantGroups: []string{"netops"}},
		{name: "invalid names ignored", raw: `["netops","bad group","a/b",""]`, wantGroups: []string{"netops"}, wantIgnored: []string{"", "a/b", "bad group"}},
		{name: "not a string or array", raw: `{"a":1}`, wantErr: true},
		{name: "array with a number", raw: `["netops",1]`, wantErr: true},
		{name: "too many", raw: `["a","b","c"]`, max: 2, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			max := tt.max
			if max == 0 {
				max = 1000
			}
			groups, ignored, err := ParseGroups(json.RawMessage(tt.raw), max)
			if tt.wantErr {
				if err == nil {
					t.Error("ParseGroups: want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseGroups: %v", err)
			}
			if diff := cmp.Diff(tt.wantGroups, groups, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("groups (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantIgnored, ignored, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("ignored (-want +got):\n%s", diff)
			}
		})
	}
}

func TestOIDCTestProviderRejectsBadRedirectURI(t *testing.T) {
	t.Parallel()
	p := oidctest.New(t)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, redirectURI := range []string{
		"not-a-url",
		"https:///callback",
		"ftp://example.com/callback",
		"https://user@example.com/callback",
	} {
		u := p.URL() + "/authorize?response_type=code&client_id=trueup&scope=openid&state=s&nonce=n&code_challenge=c&code_challenge_method=S256&redirect_uri=" + url.QueryEscape(redirectURI)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("authorize with redirect_uri %q: %v", redirectURI, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("authorize with redirect_uri %q: status = %d, want 400", redirectURI, resp.StatusCode)
		}
	}
}
