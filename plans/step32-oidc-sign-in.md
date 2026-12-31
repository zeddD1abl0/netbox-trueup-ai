# Step 32 plan: sign in with OpenID Connect

**Status:** design accepted by the maintainer, 2026-12-28. Decisions: [`docs/handoff/decisions/step32-oidc-decisions.md`](../docs/handoff/decisions/step32-oidc-decisions.md).
**Branch:** `feat/oidc-sign-in` from `main`, after step 31's PR merges and CI is green.

## Goal

People sign in to the web UI with an OpenID Connect provider: authorization code flow with PKCE (S256), state and nonce, ID token verification (signature via JWKS, issuer, audience, expiry, nonce), just-in-time provisioning, group claims mapped to roles, local fallback, and audit with method `oidc`.

## Scope

**In:**

- `auth.oidc.*` settings and validation.
- `internal/auth` OIDC client, state cookie, username derivation, and `internal/auth/oidctest` fake provider.
- Migration 00014 on both engines: OIDC identity columns on `users`, `source = 'oidc'` on `groups`, `user_groups` memberships.
- Store: `SignInOIDC`, `UserByOIDC`, OIDC fields and groups on `User`, group addressing by `(source, name)`, effective actions through group mappings, and the last-administrator guard through group mappings.
- Web: `/auth/oidc/start` and `/auth/oidc/callback`, SSO button on the sign-in page, generic errors, failed sign-in audit, source-aware admin group URLs, users page kind and groups.
- CLI: `user list` kind, `role update` guard, `serve` sign-in-method check.
- Tests, docs, gates, mutations.

**Out:** SAML (step 33), proxy authentication (step 34), SCIM (step 35), runtime settings and the settings page (step 36), Playwright (step 45), userinfo endpoint calls, explicit linking of an OIDC identity to an existing local account, and widening the group name rules.

## Settings

Add to [`internal/config/schema.go`](../internal/config/schema.go) and [`docs/configuration.md`](../docs/configuration.md):

| Key | Kind | Default | Validation |
| --- | --- | --- | --- |
| `auth.oidc.enabled` | bool | `false` | flag `--auth-oidc-enabled` |
| `auth.oidc.issuer` | string | not set | absolute `https` URL (or `http` on loopback, with a warning), no user name, query or fragment; required when enabled |
| `auth.oidc.client_id` | string | not set | non-empty, no control characters; required when enabled |
| `auth.oidc.client_secret` | secret | not set | `config.Secret`, `_file` companion, flag sets `_file`; required when enabled |
| `auth.oidc.scopes` | list | `openid profile email` | comma-separated in env and flag, YAML list in file; must include `openid`; each non-empty, no spaces or control characters |
| `auth.oidc.groups_claim` | string | `groups` | non-empty, no control characters, at most 128 characters |
| `auth.oidc.redirect_url` | string | empty, meaning `web.base_url` plus `/auth/oidc/callback` | absolute `http` or `https` URL, no user name, query or fragment; same origin as `web.base_url`; path exactly `<basePath>/auth/oidc/callback` |

Cross-setting validation in `validateAuth`:

- When `auth.oidc.enabled` is true: `issuer`, `client_id`, `client_secret` and `web.base_url` are required; `scopes` includes `openid`; `redirect_url`, if set, is valid.
- When disabled: validate the shape of any setting that is set, but require none.
- `CookieNameProblem` reserves `trueup_oidc_state` as well as `trueup_theme`.
- `config.Auth` gains `OIDC AuthOIDC` with `Enabled`, `Issuer`, `ClientID`, `ClientSecret Secret`, `Scopes []string`, `GroupsClaim`, `RedirectURL`.
- `config show` prints the new settings, with `client_secret` redacted; update `cmd/netbox-trueup-ai/main_test.go` expectations.

## `internal/auth`

- `oidc.go`: `OIDCConfig` (issuer, client ID, client secret, scopes, groups claim, redirect URL, optional HTTP client and clock for tests), `OIDC`, `NewOIDC` (validates and generates the state key; no network I/O), `Provider(ctx)` (lazy discovery, cached; 10-second timeout; 1 MiB response limit; `https` endpoints except loopback), `AuthCodeURL(state, nonce, verifier)` (PKCE S256), `Exchange(ctx, code, verifier, nonce)` (token exchange, ID token verification with go-oidc, constant-time nonce check), `Claims(token)` (subject, email, email verified, name, preferred username, groups claim), `ParseGroups(raw)` (array of strings or a single string; trim and lowercase; accept only `ValidRoleName` names; ignore others; cap at 1000; return valid and ignored names), `DeriveUsername(claims)` (preferred username, email local part, subject; normalize; fallback `oidc-` plus 12 hex of SHA-256 of the subject).
- `oidc_state.go`: `StateCookieName = "trueup_oidc_state"`, `NewState(next, now)` returning state, nonce, verifier and the signed cookie value, `ParseState(cookieValue, now)` verifying the HMAC-SHA256 signature and expiry (10 minutes) and returning the fields; payload is base64url JSON plus `.` plus base64url MAC; constant-time comparisons; 32-byte random key per process.
- `oidc_username.go`: normalization and truncation helpers; the store suffixes on collision.
- `README.md`: describe the OIDC client and say it is the one part of the package that does I/O; the state, username and claim helpers stay pure.

## `internal/auth/oidctest`

A fake provider for `internal/auth` and `internal/web` tests:

- `httptest.Server` with a generated signing key and `kid`; discovery document, JWKS, `/authorize` and `/token`.
- `/authorize` validates `client_id`, `redirect_uri`, `response_type=code`, `scope`, `state`, `nonce`, `code_challenge` and `code_challenge_method=S256`, issues a one-time code and redirects to `redirect_uri` with `code` and `state`.
- `/token` validates the code (one-time, replay refused), `redirect_uri`, `client_id`, `client_secret` and the PKCE `code_verifier` against the challenge, then returns an access token and a signed ID token.
- Configurable claims (issuer, audience, nonce, expiry, signature key, groups claim, email, name, preferred username) and error injection (wrong nonce, audience, issuer, expiry or signature; token endpoint error; discovery failure).
- `URL()`, `SetClaims`, `Close`.

## Migration 00014 and store

### Schema

- `users`: `kind` widened to `('local', 'oidc')`; nullable `oidc_issuer`, `oidc_subject`, `email`, `display_name`; CHECKs that the OIDC columns are both set or both null, `kind = 'oidc'` requires both and no password, `kind = 'local'` requires a password; unique partial index `users_by_oidc` on `(oidc_issuer, oidc_subject)` where both are not null.
- `groups`: `source` widened to `('local', 'oidc')`; `UNIQUE (name, source)` stays.
- `user_groups`: `id`, `user_id` references `users` on delete cascade, `group_id` references `groups` on delete cascade, `UNIQUE (user_id, group_id)`, index on `group_id`.
- SQLite rebuilds `users` and `groups` with the 00010 pattern: set aside `sessions`, `role_grants` and `group_role_mappings` in `*_kept` tables, delete them, drop the old table, rename the new one, re-insert, drop the kept tables, and carry `sqlite_sequence` forward.
- PostgreSQL drops and re-adds `users_kind_check` and `groups_source_check`, adds the columns, checks and partial unique index, and creates `user_groups`.
- Update the expected table lists in `internal/store/sqlite/sqlite_test.go` and `internal/store/postgres/postgres_integration_test.go`; regenerate sqlc and `schema.sql` with `make generate`.

### Queries

- `GetUserByOIDC`, `InsertOIDCUser`, `UpdateOIDCUserProfile`, `ListUserGroups`, `DeleteUserGroupsBySource`, `InsertUserGroup`.
- `GetGroupByNameAndSource` replaces `GetGroupByName`; `CreateGroup` inserts `source = 'local'`; `ListGroups` returns source.
- `ListUserActions` unions direct grants and group mappings.
- `UserHoldsAdminAction`, `CountEnabledAdminsExcept` and `CountUserAdminGrantsExceptRole` union direct grants and group mappings.
- `CountEnabledAdmins` for the global guard after `RevokeGroupRole`, `DeleteGroup` and `UpdateRole`.

### Store interface

- `User` gains `OIDCIssuer`, `OIDCSubject`, `Email`, `DisplayName`, `Groups []string`.
- `OIDCSignIn` carries issuer, subject, email, display name, username base, normalized groups, token hash, auth method `oidc`, timeouts, client address, user agent, rotate token hash and time.
- `SignInOIDC(ctx, in OIDCSignIn) (Session, error)`: in one transaction, look up by `(issuer, subject)`; if absent, provision a new `kind = 'oidc'` row with a suffixed username and record `user.provisioned`; update email and display name; create unknown OIDC groups with `group.added` `{"source":"oidc"}`; replace the user's OIDC memberships; rotate the old session; insert the session with `auth_method = 'oidc'`; set `last_sign_in_at`; record `auth.signed_in` with details `{"groups":[...]}`; return the session with effective actions. Retry on a unique conflict for the same identity or username.
- `UserByOIDC(ctx, issuer, subject) (User, error)`.
- Group methods take `(source, name)`: `DeleteGroup(ctx, by, source, name, allowLastAdmin)`, `GrantGroupRole(ctx, by, source, name, role)`, `RevokeGroupRole(ctx, by, source, name, role, allowLastAdmin)`.
- `UpdateRole(ctx, by, name, description, actions, allowLastAdmin)`.
- Guard: `DisableUser`, `DeleteUser` and `RevokeUserRole` count group-derived admin; `RevokeGroupRole`, `DeleteGroup` and `UpdateRole` check after the change that an enabled administrator remains, rolling back otherwise, unless `allowLastAdmin`.
- `storetest`: OIDC provisioning and identity lookup, profile update, group creation and membership replacement, effective actions through groups, the guard through groups on every path, same-transaction audit, on both engines.

## Web

- `web.Config` gains `OIDC *auth.OIDC` (nil when disabled); `Auth` interface gains `SignInOIDC` and the changed group and role signatures.
- Routes, registered only when `OIDC != nil`: `GET /auth/oidc/start` and `GET /auth/oidc/callback`, both `publicRoute`, rate limited per address (`oidc_start` and `oidc_callback`, 10 a minute each).
- Start: a signed-in person goes to the safe `next`; validate `next`; `NewState`; set the state cookie; redirect 303 to the provider. On discovery failure, log, audit a failed sign-in and redirect to `/signin?error=oidc`.
- Callback: read and clear the state cookie; parse and verify it; check the provider's `error` parameter; compare `state` in constant time; exchange the code with the verifier; verify the ID token and nonce; parse claims and groups; derive the username base; call `SignInOIDC`; set the session cookie; redirect 303 to the safe `next`. On any failure, log, audit a failed sign-in (unless rate limited) and redirect to `/signin?error=oidc`.
- Sign-in page: local form when `LocalEnabled`, SSO link when OIDC is enabled, generic message for `?error=oidc`; the SSO link carries the validated `next`.
- `serve`: build `auth.NewOIDC` from the settings, pass it to `web.New`, refuse to start when neither local nor OIDC is enabled, and log the issuer and client ID (never the secret).
- Admin pages: groups addressed by source and name (`/admin/groups/<source>/<name>/...`), source shown; users page shows kind, email or display name, and groups; `allowLastAdmin` passed to the new guard methods.
- `internal/web/README.md`: routes, sign-in page, security, tests.

## CLI

- `user list`: KIND column in text and `kind` in JSON (additive).
- `user passwd`: already refuses non-local accounts; make the message name OIDC.
- `role update`: pass `allowLastAdmin`.
- `serve` and `config show` tests updated.

## Audit

- New action `user.provisioned` in `internal/audit/audit.go` and `audit.Actions()`.
- `auth.signed_in` details `{"groups":[...]}` for OIDC; `{}` for local.
- `auth.sign_in_failed` with method `oidc` and an internal error detail.
- `group.added` with details `{"source":"oidc"}` for groups created on sight.
- `user.provisioned` with details `{"auth_method":"oidc"}`.

## Tests

- `internal/auth`: state signing, tamper, expiry, PKCE and nonce generation, username derivation and normalization, groups claim parsing, OIDC client against `oidctest` (valid flow, wrong nonce, audience, issuer, expiry, signature, replayed code, wrong verifier, discovery failure).
- `internal/web`: sign-in page with both methods and with local off; full start-to-callback flow with the fake provider; state mismatch, missing, expired and tampered state cookie; nonce, audience, issuer, expiry and signature failures; replayed code; disabled user; JIT provisioning and username collisions; group mapping granting actions; local fallback; no proxy header trust; rate limits; audit events; `serve` refusal and acceptance.
- `internal/store/storetest`: the new store contract on both engines.
- `internal/config`: settings, defaults, validation, warnings, `config show`.
- `cmd`: `user list` kind, `user passwd` refusal, `role update` guard, `serve`, `config show`.

## Docs

- `docs/configuration.md`: settings table and Authentication section.
- `docs/usage.md`: signing in with OpenID Connect, group mapping, provisioning, bootstrap order.
- `docs/architecture.md`: identity, web UI, trust boundary B8, storage, package layout.
- `internal/auth/README.md`, `internal/web/README.md`.
- `docs/tooling.md` if the dependency versions need recording.
- `docs/handoff/decisions/step32-oidc-decisions.md`, `docs/handoff/state/step32/declined.md`, `docs/handoff/next-step.md`.
- `docs/roadmap.md` with the PR number after the PR opens.

## Gates

- `make check`
- `make lint-repo`
- `make generate-check`
- Review checklists: `code-review`, `security-review`, `silent-failure-review`.
- Mutations in `.cache/step32/mutate.py`: break PKCE, state and nonce checks, token verification (signature, issuer, audience, expiry), group mapping, JIT provisioning collisions, the SSO route's access, audit recording, the disabled-user check, and the guard through group mappings.
- Declined review items in `docs/handoff/state/step32/declined.md` and the PR.
