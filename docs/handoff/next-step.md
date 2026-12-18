# Handoff: roadmap step 29

**Status:** 2026-12-18. Step 28 merged in #65 (`445a7ef`); `main` is at `445a7ef` and all checks are green. Milestone 2 closed with step 26 in #59.
**Next step:** roadmap step 29, `feat(web): support HTTPS, mTLS and trusted proxies`, the second step of milestone 3.

## State

- Repository state: `main` is at `445a7ef` (step 28, #65). Branch `feat/web-shell` is merged; create the step 29 branch from `main`.
- Environment: a disposable NetBox may still be running from earlier work (`make netbox-up NETBOX_PROFILE=branching`). It is disposable and goes with `make netbox-down`; `make netbox-up` writes a new superuser token to `.cache/netbox/token`. Step 29 doesn't need NetBox, but CI runs the integration tests.
- Dependabot's routine updates merge themselves ([ADR 0031](../adr/0031-merge-routine-dependabot-updates-automatically.md)), so `main` can move under the branch. Rebase if it conflicts, and never push to a Dependabot branch.
- First, check that #65 and the Dependabot updates are merged and CI is green. If a check failed, read the failing job's log and fix it before branching.

## Decisions already made

- The milestone 3 plan is in [`decisions/m3-plan-decisions.md`](decisions/m3-plan-decisions.md), with the maintainer's answers of 2026-12-18. The working plan is `plans/m3-web-ui.md`.
- [ADR 0045](../adr/0045-web-ui-side-navigation-and-themes.md): Style A with a dark left side navigation, built-in light, dark and NetBox themes, templ + htmx + CodeMirror 6, no single-page app, embedded assets, strict CSP.
- [ADR 0046](../adr/0046-sign-in-methods-and-proxy-authentication.md): local accounts, OpenID Connect, SAML, opt-in proxy authentication from trusted proxies, and SCIM; amends ADR 0015 for proxy authentication. Proxy authentication uses `web.tls.client_ca_file` or `web.trusted_proxies`; if neither is configured, `serve` refuses to enable it (step 34).
- Step 28's decisions are in [`decisions/step28-web-shell-decisions.md`](decisions/step28-web-shell-decisions.md): `web.listen` (default `127.0.0.1:8080`), `web.base_url` (optional, absolute `http`/`https` URL with an optional path prefix, required for OIDC/SAML), `web.read_timeout` (`15s`), `web.write_timeout` (`30s`), `web.idle_timeout` (`1m`), `web.max_request_size` (`1MiB`), `web.theme` (`netbox`); `web.base_url` and `web.theme` become runtime settings in step 36; themes are per-user with `web.theme` as the default; strict CSP with htmx `allowEval = false`; in-process token-bucket rate limits; graceful shutdown with a fixed 15-second HTTP drain.
- Step 28's declined items are in [`state/step28/declined.md`](state/step28/declined.md), including the fixed 15-second shutdown drain, our own token bucket instead of `golang.org/x/time/rate`, and `style-src 'self'` with CodeMirror styles settled in step 41.
- The project is designed against open-source NetBox but must work on NetBox Cloud and Enterprise too ([`decisions/design-against-open-source-netbox.md`](decisions/design-against-open-source-netbox.md)).
- The maintainer settles each step's design before code. Put the decisions below to the maintainer, each with a recommendation, and record the answers in `decisions/step29-https-proxies-decisions.md`.

## What is done

- Milestone 1 (list and compare manufacturers and device types) is complete.
- Milestone 2 (import and sync manufacturers and device types) is complete, including step 26's creation parity test.
- Step 27 (M3 plan, ADRs 0045 and 0046) is merged in #64.
- Step 28 is merged in #65:
  - `serve` command in [`cmd/netbox-trueup-ai/serve.go`](../../cmd/netbox-trueup-ai/serve.go): loads configuration, opens and migrates the store, listens, logs the address, drains HTTP for 15 seconds on SIGINT/SIGTERM, stops the job worker (step 37 hook), closes the store, and logs each step. Exit 0 on clean shutdown, 1 on listen/serve/forced-close/store-close error, 3 on configuration error.
  - [`internal/web`](../../internal/web/README.md): templ layout with the dark left sidebar, subhead and container, setup page, `/healthz`, `/theme`, 404/500 pages, embedded assets, and the middleware chain (request ID, structured logging, security headers with strict CSP, recovery, `http.CrossOriginProtection`, `http.MaxBytesReader`, per-route token-bucket rate limits).
  - Themes: `netbox` (default), `light` and `dark` as CSS custom properties; `data-theme` set server-side from the user preference (step 30+), the `trueup_theme` cookie or `web.theme`; the sidebar form POSTs to `/theme` and works without JavaScript.
  - Build: templ and esbuild pinned in `mise.toml`; `package.json`/`package-lock.json` pin esbuild and htmx; `make generate` runs templ and esbuild; `make generate-check` regenerates into a temp directory and diffs; generated `*_templ.go` and `internal/web/assets/dist/*` are committed and embedded with `//go:embed`; `make tools` runs `mise install` and `npm ci`; CI's lint job runs `npm ci` before `make generate-check`.
  - `web.base_url` path prefixes are supported: routes mount under the path, links and cookies include it, and `/trueup` redirects to `/trueup/`.
  - Tests: `internal/web` covers the setup page, security headers, themes and switcher, cross-origin protection, body limits, rate limits, `/healthz`, 404s and assets, base paths, recovery, request IDs, embedded assets and shutdown; `cmd` covers `serve` startup, shutdown, listen/config/store errors and help.
  - Gates: `make check`, `make lint-repo` and `make generate-check` pass; 18/18 mutations killed in `.cache/step28/mutate.py`; CI (Lint and scan, Test oldstable/stable, Integration tests stock/branching, CodeQL, Conventional title, Signed commits) is green.
  - CodeQL's `go/bad-redirect-check` on `safeLocalPath` was fixed in `738a4e0` by checking the second character explicitly; no open code-scanning or Dependabot alerts remain.
  - Docs updated: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `docs/tooling.md`, `internal/web/README.md`, `docs/roadmap.md` (step 28 done in #65), and the handoff decisions/gotchas.

## What is next

Step 29 as the roadmap has it ([docs/roadmap.md](../roadmap.md), milestone 3):

- `web.tls.enabled` (default false, upstream reverse proxy), `web.tls.cert_file`, `web.tls.key_file`, `web.tls.client_ca_file` for mTLS, `web.tls.min_version` and `web.trusted_proxies`.
- `X-Forwarded-For` and `X-Forwarded-Proto` are trusted only from configured trusted proxies; the client address is resolved from the rightmost untrusted address; HSTS and Secure cookies follow `web.base_url` and the resolved scheme.
- ADR 0050 (to be written): HTTPS, mTLS and trusted proxies.

### Read before proposing anything

- **ADRs:** 0012 (layered configuration), 0018 (CLI conventions), 0045 (web UI side navigation and themes), 0046 (sign-in methods and proxy authentication), and step 28's decisions.
- **`docs/architecture.md`:** "Configuration", "Identity, access and audit", "Web UI (M3)", "Trust boundaries" (B4, B5, B8), "Package layout".
- **`docs/tooling.md`:** §3.5 Web UI (`crypto/tls` standard library), §3.6 Configuration, CLI and service integration, §4 Code quality and testing.
- **Code:** `internal/web` (`web.go`, `middleware.go`, `theme.go`, `assets.go`, `ratelimit.go`), `cmd/netbox-trueup-ai/serve.go`, `internal/config` (settings schema, loader, flags, validation), `internal/telemetry` (logging), `internal/audit` (actors and through).
- **Mockups:** `mockups/shared-a.css` and `mockups/style-a/` for the Style A look; step 29 doesn't change the layout.

### Questions the design has to answer

- **Settings names, defaults and bounds.** Exact keys for `web.tls.enabled` (default false), `web.tls.cert_file`, `web.tls.key_file`, `web.tls.client_ca_file`, `web.tls.min_version` (default `1.2`), and `web.trusted_proxies` (CIDRs). Which are process settings (declared only) versus runtime settings (step 36)? How are cert/key/CA files validated and read? What happens when `web.tls.enabled` is true without cert/key, or `client_ca_file` is set without TLS?
- **TLS listener and mTLS.** How `serve` builds the `tls.Config` (minimum version, certificates, client CA, `RequireAndVerifyClientCert`), whether HTTP/2 stays on, how cert reload works (restart in step 29), and how `serve` reports bad certs/keys/CA files (configuration error, exit 3).
- **Trusted proxy resolution.** How `web.trusted_proxies` is parsed (list of CIDRs, IPv4 and IPv6), how `X-Forwarded-For` is walked from the rightmost untrusted address, how `X-Forwarded-Proto` is trusted and validated, what happens with malformed headers, and how the resolved client address reaches logging, rate limiting and later audit events.
- **HSTS, Secure cookies and CSP.** When HSTS is sent (`web.base_url` https or resolved scheme https), its value (`max-age=31536000`, no `includeSubDomains` by default), when cookies are `Secure`, and when the CSP includes `upgrade-insecure-requests`. Redirects must keep using `web.base_url`, never `Host` or `X-Forwarded-Host`.
- **ADR 0050.** What it records: direct HTTPS or upstream proxy, TLS 1.2 minimum, mTLS client CA, trusted proxy CIDRs, forwarded header handling, HSTS/Secure cookies, no `InsecureSkipVerify`, cert reload by restart, and no trust in `X-Forwarded-Host`.
- **Tests and mutations.** `httptest` TLS server, client certificates, trusted and untrusted forwarded headers, client address resolution, HSTS and cookie flags, config validation, `serve` TLS listener; mutations for the trusted-proxy check, HSTS, Secure cookies, client address resolution, TLS minimum version and client-cert requirement.

### Decisions to put to the maintainer, each with a recommendation

1. **Settings names and defaults.** Add `web.tls.enabled` (bool, default false), `web.tls.cert_file` (path), `web.tls.key_file` (path), `web.tls.client_ca_file` (path), `web.tls.min_version` (string, default `1.2`, values `1.2` or `1.3`) and `web.trusted_proxies` (list of CIDRs, default empty). `web.tls.*` are process settings (declared only, restart to change); `web.trusted_proxies` is a runtime setting in step 36, declared only in step 29. `web.tls.enabled` true requires `cert_file` and `key_file`; `client_ca_file` requires `web.tls.enabled`; invalid CIDRs, versions or unreadable files are configuration errors (exit 3). Warn when `web.tls.enabled` is true and `web.base_url` isn't `https`.
2. **TLS listener and mTLS.** `serve` builds a `tls.Config` with `MinVersion` from `web.tls.min_version`, the certificate from `cert_file`/`key_file`, and, when `client_ca_file` is set, `ClientAuth: tls.RequireAndVerifyClientCert` with `ClientCAs` from the file. No `InsecureSkipVerify`; HTTP/2 stays on; certificates reload on restart in step 29. `web.tls.enabled` false keeps plain HTTP for an upstream reverse proxy.
3. **Trusted proxy resolution.** Parse `web.trusted_proxies` as CIDRs; trust `X-Forwarded-For` and `X-Forwarded-Proto` only when `RemoteAddr` is in a trusted CIDR. Walk `X-Forwarded-For` from right to left, skipping trusted addresses; the first untrusted address is the client, or the leftmost if all are trusted. Validate every address; a malformed header is ignored and `RemoteAddr` is used (log at debug/warn). Trust `X-Forwarded-Proto` only from a trusted proxy, take the rightmost value, and accept only `http` or `https`. Never trust `X-Forwarded-Host`; redirects keep using `web.base_url`. The resolved client address feeds logging, rate limiting and later audit events.
4. **HSTS, Secure cookies and CSP.** Send `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains` or `preload` by default) when `web.base_url` is `https` or the resolved scheme is `https`. Set `Secure` on cookies when `web.base_url` is `https` or the resolved scheme is `https`. Include `upgrade-insecure-requests` in the CSP under the same condition. Never send HSTS on a plain HTTP response with no trusted HTTPS scheme.
5. **ADR 0050.** Write ADR 0050 recording direct HTTPS or upstream proxy, TLS 1.2 minimum, mTLS client CA, trusted proxy CIDRs, forwarded header handling, HSTS/Secure cookies, no `InsecureSkipVerify`, cert reload by restart, and no trust in `X-Forwarded-Host`.
6. **Tests and mutations.** Add `httptest` TLS tests with a self-signed cert and client certificates, trusted and untrusted `X-Forwarded-For`/`X-Forwarded-Proto` cases, client address resolution, HSTS and cookie flags, config validation, and a `serve` TLS listener test. Add mutations for the trusted-proxy check, HSTS, Secure cookies, client address resolution, TLS minimum version and client-cert requirement to `.cache/step29/mutate.py`.
7. **Docs.** Update `docs/configuration.md` (new settings), `docs/architecture.md` (TLS, mTLS, trusted proxies, client address), `docs/usage.md` (Kubernetes deployment with a proxy and mTLS), `internal/web/README.md` (TLS and trusted proxies), and `docs/roadmap.md` with the PR number after the PR opens.

## Gates

- `make check`
- `make lint-repo`
- `make generate-check`
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations: break the trusted-proxy check, HSTS, Secure cookies, client address resolution, TLS minimum version and client-cert requirement in a copy of the tree under `.cache/mut`, and see the tests fail. Keep every mutation in `.cache/step29/mutate.py` so it can be rerun.
- Declined review items: list each one in the PR with its reason, and keep a running list in `docs/handoff/state/step29/declined.md`.
- Docs to update: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `internal/web/README.md`, `docs/adr/0050-*.md`, and `docs/roadmap.md` with the real PR number in a commit after the PR opens.

## Gotchas

[`gotchas.md`](gotchas.md) lists traps from earlier steps. The ones most likely to matter here:

- Never `cd` into `.cache/`, fetched trees or the integration copies; use absolute paths, or `make -C`, `go -C`.
- TrueUp reads every `TRUEUP_` environment variable as a setting, so name a profiling or test variable otherwise.
- A measurement's config points `netbox.token_file` at `.cache/netbox/token`; never put the token in a config, since an error can print it.
- A tool call's JSON can turn `\uXXXX` escapes into literal characters: build Go escapes with `chr(92)` in a Python script, and check the result.
- go-cmp panics on unexported fields, so keep JSON result types that tests compare free of them.
- A test helper that does I/O takes `ctx` first.
- `tail` on a full test run's output can hide a failing package: grep for `FAIL` too.
- A background command's output file is its whole transcript: don't read it; wait for its completion notification.
- The GPG cache lasts about 10 minutes, shorter than a review round. Keep each commit message in `.cache/commit-step29*.txt` and stage beforehand. Commit with `timeout 90 git commit ...`: a timed-out pinentry otherwise hangs. If signing times out, stop and ask the maintainer to unlock it (`echo test | gpg --clearsign > /dev/null`), then retry. Ask once for several commits where you can. Check with `git log --show-signature -1`. Lefthook's lint reads the working tree, so stash unstaged changes that don't build before committing.
- This machine runs other projects' containers. Filter `docker ps`, and never touch them.
- Step 28 traps: templ treats `for`/`if`/`switch` in text as statements (write `{ "for" }`); templ auto-imports `github.com/a-h/templ`; `templ generate -f` is one file, use `-path`; `go get` adds templ as indirect until `go mod tidy`; CodeQL's `go/bad-redirect-check` wants an explicit second-character check; `http.CrossOriginProtection` needs `AddTrustedOrigin` for `web.base_url` behind a proxy that rewrites `Host`; gosec G124/G710 and `contextcheck` need targeted `//nolint` comments; `noctx` wants `NewRequestWithContext`, `net.ListenConfig` and `http.NewRequestWithContext` in tests; `make tools` runs `npm ci`; `serve` tests inject a listener through `app.listenFn` (ctx first); `internal/web` tests use `Config.testHandler` at `/__test`; `safeLocalPath` must check decoded `u.Path`; `render` must write 500 on template errors; `serve` must close the listener and exit 1 on forced shutdown; `web.idle_timeout` uses `shortDuration` so `config show` prints `1m`; `plans/` is untracked and shouldn't be committed.

## Open questions

- None yet. Put step 29's design decisions to the maintainer before writing code.
