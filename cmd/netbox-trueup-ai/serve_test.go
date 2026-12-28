package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth/oidctest"
)

func TestServeStartsAndShutsDown(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	addrCh := make(chan string, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out, errOut bytes.Buffer
	a := &app{
		stdout:            &out,
		stderr:            &errOut,
		environ:           []string{"TRUEUP_DATA_DIR=" + dataDir},
		defaultConfigFile: filepath.Join(t.TempDir(), "absent.yaml"),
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
	done := make(chan int, 1)
	go func() { done <- run(ctx, a, []string{"serve", "--web-listen", "127.0.0.1:8080"}) }()

	var addr string
	select {
	case addr = <-addrCh:
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't listen")
	}

	resp, err := get(t, "http://"+addr+"/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok\n" {
		t.Errorf("GET /healthz = %d %q", resp.StatusCode, body)
	}

	resp, err = get(t, "http://"+addr+"/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "Set up NetBox TrueUp AI") {
		t.Errorf("GET / = %d, body missing setup page", resp.StatusCode)
	}

	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("exit code = %d\nstderr: %s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't stop after cancel")
	}
	for _, want := range []string{"listening", "shutting down", "http server stopped", "store closed", "shutdown complete"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("logs missing %q:\n%s", want, errOut.String())
		}
	}
}

func get(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

func TestServeListenError(t *testing.T) {
	t.Parallel()

	r := runCLIApp(t, nil, func(a *app) {
		a.listenFn = func(context.Context, string, string) (net.Listener, error) {
			return nil, errors.New("address already in use")
		}
	}, []string{"TRUEUP_DATA_DIR=" + t.TempDir()}, "serve")
	if r.code != exitFailure {
		t.Fatalf("exit code = %d, want %d\nstderr: %s", r.code, exitFailure, r.stderr)
	}
	if !strings.Contains(r.stderr, "listen on 127.0.0.1:8080: address already in use") {
		t.Errorf("stderr = %q", r.stderr)
	}
}

func TestServeConfigError(t *testing.T) {
	t.Parallel()

	r := runCLI(t, nil, []string{"TRUEUP_DATA_DIR=" + t.TempDir()}, "serve", "--web-listen", "bad")
	if r.code != exitConfig {
		t.Fatalf("exit code = %d, want %d\nstderr: %s", r.code, exitConfig, r.stderr)
	}
	if !strings.Contains(r.stderr, "web.listen") {
		t.Errorf("stderr = %q", r.stderr)
	}
}

func TestServeStoreError(t *testing.T) {
	t.Parallel()

	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := runCLI(t, nil, []string{"TRUEUP_DATA_DIR=" + notADir}, "serve")
	if r.code != exitFailure {
		t.Fatalf("exit code = %d, want %d\nstderr: %s", r.code, exitFailure, r.stderr)
	}
	if !strings.Contains(r.stderr, "open the database") {
		t.Errorf("stderr = %q", r.stderr)
	}
}

// TestServeWithOIDCOnly checks that serve starts with local sign-in off and
// OpenID Connect on, builds the client, and serves the OIDC start route.
func TestServeWithOIDCOnly(t *testing.T) {
	t.Parallel()

	p := oidctest.New(t)
	dataDir := t.TempDir()
	addrCh := make(chan string, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out, errOut bytes.Buffer
	a := &app{
		stdout: &out,
		stderr: &errOut,
		environ: []string{
			"TRUEUP_DATA_DIR=" + dataDir,
			"TRUEUP_AUTH_LOCAL_ENABLED=false",
			"TRUEUP_AUTH_OIDC_ENABLED=true",
			"TRUEUP_AUTH_OIDC_ISSUER=" + p.URL(),
			"TRUEUP_AUTH_OIDC_CLIENT_ID=trueup",
			"TRUEUP_AUTH_OIDC_CLIENT_SECRET=example-secret",
			"TRUEUP_WEB_BASE_URL=https://trueup.example.com",
		},
		defaultConfigFile: filepath.Join(t.TempDir(), "absent.yaml"),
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
	done := make(chan int, 1)
	go func() { done <- run(ctx, a, []string{"serve", "--web-listen", "127.0.0.1:8080"}) }()

	var addr string
	select {
	case addr = <-addrCh:
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't listen")
	}

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/auth/oidc/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /auth/oidc/start: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("GET /auth/oidc/start = %d, want 303 to the provider", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); !strings.HasPrefix(loc, p.URL()+"/authorize") {
		t.Errorf("GET /auth/oidc/start Location = %q, want the provider's authorize endpoint", loc)
	}

	cancel()
	select {
	case code := <-done:
		if code != exitOK {
			t.Fatalf("exit code = %d\nstderr: %s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't stop after cancel")
	}
	logs := errOut.String()
	if !strings.Contains(logs, "OpenID Connect sign-in enabled") || !strings.Contains(logs, "client_id=trueup") {
		t.Errorf("logs don't say OpenID Connect is enabled:\n%s", logs)
	}
	if strings.Contains(logs, "example-secret") {
		t.Errorf("logs repeat the client secret:\n%s", logs)
	}
}

func TestServeHelp(t *testing.T) {
	t.Parallel()

	r := runCLI(t, nil, nil, "help", "serve")
	if r.code != exitOK {
		t.Fatalf("exit code = %d", r.code)
	}
	for _, want := range []string{"0  The server stopped cleanly", "1  The server couldn't listen", "3  The configuration is invalid"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("help missing %q:\n%s", want, r.stdout)
		}
	}
}
