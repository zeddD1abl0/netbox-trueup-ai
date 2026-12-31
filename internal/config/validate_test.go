package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"time"
)

// testCertPEM returns a self-signed CA certificate, made afresh, in PEM form.
func testCertPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "TrueUp test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// testKeyPairPEM returns a self-signed server certificate and its private
// key, made afresh, in PEM form.
func testKeyPairPEM(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "TrueUp test server"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM
}

func TestTrustedProxyPrefix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in      string
		want    netip.Prefix
		problem string
	}{
		{in: "10.0.0.0/8", want: netip.MustParsePrefix("10.0.0.0/8")},
		{in: "10.1.2.3/8", want: netip.MustParsePrefix("10.0.0.0/8")},
		{in: "192.168.1.1/32", want: netip.MustParsePrefix("192.168.1.1/32")},
		{in: "2001:db8::/32", want: netip.MustParsePrefix("2001:db8::/32")},
		{in: "2001:db8::1/128", want: netip.MustParsePrefix("2001:db8::1/128")},
		{in: "10.0.0.1", problem: "must be a CIDR, such as 10.0.0.0/8 or 2001:db8::/32: for a single address, use /32 or /128"},
		{in: "2001:db8::1", problem: "must be a CIDR, such as 10.0.0.0/8 or 2001:db8::/32: for a single address, use /32 or /128"},
		{in: "::ffff:10.0.0.0/104", problem: "must be an IPv4 CIDR, not an IPv4-mapped IPv6 one"},
		{in: "10.0.0.0/33", problem: "must be an IPv4 or IPv6 CIDR, such as 10.0.0.0/8 or 2001:db8::/32"},
		{in: "not-a-cidr", problem: "must be an IPv4 or IPv6 CIDR, such as 10.0.0.0/8 or 2001:db8::/32"},
		{in: "", problem: "must be an IPv4 or IPv6 CIDR, such as 10.0.0.0/8 or 2001:db8::/32"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			got, problem := TrustedProxyPrefix(tt.in)
			if problem != tt.problem {
				t.Errorf("TrustedProxyPrefix(%q) problem = %q, want %q", tt.in, problem, tt.problem)
			}
			if problem == "" && got != tt.want {
				t.Errorf("TrustedProxyPrefix(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want int64 // 0 for a problem
	}{
		{in: "32MiB", want: 32 << 20},
		{in: "32 MiB", want: 32 << 20},
		{in: "32mib", want: 32 << 20},
		{in: "1048576", want: 1 << 20},
		{in: "1048576B", want: 1 << 20},
		{in: "1024KiB", want: 1 << 20},
		{in: "1GiB", want: 1 << 30},
		{in: "1048575"},
		{in: "2GiB"},
		{in: "99999999999999999999GiB"},
		{in: "32MB"},
		{in: "32  MiB"},
		{in: "-1MiB"},
		{in: "MiB"},
		{in: ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			ld := &loader{}
			got := ld.size(resolved{key: "k", str: tt.in}, 1<<20, 1<<30, -1)
			if tt.want == 0 {
				if got != -1 || len(ld.problems) != 1 {
					t.Errorf("size(%q) = %d with problems %v, want the default and one problem", tt.in, got, ld.problems)
				}
				return
			}
			if got != tt.want || len(ld.problems) != 0 {
				t.Errorf("size(%q) = %d with problems %v, want %d", tt.in, got, ld.problems, tt.want)
			}
		})
	}
}

// The default maximum response size is written as text in the schema.
func TestDefaultMaxResponseSize(t *testing.T) {
	t.Parallel()

	ld := &loader{}
	s := byKey["netbox.max_response_size"].setting
	if got := ld.size(resolved{key: s.key, str: s.def}, minNetBoxMaxResponse, maxNetBoxMaxResponse, 0); got != defaultNetBoxMaxResponse {
		t.Errorf("default %q is %d bytes, want %d", s.def, got, defaultNetBoxMaxResponse)
	}
}

func TestShortDuration(t *testing.T) {
	t.Parallel()

	for d, want := range map[time.Duration]string{
		time.Second: "1s", 10 * time.Minute: "10m", 90 * time.Second: "1m30s", time.Hour: "1h", 90 * time.Minute: "1h30m",
	} {
		if got := shortDuration(d); got != want {
			t.Errorf("shortDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestGitURLProblem(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{url: "https://github.com/netbox-community/devicetype-library.git"},
		{url: "ssh://git@git.example.com:2222/group/repo.git"},
		{url: "git@github.com:netbox-community/devicetype-library.git"},
		{url: "https://oauth2@gitlab.example.com/group/repo.git", want: "must not contain a user name or password"},
		{url: "ssh://-oProxyCommand=evil/repo.git", want: "must not have a host or user name starting with -"},
		{url: "ssh://-oProxyCommand=evil@example.com/repo.git", want: "must not have a host or user name starting with -"},
		{url: "-oProxyCommand=evil@example.com:repo.git", want: "must be an https or ssh URL, such as https://github.com/netbox-community/devicetype-library.git or git@github.com:netbox-community/devicetype-library.git"},
		{url: "git@-oProxyCommand=evil:repo.git", want: "must be an https or ssh URL, such as https://github.com/netbox-community/devicetype-library.git or git@github.com:netbox-community/devicetype-library.git"},
		{url: "https://gitlab.example.com/group/repo.git?private_token=x", want: "must not have a query or fragment, which can carry a token"},
		{url: "https://gitlab.example.com/group/repo.git#x", want: "must not have a query or fragment, which can carry a token"},
		{url: "http://example.com/repo.git", want: "must use https or ssh"},
		{url: "git://example.com/repo.git", want: "must use https or ssh"},
		{url: "file:///srv/git/repo.git", want: "must use https or ssh"},
		{url: "https:///repo.git", want: "must name a host"},
		{url: "https://user:s3cret@example.com/repo.git", want: "must not contain a user name or password"}, //nolint:gosec // G101: a fake password in a test fixture
		{url: "ssh://git:s3cret@example.com/repo.git", want: "must not contain a password"},                 //nolint:gosec // G101: a fake password in a test fixture
		{url: "https://example.com:port/repo.git", want: "is not a valid URL"},
		{url: "/srv/git/repo.git", want: "must be an https or ssh URL, such as https://github.com/netbox-community/devicetype-library.git or git@github.com:netbox-community/devicetype-library.git"},
		{url: `C:\repo`, want: "must be an https or ssh URL, such as https://github.com/netbox-community/devicetype-library.git or git@github.com:netbox-community/devicetype-library.git"},
		{url: "example.com:repo.git", want: "must be an https or ssh URL, such as https://github.com/netbox-community/devicetype-library.git or git@github.com:netbox-community/devicetype-library.git"},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Parallel()
			if got := GitURLProblem(tt.url); got != tt.want {
				t.Errorf("GitURLProblem(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestSQLitePath(t *testing.T) {
	t.Parallel()

	const absolute = "must give the database file's absolute path, as in sqlite:///var/lib/netbox-trueup-ai/netbox-trueup-ai.db"
	tests := []struct {
		url, want, problem string
		// only, if set, is "windows" or "unix": the case holds only there.
		only string
	}{
		{url: "sqlite:///var/lib/trueup/x.db", want: "/var/lib/trueup/x.db", only: "unix"},
		{url: "sqlite:/var/lib/trueup/x.db", want: "/var/lib/trueup/x.db", only: "unix"},
		{url: "sqlite:///srv/my%20data/x.db", want: "/srv/my data/x.db", only: "unix"},
		{url: "sqlite:///srv/a/../x.db", want: "/srv/x.db", only: "unix"},
		{url: "sqlite:///C:/ProgramData/trueup/x.db", want: `C:\ProgramData\trueup\x.db`, only: "windows"},
		{url: "sqlite:///x.db", problem: absolute, only: "windows"},
		{url: "sqlite:x.db", problem: absolute},
		{url: "sqlite:", problem: absolute},
		{url: "sqlite://", problem: absolute},
		{url: "sqlite:///srv/trueup/", problem: "must name a file, not a directory: " + absolute},
		{url: "sqlite://localhost/srv/x.db", problem: "must not name a host or user: " + absolute},
		{url: "sqlite://trueup@/srv/x.db", problem: "must not name a host or user: " + absolute},
		{url: "sqlite:///srv/x.db?_pragma=foreign_keys(0)", problem: "must not have a query or fragment: TrueUp sets SQLite's options itself"},
		{url: "sqlite:///srv/x.db?", problem: "must not have a query or fragment: TrueUp sets SQLite's options itself"},
		{url: "sqlite:///srv/x.db#x", problem: "must not have a query or fragment: TrueUp sets SQLite's options itself"},
		{url: "sqlite:///srv/x%00.db", problem: "must not contain a NUL byte"},
		{url: "postgres://db.example.com/trueup", problem: "must be a sqlite URL, such as sqlite:///var/lib/netbox-trueup-ai/netbox-trueup-ai.db"},
		{url: "sqlite:///srv/%zz.db", problem: "must be a sqlite URL, such as sqlite:///var/lib/netbox-trueup-ai/netbox-trueup-ai.db"},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Parallel()
			if onWindows := runtime.GOOS == "windows"; tt.only == "windows" && !onWindows || tt.only == "unix" && onWindows {
				t.Skip("for another platform")
			}
			if got, problem := SQLitePath(tt.url); got != tt.want || problem != tt.problem {
				t.Errorf("SQLitePath(%q) = %q, %q; want %q, %q", tt.url, got, problem, tt.want, tt.problem)
			}
		})
	}
}

func TestValidRef(t *testing.T) {
	t.Parallel()

	tests := []struct {
		ref  string
		want bool
	}{
		{ref: "master", want: true},
		{ref: "release/4.7", want: true},
		{ref: "v1.2.3", want: true},
		{ref: "refs/heads/main", want: true},
		{ref: "-main"},
		{ref: "/main"},
		{ref: "main/"},
		{ref: ".hidden"},
		{ref: "a/.hidden"},
		{ref: "main."},
		{ref: "main.lock"},
		{ref: "a..b"},
		{ref: "a//b"},
		{ref: "a@{1}"},
		{ref: "@"},
		{ref: "has space"},
		{ref: "tab\tin"},
		{ref: "a~1"},
		{ref: "a^"},
		{ref: "a:b"},
		{ref: "a?"},
		{ref: "a*"},
		{ref: "a[b"},
		{ref: `a\b`},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			t.Parallel()
			if got := validRef(tt.ref); got != tt.want {
				t.Errorf("validRef(%q) = %v, want %v", tt.ref, got, tt.want)
			}
		})
	}
}

func TestWindowsDevice(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{
		"con": true, "prn": true, "aux": true, "nul": true, "nul.txt": true, "com1": true, "lpt9.cache": true,
		"console": false, "com": false, "com10": false, "comx": false, "devicetype-library": false,
	} {
		if got := windowsDevice(name); got != want {
			t.Errorf("windowsDevice(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestProblemString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		p    Problem
		want string
	}{
		{p: Problem{Key: "netbox.url", Where: "env TRUEUP_NETBOX_URL", Msg: "is bad"}, want: "netbox.url (env TRUEUP_NETBOX_URL): is bad"},
		{p: Problem{Where: "environment", Msg: "is bad"}, want: "environment: is bad"},
		{p: Problem{Key: "netbox.url", Msg: "is bad"}, want: "netbox.url: is bad"},
		{p: Problem{Msg: "is bad"}, want: "is bad"},
	}
	for _, tt := range tests {
		if got := tt.p.String(); got != tt.want {
			t.Errorf("%#v.String() = %q, want %q", tt.p, got, tt.want)
		}
	}
}

func TestErrorListsEveryProblem(t *testing.T) {
	t.Parallel()

	one := &Error{Problems: []Problem{{Key: "a", Msg: "is bad"}}}
	if got, want := one.Error(), "invalid configuration: a: is bad"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	two := &Error{Problems: []Problem{{Key: "a", Msg: "is bad"}, {Key: "b", Msg: "is worse"}}}
	if got, want := two.Error(), "invalid configuration:\n  a: is bad\n  b: is worse"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestPostgresURLProblem(t *testing.T) {
	t.Parallel()
	for raw, wantProblem := range map[string]bool{
		"postgres://db.example.com/trueup":                                          false,
		"postgresql://trueup:s3cret@db.example.com:5433/trueup?sslmode=verify-full": false,
		// url.Parse refuses these, but libpq reads them.
		"postgres://trueup:s3cret@db1.example.com:5433,db2.example.com/trueup":  false,
		"postgres://trueup:s3cret@[2001:db8::1]:5432,[2001:db8::2]:5433/trueup": false,
		"postgres://trueup:p%40ss%2Fword@db.example.com/trueup":                 false,
		"postgres:///trueup?host=/var/run/postgresql":                           false,
		// After a user name, an @ in a parameter's value is a value.
		"postgres://trueup:s3cret@db.example.com/trueup?sslrootcert=/etc/ssl/ca@corp.pem": false,
		"postgres://trueup%40EXAMPLE.COM@db.example.com/trueup?gssencmode=require":        false,
		"postgres://db.example.com/trueup?sslmode":                                        false,
		// Without one, it must be percent-encoded, since it is where a
		// password's would be.
		"postgres://db.example.com/trueup?user=trueup@EXAMPLE.COM":                 true,
		"postgres://db.example.com/trueup?user=trueup%40EXAMPLE.COM":               false,
		"postgres:///trueup?host=/run/postgresql&sslrootcert=/etc/ssl/ca@corp.pem": true,
		// An @, /, ? or # in the password, not percent-encoded.
		"postgres://trueup:p@ss@db.example.com/trueup":                  true,
		"postgres://trueup:20/24@db.example.com/trueup":                 true,
		"postgres://trueup:p@ss/word@db.example.com/trueup":             true,
		"postgres://trueup:pa?ss@db.example.com/trueup":                 true,
		"postgres://trueup:1234?k=v@db.example.com/trueup":              true,
		"postgres://trueup:p@ss?word@db.example.com/trueup":             true,
		"postgres://trueup:pa?ss@db.example.com/trueup?sslmode=require": true,
		"postgres://trueup:pa#ss@db.example.com/trueup":                 true,
		"postgres://trueup:p@ss#word@db.example.com/trueup":             true,
		"postgres://trueup:s3cret@db.example.com/my@db":                 true,
	} {
		if got := PostgresURLProblem(raw) != ""; got != wantProblem {
			t.Errorf("PostgresURLProblem(%q) = %q, want a problem: %v", raw, PostgresURLProblem(raw), wantProblem)
		}
		if !IsPostgresURL(raw) {
			t.Errorf("IsPostgresURL(%q) = false", raw)
		}
	}
	for _, raw := range []string{"postgres:trueup", "sqlite:///srv/trueup.db", "POSTGRES://db.example.com/trueup", "mysql://db.example.com/trueup"} {
		if IsPostgresURL(raw) {
			t.Errorf("IsPostgresURL(%q) = true", raw)
		}
	}
}

func TestWebListenProblem(t *testing.T) {
	t.Parallel()

	tests := []struct {
		addr string
		want string
	}{
		{addr: "127.0.0.1:8080"},
		{addr: ":8080"},
		{addr: "0.0.0.0:8080"},
		{addr: "localhost:8080"},
		{addr: "[::1]:8080"},
		{addr: "[fe80::1%eth0]:8080"},
		{addr: "127.0.0.1", want: "must be a host and port, such as 127.0.0.1:8080"},
		{addr: "127.0.0.1:0", want: "must have a port from 1 to 65535"},
		{addr: "127.0.0.1:65536", want: "must have a port from 1 to 65535"},
		{addr: "127.0.0.1:http", want: "must have a port from 1 to 65535"},
		{addr: "bad host:8080", want: "must name a host, such as 127.0.0.1, localhost or 0.0.0.0"},
		{addr: "http://127.0.0.1:8080", want: "must be a host and port, such as 127.0.0.1:8080"},
		{addr: "127.0.0.1:8080:90", want: "must be a host and port, such as 127.0.0.1:8080"},
	}
	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			t.Parallel()
			if got := WebListenProblem(tt.addr); got != tt.want {
				t.Errorf("WebListenProblem(%q) = %q, want %q", tt.addr, got, tt.want)
			}
		})
	}
}

func TestWebBaseURLProblem(t *testing.T) {
	t.Parallel()

	tests := []struct {
		url  string
		want string
	}{
		{url: "https://trueup.example.com"},
		{url: "http://127.0.0.1:8080"},
		{url: "https://trueup.example.com/trueup"},
		{url: "https://trueup.example.com/trueup/"},
		{url: "https://trueup.example.com/"},
		{url: "HTTPS://trueup.example.com"},
		{url: "trueup.example.com", want: "must be an https or http URL, such as https://trueup.example.com"},
		{url: "ftp://trueup.example.com", want: "must be an https or http URL, such as https://trueup.example.com"},
		{url: "https:///trueup", want: "must be an https or http URL, such as https://trueup.example.com"},
		{url: "https://user:pass@trueup.example.com", want: "must not contain a user name or password"}, //nolint:gosec // G101: a fake password in a test fixture
		{url: "https://trueup.example.com?x=1", want: "must not have a query or fragment"},
		{url: "https://trueup.example.com#x", want: "must not have a query or fragment"},
		{url: "https://trueup.example.com#", want: "must not have a query or fragment"},
		{url: "https://trueup.example.com/a b", want: "must not contain white space or control characters"},
		{url: "https://trueup.example.com/a/../b", want: "must not contain . or .. as a path segment"},
		{url: "https://trueup.example.com//a", want: "must not contain // in its path"},
		{url: "https://trueup.example.com:bad", want: "must be an https or http URL, such as https://trueup.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Parallel()
			if got := WebBaseURLProblem(tt.url); got != tt.want {
				t.Errorf("WebBaseURLProblem(%q) = %q, want %q", tt.url, got, tt.want)
			}
		})
	}
}

func TestOIDCProblems(t *testing.T) {
	t.Parallel()

	issuerTests := []struct {
		in, want string
	}{
		{in: "https://idp.example.com"},
		{in: "https://idp.example.com/realms/main"},
		{in: "http://127.0.0.1:8080"},
		{in: "http://localhost:8080"},
		{in: "http://idp.example.com", want: "must use https: http is allowed only on this machine"},
		{in: "idp.example.com", want: "must be an https URL, such as https://idp.example.com"},
		{in: "ftp://idp.example.com", want: "must be an https URL, such as https://idp.example.com"},
		{in: "https://", want: "must be an https URL, such as https://idp.example.com"},
		{in: "https://user@idp.example.com", want: "must not contain a user name or password"},
		{in: "https://idp.example.com?x=1", want: "must not have a query or fragment"},
		{in: "https://idp.example.com#x", want: "must not have a query or fragment"},
		{in: "https://idp.example.com/a b", want: "must not contain white space or control characters"},
	}
	for _, tt := range issuerTests {
		t.Run("issuer "+tt.in, func(t *testing.T) {
			t.Parallel()
			if got := OIDCIssuerProblem(tt.in); got != tt.want {
				t.Errorf("OIDCIssuerProblem(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	clientIDTests := []struct {
		in, want string
	}{
		{in: "trueup"},
		{in: "trueup-client"},
		{in: "has space", want: "must not contain white space or control characters"},
		{in: strings.Repeat("x", 513), want: "must be at most 512 characters"},
	}
	for _, tt := range clientIDTests {
		t.Run("client id "+tt.in, func(t *testing.T) {
			t.Parallel()
			if got := OIDCClientIDProblem(tt.in); got != tt.want {
				t.Errorf("OIDCClientIDProblem(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	secretTests := []struct {
		in, want string
	}{
		{in: "example"},
		{in: "line\nbreak", want: "must not contain control characters"},
		{in: strings.Repeat("x", 4097), want: "must be at most 4096 bytes"},
	}
	for _, tt := range secretTests {
		t.Run("client secret", func(t *testing.T) {
			t.Parallel()
			if got := OIDCClientSecretProblem(tt.in); got != tt.want {
				t.Errorf("OIDCClientSecretProblem(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	scopeTests := []struct {
		in, want string
	}{
		{in: "openid"},
		{in: "profile"},
		{in: "", want: "must not be empty"},
		{in: "two words", want: "must be one word, with no white space or control characters"},
		{in: strings.Repeat("x", 129), want: "must be at most 128 characters"},
	}
	for _, tt := range scopeTests {
		t.Run("scope "+tt.in, func(t *testing.T) {
			t.Parallel()
			if got := OIDCScopeProblem(tt.in); got != tt.want {
				t.Errorf("OIDCScopeProblem(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	claimTests := []struct {
		in, want string
	}{
		{in: "groups"},
		{in: "https://example.com/groups"},
		{in: "has space", want: "must not contain white space or control characters"},
		{in: strings.Repeat("x", 129), want: "must be at most 128 characters"},
	}
	for _, tt := range claimTests {
		t.Run("groups claim "+tt.in, func(t *testing.T) {
			t.Parallel()
			if got := OIDCGroupsClaimProblem(tt.in); got != tt.want {
				t.Errorf("OIDCGroupsClaimProblem(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	redirectTests := []struct {
		in, want string
	}{
		{in: "https://trueup.example.com/auth/oidc/callback"},
		{in: "http://127.0.0.1:8080/auth/oidc/callback"},
		{in: "trueup.example.com/auth/oidc/callback", want: "must be an https or http URL, such as https://trueup.example.com/auth/oidc/callback"},
		{in: "https://user@trueup.example.com/auth/oidc/callback", want: "must not contain a user name or password"},
		{in: "https://trueup.example.com/auth/oidc/callback?x=1", want: "must not have a query or fragment"},
		{in: "https://trueup.example.com/auth/oidc/callback#x", want: "must not have a query or fragment"},
	}
	for _, tt := range redirectTests {
		t.Run("redirect "+tt.in, func(t *testing.T) {
			t.Parallel()
			if got := OIDCRedirectURLProblem(tt.in); got != tt.want {
				t.Errorf("OIDCRedirectURLProblem(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	matchTests := []struct {
		base, redirect, want string
	}{
		{base: "https://trueup.example.com", redirect: "https://trueup.example.com/auth/oidc/callback"},
		{base: "https://trueup.example.com/trueup", redirect: "https://trueup.example.com/trueup/auth/oidc/callback"},
		{base: "https://trueup.example.com", redirect: "https://other.example.com/auth/oidc/callback", want: "must be on the same scheme and host as web.base_url (https://trueup.example.com)"},
		{base: "https://trueup.example.com", redirect: "http://trueup.example.com/auth/oidc/callback", want: "must be on the same scheme and host as web.base_url (https://trueup.example.com)"},
		{base: "https://trueup.example.com", redirect: "https://trueup.example.com/other", want: "must have the path /auth/oidc/callback, as in https://trueup.example.com/auth/oidc/callback"},
		{base: "https://trueup.example.com/trueup", redirect: "https://trueup.example.com/auth/oidc/callback", want: "must have the path /trueup/auth/oidc/callback, as in https://trueup.example.com/trueup/auth/oidc/callback"},
	}
	for _, tt := range matchTests {
		t.Run("match "+tt.base+" "+tt.redirect, func(t *testing.T) {
			t.Parallel()
			if got := oidcRedirectMatchProblem(tt.base, tt.redirect); got != tt.want {
				t.Errorf("oidcRedirectMatchProblem(%q, %q) = %q, want %q", tt.base, tt.redirect, got, tt.want)
			}
		})
	}
}
