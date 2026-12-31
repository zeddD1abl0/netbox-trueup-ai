# Handoff: roadmap step 33

**Status:** 2026-12-28. Step 32 is complete on branch `feat/oidc-sign-in` (from `8ada07c`, step 31's merge #70), PR #73 awaiting review and merge; its decisions are recorded and all gates pass, including the mutation pass (45 killed). Steps 27–31 are merged (#64, #65, #68, #69, #70).
**Next step:** roadmap step 33, `feat(auth): sign in with SAML`, the sixth step of milestone 3.

## State

- Repository state: step 32 lives on `feat/oidc-sign-in` in one commit, PR #73. Wait for its PR to merge, then create the step 33 branch from `main`.
- Environment: step 33 doesn't need NetBox, but CI runs the integration tests; a disposable NetBox may still be running from earlier work (`make netbox-down` removes it). Docker is available for PostgreSQL integration tests.
- Dependabot's routine updates merge themselves ([ADR 0031](../adr/0031-merge-routine-dependabot-updates-automatically.md)), so `main` can move under the branch. Rebase if it conflicts, and never push to a Dependabot branch.
- First, check that step 32's PR is merged and CI is green. If a check failed, read the failing job's log and fix it before branching.

## Decisions already made

- The milestone 3 plan is in [`decisions/m3-plan-decisions.md`](decisions/m3-plan-decisions.md), with the maintainer's answers of 2026-12-18. The working plan is `plans/m3-web-ui.md`, tracked in the repository.
- [ADR 0046](../adr/0046-sign-in-methods-and-proxy-authentication.md): local accounts, OpenID Connect, SAML, opt-in proxy authentication, and SCIM. SAML is SP-initiated; assertions must be signed; audience, recipient, validity window and issuer are checked; assertion IDs are remembered against replay; the library is chosen by a spike and its own ADR (0052).
- [ADR 0047](../adr/0047-sessions-and-openid-connect-library.md): our own sessions table, hashed tokens, rotation, expiry, revocation, cookie flags. It covers sessions and the OpenID Connect library; SAML's library is ADR 0052.
- [ADR 0049](../adr/0049-custom-roles-and-permissions.md): roles as store rows with seeded immutable built-ins; the session carries the union of its roles' actions, resolved at session read; groups and `group_role_mappings` exist, and step 32 made OIDC group memberships grant through them.
- Step 32's decisions are in [`decisions/step32-oidc-decisions.md`](decisions/step32-oidc-decisions.md): `auth.oidc.*` settings, lazy discovery, one `users` row per identity source with OIDC columns, OIDC groups created on sight and addressed by source and name, stateless HMAC-signed state cookie with PKCE S256, JIT provisioning with derived usernames, both sign-ins offered, audit with method `oidc` and `user.provisioned`, the last-administrator guard extended through group mappings, migration 00014 rebuilding `users` and `groups` on SQLite, and the OIDC client in `internal/auth` with a fake provider in `internal/auth/oidctest`.
- Step 32's declined items are in [`state/step32/declined.md`](state/step32/declined.md): no username/email linking to local accounts, no userinfo call, no `email_verified`/`azp`/`at_hash` checks, no server-side state table, no group deletion when empty, no widened group names, no separate membership audit events, no rate-limit audit, no startup discovery, one provider, no refresh/revocation/back-channel logout, no settings UI yet.
- The maintainer settles each step's design before code. Put the decisions below to the maintainer, each with a recommendation, and record the answers in `decisions/step33-saml-decisions.md`.

## What is done

- Milestones 1 and 2 are complete. Steps 27 (#64), 28 (#65), 29 (#68), 30 (#69) and 31 (#70) are merged.
- Step 32 is on `feat/oidc-sign-in`, PR #73:
  - `auth.oidc.*` settings with validation, `web.base_url` required when enabled, reserved `trueup_oidc_state` cookie name, `config show` and docs.
  - `internal/auth`: OIDC client (lazy discovery, PKCE S256, state/nonce, ID token verification, claims/groups parsing, username derivation, signed state cookie), fake provider in `internal/auth/oidctest`, unit tests.
  - Migration 00014 on both engines: OIDC identity columns on `users` with a unique `(issuer, subject)` index and CHECKs, `groups.source` widened to `oidc`, `user_groups`; sqlc queries regenerated.
  - Store: `SignInOIDC` (provision, profile update, group sync, session, audit in one transaction), `UserByOIDC`, `User.Groups`, group addressing by source and name, last-administrator guard through group mappings on disable/delete/revoke/group revoke/group delete/role update; storetest on both engines.
  - Web: `/auth/oidc/start` and `/auth/oidc/callback` (public, rate limited), SSO link, generic failures with audit, source-aware admin group URLs, users page kind/email/groups.
  - CLI: `user list` kind, `user passwd` refusal for OIDC accounts, `role update` guard, `serve` OIDC-only sign-in and client wiring.
  - Gates: `make check`, `make lint-repo`, `make generate-check`, `make vuln`; PostgreSQL integration tests for migration 00014; 45 mutations in `.cache/step32/mutate.py`, all killed; review checklists applied; declined items recorded.
  - Docs: configuration, usage, architecture, `internal/auth/README.md`, `internal/web/README.md`, `docs/tooling.md`, handoff decisions and state.

## What is next

Step 33 as the roadmap has it ([docs/roadmap.md](../roadmap.md), milestone 3, `plans/m3-web-ui.md` §33):

- Spike and ADR 0052: compare maintained SAML libraries, check XML signature wrapping defenses, replay protection and test support.
- `auth.saml.*` settings: enabled, IdP metadata (URL or file), entity ID, certificate/key for signing AuthnRequests, attribute names for username/email/name/groups, and the ACS URL (default `web.base_url` plus `/auth/saml/acs`).
- SP-initiated sign-in: `/auth/saml/start` and `/auth/saml/acs`; signed assertions required; audience, recipient, validity window and issuer checked; assertion IDs remembered against replay; metadata endpoint; attribute and group mapping; just-in-time provisioning; audit.
- Store: SAML identity columns on `users` (migration 00015 on both engines), assertion replay table, group memberships with source `saml`; reuse the step 32 provisioning, group sync and last-administrator guard patterns.
- Tests with a fake SAML identity provider: signed and unsigned assertions, wrong audience/recipient/issuer, expired and not-yet-valid assertions, replayed assertion IDs, XML signature wrapping, attribute and group mapping, JIT provisioning, disabled users, local fallback, rate limits, audit.
- Docs: `docs/configuration.md`, `docs/usage.md`, `docs/architecture.md`, `internal/auth/README.md`, `docs/tooling.md` for the chosen library, roadmap with the PR number after the PR opens.

### Read before proposing anything

- **ADRs:** 0014, 0015, 0016, 0034, 0046, 0047, 0049, and steps 30's, 31's and 32's decisions.
- **`docs/architecture.md`:** "Identity, access and audit", "Web UI (M3)", "Trust boundaries".
- **Code:** `internal/auth` (OIDC client, state cookie, username derivation, fake provider), `internal/store` (`auth.go` sign-in/session shape, `roles.go` group tables, both engines' `auth.go`/`roles.go`), `internal/web` (`auth.go` route table and sign-in handlers, `oidc.go` handlers, `admin.go`'s patterns), `internal/config/schema.go` (the settings table), `internal/audit` (`AuthMethod`).
- **Mockups:** `mockups/style-a/` for the sign-in page's look.

### Questions the design has to answer

- **Library and ADR 0052.** Which maintained SAML library (for example `crewjam/saml` or `russellhaering/gosaml2`), how it handles XML signature wrapping, and what test support it has? The spike compares candidates and records the choice in ADR 0052.
- **SAML identity on `users`.** Columns for the IdP entity ID and NameID (unique pair), email, display name; how SAML and OIDC identities coexist on one account; no username/email linking to local accounts, as in step 32.
- **Assertion replay.** A table of seen assertion IDs with expiry, pruned like sessions; migration 00015 on both engines.
- **State and AuthnRequest.** A signed state cookie carrying the AuthnRequest ID, relay state and safe `next`, like step 32's OIDC state; no server-side state table.
- **Metadata and certificates.** IdP metadata from a URL (fetched lazily, cached, bounded) or a file; SP certificate and key for signing AuthnRequests; rotation.
- **Attribute and group mapping.** Configurable attribute names for username, email, name and groups; group names normalized and validated as in step 32; groups with source `saml`, created on sight, addressed by source and name.
- **JIT provisioning.** Same username derivation and collision suffixing as step 32; disabled accounts stay refused; audit `user.provisioned` with method `saml`.
- **Sign-in page.** The SAML link beside the local form and the OIDC link when configured; `serve` accepts any enabled method.
- **Audit.** `AuthMethod` `saml`, `auth.signed_in` with groups, `auth.sign_in_failed` with a generic message and internal reason, `user.provisioned`, `group.added` with `{"source":"saml"}`.
- **Tests.** A fake SAML identity provider in `internal/auth/samltest` or inline: signed assertions with a generated key, wrong audience/recipient/issuer, expired/not-yet-valid, replayed IDs, XML signature wrapping, attribute/group mapping, JIT provisioning, disabled users, local fallback, rate limits, audit.

### Decisions to put to the maintainer, each with a recommendation

(Draft recommendations; refine with the findings above before asking.)

1. **Library chosen by spike and ADR 0052.** Compare maintained libraries for XML signature wrapping defenses, replay protection, metadata handling and test support; recommend the one with the strongest signature verification and active maintenance.
2. **One `users` row per identity source; no automatic username matching.** Add nullable `saml_issuer`/`saml_name_id` with a unique pair index, `kind` widened to `saml`, and CHECKs like step 32's OIDC columns. No username/email linking to local accounts.
3. **Assertion replay table.** A `saml_assertions` table keyed by assertion ID with an expiry, pruned with expired sessions; migration 00015 on both engines.
4. **Stateless signed state.** An HMAC-signed cookie carrying the AuthnRequest ID, relay state and safe `next`, like step 32's OIDC state; no server-side state table.
5. **Metadata from URL or file, fetched lazily.** `auth.saml.metadata_url` or `auth.saml.metadata_file`; a URL is fetched on first use, cached, bounded and retried on failure; `serve` does no network I/O at startup.
6. **Groups from attributes, created on sight, addressed by source and name.** Normalize and validate names as in step 32; groups with source `saml`; nothing granted by default; removed names stop granting on the next sign-in.
7. **Provision on first successful verification.** Same username derivation and collision suffixing as step 32; disabled accounts stay refused; `user.provisioned` with method `saml`.
8. **Both sign-ins offered.** The SAML link appears beside the local form and the OIDC link when configured; `serve` accepts any enabled method.
9. **Audit `saml` method through `web`.** Sign-in and failures like step 32's OIDC ones; `user.provisioned`, `group.added` with `{"source":"saml"}`; rate-limited attempts aren't audited.
10. **Tests and mutations.** A fake SAML identity provider, storetests on both engines, web tests for every verification failure and replay, and mutations for signature, audience, recipient, issuer, validity window, replay, group mapping, JIT provisioning and audit.

## Gates

- `make check`
- `make lint-repo`
- `make generate-check`
- `make vuln`
- The review checklists: [`code-review`](../skills/code-review/SKILL.md), [`security-review`](../skills/security-review/SKILL.md) and [`silent-failure-review`](../skills/silent-failure-review/SKILL.md)
- Mutations: break signature verification, audience/recipient/issuer/validity checks, replay protection, group mapping, JIT provisioning collisions, the SAML route's access, audit recording — in a copy of the tree under `.cache/mut`; keep every mutation in `.cache/step33/mutate.py` so it can be rerun.
- Declined review items: list each one in the PR with its reason, and keep a running list in `docs/handoff/state/step33/declined.md`.
- Docs to update: as listed, and `docs/roadmap.md` with the real PR number in a commit after the PR opens.

## Gotchas

[`gotchas.md`](gotchas.md) lists traps from earlier steps. The ones most likely to matter here:

- Never `cd` into `.cache/`, fetched trees or the integration copies; use absolute paths, or `make -C`, `go -C`.
- TrueUp reads every `TRUEUP_` environment variable as a setting, so name a profiling or test variable otherwise.
- The GPG cache lasts about 10 minutes, shorter than a review round. Keep each commit message in `.cache/commit-step33*.txt` and stage beforehand. Commit with `timeout 90 git commit ...`. If signing times out, stop and ask the maintainer to unlock it, then retry. Check with `git log --show-signature -1`. Lefthook's lint reads the working tree, so stash unstaged changes that don't build before committing.
- `plans/` is tracked, so plan edits are committed, not ignored.
- `TestWriteTimeoutOverHTTP2` in `internal/netbox` is timing-sensitive (100 ms timeout) and fails occasionally under parallel load; the `TestServe*` 5-second listen waits and `TestStore/snapshots_read_while_fetches_are_recorded` can also fail under the full parallel race run. They pass standalone; re-run `make check` before assuming a step-33 regression.
- Mutation harness traps: replacements must keep every symbol they orphan referenced (an unused import or local breaks the build and the harness reports ERROR, not SURVIVED); `storetest` subtests run as `-run 'TestStore/<name_with_underscores>'`; a generated SQL constant may appear in several queries — anchor on enough of the surrounding SQL to make exactly one match; give slow mutants a per-mutation `timeout`.
- Step 32 traps: the OIDC state cookie is HMAC-signed with a per-process key, so a restart invalidates a flow in flight; groups are addressed by `(source, name)` in the store and admin URLs; the last-administrator guard follows group mappings through revokes, group changes and role updates; SQLite migration 00014 rebuilds `users` and `groups` with `*_kept` tables and carries `sqlite_sequence` forward; `auth.NewOIDC` validates its own settings as well as `internal/config`; the fake provider checks PKCE and code replay.
- Step 31 traps: `Session.Actions` is resolved at every session read, so tests that grant a role mid-session see it on the next request; the revoke guard deletes the grant before checking and relies on the transaction rolling back; the SQL `CHECK` on descriptions and action names is the last line, the Go checks give the messages — test both; the admin pages answer GET/HEAD/POST only and pre-check duplicate names because the engines report them plainly.
- Step 30 traps: argon2 hashing is slow by design, so cap test logins; the session cookie `Path` is the base path; `UseSession` rejects disabled users as defence in depth; `serve` checks the sign-in method itself, not configuration validation.
- templ treats `for`/`if`/`switch` in text as statements (write `{ "for" }`); `make generate` runs templ and esbuild, and generated files are committed.
- gosec and `contextcheck` need targeted `//nolint` comments only with a reason; never weaken a lint rule. A new secret setting must use `config.Secret` so it can't be printed or logged.

## Open questions

- None yet. Put step 33's design decisions to the maintainer before writing code.
