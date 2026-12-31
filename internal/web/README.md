# internal/web

The web UI's HTTP server, middleware, templates, themes and embedded assets
([ADR 0045](../../docs/adr/0045-web-ui-side-navigation-and-themes.md)).

Step 28 serves the shell: the setup page, `/healthz`, the theme switcher and
the bundled JavaScript and CSS. Step 30 adds local sign-in, sessions and the
deny-by-default route guard. Step 31 adds the administration pages — users,
roles and groups — for accounts holding the `admin` action
(../../docs/adr/0049-custom-roles-and-permissions.md). Step 32 adds OpenID
Connect sign-in, just-in-time provisioning and group memberships
(../../docs/handoff/decisions/step32-oidc-decisions.md). Data routes arrive
from step 38.

## Routes

All routes are mounted under the path of `web.base_url`, if it has one (for
example `/trueup`). With no base URL they are at the root.

Routes live in one table, `routeSpecs` in `auth.go`: each names its pattern,
its access level (`publicRoute`, `signedInOnly`, or a `policy.Action`) and its
handler. Every handler is wrapped in the guard before it reaches the mux, so a
route that forgets its access level is denied, not open.

| Route | Methods | Access | What it does |
| --- | --- | --- | --- |
| `/` | `GET`, `HEAD` | anyone | The setup page while no account exists, the home page for a signed-in person, otherwise a 303 to `/signin`. |
| `/healthz` | `GET`, `HEAD` | public | Liveness probe: `200` with `ok\n`, no authentication, no store access, `Cache-Control: no-store`. |
| `/signin` | `GET`, `HEAD`, `POST` | public | The sign-in form and its handler, with a "Sign in with OpenID Connect" link when OIDC is configured. POSTs check both sign-in rate limits, verify the password (argon2id, constant-time), rotate any session the cookie still carries, and 303 to a validated local `next`. Failures share one message and a 401. A signed-in GET goes home. |
| `/signout` | `POST` | signed in | Revokes the session the cookie names, clears the cookie, 303 to `/signin`. No GET sign-out: changes come by POST. |
| `/auth/oidc/start` | `GET`, `HEAD` | public | Starts an OpenID Connect sign-in: makes the state, nonce and PKCE verifier, sets the signed `trueup_oidc_state` cookie, and 303s to the provider's authorization endpoint. Rate limited per address (`oidc_start`). A signed-in GET goes to the safe `next`. |
| `/auth/oidc/callback` | `GET`, `HEAD` | public | Finishes an OpenID Connect sign-in: checks the state cookie and provider state, exchanges the code with the PKCE verifier, verifies the ID token and nonce, records the sign-in (provisioning the account and syncing groups), sets the session cookie and 303s to the signed state's safe `next`. Rate limited per address (`oidc_callback`). Failures 303 to `/signin?error=oidc`. |
| `/theme` | `POST` | public | Stores the chosen theme — the signed-in user's preference in the store, or the `trueup_theme` cookie — and redirects 303 to a validated local `next` path. |
| `/assets/<name>` | `GET`, `HEAD` | public | One file from the embedded bundle (`app.js`, `app.css`), with an ETag and `Cache-Control: no-cache`. Only top-level files are served. |
| `/admin/users` | `GET`, `POST` | `admin` | The users page: everyone with kind, email, status, roles, groups and last sign-in; POST creates a local account when `auth.local.enabled`. |
| `/admin/users/<name>/<action>` | `POST` | `admin` | `disable`, `delete`, `roles/grant` and `roles/revoke` for one account, each with the last-administrator guard. |
| `/admin/roles` | `GET`, `POST` | `admin` | The roles page: built-in and custom roles with their actions and grant counts; POST records a custom role from the action matrix. |
| `/admin/roles/<name>[/<action>]` | `POST` | `admin` | A bare name updates the role's description and action set; `/delete` removes a custom role that no grant or mapping names. Built-ins refuse both. |
| `/admin/groups` | `GET`, `POST` | `admin` | The groups page: local and OIDC groups with their source and role mappings; POST adds a local group. |
| `/admin/groups/<source>/<name>[/<action>]` | `POST` | `admin` | `/delete` removes a group and its mappings; `/roles/grant` and `/roles/revoke` map and unmap a role. `source` is `local` or `oidc`, so groups of the same name stay separate. |

Everything else is a 404 rendered in the shell layout. Wrong methods get a 405
with an `Allow` header. An anonymous request to a guarded route 303s to
`/signin?next=...` (GETs only); a signed-in user without the route's action
gets a 403 page with the request ID.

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
8. **Sessions** — turns the session cookie into a request identity by asking
   the store (`UseSession`), which checks expiry and revocation and extends the
   idle timeout. A cookie that names no live session is cleared on the response.
   `/healthz` and `/assets/` carry no session. With no `Auth` configured the
   middleware passes requests through.

Then the mux, with each route wrapped in its guard. Rate limits are not a
chain level but per route, keyed by the resolved client address (IPv6
normalized to /64) or session: `/theme` allows 10 a minute per address;
`/signin` allows 10 a minute per address (`signin_ip`) and 5 per fifteen
minutes per address and username (`signin_user`); `/auth/oidc/start` and
`/auth/oidc/callback` allow 10 a minute per address each (`oidc_start`,
`oidc_callback`); live edit (step 41) adds its own. A refused request gets a
429 with `Retry-After`. The limiter is in-process and single-node in M3. M6
moves rate limits to shared state so they apply across replicas.

Sign-in is audited by the store in its own transaction (`auth.signed_in`,
`auth.signed_out`); the web layer records only `auth.sign_in_failed`, because
a refused sign-in changes nothing the store owns.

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
- The session cookie holds a 256-bit token from `crypto/rand`; only its
  SHA-256 hash reaches the store, and signing in rotates it (the old session
  is revoked in the same transaction the new one is made). Idle and absolute
  timeouts come from `auth.session.*`.
- Sign-in answers never reveal whether a username exists: unknown users,
  wrong passwords and disabled users all get the same 401 and message, and
  an unknown user still costs a dummy argon2id verification.
- OpenID Connect uses PKCE S256, state and nonce in an HMAC-SHA256-signed
  `trueup_oidc_state` cookie (ten minutes, `HttpOnly`, `SameSite=Lax`,
  `Secure` over HTTPS, scoped to `<base path>/auth/oidc`), and verifies the
  ID token's signature, issuer, audience, expiry and nonce before an account
  is found or provisioned. The state cookie is cleared on the callback. A
  failure answers `/signin?error=oidc` with one generic message; the detail
  is logged and audited. `next` comes from the signed state, never the
  callback query. No local account is matched by username or email, so an
  identity provider can't take over a local administrator.
- `next` is only ever followed when it is a local path under the base path,
  and never to `/signin` or `/signout`, so the sign-in page cannot be turned
  into an open redirect.
- Forms need no CSRF token because `http.CrossOriginProtection` refuses
  cross-origin state-changing requests before any handler runs.

## Themes

Three built-in themes are CSS custom properties in `assets/src/theme.css`:
`netbox` (default; Style A's light content with a dark sidebar), `light`
(light content and sidebar) and `dark`. The server sets `data-theme` on
`<html>` from the signed-in user's preference (the store's `users.theme`),
then the `trueup_theme` cookie, then `web.theme`. The sidebar's form POSTs to
`/theme`; it works without JavaScript.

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
`auth_test.go` covers sign-in and its failures with one generic message, the
session cookie's flags, rotation of a dead session, sign-out revoking and
clearing, the sign-in rate limits, local sign-in disabled, the failed sign-in
audit event, `next` validation, and the theme preference of a signed-in user.
`oidc_test.go` covers the OpenID Connect flow against the fake provider:
PKCE, state and nonce, issuer, audience, expiry and signature checks, code
replay, discovery caching and failure, provisioning and username collisions,
profile updates, group claims and mappings, disabled users, the generic
failure message and audit, rate limits, proxy header trust, base paths,
`next` validation and session rotation. `admin_test.go` covers the admin
pages per role — anonymous redirected, Viewer and Operator 403, Administrator
served — creating users and roles, granting and revoking, the guard's refusal
shown as a banner, built-in roles refusing edit and delete, custom roles
changing the effective actions and the sidebar, and OIDC users and groups
with source-aware URLs. The store contract (`internal/store/storetest`)
covers what the engines do inside sign-in, sign-out, OIDC provisioning and
group sync, and every role and grant change.
