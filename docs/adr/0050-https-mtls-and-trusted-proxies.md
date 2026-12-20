---
status: accepted
date: 2026-12-20
decision-makers: "@zeddD1abl0"
---

# Serve HTTPS directly or behind a trusted proxy, with mTLS and forwarded headers

## Context and problem

The web UI must work both directly over HTTPS and behind an upstream reverse proxy, which is the default deployment. In Kubernetes and similar setups the proxy may authenticate to TrueUp with a client certificate (mTLS), and TrueUp needs the real client address and scheme from the proxy's forwarded headers for logging, rate limiting, audit events, HSTS and Secure cookies. Forwarded headers are easy to forge when the proxy is bypassed or misconfigured, so they must never be trusted by default or from an untrusted source.

## Decision drivers

- Safe defaults: plain HTTP on loopback behind a proxy, no trust in forwarded headers unless configured.
- Work behind reverse proxies and with mTLS between the proxy and TrueUp.
- Use the standard library's `crypto/tls`, with no third-party TLS library and no way to turn certificate verification off.
- Resolve the client address from the rightmost untrusted address in `X-Forwarded-For`, so a client can't spoof it.
- HSTS, Secure cookies and the Content Security Policy's `upgrade-insecure-requests` follow `web.base_url` and the resolved scheme.
- Never trust `X-Forwarded-Host`; redirects use `web.base_url` or relative paths.

## Considered options

1. Direct HTTPS or an upstream reverse proxy, TLS 1.2 minimum, mTLS with a client CA, trusted proxy CIDRs, and forwarded headers trusted only from those proxies.
2. TLS termination only at the proxy, with no direct HTTPS listener.
3. Trust forwarded headers from any source when a proxy is used.
4. Add an `InsecureSkipVerify` option for testing or private CAs.

## Decision

Chosen option: "Direct HTTPS or an upstream reverse proxy, TLS 1.2 minimum, mTLS with a client CA, trusted proxy CIDRs, and forwarded headers trusted only from those proxies."

- **Settings.** `web.tls.enabled` (default `false`, for an upstream reverse proxy), `web.tls.cert_file`, `web.tls.key_file`, `web.tls.client_ca_file` (mTLS), `web.tls.min_version` (default `1.2`, values `1.2` or `1.3`) and `web.trusted_proxies` (IPv4 and IPv6 CIDRs, default empty). `web.tls.*` are process settings; `web.trusted_proxies` is a runtime setting in step 36. Certificate, key and CA files are read and validated when settings load, so a bad file is a configuration error (exit 3).
- **TLS listener.** `serve` builds a `tls.Config` with `MinVersion` from `web.tls.min_version`, the certificate chain from `cert_file` and `key_file`, and, when `client_ca_file` is set, `ClientAuth: tls.RequireAndVerifyClientCert` with `ClientCAs` from the file. `NextProtos` keeps HTTP/2 on. There is no `InsecureSkipVerify` and no way to turn certificate verification off. Certificates reload on restart in step 29; there is no hot reload.
- **Trusted proxies.** `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only when the connection's `RemoteAddr` is in a `web.trusted_proxies` CIDR. `X-Forwarded-For` is walked from right to left, skipping trusted addresses; the first untrusted address is the client, or the leftmost if all are trusted. Every address is validated; a malformed header is ignored and `RemoteAddr` is used. `X-Forwarded-Proto` is trusted only from a trusted proxy; its rightmost value is used, and only `http` or `https` is accepted. `X-Forwarded-Host`, `Forwarded` and `X-Real-IP` are never trusted. Redirects use relative paths or `web.base_url`, never `Host` or `X-Forwarded-Host`.
- **Client address and scheme.** The resolved client address and scheme are stored in the request context and used for structured logging, rate limiting, security headers, cookies and, from step 30, audit events. IPv6 rate-limit buckets stay normalized to `/64`; logs and audit keep the full address.
- **HSTS, Secure cookies and CSP.** When `web.base_url` is `https` or the resolved scheme is `https`, responses carry `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains` or `preload` by default), cookies carry `Secure`, and the Content Security Policy includes `upgrade-insecure-requests`. HSTS is never sent on plain HTTP with no trusted HTTPS scheme.
- **Proxy authentication.** Step 34's proxy authentication accepts mTLS or a trusted CIDR per [ADR 0046](0046-sign-in-methods-and-proxy-authentication.md). In step 29, forwarded headers are trusted only from `web.trusted_proxies` CIDRs, not automatically from a verified mTLS client certificate.

### Consequences

- Good, because the defaults are safe: plain HTTP on loopback behind a proxy, and forwarded headers ignored unless trusted proxies are configured.
- Good, because direct HTTPS, upstream proxies and mTLS between the proxy and TrueUp all work, with no new dependency.
- Good, because the client address is resolved from the rightmost untrusted address, so a client can't spoof it through a trusted proxy.
- Bad, because the trust boundary must be configured correctly, and the proxy must strip client-supplied forwarded and identity headers.
- Bad, because certificate rotation needs a restart in step 29.
- Bad, because mTLS handshake failures are TLS-level errors, not HTTP responses, and are logged at warn.

## Pros and cons of the options

### Direct HTTPS or an upstream proxy, with mTLS and trusted proxy CIDRs

- Good, because it covers both direct HTTPS and the common reverse-proxy deployment, including Kubernetes with mTLS.
- Good, because forwarded headers are trusted only from configured proxies, and the client address is resolved safely.
- Bad, because operators must configure `web.trusted_proxies` and keep the proxy's header handling correct.

### TLS termination only at the proxy

- Good, because TrueUp never handles certificates or private keys.
- Bad, because small installations and direct HTTPS deployments can't use it, and the maintainer asked for direct HTTPS support.

### Trust forwarded headers from any source

- Good, because it is simple to configure.
- Bad, because anyone who can reach TrueUp directly can forge the client address and scheme, and proxy authentication headers would be forgeable too.

### An `InsecureSkipVerify` option

- Good, because it would make testing with self-signed certificates easier.
- Bad, because it turns off certificate verification, which is exactly the kind of option that gets left on in production. Tests trust a test CA instead.

## More information

- [ADR 0012](0012-layered-configuration.md): layered configuration.
- [ADR 0018](0018-cli-conventions.md): exit codes, including configuration errors.
- [ADR 0045](0045-web-ui-side-navigation-and-themes.md): the web UI and its security controls.
- [ADR 0046](0046-sign-in-methods-and-proxy-authentication.md): sign-in methods and proxy authentication.
- [docs/architecture.md](../architecture.md#web-ui-m3): the web UI design and trust boundaries.
- [docs/configuration.md](../configuration.md#web-ui): the settings.
- [docs/usage.md](../usage.md#serve-the-web-ui): running the server, including Kubernetes with a proxy and mTLS.
- [docs/tooling.md](../tooling.md#35-web-ui): `crypto/tls` from the standard library.
