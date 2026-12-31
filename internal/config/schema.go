package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"
)

// EnvPrefix starts the name of every environment variable TrueUp reads.
const EnvPrefix = "TRUEUP_"

// EnvConfigFile and FlagConfig name the config file to read. They aren't
// settings themselves: they say where settings come from.
const (
	EnvConfigFile = EnvPrefix + "CONFIG"
	FlagConfig    = "config"
)

// fileSuffix ends the key of a secret's companion setting, which names a
// file to read the secret from.
const fileSuffix = "_file"

// kind is how a setting's value is written.
type kind int

const (
	kindString  kind = iota
	kindPath         // a file system path, made absolute when it is loaded
	kindFile         // a path, like kindPath, to a file that is read when settings load
	kindScalar       // a string, or in the config file a number, which is read as its decimal text
	kindBool         // true or false, in any case; in the config file, a YAML boolean too
	kindSources      // the list of sources
	kindList         // a list of strings: a YAML list in the file, comma-separated elsewhere
)

// setting describes one declared setting.
type setting struct {
	key    string // snake_case key path, such as "netbox.url"
	kind   kind
	secret bool   // never displayed, and has a key+"_file" companion
	flag   bool   // can be set on the command line; for a secret, only through its _file companion
	def    string // default value
	usage  string // help text for the flag
	// apply validates the resolved value and stores it in Settings.
	apply func(ld *loader, st *Settings, r resolved)
}

// NetBox client defaults and limits. The client's defaults for options left
// at zero match these, apart from retries, which a test in internal/netbox
// checks.
const (
	defaultNetBoxTimeout     = 30 * time.Second
	minNetBoxTimeout         = time.Second
	maxNetBoxTimeout         = 10 * time.Minute
	defaultNetBoxMaxRequests = 4
	maxNetBoxMaxRequests     = 32
	defaultNetBoxRetries     = 3
	maxNetBoxRetries         = 10
	defaultNetBoxMaxResponse = 32 << 20 // 32 MiB
	minNetBoxMaxResponse     = 1 << 20  // 1 MiB
	maxNetBoxMaxResponse     = 1 << 30  // 1 GiB
)

// Web server defaults and bounds (docs/configuration.md).
const (
	defaultWebListen         = "127.0.0.1:8080"
	defaultWebReadTimeout    = 15 * time.Second
	minWebReadTimeout        = time.Second
	maxWebReadTimeout        = 5 * time.Minute
	defaultWebWriteTimeout   = 30 * time.Second
	minWebWriteTimeout       = time.Second
	maxWebWriteTimeout       = 5 * time.Minute
	defaultWebIdleTimeout    = 60 * time.Second
	minWebIdleTimeout        = time.Second
	maxWebIdleTimeout        = 10 * time.Minute
	defaultWebMaxRequestSize = 1 << 20 // 1 MiB
	minWebMaxRequestSize     = 1 << 10 // 1 KiB
	maxWebMaxRequestSize     = 16 << 20
	defaultWebTheme          = ThemeNetBox
	defaultWebTLSMinVersion  = "1.2"
)

// Auth defaults and bounds (docs/adr/0047-sessions-and-openid-connect-library.md).
const (
	defaultAuthSessionIdleTimeout     = 12 * time.Hour
	minAuthSessionIdleTimeout         = 5 * time.Minute
	maxAuthSessionIdleTimeout         = 7 * 24 * time.Hour
	defaultAuthSessionAbsoluteTimeout = 7 * 24 * time.Hour
	minAuthSessionAbsoluteTimeout     = time.Hour
	maxAuthSessionAbsoluteTimeout     = 30 * 24 * time.Hour
	defaultAuthSessionCookieName      = "trueup_session"
	defaultAuthPasswordMinLength      = 12
	minAuthPasswordMinLength          = 8
	maxAuthPasswordMinLength          = 128
	// defaultAuthOIDCScopes is comma-separated because kindList defaults
	// are split on commas, as the environment and flags give them.
	defaultAuthOIDCScopes      = "openid,profile,email"
	defaultAuthOIDCGroupsClaim = "groups"
	maxAuthOIDCGroupsClaim     = 128
)

// Defaults and bounds of each source's limits (docs/configuration.md).
// devicetype-library's largest YAML file is 19 KB, and the library has
// about 17,600 files.
const (
	defaultSourceMaxFileSize  = 1 << 20 // 1 MiB
	minSourceMaxFileSize      = 1 << 10 // 1 KiB
	maxSourceMaxFileSize      = 64 << 20
	defaultSourceMaxFiles     = 50000
	maxSourceMaxFiles         = 1000000
	defaultSourceFetchTimeout = 15 * time.Minute
	minSourceFetchTimeout     = 10 * time.Second
	maxSourceFetchTimeout     = 2 * time.Hour
	defaultSourceMaxFetchSize = 2 << 30 // 2 GiB
	minSourceMaxFetchSize     = 16 << 20
	maxSourceMaxFetchSize     = 64 << 30
)

// sourceLimitDefaults are the defaults of a source's limits, by field.
var sourceLimitDefaults = map[string]string{
	"max_file_size":  formatSize(defaultSourceMaxFileSize),
	"max_files":      strconv.Itoa(defaultSourceMaxFiles),
	"fetch_timeout":  shortDuration(defaultSourceFetchTimeout),
	"max_fetch_size": formatSize(defaultSourceMaxFetchSize),
}

// DefaultSourceLimit returns the default of a source's limit field, such as
// max_files, as text, or "" for a field that isn't a limit.
func DefaultSourceLimit(field string) string {
	return sourceLimitDefaults[field]
}

// settings lists every setting, in the order `config show` prints them.
// Environment variable and flag names are derived from the keys, and a test
// checks that no two settings share one.
var settings = []setting{
	{
		key: "log.level", kind: kindString, flag: true, def: "info",
		usage: "lowest level to log: debug, info, warn or error",
		apply: func(ld *loader, st *Settings, r resolved) { st.Log.Level = ld.logLevel(r) },
	},
	{
		key: "log.format", kind: kindString, flag: true, def: string(LogText),
		usage: "log format: text or json",
		apply: func(ld *loader, st *Settings, r resolved) { st.Log.Format = ld.logFormat(r) },
	},
	{
		key: "data_dir", kind: kindPath, flag: true, def: defaultDataDir,
		usage: "directory for the database and source caches",
		apply: func(_ *loader, st *Settings, r resolved) { st.DataDir = r.str },
	},
	{
		key: "database.url", kind: kindString, secret: true, flag: true,
		usage: "file to read the database URL from (default: SQLite in the data directory)",
		apply: func(ld *loader, st *Settings, r resolved) { st.Database.URL = ld.databaseURL(r) },
	},
	{
		key: "netbox.url", kind: kindString, flag: true,
		usage: "NetBox URL, such as https://netbox.example.com",
		apply: func(ld *loader, st *Settings, r resolved) { st.NetBox.URL = ld.netboxURL(r) },
	},
	{
		key: "netbox.token", kind: kindString, secret: true, flag: true,
		usage: "file to read the NetBox API token from",
		apply: func(ld *loader, st *Settings, r resolved) { st.NetBox.Token = ld.netboxToken(r) },
	},
	{
		key: "netbox.ca_bundle", kind: kindFile, flag: true,
		usage: "PEM file of CA certificates to trust for NetBox, as well as the system's",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.NetBox.CABundle, st.NetBox.CACerts = r.str, ld.caBundle(r)
		},
	},
	{
		key: "netbox.timeout", kind: kindScalar, flag: true, def: defaultNetBoxTimeout.String(),
		usage: "limit on each NetBox request, reading the answer included",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.NetBox.Timeout = ld.duration(r, minNetBoxTimeout, maxNetBoxTimeout, defaultNetBoxTimeout)
		},
	},
	{
		key: "netbox.max_requests", kind: kindScalar, flag: true, def: strconv.Itoa(defaultNetBoxMaxRequests),
		usage: "how many NetBox requests may be in flight at once",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.NetBox.MaxRequests = ld.integer(r, 1, maxNetBoxMaxRequests, defaultNetBoxMaxRequests)
		},
	},
	{
		key: "netbox.retries", kind: kindScalar, flag: true, def: strconv.Itoa(defaultNetBoxRetries),
		usage: "how many more times a failed NetBox read is tried",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.NetBox.Retries = ld.integer(r, 0, maxNetBoxRetries, defaultNetBoxRetries)
		},
	},
	{
		key: "netbox.max_response_size", kind: kindScalar, flag: true, def: "32MiB",
		usage: "the most TrueUp reads of one NetBox answer, such as 32MiB",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.NetBox.MaxResponseSize = ld.size(r, minNetBoxMaxResponse, maxNetBoxMaxResponse, defaultNetBoxMaxResponse)
		},
	},
	{
		key: "netbox.branching", kind: kindBool, flag: true, def: "false",
		usage: "read and write NetBox's branches, with netbox-branching; given alone, true",
		apply: func(_ *loader, st *Settings, r resolved) { st.NetBox.Branching = r.str == "true" },
	},
	{
		// After netbox.branching, which its warning reads.
		key: "netbox.protect_main", kind: kindBool, flag: true, def: "true",
		usage: "with branching on, keep runs out of main; turn it off with --netbox-protect-main=false",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.NetBox.ProtectMain = r.str == "true"
			if r.origin != OriginDefault && !st.NetBox.Branching {
				ld.warn(r.key, "netbox.protect_main has no effect while netbox.branching is off: every run reads and writes main")
			}
		},
	},
	{
		// After netbox.branching, which its warning reads.
		key: "netbox.manage_branches", kind: kindBool, flag: true, def: "false",
		usage: "with branching on, let `netbox branches create` create branches; given alone, true",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.NetBox.ManageBranches = r.str == "true"
			if r.origin != OriginDefault && st.NetBox.ManageBranches && !st.NetBox.Branching {
				ld.warn(r.key, "netbox.manage_branches has no effect while netbox.branching is off: TrueUp creates no branches")
			}
		},
	},
	{
		key: "web.listen", kind: kindString, flag: true, def: defaultWebListen,
		usage: "address the web UI listens on, such as 127.0.0.1:8080",
		apply: func(ld *loader, st *Settings, r resolved) { st.Web.Listen = ld.webListen(r) },
	},
	{
		key: "web.base_url", kind: kindString, flag: true,
		usage: "URL the web UI is reached at, such as https://trueup.example.com",
		apply: func(ld *loader, st *Settings, r resolved) { st.Web.BaseURL = ld.webBaseURL(r) },
	},
	{
		key: "web.read_timeout", kind: kindScalar, flag: true, def: defaultWebReadTimeout.String(),
		usage: "limit on reading a web request, headers and body included",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Web.ReadTimeout = ld.duration(r, minWebReadTimeout, maxWebReadTimeout, defaultWebReadTimeout)
		},
	},
	{
		key: "web.write_timeout", kind: kindScalar, flag: true, def: defaultWebWriteTimeout.String(),
		usage: "limit on writing a web response",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Web.WriteTimeout = ld.duration(r, minWebWriteTimeout, maxWebWriteTimeout, defaultWebWriteTimeout)
		},
	},
	{
		key: "web.idle_timeout", kind: kindScalar, flag: true, def: shortDuration(defaultWebIdleTimeout),
		usage: "how long an idle web connection stays open",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Web.IdleTimeout = ld.duration(r, minWebIdleTimeout, maxWebIdleTimeout, defaultWebIdleTimeout)
		},
	},
	{
		key: "web.max_request_size", kind: kindScalar, flag: true, def: "1MiB",
		usage: "the most TrueUp reads of a web request body, such as 1MiB",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Web.MaxRequestSize = ld.size(r, minWebMaxRequestSize, maxWebMaxRequestSize, defaultWebMaxRequestSize)
		},
	},
	{
		key: "web.theme", kind: kindString, flag: true, def: defaultWebTheme,
		usage: "default web UI theme: light, dark or netbox",
		apply: func(ld *loader, st *Settings, r resolved) { st.Web.Theme = ld.webTheme(r) },
	},
	{
		key: "web.tls.enabled", kind: kindBool, flag: true, def: "false",
		usage: "serve the web UI over HTTPS directly, instead of behind an upstream reverse proxy; given alone, true",
		apply: func(_ *loader, st *Settings, r resolved) { st.Web.TLS.Enabled = r.str == "true" },
	},
	{
		key: "web.tls.cert_file", kind: kindFile, flag: true,
		usage: "PEM file of the HTTPS certificate chain, leaf first",
		apply: func(_ *loader, st *Settings, r resolved) { st.Web.TLS.CertFile = r.str },
	},
	{
		key: "web.tls.key_file", kind: kindFile, flag: true,
		usage: "PEM file of the private key for web.tls.cert_file",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Web.TLS.KeyFile = r.str
			if r.worldReadable {
				ld.warn(r.key, fmt.Sprintf("key file %s can be read by every user on this host: remove read access for others, with chmod o-r or the mode of a Kubernetes or Docker secret mount", r.str))
			}
		},
	},
	{
		key: "web.tls.client_ca_file", kind: kindFile, flag: true,
		usage: "PEM file of CA certificates that client certificates must chain to, for mTLS",
		apply: func(_ *loader, st *Settings, r resolved) { st.Web.TLS.ClientCAFile = r.str },
	},
	{
		key: "web.tls.min_version", kind: kindScalar, flag: true, def: defaultWebTLSMinVersion,
		usage: "lowest TLS version the HTTPS listener accepts: 1.2 or 1.3",
		apply: func(ld *loader, st *Settings, r resolved) { st.Web.TLS.MinVersion = ld.tlsMinVersion(r) },
	},
	{
		key: "web.trusted_proxies", kind: kindList, flag: true,
		usage: "comma-separated CIDRs of reverse proxies whose X-Forwarded-For and X-Forwarded-Proto headers are trusted",
		apply: func(ld *loader, st *Settings, r resolved) { st.Web.TrustedProxies = ld.trustedProxies(r) },
	},
	{
		key: "auth.local.enabled", kind: kindBool, flag: true, def: "true",
		usage: "let local accounts sign in to the web UI; turn it off only when another sign-in method is configured",
		apply: func(_ *loader, st *Settings, r resolved) { st.Auth.Local.Enabled = r.str == "true" },
	},
	{
		key: "auth.session.idle_timeout", kind: kindScalar, flag: true, def: shortDuration(defaultAuthSessionIdleTimeout),
		usage: "how long a web session may go unused before it expires",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Auth.Session.IdleTimeout = ld.duration(r, minAuthSessionIdleTimeout, maxAuthSessionIdleTimeout, defaultAuthSessionIdleTimeout)
		},
	},
	{
		key: "auth.session.absolute_timeout", kind: kindScalar, flag: true, def: shortDuration(defaultAuthSessionAbsoluteTimeout),
		usage: "how long a web session lives however active it is; signing in again starts a new one",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Auth.Session.AbsoluteTimeout = ld.duration(r, minAuthSessionAbsoluteTimeout, maxAuthSessionAbsoluteTimeout, defaultAuthSessionAbsoluteTimeout)
		},
	},
	{
		key: "auth.session.cookie_name", kind: kindString, flag: true, def: defaultAuthSessionCookieName,
		usage: "name of the web session cookie",
		apply: func(ld *loader, st *Settings, r resolved) { st.Auth.Session.CookieName = ld.cookieName(r) },
	},
	{
		key: "auth.password.min_length", kind: kindScalar, flag: true, def: strconv.Itoa(defaultAuthPasswordMinLength),
		usage: "fewest characters a local account's password may have",
		apply: func(ld *loader, st *Settings, r resolved) {
			st.Auth.Password.MinLength = ld.integer(r, minAuthPasswordMinLength, maxAuthPasswordMinLength, defaultAuthPasswordMinLength)
		},
	},
	{
		key: "auth.oidc.enabled", kind: kindBool, flag: true, def: "false",
		usage: "let people sign in with an OpenID Connect provider; given alone, true",
		apply: func(_ *loader, st *Settings, r resolved) { st.Auth.OIDC.Enabled = r.str == "true" },
	},
	{
		key: "auth.oidc.issuer", kind: kindString, flag: true,
		usage: "OpenID Connect issuer URL, such as https://idp.example.com",
		apply: func(ld *loader, st *Settings, r resolved) { st.Auth.OIDC.Issuer = ld.oidcIssuer(r) },
	},
	{
		key: "auth.oidc.client_id", kind: kindString, flag: true,
		usage: "OpenID Connect client ID",
		apply: func(ld *loader, st *Settings, r resolved) { st.Auth.OIDC.ClientID = ld.oidcClientID(r) },
	},
	{
		key: "auth.oidc.client_secret", kind: kindString, secret: true, flag: true,
		usage: "file to read the OpenID Connect client secret from",
		apply: func(ld *loader, st *Settings, r resolved) { st.Auth.OIDC.ClientSecret = ld.oidcClientSecret(r) },
	},
	{
		key: "auth.oidc.scopes", kind: kindList, flag: true, def: defaultAuthOIDCScopes,
		usage: "comma-separated OpenID Connect scopes to request; must include openid",
		apply: func(ld *loader, st *Settings, r resolved) { st.Auth.OIDC.Scopes = ld.oidcScopes(r) },
	},
	{
		key: "auth.oidc.groups_claim", kind: kindString, flag: true, def: defaultAuthOIDCGroupsClaim,
		usage: "ID token claim that lists the user's groups",
		apply: func(ld *loader, st *Settings, r resolved) { st.Auth.OIDC.GroupsClaim = ld.oidcGroupsClaim(r) },
	},
	{
		key: "auth.oidc.redirect_url", kind: kindString, flag: true,
		usage: "callback URL registered with the provider (default: web.base_url plus /auth/oidc/callback)",
		apply: func(ld *loader, st *Settings, r resolved) { st.Auth.OIDC.RedirectURL = ld.oidcRedirectURL(r) },
	},
	{
		key: "sources", kind: kindSources,
		apply: func(ld *loader, st *Settings, r resolved) { st.Sources = ld.sources(r) },
	},
}

// keyRef is a key that a layer may set: a setting, or a secret's _file
// companion.
type keyRef struct {
	setting setting
	file    bool
}

var (
	byKey    = map[string]keyRef{} // every key a layer may set
	byEnv    = map[string]string{} // environment variable name to key
	byFlag   = map[string]string{} // flag name to key
	sections = map[string]bool{}   // keys that only group other keys, such as "netbox"
)

func init() {
	for _, s := range settings {
		keys := []string{s.key}
		if s.secret {
			keys = append(keys, s.fileKey())
		}
		for _, k := range keys {
			byKey[k] = keyRef{setting: s, file: k != s.key}
			byEnv[envName(k)] = k
		}
		if s.flag {
			byFlag[flagName(s.flagKey())] = s.flagKey()
		}
		parts := strings.Split(s.key, ".")
		for i := 1; i < len(parts); i++ {
			sections[strings.Join(parts[:i], ".")] = true
		}
	}
}

// want describes the value the key takes, for messages.
func (r keyRef) want() string {
	switch {
	case r.file:
		return "a string"
	case r.setting.kind == kindSources:
		return "a list of sources"
	case r.setting.kind == kindList:
		return "a list of strings"
	case r.setting.kind == kindScalar:
		return "a string or a number"
	case r.setting.kind == kindBool:
		return "true or false"
	default:
		return "a string"
	}
}

// settingAbove returns the key of the setting that key lies below, and what
// it refers to: "sources.name" lies below sources.
func settingAbove(key string) (string, keyRef, bool) {
	for i := strings.LastIndex(key, "."); i > 0; i = strings.LastIndex(key[:i], ".") {
		if ref, ok := byKey[key[:i]]; ok {
			return key[:i], ref, true
		}
	}
	return "", keyRef{}, false
}

// fileKey is the key of a secret's _file companion.
func (s setting) fileKey() string {
	return s.key + fileSuffix
}

// flagKey is the key that the setting's flag sets. A secret's flag sets its
// _file companion, so that secrets never appear on a command line, where
// other users of the host can see them.
func (s setting) flagKey() string {
	if s.secret {
		return s.fileKey()
	}
	return s.key
}

// envName is the environment variable for a key: the prefix, then the key in
// upper case with dots as underscores. "database.url" is TRUEUP_DATABASE_URL.
func envName(key string) string {
	return EnvPrefix + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// flagName is the flag for a key, with dots and underscores as hyphens.
// "data_dir" is --data-dir.
func flagName(key string) string {
	return strings.NewReplacer(".", "-", "_", "-").Replace(key)
}

// RegisterFlags defines --config and a flag for each setting that has one.
// Load reads only the flags the user set.
func RegisterFlags(fs *pflag.FlagSet) {
	fs.String(FlagConfig, "", fmt.Sprintf("config file to read (default %s, if it exists)", defaultConfigFile))
	for _, s := range settings {
		switch {
		case !s.flag:
		case s.kind == kindBool:
			// Given alone, the flag means true. Its value is checked as the
			// other layers' are, so that every layer refuses the same.
			v := &boolFlag{text: s.def}
			fs.Var(v, flagName(s.flagKey()), s.usage)
			fs.Lookup(flagName(s.flagKey())).NoOptDefVal = "true"
		default:
			fs.String(flagName(s.flagKey()), s.def, s.usage)
		}
	}
}

// boolFlag is a kindBool setting's flag. It keeps what it was given, which
// Load checks, so that --netbox-branching=yes is the same configuration
// problem as TRUEUP_NETBOX_BRANCHING=yes.
type boolFlag struct{ text string }

func (f *boolFlag) String() string     { return f.text }
func (f *boolFlag) Set(s string) error { f.text = s; return nil }
func (f *boolFlag) Type() string       { return "bool" }

// IsBoolFlag tells pflag's help to show the flag as a switch, with its
// default only when that is true.
func (f *boolFlag) IsBoolFlag() bool { return true }

// DefaultConfigFile is the config file read when neither --config nor
// TRUEUP_CONFIG names one, if it exists.
func DefaultConfigFile() string {
	return defaultConfigFile
}

// DefaultDataDir is the default for data_dir.
func DefaultDataDir() string {
	return defaultDataDir
}
