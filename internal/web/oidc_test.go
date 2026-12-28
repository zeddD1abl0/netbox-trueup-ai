package web

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth/oidctest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// newOIDCClient builds an OpenID Connect client for the fake provider.
func newOIDCClient(t *testing.T, p *oidctest.Provider, mutate func(*auth.OIDCConfig)) *auth.OIDC {
	t.Helper()
	cfg := auth.OIDCConfig{
		Issuer:       p.URL(),
		ClientID:     "trueup",
		ClientSecret: "example-secret",
		Scopes:       []string{"openid", "profile", "email"},
		GroupsClaim:  "groups",
		RedirectURL:  "http://example.com/auth/oidc/callback",
	}
	if mutate != nil {
		mutate(&cfg)
	}
	client, err := auth.NewOIDC(cfg)
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	return client
}

// oidcTestServer builds a server with the fake provider's client and the
// given fake store, with generous rate limits unless mutate overrides them.
func oidcTestServer(t *testing.T, client *auth.OIDC, f *fakeAuth, mutate func(*Config)) *Server {
	t.Helper()
	if f == nil {
		f = newFakeAuth()
	}
	s, _ := testServer(t, func(c *Config) {
		c.Auth = f
		c.OIDC = client
		c.LocalEnabled = true
		c.Session = config.AuthSession{IdleTimeout: 30 * time.Minute, AbsoluteTimeout: 12 * time.Hour}
		c.PasswordMinLength = 8
		c.Limits = map[string]Limit{
			"theme":         {Rate: 1000, Burst: 1000},
			"oidc_start":    {Rate: 1000, Burst: 1000},
			"oidc_callback": {Rate: 1000, Burst: 1000},
		}
		if mutate != nil {
			mutate(c)
		}
	})
	return s
}

// startOIDCAt starts a sign-in at target and returns the provider's
// authorization URL, the state cookie and the authorization query.
func startOIDCAt(t *testing.T, s *Server, target string) (string, *http.Cookie, url.Values) {
	t.Helper()
	rec := do(t, s, http.MethodGet, target, nil, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("start status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	authURL := rec.Header().Get("Location")
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authorize URL %q: %v", authURL, err)
	}
	var stateCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.StateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("no state cookie set")
	}
	return authURL, stateCookie, u.Query()
}

// authorizeAtProvider asks the fake provider's authorization endpoint for a
// code and returns the callback URL it redirects to.
func authorizeAtProvider(t *testing.T, authURL string) string {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, authURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET authorize: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		t.Fatal("authorize response has no Location")
	}
	return loc
}

// oidcCallback sends the callback request with the given cookies.
func oidcCallback(t *testing.T, s *Server, callback string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var parts []string
	for _, c := range cookies {
		if c != nil {
			parts = append(parts, c.Name+"="+c.Value)
		}
	}
	headers := map[string]string{}
	if len(parts) > 0 {
		headers["Cookie"] = strings.Join(parts, "; ")
	}
	return do(t, s, http.MethodGet, callback, nil, headers)
}

func nextQuery(next string) string {
	if next == "" {
		return ""
	}
	return "?next=" + url.QueryEscape(next)
}

// callbackFor starts a sign-in and returns the provider's callback URL and
// the state cookie.
func callbackFor(t *testing.T, s *Server, next string) (string, *http.Cookie) {
	t.Helper()
	authURL, stateCookie, _ := startOIDCAt(t, s, "http://example.com/auth/oidc/start"+nextQuery(next))
	return authorizeAtProvider(t, authURL), stateCookie
}

// completeOIDC runs a whole sign-in and returns the callback response and
// the new session cookie.
func completeOIDC(t *testing.T, s *Server, next string) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()
	callback, stateCookie := callbackFor(t, s, next)
	rec := oidcCallback(t, s, callback, stateCookie)
	return rec, sessionCookie(t, rec)
}

func TestOIDCSignInFlow(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	p.SetClaims(oidctest.Claims{
		Subject: "sub-1", Email: "alice@example.com", Name: "Alice",
		PreferredUsername: "Alice", Groups: []string{"NetOps", "bad group", "netops"},
	})
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, nil)

	authURL, stateCookie, q := startOIDCAt(t, s, "http://example.com/auth/oidc/start?next=%2Fsources")
	for k, want := range map[string]string{
		"response_type":         "code",
		"client_id":             "trueup",
		"redirect_uri":          "http://example.com/auth/oidc/callback",
		"code_challenge_method": "S256",
	} {
		if got := q.Get(k); got != want {
			t.Errorf("authorize %s = %q, want %q", k, got, want)
		}
	}
	for _, k := range []string{"state", "nonce", "code_challenge"} {
		if q.Get(k) == "" {
			t.Errorf("authorize %s is empty", k)
		}
	}
	if !strings.Contains(" "+q.Get("scope")+" ", " openid ") {
		t.Errorf("authorize scope = %q, want openid", q.Get("scope"))
	}
	if !stateCookie.HttpOnly || stateCookie.SameSite != http.SameSiteLaxMode ||
		stateCookie.Path != "/auth/oidc" || stateCookie.MaxAge != int(auth.StateTTL/time.Second) ||
		stateCookie.Secure {
		t.Errorf("state cookie = %+v, want HttpOnly, Lax, /auth/oidc, %ds, not Secure",
			stateCookie, int(auth.StateTTL/time.Second))
	}

	callback := authorizeAtProvider(t, authURL)
	// A next in the callback query is never trusted: the signed state's
	// next is the one followed.
	u, err := url.Parse(callback)
	if err != nil {
		t.Fatal(err)
	}
	v := u.Query()
	v.Set("next", "https://evil.example")
	u.RawQuery = v.Encode()
	rec := oidcCallback(t, s, u.String(), stateCookie)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sources" {
		t.Fatalf("callback: status = %d, Location = %q, want 303 to /sources",
			rec.Code, rec.Header().Get("Location"))
	}
	cleared := false
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.StateCookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("the state cookie was not cleared on the callback")
	}
	cookie := sessionCookie(t, rec)
	if cookie == nil {
		t.Fatal("no session cookie set")
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" ||
		cookie.MaxAge != int(12*time.Hour/time.Second) || cookie.Secure {
		t.Errorf("session cookie = %+v, want HttpOnly, Lax, /, 12h, not Secure", cookie)
	}

	u2, ok := f.users["alice"]
	if !ok {
		t.Fatalf("user alice was not provisioned; users: %v", f.users)
	}
	if u2.Kind != "oidc" || u2.OIDCIssuer != p.URL() || u2.OIDCSubject != "sub-1" ||
		u2.Email != "alice@example.com" || u2.DisplayName != "Alice" {
		t.Errorf("provisioned user = %+v", u2)
	}
	if !slices.Equal(u2.Groups, []string{"netops"}) {
		t.Errorf("groups = %v, want [netops]", u2.Groups)
	}
	if g, ok := f.groups["oidc/netops"]; !ok || g.Source != "oidc" {
		t.Errorf("group oidc/netops = %+v, present = %v", g, ok)
	}
	sess, ok := f.sessions[auth.TokenHash(cookie.Value)]
	if !ok || sess.AuthMethod != "oidc" || sess.Username != "alice" {
		t.Errorf("session = %+v, present = %v", sess, ok)
	}
	in := f.lastOIDCSignIn
	if in == nil {
		t.Fatal("no OpenID Connect sign-in was recorded")
	}
	if in.Issuer != p.URL() || in.Subject != "sub-1" || in.Email != "alice@example.com" ||
		in.DisplayName != "Alice" || in.UsernameBase != "alice" || in.AuthMethod != "oidc" ||
		in.ClientAddress != "192.0.2.1" {
		t.Errorf("sign-in = %+v", in)
	}
	if !slices.Equal(in.Groups, []string{"netops"}) {
		t.Errorf("sign-in groups = %v, want [netops]", in.Groups)
	}
	if p.DiscoveryRequests() != 1 {
		t.Errorf("discovery requests = %d, want 1", p.DiscoveryRequests())
	}

	// A second sign-in updates the profile and groups and keeps the
	// username, and discovery stays cached.
	p.SetClaims(oidctest.Claims{
		Subject: "sub-1", Email: "alice2@example.com", Name: "Alice Two",
		PreferredUsername: "different", Groups: []string{"netops", "other"},
	})
	rec, cookie2 := completeOIDC(t, s, "")
	if rec.Code != http.StatusSeeOther || cookie2 == nil {
		t.Fatalf("second sign-in: status = %d, cookie = %v", rec.Code, cookie2)
	}
	u2 = f.users["alice"]
	if u2.Email != "alice2@example.com" || u2.DisplayName != "Alice Two" {
		t.Errorf("updated user = %+v", u2)
	}
	if !slices.Equal(u2.Groups, []string{"netops", "other"}) {
		t.Errorf("updated groups = %v, want [netops other]", u2.Groups)
	}
	if _, ok := f.groups["oidc/other"]; !ok {
		t.Error("group oidc/other was not created")
	}
	if _, ok := f.users["different"]; ok {
		t.Error("the username changed on the second sign-in")
	}
	if p.DiscoveryRequests() != 1 {
		t.Errorf("discovery requests after second sign-in = %d, want 1", p.DiscoveryRequests())
	}
}

func TestOIDCSignInUsernameCollisionAndNoLocalLinking(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	p.SetClaims(oidctest.Claims{Subject: "sub-1", Email: "alice@example.com", PreferredUsername: "alice"})
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth(store.User{
		ID: 1, Username: "alice", Kind: "local", PasswordHash: "x", Roles: []string{"administrator"},
	})
	s := oidcTestServer(t, client, f, nil)

	rec, cookie := completeOIDC(t, s, "")
	if rec.Code != http.StatusSeeOther || cookie == nil {
		t.Fatalf("sign-in: status = %d, cookie = %v", rec.Code, cookie)
	}
	if _, ok := f.users["alice-2"]; !ok {
		t.Fatalf("the OIDC account was not suffixed; users: %v", f.users)
	}
	local := f.users["alice"]
	if local.Kind != "local" || local.OIDCIssuer != "" || local.OIDCSubject != "" ||
		!slices.Equal(local.Roles, []string{"administrator"}) {
		t.Errorf("the local account was changed: %+v", local)
	}

	// A second identity with the same preferred username gets the next
	// suffix.
	p.SetClaims(oidctest.Claims{Subject: "sub-2", PreferredUsername: "alice"})
	rec, cookie = completeOIDC(t, s, "")
	if rec.Code != http.StatusSeeOther || cookie == nil {
		t.Fatalf("second sign-in: status = %d, cookie = %v", rec.Code, cookie)
	}
	if _, ok := f.users["alice-3"]; !ok {
		t.Fatalf("the second OIDC account was not suffixed; users: %v", f.users)
	}
}

func TestOIDCSignInUsernameDerivation(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, nil)

	for _, tc := range []struct {
		name   string
		claims oidctest.Claims
		want   string
	}{
		{"preferred username", oidctest.Claims{Subject: "s1", PreferredUsername: "Alice Smith"}, "alice-smith"},
		{"email local part", oidctest.Claims{Subject: "s2", Email: "bob@example.com"}, "bob"},
		{"subject", oidctest.Claims{Subject: "s3"}, "s3"},
		{"hash fallback", oidctest.Claims{Subject: "!!!"}, "oidc-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.SetClaims(tc.claims)
			rec, cookie := completeOIDC(t, s, "")
			if rec.Code != http.StatusSeeOther || cookie == nil {
				t.Fatalf("sign-in: status = %d, cookie = %v", rec.Code, cookie)
			}
			var got string
			for name, u := range f.users {
				if u.OIDCSubject == tc.claims.Subject {
					got = name
				}
			}
			if tc.want == "oidc-" {
				if !strings.HasPrefix(got, "oidc-") || len(got) != len("oidc-")+12 {
					t.Errorf("username = %q, want oidc- plus 12 hex digits", got)
				}
				return
			}
			if got != tc.want {
				t.Errorf("username = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestOIDCSignInGroups(t *testing.T) {
	t.Parallel()

	t.Run("single string", func(t *testing.T) {
		p := oidctest.New(t)
		p.SetClaims(oidctest.Claims{Subject: "sub-1", Groups: "NetOps"})
		client := newOIDCClient(t, p, nil)
		f := newFakeAuth()
		s := oidcTestServer(t, client, f, nil)
		rec, cookie := completeOIDC(t, s, "")
		if rec.Code != http.StatusSeeOther || cookie == nil {
			t.Fatalf("sign-in: status = %d, cookie = %v", rec.Code, cookie)
		}
		if !slices.Equal(f.users["sub-1"].Groups, []string{"netops"}) {
			t.Errorf("groups = %v, want [netops]", f.users["sub-1"].Groups)
		}
	})

	t.Run("custom claim", func(t *testing.T) {
		p := oidctest.New(t)
		p.SetClaims(oidctest.Claims{Subject: "sub-1", Groups: []string{"netops"}, GroupsClaim: "roles"})
		client := newOIDCClient(t, p, func(c *auth.OIDCConfig) { c.GroupsClaim = "roles" })
		f := newFakeAuth()
		s := oidcTestServer(t, client, f, nil)
		rec, cookie := completeOIDC(t, s, "")
		if rec.Code != http.StatusSeeOther || cookie == nil {
			t.Fatalf("sign-in: status = %d, cookie = %v", rec.Code, cookie)
		}
		if !slices.Equal(f.users["sub-1"].Groups, []string{"netops"}) {
			t.Errorf("groups = %v, want [netops]", f.users["sub-1"].Groups)
		}
	})

	t.Run("replaced on next sign-in", func(t *testing.T) {
		p := oidctest.New(t)
		p.SetClaims(oidctest.Claims{Subject: "sub-1", Groups: []string{"a", "b"}})
		client := newOIDCClient(t, p, nil)
		f := newFakeAuth()
		s := oidcTestServer(t, client, f, nil)
		if rec, cookie := completeOIDC(t, s, ""); rec.Code != http.StatusSeeOther || cookie == nil {
			t.Fatalf("first sign-in: status = %d, cookie = %v", rec.Code, cookie)
		}
		if !slices.Equal(f.users["sub-1"].Groups, []string{"a", "b"}) {
			t.Errorf("groups = %v, want [a b]", f.users["sub-1"].Groups)
		}
		p.SetClaims(oidctest.Claims{Subject: "sub-1", Groups: []string{"b", "c"}})
		if rec, cookie := completeOIDC(t, s, ""); rec.Code != http.StatusSeeOther || cookie == nil {
			t.Fatalf("second sign-in: status = %d, cookie = %v", rec.Code, cookie)
		}
		if !slices.Equal(f.users["sub-1"].Groups, []string{"b", "c"}) {
			t.Errorf("groups = %v, want [b c]", f.users["sub-1"].Groups)
		}
		if _, ok := f.groups["oidc/a"]; !ok {
			t.Error("the empty group row was removed")
		}
	})

	t.Run("mapping grants a role", func(t *testing.T) {
		p := oidctest.New(t)
		p.SetClaims(oidctest.Claims{Subject: "sub-1", Groups: []string{"netops"}})
		client := newOIDCClient(t, p, nil)
		f := newFakeAuth()
		s := oidcTestServer(t, client, f, nil)
		rec, cookie := completeOIDC(t, s, "")
		if rec.Code != http.StatusSeeOther || cookie == nil {
			t.Fatalf("sign-in: status = %d, cookie = %v", rec.Code, cookie)
		}
		f.groups["oidc/netops"] = store.Group{Name: "netops", Source: "oidc", Roles: []string{"viewer"}}
		sess, err := f.UseSession(t.Context(), auth.TokenHash(cookie.Value), time.Now(), time.Hour)
		if err != nil {
			t.Fatalf("UseSession: %v", err)
		}
		if !slices.Contains(sess.Actions, "view") {
			t.Errorf("actions = %v, want view from the group mapping", sess.Actions)
		}
	})
}

func TestOIDCSignInFailures(t *testing.T) {
	t.Parallel()

	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name          string
		setup         func(t *testing.T, p *oidctest.Provider, f *fakeAuth)
		run           func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder
		wantReason    string
		wantActorName string
		wantActorID   string
		wantNoState   bool
	}{
		{
			name: "missing state cookie",
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, _ := callbackFor(t, s, "")
				return oidcCallback(t, s, callback)
			},
			wantReason: "missing state cookie",
		},
		{
			name: "tampered state cookie",
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				//nolint:gosec // G124: a request cookie in a test, not a Set-Cookie
				tampered := &http.Cookie{Name: stateCookie.Name, Value: stateCookie.Value + "x"}
				return oidcCallback(t, s, callback, tampered)
			},
			wantReason: "invalid state",
		},
		{
			name: "state mismatch",
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				u, err := url.Parse(callback)
				if err != nil {
					t.Fatal(err)
				}
				q := u.Query()
				q.Set("state", "other")
				u.RawQuery = q.Encode()
				return oidcCallback(t, s, u.String(), stateCookie)
			},
			wantReason: "state mismatch",
		},
		{
			name: "provider error",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetAuthorizeError("access_denied")
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "provider error: access_denied",
		},
		{
			name: "missing code",
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				u, err := url.Parse(callback)
				if err != nil {
					t.Fatal(err)
				}
				q := u.Query()
				q.Del("code")
				u.RawQuery = q.Encode()
				return oidcCallback(t, s, u.String(), stateCookie)
			},
			wantReason: "missing code",
		},
		{
			name: "token exchange error",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetTokenError("invalid_grant")
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "token exchange or verification failed",
		},
		{
			name: "nonce mismatch",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetClaims(oidctest.Claims{Nonce: "wrong"})
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "token exchange or verification failed",
		},
		{
			name: "issuer mismatch",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetClaims(oidctest.Claims{Issuer: "https://other.example.com"})
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "token exchange or verification failed",
		},
		{
			name: "audience mismatch",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetClaims(oidctest.Claims{Audience: "other-client"})
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "token exchange or verification failed",
		},
		{
			name: "expired token",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetClaims(oidctest.Claims{Expiry: time.Now().Add(-time.Hour)})
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "token exchange or verification failed",
		},
		{
			name: "bad signature",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetClaims(oidctest.Claims{SigningKey: otherKey})
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "token exchange or verification failed",
		},
		{
			name: "malformed groups claim",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetClaims(oidctest.Claims{Groups: 42})
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason: "token exchange or verification failed",
		},
		{
			name: "disabled user",
			setup: func(_ *testing.T, p *oidctest.Provider, f *fakeAuth) {
				f.users["alice"] = store.User{
					ID: 7, Username: "alice", Kind: "oidc",
					OIDCIssuer: p.URL(), OIDCSubject: "user-1", Disabled: true,
				}
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				callback, stateCookie := callbackFor(t, s, "")
				return oidcCallback(t, s, callback, stateCookie)
			},
			wantReason:    "account disabled",
			wantActorName: "alice",
			wantActorID:   "7",
		},
		{
			name: "discovery failure",
			setup: func(_ *testing.T, p *oidctest.Provider, _ *fakeAuth) {
				p.SetDiscoveryError(true)
			},
			run: func(t *testing.T, s *Server, p *oidctest.Provider) *httptest.ResponseRecorder {
				return do(t, s, http.MethodGet, "http://example.com/auth/oidc/start", nil, nil)
			},
			wantReason:  "discovery failed",
			wantNoState: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := oidctest.New(t)
			f := newFakeAuth()
			if tc.setup != nil {
				tc.setup(t, p, f)
			}
			client := newOIDCClient(t, p, nil)
			s := oidcTestServer(t, client, f, nil)
			rec := tc.run(t, s, p)

			if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?error=oidc" {
				t.Fatalf("status = %d, Location = %q, want 303 to /signin?error=oidc",
					rec.Code, rec.Header().Get("Location"))
			}
			if sessionCookie(t, rec) != nil {
				t.Error("a session cookie was set for a refused sign-in")
			}
			if tc.wantNoState {
				for _, c := range rec.Result().Cookies() {
					if c.Name == auth.StateCookieName {
						t.Error("a state cookie was set for a refused start")
					}
				}
			}
			if len(f.events) != 1 {
				t.Fatalf("events = %d, want 1: %+v", len(f.events), f.events)
			}
			e := f.events[0]
			if e.Action != audit.AuthSignInFailed || e.Result != audit.Failed {
				t.Errorf("event = %s/%s, want %s/%s", e.Action, e.Result, audit.AuthSignInFailed, audit.Failed)
			}
			if e.AuthMethod != authMethodOIDC || e.Through != audit.Web {
				t.Errorf("event by = %+v, want oidc through web", e.By)
			}
			if e.ClientAddress != "192.0.2.1" {
				t.Errorf("client address = %q, want 192.0.2.1", e.ClientAddress)
			}
			if e.Error != tc.wantReason {
				t.Errorf("error = %q, want %q", e.Error, tc.wantReason)
			}
			if string(e.Details) != "{}" {
				t.Errorf("details = %s, want {}", e.Details)
			}
			wantName := tc.wantActorName
			if wantName == "" {
				wantName = "(oidc)"
			}
			if e.Actor.Kind != audit.WebUser || e.Actor.Name != wantName || e.Actor.ID != tc.wantActorID {
				t.Errorf("actor = %+v, want web_user %q with ID %q", e.Actor, wantName, tc.wantActorID)
			}
			if tc.name != "disabled user" && len(f.users) != 0 {
				t.Errorf("a refused sign-in provisioned users: %v", f.users)
			}
		})
	}
}

func TestOIDCStateExpires(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	clock := time.Now()
	client := newOIDCClient(t, p, func(c *auth.OIDCConfig) {
		c.Now = func() time.Time { return clock }
	})
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, func(c *Config) {
		c.Now = func() time.Time { return clock }
	})
	authURL, stateCookie, _ := startOIDCAt(t, s, "http://example.com/auth/oidc/start")
	callback := authorizeAtProvider(t, authURL)
	clock = clock.Add(auth.StateTTL + time.Second)
	rec := oidcCallback(t, s, callback, stateCookie)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?error=oidc" {
		t.Fatalf("status = %d, Location = %q, want 303 to /signin?error=oidc",
			rec.Code, rec.Header().Get("Location"))
	}
	if len(f.events) != 1 || f.events[0].Error != "expired state" {
		t.Errorf("events = %+v, want one expired state event", f.events)
	}
}

func TestOIDCDiscoveryFailureNotCached(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	p.SetDiscoveryError(true)
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, nil)

	rec := do(t, s, http.MethodGet, "http://example.com/auth/oidc/start", nil, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?error=oidc" {
		t.Fatalf("failed start: status = %d, Location = %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(f.events) != 1 || f.events[0].Error != "discovery failed" {
		t.Fatalf("events = %+v, want one discovery failed event", f.events)
	}

	p.SetDiscoveryError(false)
	rec, cookie := completeOIDC(t, s, "")
	if rec.Code != http.StatusSeeOther || cookie == nil {
		t.Fatalf("retry: status = %d, cookie = %v", rec.Code, cookie)
	}
	if p.DiscoveryRequests() != 2 {
		t.Errorf("discovery requests = %d, want 2 (the failure was not cached)", p.DiscoveryRequests())
	}
}

func TestOIDCSignInCodeReplayRefused(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	p.SetClaims(oidctest.Claims{Subject: "sub-1"})
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, nil)

	callback, stateCookie := callbackFor(t, s, "")
	rec := oidcCallback(t, s, callback, stateCookie)
	if rec.Code != http.StatusSeeOther || sessionCookie(t, rec) == nil {
		t.Fatalf("first callback: status = %d, cookie = %v", rec.Code, sessionCookie(t, rec))
	}
	rec = oidcCallback(t, s, callback, stateCookie)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?error=oidc" {
		t.Fatalf("replay: status = %d, Location = %q", rec.Code, rec.Header().Get("Location"))
	}
	if sessionCookie(t, rec) != nil {
		t.Error("a replayed callback set a session cookie")
	}
	if len(f.events) != 1 || f.events[0].Error != "token exchange or verification failed" {
		t.Errorf("events = %+v, want one token exchange failure", f.events)
	}
	if p.TokenRequests() != 2 {
		t.Errorf("token requests = %d, want 2", p.TokenRequests())
	}
}

func TestOIDCSignInRateLimits(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, func(c *Config) {
		c.Limits = map[string]Limit{
			"theme":         {Rate: 1000, Burst: 1000},
			"oidc_start":    {Rate: 0.001, Burst: 1},
			"oidc_callback": {Rate: 0.001, Burst: 1},
		}
	})

	authURL, stateCookie, _ := startOIDCAt(t, s, "http://example.com/auth/oidc/start")
	rec := do(t, s, http.MethodGet, "http://example.com/auth/oidc/start", nil, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("second start: status = %d, Retry-After = %q; want 429 with Retry-After",
			rec.Code, rec.Header().Get("Retry-After"))
	}
	if len(f.events) != 0 {
		t.Errorf("a rate-limited start was audited: %+v", f.events)
	}

	callback := authorizeAtProvider(t, authURL)
	rec = oidcCallback(t, s, callback, stateCookie)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("first callback: status = %d, want 303", rec.Code)
	}
	rec = oidcCallback(t, s, callback, stateCookie)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Errorf("second callback: status = %d, Retry-After = %q; want 429 with Retry-After",
			rec.Code, rec.Header().Get("Retry-After"))
	}
	if len(f.events) != 0 {
		t.Errorf("a rate-limited callback was audited: %+v", f.events)
	}
}

func TestOIDCSignInDoesNotTrustProxyHeaders(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, nil)

	rec := do(t, s, http.MethodGet, "http://example.com/auth/oidc/start", nil, map[string]string{
		"X-Forwarded-Proto": "https",
		"X-Forwarded-For":   "203.0.113.9",
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("start: status = %d, want 303", rec.Code)
	}
	var stateCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.StateCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("no state cookie set")
	}
	if stateCookie.Secure {
		t.Error("the state cookie is Secure from an untrusted X-Forwarded-Proto")
	}

	rec = do(t, s, http.MethodGet, "http://example.com/auth/oidc/callback", nil, map[string]string{
		"X-Forwarded-For": "203.0.113.9",
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("callback: status = %d, want 303", rec.Code)
	}
	if len(f.events) != 1 || f.events[0].ClientAddress != "192.0.2.1" {
		t.Errorf("events = %+v, want the remote address 192.0.2.1", f.events)
	}

	// From a trusted proxy, the forwarded headers are used.
	f2 := newFakeAuth()
	s2 := oidcTestServer(t, client, f2, func(c *Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	})
	rec = do(t, s2, http.MethodGet, "http://example.com/auth/oidc/start", nil, map[string]string{
		"X-Forwarded-Proto": "https",
		"X-Forwarded-For":   "203.0.113.9",
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("trusted start: status = %d, want 303", rec.Code)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.StateCookieName && !c.Secure {
			t.Error("the state cookie is not Secure from a trusted X-Forwarded-Proto")
		}
	}
	rec = do(t, s2, http.MethodGet, "http://example.com/auth/oidc/callback", nil, map[string]string{
		"X-Forwarded-For": "203.0.113.9",
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("trusted callback: status = %d, want 303", rec.Code)
	}
	if len(f2.events) != 1 || f2.events[0].ClientAddress != "203.0.113.9" {
		t.Errorf("events = %+v, want the forwarded address 203.0.113.9", f2.events)
	}
}

func TestOIDCSignInPageOffersBoth(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth(store.User{ID: 1, Username: "admin", Kind: "local", PasswordHash: "x"})
	s := oidcTestServer(t, client, f, nil)

	rec := do(t, s, http.MethodGet, "http://example.com/signin?next=%2Fsources", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("sign-in page: status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`name="username"`, `name="password"`,
		"Sign in with OpenID Connect", `href="/auth/oidc/start?next=%2Fsources"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("sign-in page missing %q", want)
		}
	}

	s2 := oidcTestServer(t, client, f, func(c *Config) { c.LocalEnabled = false })
	rec = do(t, s2, http.MethodGet, "http://example.com/signin", nil, nil)
	body = rec.Body.String()
	if !strings.Contains(body, "Local sign-in is disabled.") {
		t.Error("the page does not say local sign-in is disabled")
	}
	if strings.Contains(body, `name="password"`) {
		t.Error("the local form is shown while local sign-in is disabled")
	}
	if !strings.Contains(body, "Sign in with OpenID Connect") {
		t.Error("the SSO link is missing while local sign-in is disabled")
	}

	// Without OpenID Connect configured, there is no SSO link and the
	// routes are not registered.
	s3, _ := testAuthServer(t)
	rec = do(t, s3, http.MethodGet, "http://example.com/signin", nil, nil)
	if strings.Contains(rec.Body.String(), "Sign in with OpenID Connect") {
		t.Error("the SSO link is shown without OpenID Connect configured")
	}
	rec = do(t, s3, http.MethodGet, "http://example.com/auth/oidc/start", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /auth/oidc/start without OpenID Connect: status = %d, want 404", rec.Code)
	}

	// A failed sign-in shows the generic message.
	rec = do(t, s, http.MethodGet, "http://example.com/signin?error=oidc", nil, nil)
	if !strings.Contains(rec.Body.String(), oidcSignInFailed) {
		t.Error("the sign-in page does not show the generic OpenID Connect failure")
	}
}

func TestOIDCSignInAlreadySignedIn(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth(store.User{ID: 1, Username: "admin", Kind: "local"})
	f.sessions[auth.TokenHash("tok")] = store.Session{
		ID: 1, UserID: 1, Username: "admin", AuthMethod: "local",
		AbsoluteExpires: time.Now().Add(time.Hour),
	}
	s := oidcTestServer(t, client, f, nil)

	rec := do(t, s, http.MethodGet, "http://example.com/auth/oidc/start?next=%2Fsources", nil,
		map[string]string{"Cookie": defaultSessionCookieName + "=tok"})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/sources" {
		t.Fatalf("signed-in start: status = %d, Location = %q, want 303 to /sources",
			rec.Code, rec.Header().Get("Location"))
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.StateCookieName {
			t.Error("a state cookie was set for a signed-in person")
		}
	}
	if p.DiscoveryRequests() != 0 {
		t.Errorf("discovery requests = %d, want 0 for a signed-in person", p.DiscoveryRequests())
	}

	rec = do(t, s, http.MethodGet, "http://example.com/auth/oidc/start?next=https%3A%2F%2Fevil.example", nil,
		map[string]string{"Cookie": defaultSessionCookieName + "=tok"})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Errorf("signed-in start with an unsafe next: status = %d, Location = %q, want 303 to /",
			rec.Code, rec.Header().Get("Location"))
	}
}

func TestOIDCSignInNextValidation(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	p.SetClaims(oidctest.Claims{Subject: "sub-1"})
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, nil)

	for _, tc := range []struct{ next, want string }{
		{"/sources", "/sources"},
		{"/signin", "/"},
		{"/signout", "/"},
		{"https://evil.example", "/"},
		{"//evil.example", "/"},
		{"/../etc/passwd", "/"},
	} {
		rec, cookie := completeOIDC(t, s, tc.next)
		if rec.Code != http.StatusSeeOther || cookie == nil {
			t.Fatalf("next %q: status = %d, cookie = %v", tc.next, rec.Code, cookie)
		}
		if loc := rec.Header().Get("Location"); loc != tc.want {
			t.Errorf("next %q: Location = %q, want %q", tc.next, loc, tc.want)
		}
	}
}

func TestOIDCSignInBasePath(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	p.SetClaims(oidctest.Claims{Subject: "sub-1"})
	client := newOIDCClient(t, p, func(c *auth.OIDCConfig) {
		c.RedirectURL = "https://trueup.example.com/trueup/auth/oidc/callback"
	})
	f := newFakeAuth()
	s := oidcTestServer(t, client, f, func(c *Config) {
		c.BaseURL = "https://trueup.example.com/trueup"
	})

	authURL, stateCookie, _ := startOIDCAt(t, s,
		"https://trueup.example.com/trueup/auth/oidc/start?next=%2Ftrueup%2Fsources")
	if stateCookie.Path != "/trueup/auth/oidc" || !stateCookie.Secure {
		t.Errorf("state cookie = %+v, want Path /trueup/auth/oidc and Secure", stateCookie)
	}
	callback := authorizeAtProvider(t, authURL)
	rec := oidcCallback(t, s, callback, stateCookie)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/trueup/sources" {
		t.Fatalf("callback: status = %d, Location = %q, want 303 to /trueup/sources",
			rec.Code, rec.Header().Get("Location"))
	}
	cookie := sessionCookie(t, rec)
	if cookie == nil {
		t.Fatal("no session cookie set")
	}
	if cookie.Path != "/trueup" || !cookie.Secure {
		t.Errorf("session cookie = %+v, want Path /trueup and Secure", cookie)
	}
}

func TestOIDCSignInRotatesOldSession(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	p.SetClaims(oidctest.Claims{Subject: "sub-1"})
	client := newOIDCClient(t, p, nil)
	f := newFakeAuth()
	stale := "old-session"
	f.sessions[auth.TokenHash(stale)] = store.Session{
		ID: 99, UserID: 1, Username: "admin", AuthMethod: "local",
		AbsoluteExpires: time.Now().Add(-time.Hour),
	}
	s := oidcTestServer(t, client, f, nil)

	callback, stateCookie := callbackFor(t, s, "")
	//nolint:gosec // G124: a request cookie in a test, not a Set-Cookie
	rec := oidcCallback(t, s, callback, stateCookie,
		&http.Cookie{Name: defaultSessionCookieName, Value: stale})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("callback: status = %d, want 303", rec.Code)
	}
	if _, ok := f.sessions[auth.TokenHash(stale)]; ok {
		t.Error("the old session still lives after signing in again")
	}
	cookie := sessionCookie(t, rec)
	if cookie == nil {
		t.Fatal("no new session cookie set")
	}
	if _, ok := f.sessions[auth.TokenHash(cookie.Value)]; !ok {
		t.Error("the new session is not in the store")
	}
}
