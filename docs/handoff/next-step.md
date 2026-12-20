# Handoff: roadmap step 30

**Status:** 2026-12-20. Step 29 is in PR #68 (`feat/web-tls`); step 29's decisions are recorded and all gates pass. PR #67 (`test(deps): bump netbox-branching to 1.2.5`) replaces Dependabot PR #63. Milestone 2 closed with step 26 in #59.
**Next step:** roadmap step 30, `feat(auth): local accounts, sessions and built-in roles`, the third step of milestone 3.

## State

- Repository state: `main` is at `f0f57a8` (the step 29 handoff, #66). Step 29 is in PR #68 on branch `feat/web-tls`; wait for #68 to merge, then create the step 30 branch from `main`. PR #67 (netbox-branching 1.2.5) is also open; it may merge before or after #68.
- Environment: a disposable NetBox may still be running from earlier work (`make netbox-up NETBOX_PROFILE=branching`). It is disposable and goes with `make netbox-down`; `make netbox-up` writes a new superuser token to `.cache/netbox/token`. Step 30 doesn't need NetBox, but CI runs the integration tests.
- Dependabot's routine updates merge themselves ([ADR 0031](../adr/0031-merge-routine-dependabot-updates-automatically.md)), so `main` can move under the branch. Rebase if it conflicts, and never push to a Dependabot branch.
- First, check that #68 and #67 are merged and CI is green. If a check failed, read the failing job's log and fix it before branching.

## Decisions already made

- The milestone 3 plan is in [`decisions/m3-plan-decisions.md`](decisions/m3-plan-decisions.md), with the maintainer's answers of 2026-12-18. The working plan is `plans/m3-web-ui.md`.
- [ADR 0045](../adr/0045-web-ui-side-navigation-and-themes.md): Style A with a dark left side navigation, built-in light, dark and NetBox themes, templ + htmx + CodeMirror 6, no single-page app, embedded assets, strict CSP.
- [ADR 0046](../adr/0046-sign-in-methods-and-proxy-authentication.md): local accounts, OpenID Connect, SAML, opt-in proxy authentication from trusted proxies, and SCIM; amends ADR 0015 for proxy authentication. Proxy authentication uses `web.tls.client_ca_file` or `web.trusted_proxies`; if neither is configured, `serve` refuses to enable it (step 34).
- [ADR 0050](../adr/0050-https-mtls-and-trusted-proxies.md): direct HTTPS or an upstream reverse proxy, TLS 1.2 minimum, mTLS client CA, trusted proxy CIDRs, forwarded header handling, HSTS/Secure cookies, no `InsecureSkipVerify`, no trust in `X-Forwarded-Host`.
- Step 28's decisions are in [`decisions/step28-web-shell-decisions.md`](decisions/step28-web-shell-decisions.md): `web.*` settings, templ + esbuild, themes, strict CSP with htmx `allowEval = false`, in-process token-bucket rate limits, graceful shutdown with a fixed 15-second HTTP drain.
- Step 29's decisions are in [`decisions/step29-https-proxies-decisions.md`](decisions/step29-https-proxies-decisions.md): `web.tls.*` and `web.trusted_proxies`, TLS/mTLS listener, right-to-left `X-Forwarded-For`, rightmost `X-Forwarded-Proto`, resolved client address and scheme in the request context, HSTS/Secure cookies/CSP upgrade.
- Step 28's declined items are in [`state/step28/declined.md`](state/step28/declined.md); step 29's are in [`state/step29/declined.md`](state/step29/declined.md) (none yet).
- The project is designed against open-source NetBox but must work on NetBox Cloud and Enterprise too ([`decisions/design-against-open-source-netbox.md`](decisions/design-against-open-source-netbox.md)).
- The maintainer settles each step's design before code. Put the decisions below to the maintainer, each with a recommendation, and record the answers in `decisions/step30-auth-decisions.md`.

## What is done

- Milestone 1 (list and compare manufacturers and device types) is complete.
- Milestone 2 (import and sync manufacturers and device types) is complete, including step 26's creation parity test.
- Step 27 (M3 plan, ADRs 0045 and 0046) is merged in #64.
- Step 28 is merged in #65:
  - `serve` command in [`cmd/netbox-trueup-ai/serve.go`](../../cmd/netbox-trueup-ai/serve.go): loads configuration, opens and migrates the store, listens, logs the address, drains HTTP for 15 seconds on SIGINT/SIGTERM, stops the job worker (step 37 hook), closes the store, and logs each step. Exit 0 on clean shutdown, 1 on listen/serve/forced-close/store-close error, 3 on configuration error.
  - [`internal/web`](../../internal/web/README.md): templ layout with the dark left sidebar, subhead and container, setup page, `/healthz`, `/theme`, 404/500 pages, embedded assets, and the middleware chain (request ID, client address and scheme resolution, structured logging, security headers with strict CSP, recovery, `http.CrossOriginProtection`, `http.MaxBytesReader`, per-route token-bucket rate limits).
  - Themes: `netbox` (default), `light` and `dark` as CSS custom properties; `data-theme` set server-side from the user preference (step 30+), the `trueup_theme` cookie or `web.theme`; the sidebar form POSTs to `/theme` and works without JavaScript.
  - Build: templ and esbuild pinned in `mise.toml`; `package.json`/`package-lock.json` pin esbuild and htmx; `make generate` runs templ and esbuild; `make generate-check` regenerates into a temp directory and diffs; generated `*_templ.go` and `internal/web/assets/dist/*` are committed and embedded with `//go:embed`; `make tools` runs `mise install` and `npm ci`; CI's lint job runs `npm ci` before `make generate-check`.
  - `web.base_url` path prefixes are supported: routes mount under the path, links and cookies include it, and `/trueup` redirects to `/trueup/`.
- Step 29 is in PR #68:
  - Settings in [`internal/config`](../../internal/config): `web.tls.enabled` (default false), `web.tls.cert_file`, `web.tls.key_file`, `web.tls.client_ca_file`, `web.tls.min_version` (default `1.2`, values `1.2` or `1.3`) and `web.trusted_proxies` (IPv4/IPv6 CIDRs). `web.tls.*` are process settings; `web.trusted_proxies` is a runtime setting in step 36. Certificate, key and CA files are read and validated at load; bad files are configuration errors (exit 3). Warnings for TLS enabled with a non-https `web.base_url`, a world-readable key file, and `0.0.0.0/0` or `::/0` trusted proxies.
  - `serve` builds the `tls.Config` (TLS 1.2 or 1.3, certificate chain, `RequireAndVerifyClientCert` with a client CA pool for mTLS, HTTP/2 on, no `InsecureSkipVerify`); `web.Server.Serve` uses `ServeTLS` when `TLSConfig` is set and plain HTTP otherwise; certificates reload on restart.
  - Trusted proxy resolution: `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only when `RemoteAddr` is in `web.trusted_proxies`; `X-Forwarded-For` is walked right to left, skipping trusted addresses; malformed headers are ignored; `X-Forwarded-Proto` takes the rightmost value and accepts only `http` or `https`; `X-Forwarded-Host`, `Forwarded` and `X-Real-IP` are never trusted. The resolved client address and scheme are stored in the request context and used for logging, rate limiting, security headers, cookies and later audit events.
  - HSTS `max-age=31536000`, `Secure` cookies and CSP `upgrade-insecure-requests` when `web.base_url` is `https` or the resolved scheme is `https`.
  - Tests: `internal/config` covers settings, validation, warnings, list syntax and `config show`; `internal/web` covers TLS and mTLS with generated certificates, TLS minimum versions, HTTP/2, trusted and untrusted forwarded headers, client address resolution, HSTS, Secure cookies, CSP upgrade, redirects with hostile host headers and rate limits keyed by the resolved client; `cmd` covers `serve` TLS and mTLS listeners, bad certificate/key exit 3, `webTLSConfig` and help text.
  - Gates: `make check`, `make lint-repo` and `make generate-check` pass; 31/31 mutations killed in `.cache/step29/mutate.py`; review checklists applied; no declined items yet.
  - Docs updated: `docs/configuration.md`, `docs/usage.md` (Kubernetes with a proxy and mTLS), `docs/architecture.md`, `internal/web/README.md`, `docs/adr/0050-https-mtls-and-trusted-proxies.md`, `docs/adr/README.md`, `docs/roadmap.md` (step 29 done in #68), and the handoff decisions.

## What is next

Step 30 as the roadmap has it ([docs/roadmap.md](../roadmap.md), milestone 3):

- `internal/auth` and `internal/policy`: argon2id local accounts, our own session table by default, built-in roles (Viewer, Operator, Approver, Administrator), role grants with scope "everything", and authorization checks in every handler.
- Sign-in and sign-out pages, session rotation, idle and absolute expiry, revocation, `Secure`, `HttpOnly` and `SameSite=Lax` cookies, and safe local redirects.
- CLI `user create --admin`, `user passwd`, `user list`, `user disable` and `user delete`; `auth.local.enabled` (default true); `serve` refuses to start if no authentication method is enabled; deleting the last enabled administrator is refused unless another authentication method is enabled.
- Audit actor kind `web_user`, through `web`, the authentication method and the client address; sign-ins, failed sign-ins, sign-outs, user changes and role changes are audited.
- ADR 0047 (to be written): sessions and the OpenID Connect library, closing the scs spike.
- Store migrations on both engines: `users`, `sessions`, `role_grants`; store methods and shared tests.
- Tests: password hashing, session lifecycle, cookie flags, CSRF, role checks, sign-in rate limit, audit events, store tests on both engines.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`.

### Read before proposing anything

- **ADRs:** 0012 (layered configuration), 0014 (audit every action), 0015 (sign-in and provisioning, amended by 0046), 0016 (permissions and approval policies), 0018 (CLI conventions), 0034 (audit what changes what TrueUp manages), 0045 (web UI side navigation and themes), 0046 (sign-in methods and proxy authentication), 0050 (HTTPS, mTLS and trusted proxies), and step 28's and step 29's decisions.
- **`docs/architecture.md`:** "Configuration", "Identity, access and audit", "Web UI (M3)", "Trust boundaries" (B4, B5, B8), "Package layout".
- **`docs/tooling.md`:** §3.5 Web UI (`golang.org/x/crypto/argon2`, `scs` spike), §3.6 Configuration, CLI and service integration, §4 Code quality and testing.
- **Code:** `internal/web` (`web.go`, `middleware.go`, `theme.go`, `ratelimit.go`, `tls_test.go`), `cmd/netbox-trueup-ai/serve.go`, `internal/config` (settings schema, loader, flags, validation), `internal/audit` (actors, through, actions, `By.ClientAddress`), `internal/store` (interface, sqlite, postgres, storetest), `internal/telemetry` (logging).
- **Mockups:** `mockups/shared-a.css` and `mockups/style-a/` for the Style A look; the sign-in page should match the shell.

### Questions the design has to answer

- **Settings names, defaults and bounds.** Exact keys for `auth.local.enabled` (default true), session idle and absolute timeouts, the session cookie name, and the password policy. Which are process settings (declared only) versus runtime settings (step 36)? How are they validated?
- **Password hashing.** Argon2id parameters (time, memory, threads, key length, salt length), the PHC string format, constant-time verification, and rehashing when parameters change. How is the password read by the CLI without putting it on the command line?
- **Sessions.** The `sessions` table schema, token generation and hashing, cookie flags and `Path`, rotation on sign-in, idle and absolute expiry, how often `last_seen` is updated, revocation on sign-out, disable, delete and password change, and cleanup of expired sessions. Does `scs` fit, or is our own table better (ADR 0047)?
- **Roles and actions.** The action list and the built-in role matrix (Viewer, Operator, Approver, Administrator), role grants with scope "everything" in M3, and how custom roles (step 31) will extend it. With approval policies off in M3, applying is approving.
- **Authorization middleware.** How every handler declares the action it needs, deny by default, the 403 page, hiding unavailable navigation items, and tests for each role.
- **CLI user commands.** `user create --admin`, `user passwd`, `user list`, `user disable`, `user delete`; how passwords are prompted for; audit as CLI actors; the first-administrator bootstrap; the last-administrator guard; `serve` refusing to start when no authentication method is enabled.
- **Sign-in and sign-out.** Routes, generic error messages, rate limits (10/minute per IP and 5/15 minutes per IP and username), CSRF, safe local `next` redirects, the setup page when no users exist, and audit events for sign-in, failed sign-in and sign-out.
- **Audit.** `audit.ActorKind` `WebUser`, `audit.Through` `Web`, the authentication method and the client address from step 29; which actions are audited and what details they carry.
- **ADR 0047.** What it records: our own session table (or `scs`), token hashing, rotation, expiry, revocation, cookie flags, and the OpenID Connect library (`go-oidc` plus `golang.org/x/oauth2`, used in step 32).
- **Tests and mutations.** Password hashing, session lifecycle, cookie flags, CSRF, role checks, sign-in rate limit, audit events, store tests on both engines; mutations for password verification, session expiry, revocation, role checks, the last-administrator guard, rate limits and cookie flags.
- **Docs.** `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `internal/auth/README.md` (if a new package), `docs/adr/0047-*.md`, and `docs/roadmap.md` with the PR number after the PR opens.

### Decisions to put to the maintainer, each with a recommendation

1. **Settings names and defaults.** Add `auth.local.enabled` (bool, default true), `auth.session.idle_timeout` (default `12h`, bounds `5m`–`7d`), `auth.session.absolute_timeout` (default `7d`, bounds `1h`–`30d`), `auth.session.cookie_name` (default `trueup_session`) and `auth.password.min_length` (default `12`, bounds `8`–`128`). `auth.local.enabled` and the session timeouts are runtime settings in step 36, declared only in step 30; `auth.session.cookie_name` and `auth.password.min_length` are process settings. `auth.local.enabled` false disables local sign-in and allows local users to be deleted; `serve` refuses to start if no authentication method is enabled.
2. **Password hashing.** Argon2id with time 1, memory 64 MiB, threads 4, key length 32 and salt length 16, stored in PHC string format (`$argon2id$v=19$m=65536,t=1,p=4$...`), verified in constant time, and rehashed on sign-in when the parameters change. Passwords are read from a terminal prompt (or stdin when not a terminal), never from a flag or environment variable.
3. **Sessions.** Our own `sessions` table: ID, user ID, SHA-256 hash of a 32-byte random token, created, last seen, idle expiry, absolute expiry, revoked time, client address and user agent. The cookie is `HttpOnly`, `SameSite=Lax`, `Secure` when HTTPS, `Path` = base path or `/`, and `Max-Age` = the absolute timeout. Rotate the token on sign-in; update `last_seen` at most once a minute; revoke on sign-out, disable, delete and password change; delete expired sessions periodically. ADR 0047 records the choice and evaluates `scs`.
4. **Roles and actions.** Actions: view; import and choose primaries; override and edit; build plans; approve plans; apply plans; create branches; administer sources, settings, policies, users and webhooks. Built-in roles: Viewer (view), Operator (view, import and choose primaries, override and edit, build plans, apply plans), Approver (view, approve plans, apply plans), Administrator (all actions). With approval policies off in M3, applying is approving. Role grants have scope "everything" in M3; custom roles arrive in step 31.
5. **Authorization middleware.** Every handler declares the action it needs; deny by default; a 403 page in the shell layout; navigation hides items the user can't use; tests for each role and each route.
6. **CLI user commands.** `user create --admin`, `user passwd`, `user list`, `user disable`, `user delete`; passwords prompted for, never on the command line; audited as CLI actors; `--admin` grants the Administrator role; the first administrator is created with `user create --admin`; deleting the last enabled administrator is refused unless another authentication method is enabled; `user disable` and `user delete` revoke sessions.
7. **Sign-in and sign-out.** `/signin` GET and POST, `/signout` POST; generic error messages; rate limits 10/minute per IP and 5/15 minutes per IP and username; CSRF via `http.CrossOriginProtection`; safe local `next` redirects; `/` shows the setup page when no users exist and no external authentication method is configured, otherwise redirects to `/signin` or the home page; audit sign-in, failed sign-in and sign-out with the authentication method and client address.
8. **Audit.** Add `audit.ActorKind` `WebUser`, `audit.Through` `Web`, the authentication method and the client address from step 29; record sign-in, failed sign-in, sign-out, user changes and role changes; keep the audit log append-only and in the same transaction as the change.
9. **ADR 0047.** Write `docs/adr/0047-sessions-and-openid-connect-library.md` recording our own session table (or `scs` if the spike shows it is clearly better), token hashing, rotation, expiry, revocation, cookie flags, and the OpenID Connect library (`go-oidc` plus `golang.org/x/oauth2`, used in step 32).
10. **Tests and mutations.** Add tests for password hashing, session lifecycle, cookie flags, CSRF, role checks, sign-in rate limits, audit events and store tests on both engines; add mutations for password verification, session expiry, revocation, role checks, the last-administrator guard, rate limits and cookie flags to `.cache/step30/mutate.py`.
11. **Docs.** Update `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `internal/auth/README.md` (if a new package), `docs/adr/0047-*.md`, and `docs/roadmap.md` with the PR number after the PR opens.

## Gates

- `make check`
- `make lint-repo`
- `make generate-check`
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations: break password verification, session expiry, revocation, role checks, the last-administrator guard, rate limits and cookie flags in a copy of the tree under `.cache/mut`, and see the tests fail. Keep every mutation in `.cache/step30/mutate.py` so it can be rerun.
- Declined review items: list each one in the PR with its reason, and keep a running list in `docs/handoff/state/step30/declined.md`.
- Docs to update: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `internal/auth/README.md` (if a new package), `docs/adr/0047-*.md`, and `docs/roadmap.md` with the real PR number in a commit after the PR opens.

## Gotchas

[`gotchas.md`](gotchas.md) lists traps from earlier steps. The ones most likely to matter here:

- Never `cd` into `.cache/`, fetched trees or the integration copies; use absolute paths, or `make -C`, `go -C`.
- TrueUp reads every `TRUEUP_` environment variable as a setting, so name a profiling or test variable otherwise.
- A measurement's config points `netbox.token_file` at `.cache/netbox/token`; never put the token in a config, since an error can print it.
- A tool call's JSON can turn `\uXXXX` escapes into literal characters: build Go escapes with `chr(92)` in a Python script, and check the result.
- go-cmp panics on unexported fields, so keep JSON result types that tests compare free of them; use `cmpopts.EquateComparable` for `netip.Prefix` and similar types.
- A test helper that does I/O takes `ctx` first.
- `tail` on a full test run's output can hide a failing package: grep for `FAIL` too.
- A background command's output file is its whole transcript: don't read it; wait for its completion notification.
- The GPG cache lasts about 10 minutes, shorter than a review round. Keep each commit message in `.cache/commit-step30*.txt` and stage beforehand. Commit with `timeout 90 git commit ...`: a timed-out pinentry otherwise hangs. If signing times out, stop and ask the maintainer to unlock it (`echo test | gpg --clearsign > /dev/null`), then retry. Ask once for several commits where you can. Check with `git log --show-signature -1`. Lefthook's lint reads the working tree, so stash unstaged changes that don't build before committing.
- This machine runs other projects' containers. Filter `docker ps`, and never touch them.
- Step 28/29 traps: templ treats `for`/`if`/`switch` in text as statements (write `{ "for" }`); templ auto-imports `github.com/a-h/templ`; `templ generate -f` is one file, use `-path`; `go get` adds templ as indirect until `go mod tidy`; CodeQL's `go/bad-redirect-check` wants an explicit second-character check; `http.CrossOriginProtection` needs `AddTrustedOrigin` for `web.base_url` behind a proxy that rewrites `Host`; gosec G124/G710/G402/G705 and `contextcheck` need targeted `//nolint` comments; `noctx` wants `NewRequestWithContext`, `net.ListenConfig` and `http.NewRequestWithContext` in tests; `make tools` runs `npm ci`; `serve` tests inject a listener through `app.listenFn` (ctx first); `internal/web` tests use `Config.testHandler` at `/__test`; `safeLocalPath` must check decoded `u.Path`; `render` must write 500 on template errors; `serve` must close the listener and exit 1 on forced shutdown; `web.idle_timeout` uses `shortDuration` so `config show` prints `1m`; `plans/` is untracked and shouldn't be committed; `apply_diff` can turn leading spaces in raw YAML strings into tabs, so check test fixtures with Python and use spaces; `web.tls.min_version` is `kindScalar` so YAML `1.3` works unquoted; `web.trusted_proxies` is a YAML list in the file and comma-separated in the environment and flag; `web.tls.*` files are read at load, so a bad file is exit 3; `web.trusted_proxies` is runtime in step 36, declared only in step 29.

## Open questions

- None yet. Put step 30's design decisions to the maintainer before writing code.
