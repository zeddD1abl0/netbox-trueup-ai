package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/web"
)

// defaultShutdownTimeout is how long serve waits for active requests to
// finish before closing the server.
const defaultShutdownTimeout = 15 * time.Second

func newServeCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Serve the web UI",
		Long: `Serve NetBox TrueUp AI's web UI on the address web.listen names.

People sign in with local accounts while auth.local.enabled is true and with
OpenID Connect while auth.oidc.enabled is true; at least one must be on.
OpenID Connect discovery runs on the first sign-in attempt, not at startup.

By default the web UI is served over plain HTTP for an upstream reverse proxy.
With web.tls.enabled, serve listens with HTTPS directly, using web.tls.cert_file
and web.tls.key_file; with web.tls.client_ca_file, clients must present a
certificate signed by that CA (mTLS). Forwarded headers are trusted only from
web.trusted_proxies. The database is opened and migrated at startup and closed
on shutdown.

Exit codes:
		0  The server stopped cleanly after an interrupt.
		1  The server couldn't listen, serve or shut down cleanly, or the database
		   couldn't be opened or closed.
		3  The configuration is invalid, including a certificate, key or CA file
		   that can't be read or used, or no sign-in method is enabled.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.serve(cmd)
		},
	}
}

func (a *app) serve(cmd *cobra.Command) error {
	ctx := cmd.Context()
	cfg, err := a.loadConfig(cmd)
	if err != nil {
		return err
	}
	// serve needs a way for people to sign in: local accounts, OpenID
	// Connect, or both. SAML and proxy authentication arrive in later
	// steps (docs/adr/0046-sign-in-methods-and-proxy-authentication.md).
	if !cfg.Settings.Auth.Local.Enabled && !cfg.Settings.Auth.OIDC.Enabled {
		return configError{errors.New("no sign-in method is enabled: set auth.local.enabled or auth.oidc.enabled to true; SAML and proxy authentication arrive in later steps")}
	}
	var oidcClient *auth.OIDC
	if cfg.Settings.Auth.OIDC.Enabled {
		o := cfg.Settings.Auth.OIDC
		oidcClient, err = auth.NewOIDC(auth.OIDCConfig{
			Issuer:       o.Issuer,
			ClientID:     o.ClientID,
			ClientSecret: o.ClientSecret.Reveal(),
			Scopes:       o.Scopes,
			GroupsClaim:  o.GroupsClaim,
			RedirectURL:  o.RedirectURLFor(cfg.Settings.Web.BaseURL),
		})
		if err != nil {
			return configError{fmt.Errorf("configure OpenID Connect: %w", err)}
		}
		a.logger.Info("OpenID Connect sign-in enabled", "issuer", o.Issuer, "client_id", o.ClientID)
	}
	s, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return err
	}
	closed := false
	closeStore := func() error {
		if closed {
			return nil
		}
		closed = true
		return s.Close()
	}
	defer func() {
		if err := closeStore(); err != nil {
			a.logger.Error("close the database", "error", err)
		}
	}()

	// Expired sessions go away at startup and hourly, so that the store
	// doesn't keep hashes of sessions nobody can use any more.
	if n, err := s.DeleteExpiredSessions(ctx, time.Now()); err != nil {
		a.logger.Warn("delete expired sessions", "error", err)
	} else if n > 0 {
		a.logger.Info("deleted expired sessions", "count", n)
	}
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				n, err := s.DeleteExpiredSessions(ctx, now)
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					a.logger.Warn("delete expired sessions", "error", err)
				} else if n > 0 {
					a.logger.Info("deleted expired sessions", "count", n)
				}
			}
		}
	}()

	tlsConfig, err := webTLSConfig(cfg.Settings.Web.TLS)
	if err != nil {
		return configError{fmt.Errorf("configure TLS: %w", err)}
	}
	srv, err := web.New(web.Config{
		BaseURL:           cfg.Settings.Web.BaseURL,
		Theme:             cfg.Settings.Web.Theme,
		ReadTimeout:       cfg.Settings.Web.ReadTimeout,
		WriteTimeout:      cfg.Settings.Web.WriteTimeout,
		IdleTimeout:       cfg.Settings.Web.IdleTimeout,
		MaxRequestSize:    cfg.Settings.Web.MaxRequestSize,
		TLSConfig:         tlsConfig,
		TrustedProxies:    cfg.Settings.Web.TrustedProxies,
		Logger:            a.logger,
		Auth:              s,
		OIDC:              oidcClient,
		Session:           cfg.Settings.Auth.Session,
		LocalEnabled:      cfg.Settings.Auth.Local.Enabled,
		PasswordMinLength: cfg.Settings.Auth.Password.MinLength,
	})
	if err != nil {
		return fmt.Errorf("create web server: %w", err)
	}

	listen := a.listenFn
	if listen == nil {
		listen = func(ctx context.Context, network, addr string) (net.Listener, error) {
			var lc net.ListenConfig
			return lc.Listen(ctx, network, addr)
		}
	}
	ln, err := listen(ctx, "tcp", cfg.Settings.Web.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Settings.Web.Listen, err)
	}
	defer func() { _ = ln.Close() }()
	scheme := "http"
	if tlsConfig != nil {
		scheme = "https"
	}
	a.logger.Info("listening", "address", ln.Addr().String(), "base_url", cfg.Settings.Web.BaseURL, "scheme", scheme)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serve: %w", err)
		}
		return nil
	case <-ctx.Done():
		a.logger.Info("shutting down")
		timeout := a.shutdownTimeout
		if timeout <= 0 {
			timeout = defaultShutdownTimeout
		}
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		defer cancel()
		forced := false
		if err := srv.Shutdown(shutdownCtx); err != nil {
			forced = true
			a.logger.Warn("http server did not drain in time; closing", "error", err)
			if closeErr := srv.Close(); closeErr != nil {
				a.logger.Warn("close http server", "error", closeErr)
			}
		}
		a.logger.Info("http server stopped")
		// Step 37 stops the job worker here, before the store closes.
		if err := closeStore(); err != nil {
			return fmt.Errorf("close the database: %w", err)
		}
		a.logger.Info("store closed")
		if forced {
			return fmt.Errorf("http server did not drain within %s", timeout)
		}
		a.logger.Info("shutdown complete")
		return nil
	}
}

// webTLSConfig builds the HTTPS listener's TLS configuration from the
// settings, or returns nil when TLS is off.
func webTLSConfig(t config.WebTLS) (*tls.Config, error) {
	if !t.Enabled {
		return nil, nil
	}
	if t.Cert == nil {
		return nil, errors.New("web.tls.enabled is on but no certificate and key were loaded")
	}
	var minVersion uint16
	switch t.MinVersion {
	case "1.2", "":
		minVersion = tls.VersionTLS12
	case "1.3":
		minVersion = tls.VersionTLS13
	default:
		return nil, fmt.Errorf("unknown web.tls.min_version %q", t.MinVersion)
	}
	cfg := &tls.Config{
		MinVersion:   minVersion,
		Certificates: []tls.Certificate{*t.Cert},
		NextProtos:   []string{"h2", "http/1.1"},
	}
	if t.ClientCAFile != "" {
		if len(t.ClientCAs) == 0 {
			return nil, errors.New("web.tls.client_ca_file is set but no CA certificates were loaded")
		}
		pool := x509.NewCertPool()
		for _, cert := range t.ClientCAs {
			pool.AddCert(cert)
		}
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
		cfg.ClientCAs = pool
	}
	return cfg, nil
}
