# Milestone 3 plan: web UI (revised)

**Status:** approved by the maintainer, 2026-12-18.
**Direction:** Style A (NetBox-native) from [`mockups/style-a/`](../mockups/style-a/index.html), adapted to a dark left side menu. Server-rendered HTML with templ + htmx, CodeMirror 6 for YAML editing, `net/http`, no single-page app. Built-in light, dark and NetBox themes.

## Changes from the first draft

The maintainer's answers and additions are folded in:

- **SAML, proxy authentication and SCIM move into M3.** ADR 0015 is amended to allow opt-in proxy authentication only from configured trusted proxies, never by default.
- **Settings come from the database or the environment, with the environment overriding the database.** The existing ADR 0012 order stays: flags, environment, file, database, defaults. Runtime settings, including secrets, can be stored in the database; secrets are encrypted at rest with a master key from the environment or a file.
- **Custom roles** are supported alongside the built-in Viewer, Operator, Approver and Administrator roles.
- **Theming:** light, dark and NetBox themes are built in; custom theming is later.
- **HTTPS and mTLS:** `serve` supports direct HTTPS and defaults to an upstream reverse proxy; mTLS between the proxy and TrueUp is supported. Trusted-proxy handling for `X-Forwarded-For` and `X-Forwarded-Proto` is in M3.
- **Overrides placeholder:** the Overrides navigation item and panel are present now, grayed out with the tooltip "For M5".
- **Local accounts:** the CLI-created administrator can sign in to the web UI and can be deleted when local sign-in is disabled and external authentication is configured.
- **Sessions:** our own table by default; libraries are evaluated in the ADR.
- **Playwright:** as much end-to-end coverage as is reasonable.
- **Future features:** every feature added from M3 onward has a UI component.

## Goal

A `netbox-trueup-ai serve` web UI that lets a signed-in person browse sources and objects, search every source's definitions, compare an object's definitions and NetBox's object side by side, edit YAML live and see differences as they type, import objects, choose primaries, pick a run's target (main or a branch), review and apply plans, and read the audit log. Each page renders in under a second on a local deployment, reading the database and reading NetBox only for the objects shown.

## Scope

**In:**

- `serve` command, configuration, embedded assets, side-navigation layout, built-in light, dark and NetBox themes, security headers, CSRF protection, request limits, rate limits and graceful shutdown.
- HTTPS directly or behind an upstream reverse proxy (the default), mTLS between the proxy and TrueUp, trusted-proxy handling for forwarded headers and client addresses.
- Local accounts with argon2id, sessions stored in the database, OpenID Connect sign-in, SAML sign-in, opt-in proxy authentication from trusted proxies, and SCIM 2.0 provisioning.
- Built-in roles (Viewer, Operator, Approver, Administrator) and custom roles, role grants to users and groups, group-to-role mappings, local sign-in enable/disable, and user deletion.
- Runtime settings in the database or the environment, with the environment overriding the database; encrypted secrets in the database with a master key from the environment or a file; a settings page; source, NetBox and authentication settings editable in the UI.
- Background jobs for fetch/load/compare/plan/apply with job state in the database and an in-process worker; M6 adds leases and River.
- Pages: Sign-in, Sources, Find, Device Types, Manufacturers, Object page (side-by-side, live edit, sync history, Overrides placeholder), Plans, Runs, History, Activity (audit log), Settings, Users and Roles.
- UI actions: fetch now, add/edit/remove source, import (single and bulk), choose primary, unlink, start/finish/abandon run, pick a branch, create a branch when `netbox.manage_branches` is on, build plan, review/approve/apply plan, recover an interrupted apply, manage users, roles, group mappings and SCIM providers.
- Audit events for UI actions with actor kind `web_user`, through `web`, the authentication method and the client address; audit log filters by person, object, time, action, source, run, plan and change reference; each object's page shows its own events.
- Live edit area: CodeMirror 6 YAML editor, htmx debounced validation and comparison as you type, the same parsing limits and validation as source files, rate limited. Ephemeral in M3; saving overrides is M5.
- Tests: handler tests with `httptest`, store tests on both engines, OIDC, SAML, proxy auth and SCIM tests with fake providers, Playwright end-to-end tests for critical flows, and performance tests with the whole library loaded.
- Docs: usage guide for the UI, configuration settings, architecture updates, ADRs, README, AGENTS.md and roadmap status.

**Out (later milestones):**

- Overrides functionality and saving live edits (M5); the Overrides navigation item and panel are present but disabled with the tooltip "For M5".
- Scoped permissions (source, object type, selection), approval policies and separation of duties (M4).
- Custom theming (later).
- Schedules, webhooks, job leases and high availability (M6, M7).
- Export YAML to a writable source (M10).
- Earlier snapshots: TrueUp keeps only the latest snapshot, so the mockup's "Earlier snapshots" link is not supported.
- Inventory item templates ([ADR 0028](../docs/adr/0028-no-inventory-item-templates.md)).
- Deletes of orphaned objects or components (not in M2 or M3).

## Design direction: Style A with a side menu and themes

Keep Style A's NetBox-native look from [`mockups/shared-a.css`](../mockups/shared-a.css:7): `#fcfcfd` background, `#2c3e50` dark chrome, plain grid tables, familiar badges (`in-sync`, `in-step`, `absent`, `conflict`), blue links, panels, and compare columns with orange difference rows and green matches.

Replace the top bar ([`mockups/shared-a.css`](../mockups/shared-a.css:31)) with a fixed left sidebar:

- dark `#2c3e50` sidebar, about 220px wide, brand at the top, navigation sections, signed-in user, theme switcher and sign-out at the bottom;
- main area to the right: subhead with breadcrumbs, title and actions, then the container with panels;
- navigation sections:
  - **Browse:** Find, Device Types, Manufacturers
  - **Sync:** Plans, Runs, History
  - **Admin:** Sources, Activity, Settings, Users and Roles
  - **Overrides:** present, grayed out, tooltip "For M5"
- responsive: the sidebar collapses to a top drawer or toggle on narrow screens, tables scroll horizontally, and compare columns stack on narrow screens.

Themes:

- built-in `light`, `dark` and `netbox` themes, selected by a `data-theme` attribute on `<html>` and CSS variables for backgrounds, panels, borders, text, badges, compare rows, sidebar and CodeMirror;
- default theme `netbox` (Style A); the theme switcher is in the sidebar; the preference is stored per user in the database and in a cookie for unauthenticated pages;
- no inline scripts or styles; the theme is applied by the server-rendered `data-theme` attribute and bundled CSS;
- custom theming is later.

Pages:

- **Sign-in:** local account form, plus SSO buttons for OIDC and SAML and proxy sign-in when configured; generic error messages; rate limited.
- **Sources:** list with health, latest fetch and load, version, definition count and problems; detail with connection, limits, snapshot, skipped files and problems; Fetch now, Add/Edit/Remove source, Test NetBox connection.
- **Find:** search manufacturer, model and part number across enabled sources; filters; results with source chips and NetBox state; open object.
- **Device Types / Manufacturers:** object lists with outcome and source filters, pagination and counts; each row links to the object page.
- **Object page:** header with outcome badge, link and primary, actions (Import, Choose primary, Unlink, Build plan); side-by-side columns for each source definition, NetBox (lazy-loaded live read), live edit and desired object; component groups; sync history; audit trail; Overrides panel grayed out with tooltip "For M5".
- **Plans:** list plans by run and state; plan review with operations, before/after values, change reference, warnings and blocked objects; approve/apply; apply progress and results; recover.
- **Runs:** list runs (open first), target (main or branch), state and plans; start a run by picking a target from NetBox's list; finish or abandon; create a branch when allowed.
- **History:** writes with plan, object, result, request ID and times.
- **Activity:** audit log with filters (person, object, time, action, source, run, plan, change reference) and pagination.
- **Settings:** declared and database settings with their origin; environment overrides shown read-only; secrets write-only; sections for general, NetBox, sources, authentication (local, OIDC, SAML, proxy, SCIM), web/TLS/trusted proxies and theme; test buttons.
- **Users and Roles:** users (local and external), status, roles, last sign-in; create local user when local sign-in is enabled; disable and delete users; built-in and custom roles; role grants; group-to-role mappings; SCIM providers and tokens.

## Decisions

The maintainer's answers, with the remaining details to confirm:

1. **Sidebar look.** Dark sidebar matching Style A's top bar, brand at the top, user at the bottom, no top bar. **Confirmed.**
2. **M3 scope.** Ship M3 features; every feature added from M3 onward has a UI component. Overrides is present as a disabled placeholder with tooltip "For M5". **Confirmed.**
3. **First administrator.** CLI `netbox-trueup-ai user create --admin`, audited as a CLI actor; the user can sign in to the web UI. Local sign-in can be disabled (`auth.local.enabled=false`); local users can then be deleted. `serve` refuses to start if no authentication method is enabled. Deleting the last enabled administrator is refused unless another authentication method is enabled. **Confirmed.**
4. **Sessions.** Our own session table by default; evaluate session libraries in ADR 0047 and use one only if it is clearly better. Hashed session tokens, rotation on sign-in, `Secure` when HTTPS, `HttpOnly`, `SameSite=Lax`, idle and absolute expiry, revocation on sign-out, disable and delete. **Confirmed.**
5. **OIDC.** `go-oidc` plus `golang.org/x/oauth2`, authorization code + PKCE, state and nonce, ID token signature, issuer, audience, expiry and nonce checks. **Confirmed.**
6. **Settings.** Settings can come from the database or the environment; the environment overrides the database. Keep ADR 0012's full order (flags, environment, file, database, defaults). Runtime settings, including secrets, can be stored in the database; secrets are encrypted at rest with a master key from the environment or a file, never displayed, and write-only in the UI. Sources, NetBox connection and authentication settings are editable in the UI; declared settings show read-only with their origin. **Confirmed.**
7. **Jobs.** Minimal database-backed `jobs` table and in-process worker in `serve` for fetch/load/compare/plan/apply; job state shown in the UI; M6 replaces it with River and leases. CLI commands stay synchronous. **Confirmed.**
8. **HTTPS and mTLS.** `serve` supports direct HTTPS and defaults to an upstream reverse proxy; mTLS between the proxy and TrueUp is supported with a client CA; `web.base_url` is used for redirects, Secure cookies and HSTS. **Confirmed.**
9. **Overrides.** Add the Overrides navigation item and panel now, grayed out with tooltip "For M5"; the desired object column is the primary definition in M3. **Confirmed.**
10. **Playwright.** Add a Playwright suite for sign-in, search, object page, live edit, import, plan, apply, audit, users and roles, and settings; run it in CI. **Confirmed.**
11. **Client address.** Use `RemoteAddr` by default and trusted-proxy handling now: `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only from configured trusted proxies. **Confirmed.**
12. **Roles.** Built-in roles Viewer, Operator, Approver and Administrator, plus custom roles with any subset of actions; role grants to users and groups; group mappings to any role; scope "everything" in M3. With approval policies off in M3, applying is approving. **Confirmed.**
13. **SAML.** In M3: SP-initiated, signed assertions required, audience, recipient, validity window and issuer checked, assertion IDs remembered against replay, metadata endpoint, attribute and group mapping, just-in-time provisioning, audit. Library chosen by a spike and ADR. **New.**
14. **Proxy authentication.** In M3: off by default; enabled only when configured; identity headers trusted only from configured trusted proxies, authenticated by mTLS client certificate or trusted CIDR; configurable header names; just-in-time provisioning; group mapping; audit. Amends ADR 0015. **New.**
15. **SCIM.** In M3: SCIM 2.0 Users and Groups endpoints, a bearer token per provider that only reaches the SCIM endpoints, create/update/patch/delete/list/filter, deprovisioning ends sessions immediately, group mapping, audit. Library or own code chosen by a spike and ADR. **New.**
16. **Theming.** Built-in light, dark and NetBox themes; user preference; custom theming later. **New.**
17. **Local sign-in and user deletion.** `auth.local.enabled` (default true); when false, local sign-in is disabled and local users can be deleted; user deletion revokes sessions and is audited; last-administrator guard. **New.**
18. **Secrets in the database.** Encrypted at rest with AES-GCM using a master key from `TRUEUP_SECRET_KEY` or `secret_key_file`; without a master key, secrets can only come from the environment or a file; environment overrides database. **Confirmed.**

## Steps

Each step is one pull request. Steps not connected in the graph can run in parallel.

```mermaid
flowchart LR
    s27[27 Plan M3] --> s28[28 Web shell and themes]
    s28 --> s29[29 HTTPS, mTLS, trusted proxies]
    s28 --> s30[30 Local accounts, sessions, built-in roles]
    s30 --> s31[31 Custom roles and user management]
    s30 --> s32[32 OIDC sign-in]
    s30 --> s33[33 SAML sign-in]
    s30 --> s34[34 Proxy authentication]
    s30 --> s35[35 SCIM provisioning]
    s30 --> s36[36 Runtime settings and secrets]
    s31 --> s36
    s29 --> s34
    s36 --> s37[37 Jobs]
    s36 --> s38[38 Sources page]
    s37 --> s38
    s38 --> s39[39 Search and object lists]
    s39 --> s40[40 Object page]
    s40 --> s41[41 Live edit]
    s40 --> s42[42 Import, primary, unlink]
    s37 --> s43[43 Runs, plans, apply, history]
    s42 --> s43
    s30 --> s44[44 Audit log page]
    s43 --> s44
    s41 --> s45[45 E2E, performance, docs]
    s43 --> s45
    s44 --> s45
```

### 27. `docs(roadmap): plan milestone 3`

- Update [`docs/roadmap.md`](../docs/roadmap.md:257): M3 scope now includes SAML, proxy authentication, SCIM, custom roles, theming, database/environment settings, HTTPS/mTLS/trusted proxies and the Overrides placeholder; M4 keeps scoped permissions, approval policies and separation of duties, with custom theming later.
- Update [`docs/architecture.md`](../docs/architecture.md:534): side-navigation layout, themes, pages, jobs, runtime settings and secrets, authentication methods (local, OIDC, SAML, proxy, SCIM), custom roles, sessions, HTTPS/mTLS/trusted proxies, storage tables (users, sessions, roles, role grants, group mappings, SCIM providers, runtime settings, secrets, jobs, user preferences), package layout (`internal/web`, `internal/auth`, `internal/policy`, `internal/jobs`, `internal/settings`), trust boundaries B4 and B8, and the ADR list.
- Update [`docs/tooling.md`](../docs/tooling.md:163): templ, htmx, CodeMirror 6, esbuild, argon2, go-oidc, `golang.org/x/oauth2`, SAML library (spike), SCIM library (spike), Playwright, and the standard library's TLS and mTLS support.
- ADR 0045: "Serve a NetBox-native web UI with a side navigation and built-in themes" — Style A with a side menu, light/dark/NetBox themes, no SPA, CodeMirror 6, embedded assets and security controls.
- ADR 0046: "Sign in with local accounts, OpenID Connect, SAML, trusted proxy headers or SCIM" — amends [ADR 0015](../docs/adr/0015-sign-in-and-provisioning.md:28) to allow opt-in proxy authentication from trusted proxies, and records local sign-in disable and user deletion.
- Record the maintainer's answers in `docs/handoff/decisions/m3-plan-decisions.md` and update `docs/handoff/next-step.md` for step 28.
- No code.

### 28. `feat(web): serve the UI shell with side navigation and built-in themes`

- `cmd/netbox-trueup-ai/serve.go`: `serve` command; loads configuration, opens the store, starts the HTTP server, logs the listen address, and shuts down gracefully on SIGINT/SIGTERM.
- Settings in [`internal/config/schema.go`](../internal/config/schema.go:100) and `docs/configuration.md`: `web.listen` (default `127.0.0.1:8080`), `web.base_url`, `web.read_timeout`, `web.write_timeout`, `web.idle_timeout`, `web.max_request_size`, `web.theme` (default `netbox`). Process settings are declared only.
- `internal/web`: server, routes, middleware chain (request ID, structured logging, recovery, security headers, CSRF, body limit, rate limit), templ layout with the sidebar, subhead and container; CSS variables for the light, dark and NetBox themes; theme switcher; htmx and CodeMirror bundled with esbuild; assets embedded with `//go:embed`.
- `make generate` runs templ and esbuild; `make generate-check` checks the generated files.
- Security headers: strict Content Security Policy with no inline scripts, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`, `Permissions-Policy`, `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy`, and HSTS when HTTPS.
- CSRF: `http.CrossOriginProtection` (Go 1.25+) on state-changing methods; tests.
- Request limits: `http.MaxBytesReader`; rate limiter per IP and session for sign-in and live edit; tests.
- Pages: `/healthz` (no auth), a setup page explaining how to create the first administrator, 404 and 500 pages, and static assets. No data routes are exposed before step 30.
- Tests: `httptest` for headers, CSRF, body limit, health, layout rendering, each theme and graceful shutdown.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `docs/tooling.md`, `internal/web/README.md`.

### 29. `feat(web): support HTTPS, mTLS and trusted proxies`

- Settings: `web.tls.enabled` (default false, upstream reverse proxy), `web.tls.cert_file`, `web.tls.key_file`, `web.tls.client_ca_file` (mTLS), `web.tls.min_version`, `web.trusted_proxies` (CIDRs).
- `serve` supports HTTP by default and direct HTTPS when enabled; with a client CA, require and verify client certificates (mTLS between the proxy and TrueUp).
- Trusted-proxy handling: `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only from configured trusted proxies; resolve the client address from the rightmost untrusted address; ignore forwarded headers from untrusted sources; use `RemoteAddr` otherwise.
- HSTS and Secure cookies follow `web.base_url` and the resolved request scheme; redirects use `web.base_url`, never the Host header.
- Tests: `httptest` TLS server, client certificates, trusted and untrusted forwarded headers, client address resolution, HSTS and cookie flags.
- ADR 0050: HTTPS, mTLS and trusted proxies.
- Docs: `docs/configuration.md`, `docs/architecture.md`, `docs/usage.md` (Kubernetes deployment with a proxy and mTLS).

### 30. `feat(auth): local accounts, sessions and built-in roles`

- `internal/auth`: users, argon2id password hashing with tuned parameters and a random salt, password policy, session manager, sign-in and sign-out handlers.
- `internal/policy`: built-in roles (Viewer, Operator, Approver, Administrator), the action list, role grants with scope "everything" in M3, and authorization checks.
- Store migrations on both engines: `users`, `sessions`, `role_grants`; store methods and shared tests.
- Sessions: our own table by default, with hashed session tokens, rotation on sign-in, idle and absolute expiry, revocation on sign-out, disable and delete; evaluate libraries in ADR 0047.
- Sign-in and sign-out handlers: generic error messages, rate limiting, safe local `next` redirects only, session cookie `Secure` when HTTPS, `HttpOnly`, `SameSite=Lax`.
- Authorization middleware: every handler declares the action it needs; deny by default; 403 page; navigation hides unavailable items; tests for each role.
- CLI: `netbox-trueup-ai user create --admin`, `user passwd`, `user list`, `user disable`, `user delete`; audited as CLI actors; first administrator bootstrap.
- Local sign-in setting `auth.local.enabled` (default true); when false, local sign-in is disabled and local users can be deleted; `serve` refuses to start if no authentication method is enabled; deleting the last enabled administrator is refused unless another authentication method is enabled.
- Audit: add `audit.ActorKind` `WebUser`, `audit.Through` `Web`, the authentication method and the client address in [`internal/audit/audit.go`](../internal/audit/audit.go:22); record sign-in, failed sign-in, sign-out, user changes and role changes.
- ADR 0047: sessions and the OpenID Connect library, closing the scs spike.
- Tests: password hashing, session lifecycle, cookie flags, CSRF, role checks, sign-in rate limit, audit events, store tests on both engines.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`.

### 31. `feat(auth): add custom roles and user and role management`

- Store: `roles` table (name, description, built-in flag, actions JSON), `role_grants` (user or group, role, scope "everything" in M3), `group_role_mappings` (provider, group, role); built-in roles seeded; migrations on both engines; shared tests.
- Custom roles: create, edit and delete roles with any subset of actions; built-in roles cannot be edited or deleted; role grants to users and groups; group mappings to any role.
- Users and Roles page: users (local and external), status, roles, last sign-in; create a local user when local sign-in is enabled; disable and delete users; roles list and editor; group mappings; SCIM providers and tokens (step 35).
- Audit: role created, changed and deleted; role granted and revoked; group mapping changed; user created, disabled and deleted.
- Tests: role CRUD, authorization with custom roles, group mapping, user management, audit, store tests on both engines.
- ADR 0049: custom roles and permissions.
- Docs: `docs/usage.md`, `docs/architecture.md`.

### 32. `feat(auth): sign in with OpenID Connect`

- Settings: `auth.oidc.enabled`, `auth.oidc.issuer`, `auth.oidc.client_id`, `auth.oidc.client_secret` (secret), `auth.oidc.scopes` (default `openid profile email`), `auth.oidc.groups_claim` (default `groups`), `auth.oidc.redirect_url` (default `web.base_url` plus `/auth/oidc/callback`).
- `internal/auth/oidc.go`: discovery, authorization code flow with PKCE (S256), state and nonce, ID token verification (signature via JWKS, issuer, audience, expiry, nonce), group claims to role mappings (explicit; nothing granted by default), just-in-time user provisioning, local fallback.
- Store: OIDC identity columns on `users`; migrations on both engines; shared tests.
- Handlers: `/auth/oidc/start` and `/auth/oidc/callback`; sign-in page shows the SSO button when configured; generic errors; audit sign-in and failed sign-in with method `oidc`.
- Tests: fake OIDC provider with signed ID tokens; PKCE, state, nonce, issuer, audience, expiry and signature checks; group mapping; provisioning; disabled users; local fallback; no proxy header trust.
- ADR 0047 covers the OIDC library (`go-oidc` plus `golang.org/x/oauth2`).
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`.

### 33. `feat(auth): sign in with SAML`

- Spike and ADR 0052: compare maintained SAML libraries (for example `crewjam/saml` and `russellhaering/gosaml2`), check maintenance, XML signature wrapping defenses, replay protection and test support; choose one.
- Settings: `auth.saml.enabled`, `auth.saml.idp_metadata_url` or `auth.saml.idp_metadata_file`, `auth.saml.entity_id`, `auth.saml.acs_url` (default `web.base_url` plus `/auth/saml/acs`), `auth.saml.sp_cert_file`, `auth.saml.sp_key_file`, `auth.saml.groups_attribute`, `auth.saml.name_attribute`, `auth.saml.email_attribute`.
- SP-initiated sign-in only; signed assertions required; audience, recipient, validity window and issuer checked; assertion IDs remembered in the database against replay; XML signature wrapping defenses; size limits; no DTD or external entities.
- Metadata endpoint `/auth/saml/metadata`; attribute and group mapping to built-in and custom roles; just-in-time provisioning; local fallback; audit sign-in and failed sign-in with method `saml`.
- Tests: fake SAML identity provider with signed assertions; valid, expired, wrong audience, wrong recipient, wrong issuer, unsigned, replayed and wrapped assertions; group mapping; provisioning; audit.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`.

### 34. `feat(auth): authenticate through a trusted proxy`

- Settings: `auth.proxy.enabled` (default false), `auth.proxy.user_header` (default `X-Remote-User`), `auth.proxy.email_header`, `auth.proxy.name_header`, `auth.proxy.groups_header`; trusted proxies come from `web.trusted_proxies` and mTLS from `web.tls.client_ca_file`.
- Proxy authentication is enabled only when configured; identity headers are trusted only from a configured trusted proxy, authenticated by mTLS client certificate or trusted CIDR; if neither is configured, `serve` refuses to enable proxy authentication.
- Configurable header names; group headers map to built-in and custom roles; just-in-time provisioning; session creation on first request; audit sign-in and failed sign-in with method `proxy`; no proxy headers trusted from untrusted sources.
- Tests: trusted and untrusted sources, mTLS and CIDR, header parsing, group mapping, provisioning, session creation, audit, no default trust.
- ADR 0046 amends [ADR 0015](../docs/adr/0015-sign-in-and-provisioning.md:28) to record the opt-in proxy authentication model.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`.

### 35. `feat(auth): provision users and groups with SCIM`

- Spike and ADR 0053: compare a SCIM library (for example `elimity-com/scim`) with a small implementation of our own; choose one.
- Settings: `auth.scim.enabled`; SCIM providers stored in the database with a name, a hashed bearer token and a disabled flag; a token only reaches the SCIM endpoints.
- SCIM 2.0 endpoints: `/scim/v2/Users`, `/scim/v2/Groups`, `/scim/v2/ServiceProviderConfig`, `/scim/v2/Schemas` and `/scim/v2/ResourceTypes`; create, update, patch, delete, list and filter; pagination.
- Deprovisioning a user ends their sessions immediately; groups map to built-in and custom roles; audit SCIM changes; rate limits and request size limits.
- Tests: SCIM client tests for users and groups, bearer token per provider, token scope, deprovisioning ends sessions, group mapping, audit, store tests on both engines.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`.

### 36. `feat(config): store runtime settings and secrets in the database`

- `runtime_settings` table (key, value JSON, encrypted flag, updated by, updated at) and `secrets` storage on both engines; store methods and shared tests; audit events for setting changes.
- Config loader: add a database layer between the file and defaults; load declared settings first, open the store, then merge runtime settings; keep ADR 0012's order (flags, environment, file, database, defaults), so the environment overrides the database; `config show` shows the origin and marks overridden settings read-only; validation is the same as for declared settings.
- Secrets: encrypted at rest with AES-GCM using a master key from `TRUEUP_SECRET_KEY` or `secret_key_file`; without a master key, secrets can only come from the environment or a file; secrets are never displayed and are write-only in the UI; the environment overrides the database.
- Settings page: sections for general, NetBox, sources, authentication (local, OIDC, SAML, proxy, SCIM), web/TLS/trusted proxies and theme; every setting with its origin and value (secrets redacted); read-only when declared or overridden; edit runtime settings; test buttons for NetBox, OIDC discovery, SAML metadata and SCIM tokens; CSRF; Administrator only; audited.
- Sources as a runtime setting: JSON list of source configurations, validated; add, edit and remove; declared sources are read-only; `source fetch` and other commands read the merged configuration.
- NetBox connection and authentication settings are editable in the UI; secrets are write-only.
- Tests: precedence, validation, database layer, secret encryption and decryption, settings page handlers, audit, store tests on both engines.
- ADR 0048: runtime settings and secrets in the database.
- Docs: `docs/configuration.md`, `docs/architecture.md`, `docs/usage.md`.

### 37. `feat(web): run fetches, loads, comparisons, plans and applies as jobs`

- `jobs` table (id, kind, state, payload JSON, result JSON, error, created by, created at, started at, finished at) on both engines; store methods and shared tests.
- `internal/jobs`: in-process worker started by `serve`; job kinds `source.fetch` (fetch and load), `compare`, `plan`, `apply` and `branch.create`; jobs run with the actor who enqueued them; apply uses the apply lock and recovery; jobs left running on restart are marked failed, apart from apply recovery.
- UI: job status partial with htmx polling; source loading state; Fetch now, Compare now, Build plan and Apply enqueue jobs; errors shown.
- CLI commands stay synchronous.
- Tests: job lifecycle, worker, concurrent jobs, restart recovery, apply lock, audit actor, store tests on both engines.
- Docs: `docs/architecture.md`, `docs/usage.md`, `internal/web/README.md`.
- Note: M6 replaces this with River and leases.

### 38. `feat(web): browse sources`

- Sources page: list sources from the merged configuration and the store, with latest fetch and load, health, version, definition count, problem count and skipped files; detail page with connection, limits, snapshot, files, problems and definition count.
- Actions: Fetch now (job), Add/Edit/Remove source (runtime settings, Administrator), Test NetBox connection (`netbox check` result), and a link to Find filtered by source.
- Store queries: source summary with load status, problem counts and definition counts; snapshot files with pagination; problems list; both engines.
- Performance: source list and detail under a second with the whole library.
- Tests: handlers, role checks, job enqueue, source edit validation, audit, store tests on both engines.
- Docs: `docs/usage.md`, `docs/architecture.md`.

### 39. `feat(web): search definitions and list objects`

- Find page: search across enabled sources by manufacturer, model and part number; filters by source; results with source chips, NetBox state from recorded comparisons and links, and a link to the object page.
- Device Types and Manufacturers pages: object lists built from definitions grouped by type and identity and merged comparisons via [`compare.Objects`](../internal/compare/README.md:16), with outcome filters (in sync, in step, differing, absent, conflict, linked, missing, requested, orphaned), source filters, pagination and counts.
- Stale comparisons: an object whose comparisons were made against a different source version or NetBox state is shown as stale and can be compared again with a job.
- Store queries: cross-source search with pagination and counts; list objects with definitions, comparisons and links, filtered and paginated; counts by outcome; indexes for performance; both engines.
- Home page: counts of sources, objects by outcome, open runs and recent activity, with links.
- Performance: search and lists under a second with the whole library (13,000 definitions, multiple sources); benchmarks and tests.
- Tests: handlers, filters, pagination, stale handling, role checks, store tests on both engines, performance.
- Docs: `docs/usage.md`, `docs/architecture.md`.

### 40. `feat(web): show an object side by side`

- Object page: header with type, identity, outcome badge, link and primary, and actions (Import, Choose primary, Unlink, Build plan); side-by-side columns for each source definition (source name, path, version), NetBox (lazy-loaded live read via htmx), live edit and desired object (primary in M3); component groups; rows styled as difference, match or unmanaged.
- NetBox column: read live only for this object, by ID when linked or by unique values otherwise; show a loading state, then the object, "not in NetBox", or the error, without failing the page.
- Colour swatches: render a swatch beside values that are colours, with tests using a synthetic value; no M3 object type has a colour field, so this is ready for later object types.
- Sync history: writes for the object from `store.Writes`; audit trail for the object from step 44.
- Overrides placeholder: the Overrides navigation item and the object page's Overrides panel are rendered disabled with the tooltip "For M5"; no override functionality.
- Performance: page under a second before the NetBox column loads; the NetBox column loads separately.
- Tests: handlers, lazy NetBox column, missing NetBox, stale comparisons, colour swatch, Overrides placeholder, role checks, performance.
- Docs: `docs/usage.md`, `docs/architecture.md`.

### 41. `feat(web): edit YAML live and compare as you type`

- CodeMirror 6 YAML editor bundled with esbuild and embedded; no inline scripts; CSP-compatible; the editor theme follows the selected light, dark or NetBox theme (ADR 0051, closing the CodeMirror spike).
- Live edit area on the object page: starts from the primary definition; as the user types, htmx debounced POST to the live-edit endpoint with the YAML; the server parses with the same limits as source files (256 KiB, 16 levels, 50,000 nodes, one document, no anchors, aliases, tags or duplicate keys), validates against the schema and spec, compares against the columns with the comparison engine, and returns an HTML fragment with differences and errors.
- Rate limited per session and IP; request size limit; no saving in M3 (M5 saves overrides).
- Parse and validation errors show path, line, column and reason; YAML is shown as text, never as HTML; templ escapes all output.
- Tests: handler tests for valid, invalid, oversized and deeply nested YAML, rate limit, CSRF and CSP; JS bundle build; Playwright test for typing and seeing a difference.
- ADR 0051: YAML editor and diff view (CodeMirror 6 plus esbuild).
- Docs: `docs/usage.md`, `docs/architecture.md`, `docs/tooling.md`.

### 42. `feat(web): import objects and choose primaries`

- Object page and bulk selection on lists: Import (single object or selection, including manufacturer and model selections and the `--existing` and `--all` equivalents), Choose primary (another source's definition or NetBox), and Unlink.
- Calls the existing `internal/sync` import, follow and unlink logic with the web actor; shows linked, requested, refused and reasons; audit events use the web actor.
- Role checks: Operator and above for import, follow and unlink; Viewer read-only.
- CSRF, confirmation for unlink, error handling and audit.
- Tests: handlers, role checks, import/follow/unlink through the UI against the disposable NetBox, audit events, CSRF.
- Docs: `docs/usage.md`, `docs/architecture.md`.

### 43. `feat(web): review and apply plans`

- Runs page: list runs (open first), target (main or branch), state and plans; start a run by picking a target from NetBox's list (main when allowed); finish or abandon; create a branch when `netbox.manage_branches` is on; audit.
- Plans page: list plans by run and state; plan review with operations in order, object, action, before and after values, change reference, sources and versions, warnings and blocked objects; build plan (job) with an optional change reference; approve and apply (job) with confirmation; apply progress and results (operations, request IDs, errors); recover an interrupted apply; stale plan handling; audit.
- History page: writes with plan, object, result, request ID and times; filters.
- Uses the existing `internal/sync` and `internal/apply`; the web actor is recorded; the apply lock and recovery are enforced; no writes except apply.
- Role checks: Operator and above build and apply; Approver approves (M4 policies; in M3 applying is approving); Administrator creates branches.
- Tests: handlers, role checks, plan build and apply through the UI against the disposable NetBox with stock and branching profiles, stale plan, recovery, audit, CSRF.
- Docs: `docs/usage.md`, `docs/architecture.md`.

### 44. `feat(web): show the audit log`

- Activity page: audit log with filters (person, object type and identity, time range, action, source, run, plan, change reference), pagination and newest first; object, run and plan pages show their own events.
- Audit model: add `ActorKind` `WebUser`, `Through` `Web`, the authentication method and `ClientAddress`; add object fields to `audit.Filter`; store queries for object filtering and pagination on both engines.
- UI actions record the web actor with user ID and name, authentication method, client address, failed sign-ins, settings changes, role changes, imports, plans and applies.
- Tests: filters, pagination, object trail, web actor events, store tests on both engines.
- Docs: `docs/usage.md`, `docs/architecture.md`.

### 45. `test(web): end-to-end and performance tests, and docs`

- Playwright suite: sign-in (local, fake OIDC, fake SAML, proxy), search, object page, live edit, import, plan, apply, audit, users and roles, settings and themes; run in CI.
- Performance tests and benchmarks: pages with the whole library loaded (13,000 definitions, multiple sources) under a second; search, object lists, object page and sources; record measurements.
- Basic accessibility checks: keyboard navigation, labels and contrast.
- Docs: `docs/usage.md` web UI guide (sign-in, pages, actions, roles, themes), `docs/configuration.md` all new settings, `docs/architecture.md` final updates, `README.md`, `AGENTS.md` status, `docs/roadmap.md` mark M3 done, `docs/handoff/next-step.md` for M4.
- Update `docs/tooling.md` with Playwright status.

## Done when

- `netbox-trueup-ai serve` starts, serves the side-navigation UI with light, dark and NetBox themes, and every page renders in under a second with the whole devicetype-library loaded, measured.
- Local account, OIDC, SAML and trusted-proxy sign-in work; SCIM provisions and deprovisions users and groups; roles (built-in and custom) are enforced in every handler; failed sign-ins are audited; proxy headers are trusted only from configured trusted proxies.
- Settings can come from the database or the environment, with the environment overriding the database; secrets are encrypted at rest, never displayed and write-only in the UI; sources, NetBox and authentication settings are editable in the UI.
- HTTPS works directly and behind a reverse proxy; mTLS between the proxy and TrueUp works; trusted-proxy client addresses are resolved correctly.
- Sources page shows fetch and load state, problems and can fetch now; Find and object lists search and filter across sources; the object page shows side-by-side columns, a lazy NetBox column and the disabled Overrides placeholder; live edit validates and compares as you type; import, primary choice and unlink work; runs, plans and apply work against the disposable NetBox with stock and branching profiles; the audit log shows UI actions with the client address.
- Security: strict CSP with no inline scripts, CSRF protection, `Secure`, `HttpOnly` and `SameSite` cookies, rate limits, request size limits, YAML limits, secrets never displayed, role checks and audit.
- `make check`, `make test-integration` with `NETBOX_PROFILE=stock` and `NETBOX_PROFILE=branching`, the Playwright suite and the performance tests pass in CI.
- Docs updated: usage, configuration, architecture, ADRs, README, AGENTS.md and roadmap.

## Risks and open questions

- **SAML library.** XML signature handling is easy to get wrong. The spike in step 33 must choose a maintained, well-reviewed library and test signature wrapping, replay and malformed XML; ADR 0052 records the choice.
- **SCIM library.** A library may not cover our user and group model; the spike in step 35 decides between a library and a small implementation of our own; ADR 0053 records the choice.
- **Proxy authentication.** Allowing proxy headers reverses ADR 0015's "no proxy authentication" rule. The plan keeps it off by default and trusts headers only from configured trusted proxies (mTLS or CIDR); ADR 0046 records the amendment and the tests cover untrusted sources.
- **Secrets in the database.** Encrypting secrets at rest needs a master key from the environment or a file; losing the key makes stored secrets unreadable. The settings page must never display a secret, and the environment must override the database.
- **CodeMirror and CSP.** CodeMirror 6 injects styles at runtime; the strict CSP may need a nonce or hash for its styles. The spike in step 41 settles this and ADR 0051 records the answer.
- **Runtime settings and command startup.** Loading runtime settings from the database means commands open the store before the final configuration is known. Step 36 must keep `config show`, `migrate` and commands that do not need the database working.
- **Jobs without leases.** M3's in-process worker is single-process; a second replica would need M6's leases. Document that M3 is single-node for jobs.
- **Performance of object lists.** Grouping definitions and merging comparisons across sources must be done with database queries and pagination, not by loading every definition into memory. Step 39 measures this.
- **Mockup extras.** The mockups show Overrides, Export YAML, schedules, webhooks and earlier snapshots. Overrides is a disabled placeholder as requested; the others are omitted until their milestones, and earlier snapshots are not supported.

## Gates

- `make check`
- `make test-integration` with `NETBOX_PROFILE=stock` and `NETBOX_PROFILE=branching`
- Playwright suite in CI
- Review checklists: `code-review`, `security-review`, `silent-failure-review`
- Mutations for security and authorization checks, as in M2
- Docs updated in each PR, with the roadmap PR number in a commit after the PR opens
