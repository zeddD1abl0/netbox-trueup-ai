# Handoff: roadmap step 31

**Status:** 2026-12-22. Step 30 is in PR #69 (`feat/auth-local`); step 30's decisions are recorded and all gates pass, including the mutation pass (52 killed, 2 documented equivalent mutants). Milestone 2 closed with step 26 in #59; steps 27–29 are merged (#64, #65, #68).
**Next step:** roadmap step 31, `feat(auth): add custom roles and user and role management`, the fourth step of milestone 3.

## State

- Repository state: `main` is at the step 29 merge (`454caa7`). Step 30 is in PR #69 on branch `feat/auth-local`; wait for #69 to merge, then create the step 31 branch from `main`.
- Environment: step 31 doesn't need NetBox, but CI runs the integration tests; a disposable NetBox may still be running from earlier work (`make netbox-down` removes it).
- Dependabot's routine updates merge themselves ([ADR 0031](../adr/0031-merge-routine-dependabot-updates-automatically.md)), so `main` can move under the branch. Rebase if it conflicts, and never push to a Dependabot branch.
- First, check that #69 is merged and CI is green. If a check failed, read the failing job's log and fix it before branching.

## Decisions already made

- The milestone 3 plan is in [`decisions/m3-plan-decisions.md`](decisions/m3-plan-decisions.md), with the maintainer's answers of 2026-12-18. The working plan is `plans/m3-web-ui.md`, now tracked in the repository.
- [ADR 0045](../adr/0045-web-ui-side-navigation-and-themes.md): Style A with a dark left side navigation, built-in themes, templ + htmx, embedded assets, strict CSP.
- [ADR 0046](../adr/0046-sign-in-methods-and-proxy-authentication.md): local accounts, OpenID Connect, SAML, opt-in proxy authentication, and SCIM.
- [ADR 0047](../adr/0047-sessions-and-openid-connect-library.md): our own sessions table (scs evaluated and rejected), hashed tokens, rotation, expiry, revocation, cookie flags; `go-oidc` plus `golang.org/x/oauth2` for step 32.
- [ADR 0050](../adr/0050-https-mtls-and-trusted-proxies.md): HTTPS, mTLS and trusted proxies.
- Step 30's decisions are in [`decisions/step30-auth-decisions.md`](decisions/step30-auth-decisions.md): the five `auth.*` settings, argon2id passwords with strict PHC parsing, the `users`/`sessions`/`role_grants` tables, the eight actions and four built-in roles in `internal/policy`, deny-by-default authorization, the `user` CLI commands with the last-administrator guard, audit actor `web_user` through `web` with the `auth_method` column.
- `internal/policy` was deliberately shaped for step 31: `ActionsForRoles` resolves built-in names from a map today, and step 31 replaces the map lookup with a store lookup for custom roles while keeping the same interface; `role_grants.role` stores the role name, so custom roles need no change to that table.
- Step 30's declined items are in [`state/step30/declined.md`](state/step30/declined.md): rate-limited sign-ins and 403s aren't audited (ADR 0034); sidebar action-filtering of real pages is step 31's; Approver equals Operator plus `approve` until milestone 4 gives approval policies meaning.
- The maintainer settles each step's design before code. Put the decisions below to the maintainer, each with a recommendation, and record the answers in `decisions/step31-roles-admin-decisions.md`.

## What is done

- Milestones 1 and 2 are complete. Steps 27 (#64), 28 (#65) and 29 (#68) are merged.
- Step 30 is in PR #69 (`feat/auth-local`):
  - `internal/auth`: argon2id hashing (t=1, m=64 MiB, p=4, key 32, salt 16) as PHC strings with strict bounded parsing, constant-time verify with rehash detection, a dummy hash to equalize timing, the password policy, and 32-byte session tokens with SHA-256 hashes.
  - `internal/policy`: eight actions and the built-in roles Viewer, Operator, Approver, Administrator; scope `everything`; union of grants; nothing granted by default.
  - `internal/config`: `auth.local.enabled`, `auth.session.idle_timeout`, `auth.session.absolute_timeout`, `auth.session.cookie_name`, `auth.password.min_length`, with the idle-over-absolute check and the shared `CookieNameProblem` helper.
  - Store on both engines (migration 00012): `users`, `sessions`, `role_grants`, the nullable `auth_method` column on `audit_events`; sign-in/out, session use with idle and absolute expiry, revocation, `DeleteExpiredSessions`, the last-administrator guard checked under a lock, all with audit events in the same transaction.
  - `internal/web`: sign-in and sign-out pages in the shell, deny-by-default route table with a per-route action and a completeness test, session middleware, 403 page, navigation filtered by action, cookie flags, CSRF, safe local `next`, sign-in rate limits, per-user theme preference.
  - `cmd`: `user create [--admin]`, `user passwd`, `user list`, `user disable`, `user delete`, each audited as a CLI actor; `serve` refuses to start (exit 3) when no sign-in method is enabled.
  - Gates: `make check`, `make lint-repo`, `make generate-check`; 54 mutations in `.cache/step30/mutate.py` — 52 killed, 2 equivalent mutants documented; review checklists applied; declined items recorded.
  - Docs: configuration, usage, architecture, `internal/auth/README.md`, `internal/policy/README.md`, `internal/web/README.md`, ADR 0047, `docs/tooling.md`, roadmap.

## What is next

Step 31 as the roadmap has it ([docs/roadmap.md](../roadmap.md), milestone 3):

- `roles`, `role_grants` extension and `group_role_mappings` tables on both engines; built-in roles seeded; custom roles with any subset of actions; role grants to users and groups; group mappings to any role.
- Users and Roles page: users (local and external), status, roles and last sign-in; create a local user when local sign-in is enabled; disable and delete users; roles list and editor; group mappings; SCIM providers and tokens (placeholders until step 35).
- `internal/policy` switches from the built-in map to store-backed custom roles, keeping its interface.
- The web UI must use the policy engine for everything: real pages appear in the sidebar, filtered by the signed-in user's actions, replacing step 30's placeholders as data pages arrive from step 38 on.
- ADR 0049 (to be written): custom roles and permissions.
- Tests: role CRUD, grants to users and groups, mapping precedence, policy resolution through the store, the pages and their authorization; mutations in `.cache/step31/mutate.py`.
- Docs: `docs/configuration.md` (if any settings), `docs/usage.md`, `docs/architecture.md`, `internal/policy/README.md`, `internal/web/README.md`, `docs/adr/0049-*.md`, roadmap with the PR number after the PR opens.

### Read before proposing anything

- **ADRs:** 0014 (audit every action), 0016 (permissions and approval policies), 0018 (CLI conventions), 0034 (audit what changes what TrueUp manages), 0045, 0046, 0047, and step 30's decisions.
- **`docs/architecture.md`:** "Identity, access and audit", "Web UI (M3)", "Trust boundaries" (B4), "Package layout".
- **Code:** `internal/policy` (the interface step 31 must keep), `internal/store` (`auth.go`, `sqlite/auth.go`, `postgres/auth.go`, `storetest/auth.go` — `role_grants` lives there), `internal/web` (`web.go` route table, `auth.go`, `handlers*.templ`), `cmd/netbox-trueup-ai/user.go`, `internal/audit`.
- **Mockups:** `mockups/shared-a.css` and `mockups/style-a/` for the Style A look; the admin pages should match the shell.

### Questions the design has to answer

- **`roles` table.** Columns (name, description, built-in flag or `is_system`, timestamps), name rules, and how built-in roles are seeded (migration or code) and protected from editing or deletion. Can a built-in role's action set be changed, or only custom roles' action sets?
- **Custom role actions.** Store the action subset as rows (`role_actions`) or a JSON/text column? How is an unknown or removed action handled? M3 actions come from `policy.AllActions()`.
- **Groups.** TrueUp has no groups table today. Where do groups come from before OIDC/SAML/SCIM (steps 32–35) — a minimal `groups` table managed here, or does `group_role_mappings` only gain meaning in step 32? What does the UI do about group mappings in the meantime?
- **Grants to groups.** A user's effective actions become the union of their direct grants and the grants of their groups; how is that resolved per request (join, cached on the session)? Does a role grant to a group revoke anything when changed (step 30 decided grants need no revocation because authorization reads grants each request)?
- **`policy` interface change.** How `ActionsForRoles` gains a store-backed variant without giving `policy` I/O (keep it pure; the store resolves custom roles and hands `policy` action sets?).
- **Users and Roles page.** Routes and their required actions (`admin`?), pagination, the user detail and edit flow, the role editor (checkbox matrix of actions), safety rails (last-administrator guard applies to the web UI too), and whether the CLI gains `role` commands (`role list/create/edit/delete`, `user grant/revoke`).
- **Audit.** New actions for role changes (`role.created`, `role.updated`, `role.deleted`, `role.granted` exists, `role.revoked`, `user.role_granted`, `user.role_revoked`?) and what details they carry; the same-transaction rule holds.
- **SCIM placeholders.** The roadmap lists "SCIM providers and tokens" on the page; show nothing until step 35, or a disabled section?
- **Tests and mutations.** Policy resolution through the store on both engines; the pages' authorization per role; mutations for role resolution, grant union, built-in protection, the last-administrator guard from the web, route actions.
- **ADR 0049.** What it records: custom roles as named action subsets, grants to users and groups, group mappings from external providers, built-in roles seeded and immutable (or what is mutable), and the interface between store-backed roles and `internal/policy`.

### Decisions to put to the maintainer, each with a recommendation

Recommendations are drafts for the maintainer; refine them with the findings above before asking.

1. **`roles` table.** `roles(id, name unique, description, is_system bool, created_at, updated_at)`; action subsets as `role_actions(role_id, action)` rows so grants and checks are joins; built-in roles seeded by migration and protected: `is_system` roles can't be deleted and their names are fixed, but their action sets may be edited except for Administrator (keep Administrator every action, checked in code).
2. **`group_role_mappings` and groups.** Add a minimal `groups(id, name unique, source, created_at)` table with `source` `local` for now, and `group_role_mappings(group_id, role, scope)` mirroring `role_grants`; steps 32–35 populate groups from OIDC/SAML/SCIM with their own `source`. Group membership lives with the providers' users (`user_groups` join added in step 32); in step 31 mappings can only reference local groups, so the UI shows the section with an explanation and no providers yet — or defer the section to step 32 if the maintainer prefers.
3. **Policy resolution.** Keep `internal/policy` I/O-free; add a store method that returns a user's effective role names (direct grants plus group grants), and resolve custom roles' action sets through the store into the existing `policy.ActionsForRoles`-shaped API. Recompute per request; no caching in M3.
4. **Web admin pages.** `/admin/users` and `/admin/roles` requiring the `admin` action: user list with status, roles and last sign-in; create local user (when `auth.local.enabled`), disable, delete, grant and revoke roles; role list and editor with the action matrix, custom roles creatable, built-in roles read-only or action-editable per decision 1. Reuse the last-administrator guard, exposed in the UI as a refusal message.
5. **CLI role commands.** Add `role list/create/update/delete` and `user grant`/`user revoke` so everything the web page does is reachable headless; same store methods and audit events. Alternatively defer to step 36's settings story if the maintainer wants the PR smaller.
6. **Audit actions.** `role.created`, `role.updated`, `role.deleted`, `role.revoked`, and `user.role_granted`/`user.role_revoked` for grants (keeping step 30's `role.granted` semantics or renaming it consistently); details carry the role name and changed actions; events in the same transaction as the change.
7. **ADR 0049.** Write `docs/adr/0049-custom-roles-and-permissions.md` with the chosen shape above, and a row in `docs/adr/README.md`.
8. **Tests and mutations.** Store tests on both engines for roles, grants and the effective-actions query; `internal/policy` tests unchanged plus new store-backed resolution tests; web tests per role per admin route; mutations in `.cache/step31/mutate.py` for grant union, built-in protections, the guard from the web, route actions, audit skips.
9. **Docs.** `docs/usage.md` (new commands), `docs/architecture.md`, `internal/policy/README.md`, `internal/web/README.md`, ADR 0049, roadmap with the PR number after the PR opens.

## Gates

- `make check`
- `make lint-repo`
- `make generate-check`
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations: break role resolution, the grant union, built-in role protection, the last-administrator guard from the web, route actions and audit recording in a copy of the tree under `.cache/mut`, and see the tests fail. Keep every mutation in `.cache/step31/mutate.py` so it can be rerun.
- Declined review items: list each one in the PR with its reason, and keep a running list in `docs/handoff/state/step31/declined.md`.
- Docs to update: as listed, and `docs/roadmap.md` with the real PR number in a commit after the PR opens.

## Gotchas

[`gotchas.md`](gotchas.md) lists traps from earlier steps. The ones most likely to matter here:

- Never `cd` into `.cache/`, fetched trees or the integration copies; use absolute paths, or `make -C`, `go -C`.
- TrueUp reads every `TRUEUP_` environment variable as a setting, so name a profiling or test variable otherwise.
- The GPG cache lasts about 10 minutes, shorter than a review round. Keep each commit message in `.cache/commit-step31*.txt` and stage beforehand. Commit with `timeout 90 git commit ...`. If signing times out, stop and ask the maintainer to unlock it, then retry. Check with `git log --show-signature -1`. Lefthook's lint reads the working tree, so stash unstaged changes that don't build before committing.
- `plans/` is now tracked (step 30's `docs: track the milestone 3 plan`), so plan edits are committed, not ignored.
- `TestWriteTimeoutOverHTTP2` in `internal/netbox` is timing-sensitive (100 ms timeout) and fails occasionally under parallel load; it passes standalone. Re-run `make check` before assuming a step-31 regression.
- Mutation harness traps from step 30: replacements must keep every symbol they orphan referenced (an unused import or local breaks the build and the harness reports ERROR, not SURVIVED); `storetest` subtests run as `-run 'TestStore/<name_with_underscores>'`; give slow mutants (serve, argon2-heavy) a per-mutation `timeout`.
- Step 30 traps: argon2 hashing is slow by design, so cap test logins; the session cookie `Path` is the base path, so cookie assertions in tests must match it; `UseSession` rejects disabled users as defence in depth even though disabling revokes sessions in the same transaction; the last-administrator guard counts only enabled administrators (the SQL excludes `disabled_at IS NOT NULL`); the store refuses `user create`/`passwd` CLI paths when `auth.local.enabled` is false, but `user list`/`disable`/`delete` still work; `serve` checks the sign-in method itself, not configuration validation.
- templ treats `for`/`if`/`switch` in text as statements (write `{ "for" }`); templ auto-imports `github.com/a-h/templ`; `make generate` runs templ and esbuild, and generated files are committed.
- gosec and `contextcheck` need targeted `//nolint` comments only with a reason; never weaken a lint rule.

## Open questions

- None yet. Put step 31's design decisions to the maintainer before writing code.
