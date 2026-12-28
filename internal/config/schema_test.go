package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
)

func TestNames(t *testing.T) {
	t.Parallel()

	tests := []struct {
		key, env, flag string
	}{
		{key: "database.url", env: "TRUEUP_DATABASE_URL", flag: "database-url"},
		{key: "netbox.token_file", env: "TRUEUP_NETBOX_TOKEN_FILE", flag: "netbox-token-file"},
		{key: "data_dir", env: "TRUEUP_DATA_DIR", flag: "data-dir"},
		{key: "sources", env: "TRUEUP_SOURCES", flag: "sources"},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()
			if got := envName(tt.key); got != tt.env {
				t.Errorf("envName(%q) = %q, want %q", tt.key, got, tt.env)
			}
			if got := flagName(tt.key); got != tt.flag {
				t.Errorf("flagName(%q) = %q, want %q", tt.key, got, tt.flag)
			}
		})
	}
}

// ADR 0012: the mapping from keys to variable names could give two settings
// the same name, so every setting must map to a distinct variable.
func TestEveryKeyHasItsOwnEnvironmentVariableAndFlag(t *testing.T) {
	t.Parallel()

	envs := map[string]string{EnvConfigFile: "the config file"}
	flags := map[string]string{FlagConfig: "the config file"}
	for _, s := range settings {
		keys := []string{s.key}
		if s.secret {
			keys = append(keys, s.fileKey())
		}
		for _, key := range keys {
			name := envName(key)
			if other, dup := envs[name]; dup {
				t.Errorf("%s and %s both map to %s", other, key, name)
			}
			envs[name] = key
			if byEnv[name] != key {
				t.Errorf("%s reads %q, want %q", name, byEnv[name], key)
			}
		}
		if s.flag {
			name := flagName(s.flagKey())
			if other, dup := flags[name]; dup {
				t.Errorf("%s and %s both map to --%s", other, s.flagKey(), name)
			}
			flags[name] = s.flagKey()
		}
	}
}

// Each setting's variable must actually set it, and nothing else.
func TestEveryEnvironmentVariableSetsItsSetting(t *testing.T) {
	t.Parallel()

	// A valid value for each setting. Adding a setting without one fails
	// the test. Some settings need another setting to be valid, such as
	// web.tls.cert_file needing web.tls.key_file; those samples set both,
	// and also names the other settings they set.
	type sample struct {
		env  []string
		also []string
	}
	samples := map[string]sample{
		"log.level":                     {env: []string{"TRUEUP_LOG_LEVEL=debug"}},
		"log.format":                    {env: []string{"TRUEUP_LOG_FORMAT=json"}},
		"data_dir":                      {env: []string{"TRUEUP_DATA_DIR=/srv/trueup"}},
		"database.url":                  {env: []string{"TRUEUP_DATABASE_URL=postgres://trueup@db.example.com/trueup"}},
		"netbox.url":                    {env: []string{"TRUEUP_NETBOX_URL=https://netbox.example.com"}},
		"netbox.token":                  {env: []string{"TRUEUP_NETBOX_TOKEN=" + exampleToken}},
		"netbox.ca_bundle":              {}, // set below, to a file the test writes
		"netbox.timeout":                {env: []string{"TRUEUP_NETBOX_TIMEOUT=1m"}},
		"netbox.max_requests":           {env: []string{"TRUEUP_NETBOX_MAX_REQUESTS=8"}},
		"netbox.retries":                {env: []string{"TRUEUP_NETBOX_RETRIES=0"}},
		"netbox.max_response_size":      {env: []string{"TRUEUP_NETBOX_MAX_RESPONSE_SIZE=64MiB"}},
		"netbox.branching":              {env: []string{"TRUEUP_NETBOX_BRANCHING=true"}},
		"netbox.protect_main":           {env: []string{"TRUEUP_NETBOX_PROTECT_MAIN=false"}},
		"netbox.manage_branches":        {env: []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}},
		"web.listen":                    {env: []string{"TRUEUP_WEB_LISTEN=127.0.0.1:9090"}},
		"web.base_url":                  {env: []string{"TRUEUP_WEB_BASE_URL=https://trueup.example.com"}},
		"web.read_timeout":              {env: []string{"TRUEUP_WEB_READ_TIMEOUT=20s"}},
		"web.write_timeout":             {env: []string{"TRUEUP_WEB_WRITE_TIMEOUT=40s"}},
		"web.idle_timeout":              {env: []string{"TRUEUP_WEB_IDLE_TIMEOUT=90s"}},
		"web.max_request_size":          {env: []string{"TRUEUP_WEB_MAX_REQUEST_SIZE=2MiB"}},
		"web.theme":                     {env: []string{"TRUEUP_WEB_THEME=dark"}},
		"web.tls.enabled":               {env: []string{"TRUEUP_WEB_TLS_ENABLED=false"}},
		"web.tls.cert_file":             {}, // set below, with the key
		"web.tls.key_file":              {}, // set below, with the certificate
		"web.tls.client_ca_file":        {}, // set below, with TLS enabled
		"web.tls.min_version":           {env: []string{"TRUEUP_WEB_TLS_MIN_VERSION=1.3"}},
		"web.trusted_proxies":           {env: []string{"TRUEUP_WEB_TRUSTED_PROXIES=10.0.0.0/8,2001:db8::/32"}},
		"auth.local.enabled":            {env: []string{"TRUEUP_AUTH_LOCAL_ENABLED=false"}},
		"auth.session.idle_timeout":     {env: []string{"TRUEUP_AUTH_SESSION_IDLE_TIMEOUT=6h"}},
		"auth.session.absolute_timeout": {env: []string{"TRUEUP_AUTH_SESSION_ABSOLUTE_TIMEOUT=24h"}},
		"auth.session.cookie_name":      {env: []string{"TRUEUP_AUTH_SESSION_COOKIE_NAME=trueup_session"}},
		"auth.password.min_length":      {env: []string{"TRUEUP_AUTH_PASSWORD_MIN_LENGTH=16"}},
		"auth.oidc.enabled":             {env: []string{"TRUEUP_AUTH_OIDC_ENABLED=false"}},
		"auth.oidc.issuer":              {env: []string{"TRUEUP_AUTH_OIDC_ISSUER=https://idp.example.com"}},
		"auth.oidc.client_id":           {env: []string{"TRUEUP_AUTH_OIDC_CLIENT_ID=trueup"}},
		"auth.oidc.client_secret":       {env: []string{"TRUEUP_AUTH_OIDC_CLIENT_SECRET=example"}},
		"auth.oidc.scopes":              {env: []string{"TRUEUP_AUTH_OIDC_SCOPES=openid,profile,email"}},
		"auth.oidc.groups_claim":        {env: []string{"TRUEUP_AUTH_OIDC_GROUPS_CLAIM=groups"}},
		"auth.oidc.redirect_url": {
			env:  []string{"TRUEUP_AUTH_OIDC_REDIRECT_URL=https://trueup.example.com/auth/oidc/callback", "TRUEUP_WEB_BASE_URL=https://trueup.example.com"},
			also: []string{"web.base_url"},
		},
		"sources": {env: []string{`TRUEUP_SOURCES=[{"name":"lib","kind":"git","url":"https://example.com/lib.git","format":"devicetype-library"}]`}},
	}
	for _, s := range settings {
		t.Run(s.key, func(t *testing.T) {
			t.Parallel()
			smp, ok := samples[s.key]
			if !ok {
				t.Fatalf("no sample value for %s", s.key)
			}
			dir := t.TempDir()
			certPath, keyPath, caPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"), filepath.Join(dir, "ca.pem")
			certPEM, keyPEM := testKeyPairPEM(t)
			for path, data := range map[string][]byte{certPath: certPEM, keyPath: keyPEM, caPath: testCertPEM(t)} {
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			switch s.key {
			case "netbox.ca_bundle":
				smp.env = []string{"TRUEUP_NETBOX_CA_BUNDLE=" + caPath}
			case "web.tls.cert_file":
				smp.env = []string{"TRUEUP_WEB_TLS_CERT_FILE=" + certPath, "TRUEUP_WEB_TLS_KEY_FILE=" + keyPath}
				smp.also = []string{"web.tls.key_file"}
			case "web.tls.key_file":
				smp.env = []string{"TRUEUP_WEB_TLS_KEY_FILE=" + keyPath, "TRUEUP_WEB_TLS_CERT_FILE=" + certPath}
				smp.also = []string{"web.tls.cert_file"}
			case "web.tls.client_ca_file":
				smp.env = []string{
					"TRUEUP_WEB_TLS_CLIENT_CA_FILE=" + caPath,
					"TRUEUP_WEB_TLS_ENABLED=true",
					"TRUEUP_WEB_TLS_CERT_FILE=" + certPath,
					"TRUEUP_WEB_TLS_KEY_FILE=" + keyPath,
				}
				smp.also = []string{"web.tls.enabled", "web.tls.cert_file", "web.tls.key_file"}
			}
			cfg, err := Load(t.Context(), Input{Environ: smp.env})
			if err != nil {
				t.Fatalf("Load with %s: %v", s.key, err)
			}
			also := map[string]bool{}
			for _, k := range smp.also {
				also[k] = true
			}
			for _, e := range cfg.Entries() {
				wantOrigin := OriginDefault
				if e.Key == s.key || also[e.Key] {
					wantOrigin = OriginEnv
				}
				if e.Origin != wantOrigin {
					t.Errorf("with %s set, %s comes from %v, want %v", s.key, e.Key, e.Origin, wantOrigin)
				}
			}
		})
	}
}

func TestRegisterFlags(t *testing.T) {
	t.Parallel()

	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	RegisterFlags(fs)

	var names []string
	fs.VisitAll(func(f *pflag.Flag) { names = append(names, f.Name) })
	got := strings.Join(names, " ")
	// pflag lists flags sorted. Secrets have only their _file flag.
	want := "auth-local-enabled auth-oidc-client-id auth-oidc-client-secret-file auth-oidc-enabled auth-oidc-groups-claim " +
		"auth-oidc-issuer auth-oidc-redirect-url auth-oidc-scopes auth-password-min-length auth-session-absolute-timeout " +
		"auth-session-cookie-name auth-session-idle-timeout config data-dir database-url-file log-format log-level netbox-branching " +
		"netbox-ca-bundle netbox-manage-branches netbox-max-requests netbox-max-response-size netbox-protect-main netbox-retries " +
		"netbox-timeout netbox-token-file netbox-url web-base-url web-idle-timeout web-listen web-max-request-size web-read-timeout " +
		"web-theme web-tls-cert-file web-tls-client-ca-file web-tls-enabled web-tls-key-file web-tls-min-version web-trusted-proxies web-write-timeout"
	if got != want {
		t.Errorf("flags = %q, want %q", got, want)
	}
	if f := fs.Lookup("log-level"); f.DefValue != "info" {
		t.Errorf("--log-level default = %q, want %q", f.DefValue, "info")
	}
	// A boolean setting's flag is a switch, true when given alone, with the
	// setting's default.
	for name, def := range map[string]string{"netbox-branching": "false", "netbox-protect-main": "true"} {
		if f := fs.Lookup(name); f.DefValue != def || f.NoOptDefVal != "true" || f.Value.Type() != "bool" {
			t.Errorf("--%s: default %q, alone %q, type %q; want %q, \"true\", \"bool\"", name, f.DefValue, f.NoOptDefVal, f.Value.Type(), def)
		}
	}
}

func TestOriginDeclared(t *testing.T) {
	t.Parallel()

	for o, want := range map[Origin]bool{OriginDefault: false, OriginFile: true, OriginEnv: true, OriginFlag: true} {
		if got := o.Declared(); got != want {
			t.Errorf("%v.Declared() = %v, want %v", o, got, want)
		}
	}
}
