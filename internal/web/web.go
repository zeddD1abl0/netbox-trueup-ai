// Package web serves TrueUp's web UI: the server-rendered shell, its
// middleware, themes and embedded assets (docs/adr/0045-web-ui-side-navigation-and-themes.md).
//
// Step 28 serves the shell, the setup page, /healthz, the theme switcher and
// static assets. Data routes arrive from step 30.
package web

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
)

// User is the signed-in person shown in the sidebar. Step 30 fills it in.
type User struct {
	Name       string
	AuthMethod string
}

// Config configures the web server.
type Config struct {
	// BaseURL is the URL the UI is reached at, or empty. Its path, if any,
	// is the prefix every route is mounted under.
	BaseURL string
	// Theme is the default theme: light, dark or netbox.
	Theme string
	// ReadTimeout, WriteTimeout and IdleTimeout are the HTTP server's
	// timeouts.
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
	IdleTimeout  time.Duration
	// MaxRequestSize is the most bytes read of a request body.
	MaxRequestSize int64
	// TLSConfig, if set, makes Serve listen with HTTPS using it. Nil serves
	// plain HTTP for an upstream reverse proxy.
	TLSConfig *tls.Config
	// TrustedProxies are the CIDRs of reverse proxies whose
	// X-Forwarded-For and X-Forwarded-Proto headers are trusted.
	TrustedProxies []netip.Prefix
	// Logger receives request and error logs. Nil means slog.Default().
	Logger *slog.Logger

	// UserTheme, if set, returns the signed-in user's theme preference, or
	// "". Step 30 sets it.
	UserTheme func(*http.Request) string
	// SetUserTheme, if set, saves the signed-in user's theme preference.
	// Step 30 sets it.
	SetUserTheme func(*http.Request, string) error
	// CurrentUser, if set, returns the signed-in user. Step 30 sets it.
	CurrentUser func(*http.Request) (User, bool)

	// Auth, if set, is what the server needs of the store for sign-in and
	// sessions: local accounts and session cookies exist only when it is
	// set (docs/adr/0047-sessions-and-openid-connect-library.md).
	Auth Auth
	// OIDC, if set, is the OpenID Connect client: the SSO button and the
	// /auth/oidc routes exist only when it is set.
	OIDC *auth.OIDC
	// Session are the session settings (auth.session.*): the idle and
	// absolute timeouts and the cookie name.
	Session config.AuthSession
	// LocalEnabled says local accounts may sign in (auth.local.enabled).
	// Off, the sign-in form says so rather than verifying anything.
	LocalEnabled bool
	// PasswordMinLength is the shortest password a new account may have
	// (auth.password.min_length). Step 31's admin pages create accounts.
	PasswordMinLength int

	// Now, if set, returns the current time. Only tests set it.
	Now func() time.Time
	// Limits, if set, overrides the default rate limits. Only tests set it.
	Limits map[string]Limit
	// testHandler, if set, is registered at /__test. Only tests set it.
	testHandler http.Handler
}

// Server is the web UI's HTTP server.
type Server struct {
	cfg            Config
	logger         *slog.Logger
	now            func() time.Time
	basePath       string
	baseOrigin     string
	baseHTTPS      bool
	trustedProxies []netip.Prefix
	assets         map[string]asset
	limiter        *Limiter
	cop            *http.CrossOriginProtection
	handler        http.Handler
	httpServer     *http.Server
}

// New builds the web server from cfg.
func New(cfg Config) (*Server, error) {
	if cfg.OIDC != nil && cfg.Auth == nil {
		return nil, fmt.Errorf("OpenID Connect needs Auth")
	}
	if cfg.Theme == "" {
		cfg.Theme = config.ThemeNetBox
	}
	if !validTheme(cfg.Theme) {
		return nil, fmt.Errorf("unknown web theme %q", cfg.Theme)
	}
	if cfg.MaxRequestSize <= 0 {
		cfg.MaxRequestSize = 1 << 20
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = 15 * time.Second
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 30 * time.Second
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 60 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	basePath, baseOrigin, baseHTTPS := "", "", false
	if cfg.BaseURL != "" {
		if problem := config.WebBaseURLProblem(cfg.BaseURL); problem != "" {
			return nil, fmt.Errorf("web.base_url: %s", problem)
		}
		u, err := url.Parse(cfg.BaseURL)
		if err != nil {
			return nil, fmt.Errorf("parse web.base_url: %w", err)
		}
		u.Scheme = strings.ToLower(u.Scheme)
		basePath = strings.TrimRight(u.Path, "/")
		baseOrigin = u.Scheme + "://" + u.Host
		baseHTTPS = u.Scheme == "https"
	}

	assets, err := loadAssets()
	if err != nil {
		return nil, err
	}

	s := &Server{
		cfg:            cfg,
		logger:         cfg.Logger,
		now:            cfg.Now,
		basePath:       basePath,
		baseOrigin:     baseOrigin,
		baseHTTPS:      baseHTTPS,
		trustedProxies: slices.Clone(cfg.TrustedProxies),
		assets:         assets,
		limiter:        NewLimiter(cfg.Limits, cfg.Now),
	}
	// With local accounts, the signed-in identity answers who the user
	// is and where their theme preference lives, unless a test has
	// already set these.
	if s.cfg.Auth != nil {
		if s.cfg.CurrentUser == nil {
			s.cfg.CurrentUser = func(r *http.Request) (User, bool) {
				id, ok := identityFrom(r.Context())
				if !ok {
					return User{}, false
				}
				return User{Name: id.session.Username, AuthMethod: id.session.AuthMethod}, true
			}
		}
		if s.cfg.UserTheme == nil {
			s.cfg.UserTheme = func(r *http.Request) string {
				id, ok := identityFrom(r.Context())
				if !ok {
					return ""
				}
				return id.session.Theme
			}
		}
		if s.cfg.SetUserTheme == nil {
			s.cfg.SetUserTheme = func(r *http.Request, theme string) error {
				id, ok := identityFrom(r.Context())
				if !ok {
					return nil
				}
				return s.cfg.Auth.SetUserTheme(r.Context(), id.session.UserID, theme)
			}
		}
	}

	s.cop = http.NewCrossOriginProtection()
	if baseOrigin != "" {
		if err := s.cop.AddTrustedOrigin(baseOrigin); err != nil {
			return nil, fmt.Errorf("trust web.base_url origin: %w", err)
		}
	}
	s.handler = s.routes()
	s.httpServer = &http.Server{
		Handler:           s.handler,
		TLSConfig:         cfg.TLSConfig,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		ReadHeaderTimeout: min(cfg.ReadTimeout, 5*time.Second),
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(cfg.Logger.Handler(), slog.LevelWarn),
	}
	return s, nil
}

// Handler returns the middleware-wrapped handler, for tests and embedding.
func (s *Server) Handler() http.Handler { return s.handler }

// Serve serves requests on ln until Shutdown or Close is called. When
// TLSConfig is set, it serves HTTPS, keeping HTTP/2 on.
func (s *Server) Serve(ln net.Listener) error {
	if s.httpServer.TLSConfig != nil {
		return s.httpServer.ServeTLS(ln, "", "")
	}
	return s.httpServer.Serve(ln)
}

// Shutdown stops accepting requests and waits for active ones to finish
// until ctx ends.
func (s *Server) Shutdown(ctx context.Context) error { return s.httpServer.Shutdown(ctx) }

// Close stops the server at once, closing active connections.
func (s *Server) Close() error { return s.httpServer.Close() }

// routes builds the mux and the middleware chain: request ID, structured
// logging, security headers, recovery, cross-origin protection, body limit,
// the session middleware, then the handlers. Every route comes from the
// route table with its access level, so a route that isn't in it is not
// reachable and none is reachable without its access checked (guard).
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	for _, spec := range s.routeSpecs() {
		mux.Handle(spec.pattern, s.guard(spec.access, spec.handler))
	}
	if s.basePath != "" {
		mux.HandleFunc(s.basePath, func(w http.ResponseWriter, r *http.Request) {
			if !s.allowMethods(w, r, http.MethodGet, http.MethodHead) {
				return
			}
			http.Redirect(w, r, s.basePath+"/", http.StatusMovedPermanently)
		})
	}
	if s.cfg.testHandler != nil {
		mux.Handle("/__test", s.cfg.testHandler)
	}
	mux.HandleFunc("/", s.handleNotFound)

	var h http.Handler = mux
	h = s.sessions(h)
	h = s.bodyLimit(h)
	h = s.crossOrigin(h)
	h = s.recovery(h)
	h = s.securityHeaders(h)
	h = s.logging(h)
	h = s.clientInfo(h)
	h = s.requestID(h)
	return h
}

// isHTTPS reports whether the browser reaches the UI over HTTPS: the base
// URL is https, or the resolved request scheme is https.
func (s *Server) isHTTPS(r *http.Request) bool {
	return s.baseHTTPS || scheme(r) == "https"
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	data := s.layoutData(r, "Setup")
	data.Content = setupPage()
	//nolint:contextcheck // templ components take their context when rendered
	s.render(w, r, http.StatusOK, layout(data))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, "ok\n")
	}
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.renderError(w, r, http.StatusNotFound, "Page not found")
}

// layoutData is what the layout template renders.
type layoutData struct {
	Title       string
	Theme       string
	BasePath    string
	Next        string
	RequestID   string
	SignedIn    bool
	User        User
	Sections    []navSection
	Themes      []themeOption
	Breadcrumbs []crumb
	Actions     templ.Component
	Content     templ.Component
}

func (d layoutData) HomeURL() string             { return d.BasePath + "/" }
func (d layoutData) ThemeURL() string            { return d.BasePath + "/theme" }
func (d layoutData) SignoutURL() string          { return d.BasePath + "/signout" }
func (d layoutData) AssetURL(name string) string { return d.BasePath + "/assets/" + name }

type navSection struct {
	Title string
	Items []navItem
}

type navItem struct {
	Label    string
	Href     string
	Tooltip  string
	Current  string
	Disabled bool
	Active   bool
}

type themeOption struct {
	Value       string
	Label       string
	AriaPressed string
	Pressed     bool
}

type crumb struct {
	Label string
	Href  string
}

// navSections returns the sidebar's sections. Pages that don't exist yet are
// disabled placeholders until their step adds them; Overrides stays disabled
// until M5. The Admin section's Users and Roles link appears only for a
// user whose actions include admin (docs/adr/0049-custom-roles-and-permissions.md):
// a link that would 403 is worse than no link.
func navSections(actions []policy.Action, basePath string) []navSection {
	disabled := func(label, tooltip string) navItem {
		return navItem{Label: label, Disabled: true, Tooltip: tooltip}
	}
	admin := []navItem{
		disabled("Sources", "Coming in M3"),
		disabled("Activity", "Coming in M3"),
		disabled("Settings", "Coming in M3"),
	}
	if policy.Allows(actions, policy.ActionAdmin) {
		admin = append(admin, navItem{Label: "Users and Roles", Href: basePath + "/admin/users"})
	}
	return []navSection{
		{Title: "Browse", Items: []navItem{
			disabled("Find", "Coming in M3"),
			disabled("Device Types", "Coming in M3"),
			disabled("Manufacturers", "Coming in M3"),
		}},
		{Title: "Sync", Items: []navItem{
			disabled("Plans", "Coming in M3"),
			disabled("Runs", "Coming in M3"),
			disabled("History", "Coming in M3"),
		}},
		{Title: "Admin", Items: admin},
		{Title: "Overrides", Items: []navItem{
			disabled("Overrides", "For M5"),
		}},
	}
}

func themeOptions(current string) []themeOption {
	themes := []struct{ value, label string }{
		{config.ThemeLight, "Light"},
		{config.ThemeDark, "Dark"},
		{config.ThemeNetBox, "NetBox"},
	}
	out := make([]themeOption, 0, len(themes))
	for _, t := range themes {
		pressed := current == t.value
		out = append(out, themeOption{
			Value:       t.value,
			Label:       t.label,
			Pressed:     pressed,
			AriaPressed: strconv.FormatBool(pressed),
		})
	}
	return out
}

func (s *Server) layoutData(r *http.Request, title string) layoutData {
	theme := s.themeFor(r)
	var actions []policy.Action
	if id, ok := identityFrom(r.Context()); ok {
		actions = id.actions
	}
	data := layoutData{
		Title:     title,
		Theme:     theme,
		BasePath:  s.basePath,
		Next:      safeLocalPath(r.URL.Path, s.basePath),
		RequestID: requestIDFrom(r.Context()),
		Sections:  navSections(actions, s.basePath),
		Themes:    themeOptions(theme),
	}
	if s.cfg.CurrentUser != nil {
		if user, ok := s.cfg.CurrentUser(r); ok {
			data.SignedIn = true
			data.User = user
		}
	}
	return data
}

// render renders a component into a buffer first, so that a template error
// never leaves a half-written page.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		s.logger.Error("render page", "error", err, "request_id", requestIDFrom(r.Context()))
		s.writePlainError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(buf.Bytes())
	}
}

// renderError renders an error page: the shell layout for 4xx, and a minimal
// page for 500 so that a broken layout can't hide the error.
func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, message string) {
	if status == http.StatusInternalServerError {
		//nolint:contextcheck // templ components take their context when rendered
		s.render(w, r, status, minimalErrorPage(status, message, requestIDFrom(r.Context()), s.basePath+"/assets/app.css"))
		return
	}
	data := s.layoutData(r, message)
	//nolint:contextcheck // templ components take their context when rendered
	data.Content = errorPage(status, message, requestIDFrom(r.Context()), data.HomeURL())
	//nolint:contextcheck // templ components take their context when rendered
	s.render(w, r, status, layout(data))
}

func (s *Server) writePlainError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, message+"\n")
}
