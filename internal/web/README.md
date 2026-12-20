# internal/web

The web UI's HTTP server, middleware, templates, themes and embedded assets
([ADR 0045](../../docs/adr/0045-web-ui-side-navigation-and-themes.md)).

Step 28 serves the shell: the setup page, `/healthz`, the theme switcher and
the bundled JavaScript and CSS. Data routes arrive from step 30.

## Routes

All routes are mounted under the path of `web.base_url`, if it has one (for
example `/trueup`). With no base URL they are at the root.

| Route | Methods | What it does |
| --- | --- | --- |
| `/` | `GET`, `HEAD` | The setup page, explaining `netbox-trueup-ai user create --admin` until step 30 adds sign-in. |
| `/healthz` | `GET`, `HEAD` | Liveness probe: `200` with `ok\n`, no authentication, no store access, `Cache-Control: no-store`. |
| `/theme` | `POST` | Stores the chosen theme in the `trueup_theme` cookie (and the user's preference from step 30) and redirects 303 to a validated local `next` path. |
| `/assets/<name>` | `GET`, `HEAD` | One file from the embedded bundle (`app.js`, `app.css`), with an ETag and `Cache-Control: no-cache`. Only top-level files are served. |

Everything else is a 404 rendered in the shell layout. Wrong methods get a 405
with an `Allow` header.

## Middleware

The chain, outermost first:

1. **Request ID** — a random `X-Request-ID` header and request context value.
2. **Client address and scheme** — resolves the client address and scheme once
   per request. `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only when
   the connection's remote address is in `web.trusted_proxies`; otherwise the
   remote address and the connection's scheme are used. `X-Forwarded-For` is
   walked from right to left, skipping trusted addresses; the first untrusted
   address is the client, or the leftmost if all are trusted. A malformed
   header is ignored and the remote address is used. `X-Forwarded-Proto` takes
   the rightmost value, and only `http` or `https` is accepted.
   `X-Forwarded-Host`, `Forwarded` and `X-Real-IP` are never trusted. The
   resolved values are stored in the request context for logging, rate limits,
   security headers, cookies and later audit events.
3. **Structured logging** — one `slog` record per request with method, path
   (no query), status, duration, request ID and the resolved client IP.
   Successful `/healthz` probes log at debug.
4. **Security headers** — the Content Security Policy, `X-Content-Type-Options:
   nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`,
   `Permissions-Policy`, `Cross-Origin-Opener-Policy: same-origin`,
   `Cross-Origin-Resource-Policy: same-origin`, `Cache-Control: no-store` for
   HTML, and `Strict-Transport-Security: max-age=31536000` when HTTPS.
5. **Recovery** — a panic is logged with its stack and returns a minimal 500
   page with the request ID, never the panic text.
6. **Cross-origin protection** — `http.CrossOriginProtection` refuses
   state-changing cross-origin browser requests. When `web.base_url` is set,
   its origin is trusted so a reverse proxy that rewrites `Host` still allows
   same-origin form posts.
7. **Body limit** — `http.MaxBytesReader` caps every request body at
   `web.max_request_size`; an oversized body gets a 413.
8. **Rate limit** — per-route token buckets, keyed by the resolved client
   address (IPv6 normalized to /64) or session. `/theme` allows 10 a minute per
   address; sign-in (step 30) and live edit (step 41) add their own limits. A
   refused request gets a 429 with `Retry-After`.

The limiter is in-process and single-node in M3. M6 moves rate limits to
shared state so they apply across replicas.

## TLS and trusted proxies

`web.Config.TLSConfig`, when set, makes `Server.Serve` use
`http.Server.ServeTLS` with HTTP/2 kept on; nil serves plain HTTP for an
upstream reverse proxy. `serve` builds the `tls.Config` from `web.tls.*`:
`MinVersion` is TLS 1.2 or 1.3, `Certificates` comes from `cert_file` and
`key_file`, and `client_ca_file` sets `ClientAuth:
tls.RequireAndVerifyClientCert` with a client CA pool. There is no
`InsecureSkipVerify`; certificates reload on restart. `web.Config.TrustedProxies`
is the parsed `web.trusted_proxies` list. See
[ADR 0050](../../docs/adr/0050-https-mtls-and-trusted-proxies.md).

## Security

- The Content Security Policy is `default-src 'self'; script-src 'self';
  style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self';
  object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors
  'none'`, plus `upgrade-insecure-requests` when `web.base_url` is `https` or
  the resolved scheme is `https`. There are no inline scripts or styles and no
  `unsafe-eval`.
- HSTS is `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains`
  or `preload` by default) when `web.base_url` is `https` or the resolved
  scheme is `https`; it is never sent on plain HTTP with no trusted HTTPS
  scheme.
- htmx is configured by the `<meta name="htmx-config">` tag with
  `allowEval: false` and `allowScriptTags: false`. Use only declarative htmx
  attributes; no `hx-on`, no `js:` values and no third-party extensions
  without review.
- templ escapes all output. Templates must not use `style="..."` attributes or
  inline event handlers; use classes in `assets/src/components.css`.
- CodeMirror 6 injects styles at runtime; step 41 settles how the CSP allows
  them (SHA-256 hashes or a nonce) and records it in ADR 0051.
- Cookies are `HttpOnly`, `SameSite=Lax`, and `Secure` when `web.base_url` is
  `https` or the resolved scheme is `https`. Redirects use `web.base_url` and
  validated local paths, never the `Host` or `X-Forwarded-Host` header.

## Themes

Three built-in themes are CSS custom properties in `assets/src/theme.css`:
`netbox` (default; Style A's light content with a dark sidebar), `light`
(light content and sidebar) and `dark`. The server sets `data-theme` on
`<html>` from the signed-in user's preference (step 30+), the `trueup_theme`
cookie, then `web.theme`. The sidebar's form POSTs to `/theme`; it works
without JavaScript.

## Assets and build

- `assets/src/app.js` imports htmx and adds the narrow-screen sidebar toggle.
- `assets/src/app.css` imports `theme.css` and `components.css`.
- `assets/dist/app.js` and `assets/dist/app.css` are built by
  `scripts/build-web.mjs` with esbuild, committed, and embedded with
  `//go:embed assets/dist`.
- `make generate` runs templ and esbuild; `make generate-check` regenerates
  into a temporary directory and fails on any difference. `make build` and
  `make test` need only Go, since the generated files are committed.
- `mise.toml` pins templ and esbuild; `package.json` and `package-lock.json`
  pin esbuild and htmx. `make tools` installs both.

## Shutdown

`Server.Serve` serves on a listener; `Server.Shutdown` stops accepting
requests and waits for active ones until its context ends; `Server.Close`
stops at once. The `serve` command drains HTTP for 15 seconds, stops the job
worker (step 37), closes the store, and logs each step.

## Tests

`go test ./internal/web/` covers the setup page, security headers, themes and
the switcher, cross-origin protection, body limits, rate limits, `/healthz`,
404s and assets, base paths, recovery, request IDs, embedded assets, shutdown,
TLS and mTLS with generated certificates, TLS minimum versions, HTTP/2,
trusted and untrusted forwarded headers, client address resolution, HSTS,
Secure cookies, CSP upgrade and redirects with hostile host headers.
