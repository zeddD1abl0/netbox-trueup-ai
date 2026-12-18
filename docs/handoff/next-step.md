# Handoff: roadmap step 28

**Status:** 2026-12-18. Step 27 on branch `docs/m3-plan` from `main` (`9be1a88`); PR to open after the commit. Milestone 2 closed with step 26 in #59.
**Next step:** roadmap step 28, `feat(web): serve the UI shell with side navigation and built-in themes`, the first step of milestone 3.

## State

- Repository state: `main` is at `9be1a88` (step 26, #59), with Dependabot updates after it. Branch `docs/m3-plan` holds step 27's docs changes; no PR yet.
- Environment: a disposable NetBox may still be running from step 26 (`make netbox-up NETBOX_PROFILE=branching`). It is disposable and goes with `make netbox-down`; start afresh if you need a clean NetBox. `make netbox-up` writes a new superuser token to `.cache/netbox/token`.
- Dependabot's routine updates merge themselves ([ADR 0031](../adr/0031-merge-routine-dependabot-updates-automatically.md)), so `main` can move under the branch. Rebase if it conflicts, and never push to a Dependabot branch.
- First, check that #59 and the Dependabot updates are merged and CI is green. If a check failed, read the failing job's log and fix it before branching.

## Decisions already made

- The milestone 3 plan is in [`decisions/m3-plan-decisions.md`](decisions/m3-plan-decisions.md), with the maintainer's answers of 2026-12-18. The working plan is `plans/m3-web-ui.md`.
- [ADR 0045](../adr/0045-web-ui-side-navigation-and-themes.md): Style A with a dark left side navigation, built-in light, dark and NetBox themes, templ + htmx + CodeMirror 6, no single-page app, embedded assets, strict CSP.
- [ADR 0046](../adr/0046-sign-in-methods-and-proxy-authentication.md): local accounts, OpenID Connect, SAML, opt-in proxy authentication from trusted proxies, and SCIM; amends ADR 0015 for proxy authentication.
- The project is designed against open-source NetBox but must work on NetBox Cloud and Enterprise too ([`decisions/design-against-open-source-netbox.md`](decisions/design-against-open-source-netbox.md)).
- The maintainer settles each step's design before code. Put the decisions below to the maintainer, each with a recommendation, and record the answers in `decisions/step28-web-shell-decisions.md`.

## What is done

- Milestone 1 (list and compare manufacturers and device types) is complete.
- Milestone 2 (import and sync manufacturers and device types) is complete, including step 26's creation parity test.
- Step 27 is done in this branch: the M3 roadmap, architecture and tooling updates, ADRs 0045 and 0046, the M3 decisions note, and this handoff.
- The mockups are in `mockups/`: Style A (chosen, with a side menu), Style B, and Style C (dense terminal). Style A's shared CSS is `mockups/shared-a.css`.

## What is next

Step 28 as the roadmap has it ([docs/roadmap.md](../roadmap.md), milestone 3):

- `serve` command, configuration (`web.listen`, `web.base_url`, timeouts, `web.max_request_size`, `web.theme`), embedded assets, templ and esbuild generation, the dark left sidebar, subhead and container, and the light, dark and NetBox themes with a theme switcher.
- Security headers with a strict Content Security Policy and no inline scripts, `net/http` cross-origin protection, request size limits, rate limits, `/healthz`, a setup page and graceful shutdown.
- No data routes before step 30.

### Read before proposing anything

- **ADRs:** 0012 (layered configuration), 0015 (sign-in, amended by 0046), 0018 (CLI conventions), 0034 (audit), 0045 (web UI side navigation and themes), 0046 (sign-in methods and proxy authentication).
- **`docs/architecture.md`:** "Configuration", "Identity, access and audit", "Web UI (M3)", "Trust boundaries" (B4, B5, B8), "Package layout".
- **`docs/tooling.md`:** §3.5 Web UI, §3.6 Configuration, CLI and service integration, §4 Code quality and testing (Playwright, generated code).
- **Code:** `cmd/netbox-trueup-ai/root.go` (command tree), `internal/config` (settings schema, loader, flags, secrets), `internal/telemetry` (logging), `internal/store` (opening the store), `internal/audit` (actors and through), `internal/filelock` (locks).
- **Mockups:** `mockups/shared-a.css` and `mockups/style-a/` for the Style A look; the side navigation replaces the top bar.

### Questions the design has to answer

- **Settings names and defaults.** Exact keys for `web.listen` (default `127.0.0.1:8080`), `web.base_url`, `web.read_timeout`, `web.write_timeout`, `web.idle_timeout`, `web.max_request_size`, `web.theme` (default `netbox`), and which are process settings (declared only) versus runtime settings (step 36). How `web.base_url` is validated and used for redirects and cookies.
- **Build integration.** How templ and esbuild run in `make generate` and `make generate-check`, where generated Go and bundled JS/CSS live, and how `//go:embed` includes them. Node is already a tool for markdownlint; esbuild needs a pinned version in `mise.toml` and `package.json` or a Go-based esbuild wrapper.
- **Theme CSS.** The CSS variables for light, dark and NetBox themes, how `data-theme` is set server-side, how the theme switcher works without inline scripts (form POST or htmx), and how the preference is stored before users exist (cookie) and after (user preference in step 30).
- **CSP and htmx.** The exact Content Security Policy, whether htmx needs `unsafe-eval` or can run with `allowEval = false`, and how CodeMirror's injected styles will be allowed in step 41 (nonce or hash).
- **Sidebar behavior.** The responsive collapse on narrow screens, the navigation sections (Browse, Sync, Admin, Overrides disabled with tooltip "For M5"), and the user/theme/sign-out area.
- **Setup page.** What `/` shows before any authentication method is configured (step 30 adds sign-in), and how `serve` refuses to start when no authentication method is enabled.
- **Rate limiting.** The algorithm and limits for sign-in and live edit, and whether the limiter is in-process in M3 (single node) with M6 moving it to shared state.
- **Graceful shutdown.** How `serve` stops the HTTP server, the job worker (step 37) and the store, and what it logs.

### Decisions to put to the maintainer, each with a recommendation

1. **Settings names and defaults.** Use the names above; `web.listen` defaults to `127.0.0.1:8080`; `web.base_url` is required when OIDC/SAML is configured and optional otherwise; `web.theme` defaults to `netbox`.
2. **Build integration.** Pin esbuild in `mise.toml` and a small `package.json`; `make generate` runs templ and esbuild; generated files are committed and checked by `make generate-check`.
3. **Theme CSS and switcher.** CSS variables per theme, `data-theme` on `<html>`, a form POST to `/theme` with a cookie for unauthenticated pages; no inline scripts.
4. **CSP and htmx.** Strict CSP with `script-src 'self'`; configure htmx with `allowEval = false`; settle CodeMirror styles in step 41 with a nonce or hash.
5. **Sidebar behavior.** Fixed dark sidebar on wide screens, a `<details>`-based or htmx toggle on narrow screens; navigation sections as above; Overrides disabled with tooltip "For M5".
6. **Setup page.** `/` shows a setup page explaining `netbox-trueup-ai user create --admin` until step 30 adds sign-in; no data routes are exposed.
7. **Rate limiting.** In-process token bucket per IP and session in M3; document that M6 moves it to shared state.
8. **Graceful shutdown.** Stop accepting requests, drain with a timeout, stop the job worker (step 37), close the store; log each step.

## Gates

- `make check`
- `make lint-repo`
- `make generate-check` once templ and esbuild are wired in
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations: break each security header, CSRF check, body limit and rate limit in a copy of the tree under `.cache/mut`, and see its test fail. Keep every mutation in `.cache/step28/mutate.py` so it can be rerun.
- Declined review items: list each one in the PR with its reason, and keep a running list in `docs/handoff/state/step28/declined.md`.
- Docs to update: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `docs/tooling.md`, `internal/web/README.md`, and `docs/roadmap.md` with the real PR number in a commit after the PR opens.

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
- The GPG cache lasts about 10 minutes, shorter than a review round. Keep each commit message in `.cache/commit-step28*.txt` and stage beforehand. Commit with `timeout 90 git commit ...`: a timed-out pinentry otherwise hangs. If signing times out, stop and ask the maintainer to unlock it (`echo test | gpg --clearsign > /dev/null`), then retry. Ask once for several commits where you can. Check with `git log --show-signature -1`. Lefthook's lint reads the working tree, so stash unstaged changes that don't build before committing.
- This machine runs other projects' containers. Filter `docker ps`, and never touch them.

## Open questions

- None yet. Put step 28's design decisions to the maintainer before writing code.
