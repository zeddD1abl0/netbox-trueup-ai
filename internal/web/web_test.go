package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// testServer builds a server with a logger that records to a buffer and
// generous rate limits unless the test overrides them.
func testServer(t *testing.T, mutate func(*Config)) (*Server, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	cfg := Config{
		Theme:          "netbox",
		MaxRequestSize: 1 << 20,
		Logger:         slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Limits:         map[string]Limit{"theme": {Rate: 1000, Burst: 1000}},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s, &logs
}

func do(t *testing.T, s *Server, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestSetupPage(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	rec := do(t, s, http.MethodGet, "http://example.com/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-theme="netbox"`,
		`name="htmx-config"`,
		`allowEval`,
		`allowScriptTags`,
		`netbox-trueup-ai user create --admin`,
		`aria-label="Main"`,
		`title="For M5"`,
		`Not signed in`,
		`/assets/app.css`,
		`/assets/app.js`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("setup page missing %q", want)
		}
	}
	if strings.Contains(body, `style="`) || strings.Contains(body, ` onclick=`) || strings.Contains(body, `<script>`) {
		t.Error("setup page has inline style, script or event handler")
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Error("missing X-Request-ID")
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	rec := do(t, s, http.MethodGet, "http://example.com/", nil, nil)
	want := map[string]string{
		"Content-Security-Policy":      baseCSP,
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "DENY",
		"Referrer-Policy":              "same-origin",
		"Permissions-Policy":           "camera=(), microphone=(), geolocation=(), browsing-topics=()",
		"Cross-Origin-Opener-Policy":   "same-origin",
		"Cross-Origin-Resource-Policy": "same-origin",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if strings.Contains(rec.Header().Get("Content-Security-Policy"), "unsafe") {
		t.Error("CSP allows unsafe")
	}

	// HTTPS adds upgrade-insecure-requests.
	s, _ = testServer(t, func(c *Config) { c.BaseURL = "https://trueup.example.com" })
	rec = do(t, s, http.MethodGet, "https://trueup.example.com/", nil, nil)
	if got := rec.Header().Get("Content-Security-Policy"); got != baseCSP+"; upgrade-insecure-requests" {
		t.Errorf("HTTPS CSP = %q", got)
	}
}

func TestThemes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		cfg    func(*Config)
		cookie string
		want   string
	}{
		{name: "default", want: "netbox"},
		{name: "configured default", cfg: func(c *Config) { c.Theme = "light" }, want: "light"},
		{name: "cookie overrides default", cfg: func(c *Config) { c.Theme = "light" }, cookie: "dark", want: "dark"},
		{name: "invalid cookie falls back", cookie: "solarized", want: "netbox"},
		{
			name:   "user preference overrides cookie",
			cfg:    func(c *Config) { c.UserTheme = func(*http.Request) string { return "light" } },
			cookie: "dark", want: "light",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testServer(t, tt.cfg)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
			if tt.cookie != "" {
				req.Header.Set("Cookie", themeCookie+"="+tt.cookie)
			}
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			if !strings.Contains(rec.Body.String(), `data-theme="`+tt.want+`"`) {
				t.Errorf("page doesn't have data-theme=%q", tt.want)
			}
		})
	}
}

func TestThemeSwitcher(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	form := url.Values{"theme": {"dark"}, "next": {"/"}}
	rec := do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "http://example.com",
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Location"); got != "/" {
		t.Errorf("Location = %q, want /", got)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %d, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != themeCookie || c.Value != "dark" || c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge != themeCookieMaxAge || c.Secure {
		t.Errorf("cookie = %+v", c)
	}

	// An invalid next falls back to the home page.
	form = url.Values{"theme": {"light"}, "next": {"https://evil.example/"}}
	rec = do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "http://example.com",
	})
	if got := rec.Header().Get("Location"); got != "/" {
		t.Errorf("Location for external next = %q, want /", got)
	}

	// An unknown theme is refused.
	form = url.Values{"theme": {"solarized"}}
	rec = do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "http://example.com",
	})
	if rec.Code != http.StatusBadRequest {
		t.Errorf("unknown theme status = %d, want 400", rec.Code)
	}

	// GET is refused.
	rec = do(t, s, http.MethodGet, "http://example.com/theme", nil, nil)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "POST" {
		t.Errorf("GET /theme = %d, Allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestThemeSwitcherSecureCookie(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, func(c *Config) { c.BaseURL = "https://trueup.example.com" })
	form := url.Values{"theme": {"dark"}, "next": {"/"}}
	rec := do(t, s, http.MethodPost, "https://trueup.example.com/theme", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "https://trueup.example.com",
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if c := rec.Result().Cookies()[0]; !c.Secure {
		t.Error("cookie is not Secure with an https base URL")
	}
}

func TestThemeSwitcherSavesUserPreference(t *testing.T) {
	t.Parallel()

	var saved string
	s, _ := testServer(t, func(c *Config) {
		c.SetUserTheme = func(_ *http.Request, theme string) error {
			saved = theme
			return nil
		}
	})
	form := url.Values{"theme": {"light"}, "next": {"/"}}
	rec := do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "http://example.com",
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if saved != "light" {
		t.Errorf("saved theme = %q, want light", saved)
	}
}

func TestCrossOriginProtection(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	form := url.Values{"theme": {"dark"}, "next": {"/"}}
	body := form.Encode()

	// A cross-site browser request is refused.
	rec := do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(body), map[string]string{
		"Content-Type":   "application/x-www-form-urlencoded",
		"Origin":         "https://evil.example",
		"Sec-Fetch-Site": "cross-site",
	})
	if rec.Code != http.StatusForbidden {
		t.Errorf("cross-site POST status = %d, want 403", rec.Code)
	}

	// A same-origin request is allowed.
	rec = do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(body), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "http://example.com",
	})
	if rec.Code != http.StatusSeeOther {
		t.Errorf("same-origin POST status = %d, want 303", rec.Code)
	}

	// A trusted base URL origin is allowed even when the proxy rewrites Host.
	s, _ = testServer(t, func(c *Config) { c.BaseURL = "https://trueup.example.com" })
	rec = do(t, s, http.MethodPost, "http://internal:8080/theme", strings.NewReader(body), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "https://trueup.example.com",
	})
	if rec.Code != http.StatusSeeOther {
		t.Errorf("trusted-origin POST status = %d, want 303", rec.Code)
	}

	// Safe methods are always allowed.
	rec = do(t, s, http.MethodGet, "http://example.com/", nil, map[string]string{"Origin": "https://evil.example"})
	if rec.Code != http.StatusOK {
		t.Errorf("cross-site GET status = %d, want 200", rec.Code)
	}
}

func TestBodyLimit(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, func(c *Config) { c.MaxRequestSize = 8 })
	form := url.Values{"theme": {"dark"}, "next": {"/"}}
	rec := do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "http://example.com",
	})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized POST status = %d, want 413", rec.Code)
	}
}

func TestRateLimit(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, func(c *Config) {
		c.Limits = map[string]Limit{"theme": {Rate: 1, Burst: 1}}
	})
	form := url.Values{"theme": {"dark"}, "next": {"/"}}
	body := form.Encode()
	headers := map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "http://example.com",
	}
	rec := do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(body), headers)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("first POST status = %d, want 303", rec.Code)
	}
	rec = do(t, s, http.MethodPost, "http://example.com/theme", strings.NewReader(body), headers)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second POST status = %d, want 429", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 has no Retry-After")
	}
}

func TestHealthz(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	rec := do(t, s, http.MethodGet, "http://example.com/healthz", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("GET /healthz = %d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}

	rec = do(t, s, http.MethodHead, "http://example.com/healthz", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD /healthz = %d with %d bytes", rec.Code, rec.Body.Len())
	}

	rec = do(t, s, http.MethodPost, "http://example.com/healthz", nil, nil)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST /healthz = %d, Allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestNotFoundAndAssets(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	rec := do(t, s, http.MethodGet, "http://example.com/nope", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /nope = %d, want 404", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Page not found") || !strings.Contains(rec.Body.String(), `aria-label="Main"`) {
		t.Error("404 page isn't rendered in the shell layout")
	}

	rec = do(t, s, http.MethodGet, "http://example.com/assets/app.js", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assets/app.js = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/javascript; charset=utf-8" {
		t.Errorf("asset Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("asset Cache-Control = %q, want no-cache", got)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("asset has no ETag")
	}
	rec = do(t, s, http.MethodGet, "http://example.com/assets/app.js", nil, map[string]string{"If-None-Match": etag})
	if rec.Code != http.StatusNotModified {
		t.Errorf("conditional GET = %d, want 304", rec.Code)
	}

	for _, target := range []string{"/assets/", "/assets/missing.js", "/assets/sub/app.js"} {
		rec = do(t, s, http.MethodGet, "http://example.com"+target, nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	// A traversal attempt is cleaned by the mux or refused; it never serves
	// a file outside the bundle.
	rec = do(t, s, http.MethodGet, "http://example.com/assets/../web.go", nil, nil)
	if rec.Code != http.StatusMovedPermanently && rec.Code != http.StatusTemporaryRedirect && rec.Code != http.StatusNotFound {
		t.Errorf("GET /assets/../web.go = %d, want a redirect or 404", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "package web") {
		t.Error("traversal served a Go source file")
	}
	rec = do(t, s, http.MethodPost, "http://example.com/assets/app.js", nil, nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /assets/app.js = %d, want 405", rec.Code)
	}
}

func TestBasePath(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, func(c *Config) { c.BaseURL = "https://trueup.example.com/trueup" })
	rec := do(t, s, http.MethodGet, "https://trueup.example.com/trueup/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /trueup/ = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`href="/trueup/assets/app.css"`, `src="/trueup/assets/app.js"`, `action="/trueup/theme"`, `value="/trueup/"`} {
		if !strings.Contains(body, want) {
			t.Errorf("base-path page missing %q", want)
		}
	}
	rec = do(t, s, http.MethodGet, "https://trueup.example.com/trueup", nil, nil)
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/trueup/" {
		t.Errorf("GET /trueup = %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = do(t, s, http.MethodGet, "https://trueup.example.com/", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET / outside base path = %d, want 404", rec.Code)
	}
	rec = do(t, s, http.MethodGet, "https://trueup.example.com/trueup/assets/app.css", nil, nil)
	if rec.Code != http.StatusOK {
		t.Errorf("GET /trueup/assets/app.css = %d", rec.Code)
	}

	form := url.Values{"theme": {"dark"}, "next": {"/trueup/"}}
	rec = do(t, s, http.MethodPost, "https://trueup.example.com/trueup/theme", strings.NewReader(form.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
		"Origin":       "https://trueup.example.com",
	})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/trueup/" {
		t.Errorf("POST /trueup/theme = %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	if c := rec.Result().Cookies()[0]; c.Path != "/trueup" {
		t.Errorf("cookie Path = %q, want /trueup", c.Path)
	}
}

func TestRecovery(t *testing.T) {
	t.Parallel()

	s, logs := testServer(t, func(c *Config) {
		c.testHandler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("boom")
		})
	})
	rec := do(t, s, http.MethodGet, "http://example.com/__test", nil, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "boom") {
		t.Error("500 page exposes the panic")
	}
	if !strings.Contains(body, "Internal server error") || !strings.Contains(body, "Request ID:") {
		t.Errorf("500 page missing message or request ID: %s", body)
	}
	if !strings.Contains(logs.String(), "panic serving request") {
		t.Error("panic wasn't logged")
	}
}

func TestRequestIDsDiffer(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	a := do(t, s, http.MethodGet, "http://example.com/healthz", nil, nil).Header().Get("X-Request-ID")
	b := do(t, s, http.MethodGet, "http://example.com/healthz", nil, nil).Header().Get("X-Request-ID")
	if a == "" || b == "" || a == b {
		t.Errorf("request IDs = %q and %q, want two different non-empty IDs", a, b)
	}
}

func TestNewValidation(t *testing.T) {
	t.Parallel()

	for _, cfg := range []Config{
		{Theme: "solarized"},
		{BaseURL: "ftp://example.com"},
		{BaseURL: "https://example.com/a/../b"},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("New(%+v) succeeded, want an error", cfg)
		}
	}
}

func TestShutdownDrainsAndCloses(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	s, _ := testServer(t, func(c *Config) {
		c.testHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			_, _ = io.WriteString(w, "done")
		})
	})
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.Serve(ln) }()

	respErr := make(chan error, 1)
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+ln.Addr().String()+"/__test", nil)
		if err != nil {
			respErr <- err
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		respErr <- err
	}()
	<-started

	// A short drain times out while the handler is still running.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown with a blocked handler = %v, want deadline exceeded", err)
	}
	close(release)
	if err := <-respErr; err != nil {
		t.Errorf("request failed: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		t.Errorf("Serve = %v, want ErrServerClosed", err)
	}
}

func TestShutdownWaitsForActiveRequest(t *testing.T) {
	t.Parallel()

	started := make(chan struct{})
	release := make(chan struct{})
	s, _ := testServer(t, func(c *Config) {
		c.testHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			_, _ = io.WriteString(w, "done")
		})
	})
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.Serve(ln) }()

	respErr := make(chan error, 1)
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+ln.Addr().String()+"/__test", nil)
		if err != nil {
			respErr <- err
			return
		}
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
		respErr <- err
	}()
	<-started

	shutdownErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		shutdownErr <- s.Shutdown(ctx)
	}()
	time.Sleep(20 * time.Millisecond)
	close(release)
	if err := <-respErr; err != nil {
		t.Errorf("request failed: %v", err)
	}
	if err := <-shutdownErr; err != nil {
		t.Errorf("Shutdown: %v", err)
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		t.Errorf("Serve = %v, want ErrServerClosed", err)
	}
}

func TestSafeLocalPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		next, basePath, want string
	}{
		{next: "/", want: "/"},
		{next: "/device-types?x=1", want: "/device-types?x=1"},
		{next: "https://evil.example/", want: "/"},
		{next: "//evil.example/", want: "/"},
		{next: "/\\evil.example", want: "/"},
		{next: "/%5cevil.example", want: "/"},
		{next: "/a\r\nb", want: "/"},
		{next: "/trueup/", basePath: "/trueup", want: "/trueup/"},
		{next: "/trueup", basePath: "/trueup", want: "/trueup"},
		{next: "/other", basePath: "/trueup", want: "/trueup/"},
		{next: "/trueup/../other", basePath: "/trueup", want: "/trueup/"},
	}
	for _, tt := range tests {
		if got := safeLocalPath(tt.next, tt.basePath); got != tt.want {
			t.Errorf("safeLocalPath(%q, %q) = %q, want %q", tt.next, tt.basePath, got, tt.want)
		}
		wantLocal := tt.want == tt.next
		if got := isLocalURL(tt.next, tt.basePath); got != wantLocal {
			t.Errorf("isLocalURL(%q, %q) = %v, want %v", tt.next, tt.basePath, got, wantLocal)
		}
	}
}

func TestEmbeddedAssets(t *testing.T) {
	t.Parallel()

	assets, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app.js", "app.css"} {
		if _, ok := assets[name]; !ok {
			t.Errorf("missing embedded asset %s", name)
		}
	}
	css := string(assets["app.css"].data)
	for _, want := range []string{"data-theme=light", "data-theme=dark", "data-theme=netbox", "--sidebar-bg"} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css missing %q", want)
		}
	}
	js := string(assets["app.js"].data)
	for _, want := range []string{"htmx", "data-nav-open", "data-js"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
}

func TestConcurrentRequests(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, nil)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := do(t, s, http.MethodGet, "http://example.com/", nil, nil)
			if rec.Code != http.StatusOK {
				t.Errorf("status = %d", rec.Code)
			}
		}()
	}
	wg.Wait()
}
