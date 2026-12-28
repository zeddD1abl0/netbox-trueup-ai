package config

import (
	"bytes"
	"cmp"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/glob"
)

// Problem is one thing wrong with the configuration. Its message never
// includes a secret's value.
type Problem struct {
	// Key is the setting, such as "netbox.url" or "sources[0].kind". It is
	// empty when the problem isn't with a single setting.
	Key string
	// Where says where the value came from, such as "env TRUEUP_NETBOX_URL"
	// or "file /etc/netbox-trueup-ai/config.yaml".
	Where string
	Msg   string
}

func (p Problem) String() string {
	prefix := p.Key
	switch {
	case p.Key != "" && p.Where != "":
		prefix += " (" + p.Where + ")"
	case p.Where != "":
		prefix = p.Where
	}
	if prefix == "" {
		return p.Msg
	}
	return prefix + ": " + p.Msg
}

// Error reports every problem Load found.
type Error struct {
	Problems []Problem
}

func (e *Error) Error() string {
	if len(e.Problems) == 1 {
		return "invalid configuration: " + e.Problems[0].String()
	}
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.String()
	}
	return "invalid configuration:\n  " + strings.Join(lines, "\n  ")
}

func (ld *loader) logLevel(r resolved) slog.Level {
	switch strings.ToLower(r.str) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	ld.problem(r.key, r.where, fmt.Sprintf("unknown level %q: use debug, info, warn or error", r.str))
	return slog.LevelInfo
}

func (ld *loader) logFormat(r resolved) LogFormat {
	switch f := LogFormat(strings.ToLower(r.str)); f {
	case LogText, LogJSON:
		return f
	default:
		ld.problem(r.key, r.where, fmt.Sprintf("unknown format %q: use text or json", r.str))
		return LogText
	}
}

// databaseURL checks the database URL's scheme, and that a sqlite URL names
// a file. The PostgreSQL store reads the rest of a PostgreSQL URL. The URL
// can hold a password, so messages never repeat it, nor url.Parse's errors,
// which quote it.
func (ld *loader) databaseURL(r resolved) Secret {
	if r.str == "" {
		return Secret{}
	}
	if IsPostgresURL(r.str) {
		if problem := PostgresURLProblem(r.str); problem != "" {
			ld.problem(r.key, r.where, problem)
			return Secret{}
		}
		return NewSecret(r.str)
	}
	u, err := url.Parse(r.str)
	if err != nil {
		ld.problem(r.key, r.where, "is not a valid URL; percent-encode any special characters in the password")
		return Secret{}
	}
	switch u.Scheme {
	case "sqlite":
		if _, problem := SQLitePath(r.str); problem != "" {
			ld.problem(r.key, r.where, problem)
			return Secret{}
		}
		return NewSecret(r.str)
	case "postgres", "postgresql":
		ld.problem(r.key, r.where, "must start postgres:// or postgresql://, as in postgres://db.example.com/trueup")
		return Secret{}
	default:
		ld.problem(r.key, r.where, "must be a sqlite, postgres or postgresql URL")
		return Secret{}
	}
}

// IsPostgresURL reports whether raw is a PostgreSQL URL, as pgx and libpq
// tell one: by how it starts. Its form is theirs to check, since some of
// libpq's URLs, such as those that list several hosts with their ports, are
// URLs that url.Parse refuses.
func IsPostgresURL(raw string) bool {
	return strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://")
}

// PostgresURLProblem returns what is wrong with a PostgreSQL URL that libpq
// would misread, or "" if nothing is. A character in the password that isn't
// percent-encoded can make libpq read part of the password as the host, the
// port, the database's name or a parameter, which messages show. So the URL
// is refused if an @ is where only such a password would put one: after the
// host when nothing before it has an @, a second before the host, or, after
// a user name and password, one in the database's name, in a parameter's
// name or after a #. Where the URL has no user name, an @ in a parameter,
// as in user=trueup@EXAMPLE.COM, must be percent-encoded too. The PostgreSQL
// store checks its URL with it too, so that the two agree. The message never
// repeats the URL.
func PostgresURLProblem(raw string) string {
	_, rest, _ := strings.Cut(raw, "://")
	authority, after := rest, ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority, after = rest[:i], rest[i:]
	}
	misread := false
	switch strings.Count(authority, "@") {
	case 0:
		misread = strings.Contains(after, "@")
	case 1:
		after, fragment, _ := strings.Cut(after, "#")
		database, query, _ := strings.Cut(after, "?")
		misread = strings.Contains(database, "@") || strings.Contains(fragment, "@")
		for param := range strings.SplitSeq(query, "&") {
			name, _, _ := strings.Cut(param, "=")
			misread = misread || strings.Contains(name, "@")
		}
	default:
		misread = true
	}
	if misread {
		return "has an @ that libpq could read as part of the host, the database's name or a parameter, so that part of a password would show: percent-encode special characters in the password, such as @ as %40, / as %2F, ? as %3F and # as %23, and any @ after the host as %40"
	}
	return ""
}

// SQLitePath returns the file that a sqlite database URL names, or what is
// wrong with the URL. The URL gives the file's absolute path, as in
// sqlite:///var/lib/trueup/netbox-trueup-ai.db or sqlite:/var/lib/..., and on
// Windows sqlite:///C:/ProgramData/..., with special characters
// percent-encoded. It can't name a host or user, or have a query or
// fragment: TrueUp sets SQLite's options itself. The SQLite store finds its
// file with it too, so that the two agree. Messages never repeat the URL.
func SQLitePath(raw string) (path, problem string) {
	const absolute = "must give the database file's absolute path, as in sqlite:///var/lib/netbox-trueup-ai/netbox-trueup-ai.db"
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme != "sqlite":
		return "", "must be a sqlite URL, such as sqlite:///var/lib/netbox-trueup-ai/netbox-trueup-ai.db"
	case u.User != nil || u.Host != "":
		return "", "must not name a host or user: " + absolute
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "", "must not have a query or fragment: TrueUp sets SQLite's options itself"
	case u.Opaque != "" || u.Path == "":
		return "", absolute
	case strings.HasSuffix(u.Path, "/"):
		return "", "must name a file, not a directory: " + absolute
	case strings.ContainsRune(u.Path, 0):
		return "", "must not contain a NUL byte"
	}
	p := u.Path
	// sqlite:///C:/x.db has the path /C:/x.db, which Windows reads as C:/x.db.
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		return "", absolute
	}
	return filepath.Clean(p), ""
}

// webListen checks the address the web UI listens on.
func (ld *loader) webListen(r resolved) string {
	if problem := WebListenProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return defaultWebListen
	}
	return r.str
}

// WebListenProblem returns what is wrong with a web listen address, or "" if
// nothing is. The web server checks its address with it too, so that the two
// agree.
func WebListenProblem(raw string) string {
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return "must be a host and port, such as 127.0.0.1:8080"
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "must have a port from 1 to 65535"
	}
	if host != "" && !validListenHost(host) {
		return "must name a host, such as 127.0.0.1, localhost or 0.0.0.0"
	}
	return ""
}

// validListenHost reports whether host is an IP address, an IPv6 address with
// a zone, or a host name.
func validListenHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	if i := strings.LastIndexByte(host, '%'); i > 0 && net.ParseIP(host[:i]) != nil {
		return true
	}
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for i, c := range label {
			ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
			if !ok || c == '-' && (i == 0 || i == len(label)-1) {
				return false
			}
		}
	}
	return true
}

// webBaseURL checks the URL the web UI is reached at, and warns when the UI
// would be served over plain HTTP on a network.
func (ld *loader) webBaseURL(r resolved) string {
	base := ""
	if r.str != "" {
		if problem := WebBaseURLProblem(r.str); problem != "" {
			ld.problem(r.key, r.where, problem)
			return ""
		}
		u, err := url.Parse(r.str)
		if err != nil {
			ld.problem(r.key, r.where, "must be an https or http URL, such as https://trueup.example.com")
			return ""
		}
		u.Scheme = strings.ToLower(u.Scheme)
		base = strings.TrimRight(u.String(), "/")
		if u.Scheme == "http" && !isLoopback(u.Hostname()) {
			ld.warn(r.key, fmt.Sprintf("web.base_url uses http, so the web UI and its cookies cross the network to %s unencrypted: use https", u.Host))
		}
	}
	return base
}

// WebBaseURLProblem returns what is wrong with a web base URL, or "" if
// nothing is. The URL is used for redirects, cookies and, later, OIDC and
// SAML callbacks, so it must be absolute and free of anything that could
// redirect elsewhere or carry a secret.
func WebBaseURLProblem(raw string) string {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Opaque != "" || u.Hostname() == "" || !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http"):
		return "must be an https or http URL, such as https://trueup.example.com"
	case u.User != nil:
		return "must not contain a user name or password"
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		return "must not have a query or fragment"
	case strings.ContainsFunc(raw, func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }):
		return "must not contain white space or control characters"
	case strings.Contains(u.Path, "//"):
		return "must not contain // in its path"
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return "must not contain . or .. as a path segment"
		}
	}
	return ""
}

// webTheme checks the default web UI theme.
func (ld *loader) webTheme(r resolved) string {
	switch theme := strings.ToLower(r.str); theme {
	case ThemeLight, ThemeDark, ThemeNetBox:
		return theme
	default:
		ld.problem(r.key, r.where, fmt.Sprintf("unknown theme %q: use light, dark or netbox", r.str))
		return defaultWebTheme
	}
}

// cookieName checks auth.session.cookie_name.
func (ld *loader) cookieName(r resolved) string {
	if problem := CookieNameProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return defaultAuthSessionCookieName
	}
	return r.str
}

// CookieNameProblem returns what is wrong with a cookie name, or "" if
// nothing is. A cookie name must be an RFC 6265 token, short, and not the
// name of another cookie TrueUp sets.
func CookieNameProblem(raw string) string {
	switch {
	case raw == "":
		return "must not be empty"
	case len(raw) > 64:
		return "must be at most 64 characters"
	case raw == "trueup_theme":
		return "must not be trueup_theme, which the theme uses"
	case raw == "trueup_oidc_state":
		return "must not be trueup_oidc_state, which OpenID Connect sign-in uses"
	}
	for i := 0; i < len(raw); i++ {
		if !isCookieTokenByte(raw[i]) {
			return fmt.Sprintf("must be a cookie name: only letters, digits and the characters !#$%%&'*+-.^_`|~ (RFC 6265), and %q is not one", raw[i])
		}
	}
	return ""
}

// isCookieTokenByte reports whether c is a token byte in RFC 6265.
func isCookieTokenByte(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
}

// tlsMinVersion checks web.tls.min_version.
func (ld *loader) tlsMinVersion(r resolved) string {
	switch r.str {
	case "1.2", "1.3":
		return r.str
	default:
		ld.problem(r.key, r.where, fmt.Sprintf("unknown TLS version %q: use 1.2 or 1.3", r.str))
		return defaultWebTLSMinVersion
	}
}

// trustedProxies parses web.trusted_proxies into masked prefixes.
func (ld *loader) trustedProxies(r resolved) []netip.Prefix {
	if len(r.list) == 0 {
		return nil
	}
	out := make([]netip.Prefix, 0, len(r.list))
	for i, raw := range r.list {
		key := fmt.Sprintf("%s[%d]", r.key, i)
		p, problem := TrustedProxyPrefix(raw)
		if problem != "" {
			ld.problem(key, r.where, problem)
			continue
		}
		out = append(out, p)
		if p.Bits() == 0 {
			ld.warn(key, fmt.Sprintf("%s trusts every address as a proxy: forwarded headers can be forged by any client that can reach TrueUp", raw))
		}
	}
	return out
}

// TrustedProxyPrefix parses a CIDR for web.trusted_proxies, returning the
// masked prefix or what is wrong with the value.
func TrustedProxyPrefix(raw string) (netip.Prefix, string) {
	p, err := netip.ParsePrefix(raw)
	if err != nil {
		if _, ipErr := netip.ParseAddr(raw); ipErr == nil {
			return netip.Prefix{}, "must be a CIDR, such as 10.0.0.0/8 or 2001:db8::/32: for a single address, use /32 or /128"
		}
		return netip.Prefix{}, "must be an IPv4 or IPv6 CIDR, such as 10.0.0.0/8 or 2001:db8::/32"
	}
	if p.Addr().Is4In6() {
		return netip.Prefix{}, "must be an IPv4 CIDR, not an IPv4-mapped IPv6 one"
	}
	if p.Addr().Zone() != "" {
		return netip.Prefix{}, "must not have a zone"
	}
	return p.Masked(), ""
}

// validateWebTLS checks the TLS settings together, after every setting has
// been applied: the certificate and key pair, the client CA, and the
// warnings that depend on more than one setting.
func (ld *loader) validateWebTLS(st *Settings) {
	tlsCfg := &st.Web.TLS
	enabledTainted := ld.tainted["web.tls.enabled"]
	certTainted := ld.tainted["web.tls.cert_file"]
	keyTainted := ld.tainted["web.tls.key_file"]
	caTainted := ld.tainted["web.tls.client_ca_file"]

	certR := ld.resolved["web.tls.cert_file"]
	keyR := ld.resolved["web.tls.key_file"]
	caR := ld.resolved["web.tls.client_ca_file"]

	// Validate the certificate file's PEM blocks.
	var certPEM []byte
	if !certTainted && certR.str != "" && certR.data != nil {
		if certs := ld.pemCertificates(certR.key, certR.where, certR.str, "a certificate file", certR.data); certs != nil {
			certPEM = certR.data
		}
	}
	// Validate the client CA file.
	if !caTainted && caR.str != "" && caR.data != nil {
		tlsCfg.ClientCAs = ld.pemCertificates(caR.key, caR.where, caR.str, "a client CA file", caR.data)
	}
	// Check the certificate and key match.
	if certPEM != nil && !keyTainted && keyR.str != "" && keyR.data != nil {
		cert, err := tls.X509KeyPair(certPEM, keyR.data)
		if err != nil {
			ld.problem(keyR.key, keyR.where, fmt.Sprintf("key file %s doesn't match certificate file %s: %v", keyR.str, certR.str, err))
		} else {
			tlsCfg.Cert = &cert
		}
	}

	// The certificate and key must be set together.
	if !certTainted && !keyTainted {
		switch {
		case tlsCfg.CertFile != "" && tlsCfg.KeyFile == "":
			ld.problem("web.tls.key_file", certR.where, "is required when web.tls.cert_file is set")
		case tlsCfg.CertFile == "" && tlsCfg.KeyFile != "":
			ld.problem("web.tls.cert_file", keyR.where, "is required when web.tls.key_file is set")
		}
	}
	// web.tls.enabled requires both the certificate and the key.
	if !enabledTainted && tlsCfg.Enabled && !certTainted && !keyTainted && tlsCfg.CertFile == "" && tlsCfg.KeyFile == "" {
		where := ld.resolved["web.tls.enabled"].where
		ld.problem("web.tls.cert_file", where, "is required when web.tls.enabled is true")
		ld.problem("web.tls.key_file", where, "is required when web.tls.enabled is true")
	}
	// Setting the certificate and key while TLS is off has no effect.
	if !enabledTainted && !tlsCfg.Enabled && tlsCfg.CertFile != "" && tlsCfg.KeyFile != "" {
		ld.warn("web.tls.cert_file", "web.tls.cert_file and web.tls.key_file have no effect while web.tls.enabled is off")
	}
	// mTLS needs the HTTPS listener.
	if !caTainted && tlsCfg.ClientCAFile != "" && !enabledTainted && !tlsCfg.Enabled {
		ld.problem("web.tls.client_ca_file", caR.where, "requires web.tls.enabled: mTLS needs the HTTPS listener")
	}
	// Warnings about the base URL and the listen address.
	if !enabledTainted {
		if tlsCfg.Enabled && !strings.HasPrefix(strings.ToLower(st.Web.BaseURL), "https://") {
			ld.warn("web.tls.enabled", "web.tls.enabled is on but web.base_url isn't https: redirects and callbacks won't use https")
		}
		if !tlsCfg.Enabled {
			if host, _, err := net.SplitHostPort(st.Web.Listen); err == nil && !isLoopback(host) && !strings.HasPrefix(strings.ToLower(st.Web.BaseURL), "https://") {
				ld.warn("web.listen", "web.listen is not loopback and web.base_url isn't https: the web UI is served over plain HTTP until TLS is configured")
			}
		}
	}
}

// validateAuth checks the auth settings together, after every setting has
// been applied: a session that expires when idle before its absolute limit
// could never reach it, so the idle timeout must not exceed the absolute one;
// and OpenID Connect's required settings and callback URL.
func (ld *loader) validateAuth(st *Settings) {
	idleTainted := ld.tainted["auth.session.idle_timeout"]
	absTainted := ld.tainted["auth.session.absolute_timeout"]
	if !idleTainted && !absTainted && st.Auth.Session.IdleTimeout > st.Auth.Session.AbsoluteTimeout {
		r := ld.resolved["auth.session.idle_timeout"]
		ld.problem("auth.session.idle_timeout", r.where, fmt.Sprintf("must not exceed auth.session.absolute_timeout (%s): an idle session would expire before the session's absolute limit", shortDuration(st.Auth.Session.AbsoluteTimeout)))
	}
	ld.validateOIDC(st)
}

// validateOIDC checks the OpenID Connect settings together, after every
// setting has been applied: what is required when it is enabled, and that
// the redirect URL is web.base_url plus the callback path.
func (ld *loader) validateOIDC(st *Settings) {
	oidc := &st.Auth.OIDC
	enabledTainted := ld.tainted["auth.oidc.enabled"]
	issuerTainted := ld.tainted["auth.oidc.issuer"]
	clientIDTainted := ld.tainted["auth.oidc.client_id"]
	secretTainted := ld.tainted["auth.oidc.client_secret"]
	baseTainted := ld.tainted["web.base_url"]
	redirectTainted := ld.tainted["auth.oidc.redirect_url"]

	// Whether a setting was given at all, rather than whether it passed
	// validation: an invalid value has its own problem already.
	issuerSet := ld.resolved["auth.oidc.issuer"].str != ""
	clientIDSet := ld.resolved["auth.oidc.client_id"].str != ""
	secretSet := ld.resolved["auth.oidc.client_secret"].str != ""
	baseSet := ld.resolved["web.base_url"].str != ""
	baseValid := !baseTainted && st.Web.BaseURL != ""

	baseReported := false
	if !enabledTainted && oidc.Enabled {
		where := ld.resolved["auth.oidc.enabled"].where
		if !issuerTainted && !issuerSet {
			ld.problem("auth.oidc.issuer", where, "is required when auth.oidc.enabled is true")
		}
		if !clientIDTainted && !clientIDSet {
			ld.problem("auth.oidc.client_id", where, "is required when auth.oidc.enabled is true")
		}
		if !secretTainted && !secretSet {
			ld.problem("auth.oidc.client_secret", where, "is required when auth.oidc.enabled is true")
		}
		if !baseTainted && !baseSet {
			ld.problem("web.base_url", where, "is required when auth.oidc.enabled is true")
			baseReported = true
		}
	}
	if !redirectTainted && oidc.RedirectURL != "" {
		r := ld.resolved["auth.oidc.redirect_url"]
		switch {
		case !baseSet:
			if !baseReported {
				ld.problem("web.base_url", r.where, "is required when auth.oidc.redirect_url is set")
			}
		case baseValid:
			if problem := oidcRedirectMatchProblem(st.Web.BaseURL, oidc.RedirectURL); problem != "" {
				ld.problem("auth.oidc.redirect_url", r.where, problem)
			}
		}
	}
}

// oidcIssuer checks auth.oidc.issuer.
func (ld *loader) oidcIssuer(r resolved) string {
	if r.str == "" {
		return ""
	}
	if problem := OIDCIssuerProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return ""
	}
	u, _ := url.Parse(r.str) // OIDCIssuerProblem parsed it
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme == "http" {
		ld.warn(r.key, fmt.Sprintf("auth.oidc.issuer uses http on %s: the client secret and tokens cross the network unencrypted; use https", u.Host))
	}
	return u.String()
}

// OIDCIssuerProblem returns what is wrong with an OpenID Connect issuer URL,
// or "" if nothing is. The issuer must be an https URL, or http on this
// machine for tests, with no user name, query or fragment.
func OIDCIssuerProblem(raw string) string {
	u, err := url.Parse(raw)
	scheme := strings.ToLower(u.Scheme)
	switch {
	case err != nil || u.Opaque != "" || u.Hostname() == "" || (scheme != "https" && scheme != "http"):
		return "must be an https URL, such as https://idp.example.com"
	case scheme == "http" && !isLoopback(u.Hostname()):
		return "must use https: http is allowed only on this machine"
	case u.User != nil:
		return "must not contain a user name or password"
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		return "must not have a query or fragment"
	case strings.ContainsFunc(raw, func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }):
		return "must not contain white space or control characters"
	}
	return ""
}

// oidcClientID checks auth.oidc.client_id.
func (ld *loader) oidcClientID(r resolved) string {
	if r.str == "" {
		return ""
	}
	if problem := OIDCClientIDProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return ""
	}
	return r.str
}

// OIDCClientIDProblem returns what is wrong with an OpenID Connect client
// ID, or "" if nothing is.
func OIDCClientIDProblem(raw string) string {
	switch {
	case len(raw) > 512:
		return "must be at most 512 characters"
	case strings.ContainsFunc(raw, func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }):
		return "must not contain white space or control characters"
	}
	return ""
}

// oidcClientSecret checks auth.oidc.client_secret.
func (ld *loader) oidcClientSecret(r resolved) Secret {
	if r.str == "" {
		return Secret{}
	}
	if problem := OIDCClientSecretProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return Secret{}
	}
	return NewSecret(r.str)
}

// OIDCClientSecretProblem returns what is wrong with an OpenID Connect
// client secret, or "" if nothing is. The message never repeats the secret.
func OIDCClientSecretProblem(raw string) string {
	switch {
	case len(raw) > 4096:
		return "must be at most 4096 bytes"
	case strings.ContainsFunc(raw, unicode.IsControl):
		return "must not contain control characters"
	}
	return ""
}

// oidcScopes checks auth.oidc.scopes: each scope is one word, and openid is
// required.
func (ld *loader) oidcScopes(r resolved) []string {
	scopes := make([]string, 0, len(r.list))
	seen := map[string]bool{}
	hasOpenID := false
	for i, s := range r.list {
		if problem := OIDCScopeProblem(s); problem != "" {
			ld.problem(fmt.Sprintf("%s[%d]", r.key, i), r.where, problem)
			continue
		}
		if s == "openid" {
			hasOpenID = true
		}
		if !seen[s] {
			seen[s] = true
			scopes = append(scopes, s)
		}
	}
	if !hasOpenID {
		ld.problem(r.key, r.where, "must include openid")
	}
	return scopes
}

// OIDCScopeProblem returns what is wrong with one OpenID Connect scope, or
// "" if nothing is.
func OIDCScopeProblem(raw string) string {
	switch {
	case raw == "":
		return "must not be empty"
	case len(raw) > 128:
		return "must be at most 128 characters"
	case strings.ContainsFunc(raw, func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }):
		return "must be one word, with no white space or control characters"
	}
	return ""
}

// oidcGroupsClaim checks auth.oidc.groups_claim.
func (ld *loader) oidcGroupsClaim(r resolved) string {
	if r.str == "" {
		return defaultAuthOIDCGroupsClaim
	}
	if problem := OIDCGroupsClaimProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return defaultAuthOIDCGroupsClaim
	}
	return r.str
}

// OIDCGroupsClaimProblem returns what is wrong with the name of the ID token
// claim that lists groups, or "" if nothing is.
func OIDCGroupsClaimProblem(raw string) string {
	switch {
	case len(raw) > maxAuthOIDCGroupsClaim:
		return fmt.Sprintf("must be at most %d characters", maxAuthOIDCGroupsClaim)
	case strings.ContainsFunc(raw, func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }):
		return "must not contain white space or control characters"
	}
	return ""
}

// oidcRedirectURL checks auth.oidc.redirect_url.
func (ld *loader) oidcRedirectURL(r resolved) string {
	if r.str == "" {
		return ""
	}
	if problem := OIDCRedirectURLProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return ""
	}
	return r.str
}

// OIDCRedirectURLProblem returns what is wrong with an OpenID Connect
// redirect URL, or "" if nothing is.
func OIDCRedirectURLProblem(raw string) string {
	u, err := url.Parse(raw)
	scheme := strings.ToLower(u.Scheme)
	switch {
	case err != nil || u.Opaque != "" || u.Hostname() == "" || (scheme != "https" && scheme != "http"):
		return "must be an https or http URL, such as https://trueup.example.com/auth/oidc/callback"
	case u.User != nil:
		return "must not contain a user name or password"
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		return "must not have a query or fragment"
	case strings.ContainsFunc(raw, func(c rune) bool { return unicode.IsControl(c) || unicode.IsSpace(c) }):
		return "must not contain white space or control characters"
	}
	return ""
}

// oidcRedirectMatchProblem checks that redirectURL is baseURL plus
// /auth/oidc/callback, so that the callback route exists and the session
// cookie is set on the host people reach TrueUp at.
func oidcRedirectMatchProblem(baseURL, redirectURL string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	redirect, err := url.Parse(redirectURL)
	if err != nil {
		return ""
	}
	wantPath := strings.TrimRight(base.Path, "/") + "/auth/oidc/callback"
	switch {
	case !strings.EqualFold(base.Scheme, redirect.Scheme) || !strings.EqualFold(base.Host, redirect.Host):
		return fmt.Sprintf("must be on the same scheme and host as web.base_url (%s://%s)", base.Scheme, base.Host)
	case redirect.Path != wantPath:
		return fmt.Sprintf("must have the path %s, as in %s", wantPath, strings.TrimRight(baseURL, "/")+"/auth/oidc/callback")
	}
	return ""
}

// netboxURL checks the NetBox URL. Plain http is allowed, with a warning
// unless the host is this machine, because the token would cross the network
// unencrypted.
func (ld *loader) netboxURL(r resolved) string {
	if r.str == "" {
		return ""
	}
	if problem := NetBoxURLProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return ""
	}
	u, _ := url.Parse(r.str) // NetBoxURLProblem parsed it
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		ld.warn(r.key, fmt.Sprintf("netbox.url uses http, so the NetBox token crosses the network to %s unencrypted: use https", u.Host))
	}
	return r.str
}

// NetBoxURLProblem returns what is wrong with a NetBox URL, or "" if
// nothing is. The NetBox client checks its URL with it too, so that the two
// agree. The message never repeats the URL, which could hold a password.
func NetBoxURLProblem(raw string) string {
	u, err := url.Parse(raw)
	switch {
	case err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "":
		return "must be an https or http URL, such as https://netbox.example.com"
	case u.User != nil:
		return "must not contain a user name or password: set netbox.token instead"
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "must not have a query or fragment"
	}
	return ""
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// netboxToken accepts only printable ASCII without spaces, which every NetBox
// token is made of. That catches what a token file or a paste can carry
// unseen, such as whitespace, a byte-order mark or a zero-width space, which
// NetBox would reject later with no pointer to the file.
//
// NetBox reads a token that starts with nbt_ as a v2 token, nbt_<key>.<token>,
// and refuses one without both parts (TokenAuthentication in
// netbox/netbox/api/authentication.py), so a token cut short on copying is
// caught here too.
func (ld *loader) netboxToken(r resolved) Secret {
	if problem := NetBoxTokenProblem(r.str); problem != "" {
		ld.problem(r.key, r.where, problem)
		return Secret{}
	}
	return NewSecret(r.str)
}

// NetBoxTokenProblem returns what is wrong with a NetBox token, or "" if
// nothing is. The NetBox client checks its token with it too, so that the
// two agree. The message never repeats the token.
func NetBoxTokenProblem(token string) string {
	if strings.ContainsFunc(token, func(c rune) bool { return c < 0x21 || c > 0x7e }) {
		return "contains characters a token can't, such as whitespace, control characters or a byte-order mark"
	}
	if rest, v2 := strings.CutPrefix(token, "nbt_"); v2 {
		if key, secret, ok := strings.Cut(rest, "."); !ok || key == "" || secret == "" {
			return "starts with nbt_, so it is a v2 token, but isn't in the form nbt_<key>.<token>: check that it was copied whole"
		}
	}
	return ""
}

// caBundle reads the certificates in a PEM file. Every block in it must be a
// certificate. A private key, say, is refused, since it doesn't belong there
// and its file was probably named by mistake; its content is never repeated.
// A block that can't be read, such as one cut short, is refused too, rather
// than quietly trusting only the others: pem.Decode skips such a block
// without a word, so the blocks it finds are counted against the lines that
// begin one.
func (ld *loader) caBundle(r resolved) []*x509.Certificate {
	return ld.pemCertificates(r.key, r.where, r.str, "a CA bundle", r.data)
}

// pemCertificates reads the certificates in a PEM file, reporting problems
// with key and where. what names the file's kind in messages, such as "a CA
// bundle". Every block must be a certificate, at least one, and no block may
// be truncated.
func (ld *loader) pemCertificates(key, where, path, what string, data []byte) []*x509.Certificate {
	if data == nil {
		return nil
	}
	var certs []*x509.Certificate
	rest := data
	for {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			ld.problem(key, where, fmt.Sprintf("file %s holds a %q block: %s holds only certificates", path, block.Type, what))
			return nil
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			ld.problem(key, where, fmt.Sprintf("certificate %d in file %s can't be read: %v", len(certs)+1, path, err))
			return nil
		}
		certs = append(certs, cert)
	}
	switch {
	case pemBegins(data) != len(certs):
		ld.problem(key, where, fmt.Sprintf("file %s has a PEM block that can't be read, such as one cut short", path))
		return nil
	case len(certs) == 0:
		ld.problem(key, where, fmt.Sprintf("file %s holds no PEM certificates", path))
	}
	return certs
}

// pemBegins counts the lines in data that begin a PEM block.
func pemBegins(data []byte) int {
	n := 0
	for line := range bytes.Lines(data) {
		if bytes.HasPrefix(bytes.TrimLeft(line, " \t"), []byte("-----BEGIN ")) {
			n++
		}
	}
	return n
}

// duration reads a Go duration, such as 30s, between lo and hi. After a
// problem it returns def, so that loading can go on to find the others.
func (ld *loader) duration(r resolved, lo, hi, def time.Duration) time.Duration {
	d, err := time.ParseDuration(r.str)
	if err != nil {
		ld.problem(r.key, r.where, fmt.Sprintf("%q is not a duration: use a number and a unit, such as 30s or 2m", r.str))
		return def
	}
	if d < lo || d > hi {
		ld.problem(r.key, r.where, fmt.Sprintf("%s is out of range: use %s to %s", r.str, shortDuration(lo), shortDuration(hi)))
		return def
	}
	return d
}

// shortDuration writes 10m rather than time.Duration's 10m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// integer reads a whole number between lo and hi.
func (ld *loader) integer(r resolved, lo, hi, def int) int {
	n, err := strconv.Atoi(r.str)
	if errors.Is(err, strconv.ErrRange) {
		ld.problem(r.key, r.where, fmt.Sprintf("%s is out of range: use %d to %d", r.str, lo, hi))
		return def
	}
	if err != nil {
		ld.problem(r.key, r.where, fmt.Sprintf("%q is not a whole number", r.str))
		return def
	}
	if n < lo || n > hi {
		ld.problem(r.key, r.where, fmt.Sprintf("%d is out of range: use %d to %d", n, lo, hi))
		return def
	}
	return n
}

// sizeUnits are the units a size can be given in, in upper case. Only binary
// units are accepted, so that MB can't be read two ways.
var sizeUnits = map[string]int64{"": 1, "B": 1, "KIB": 1 << 10, "MIB": 1 << 20, "GIB": 1 << 30}

var sizePattern = regexp.MustCompile(`^([0-9]+) ?([A-Za-z]*)$`)

// size reads a number of bytes, such as 33554432 or 32MiB, between lo and hi.
func (ld *loader) size(r resolved, lo, hi, def int64) int64 {
	m := sizePattern.FindStringSubmatch(r.str)
	var unit int64
	if m != nil {
		unit = sizeUnits[strings.ToUpper(m[2])]
	}
	if unit == 0 {
		ld.problem(r.key, r.where, fmt.Sprintf("%q is not a size: use a number of bytes, or one with KiB, MiB or GiB, such as 32MiB", r.str))
		return def
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || n > hi/unit || n*unit < lo {
		ld.problem(r.key, r.where, fmt.Sprintf("%s is out of range: use %s to %s", r.str, formatSize(lo), formatSize(hi)))
		return def
	}
	return n * unit
}

// formatSize writes a size in the largest binary unit that divides it.
func formatSize(n int64) string {
	for _, u := range []struct {
		name string
		size int64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
		if n >= u.size && n%u.size == 0 {
			return strconv.FormatInt(n/u.size, 10) + u.name
		}
	}
	return strconv.FormatInt(n, 10)
}

// sourceName keeps source names safe to use as directory names, in command
// lines and in changelog messages, and distinct on file systems that ignore
// case. A name can't end in a dot, which Windows strips from file names.
var sourceName = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$`)

// windowsDevice reports whether Windows reserves name, with or without an
// extension, for a device, so that it can't be a directory's name.
func windowsDevice(name string) bool {
	base, _, _ := strings.Cut(name, ".")
	switch base {
	case "con", "prn", "aux", "nul":
		return true
	}
	return len(base) == 4 && (strings.HasPrefix(base, "com") || strings.HasPrefix(base, "lpt")) &&
		base[3] >= '0' && base[3] <= '9'
}

func (ld *loader) sources(r resolved) []Source {
	seen := map[string]bool{}
	for i, s := range r.sources {
		at := func(field string) string { return fmt.Sprintf("sources[%d].%s", i, field) }

		switch {
		case s.Name == "":
			ld.problem(at("name"), r.where, "is required")
		case !sourceName.MatchString(s.Name):
			ld.problem(at("name"), r.where, fmt.Sprintf("%q must be up to 63 lowercase letters, digits, dots, hyphens and underscores, starting and ending with a letter or digit", s.Name))
		case windowsDevice(s.Name):
			ld.problem(at("name"), r.where, fmt.Sprintf("%q is reserved for a device on Windows", s.Name))
		case seen[s.Name]:
			ld.problem(at("name"), r.where, fmt.Sprintf("%q is the name of another source", s.Name))
		}
		seen[s.Name] = true

		switch s.Kind {
		case "":
			ld.problem(at("kind"), r.where, "is required")
		case SourceKindGit:
		default:
			ld.problem(at("kind"), r.where, fmt.Sprintf("unknown kind %q: use git", s.Kind))
		}

		switch {
		case s.URL == "":
			ld.problem(at("url"), r.where, "is required")
		case s.Kind == SourceKindGit:
			if msg := GitURLProblem(s.URL); msg != "" {
				ld.problem(at("url"), r.where, msg)
			}
		}

		if s.Ref != "" && !validRef(s.Ref) {
			ld.problem(at("ref"), r.where, fmt.Sprintf("%q is not a valid Git branch or tag name", s.Ref))
		}

		switch s.Format {
		case "":
			ld.problem(at("format"), r.where, "is required")
		case FormatDeviceTypeLibrary:
		default:
			ld.problem(at("format"), r.where, fmt.Sprintf("unknown format %q: use devicetype-library", s.Format))
		}

		for _, list := range []struct {
			field    string
			patterns []string
		}{{"include", s.Include}, {"exclude", s.Exclude}} {
			for j, p := range list.patterns {
				if msg := glob.Problem(p); msg != "" {
					ld.problem(fmt.Sprintf("%s[%d]", at(list.field), j), r.where, msg)
				}
			}
		}

		// An unset limit takes its default.
		limit := func(field, value string) resolved {
			return resolved{key: at(field), where: r.where, str: cmp.Or(value, DefaultSourceLimit(field))}
		}
		r.sources[i].Limits = SourceLimits{
			MaxFileSize: ld.size(limit("max_file_size", s.MaxFileSize),
				minSourceMaxFileSize, maxSourceMaxFileSize, defaultSourceMaxFileSize),
			MaxFiles: ld.integer(limit("max_files", s.MaxFiles),
				1, maxSourceMaxFiles, defaultSourceMaxFiles),
			FetchTimeout: ld.duration(limit("fetch_timeout", s.FetchTimeout),
				minSourceFetchTimeout, maxSourceFetchTimeout, defaultSourceFetchTimeout),
			MaxFetchSize: ld.size(limit("max_fetch_size", s.MaxFetchSize),
				minSourceMaxFetchSize, maxSourceMaxFetchSize, defaultSourceMaxFetchSize),
		}
	}
	return r.sources
}

// scpURL matches Git's scp-like syntax, such as git@github.com:org/repo.git.
// Neither the user nor the host may start with a hyphen.
var scpURL = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*@[A-Za-z0-9][A-Za-z0-9.-]*:\S+$`)

// GitURLProblem returns what is wrong with a Git source URL, or "" if nothing
// is. Only https and ssh are allowed (B1 in docs/architecture.md), and
// credentials don't belong in the URL: an https URL can't have a user name,
// which GitHub and GitLab accept as a token, and an ssh URL can name a user
// but not a password. A host or user starting with a hyphen is refused,
// because git and ssh would read it as an option. The Git source kind checks
// its URL with it too, so that the two agree. Messages never repeat the URL,
// which could hold a secret.
func GitURLProblem(raw string) string {
	if !strings.Contains(raw, "://") {
		if scpURL.MatchString(raw) {
			return ""
		}
		return "must be an https or ssh URL, such as https://github.com/netbox-community/devicetype-library.git or git@github.com:netbox-community/devicetype-library.git"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "is not a valid URL"
	}
	switch u.Scheme {
	case "https":
		if u.User != nil {
			return "must not contain a user name or password"
		}
	case "ssh":
		if _, hasPassword := u.User.Password(); hasPassword {
			return "must not contain a password"
		}
	default:
		return "must use https or ssh"
	}
	if u.Hostname() == "" {
		return "must name a host"
	}
	if strings.HasPrefix(u.Hostname(), "-") || strings.HasPrefix(u.User.Username(), "-") {
		return "must not have a host or user name starting with -"
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "must not have a query or fragment, which can carry a token"
	}
	return ""
}

// validRef applies the rules of git check-ref-format that a branch or tag
// name can break, and rejects a leading hyphen, which a command line would
// read as an option.
func validRef(ref string) bool {
	if ref == "@" ||
		strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, ".") ||
		strings.HasSuffix(ref, "/") || strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, ".lock") ||
		strings.Contains(ref, "..") || strings.Contains(ref, "//") || strings.Contains(ref, "/.") ||
		strings.Contains(ref, "@{") {
		return false
	}
	return !strings.ContainsFunc(ref, func(c rune) bool {
		return unicode.IsSpace(c) || unicode.IsControl(c) || strings.ContainsRune(`~^:?*[\`, c)
	})
}
