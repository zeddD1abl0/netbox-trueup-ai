# Handoff: roadmap step 32

**Status:** 2026-12-23. Step 31 is complete on branch `feat/custom-roles-admin` (from `c0d0dd6`, step 30's merge #69), awaiting its pull request and merge; its decisions are recorded and all gates pass, including the mutation pass (28 killed, 2 documented equivalent mutants). Steps 27–30 are merged (#64, #65, #68, #69).
**Next step:** roadmap step 32, `feat(auth): sign in with OpenID Connect`, the fifth step of milestone 3.

## State

- Repository state: step 31 lives on `feat/custom-roles-admin` in six commits (store, policy, storetest, web, CLI, docs). Wait for its PR to merge, then create the step 32 branch from `main`.
- Environment: step 32 doesn't need NetBox, but CI runs the integration tests; a disposable NetBox may still be running from earlier work (`make netbox-down` removes it).
- Dependabot's routine updates merge themselves ([ADR 0031](../adr/0031-merge-routine-dependabot-updates-automatically.md)), so `main` can move under the branch. Rebase if it conflicts, and never push to a Dependabot branch.
- First, check that step 31's PR is merged and CI is green. If a check failed, read the failing job's log and fix it before branching.

## Decisions already made

- The milestone 3 plan is in [`decisions/m3-plan-decisions.md`](decisions/m3-plan-decisions.md), with the maintainer's answers of 2026-12-18. The working plan is `plans/m3-web-ui.md`, tracked in the repository.
- [ADR 0046](../adr/0046-sign-in-methods-and-proxy-authentication.md): local accounts, OpenID Connect, SAML, opt-in proxy authentication, and SCIM.
- [ADR 0047](../adr/0047-sessions-and-openid-connect-library.md): our own sessions table, hashed tokens, rotation, expiry, revocation, cookie flags; `go-oidc` plus `golang.org/x/oauth2` with PKCE for step 32 — the library choice is already made, so step 32 needs no library ADR.
- [ADR 0049](../adr/0049-custom-roles-and-permissions.md): roles as store rows with seeded immutable built-ins; the session carries the union of its roles' actions, resolved at session read; groups and `group_role_mappings` exist since step 31 but stay inert until a sign-in method makes users members of a group — step 32's `groups_claim` is the first thing that gives them meaning.
- Step 31's decisions are in [`decisions/step31-roles-admin-decisions.md`](decisions/step31-roles-admin-decisions.md): migration 00013's four tables, `policy.PolicyFromSets` as the pure resolution over store-read action sets, the guard redefined as the last enabled holder of the `admin` action through any role, the admin pages and CLI sharing store methods and audit events, `allowLastAdmin = !LocalEnabled` on both paths.
- Step 31's declined items are in [`state/step31/declined.md`](state/step31/declined.md): group mappings resolve into sessions only once memberships arrive (this step), no action caching, no SCIM placeholder.
- The maintainer settles each step's design before code. Put the decisions below to the maintainer, each with a recommendation, and record the answers in `decisions/step32-oidc-decisions.md`.

## What is done

- Milestones 1 and 2 are complete. Steps 27 (#64), 28 (#65), 29 (#68) and 30 (#69) are merged.
- Step 31 is on `feat/custom-roles-admin`:
  - Migration 00013 on both engines: `roles` (name CHECK, `is_system`), `role_actions` (CHECK on the action names), `groups` (`source` `local` only), `group_role_mappings`; the four built-ins seeded with epoch timestamps, checked against `policy.BuiltinActionSets` by storetest.
  - Store: `ListRoles`/`CreateRole`/`UpdateRole`/`DeleteRole`, `GrantUserRole`/`RevokeUserRole`, `CreateGroup`/`DeleteGroup`/`GrantGroupRole`/`RevokeGroupRole`, sentinels `ErrInvalidRoleName`/`ErrInvalidAction`/`ErrSystemRole`/`ErrRoleInUse`; `Session.Actions` resolved with the session read, so grants reach live sessions; the revoke guard checks the admin action through roles, not names.
  - `internal/policy`: `BuiltinActionSets` and `PolicyFromSets` keep the package I/O-free; `ActionsForRoles` stays the oracle.
  - Web: `/admin/users`, `/admin/roles` and `/admin/groups` (six routes, all `admin`), with create, disable, delete, grant, revoke, role editor, group mappings, refusal banners, sidebar filtered by the `admin` action.
  - CLI: `role list/create/update/delete`, `user grant/revoke`, same store methods and audit events; eight new audit actions.
  - Gates: `make check`, `make lint-repo`, `make generate-check`; 30 mutations in `.cache/step31/mutate.py` — 28 killed, 2 equivalent mutants documented; review checklists applied; declined items recorded.
  - Docs: ADR 0049, ADR index, usage, architecture, `internal/web/README.md`, handoff decisions and state.

## What is next

Step 32 as the roadmap has it ([docs/roadmap.md](../roadmap.md), milestone 3, `plans/m3-web-ui.md` §32):

- Settings: `auth.oidc.enabled`, `auth.oidc.issuer`, `auth.oidc.client_id`, `auth.oidc.client_secret` (a `config.Secret`), `auth.oidc.scopes` (default `openid profile email`), `auth.oidc.groups_claim` (default `groups`), `auth.oidc.redirect_url` (default `web.base_url` plus `/auth/oidc/callback`).
- `internal/auth/oidc.go`: discovery, authorization code flow with PKCE (S256), state and nonce, ID token verification (JWKS signature, issuer, audience, expiry, nonce).
- Store: OIDC identity columns on `users` (migration 00014 on both engines); group membership so `group_role_mappings` finally grants through `Session.Actions`.
- Handlers: `/auth/oidc/start` and `/auth/oidc/callback`; SSO button on the sign-in page when configured; generic errors; audit sign-in and failed sign-in with method `oidc`.
- Tests: fake OIDC provider with signed ID tokens; PKCE, state, nonce, issuer, audience, expiry and signature checks; group mapping; just-in-time provisioning; disabled users; local fallback; no proxy header trust.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `internal/auth/README.md`, roadmap with the PR number after the PR opens.

### Read before proposing anything

- **ADRs:** 0014, 0015, 0016, 0034, 0046, 0047, 0049, and steps 30's and 31's decisions.
- **`docs/architecture.md`:** "Identity, access and audit", "Web UI (M3)", "Trust boundaries".
- **Code:** `internal/auth` (password, token, README), `internal/store` (`auth.go` sign-in/session shape, `roles.go` group tables, both engines' `auth.go`/`roles.go`), `internal/web` (`auth.go` route table and sign-in handlers, `admin.go`'s patterns), `internal/config/schema.go` (the settings table), `internal/audit` (`AuthMethod`).
- **Mockups:** `mockups/style-a/` for the sign-in page's look.

### Questions the design has to answer

- **Discovery and its timing.** Verify the issuer at startup, at first use, or lazily per sign-in? What does `serve` do when the issuer is unreachable — refuse to start or log and retry?
- **OIDC identity on `users`.** Columns for issuer + subject (unique pair), email, name; how local and OIDC identities coexist on one account (local fallback: same username?), and what `user create`/`passwd` mean for OIDC-only accounts.
- **Group mapping.** `groups_claim` lists group names; map them onto the step 31 `groups` table (new `source` `oidc`?) and `group_role_mappings`; are unseen groups created on first sign-in, and what happens when a group vanishes from a claim? Mappings are `scope` `everything`, so no precedence questions; nothing is granted by default.
- **State and PKCE storage.** Server-side state with a short TTL, or a signed stateless state? Which session or cookie carries it, given the strict CSP and the existing rate limiter?
- **JIT provisioning policy.** Everyone who authenticates gets an account, or only issuers' groups that map? What username is derived, and how are collisions with local accounts resolved?
- **Sign-in page.** The SSO button when `auth.oidc.enabled`; what happens to local sign-in when it's on (both? `auth.local.enabled` already independent).
- **Audit.** Sign-in with `AuthMethod` `oidc`, failed sign-ins audited as step 30's (rate-limited ones not), new details for provisioning and group mapping events?
- **Tests.** A fake provider in `internal/auth/oidctest` or inline: signed tokens with a generated key; replayed code, wrong nonce/audience/issuer/expired signature cases; storetests for the new identity columns and group membership on both engines.

### Decisions to put to the maintainer, each with a recommendation

(Draft recommendations; refine with the findings above before asking.)

1. **Discovery at first use.** Verify lazily on the first `/auth/oidc/start` after startup and cache the key set with its expiry; `serve` only checks that the settings parse, so a brief IdP outage doesn't take TrueUp down.
2. **One `users` row per identity source.** Add nullable `oidc_issuer`/`oidc_subject` with a unique pair index; local fallback matches an existing local account by username only when it opts in per account, so a provider can never take over a local admin's account silently.
3. **Groups from the claim, created on sight.** Map `groups_claim` names onto `groups` rows with `source` `oidc`, created at sign-in when unknown; a name's mappings decide actions, an unmapped name grants nothing; removed names simply stop granting.
4. **Stateless signed state.** An HMAC-signed state carrying nonce, PKCE verifier, redirect and expiry, kept in a short-lived `SameSite=Lax` cookie; no new table, nothing reusable across restarts.
5. **Provision on first successful verification** with a username derived from the `email`'s local part, falling back to the subject, suffixed on collision; a disabled account stays refused.
6. **Both sign-ins offered.** The SSO button appears beside the local form when both methods are enabled; with local off the form is replaced by the button (serve's existing sign-in-method check now covers OIDC).
7. **Audit `oidc` method through `web`.** Sign-in and its failures like step 30's local ones; provisioning as a new `user.provisioned` action, group changes only through the admin pages.

## Gates

- `make check`
- `make lint-repo`
- `make generate-check`
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations: break PKCE, state/nonce checks, token verification (signature, issuer, audience, expiry), group mapping, JIT provisioning collisions, the SSO route's access, audit recording — in a copy of the tree under `.cache/mut`; keep every mutation in `.cache/step32/mutate.py` so it can be rerun.
- Declined review items: list each one in the PR with its reason, and keep a running list in `docs/handoff/state/step32/declined.md`.
- Docs to update: as listed, and `docs/roadmap.md` with the real PR number in a commit after the PR opens.

## Gotchas

[`gotchas.md`](gotchas.md) lists traps from earlier steps. The ones most likely to matter here:

- Never `cd` into `.cache/`, fetched trees or the integration copies; use absolute paths, or `make -C`, `go -C`.
- TrueUp reads every `TRUEUP_` environment variable as a setting, so name a profiling or test variable otherwise.
- The GPG cache lasts about 10 minutes, shorter than a review round. Keep each commit message in `.cache/commit-step32*.txt` and stage beforehand. Commit with `timeout 90 git commit ...`. If signing times out, stop and ask the maintainer to unlock it, then retry. Check with `git log --show-signature -1`. Lefthook's lint reads the working tree, so stash unstaged changes that don't build before committing.
- `plans/` is tracked, so plan edits are committed, not ignored.
- `TestWriteTimeoutOverHTTP2` in `internal/netbox` is timing-sensitive (100 ms timeout) and fails occasionally under parallel load; it passes standalone. Re-run `make check` before assuming a step-32 regression.
- Mutation harness traps: replacements must keep every symbol they orphan referenced (an unused import or local breaks the build and the harness reports ERROR, not SURVIVED); `storetest` subtests run as `-run 'TestStore/<name_with_underscores>'`; a generated SQL constant may appear in several queries — anchor on enough of the surrounding SQL to make exactly one match; give slow mutants a per-mutation `timeout`.
- Step 31 traps: `Session.Actions` is resolved at every session read, so tests that grant a role mid-session see it on the next request; the revoke guard deletes the grant before checking and relies on the transaction rolling back; the SQL `CHECK` on descriptions and action names is the last line, the Go checks give the messages — test both; the admin pages answer GET/HEAD/POST only and pre-check duplicate names because the engines report them plainly.
- Step 30 traps: argon2 hashing is slow by design, so cap test logins; the session cookie `Path` is the base path; `UseSession` rejects disabled users as defence in depth; `serve` checks the sign-in method itself, not configuration validation.
- templ treats `for`/`if`/`switch` in text as statements (write `{ "for" }`); `make generate` runs templ and esbuild, and generated files are committed.
- gosec and `contextcheck` need targeted `//nolint` comments only with a reason; never weaken a lint rule. A new secret setting must use `config.Secret` so it can't be printed or logged.

## Open questions

- None yet. Put step 32's design decisions to the maintainer before writing code.
