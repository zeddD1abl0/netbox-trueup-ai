package web

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// OpenID Connect sign-in: the start and callback handlers
// (docs/handoff/decisions/step32-oidc-decisions.md). The state, nonce and
// PKCE verifier travel in a short-lived signed cookie; the ID token is
// verified before an account is found or provisioned and a session made.

// handleOIDCStart starts a sign-in: it makes the state, nonce and PKCE
// verifier, keeps them in a signed cookie, and sends the browser to the
// provider.
func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	if s.cfg.OIDC == nil {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	rawNext := r.URL.Query().Get("next")
	next := s.basePath + "/"
	if isLocalURL(rawNext, s.basePath) {
		next = rawNext
	}
	if _, ok := identityFrom(r.Context()); ok {
		//nolint:gosec // G710: isLocalURL keeps the target a local path under the base path
		http.Redirect(w, r, s.safeNext(next), http.StatusSeeOther)
		return
	}
	st, cookie, err := s.cfg.OIDC.NewState(next, s.now())
	if err != nil {
		s.logger.Error("start an OpenID Connect sign-in", "error", err, "request_id", requestIDFrom(r.Context()))
		s.recordOIDCSignInFailed(r, "", "", "state generation failed")
		s.oidcFailed(w, r)
		return
	}
	authURL, err := s.cfg.OIDC.AuthCodeURL(r.Context(), st.State, st.Nonce, st.Verifier)
	if err != nil {
		s.logger.Warn("discover the OpenID Connect provider", "error", err, "request_id", requestIDFrom(r.Context()))
		s.recordOIDCSignInFailed(r, "", "", "discovery failed")
		s.oidcFailed(w, r)
		return
	}
	s.setOIDCStateCookie(w, r, cookie)
	http.Redirect(w, r, authURL, http.StatusSeeOther)
}

// handleOIDCCallback finishes a sign-in: it checks the state cookie and the
// provider's state, exchanges the code with the PKCE verifier, verifies the
// ID token and its nonce, and records the sign-in.
func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	if s.cfg.OIDC == nil {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	cookie, err := r.Cookie(auth.StateCookieName)
	s.clearOIDCStateCookie(w, r)
	if err != nil || cookie.Value == "" {
		s.recordOIDCSignInFailed(r, "", "", "missing state cookie")
		s.oidcFailed(w, r)
		return
	}
	st, err := s.cfg.OIDC.ParseState(cookie.Value, s.now())
	if err != nil {
		reason := "invalid state"
		if errors.Is(err, auth.ErrStateExpired) {
			reason = "expired state"
		}
		s.recordOIDCSignInFailed(r, "", "", reason)
		s.oidcFailed(w, r)
		return
	}
	q := r.URL.Query()
	if providerErr := q.Get("error"); providerErr != "" {
		s.logger.Warn("the OpenID Connect provider refused the sign-in", "error", providerErr, "request_id", requestIDFrom(r.Context()))
		s.recordOIDCSignInFailed(r, "", "", "provider error: "+providerErr)
		s.oidcFailed(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		s.recordOIDCSignInFailed(r, "", "", "state mismatch")
		s.oidcFailed(w, r)
		return
	}
	code := q.Get("code")
	if code == "" {
		s.recordOIDCSignInFailed(r, "", "", "missing code")
		s.oidcFailed(w, r)
		return
	}
	claims, err := s.cfg.OIDC.Exchange(r.Context(), code, st.Verifier, st.Nonce)
	if err != nil {
		s.logger.Warn("exchange the OpenID Connect code", "error", err, "request_id", requestIDFrom(r.Context()))
		s.recordOIDCSignInFailed(r, "", "", "token exchange or verification failed")
		s.oidcFailed(w, r)
		return
	}
	if len(claims.IgnoredGroups) > 0 {
		s.logger.Debug("ignored OpenID Connect groups that aren't valid group names",
			"groups", claims.IgnoredGroups, "request_id", requestIDFrom(r.Context()))
	}
	token, tokenHash, err := auth.NewToken()
	if err != nil {
		s.logger.Error("make a session token", "error", err, "request_id", requestIDFrom(r.Context()))
		s.renderError(w, r, http.StatusInternalServerError, "Internal server error")
		return
	}
	usernameBase := auth.DeriveUsername(claims)
	if _, err := s.cfg.Auth.SignInOIDC(r.Context(), store.OIDCSignIn{
		Issuer: s.cfg.OIDC.Issuer(), Subject: claims.Subject,
		Email: claims.Email, DisplayName: claims.Name,
		UsernameBase: usernameBase, Groups: claims.Groups,
		TokenHash: tokenHash, AuthMethod: authMethodOIDC,
		IdleTimeout: s.cfg.Session.IdleTimeout, AbsoluteTimeout: s.cfg.Session.AbsoluteTimeout,
		ClientAddress: clientIP(r), UserAgent: r.UserAgent(),
		RotateTokenHash: s.cookieTokenHash(r), At: s.now(),
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			name, id := usernameBase, ""
			if u, lookupErr := s.cfg.Auth.UserByOIDC(r.Context(), s.cfg.OIDC.Issuer(), claims.Subject); lookupErr == nil {
				name, id = u.Username, strconv.FormatInt(u.ID, 10)
			}
			s.recordOIDCSignInFailed(r, name, id, "account disabled")
			s.oidcFailed(w, r)
			return
		}
		s.logger.Error("record an OpenID Connect sign-in", "error", err, "request_id", requestIDFrom(r.Context()))
		s.recordOIDCSignInFailed(r, usernameBase, "", "provisioning failed")
		s.oidcFailed(w, r)
		return
	}
	s.setSessionCookie(w, r, token)
	rawNext := st.Next
	next := s.basePath + "/"
	if isLocalURL(rawNext, s.basePath) {
		next = rawNext
	}
	http.Redirect(w, r, s.safeNext(next), http.StatusSeeOther)
}

// oidcFailed sends the browser back to the sign-in page with a generic
// message; the detail is logged and audited, never shown.
func (s *Server) oidcFailed(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, s.basePath+"/signin?error=oidc", http.StatusSeeOther)
}

// setOIDCStateCookie gives the browser the signed state cookie, scoped to
// the OpenID Connect routes.
func (s *Server) setOIDCStateCookie(w http.ResponseWriter, r *http.Request, value string) {
	//nolint:gosec // G124: Secure is set when the browser reaches us over HTTPS; HttpOnly and SameSite are set
	http.SetCookie(w, &http.Cookie{
		Name:     auth.StateCookieName,
		Value:    value,
		Path:     s.basePath + "/auth/oidc",
		MaxAge:   int(auth.StateTTL / time.Second),
		Expires:  s.now().Add(auth.StateTTL),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureCookies(r),
	})
}

// clearOIDCStateCookie takes the state cookie back from the browser.
func (s *Server) clearOIDCStateCookie(w http.ResponseWriter, r *http.Request) {
	//nolint:gosec // G124: Secure is set when the browser reaches us over HTTPS; HttpOnly and SameSite are set
	http.SetCookie(w, &http.Cookie{
		Name:     auth.StateCookieName,
		Value:    "",
		Path:     s.basePath + "/auth/oidc",
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureCookies(r),
	})
}

// recordOIDCSignInFailed audits a refused OpenID Connect sign-in: the
// attempted username when it is known, the user's ID when the account
// exists, and the internal reason.
func (s *Server) recordOIDCSignInFailed(r *http.Request, name, id, reason string) {
	if name == "" {
		name = "(oidc)"
	}
	event := audit.Event{
		By: audit.By{
			Actor:         audit.Actor{Kind: audit.WebUser, Name: name, ID: id},
			Through:       audit.Web,
			AuthMethod:    authMethodOIDC,
			ClientAddress: clientIP(r),
		},
		Action:  audit.AuthSignInFailed,
		Result:  audit.Failed,
		Error:   reason,
		Details: json.RawMessage("{}"),
	}
	if err := s.cfg.Auth.RecordEvents(r.Context(), []audit.Event{event}); err != nil {
		s.logger.Warn("record a failed OpenID Connect sign-in", "error", err, "request_id", requestIDFrom(r.Context()))
	}
}
