# Step 29 decisions: `feat(web): support HTTPS, mTLS and trusted proxies`

Draft for the maintainer, 2026-12-20. No code written yet.

## State

- PR #65 (step 28) is merged as `445a7ef`; PR #66 (the step 29 handoff) is merged as `f0f57a8`; `main` is at `f0f57a8` and CI on `main` is green.
- Branch `feat/web-tls` created from `origin/main` (`f0f57a8`).
- Dependabot PR #63 (netbox-branching 1.2.5 in `internal/netboxtest/branching/requirements.txt`) is open and failing: `TestBranchingRequirements` and `TestProfile` expect `netboxtest.BranchingVersion` (1.2.4) to match the requirements file. The fix is to bump `BranchingVersion` to 1.2.5 alongside the requirements file; I can't push to the Dependabot branch. I'll leave #63 to the maintainer or open a separate PR if you prefer (see the question at the end).
- Step 29 is the second step of milestone 3. It adds TLS and mTLS to `serve`, trusted-proxy resolution for forwarded headers and client addresses, HSTS/Secure cookies/CSP upgrade, ADR 0050, tests and docs. No layout changes.

## Findings from the code and docs

- `internal/config/schema.go` has a declarative `settings` table; each setting has a key, kind, flag, default, usage and `apply` function. Kinds are `kindString`, `kindPath`, `kindFile`, `kindScalar`, `kindBool` and `kindSources`. There is no list-of-strings kind yet; `web.trusted_proxies` needs one. `kindFile` reads the file at load time (max 1 MiB) and `netbox.ca_bundle` validates PEM certificates in `caBundle` (`validate.go`).
- `internal/config/validate.go` `webBaseURL` warns when `web.listen` isn't loopback and `web.base_url` isn't `https`; with TLS enabled that warning must be suppressed, and a new warning is needed when TLS is enabled and `web.base_url` isn't `https`.
- `internal/config/config.go` `Web` has `Listen`, `BaseURL`, the three timeouts, `MaxRequestSize` and `Theme`. Add a `TLS` struct and `TrustedProxies`.
- `internal/web/web.go`: `Config` has `BaseURL`, `Theme`, timeouts, `MaxRequestSize`, `Logger`, hooks, `Now`, `Limits` and `testHandler`. `New` builds `http.Server` with timeouts, `ReadHeaderTimeout`, `MaxHeaderBytes` and `ErrorLog`. `Serve(ln)` calls `httpServer.Serve(ln)`. `routes()` builds the middleware chain: request ID → logging → security headers → recovery → cross-origin protection → body limit → rate limit → mux.
- `internal/web/middleware.go`: `clientIP(r)` parses `RemoteAddr`; the request ID middleware stores `clientIPKey` in the context. `securityHeaders` sets the CSP and other headers. `csp(r)` adds `upgrade-insecure-requests` when `s.secureCookies() || r.TLS != nil`.
- `internal/web/theme.go`: `secureCookies()` checks only `web.base_url` for `https://`; `handleTheme` sets the cookie's `Secure` flag from it.
- `internal/web/ratelimit.go`: `rateLimit` keys buckets by `clientIP(r)`; IPv6 is normalized to `/64` by `rateLimitSubject`.
- `cmd/netbox-trueup-ai/serve.go`: loads configuration, opens the store, builds `web.New`, listens through `a.listenFn` or `net.ListenConfig`, logs `"listening"` with the address and base URL, serves, and shuts down. Its help text still says the UI is served over plain HTTP until the TLS settings arrive.
- `internal/audit/audit.go`: `By.ClientAddress` already exists for web UI and webhook actions; `ActorKind` and `Through` are CLI-only until step 30. The resolved client address will feed `By.ClientAddress` from step 30.
- `internal/telemetry/log.go`: `slog` text or JSON; request logging in `internal/web/middleware.go` logs `client_ip`.
- `docs/architecture.md`: "Configuration" lists the web settings; "Web UI (M3)" describes the security controls; "Trust boundaries" B4 and B8 mention trusted proxies; "Package layout" lists `internal/web`.
- `docs/tooling.md` §3.5 already lists `crypto/tls` (standard library) for the HTTPS listener, mTLS client certificate verification and TLS 1.2 or later, with no third-party TLS library (ADR 0050).
- `docs/configuration.md` has the settings table and "Web UI" section; `docs/usage.md` has the `serve` section; `internal/web/README.md` has routes, middleware, security, themes, assets, shutdown and tests.
- `go.mod` declares Go 1.26.0; the toolchain is Go 1.27.5. `net/http` has `ServeTLS`, `crypto/tls` and `net/netip` are in the standard library; no new Go dependency is needed.
- Tests: `internal/web/web_test.go` uses `testServer` and `do`; `cmd/netbox-trueup-ai/serve_test.go` injects a listener through `app.listenFn`; `internal/config/schema_test.go` has a `samples` map and an exact flag list that must be updated; `validate_test.go` and `load_test.go` cover validation and layers. `internal/web` tests can use `Config.testHandler` at `/__test`.
- `http.Server.ServeTLS` clones `TLSConfig`, adds `http/1.1` to `NextProtos` if missing, uses `TLSConfig.Certificates` when present, wraps the listener and configures HTTP/2. Setting `NextProtos` to `h2` and `http/1.1` keeps HTTP/2 on. `ErrorLog` logs TLS handshake errors at warn through `slog.NewLogLogger`.

## Decisions to put to the maintainer

### 1. Settings names and defaults

**Recommendation:** add these settings to `internal/config/schema.go` and `docs/configuration.md`:

| Key | Env | Flag | Default | Values / bounds | Kind |
| --- | --- | --- | --- | --- | --- |
| `web.tls.enabled` | `TRUEUP_WEB_TLS_ENABLED` | `--web-tls-enabled` | `false` | `true` or `false` | process (declared only) |
| `web.tls.cert_file` | `TRUEUP_WEB_TLS_CERT_FILE` | `--web-tls-cert-file` | not set | path to a PEM certificate chain | process |
| `web.tls.key_file` | `TRUEUP_WEB_TLS_KEY_FILE` | `--web-tls-key-file` | not set | path to the matching PEM private key | process |
| `web.tls.client_ca_file` | `TRUEUP_WEB_TLS_CLIENT_CA_FILE` | `--web-tls-client-ca-file` | not set | path to PEM CA certificates for mTLS | process |
| `web.tls.min_version` | `TRUEUP_WEB_TLS_MIN_VERSION` | `--web-tls-min-version` | `1.2` | `1.2` or `1.3` | process |
| `web.trusted_proxies` | `TRUEUP_WEB_TRUSTED_PROXIES` | `--web-trusted-proxies` | empty | list of IPv4 or IPv6 CIDRs | runtime (step 36); declared only in step 29 |

- **Process vs runtime.** `web.tls.*` are process settings: the listener is built at startup, so changing them needs a restart. `web.trusted_proxies` is a runtime setting in step 36 (the settings page includes web/TLS/trusted proxies, and the middleware can read the list per request); in step 29 it is declared only, like `web.base_url` and `web.theme`.
- **File reading and validation.** `cert_file`, `key_file` and `client_ca_file` are `kindFile` settings: read at load time (at most 1 MiB each; relative paths in the config file are relative to the file's directory), so every command catches a broken TLS configuration and `serve` exits 3. `cert_file` must hold PEM `CERTIFICATE` blocks (leaf first, then intermediates); `key_file` must hold an unencrypted PEM private key matching the leaf certificate (`tls.X509KeyPair`); `client_ca_file` must hold at least one PEM certificate, with the same strictness as `netbox.ca_bundle` (every block a certificate, no truncated blocks). The key's content is never logged or shown; `config show` shows the path. Warn when the key file is readable by every user on the host, as for secret files.
- **Cross-setting rules.**
  - `web.tls.enabled` true requires both `cert_file` and `key_file`; an error names the missing setting or settings.
  - `cert_file` and `key_file` must be set together; setting only one is an error even when TLS is off.
  - When both are set, they are read and checked to match even when `web.tls.enabled` is false; when TLS is off, warn that they have no effect.
  - `client_ca_file` requires `web.tls.enabled`; otherwise it is an error, since mTLS would silently not be enforced.
  - `web.tls.min_version` must be `1.2` or `1.3`; anything else is an error.
  - `web.trusted_proxies`: each entry must be a CIDR (`netip.ParsePrefix`), IPv4 or IPv6. A bare IP is an error suggesting `/32` or `/128`. IPv4-mapped IPv6 prefixes are rejected with a message to use an IPv4 CIDR. Prefixes are normalized to the masked network. Warn when `0.0.0.0/0` or `::/0` is included, since that trusts every peer as a proxy.
- **List syntax.** In the config file, `web.trusted_proxies` is a YAML list of strings. `TRUEUP_WEB_TRUSTED_PROXIES` and `--web-trusted-proxies` take a comma-separated list (spaces around items trimmed; empty items rejected). `config show` prints the list as JSON, like `include` and `exclude`. Alternative: a JSON array in the environment, like `sources`; I recommend comma-separated because a list of CIDRs is simple and reads well in a flag or environment variable.
- **Warnings.**
  - `web.tls.enabled` true and `web.base_url` isn't `https` (unset or `http`): warn that redirects and callbacks won't use `https`.
  - Update the existing `web.listen` non-loopback warning: only warn when `web.tls.enabled` is false and `web.base_url` isn't `https`; with TLS on, the listener is HTTPS.
  - `web.tls.key_file` readable by every user on the host: warn.
  - `web.trusted_proxies` includes `0.0.0.0/0` or `::/0`: warn.
- **`serve` help.** Update the help text: HTTPS when `web.tls.enabled` is on, plain HTTP for an upstream reverse proxy otherwise; mTLS with `client_ca_file`; bad certificate, key or CA files are configuration errors (exit 3).

**Alternative:** make `web.trusted_proxies` a process setting too. I recommend runtime in step 36 because the settings page includes it and the middleware can read it per request; in step 29 it is declared only either way.

### 2. TLS listener and mTLS

**Recommendation:**

- `serve` builds a `*tls.Config` from `cfg.Settings.Web.TLS`:
  - `MinVersion`: `tls.VersionTLS12` for `1.2`, `tls.VersionTLS13` for `1.3`.
  - `Certificates`: the parsed certificate chain from `cert_file` and `key_file`.
  - When `client_ca_file` is set: `ClientAuth: tls.RequireAndVerifyClientCert` and `ClientCAs` a pool of the CA certificates from the file.
  - `NextProtos: []string{"h2", "http/1.1"}` so HTTP/2 stays on.
  - No `InsecureSkipVerify`; there is no way to turn certificate verification off anywhere.
- `web.Config` gets `TLSConfig *tls.Config`; `web.New` sets `http.Server.TLSConfig`; `Server.Serve(ln)` calls `httpServer.ServeTLS(ln, "", "")` when `TLSConfig` is set, and `httpServer.Serve(ln)` otherwise. `ServeTLS` clones the config, adds `http/1.1` if missing, uses `Certificates`, wraps the listener and configures HTTP/2. `serve` passes the built config; `internal/web` tests can pass a test `tls.Config` directly.
- `web.tls.enabled` false keeps plain HTTP on `web.listen` for an upstream reverse proxy, the default. No TLS config is built and `Serve` is unchanged.
- Certificates reload on restart in step 29; there is no SIGHUP or file watching. Document that rotating certificates, keys or the client CA needs a restart; a later step can add reload if needed.
- Bad certificate, key or CA files are configuration errors (exit 3) because configuration loading validates them. If building the `tls.Config` fails anyway, `serve` reports it as a configuration error too.
- TLS handshake errors, such as a client without a required certificate, are logged by `http.Server.ErrorLog` at warn through `slog.NewLogLogger`; they don't stop the server. A client without a certificate gets a TLS handshake failure, not an HTTP 403; that is standard mTLS.
- `serve` logs `"listening"` with `address`, `base_url` and `tls` (or `scheme`: `https` or `http`).

**Alternative:** wrap the listener with `tls.NewListener` and call `Serve`. I recommend `ServeTLS` because it configures HTTP/2 and handles `NextProtos` consistently.

### 3. Trusted proxy resolution

**Recommendation:**

- Parse `web.trusted_proxies` into `[]netip.Prefix` (masked, IPv4 and IPv6). An empty list trusts no proxy.
- Trust `X-Forwarded-For` and `X-Forwarded-Proto` only when the connection's `RemoteAddr` IP is in a trusted prefix. Parse `RemoteAddr` with `net.SplitHostPort` and `netip.ParseAddr`, unmap IPv4-mapped IPv6 and strip any IPv6 zone; if it can't be parsed, treat the peer as untrusted.
- `X-Forwarded-For`: collect all header lines (`r.Header.Values`), split each on commas and trim spaces. If any element is empty or not a valid bare IP (`netip.ParseAddr`, no zone, no port, no brackets), the header is malformed: ignore the whole header, use `RemoteAddr`, and log at debug with the remote address and reason, not the raw header, to avoid log injection and flooding. Otherwise walk from right to left, skipping addresses in trusted prefixes; the first untrusted address is the client; if all are trusted, use the leftmost. If the header is absent or empty, use `RemoteAddr`.
- `X-Forwarded-Proto`: trust only from a trusted proxy. Collect all header lines, split on commas and trim spaces; take the rightmost value; lower-case it; accept only `http` or `https`. If the rightmost value is anything else or empty, ignore the header and use the connection's scheme (`https` when `r.TLS != nil`, otherwise `http`), and log at debug. If the header is absent, use the connection's scheme.
- Never trust `X-Forwarded-Host`, `Forwarded`, `X-Real-IP` or any other forwarded header. Redirects keep using relative paths or `web.base_url`, never `Host` or `X-Forwarded-Host`.
- Resolve once per request in a middleware before logging and security headers (extend the request ID middleware or add a `clientInfo` middleware right after it): store the resolved client IP and scheme in the request context. `clientIP(r)` reads the context, falling back to `RemoteAddr` if absent; `scheme(r)` reads the context, falling back to `r.TLS != nil`. Logging (`client_ip`), rate limiting (`rateLimitSubject(clientIP(r))`), security headers (HSTS, Secure cookies, CSP), the theme cookie and later audit events (`audit.By.ClientAddress`, step 30+) all use the resolved values.
- IPv6 rate-limit normalization stays `/64`; logs and audit keep the full resolved address.
- **mTLS and forwarded headers.** In step 29, forwarded headers are trusted only from `web.trusted_proxies` CIDRs, not automatically from a verified mTLS client certificate. Step 34's proxy authentication accepts mTLS or a trusted CIDR per ADR 0046. If you want a verified mTLS client certificate to also make a peer trusted for forwarded headers, say so; I recommend keeping the CIDR check for forwarded headers in step 29 and letting step 34 decide identity-header trust (mTLS or CIDR).

**Alternatives:** trust `X-Forwarded-For` from any source when `web.trusted_proxies` is empty (rejected: spoofable); use the leftmost `X-Forwarded-For` address (rejected: client-controlled); accept ports or brackets in `X-Forwarded-For` (rejected: non-standard; malformed headers are ignored).

### 4. HSTS, Secure cookies and CSP

**Recommendation:**

- Define `isHTTPS(r)` as `web.base_url` is `https` or the resolved scheme is `https`.
- **HSTS.** Send `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains`, no `preload`) on every response when `isHTTPS(r)`; never on plain HTTP with no trusted HTTPS scheme. The value is fixed in step 29; no new settings.
- **Secure cookies.** Set `Secure` on cookies when `isHTTPS(r)` (the theme cookie now; session cookies in step 30+). `secureCookies(r)` replaces `secureCookies()`.
- **CSP.** Include `upgrade-insecure-requests` when `isHTTPS(r)`; otherwise the base CSP. Replace the current `secureCookies() || r.TLS != nil` check with `isHTTPS(r)`.
- **Redirects.** Keep using relative paths or `web.base_url`; never `Host` or `X-Forwarded-Host`. Add a test that a request with a hostile `Host` or `X-Forwarded-Host` still redirects locally.
- **Behind a proxy.** When `web.base_url` is `https` and the proxy terminates TLS and forwards HTTP, `isHTTPS(r)` is true from `web.base_url` even without `web.trusted_proxies`; HSTS, Secure cookies and CSP upgrade are sent, which is correct for the browser. When `web.base_url` is unset and the proxy forwards HTTP, configure `web.trusted_proxies` and have the proxy send `X-Forwarded-Proto: https` so `isHTTPS(r)` is true; otherwise cookies aren't `Secure` and HSTS isn't sent. Document this.

**Alternative:** send HSTS only when the connection itself is TLS (`r.TLS != nil` or a trusted `X-Forwarded-Proto: https`), not when `web.base_url` is `https`. I recommend including `web.base_url` `https` because the browser reaches the UI over HTTPS at the proxy even if the proxy-to-TrueUp hop is HTTP, and step 28's decision already tied Secure cookies to `web.base_url`.

### 5. ADR 0050

**Recommendation:** write `docs/adr/0050-https-mtls-and-trusted-proxies.md` (title: "Serve HTTPS directly or behind a trusted proxy, with mTLS and forwarded headers") recording:

- direct HTTPS (`web.tls.enabled`) or an upstream reverse proxy (the default, plain HTTP on loopback);
- TLS 1.2 minimum, configurable to 1.3, with `crypto/tls` from the standard library and no third-party TLS library;
- mTLS with `web.tls.client_ca_file`: `RequireAndVerifyClientCert` and a client CA pool, for proxy-to-TrueUp mTLS;
- trusted proxy CIDRs (`web.trusted_proxies`), IPv4 and IPv6, with forwarded headers trusted only from them;
- `X-Forwarded-For` walked right to left, skipping trusted addresses; `X-Forwarded-Proto` rightmost value, only `http` or `https`; malformed headers ignored; `X-Forwarded-Host` never trusted; redirects use `web.base_url`;
- HSTS (`max-age=31536000`, no `includeSubDomains` or `preload` by default), Secure cookies and CSP `upgrade-insecure-requests` when `web.base_url` is `https` or the resolved scheme is `https`;
- no `InsecureSkipVerify` and no way to turn off certificate verification;
- certificates reload by restart in step 29;
- the resolved client address feeds logging, rate limiting and audit;
- proxy authentication (step 34) uses mTLS or a trusted CIDR per ADR 0046.

Consequences: good, because the defaults are safe, it works behind proxies and with mTLS, and it adds no dependency; bad, because the trust boundary must be configured correctly, the proxy must strip client-supplied forwarded and identity headers, certificate rotation needs a restart, and mTLS handshake failures are TLS-level rather than HTTP. Alternatives considered: TLS termination only at the proxy (no direct HTTPS), trusting forwarded headers from any source, an `InsecureSkipVerify` option, hot reload, and trusting `X-Forwarded-Host`.

### 6. Tests and mutations

**Recommendation:**

- **`internal/config`:** settings names, environment variables and flags; update the `samples` map and the exact flag list; validation tests for TLS enabled without certificate or key, certificate and key mismatch, only one of certificate or key, `client_ca_file` without TLS, invalid `min_version`, invalid CIDRs, a bare IP, an IPv4-mapped IPv6 prefix, unreadable or malformed certificate, key and CA files, the world-readable key warning, the TLS-enabled-with-non-https-base-URL warning, the `web.listen` warning suppressed when TLS is enabled, and the `0.0.0.0/0` warning; `web.trusted_proxies` from a YAML list, a comma-separated environment variable and a comma-separated flag; `config show` text and JSON.
- **`internal/web`:** `httptest` TLS server with a generated self-signed certificate (or `httptest.NewUnstartedServer` with `TLS`), client certificates (trusted CA, untrusted CA, no certificate), TLS minimum version (a client capped at TLS 1.1 fails with minimum 1.2; a client capped at TLS 1.2 fails with minimum 1.3), HTTP/2 stays on (`resp.ProtoMajor == 2`), trusted and untrusted `X-Forwarded-For` and `X-Forwarded-Proto`, rightmost untrusted resolution, all-trusted leftmost, malformed `X-Forwarded-For` ignored, invalid `X-Forwarded-Proto` ignored, `X-Forwarded-Host` ignored, client address in logs and the rate-limit key, HSTS present and absent, the Secure cookie flag, CSP `upgrade-insecure-requests`, and redirects with a hostile `Host` or `X-Forwarded-Host`.
- **`cmd`:** a `serve` TLS listener test (generated certificate and key, an HTTPS client trusting the certificate, `GET /healthz`), an mTLS test (a client certificate is required), a bad certificate or key configuration error with exit 3, and the help text.
- **Mutations** in `.cache/step29/mutate.py`: break the trusted-proxy check (trust `X-Forwarded-For` from any `RemoteAddr`), HSTS (remove the header or send it on plain HTTP), Secure cookies (drop `Secure` or ignore the resolved scheme), client address resolution (use the leftmost address or `RemoteAddr`), TLS minimum version (ignore the setting or set TLS 1.0), and the client-certificate requirement (`NoClientCert` or `RequestClientCert` instead of `RequireAndVerifyClientCert`). Add mutations for `X-Forwarded-Proto` trusted from an untrusted source, `X-Forwarded-Host` used in a redirect, `upgrade-insecure-requests` always or never, certificate and key mismatch not checked, and `client_ca_file` without TLS allowed. Run each in a copy under `.cache/mut` and see the tests fail.

**Alternative:** use `httptest.NewTLSServer` for the web tests. It is simpler, but its certificate is for `example.com` and it doesn't test our `tls.Config` building; I recommend generating certificates and testing `Server.Serve` with our config, plus `httptest` for handler-level tests.

### 7. Docs

**Recommendation:**

- `docs/configuration.md`: new settings rows, the "Web UI" section (TLS, mTLS, trusted proxies, HSTS, Secure cookies, client address), and an example config with `web.tls` and `web.trusted_proxies`.
- `docs/architecture.md`: "Configuration" (new settings), "Web UI (M3)" security controls (TLS, mTLS, trusted proxies, client address), "Trust boundaries" B4 and B8 (mTLS, trusted CIDR, forwarded headers), and "Package layout" (no new package).
- `docs/usage.md`: the `serve` section (HTTPS, mTLS, trusted proxies) and a Kubernetes deployment with a proxy and mTLS (a proxy terminating TLS and forwarding to TrueUp over mTLS or HTTP on loopback; `web.base_url` `https`; `web.trusted_proxies` for the proxy's pod CIDR; `X-Forwarded-For` and `X-Forwarded-Proto`; a client certificate secret mount; `web.tls.client_ca_file`; the proxy must strip client-supplied `X-Forwarded-*` and identity headers; the direct HTTPS alternative).
- `internal/web/README.md`: TLS and trusted proxies, the middleware chain update (client address and scheme resolution), the security section (HSTS, Secure cookies, CSP upgrade), and tests.
- `docs/adr/0050-*.md`: the ADR.
- `docs/roadmap.md`: mark step 29 done with the PR number after the PR opens.
- `docs/handoff/decisions/step29-https-proxies-decisions.md`: record the answers; add a row to `docs/handoff/decisions/README.md`.
- `docs/handoff/state/step29/declined.md`: running list of declined review items.
- `docs/handoff/next-step.md`: update for step 30 at the end of the step.

## Summary of recommendations

1. **Settings:** six new keys; `web.tls.*` process settings, `web.trusted_proxies` runtime in step 36; certificate, key and CA files read and validated at load; strict cross-setting rules; warnings for a non-https base URL, a world-readable key and `0.0.0.0/0`.
2. **TLS:** `serve` builds the `tls.Config` (minimum 1.2 or 1.3, certificate, client CA with `RequireAndVerifyClientCert`, `NextProtos` `h2` and `http/1.1`); `web.Server.Serve` uses `ServeTLS`; no `InsecureSkipVerify`; restart to reload; bad files exit 3.
3. **Trusted proxies:** CIDR list; trust `X-Forwarded-For` and `X-Forwarded-Proto` only from a trusted `RemoteAddr`; walk `X-Forwarded-For` right to left; rightmost `X-Forwarded-Proto`; malformed headers ignored; never trust `X-Forwarded-Host`; resolved client IP and scheme in the context for logging, rate limits, headers, cookies and later audit.
4. **HSTS, Secure cookies and CSP:** `isHTTPS(r)` is `web.base_url` `https` or the resolved scheme `https`; HSTS `max-age=31536000`; Secure cookies; CSP `upgrade-insecure-requests`; redirects use relative paths or `web.base_url`.
5. **ADR 0050:** records the above.
6. **Tests and mutations:** as listed.
7. **Docs:** as listed.

## Question for the maintainer

- Dependabot PR #63: should I open a separate PR bumping `netboxtest.BranchingVersion` and `internal/netboxtest/branching/requirements.txt` to 1.2.5 (and you close #63), or will you handle #63? I can't push to the Dependabot branch.
