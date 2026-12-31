package web

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// Sign-in with local accounts and sessions
// (docs/adr/0047-sessions-and-openid-connect-library.md). The session
// middleware turns the session cookie into a request identity; the sign-in
// and sign-out handlers, and the route guard, turn that identity into access.

// authMethodLocal and authMethodOIDC name the sign-in methods in sessions
// and audit events.
const (
	authMethodLocal = "local"
	authMethodOIDC  = "oidc"
)

// defaultSessionCookieName is the session cookie's name when no setting
// names one (auth.session.cookie_name).
const defaultSessionCookieName = "trueup_session"

// Auth is what the web server needs of the store for sign-in, sessions and
// the admin pages (docs/adr/0047-sessions-and-openid-connect-library.md,
// docs/adr/0049-custom-roles-and-permissions.md). store.Store satisfies it;
// tests fake it.
type Auth interface {
	CountUsers(ctx context.Context) (int, error)
	UserByName(ctx context.Context, username string) (store.User, error)
	UserByOIDC(ctx context.Context, issuer, subject string) (store.User, error)
	SignIn(ctx context.Context, in store.SignIn) (store.Session, error)
	SignInOIDC(ctx context.Context, in store.OIDCSignIn) (store.Session, error)
	UseSession(ctx context.Context, tokenHash string, now time.Time, idleTimeout time.Duration) (store.Session, error)
	SignOut(ctx context.Context, tokenHash, clientAddress string) error
	SetUserTheme(ctx context.Context, userID int64, theme string) error
	RecordEvents(ctx context.Context, events []audit.Event) error

	// The admin pages' user management (docs/adr/0049-custom-roles-and-permissions.md).
	Users(ctx context.Context) ([]store.User, error)
	CreateUser(ctx context.Context, by audit.By, c store.UserCreate) (store.User, error)
	DisableUser(ctx context.Context, by audit.By, username string, allowLastAdmin bool) (int, error)
	DeleteUser(ctx context.Context, by audit.By, username string, allowLastAdmin bool) error

	// The admin pages' role management.
	ListRoles(ctx context.Context) ([]store.Role, error)
	CreateRole(ctx context.Context, by audit.By, c store.RoleCreate) (store.Role, error)
	UpdateRole(ctx context.Context, by audit.By, name, description string, actions []string, allowLastAdmin bool) (store.Role, error)
	DeleteRole(ctx context.Context, by audit.By, name string) error
	GrantUserRole(ctx context.Context, by audit.By, username, role string) error
	RevokeUserRole(ctx context.Context, by audit.By, username, role string, allowLastAdmin bool) error

	// The admin pages' group management.
	ListGroups(ctx context.Context) ([]store.Group, error)
	CreateGroup(ctx context.Context, by audit.By, name string) (store.Group, error)
	DeleteGroup(ctx context.Context, by audit.By, source, name string, allowLastAdmin bool) error
	GrantGroupRole(ctx context.Context, by audit.By, source, name, role string) error
	RevokeGroupRole(ctx context.Context, by audit.By, source, name, role string, allowLastAdmin bool) error
}

// The access levels a route can require, alongside a real policy.Action.
const (
	// publicRoute marks a route anyone may reach, signed in or not.
	publicRoute policy.Action = "public"
	// signedInOnly marks a route that needs a live session but no
	// particular action: the home page, and sign-out.
	signedInOnly policy.Action = "signed_in"
)

// routeSpec is one route as it is registered: its pattern, what it requires,
// and its handler. The table is the whole of the authorization surface: a
// route not in it is not reachable, and a test checks that every entry
// names its access on purpose (docs/handoff/state/step30/decisions.md §5).
type routeSpec struct {
	pattern string
	access  policy.Action
	handler http.Handler
}

// routeSpecs lists every route with its access level.
func (s *Server) routeSpecs() []routeSpec {
	root := s.basePath
	specs := []routeSpec{
		{pattern: root + "/{$}", access: publicRoute, handler: http.HandlerFunc(s.handleRoot)},
		{pattern: root + "/healthz", access: publicRoute, handler: http.HandlerFunc(s.handleHealth)},
		{pattern: root + "/theme", access: publicRoute, handler: s.rateLimit("theme", func(r *http.Request) string {
			return rateLimitSubject(clientIP(r))
		}, http.HandlerFunc(s.handleTheme))},
		{pattern: root + "/assets/", access: publicRoute, handler: http.HandlerFunc(s.handleAsset)},
	}
	if s.cfg.Auth != nil {
		specs = append(specs,
			routeSpec{pattern: root + "/signin", access: publicRoute, handler: http.HandlerFunc(s.handleSignin)},
			routeSpec{pattern: root + "/signout", access: signedInOnly, handler: http.HandlerFunc(s.handleSignout)},
			// The admin pages all require the admin action
			// (docs/adr/0049-custom-roles-and-permissions.md): an
			// enabled user holding it through any role, built-in or
			// custom, resolves through the store's effective actions.
			routeSpec{pattern: root + "/admin/users", access: policy.ActionAdmin, handler: http.HandlerFunc(s.handleAdminUsers)},
			routeSpec{pattern: root + "/admin/users/", access: policy.ActionAdmin, handler: http.HandlerFunc(s.handleAdminUserAction)},
			routeSpec{pattern: root + "/admin/roles", access: policy.ActionAdmin, handler: http.HandlerFunc(s.handleAdminRoles)},
			routeSpec{pattern: root + "/admin/roles/", access: policy.ActionAdmin, handler: http.HandlerFunc(s.handleAdminRoleAction)},
			routeSpec{pattern: root + "/admin/groups", access: policy.ActionAdmin, handler: http.HandlerFunc(s.handleAdminGroups)},
			routeSpec{pattern: root + "/admin/groups/", access: policy.ActionAdmin, handler: http.HandlerFunc(s.handleAdminGroupAction)},
		)
	}
	if s.cfg.OIDC != nil {
		specs = append(specs,
			routeSpec{pattern: root + "/auth/oidc/start", access: publicRoute, handler: s.rateLimit("oidc_start", func(r *http.Request) string {
				return rateLimitSubject(clientIP(r))
			}, http.HandlerFunc(s.handleOIDCStart))},
			routeSpec{pattern: root + "/auth/oidc/callback", access: publicRoute, handler: s.rateLimit("oidc_callback", func(r *http.Request) string {
				return rateLimitSubject(clientIP(r))
			}, http.HandlerFunc(s.handleOIDCCallback))},
		)
	}
	return specs
}

// guard enforces a route's access level: an anonymous request to a route
// that needs a session goes to the sign-in page, and a signed-in user who
// lacks the route's action gets a 403 page (with no audit event: nothing
// was changed, docs/adr/0034-audit-what-changes-what-trueup-manages.md).
func (s *Server) guard(access policy.Action, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if access == publicRoute {
			next.ServeHTTP(w, r)
			return
		}
		id, ok := identityFrom(r.Context())
		if !ok {
			s.redirectToSignin(w, r)
			return
		}
		if access == signedInOnly {
			next.ServeHTTP(w, r)
			return
		}
		if !policy.Allows(id.actions, access) {
			s.forbidden(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// redirectToSignin sends an anonymous request to the sign-in page. A GET
// carries its own path as next, so the sign-in can return the person to
// where they meant to go; other methods don't, because the form the person
// was filling in won't be there to fill in again.
func (s *Server) redirectToSignin(w http.ResponseWriter, r *http.Request) {
	target := s.basePath + "/signin"
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if next := safeLocalPath(r.URL.Path, s.basePath); next != s.basePath+"/" {
			target += "?next=" + url.QueryEscape(next)
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// forbidden answers a signed-in user who lacks the route's action.
func (s *Server) forbidden(w http.ResponseWriter, r *http.Request) {
	data := s.layoutData(r, "Permission denied")
	//nolint:contextcheck // templ components take their context when rendered
	data.Content = forbiddenPage(requestIDFrom(r.Context()), data.HomeURL())
	//nolint:contextcheck // templ components take their context when rendered
	s.render(w, r, http.StatusForbidden, layout(data))
}

// identity is the signed-in person a session names: who they are and what
// their roles grant.
type identity struct {
	session store.Session
	actions []policy.Action
}

// identityFrom returns the identity the session middleware put in ctx, if
// there is one.
func identityFrom(ctx context.Context) (identity, bool) {
	id, ok := ctx.Value(identityKey).(identity)
	return id, ok
}

// sessions turns a request's session cookie into a request identity by
// asking the store for the session (docs/adr/0047-sessions-and-openid-connect-library.md).
// A cookie that names no live session is cleared on the response, so the
// browser stops sending it. Health checks and assets carry no session.
func (s *Server) sessions(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Auth == nil || s.sessionlessPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		cookie, err := r.Cookie(s.sessionCookieName())
		if err != nil || cookie.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		tokenHash := auth.TokenHash(cookie.Value)
		sess, err := s.cfg.Auth.UseSession(r.Context(), tokenHash, s.now(), s.cfg.Session.IdleTimeout)
		switch {
		case err == nil:
			id := identity{session: sess, actions: sessionActions(sess.Actions)}
			ctx := context.WithValue(r.Context(), identityKey, id)
			next.ServeHTTP(w, r.WithContext(ctx))
		case errors.Is(err, store.ErrNotFound):
			s.clearSessionCookie(w, r)
			next.ServeHTTP(w, r)
		default:
			s.logger.Warn("read session", "error", err, "request_id", requestIDFrom(r.Context()))
			next.ServeHTTP(w, r)
		}
	})
}

// sessionlessPath reports whether a path is served without a session: the
// health check and the static assets.
func (s *Server) sessionlessPath(path string) bool {
	return path == s.basePath+"/healthz" || strings.HasPrefix(path, s.basePath+"/assets/")
}

func (s *Server) sessionCookieName() string {
	if s.cfg.Session.CookieName != "" {
		return s.cfg.Session.CookieName
	}
	return defaultSessionCookieName
}

// setSessionCookie gives the browser a new session token. Only the hash of
// it reaches the store, so the value here is the only copy of it anyone but
// the browser will have.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	//nolint:gosec // G124: Secure is set when the browser reaches us over HTTPS; HttpOnly and SameSite are set
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    token,
		Path:     s.cookiePath(),
		MaxAge:   int(s.cfg.Session.AbsoluteTimeout / time.Second),
		Expires:  s.now().Add(s.cfg.Session.AbsoluteTimeout),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureCookies(r),
	})
}

// clearSessionCookie takes the session cookie back from the browser.
func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	//nolint:gosec // G124: Secure is set when the browser reaches us over HTTPS; HttpOnly and SameSite are set
	http.SetCookie(w, &http.Cookie{
		Name:     s.sessionCookieName(),
		Value:    "",
		Path:     s.cookiePath(),
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureCookies(r),
	})
}

// handleRoot answers the home page: the setup page while no account exists
// to sign in with, a welcome for a signed-in person whoever their roles
// grant, and the sign-in page for anyone else.
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	if s.cfg.Auth == nil {
		s.handleSetup(w, r)
		return
	}
	count, err := s.cfg.Auth.CountUsers(r.Context())
	if err != nil {
		s.logger.Error("count users", "error", err, "request_id", requestIDFrom(r.Context()))
		s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
		return
	}
	if count == 0 {
		// No account can sign in yet: point at creating the first one.
		s.handleSetup(w, r)
		return
	}
	if id, ok := identityFrom(r.Context()); ok {
		data := s.layoutData(r, "Home")
		data.Content = homePage(id.session.Username, id.session.AuthMethod)
		//nolint:contextcheck // templ components take their context when rendered
		s.render(w, r, http.StatusOK, layout(data))
		return
	}
	http.Redirect(w, r, s.basePath+"/signin", http.StatusSeeOther)
}

// handleSignin serves the sign-in form and takes it in again. Cross-origin
// POSTs were refused earlier in the middleware chain, so the form needs no
// token of its own (docs/handoff/state/step30/decisions.md §7).
func (s *Server) handleSignin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		// A signed-in person has nothing to sign in as.
		if _, ok := identityFrom(r.Context()); ok {
			rawNext := r.URL.Query().Get("next")
			next := s.basePath + "/"
			if isLocalURL(rawNext, s.basePath) {
				next = rawNext
			}
			//nolint:gosec // G710: isLocalURL keeps the target a local path under the base path
			http.Redirect(w, r, s.safeNext(next), http.StatusSeeOther)
			return
		}
		if s.setupNeeded(w, r) {
			return
		}
		message := ""
		if r.URL.Query().Get("error") == "oidc" {
			message = oidcSignInFailed
		}
		//nolint:contextcheck // templ components take their context when rendered
		s.signinForm(w, r, signinFormData{
			Next:     safeLocalPath(r.URL.Query().Get("next"), s.basePath),
			Disabled: !s.cfg.LocalEnabled,
			Message:  message,
		})
	case http.MethodPost:
		if _, ok := identityFrom(r.Context()); ok {
			rawNext := r.PostFormValue("next")
			next := s.basePath + "/"
			if isLocalURL(rawNext, s.basePath) {
				next = rawNext
			}
			//nolint:gosec // G710: isLocalURL keeps the target a local path under the base path
			http.Redirect(w, r, s.safeNext(next), http.StatusSeeOther)
			return
		}
		// Both limits count every attempt, before the password is
		// looked at, so an attacker can't tell attempts that were
		// refused for the limit from attempts that failed (decision 7).
		if ok, retry := s.limiter.Allow("signin_ip", rateLimitSubject(clientIP(r))); !ok {
			s.tooManySignins(w, r, retry)
			return
		}
		if err := r.ParseForm(); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				s.renderError(w, r, http.StatusRequestEntityTooLarge, "Request too large")
				return
			}
			s.renderError(w, r, http.StatusBadRequest, "Bad request")
			return
		}
		username := normalizedUsername(r.PostForm.Get("username"))
		subject := rateLimitSubject(clientIP(r)) + "|" + username
		if ok, retry := s.limiter.Allow("signin_user", subject); !ok {
			s.tooManySignins(w, r, retry)
			return
		}
		s.signinSubmit(w, r, username)
	default:
		s.allowMethods(w, r, http.MethodGet, http.MethodHead, http.MethodPost)
	}
}

// tooManySignins answers a rate-limited sign-in attempt. Refused
// attempts aren't audited: nothing was changed (ADR 0034).
func (s *Server) tooManySignins(w http.ResponseWriter, r *http.Request, retry time.Duration) {
	secs := int(math.Ceil(retry.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	s.renderError(w, r, http.StatusTooManyRequests, "Too many sign-in attempts")
}

// setupNeeded redirects the sign-in page to the setup page while no
// account exists to sign in with. It reports whether it answered.
func (s *Server) setupNeeded(w http.ResponseWriter, r *http.Request) bool {
	count, err := s.cfg.Auth.CountUsers(r.Context())
	if err != nil {
		s.logger.Error("count users", "error", err, "request_id", requestIDFrom(r.Context()))
		s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
		return true
	}
	if count == 0 {
		http.Redirect(w, r, s.basePath+"/", http.StatusSeeOther)
		return true
	}
	return false
}

// signinFormData is what the sign-in page shows.
type signinFormData struct {
	Next     string
	Username string
	// Disabled says local sign-in is off, which is a configuration fact,
	// not a secret.
	Disabled bool
	// Message is the failure to show above the form, if any.
	Message string
}

const (
	invalidCredentials = "Invalid username or password."
	oidcSignInFailed   = "Sign-in failed. Try again."
)

// signinForm renders the sign-in page.
func (s *Server) signinForm(w http.ResponseWriter, r *http.Request, d signinFormData) {
	data := s.layoutData(r, "Sign in")
	data.Content = signinPage(s.basePath+"/signin", d.Next, d.Username, d.Disabled, s.oidcStartURL(d.Next), d.Message)
	status := http.StatusOK
	if d.Message != "" {
		status = http.StatusUnauthorized
	}
	s.render(w, r, status, layout(data))
}

// oidcStartURL returns the OpenID Connect sign-in link for the sign-in
// page, carrying next, or "" when OpenID Connect isn't configured.
func (s *Server) oidcStartURL(next string) string {
	if s.cfg.OIDC == nil {
		return ""
	}
	u := s.basePath + "/auth/oidc/start"
	if next != "" && next != s.basePath+"/" {
		u += "?next=" + url.QueryEscape(next)
	}
	return u
}

// signinSubmit checks one set of credentials and, when they are right,
// rotates the session, records the sign-in and hands the browser a new
// cookie. Every failure gives the same answer, so the page can't be asked
// which of its users exist (decision 7).
func (s *Server) signinSubmit(w http.ResponseWriter, r *http.Request, username string) {
	if !s.cfg.LocalEnabled {
		//nolint:contextcheck // templ components take their context when rendered
		s.signinForm(w, r, signinFormData{Next: safeLocalPath(r.PostForm.Get("next"), s.basePath), Disabled: true})
		return
	}
	password := r.PostForm.Get("password")

	user, err := s.cfg.Auth.UserByName(r.Context(), username)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// Burn the time verifying against a hash of nothing, so an
		// unknown user takes as long as a wrong password.
		auth.VerifyDummy(password)
		s.recordSignInFailed(r, username, store.User{})
		//nolint:contextcheck // templ components take their context when rendered
		s.signinForm(w, r, s.signinFailure(username))
		return
	case err != nil:
		s.logger.Error("look up user", "error", err, "request_id", requestIDFrom(r.Context()))
		s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
		return
	}

	if user.Disabled {
		auth.VerifyDummy(password)
		s.recordSignInFailed(r, username, user)
		//nolint:contextcheck // templ components take their context when rendered
		s.signinForm(w, r, s.signinFailure(username))
		return
	}
	ok, needsRehash, err := auth.VerifyPassword(user.PasswordHash, password)
	if err != nil {
		s.logger.Warn("verify password", "error", err, "request_id", requestIDFrom(r.Context()))
		ok = false
	}
	if !ok {
		s.recordSignInFailed(r, username, user)
		//nolint:contextcheck // templ components take their context when rendered
		s.signinForm(w, r, s.signinFailure(username))
		return
	}

	token, tokenHash, err := auth.NewToken()
	if err != nil {
		s.logger.Error("make a session token", "error", err, "request_id", requestIDFrom(r.Context()))
		s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
		return
	}
	in := store.SignIn{
		Username:        user.Username,
		TokenHash:       tokenHash,
		AuthMethod:      authMethodLocal,
		IdleTimeout:     s.cfg.Session.IdleTimeout,
		AbsoluteTimeout: s.cfg.Session.AbsoluteTimeout,
		ClientAddress:   clientIP(r),
		UserAgent:       r.UserAgent(),
		RotateTokenHash: s.cookieTokenHash(r),
		At:              s.now(),
	}
	if needsRehash {
		if hash, hashErr := auth.HashPassword(password); hashErr == nil {
			in.PasswordHash = hash
		} else {
			s.logger.Warn("rehash password on sign-in", "error", hashErr, "request_id", requestIDFrom(r.Context()))
		}
	}
	if _, err := s.cfg.Auth.SignIn(r.Context(), in); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			// The user went away or was disabled between the look-up
			// and the record: the same answer as a wrong password.
			//nolint:contextcheck // templ components take their context when rendered
			s.signinForm(w, r, s.signinFailure(username))
			return
		}
		s.logger.Error("record sign-in", "error", err, "request_id", requestIDFrom(r.Context()))
		s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
		return
	}
	s.setSessionCookie(w, r, token)
	rawNext := r.PostForm.Get("next")
	next := s.basePath + "/"
	if isLocalURL(rawNext, s.basePath) {
		next = rawNext
	}
	//nolint:gosec // G710: isLocalURL keeps the target a local path under the base path
	http.Redirect(w, r, s.safeNext(next), http.StatusSeeOther)
}

// cookieTokenHash returns the store's hash of the token the request's
// session cookie carries, or "" when it carries none: the sign-in rotates
// that session away in the same transaction it creates the new one.
func (s *Server) cookieTokenHash(r *http.Request) string {
	cookie, err := r.Cookie(s.sessionCookieName())
	if err != nil || cookie.Value == "" {
		return ""
	}
	return auth.TokenHash(cookie.Value)
}

// signinFailure is the form data of a refused sign-in: the attempted
// username back, and one generic message.
func (s *Server) signinFailure(username string) signinFormData {
	return signinFormData{Username: username, Message: invalidCredentials}
}

// recordSignInFailed audits a refused credential check: the attempted
// username as the actor's name, the user's ID when the user exists (decision 8).
func (s *Server) recordSignInFailed(r *http.Request, username string, user store.User) {
	name := username
	if name == "" {
		name = "(empty)"
	}
	id := ""
	if user.ID != 0 {
		id = strconv.FormatInt(user.ID, 10)
	}
	event := audit.Event{
		By: audit.By{
			Actor:         audit.Actor{Kind: audit.WebUser, Name: name, ID: id},
			Through:       audit.Web,
			AuthMethod:    authMethodLocal,
			ClientAddress: clientIP(r),
		},
		Action:  audit.AuthSignInFailed,
		Result:  audit.Failed,
		Error:   "invalid credentials",
		Details: json.RawMessage("{}"),
	}
	if err := s.cfg.Auth.RecordEvents(r.Context(), []audit.Event{event}); err != nil {
		s.logger.Warn("record a failed sign-in", "error", err, "request_id", requestIDFrom(r.Context()))
	}
}

// handleSignout ends the session the cookie names, clears the cookie, and
// sends the browser to the sign-in page. There is no GET sign-out: ending
// a session changes something, and changes come by POST.
func (s *Server) handleSignout(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodPost) {
		return
	}
	if cookie, err := r.Cookie(s.sessionCookieName()); err == nil && cookie.Value != "" {
		if err := s.cfg.Auth.SignOut(r.Context(), auth.TokenHash(cookie.Value), clientIP(r)); err != nil {
			s.logger.Warn("sign out", "error", err, "request_id", requestIDFrom(r.Context()))
		}
	}
	s.clearSessionCookie(w, r)
	http.Redirect(w, r, s.basePath+"/signin", http.StatusSeeOther)
}

// safeNext returns where a sign-in may send the browser: a safe local path
// that isn't the sign-in or sign-out page itself, which would loop.
func (s *Server) safeNext(next string) string {
	p := safeLocalPath(next, s.basePath)
	switch p {
	case s.basePath + "/signin", s.basePath + "/signout", s.basePath:
		return s.basePath + "/"
	}
	return p
}

// normalizedUsername is a sign-in form's username as the rate limit keys
// by it: lower, trimmed, capped like a username's own limit.
func normalizedUsername(raw string) string {
	u := strings.ToLower(strings.TrimSpace(raw))
	if len(u) > 64 {
		u = u[:64]
	}
	return u
}
