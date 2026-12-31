// Package config loads TrueUp's declared settings: command-line flags, then
// TRUEUP_ environment variables, then a YAML config file, then defaults
// (ADR 0012). It records which layer each setting came from, so that
// `config show` and, later, the web UI can say so.
package config

import (
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net/netip"
	"strings"
	"time"
)

// Settings are the effective, validated settings.
type Settings struct {
	Log      Log
	DataDir  string // absolute path
	Database Database
	NetBox   NetBox
	Web      Web
	Auth     Auth
	Sources  []Source
}

// Auth configures how people sign in to the web UI (ADR 0047).
type Auth struct {
	// Local is the built-in account store in TrueUp's database.
	Local AuthLocal
	// OIDC configures OpenID Connect sign-in
	// (docs/adr/0046-sign-in-methods-and-proxy-authentication.md).
	OIDC AuthOIDC
	// Session configures web sessions.
	Session AuthSession
	// Password configures what a local account's password must satisfy.
	Password AuthPassword
}

// AuthOIDC configures OpenID Connect sign-in
// (docs/adr/0046-sign-in-methods-and-proxy-authentication.md).
type AuthOIDC struct {
	// Enabled lets people sign in with an OpenID Connect provider.
	Enabled bool
	// Issuer is the provider's issuer URL, which its discovery document
	// and ID tokens must name.
	Issuer string
	// ClientID and ClientSecret identify TrueUp to the provider.
	ClientID     string
	ClientSecret Secret
	// Scopes are the scopes requested; they must include openid.
	Scopes []string
	// GroupsClaim is the ID token claim that lists the user's groups.
	GroupsClaim string
	// RedirectURL is the callback URL registered with the provider, or ""
	// for web.base_url plus /auth/oidc/callback.
	RedirectURL string
}

// RedirectURLFor returns the callback URL to register with the provider:
// RedirectURL when set, otherwise baseURL plus /auth/oidc/callback.
func (o AuthOIDC) RedirectURLFor(baseURL string) string {
	if o.RedirectURL != "" {
		return o.RedirectURL
	}
	return strings.TrimRight(baseURL, "/") + "/auth/oidc/callback"
}

// AuthLocal configures TrueUp's built-in accounts.
type AuthLocal struct {
	// Enabled lets `user create` and `user passwd` manage accounts and lets
	// people sign in to the web UI with a username and password. Off, `serve`
	// refuses to start with no other sign-in method.
	Enabled bool
}

// AuthSession configures web sessions.
type AuthSession struct {
	// IdleTimeout is how long a session may go unused before it expires. An
	// active session is extended up to AbsoluteTimeout.
	IdleTimeout time.Duration
	// AbsoluteTimeout is how long a session lives however active it is;
	// signing in again starts a new session.
	AbsoluteTimeout time.Duration
	// CookieName is the name of the session cookie.
	CookieName string
}

// AuthPassword configures local account passwords.
type AuthPassword struct {
	// MinLength is the fewest characters a password may have.
	MinLength int
}

// Log configures logging.
type Log struct {
	Level  slog.Level
	Format LogFormat
}

// LogFormat is how log records are written.
type LogFormat string

// Log formats.
const (
	LogText LogFormat = "text" // for people at a terminal
	LogJSON LogFormat = "json" // for log pipelines
)

// Database configures TrueUp's own database.
type Database struct {
	// URL is empty for a SQLite database in the data directory.
	URL Secret
}

// NetBox configures the connection to NetBox.
type NetBox struct {
	URL   string
	Token Secret
	// CABundle is the PEM file named by netbox.ca_bundle, or empty, and
	// CACerts the certificates read from it, to trust as well as the
	// system's.
	CABundle string
	CACerts  []*x509.Certificate
	// Timeout limits each request, reading the answer included.
	Timeout time.Duration
	// MaxRequests is how many requests may be in flight at once.
	MaxRequests int
	// Retries is how many more times a failed read is tried.
	Retries int
	// MaxResponseSize is the most bytes TrueUp reads of one answer.
	MaxResponseSize int64
	// Branching says TrueUp may read and write NetBox's branches, through
	// netbox-branching. Off, every run reads and writes main.
	Branching bool
	// ProtectMain keeps runs out of main while Branching is on. It has no
	// effect with Branching off (docs/adr/0033-runs-against-main-or-a-chosen-branch.md).
	ProtectMain bool
	// ManageBranches lets TrueUp create branches, with `netbox branches
	// create`, while Branching is on: branch management, apart from using
	// branches (docs/adr/0042-follow-a-runs-branch-and-create-branches.md).
	// It has no effect with Branching off.
	ManageBranches bool
}

// Web configures the web UI server.
type Web struct {
	// Listen is the address the HTTP server listens on, such as
	// 127.0.0.1:8080.
	Listen string
	// BaseURL is the URL the UI is reached at, such as
	// https://trueup.example.com, or empty when it isn't set. It is used
	// for redirects, cookies and, later, OIDC and SAML callbacks.
	BaseURL string
	// ReadTimeout limits reading a request, headers and body included.
	ReadTimeout time.Duration
	// WriteTimeout limits writing a response.
	WriteTimeout time.Duration
	// IdleTimeout limits how long an idle keep-alive connection stays open.
	IdleTimeout time.Duration
	// MaxRequestSize is the most bytes TrueUp reads of a request body.
	MaxRequestSize int64
	// Theme is the default theme for users without a preference: light,
	// dark or netbox.
	Theme string
	// TLS configures the HTTPS listener.
	TLS WebTLS
	// TrustedProxies are the CIDRs of reverse proxies whose
	// X-Forwarded-For and X-Forwarded-Proto headers are trusted.
	TrustedProxies []netip.Prefix
}

// WebTLS configures the web UI's HTTPS listener.
type WebTLS struct {
	// Enabled serves HTTPS directly on web.listen. Off, the UI is served
	// over plain HTTP for an upstream reverse proxy.
	Enabled bool
	// CertFile is the PEM file of the certificate chain, leaf first.
	CertFile string
	// KeyFile is the PEM file of the private key for CertFile.
	KeyFile string
	// ClientCAFile is the PEM file of CA certificates that client
	// certificates must chain to, for mTLS, or empty.
	ClientCAFile string
	// MinVersion is the lowest TLS version accepted: "1.2" or "1.3".
	MinVersion string
	// Cert is the parsed certificate chain from CertFile and KeyFile, or
	// nil when TLS isn't configured.
	Cert *tls.Certificate
	// ClientCAs are the certificates read from ClientCAFile.
	ClientCAs []*x509.Certificate
}

// Web themes.
const (
	ThemeLight  = "light"
	ThemeDark   = "dark"
	ThemeNetBox = "netbox"
)

// Source is where definitions come from.
type Source struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	URL     string   `json:"url"`
	Ref     string   `json:"ref"` // empty for the repository's default branch
	Format  string   `json:"format"`
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
	// The source's limits as given, such as "1MiB" or "15m", or empty when
	// not set, so that the default (DefaultSourceLimit) applies. Limits
	// holds them read.
	MaxFileSize  string `json:"max_file_size"`
	MaxFiles     string `json:"max_files"`
	FetchTimeout string `json:"fetch_timeout"`
	MaxFetchSize string `json:"max_fetch_size"`
	// Limits is set in Settings.Sources, once the limits above have been
	// checked. It is zero in the sources that Entries returns.
	Limits SourceLimits `json:"-"`
}

// SourceLimits bound what fetching and reading a source may cost.
type SourceLimits struct {
	// MaxFileSize is the most bytes a file may hold. Larger files are
	// skipped, and a Git fetch doesn't download them.
	MaxFileSize int64
	// MaxFiles is the most files the source may hold once its include and
	// exclude patterns apply.
	MaxFiles int
	// FetchTimeout limits one fetch of the source.
	FetchTimeout time.Duration
	// MaxFetchSize is the most bytes one fetch may write to disk.
	MaxFetchSize int64
}

// Source kinds and formats that milestone 1 supports.
const (
	SourceKindGit           = "git"
	FormatDeviceTypeLibrary = "devicetype-library"
)

// Origin is the layer a setting's value came from.
type Origin int

// Origins, lowest precedence first. Runtime settings stored in the database
// will slot in between OriginDefault and OriginFile (ADR 0012).
const (
	OriginDefault Origin = iota
	OriginFile
	OriginEnv
	OriginFlag
)

func (o Origin) String() string {
	switch o {
	case OriginDefault:
		return "default"
	case OriginFile:
		return "file"
	case OriginEnv:
		return "env"
	case OriginFlag:
		return "flag"
	default:
		return "unknown"
	}
}

// Declared reports whether the value was declared in a flag, the environment
// or the config file. A declared runtime setting is read-only in the UI.
func (o Origin) Declared() bool {
	return o >= OriginFile
}

// Config is the result of Load.
type Config struct {
	Settings Settings
	// File is the config file that was read.
	File File
	// Warnings are problems that don't stop TrueUp from running. Log them
	// once logging is set up.
	Warnings []Warning

	entries []Entry
}

// File says which config file was read, and why.
type File struct {
	Path   string // empty if no file was read
	Origin Origin // OriginFlag for --config, OriginEnv for TRUEUP_CONFIG, otherwise OriginDefault
}

// Warning is a problem with the configuration that doesn't stop TrueUp.
type Warning struct {
	Key     string
	Message string
}

// Entry is one setting as `config show` displays it.
type Entry struct {
	Key string
	// Value is a string, or []Source for sources. A secret's value is
	// "[redacted]" when it is set, and empty when it isn't.
	Value  any
	Secret bool
	Origin Origin
	// Name is how the winning layer named the setting: a flag such as
	// "--log-level", an environment variable such as "TRUEUP_LOG_LEVEL", or
	// the key in the config file. It is empty for defaults.
	Name string
	// File is the path a secret was read from, when it was given by its
	// _file companion.
	File string
}

// Entries returns every setting in a fixed order, with secrets redacted.
// Changing what it returns changes nothing else.
func (c *Config) Entries() []Entry {
	out := make([]Entry, len(c.entries))
	for i, e := range c.entries {
		if sources, ok := e.Value.([]Source); ok {
			e.Value = cloneSources(sources)
		}
		out[i] = e
	}
	return out
}
