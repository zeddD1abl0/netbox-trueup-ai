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
	// the test.
	samples := map[string]string{
		"log.level":                "debug",
		"log.format":               "json",
		"data_dir":                 "/srv/trueup",
		"database.url":             "postgres://trueup@db.example.com/trueup",
		"netbox.url":               "https://netbox.example.com",
		"netbox.token":             exampleToken,
		"netbox.ca_bundle":         "", // set below, to a file the test writes
		"netbox.timeout":           "1m",
		"netbox.max_requests":      "8",
		"netbox.retries":           "0",
		"netbox.max_response_size": "64MiB",
		"netbox.branching":         "true",
		"netbox.protect_main":      "false",
		"netbox.manage_branches":   "true",
		"web.listen":               "127.0.0.1:9090",
		"web.base_url":             "https://trueup.example.com",
		"web.read_timeout":         "20s",
		"web.write_timeout":        "40s",
		"web.idle_timeout":         "90s",
		"web.max_request_size":     "2MiB",
		"web.theme":                "dark",
		"sources":                  `[{"name":"lib","kind":"git","url":"https://example.com/lib.git","format":"devicetype-library"}]`,
	}
	for _, s := range settings {
		t.Run(s.key, func(t *testing.T) {
			t.Parallel()
			sample, ok := samples[s.key]
			if !ok {
				t.Fatalf("no sample value for %s", s.key)
			}
			if s.key == "netbox.ca_bundle" {
				sample = filepath.Join(t.TempDir(), "ca.pem")
				if err := os.WriteFile(sample, testCertPEM(t), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			name := envName(s.key)
			cfg, err := Load(t.Context(), Input{Environ: []string{name + "=" + sample}})
			if err != nil {
				t.Fatalf("Load with %s: %v", name, err)
			}
			for _, e := range cfg.Entries() {
				wantOrigin := OriginDefault
				if e.Key == s.key {
					wantOrigin = OriginEnv
				}
				if e.Origin != wantOrigin {
					t.Errorf("with %s set, %s comes from %v, want %v", name, e.Key, e.Origin, wantOrigin)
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
	want := "config data-dir database-url-file log-format log-level netbox-branching netbox-ca-bundle " +
		"netbox-manage-branches netbox-max-requests netbox-max-response-size netbox-protect-main netbox-retries netbox-timeout " +
		"netbox-token-file netbox-url web-base-url web-idle-timeout web-listen web-max-request-size web-read-timeout web-theme web-write-timeout"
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
