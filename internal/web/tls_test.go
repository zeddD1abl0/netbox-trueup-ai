package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

// testPKI is a test certificate authority, a server certificate and client
// certificates, one signed by the CA and one by another CA.
type testPKI struct {
	serverCert   tls.Certificate
	clientCert   tls.Certificate
	otherClient  tls.Certificate
	rootPool     *x509.CertPool
	clientCAPool *x509.CertPool
}

func newTestPKI(t *testing.T) testPKI {
	t.Helper()
	caCert, caKey := newTestCA(t, "TrueUp test CA", 1)
	otherCACert, otherCAKey := newTestCA(t, "Other test CA", 2)
	serverCert := newTestCert(t, caCert, caKey, 3, "server", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		[]string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")})
	clientCert := newTestCert(t, caCert, caKey, 4, "client", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil, nil)
	otherClient := newTestCert(t, otherCACert, otherCAKey, 5, "other-client", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil, nil)
	rootPool := x509.NewCertPool()
	rootPool.AddCert(caCert)
	clientCAPool := x509.NewCertPool()
	clientCAPool.AddCert(caCert)
	return testPKI{
		serverCert:   serverCert,
		clientCert:   clientCert,
		otherClient:  otherClient,
		rootPool:     rootPool,
		clientCAPool: clientCAPool,
	}
}

func newTestCA(t *testing.T, name string, serial int64) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

func newTestCert(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, serial int64, name string, usages []x509.ExtKeyUsage, dns []string, ips []net.IP) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  usages,
		DNSNames:     dns,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// startTLSServer serves s on a loopback listener and returns its address.
func startTLSServer(t *testing.T, s *Server) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.Serve(ln) }()
	t.Cleanup(func() {
		_ = s.Close()
		select {
		case <-serveErr:
		case <-time.After(5 * time.Second):
			t.Error("server didn't stop")
		}
	})
	return ln.Addr().String()
}

// tlsClient returns an HTTPS client that trusts pki's CA, optionally presents
// a client certificate, and caps the TLS version at maxVersion when non-zero.
func tlsClient(pki testPKI, clientCert *tls.Certificate, maxVersion uint16) *http.Client {
	//nolint:gosec // G402: the test client offers TLS 1.1 to prove the server refuses it
	tlsCfg := &tls.Config{
		RootCAs:    pki.rootPool,
		MinVersion: tls.VersionTLS10,
		MaxVersion: maxVersion,
	}
	if clientCert != nil {
		tlsCfg.Certificates = []tls.Certificate{*clientCert}
	}
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig:   tlsCfg,
		ForceAttemptHTTP2: true,
	}}
}

func getWith(t *testing.T, client *http.Client, target string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

func TestServeTLS(t *testing.T) {
	t.Parallel()

	pki := newTestPKI(t)
	s, _ := testServer(t, func(c *Config) {
		c.TLSConfig = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{pki.serverCert},
			NextProtos:   []string{"h2", "http/1.1"},
		}
	})
	addr := startTLSServer(t, s)
	resp, err := getWith(t, tlsClient(pki, nil, 0), "https://"+addr+"/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if resp.TLS == nil || resp.TLS.Version < tls.VersionTLS12 {
		t.Errorf("TLS version = %v, want TLS 1.2 or later", resp.TLS)
	}
	if resp.ProtoMajor != 2 {
		t.Errorf("protocol = %s, want HTTP/2", resp.Proto)
	}
}

func TestServeMTLS(t *testing.T) {
	t.Parallel()

	pki := newTestPKI(t)
	s, _ := testServer(t, func(c *Config) {
		c.TLSConfig = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{pki.serverCert},
			ClientAuth:   tls.RequireAndVerifyClientCert,
			ClientCAs:    pki.clientCAPool,
			NextProtos:   []string{"h2", "http/1.1"},
		}
	})
	addr := startTLSServer(t, s)

	if resp, err := getWith(t, tlsClient(pki, nil, 0), "https://"+addr+"/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Error("request without a client certificate succeeded")
	}
	if resp, err := getWith(t, tlsClient(pki, &pki.otherClient, 0), "https://"+addr+"/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Error("request with an untrusted client certificate succeeded")
	}
	resp, err := getWith(t, tlsClient(pki, &pki.clientCert, 0), "https://"+addr+"/healthz")
	if err != nil {
		t.Fatalf("request with a trusted client certificate: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
}

func TestServeTLSMinVersion(t *testing.T) {
	t.Parallel()

	pki := newTestPKI(t)
	s, _ := testServer(t, func(c *Config) {
		c.TLSConfig = &tls.Config{
			MinVersion:   tls.VersionTLS13,
			Certificates: []tls.Certificate{pki.serverCert},
			NextProtos:   []string{"h2", "http/1.1"},
		}
	})
	addr := startTLSServer(t, s)

	if resp, err := getWith(t, tlsClient(pki, nil, tls.VersionTLS12), "https://"+addr+"/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Error("TLS 1.2 client succeeded with minimum 1.3")
	}
	resp, err := getWith(t, tlsClient(pki, nil, 0), "https://"+addr+"/healthz")
	if err != nil {
		t.Fatalf("TLS 1.3 client: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.TLS.Version != tls.VersionTLS13 {
		t.Errorf("TLS version = %x, want 1.3", resp.TLS.Version)
	}
}

func TestServeTLSMinVersion12(t *testing.T) {
	t.Parallel()

	pki := newTestPKI(t)
	s, _ := testServer(t, func(c *Config) {
		c.TLSConfig = &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{pki.serverCert},
			NextProtos:   []string{"h2", "http/1.1"},
		}
	})
	addr := startTLSServer(t, s)

	if resp, err := getWith(t, tlsClient(pki, nil, tls.VersionTLS11), "https://"+addr+"/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Error("TLS 1.1 client succeeded with minimum 1.2")
	}
}

func TestTrustedProxyClientAddress(t *testing.T) {
	t.Parallel()

	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("2001:db8::/32")}
	s, _ := testServer(t, func(c *Config) {
		c.TrustedProxies = trusted
		c.testHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			//nolint:gosec // G705: the test handler writes the resolved client address and scheme, not HTML
			_, _ = io.WriteString(w, clientIP(r)+" "+scheme(r))
		})
	})
	tests := []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		want       string
	}{
		{name: "direct client", remoteAddr: "203.0.113.5:1234", want: "203.0.113.5 http"},
		{
			name: "untrusted proxy headers ignored", remoteAddr: "203.0.113.5:1234",
			headers: map[string]string{"X-Forwarded-For": "198.51.100.7", "X-Forwarded-Proto": "https"},
			want:    "203.0.113.5 http",
		},
		{
			name: "trusted proxy single client", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-For": "198.51.100.7", "X-Forwarded-Proto": "https"},
			want:    "198.51.100.7 https",
		},
		{
			name: "trusted proxy chain", remoteAddr: "10.0.0.2:1234",
			headers: map[string]string{"X-Forwarded-For": "198.51.100.7, 10.0.0.1", "X-Forwarded-Proto": "https"},
			want:    "198.51.100.7 https",
		},
		{
			name: "spoofed leftmost ignored", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-For": "192.0.2.99, 198.51.100.7"},
			want:    "198.51.100.7 http",
		},
		{
			name: "all trusted uses leftmost", remoteAddr: "10.0.0.2:1234",
			headers: map[string]string{"X-Forwarded-For": "10.0.0.1, 10.0.0.3"},
			want:    "10.0.0.1 http",
		},
		{
			name: "malformed XFF ignored", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-For": "198.51.100.7, not-an-ip"},
			want:    "10.0.0.1 http",
		},
		{
			name: "empty XFF ignored", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-For": ""},
			want:    "10.0.0.1 http",
		},
		{
			name: "invalid XFP ignored", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-Proto": "ftp"},
			want:    "10.0.0.1 http",
		},
		{
			name: "rightmost XFP used", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-Proto": "https, http"},
			want:    "10.0.0.1 http",
		},
		{
			name: "IPv6 trusted proxy", remoteAddr: "[2001:db8::1]:1234",
			headers: map[string]string{"X-Forwarded-For": "2001:db8::2, 198.51.100.7"},
			want:    "198.51.100.7 http",
		},
		{
			name: "IPv4-mapped remote", remoteAddr: "[::ffff:10.0.0.1]:1234",
			headers: map[string]string{"X-Forwarded-For": "198.51.100.7"},
			want:    "198.51.100.7 http",
		},
		{
			name: "X-Forwarded-Host ignored", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-Host": "evil.example"},
			want:    "10.0.0.1 http",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/__test", nil)
			req.RemoteAddr = tt.remoteAddr
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			if got := rec.Body.String(); got != tt.want {
				t.Errorf("client info = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoggingUsesResolvedClient(t *testing.T) {
	t.Parallel()

	s, logs := testServer(t, func(c *Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/healthz", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if !strings.Contains(logs.String(), "client_ip=198.51.100.7") {
		t.Errorf("log doesn't have the resolved client IP:\n%s", logs.String())
	}
}

func TestHSTSAndSecureCookies(t *testing.T) {
	t.Parallel()

	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	tests := []struct {
		name       string
		baseURL    string
		remoteAddr string
		headers    map[string]string
		wantHTTPS  bool
	}{
		{name: "plain HTTP", remoteAddr: "203.0.113.5:1234", wantHTTPS: false},
		{name: "base URL https", baseURL: "https://trueup.example.com", remoteAddr: "203.0.113.5:1234", wantHTTPS: true},
		{
			name: "trusted XFP https", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-Proto": "https"}, wantHTTPS: true,
		},
		{
			name: "untrusted XFP https ignored", remoteAddr: "203.0.113.5:1234",
			headers: map[string]string{"X-Forwarded-Proto": "https"}, wantHTTPS: false,
		},
		{
			name: "trusted XFP http with base URL https", baseURL: "https://trueup.example.com", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-Proto": "http"}, wantHTTPS: true,
		},
		{
			name: "trusted XFP invalid ignored", remoteAddr: "10.0.0.1:1234",
			headers: map[string]string{"X-Forwarded-Proto": "ftp"}, wantHTTPS: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := testServer(t, func(c *Config) {
				c.BaseURL = tt.baseURL
				c.TrustedProxies = trusted
			})
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com/", nil)
			req.RemoteAddr = tt.remoteAddr
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			hsts := rec.Header().Get("Strict-Transport-Security")
			csp := rec.Header().Get("Content-Security-Policy")
			if tt.wantHTTPS {
				if hsts != "max-age=31536000" {
					t.Errorf("HSTS = %q, want max-age=31536000", hsts)
				}
				if !strings.Contains(csp, "upgrade-insecure-requests") {
					t.Errorf("CSP = %q, want upgrade-insecure-requests", csp)
				}
			} else {
				if hsts != "" {
					t.Errorf("HSTS = %q, want none", hsts)
				}
				if strings.Contains(csp, "upgrade-insecure-requests") {
					t.Errorf("CSP = %q, want no upgrade-insecure-requests", csp)
				}
			}

			form := url.Values{"theme": {"dark"}, "next": {"/"}}
			req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/theme", strings.NewReader(form.Encode()))
			req.RemoteAddr = tt.remoteAddr
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", "http://example.com")
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec = httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("POST /theme = %d, want 303", rec.Code)
			}
			cookies := rec.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("cookies = %d, want 1", len(cookies))
			}
			if cookies[0].Secure != tt.wantHTTPS {
				t.Errorf("cookie Secure = %v, want %v", cookies[0].Secure, tt.wantHTTPS)
			}
		})
	}
}

func TestRedirectIgnoresHostHeaders(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, func(c *Config) { c.BaseURL = "https://trueup.example.com" })
	form := url.Values{"theme": {"dark"}, "next": {"/"}}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://internal:8080/theme", strings.NewReader(form.Encode()))
	req.Host = "evil.example"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://trueup.example.com")
	req.Header.Set("X-Forwarded-Host", "evil.example")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/" {
		t.Errorf("Location = %q, want /", got)
	}
}

func TestRateLimitUsesResolvedClient(t *testing.T) {
	t.Parallel()

	s, _ := testServer(t, func(c *Config) {
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
		c.Limits = map[string]Limit{"theme": {Rate: 1, Burst: 1}}
	})
	post := func(remote, xff string) int {
		form := url.Values{"theme": {"dark"}, "next": {"/"}}
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.com/theme", strings.NewReader(form.Encode()))
		req.RemoteAddr = remote
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://example.com")
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	if code := post("10.0.0.1:1234", "198.51.100.1"); code != http.StatusSeeOther {
		t.Fatalf("first client = %d, want 303", code)
	}
	if code := post("10.0.0.1:1234", "198.51.100.2"); code != http.StatusSeeOther {
		t.Fatalf("second client = %d, want 303", code)
	}
	if code := post("10.0.0.1:1234", "198.51.100.1"); code != http.StatusTooManyRequests {
		t.Errorf("same client = %d, want 429", code)
	}
	if code := post("203.0.113.5:1234", "198.51.100.3"); code != http.StatusSeeOther {
		t.Fatalf("untrusted first = %d, want 303", code)
	}
	if code := post("203.0.113.5:1234", "198.51.100.4"); code != http.StatusTooManyRequests {
		t.Errorf("untrusted second = %d, want 429", code)
	}
}
