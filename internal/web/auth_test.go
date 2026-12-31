package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// fakeAuth is an in-memory Auth for the web tests: a few users, sessions in
// a map keyed by token hash, the events recorded, and the roles and groups
// the admin pages manage.
type fakeAuth struct {
	users    map[string]store.User
	sessions map[string]store.Session
	events   []audit.Event
	// signIns counts SignIn calls; the session IDs come from it.
	signIns int
	// signOuts records the token hashes signed out.
	signOuts []string
	// lastOIDCSignIn is the last OpenID Connect sign-in the fake recorded.
	lastOIDCSignIn *store.OIDCSignIn
	// roles and groups back the admin methods; roles starts as the
	// built-ins, so the store's effective-actions resolution has the same
	// seed here as the migrations give the real store.
	roles  map[string]store.Role
	groups map[string]store.Group
}

func newFakeAuth(users ...store.User) *fakeAuth {
	f := &fakeAuth{
		users:    map[string]store.User{},
		sessions: map[string]store.Session{},
		roles:    map[string]store.Role{},
		groups:   map[string]store.Group{},
	}
	for _, u := range users {
		f.users[u.Username] = u
	}
	for name, actions := range policy.BuiltinActionSets() {
		f.roles[name] = store.Role{Name: name, IsSystem: true, Actions: store.ActionNames(actions)}
	}
	return f
}

func (f *fakeAuth) CountUsers(context.Context) (int, error) { return len(f.users), nil }

func (f *fakeAuth) UserByName(_ context.Context, username string) (store.User, error) {
	u, ok := f.users[username]
	if !ok {
		return store.User{}, store.ErrNotFound
	}
	return u, nil
}

func (f *fakeAuth) SignIn(_ context.Context, in store.SignIn) (store.Session, error) {
	u, ok := f.users[in.Username]
	if !ok || u.Disabled {
		return store.Session{}, store.ErrNotFound
	}
	f.signIns++
	if in.RotateTokenHash != "" {
		delete(f.sessions, in.RotateTokenHash)
	}
	sess := store.Session{
		ID: int64(f.signIns), UserID: u.ID, Username: u.Username, Theme: u.Theme,
		Roles: u.Roles, Actions: f.actionsForUser(u), AuthMethod: in.AuthMethod,
		IdleExpires:     in.At.Add(in.IdleTimeout),
		AbsoluteExpires: in.At.Add(in.AbsoluteTimeout),
	}
	f.sessions[in.TokenHash] = sess
	return sess, nil
}

func (f *fakeAuth) UseSession(_ context.Context, tokenHash string, now time.Time, _ time.Duration) (store.Session, error) {
	sess, ok := f.sessions[tokenHash]
	if !ok || now.After(sess.AbsoluteExpires) {
		return store.Session{}, store.ErrNotFound
	}
	// Like the real engines, the session reads the user live: a disabled
	// user's session is dead, and the theme and effective actions are the
	// user's current ones, so a grant or revoke reaches sessions at once.
	u, ok := f.users[sess.Username]
	if !ok || u.Disabled {
		return store.Session{}, store.ErrNotFound
	}
	sess.Theme = u.Theme
	sess.Roles = u.Roles
	sess.Actions = f.actionsForUser(u)
	return sess, nil
}

func (f *fakeAuth) SignOut(_ context.Context, tokenHash, _ string) error {
	f.signOuts = append(f.signOuts, tokenHash)
	delete(f.sessions, tokenHash)
	return nil
}

func (f *fakeAuth) SetUserTheme(_ context.Context, userID int64, theme string) error {
	for name, u := range f.users {
		if u.ID == userID {
			u.Theme = theme
			f.users[name] = u
		}
	}
	return nil
}

func (f *fakeAuth) RecordEvents(_ context.Context, events []audit.Event) error {
	f.events = append(f.events, events...)
	return nil
}

const testPassword = "password"

// testAuthServer builds a server with local accounts on: an administrator
// and a viewer, both with password testPassword, and a disabled user.
func testAuthServer(t *testing.T) (*Server, *fakeAuth) {
	t.Helper()
	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	f := newFakeAuth(
		store.User{ID: 1, Username: "admin", Kind: "local", PasswordHash: hash, Roles: []string{"administrator"}},
		store.User{ID: 2, Username: "viewer", Kind: "local", PasswordHash: hash, Roles: []string{"viewer"}},
		store.User{ID: 3, Username: "gone", Kind: "local", PasswordHash: hash, Disabled: true},
	)
	session := config.AuthSession{IdleTimeout: 30 * time.Minute, AbsoluteTimeout: 12 * time.Hour}
	s, _ := testServer(t, func(c *Config) {
		c.Auth = f
		c.LocalEnabled = true
		c.Session = session
		c.PasswordMinLength = 8
		// A custom Limits map replaces defaultLimits entirely, so the
		// sign-in limits are repeated here at their default values.
		c.Limits = map[string]Limit{
			"theme":       {Rate: 1000, Burst: 1000},
			"signin_ip":   {Rate: 10.0 / 60.0, Burst: 10},
			"signin_user": {Rate: 5.0 / (15.0 * 60.0), Burst: 5},
		}
	})
	return s, f
}

// signin posts the sign-in form and returns the recorder.
func signin(t *testing.T, s *Server, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	form := url.Values{"username": {username}, "password": {password}}
	return do(t, s, http.MethodPost, "http://example.com/signin",
		strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
}

// sessionCookie picks the live session cookie out of a response, ignoring
// any the server cleared along the way (a dead cookie the sessions
// middleware found gets cleared before a new one is set).
func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	var found *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == defaultSessionCookieName && c.Value != "" && c.MaxAge >= 0 {
			found = c
		}
	}
	return found
}

// signedInCookie signs in as admin and returns the session cookie.
func signedInCookie(t *testing.T, s *Server) *http.Cookie {
	t.Helper()
	rec := signin(t, s, "admin", testPassword)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("sign-in status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	c := sessionCookie(t, rec)
	if c == nil {
		t.Fatal("no session cookie in sign-in response")
	}
	return c
}

func cookieHeader(c *http.Cookie) string {
	return c.Name + "=" + c.Value
}

func TestSigninPageServesTheForm(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	rec := do(t, s, http.MethodGet, "http://example.com/signin", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`name="username"`, `type="password"`, `name="next"`} {
		if !strings.Contains(body, want) {
			t.Errorf("sign-in page missing %s", want)
		}
	}
}

func TestSigninGoodCredentialsSetCookieAndRedirect(t *testing.T) {
	t.Parallel()

	s, f := testAuthServer(t)
	rec := signin(t, s, "admin", testPassword)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want /", loc)
	}
	cookie := sessionCookie(t, rec)
	if cookie == nil {
		t.Fatal("no session cookie set")
	}
	if !cookie.HttpOnly {
		t.Error("session cookie is not HttpOnly")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v, want Lax", cookie.SameSite)
	}
	if want := int(12 * time.Hour / time.Second); cookie.MaxAge != want {
		t.Errorf("MaxAge = %d, want %d", cookie.MaxAge, want)
	}
	if cookie.Secure {
		t.Error("session cookie over plain HTTP is Secure")
	}
	if cookie.Path != "/" {
		t.Errorf("Path = %q, want /", cookie.Path)
	}
	if len(f.sessions) != 1 {
		t.Errorf("store holds %d sessions, want 1", len(f.sessions))
	}
}

func TestSigninFailuresShareOneMessage(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	for _, tc := range []struct{ name, username, password string }{
		{"unknown user", "nobody", testPassword},
		{"wrong password", "admin", "wrong"},
		{"disabled user", "gone", testPassword},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := signin(t, s, tc.username, tc.password)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), invalidCredentials) {
				t.Errorf("page does not carry the generic message")
			}
			if sessionCookie(t, rec) != nil {
				t.Errorf("a session cookie was set for a refused sign-in")
			}
		})
	}
}

func TestSigninRotatesTheOldSession(t *testing.T) {
	t.Parallel()

	s, f := testAuthServer(t)
	// A sign-in that carries a dead session cookie — expired, revoked,
	// or simply unknown — rotates it away as the new session is made,
	// so an old token can't linger in the store.
	staleCookie := "an-old-session-cookie-value"
	f.sessions[auth.TokenHash(staleCookie)] = store.Session{
		ID: 99, UserID: 1, Username: "admin", AuthMethod: "local",
		// Already past its absolute expiry, so it names no identity.
		AbsoluteExpires: time.Now().Add(-time.Hour),
	}
	form := url.Values{"username": {"admin"}, "password": {testPassword}}
	rec := do(t, s, http.MethodPost, "http://example.com/signin",
		strings.NewReader(form.Encode()), map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Cookie":       defaultSessionCookieName + "=" + staleCookie,
		})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("sign-in status = %d, want 303", rec.Code)
	}
	fresh := sessionCookie(t, rec)
	if fresh == nil {
		t.Fatal("no session cookie in the sign-in response")
	}
	if _, ok := f.sessions[auth.TokenHash(staleCookie)]; ok {
		t.Error("the old session still lives after signing in again")
	}
	if _, ok := f.sessions[auth.TokenHash(fresh.Value)]; !ok {
		t.Error("the new session is not in the store")
	}
}

func TestSignedInHomePageShowsTheUser(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	cookie := signedInCookie(t, s)
	rec := do(t, s, http.MethodGet, "http://example.com/", nil,
		map[string]string{"Cookie": cookieHeader(cookie)})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "admin") {
		t.Error("home page does not name the signed-in user")
	}
}

func TestAnonymousHomeRedirectsToSignin(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	rec := do(t, s, http.MethodGet, "http://example.com/", nil, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/signin") {
		t.Errorf("Location = %q, want the sign-in page", loc)
	}
}

func TestSetupPageWhenNoUsersExist(t *testing.T) {
	t.Parallel()

	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	f := newFakeAuth()
	s, _ := testServer(t, func(c *Config) {
		c.Auth = f
		c.LocalEnabled = true
		c.Session = config.AuthSession{IdleTimeout: time.Minute, AbsoluteTimeout: time.Hour}
	})
	_ = hash
	rec := do(t, s, http.MethodGet, "http://example.com/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "user create --admin") {
		t.Error("the setup page does not name the command")
	}
	// The sign-in page sends people back to setup while no account exists.
	rec = do(t, s, http.MethodGet, "http://example.com/signin", nil, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("sign-in status = %d, want 303 to setup", rec.Code)
	}
}

func TestInvalidSessionCookieIsCleared(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	rec := do(t, s, http.MethodGet, "http://example.com/", nil,
		map[string]string{"Cookie": defaultSessionCookieName + "=not-a-real-session"})
	// The request is anonymous now and goes to the sign-in page...
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	// ...and the dead cookie comes back cleared.
	for _, c := range rec.Result().Cookies() {
		if c.Name == defaultSessionCookieName && c.MaxAge < 0 {
			return
		}
	}
	t.Error("the dead session cookie was not cleared")
}

func TestSignoutRevokesAndClears(t *testing.T) {
	t.Parallel()

	s, f := testAuthServer(t)
	cookie := signedInCookie(t, s)
	rec := do(t, s, http.MethodPost, "http://example.com/signout", nil,
		map[string]string{"Cookie": cookieHeader(cookie)})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if len(f.signOuts) != 1 || f.signOuts[0] != auth.TokenHash(cookie.Value) {
		t.Errorf("sign-outs = %v, want the one session revoked", f.signOuts)
	}
	cleared := false
	for _, c := range rec.Result().Cookies() {
		if c.Name == defaultSessionCookieName && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Error("the session cookie was not cleared")
	}
	// The revoked session no longer signs anyone in.
	rec = do(t, s, http.MethodGet, "http://example.com/", nil,
		map[string]string{"Cookie": cookieHeader(cookie)})
	if rec.Code != http.StatusSeeOther {
		t.Errorf("after sign-out, home status = %d, want 303 to sign-in", rec.Code)
	}
}

func TestSigninRateLimits(t *testing.T) {
	t.Parallel()

	// The signin_user limit is five attempts per fifteen minutes per
	// (address, username): the sixth attempt at one account is refused
	// before the password is looked at.
	t.Run("per account", func(t *testing.T) {
		s, _ := testAuthServer(t)
		for n := 1; n <= 5; n++ {
			if rec := signin(t, s, "admin", "wrong"); rec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d: status = %d, want 401", n, rec.Code)
			}
		}
		rec := signin(t, s, "admin", "wrong")
		if rec.Code != http.StatusTooManyRequests {
			t.Errorf("sixth attempt: status = %d, want 429", rec.Code)
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Error("429 without Retry-After")
		}
	})

	// The signin_ip limit is ten attempts a minute per address, over
	// any mix of usernames.
	t.Run("per address", func(t *testing.T) {
		s, _ := testAuthServer(t)
		for n := range 10 {
			rec := signin(t, s, fmt.Sprintf("user%d", n), "wrong")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("attempt %d: status = %d, want 401", n+1, rec.Code)
			}
		}
		if rec := signin(t, s, "user10", "wrong"); rec.Code != http.StatusTooManyRequests {
			t.Errorf("eleventh attempt: status = %d, want 429", rec.Code)
		}
	})

	// The buckets are keyed by the address and the username together:
	// the same account tried from two addresses doesn't fill one
	// bucket.
	t.Run("per address and account", func(t *testing.T) {
		s, _ := testAuthServer(t)
		for _, ip := range []string{"192.0.2.1:1", "198.51.100.7:1"} {
			for range 3 {
				form := url.Values{"username": {"admin"}, "password": {"wrong"}}
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/signin",
					strings.NewReader(form.Encode()))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				req.RemoteAddr = ip
				rec := httptest.NewRecorder()
				s.Handler().ServeHTTP(rec, req)
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("from %s: status = %d, want 401", ip, rec.Code)
				}
			}
		}
	})
}

func TestSigninLocalDisabledSaysSo(t *testing.T) {
	t.Parallel()

	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	f := newFakeAuth(store.User{ID: 1, Username: "admin", Kind: "local", PasswordHash: hash})
	s, _ := testServer(t, func(c *Config) {
		c.Auth = f
		c.LocalEnabled = false
		c.Session = config.AuthSession{IdleTimeout: time.Minute, AbsoluteTimeout: time.Hour}
	})
	rec := do(t, s, http.MethodGet, "http://example.com/signin", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Local sign-in is disabled") {
		t.Error("the page does not say local sign-in is disabled")
	}
	rec = signin(t, s, "admin", testPassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST status = %d, want 200 with the disabled notice", rec.Code)
	}
	if len(f.sessions) != 0 {
		t.Error("a session was created while local sign-in was disabled")
	}
}

func TestFailedSigninIsAudited(t *testing.T) {
	t.Parallel()

	s, f := testAuthServer(t)
	signin(t, s, "admin", "wrong")
	if len(f.events) != 1 {
		t.Fatalf("events = %d, want 1", len(f.events))
	}
	e := f.events[0]
	if e.Action != audit.AuthSignInFailed || e.Result != audit.Failed {
		t.Errorf("event = %s/%s, want %s/%s", e.Action, e.Result, audit.AuthSignInFailed, audit.Failed)
	}
	if e.Actor.Kind != audit.WebUser || e.Actor.Name != "admin" || e.Actor.ID != "1" {
		t.Errorf("actor = %+v, want web_user admin with ID 1", e.Actor)
	}
	if e.AuthMethod != authMethodLocal {
		t.Errorf("auth method = %q, want %q", e.AuthMethod, authMethodLocal)
	}

	// A failed sign-in naming no known user is recorded too, with the
	// name probed and no ID, so name-probing shows up in the log.
	signin(t, s, "nobody", testPassword)
	if len(f.events) != 2 {
		t.Fatalf("events after a failed sign-in for nobody = %d, want 2", len(f.events))
	}
	e = f.events[1]
	if e.Action != audit.AuthSignInFailed || e.Result != audit.Failed {
		t.Errorf("event = %s/%s, want %s/%s", e.Action, e.Result, audit.AuthSignInFailed, audit.Failed)
	}
	if e.Actor.Kind != audit.WebUser || e.Actor.Name != "nobody" || e.Actor.ID != "" {
		t.Errorf("actor = %+v, want web_user nobody with no ID", e.Actor)
	}
	if e.Through != audit.Web {
		t.Errorf("through = %q, want %q", e.Through, audit.Web)
	}
}

func TestSafeNextRejectsSigninAndSignout(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	for _, tc := range []struct{ next, want string }{
		{"/signin", "/"},
		{"/signout", "/"},
		{"//evil.example", "/"},
		{"https://evil.example", "/"},
		{"/sources", "/sources"},
	} {
		form := url.Values{"username": {"admin"}, "password": {testPassword}, "next": {tc.next}}
		rec := do(t, s, http.MethodPost, "http://example.com/signin",
			strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("next %q: status = %d, want 303", tc.next, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != tc.want {
			t.Errorf("next %q: Location = %q, want %q", tc.next, loc, tc.want)
		}
	}
}

func TestUnauthenticatedGETCarriesSafeNext(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	// An anonymous GET to a signed-in-only route carries its own path
	// as next. /signout would loop if followed, but safeNext refuses it
	// on the way back, landing the person at the home page.
	rec := do(t, s, http.MethodGet, "http://example.com/signout", nil, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/signin?next=%2Fsignout" {
		t.Errorf("Location = %q, want the sign-in page with next", loc)
	}
	// Signing in from there goes to the home page, not to sign-out.
	form := url.Values{"username": {"admin"}, "password": {testPassword}, "next": {"/signout"}}
	rec = do(t, s, http.MethodPost, "http://example.com/signin",
		strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("sign-in status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want / (sign-out is never a safe next)", loc)
	}
}

func TestSignedInSigninRedirectsHome(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	cookie := signedInCookie(t, s)
	rec := do(t, s, http.MethodGet, "http://example.com/signin", nil,
		map[string]string{"Cookie": cookieHeader(cookie)})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want /", loc)
	}
}

func TestThemePreferenceSavedForSignedInUser(t *testing.T) {
	t.Parallel()

	s, f := testAuthServer(t)
	cookie := signedInCookie(t, s)
	form := url.Values{"theme": {"dark"}, "next": {"/"}}
	rec := do(t, s, http.MethodPost, "http://example.com/theme",
		strings.NewReader(form.Encode()), map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
			"Cookie":       cookieHeader(cookie),
		})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if f.users["admin"].Theme != "dark" {
		t.Errorf("stored theme = %q, want dark", f.users["admin"].Theme)
	}
	// The next page renders in the saved theme.
	rec = do(t, s, http.MethodGet, "http://example.com/", nil,
		map[string]string{"Cookie": cookieHeader(cookie)})
	if !strings.Contains(rec.Body.String(), `data-theme="dark"`) {
		t.Error("the page did not render in the saved theme")
	}
}

func TestSessionCookieSecureAndScopedToTheBasePath(t *testing.T) {
	t.Parallel()

	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	f := newFakeAuth(store.User{ID: 1, Username: "admin", Kind: "local", PasswordHash: hash, Roles: []string{"administrator"}})
	s, _ := testServer(t, func(c *Config) {
		c.Auth = f
		c.LocalEnabled = true
		c.BaseURL = "https://trueup.example.com/trueup"
		c.Session = config.AuthSession{IdleTimeout: 30 * time.Minute, AbsoluteTimeout: 12 * time.Hour}
	})
	form := url.Values{"username": {"admin"}, "password": {testPassword}}
	rec := do(t, s, http.MethodPost, "https://trueup.example.com/trueup/signin",
		strings.NewReader(form.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("sign-in status = %d, want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	cookie := sessionCookie(t, rec)
	if cookie == nil {
		t.Fatal("no session cookie set")
	}
	if !cookie.Secure {
		t.Error("session cookie over HTTPS is not Secure")
	}
	if cookie.Path != "/trueup" {
		t.Errorf("Path = %q, want the base path /trueup", cookie.Path)
	}
}

func TestGuardRequiresTheRoutesAction(t *testing.T) {
	t.Parallel()

	s, _ := testAuthServer(t)
	teapot := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	guarded := s.guard(policy.ActionAdmin, teapot)

	// An anonymous request goes to the sign-in page...
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/admin", nil)
	rec := httptest.NewRecorder()
	guarded.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("anonymous: status = %d, want 303 to sign-in", rec.Code)
	}

	// ...a Viewer who is signed in gets a 403, and an administrator
	// reaches the handler.
	for _, tc := range []struct {
		role string
		want int
	}{
		{"viewer", http.StatusForbidden},
		{"administrator", http.StatusTeapot},
	} {
		id := identity{
			session: store.Session{Username: tc.role, Roles: []string{tc.role}},
			actions: policy.ActionsForRoles([]string{tc.role}),
		}
		req := httptest.NewRequestWithContext(
			context.WithValue(t.Context(), identityKey, id),
			http.MethodGet, "http://example.com/admin", nil)
		rec := httptest.NewRecorder()
		guarded.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.role, rec.Code, tc.want)
		}
	}
}
