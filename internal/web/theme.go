package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
)

const (
	themeCookie       = "trueup_theme"
	themeCookieMaxAge = 365 * 24 * 60 * 60
)

// validTheme reports whether theme is one of the built-in themes.
func validTheme(theme string) bool {
	switch theme {
	case config.ThemeLight, config.ThemeDark, config.ThemeNetBox:
		return true
	}
	return false
}

// themeFor returns the theme to render for r: the signed-in user's
// preference when there is one, then the theme cookie, then the configured
// default.
func (s *Server) themeFor(r *http.Request) string {
	if s.cfg.UserTheme != nil {
		if theme := s.cfg.UserTheme(r); validTheme(theme) {
			return theme
		}
	}
	if c, err := r.Cookie(themeCookie); err == nil && validTheme(c.Value) {
		return c.Value
	}
	return s.cfg.Theme
}

// handleTheme stores the chosen theme in the cookie, and in the user's
// preference when signed in, and redirects back to a local page.
func (s *Server) handleTheme(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodPost) {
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
	theme := r.PostForm.Get("theme")
	if !validTheme(theme) {
		s.renderError(w, r, http.StatusBadRequest, "Unknown theme")
		return
	}
	next := safeLocalPath(r.PostForm.Get("next"), s.basePath)
	//nolint:gosec // G124: Secure is set when web.base_url or the resolved scheme is https; HttpOnly and SameSite are set
	http.SetCookie(w, &http.Cookie{
		Name:     themeCookie,
		Value:    theme,
		Path:     s.cookiePath(),
		MaxAge:   themeCookieMaxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.secureCookies(r),
	})
	if s.cfg.SetUserTheme != nil {
		if err := s.cfg.SetUserTheme(r, theme); err != nil {
			s.logger.Warn("save theme preference", "error", err, "request_id", requestIDFrom(r.Context()))
		}
	}
	//nolint:gosec // G710: next is validated by safeLocalPath to be a local path
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// cookiePath is the path cookies are scoped to: the base URL's path, or /.
func (s *Server) cookiePath() string {
	if s.basePath == "" {
		return "/"
	}
	return s.basePath
}

// secureCookies reports whether cookies should carry Secure: when
// web.base_url is https or the resolved request scheme is https.
func (s *Server) secureCookies(r *http.Request) bool {
	return s.isHTTPS(r)
}

// safeLocalPath returns next when it is a local path under basePath, and the
// home page otherwise. It never returns a URL that could redirect to another
// host.
func safeLocalPath(next, basePath string) string {
	home := basePath + "/"
	if next == "" || next[0] != '/' {
		return home
	}
	// A second slash or backslash would make the browser read the value as
	// a scheme-relative URL on another host.
	if len(next) > 1 && (next[1] == '/' || next[1] == '\\') {
		return home
	}
	if strings.ContainsAny(next, "\\\r\n") || strings.ContainsFunc(next, unicode.IsControl) {
		return home
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || strings.HasPrefix(u.Path, "//") ||
		strings.ContainsAny(u.Path, "\\\r\n") || strings.ContainsFunc(u.Path, unicode.IsControl) {
		return home
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return home
		}
	}
	if basePath != "" && next != basePath && !strings.HasPrefix(next, basePath+"/") {
		return home
	}
	return next
}

// isLocalURL reports whether next is a local path under basePath, the same
// check safeLocalPath makes. It returns a bool so that CodeQL's
// go/unvalidated-url-redirection query recognises it as a redirect barrier
// guard (it treats functions named isLocalUrl or isValidRedirect as
// sanitizers); keep it in step with safeLocalPath.
func isLocalURL(next, basePath string) bool {
	return safeLocalPath(next, basePath) == next
}
