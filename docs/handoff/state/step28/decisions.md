# Step 28 decisions: `feat(web): serve the UI shell with side navigation and built-in themes`

Draft for the maintainer, 2026-12-18. No code written yet.

## State

- PR #64 (step 27, `docs/m3-plan`) is merged as `507c66e`; all checks green. `main` is at `507c66e`.
- Branch `feat/web-shell` created from `origin/main` (`507c66e`).
- Step 28 is the first step of milestone 3. It builds the `serve` command, the web shell, themes, security middleware, `/healthz`, the setup page and graceful shutdown. No data routes before step 30.

## Findings from the code and docs

- `internal/config` has a declarative `settings` table in `schema.go`; each setting has a key, kind, flag, default, usage and `apply` function. Validation helpers live in `validate.go` (`duration`, `size`, `integer`, URL checks). `Settings` is in `config.go`. Adding `web.*` settings follows the existing pattern; `config show` and flags come for free.
- `cmd/netbox-trueup-ai/root.go` builds the command tree; `newServeCommand(a)` joins it. `a.openStore` in `migrate.go` opens and migrates the store; `a.loadConfig` loads settings and sets up `slog`.
- `go.mod` declares `go 1.26.0`; the toolchain is Go 1.27.5. `net/http` has `CrossOriginProtection` (Go 1.25+), `MaxBytesReader` and `Server.Shutdown`.
- `go.mod` does not include `golang.org/x/time`; a token-bucket limiter is either a new small dependency or our own.
- `mise.toml` pins Node 24.22.1 and markdownlint-cli2, but not templ or esbuild. `Makefile`'s `generate`/`generate-check` use temp directories and diff generated output; `make check` includes `generate-check`.
- `internal/audit` has only `OSUser` and `CommandLine`; `WebUser` and `Web` arrive in step 30/44. Step 28 changes no audited state (the theme cookie is a preference, not audited).
- `docs/architecture.md` already lists `internal/web` in the package layout and describes the web UI, trust boundaries B4/B5/B8 and the security controls.
- `docs/tooling.md` §3.5 lists templ, htmx, CodeMirror 6 and esbuild; §4 says generated code (sqlc, templ, bundled JS) is committed and checked by `make generate-check`.
- `mockups/shared-a.css` and `mockups/style-a/*.html` use inline `style="..."` attributes in places. The strict CSP (`style-src 'self'`) means those become classes in the bundled CSS.
- `docs/handoff/decisions/README.md` needs a row for this step once the answers are recorded.

## Decisions to put to the maintainer

### 1. Settings names and defaults

**Recommendation:** add these settings to `internal/config/schema.go` and `docs/configuration.md`:

| Key | Env | Flag | Default | Bounds / values | Kind |
| --- | --- | --- | --- | --- | --- |
| `web.listen` | `TRUEUP_WEB_LISTEN` | `--web-listen` | `127.0.0.1:8080` | `host:port`; port 1–65535; host may be empty (all interfaces) or an IP/hostname | process (declared only) |
| `web.base_url` | `TRUEUP_WEB_BASE_URL` | `--web-base-url` | not set | absolute `http`/`https` URL; host required; no userinfo, query or fragment; optional path prefix, normalized without a trailing slash | runtime (step 36); declared only in step 28 |
| `web.read_timeout` | `TRUEUP_WEB_READ_TIMEOUT` | `--web-read-timeout` | `15s` | `1s`–`5m` | process |
| `web.write_timeout` | `TRUEUP_WEB_WRITE_TIMEOUT` | `--web-write-timeout` | `30s` | `1s`–`5m` | process |
| `web.idle_timeout` | `TRUEUP_WEB_IDLE_TIMEOUT` | `--web-idle-timeout` | `60s` | `1s`–`10m` | process |
| `web.max_request_size` | `TRUEUP_WEB_MAX_REQUEST_SIZE` | `--web-max-request-size` | `1MiB` | `1KiB`–`16MiB` | process |
| `web.theme` | `TRUEUP_WEB_THEME` | `--web-theme` | `netbox` | `light`, `dark` or `netbox` | runtime (step 36); declared only in step 28 |

- **Process vs runtime.** `web.listen`, the three timeouts and `web.max_request_size` are process settings: declared only, changed by restart. `web.base_url` and `web.theme` are runtime settings in step 36 (editable in the UI, environment overrides database); in step 28 they are declared settings only, like everything else. `web.theme` is the default theme for users without a preference; a signed-in user's preference (step 30) and the `trueup_theme` cookie override it.
- **`web.listen` validation.** `net.SplitHostPort`; numeric port 1–65535; reject port 0 in configuration (tests construct the server directly). Warn when the host isn't loopback and `web.base_url` isn't `https` (the UI is plain HTTP until step 29's TLS settings).
- **`web.base_url` validation and use.** Absolute `http` or `https` URL, host required, no userinfo, query or fragment, no control characters, no `..` path segments; an optional path prefix is allowed and normalized without a trailing slash (e.g. `https://example.com/trueup`). It is used for:
  - redirects: `base_url` + path, never the `Host` header (no open redirect or host-header injection);
  - cookies: `Secure` when the scheme is `https` (step 29; in step 28, `Secure` only when `base_url` is `https`), and `Path` is the base path or `/`;
  - HSTS (step 29) when `https`;
  - OIDC/SAML callback URLs (steps 32/33): `web.base_url` is required when OIDC or SAML is configured; `serve` refuses to start (configuration error, exit 3) if either is enabled without it.
  - When unset: redirects are relative, cookies are not `Secure` in step 28 (step 29 follows the resolved request scheme), and OIDC/SAML can't be enabled.
  - If a path prefix is set, all routes are mounted under it and generated links include it (a small `basePath` helper in templates). Alternative: require the path to be empty or `/` in M3 and add prefix support later; I prefer supporting it now because reverse proxies commonly mount apps under a path.
- **Server timeouts.** `http.Server` gets `ReadTimeout`, `WriteTimeout`, `IdleTimeout` from the settings, plus a fixed `ReadHeaderTimeout` of `min(web.read_timeout, 5s)` and `MaxHeaderBytes` of 64 KiB. `web.write_timeout` must be long enough for live-edit responses (step 41); 30s is ample.
- **`web.max_request_size`.** Applied with `http.MaxBytesReader` to every request with a body; exceeding it returns 413. The live-edit handler (step 41) additionally enforces the 256 KiB YAML limit.

**Alternative:** make `web.base_url` a process setting too (it is read at startup for OIDC/SAML validation). I recommend runtime because step 36's settings page includes web settings and the value is read per request for redirects and cookies.

### 2. Build integration

**Recommendation:**

- **Pins.** Add `templ` to `mise.toml` (pinned exact version, installed through mise's Go/aqua backend) and `"npm:esbuild"` to `mise.toml` at the same version as `package.json`. Add a small `package.json` with `esbuild` (devDependency, exact version) and `htmx.org` (dependency, exact version), and commit `package-lock.json`. `make tools` runs `mise install` and then `npm ci`; CI's setup runs `npm ci` in the jobs that run `make generate-check`/`make check` (mise-action installs the mise tools). Dependabot's npm ecosystem watches `package.json`/`package-lock.json`; `mise.toml` pins are bumped by hand, as tooling.md says. Add a small check in `make generate-check` that the esbuild version in `mise.toml` and `package.json` match, so they can't drift.
- **Layout.**
  - `internal/web/templates/*.templ` → `*_templ.go` generated beside them by `templ generate`; committed.
  - `internal/web/assets/src/app.js` (imports `htmx.org` and the small app glue: nav toggle, htmx config if not in a meta tag), `internal/web/assets/src/app.css` (theme variables and component styles, converted from `mockups/shared-a.css` with inline styles turned into classes).
  - `internal/web/assets/dist/app.js` and `internal/web/assets/dist/app.css` generated by esbuild (bundled, minified, no source maps committed); committed and embedded with `//go:embed assets/dist` in `internal/web/assets.go`. `//go:embed` can't use `..`, so `dist` lives under `internal/web/`.
- **`make generate`.** Runs sqlc, choices, `templ generate` and esbuild (a small `scripts/build-web.mjs` or `npm run build:web`). `make generate-check` regenerates everything into a temp directory and diffs: copy `internal/web` to `$tmp/internal/web`, run `templ generate` there, run esbuild with `--outdir=$tmp/internal/web/assets/dist`, then diff the generated `*_templ.go` files and `assets/dist` against the tree; fail on any difference, missing or extra file. `make build` and `make test` still need only Go, since generated files are committed.
- **CodeMirror 6 (step 41).** Added to `package.json` then, bundled into a separate `editor.js` (or the same bundle) and embedded the same way; step 41 decides.
- **No new Go dependency** for the build; Node is already a tool.

**Alternative:** a Go-based esbuild wrapper (e.g. `github.com/evanw/esbuild/pkg/api` as a `go run` tool) avoids Node for esbuild but still needs Node for htmx/CodeMirror packages or vendoring them. I recommend the npm route since Node is already pinned and Dependabot covers npm.

### 3. Theme CSS and switcher

**Recommendation:**

- **Three themes.** `netbox` (default; Style A: light content, dark `#2c3e50` sidebar), `light` (light content and light sidebar), `dark` (dark content and dark sidebar). CSS custom properties on `:root`/`[data-theme="netbox"]`, `[data-theme="light"]` and `[data-theme="dark"]`, with `color-scheme: light` or `dark` per theme so form controls and scrollbars match.
- **Variables.** Semantic tokens rather than raw colours: `--bg`, `--panel-bg`, `--panel-header-bg`, `--border`, `--text`, `--muted`, `--heading`, `--link`, `--link-hover`, `--sidebar-bg`, `--sidebar-text`, `--sidebar-muted`, `--sidebar-active-bg`, `--sidebar-active-text`, `--sidebar-border`, `--input-bg`, `--input-border`, `--table-header-bg`, `--row-hover`, `--row-selected`, `--badge-in-sync`, `--badge-in-step`, `--badge-absent`, `--badge-conflict`, `--badge-neutral`, `--badge-blue`, `--diff-bg`, `--diff-border`, `--match-text`, `--unmanaged-bg`, `--code-bg`, `--focus`, `--button-bg`, `--button-text`, `--button-primary-bg`, `--button-primary-text`, `--button-danger-bg`, `--shadow`. The NetBox theme keeps Style A's palette (`#fcfcfd` background, `#2c3e50` sidebar, `#006bdc` links, `#f28037` differences, `#28a745` matches).
- **Server-side `data-theme`.** The server sets `<html lang="en" data-theme="...">` from, in order: the signed-in user's preference (step 30+), the `trueup_theme` cookie, `web.theme`. An invalid cookie value is ignored and falls back to `web.theme`. No inline script, so there is no flash of the wrong theme.
- **Switcher.** A `<form method="post" action="/theme">` in the sidebar with three submit buttons (or a `<select>` and a button), a hidden `next` field holding the current local path (validated: starts with `/`, not `//`, no scheme/host, no control characters) and the CSRF protection from `http.CrossOriginProtection`. The handler validates the theme, sets the `trueup_theme` cookie (`Path` = base path or `/`, `Max-Age` one year, `HttpOnly`, `SameSite=Lax`, `Secure` when `web.base_url` is `https`), persists the user preference when signed in (step 30+), and redirects 303 to `next` or `/`. No inline scripts; the form works without JavaScript.
- **Cookie before users exist.** In step 28 the cookie is the only store; step 30 adds the user preference, which wins after sign-in and updates the cookie to match.
- **No inline styles.** All styling is in the bundled CSS; templ templates use classes, not `style="..."` attributes. The CSP enforces this.

**Alternative:** htmx for the switcher (a fragment swap) instead of a form POST. I recommend the plain form POST: it works without JavaScript, is simpler, and the page reload is cheap.

### 4. CSP and htmx

**Recommendation:**

- **Content Security Policy** on every HTML response:
  `default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'`
  plus `upgrade-insecure-requests` only when the request is HTTPS / `web.base_url` is `https` (step 29; omitted in step 28 so plain HTTP on localhost works). No `unsafe-inline`, no `unsafe-eval`, no `unsafe-hashes`.
- **Other headers** on every response: `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`, `Permissions-Policy: camera=(), microphone=(), geolocation=(), browsing-topics=()`, `Cross-Origin-Opener-Policy: same-origin`, `Cross-Origin-Resource-Policy: same-origin`. HSTS in step 29 when HTTPS. HTML pages get `Cache-Control: no-store`; static assets get `Cache-Control: no-cache` with an ETag (or content-hashed filenames; I recommend `no-cache` + ETag for M3 to keep the build simple).
- **htmx.** htmx 2.x, configured with `<meta name="htmx-config" content='{"allowEval":false,"allowScriptTags":false}'>` in `<head>` (no inline script; htmx reads the meta tag on load). `allowEval = false` disables `hx-on` and JavaScript expressions in attributes; we use only declarative attributes (`hx-get`, `hx-post`, `hx-target`, `hx-swap`, `hx-trigger`, `hx-indicator`, `hx-confirm`, `hx-push-url`, `hx-select`, `hx-include`, `hx-vals`/`hx-headers` with JSON only). `allowScriptTags = false` stops `<script>` in swapped content. No third-party htmx extensions without review.
- **CodeMirror 6 (step 41).** CodeMirror injects `<style>` elements at runtime via style-mod, which `style-src 'self'` blocks. Settle it in step 41 with SHA-256 hashes of the exact CSS strings CodeMirror injects (they are static per theme/extension) added to `style-src` on the object page, or a nonce if hashes prove brittle; ADR 0051 records the choice. In step 28, `style-src 'self'` only.
- **Tests.** Assert the CSP and other headers on HTML, static and error responses; assert rendered pages have no inline `<script>`, no `style=` attributes and no `on*=` attributes; assert the htmx meta tag is present. A Playwright smoke test in step 45 confirms htmx works under the CSP.

**Alternative:** `style-src 'self' 'unsafe-inline'` on the object page for CodeMirror. I recommend against weakening the CSP; hashes or a nonce keep it strict.

### 5. Sidebar behavior

**Recommendation:**

- **Wide screens (≥ 900px).** Fixed dark sidebar 220px wide on the left, full height, brand at the top, navigation sections, bottom area with the theme switcher and user/sign-out. Main area has a 220px left margin; the subhead holds breadcrumbs, title and actions; the container holds panels. The sidebar scrolls independently if its content overflows.
- **Narrow screens (< 900px).** The sidebar becomes an off-canvas drawer with a top bar holding a menu button and the brand. The button toggles `data-nav-open` on `<html>`/`<body>` via a small handler in the bundled `app.js` (no inline script), with `aria-expanded`, `aria-controls`, focus moved into the sidebar, Escape and a backdrop click closing it. Progressive enhancement: without JavaScript, CSS shows the sidebar as a static block above the content, so navigation still works. Tables scroll horizontally (`overflow-x: auto` wrapper); compare columns stack in one column.
- **Navigation sections.**
  - Browse: Find, Device Types, Manufacturers
  - Sync: Plans, Runs, History
  - Admin: Sources, Activity, Settings, Users and Roles
  - Overrides: disabled, grayed out, tooltip "For M5" (`title="For M5"`, `aria-disabled="true"`, not a link).
  - In step 28 the Browse/Sync/Admin pages don't exist yet. Render those items as disabled placeholders with tooltip "Coming in M3" until their page lands; each later step turns its item into a link. This avoids dead links and 404s. Overrides stays "For M5".
  - The active item gets `aria-current="page"` and an `.active` class from the current route.
- **Bottom area.** Theme switcher always. In step 28 (no auth), the user block shows "Not signed in" (or "Setup required") and no sign-out form; step 30 replaces it with the user's name, authentication method and a sign-out form.
- **Accessibility.** `<nav aria-label="Main">`, lists, visible focus styles, a skip link to the main content, `aria-current`, and `title` tooltips on disabled items.

**Alternative:** a `<details>` element for the nav on narrow screens. I recommend the JS toggle with progressive enhancement because the sidebar also holds the theme form and user area, which `<details>` can't wrap cleanly.

### 6. Setup page

**Recommendation:**

- **Step 28.** `/` renders a setup page inside the shell layout: it explains that no authentication method is configured yet, shows the command `netbox-trueup-ai user create --admin` to create the first administrator (available from step 30), and notes that sign-in arrives in step 30. No data routes are exposed: only `/`, `/healthz`, `/theme` and static assets; everything else is 404. The page reads no store data.
- **Step 30.** `serve` refuses to start (configuration error, exit 3) when no authentication method is enabled (`auth.local.enabled`, `auth.oidc.enabled`, `auth.saml.enabled`, `auth.proxy.enabled` all false), naming the settings. `/` shows the setup page when no users exist and no external authentication method is configured; otherwise it redirects to `/signin` (or the home page once signed in). In step 28 there are no auth settings yet, so `serve` starts and `/` always shows the setup page; the refusal check lands in step 30.
- **`/healthz`.** `GET /healthz` returns 200 `ok\n` (`text/plain; charset=utf-8`), no authentication, no store access, `Cache-Control: no-store`, no info-level log. It is a liveness probe; a readiness probe that checks the store can come later. Other methods return 405.
- **404 and 500.** 404 renders in the shell layout; 500 renders a minimal page with a generic message and the request ID, never internals. The error is logged with the request ID.
- **`serve` startup.** Load configuration, open and migrate the store, build the server, listen, log the address. Listen errors exit 1; configuration errors exit 3; a clean signal-triggered shutdown exits 0.

**Alternative:** make `/` redirect to `/signin` in step 30 even with no users. I recommend the setup page when no users exist, since otherwise the first administrator has no way in.

### 7. Rate limiting

**Recommendation:**

- **In-process token bucket** keyed by a string (`ip:<addr>`, `session:<id>`, `user:<id>`, `route:<name>|ip:<addr>`), with per-route policies. Use `golang.org/x/time/rate` (official Go module, no transitive dependencies) with a small keyed-bucket wrapper: mutex-protected map, idle TTL (10 minutes), periodic cleanup (every minute) and a cap (10,000 entries, evicting the oldest when full). Alternative: our own ~40-line token bucket with an injectable clock, avoiding a new dependency; I lean to `x/time/rate` for correctness and less code, but either is fine.
- **Limits (initial; tune in steps 30 and 41).**
  - Sign-in (step 30): 10 attempts/minute per IP (burst 10) and 5 attempts/15 minutes per (IP, username); failed attempts count; 429 with `Retry-After`; generic error messages; failed sign-ins audited.
  - Live edit (step 41): 10 requests/second burst 20 per session, and 30/second burst 60 per IP; body limit 256 KiB in the handler (plus `web.max_request_size` at the middleware).
  - `/theme` (step 28): 10/minute per IP.
  - No global per-IP limit on all requests in M3; server timeouts and body limits cover the rest. A global limit can come with M6's shared state.
- **Keying.** Client IP from `RemoteAddr` in step 28 (trusted-proxy resolution in step 29); IPv6 normalized to /64 for per-IP buckets; session ID from the session cookie (step 30), hashed. Never trust `X-Forwarded-For` until step 29.
- **Response.** 429 Too Many Requests with `Retry-After` seconds and a plain or HTML error page; log at debug/warn, not info per request.
- **M6.** Document in `internal/web/README.md`, `docs/architecture.md` and a code comment that the limiter is in-process and single-node in M3; M6 moves it to shared state (PostgreSQL) so limits apply across replicas. A multi-replica deployment without shared limits is not supported until M6.

**Alternative:** a fixed-window counter instead of a token bucket. I recommend the token bucket: it smooths bursts and is the standard choice.

### 8. Graceful shutdown

**Recommendation:**

- **Signals.** `serve` uses the existing `signal.NotifyContext` in `main.go` for SIGINT/SIGTERM. The first signal triggers graceful shutdown; `main.go` restores default handling after the first signal, so a second signal terminates the process at once. If the drain times out, `serve` calls `http.Server.Close()` and logs a warning.
- **Sequence.**
  1. Log `"shutting down"` (info).
  2. Stop accepting requests: `http.Server.Shutdown(ctx)` with a 15-second drain timeout (fixed in step 28; a `web.shutdown_timeout` setting can be added later if operators need to tune it). `Shutdown` closes listeners and waits for active requests; on timeout, call `Close()` and log `"http server did not drain in time; closed"`. Log `"http server stopped"` with the duration.
  3. Stop the job worker (step 37): stop accepting new jobs, wait for the running job up to 15 seconds, then cancel its context; log `"job worker stopped"`. In step 28 there is no worker; the shutdown sequence is a list of steps (or a `Shutdown` interface) so step 37 inserts the worker between HTTP and the store.
  4. Close the store: `store.Close()`; log `"store closed"`. A close error is logged and makes the exit code 1.
  5. Log `"shutdown complete"` with the total duration.
- **Ordering.** HTTP handlers may use the store, so HTTP drains before the store closes; jobs may use the store and NetBox, so the worker stops before the store closes.
- **Exit codes.** 0 on a clean signal-triggered shutdown; 1 on a listen error, a forced close or a store close error; 3 on a configuration error. Document them in `serve --help`.
- **Logging.** Structured `slog` with `address`, `base_url`, `duration`, `error`; never log secrets. Startup logs `"listening"` with the address and base URL (if set). Request logging logs method, path (without query), status, duration, request ID and client IP; no secrets.
- **Middleware chain.** Request ID → structured logging → security headers → recovery → cross-origin protection (CSRF) → body limit → rate limit → routes. Recovery catches panics, logs the stack server-side and returns the 500 page with the request ID. `http.CrossOriginProtection` protects state-changing methods; when `web.base_url` is set, add its origin as a trusted origin so a reverse proxy that rewrites `Host` still allows same-origin form posts. Body limit uses `http.MaxBytesReader` and maps `*http.MaxBytesError` to 413.

**Alternative:** a single shared 30-second deadline for HTTP and jobs. I recommend separate 15-second drains so a slow job doesn't starve HTTP draining, and each step is logged.

## Summary of recommendations

1. Settings: the seven `web.*` keys above; `web.listen` default `127.0.0.1:8080`; `web.base_url` optional, required for OIDC/SAML, validated as an absolute http/https URL with an optional path prefix; `web.theme` default `netbox`; process settings declared only, `web.base_url` and `web.theme` runtime in step 36.
2. Build: pin templ and esbuild in `mise.toml`, esbuild and htmx in `package.json` with a lockfile; `make generate` runs templ and esbuild; generated `*_templ.go` and `assets/dist/*` are committed and checked by `make generate-check`.
3. Themes: CSS variables per theme, `data-theme` on `<html>` server-side, form POST to `/theme` with a `trueup_theme` cookie for unauthenticated pages; no inline scripts or styles.
4. CSP and htmx: strict CSP with `script-src 'self'` and `style-src 'self'`; htmx configured with `allowEval = false` and `allowScriptTags = false` via a meta tag; CodeMirror styles settled in step 41 with hashes or a nonce.
5. Sidebar: fixed dark sidebar on wide screens, off-canvas drawer with a JS toggle and progressive enhancement on narrow screens; sections as above; Overrides disabled with tooltip "For M5"; future items disabled placeholders until their pages land.
6. Setup page: `/` shows the setup page explaining `netbox-trueup-ai user create --admin` until step 30 adds sign-in; no data routes; `serve` refuses to start with no authentication method from step 30.
7. Rate limiting: in-process token bucket per IP and session in M3; documented that M6 moves it to shared state.
8. Graceful shutdown: stop accepting requests, drain HTTP with a 15s timeout, stop the job worker (step 37), close the store; log each step; exit 0 on clean shutdown, 1 on failure, 3 on configuration error.
