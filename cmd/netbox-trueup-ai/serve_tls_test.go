package main

import (
	"bytes"
	"context"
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
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
)

// serveTestPKI is a test CA, a server certificate and key, and a client
// certificate signed by the CA.
type serveTestPKI struct {
	caCertDER     []byte
	caPEM         []byte
	serverCertPEM []byte
	serverKeyPEM  []byte
	clientCert    tls.Certificate
	rootPool      *x509.CertPool
}

func newServeTestPKI(t *testing.T) serveTestPKI {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "TrueUp test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	serverCertPEM, serverKeyPEM := newServeCert(t, caCert, caKey, 2, "server", []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		[]string{"localhost"}, []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")})
	clientCertPEM, clientKeyPEM := newServeCert(t, caCert, caKey, 3, "client", []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, nil, nil)
	clientCert, err := tls.X509KeyPair(clientCertPEM, clientKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	rootPool := x509.NewCertPool()
	rootPool.AddCert(caCert)
	return serveTestPKI{
		caCertDER:     caDER,
		caPEM:         caPEM,
		serverCertPEM: serverCertPEM,
		serverKeyPEM:  serverKeyPEM,
		clientCert:    clientCert,
		rootPool:      rootPool,
	}
}

func newServeCert(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, serial int64, name string, usages []x509.ExtKeyUsage, dns []string, ips []net.IP) (certPEM, keyPEM []byte) {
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
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM
}

// startServeTLS runs serve with a loopback listener and returns its address,
// a cancel function, the exit code channel and the stderr buffer.
func startServeTLS(t *testing.T, env []string) (addr string, cancel context.CancelFunc, done chan int, stderr *bytes.Buffer) {
	t.Helper()
	addrCh := make(chan string, 1)
	ctx, cancel := context.WithCancel(t.Context())
	var out, errOut bytes.Buffer
	a := &app{
		stdout:            &out,
		stderr:            &errOut,
		environ:           env,
		defaultConfigFile: filepath.Join(t.TempDir(), "absent.yaml"),
		whoami:            func() (audit.By, error) { return testBy, nil },
		listenFn: func(ctx context.Context, _, _ string) (net.Listener, error) {
			var lc net.ListenConfig
			ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
			if err != nil {
				return nil, err
			}
			addrCh <- ln.Addr().String()
			return ln, nil
		},
	}
	done = make(chan int, 1)
	go func() { done <- run(ctx, a, []string{"serve"}) }()
	select {
	case addr = <-addrCh:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("serve didn't listen")
	}
	return addr, cancel, done, &errOut
}

func serveTLSClient(rootCAs *x509.CertPool, clientCert *tls.Certificate) *http.Client {
	tlsCfg := &tls.Config{RootCAs: rootCAs}
	if clientCert != nil {
		tlsCfg.Certificates = []tls.Certificate{*clientCert}
	}
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig:   tlsCfg,
		ForceAttemptHTTP2: true,
	}}
}

func getWithClient(t *testing.T, client *http.Client, target string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	return client.Do(req)
}

func TestServeTLS(t *testing.T) {
	t.Parallel()

	pki := newServeTestPKI(t)
	dir := t.TempDir()
	writeFile(t, dir, "cert.pem", string(pki.serverCertPEM))
	writeFile(t, dir, "key.pem", string(pki.serverKeyPEM))
	env := []string{
		"TRUEUP_DATA_DIR=" + t.TempDir(),
		"TRUEUP_WEB_BASE_URL=https://trueup.example.com",
		"TRUEUP_WEB_TLS_ENABLED=true",
		"TRUEUP_WEB_TLS_CERT_FILE=" + filepath.Join(dir, "cert.pem"),
		"TRUEUP_WEB_TLS_KEY_FILE=" + filepath.Join(dir, "key.pem"),
	}
	addr, cancel, done, stderr := startServeTLS(t, env)
	resp, err := getWithClient(t, serveTLSClient(pki.rootPool, nil), "https://"+addr+"/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
		t.Errorf("GET /healthz = %d %q", resp.StatusCode, body)
	}
	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("exit code = %d\nstderr: %s", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't stop after cancel")
	}
	if !strings.Contains(stderr.String(), "scheme=https") {
		t.Errorf("logs missing scheme=https:\n%s", stderr.String())
	}
}

func TestServeMTLS(t *testing.T) {
	t.Parallel()

	pki := newServeTestPKI(t)
	dir := t.TempDir()
	writeFile(t, dir, "cert.pem", string(pki.serverCertPEM))
	writeFile(t, dir, "key.pem", string(pki.serverKeyPEM))
	writeFile(t, dir, "ca.pem", string(pki.caPEM))
	env := []string{
		"TRUEUP_DATA_DIR=" + t.TempDir(),
		"TRUEUP_WEB_BASE_URL=https://trueup.example.com",
		"TRUEUP_WEB_TLS_ENABLED=true",
		"TRUEUP_WEB_TLS_CERT_FILE=" + filepath.Join(dir, "cert.pem"),
		"TRUEUP_WEB_TLS_KEY_FILE=" + filepath.Join(dir, "key.pem"),
		"TRUEUP_WEB_TLS_CLIENT_CA_FILE=" + filepath.Join(dir, "ca.pem"),
	}
	addr, cancel, done, stderr := startServeTLS(t, env)
	if resp, err := getWithClient(t, serveTLSClient(pki.rootPool, nil), "https://"+addr+"/healthz"); err == nil {
		_ = resp.Body.Close()
		t.Error("request without a client certificate succeeded")
	}
	resp, err := getWithClient(t, serveTLSClient(pki.rootPool, &pki.clientCert), "https://"+addr+"/healthz")
	if err != nil {
		t.Fatalf("GET /healthz with a client certificate: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("exit code = %d\nstderr: %s", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't stop after cancel")
	}
}

func TestServeTLSConfigError(t *testing.T) {
	t.Parallel()

	r := runCLI(t, nil, []string{"TRUEUP_DATA_DIR=" + t.TempDir(), "TRUEUP_WEB_TLS_ENABLED=true"}, "serve")
	if r.code != exitConfig {
		t.Fatalf("exit code = %d, want %d\nstderr: %s", r.code, exitConfig, r.stderr)
	}
	for _, want := range []string{"web.tls.cert_file", "web.tls.key_file"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, r.stderr)
		}
	}
}

func TestServeTLSBadCert(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeFile(t, dir, "cert.pem", "not a certificate\n")
	writeFile(t, dir, "key.pem", "not a key\n")
	r := runCLI(t, nil, []string{
		"TRUEUP_DATA_DIR=" + t.TempDir(),
		"TRUEUP_WEB_TLS_ENABLED=true",
		"TRUEUP_WEB_TLS_CERT_FILE=" + filepath.Join(dir, "cert.pem"),
		"TRUEUP_WEB_TLS_KEY_FILE=" + filepath.Join(dir, "key.pem"),
	}, "serve")
	if r.code != exitConfig {
		t.Fatalf("exit code = %d, want %d\nstderr: %s", r.code, exitConfig, r.stderr)
	}
	if !strings.Contains(r.stderr, "web.tls.cert_file") {
		t.Errorf("stderr missing web.tls.cert_file:\n%s", r.stderr)
	}
}

func TestWebTLSConfig(t *testing.T) {
	t.Parallel()

	pki := newServeTestPKI(t)
	cert, err := tls.X509KeyPair(pki.serverCertPEM, pki.serverKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(pki.caCertDER)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name           string
		in             config.WebTLS
		wantMin        uint16
		wantClientAuth tls.ClientAuthType
		wantErr        bool
	}{
		{name: "disabled", in: config.WebTLS{}},
		{name: "enabled without certificate", in: config.WebTLS{Enabled: true}, wantErr: true},
		{name: "TLS 1.2", in: config.WebTLS{Enabled: true, Cert: &cert, MinVersion: "1.2"}, wantMin: tls.VersionTLS12},
		{name: "TLS 1.3", in: config.WebTLS{Enabled: true, Cert: &cert, MinVersion: "1.3"}, wantMin: tls.VersionTLS13},
		{name: "unknown version", in: config.WebTLS{Enabled: true, Cert: &cert, MinVersion: "1.1"}, wantErr: true},
		{
			name: "mTLS",
			in: config.WebTLS{
				Enabled: true, Cert: &cert, MinVersion: "1.2",
				ClientCAFile: "ca.pem", ClientCAs: []*x509.Certificate{caCert},
			},
			wantMin: tls.VersionTLS12, wantClientAuth: tls.RequireAndVerifyClientCert,
		},
		{
			name: "mTLS without CAs",
			in: config.WebTLS{
				Enabled: true, Cert: &cert, MinVersion: "1.2", ClientCAFile: "ca.pem",
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := webTLSConfig(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Error("webTLSConfig succeeded, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("webTLSConfig: %v", err)
			}
			if !tt.in.Enabled {
				if got != nil {
					t.Errorf("webTLSConfig = %v, want nil", got)
				}
				return
			}
			if got.MinVersion != tt.wantMin {
				t.Errorf("MinVersion = %x, want %x", got.MinVersion, tt.wantMin)
			}
			if got.InsecureSkipVerify {
				t.Error("InsecureSkipVerify is true")
			}
			if got.ClientAuth != tt.wantClientAuth {
				t.Errorf("ClientAuth = %v, want %v", got.ClientAuth, tt.wantClientAuth)
			}
			if len(got.Certificates) != 1 {
				t.Errorf("Certificates = %d, want 1", len(got.Certificates))
			}
			if !slices.Contains(got.NextProtos, "h2") || !slices.Contains(got.NextProtos, "http/1.1") {
				t.Errorf("NextProtos = %v, want h2 and http/1.1", got.NextProtos)
			}
		})
	}
}

func TestServeHelpTLS(t *testing.T) {
	t.Parallel()

	r := runCLI(t, nil, nil, "help", "serve")
	if r.code != exitOK {
		t.Fatalf("exit code = %d", r.code)
	}
	for _, want := range []string{"web.tls.enabled", "web.tls.client_ca_file", "web.trusted_proxies", "mTLS"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("help missing %q:\n%s", want, r.stdout)
		}
	}
}
