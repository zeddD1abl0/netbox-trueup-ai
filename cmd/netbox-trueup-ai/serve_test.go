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
