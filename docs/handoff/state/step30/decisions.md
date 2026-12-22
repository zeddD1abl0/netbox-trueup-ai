# Step 30 decisions: `feat(auth): local accounts, sessions and built-in roles`

Draft for the maintainer, 2026-12-21. No code written yet.

## State

- PR #68 (step 29, `feat/web-tls`) is merged as `454caa7`; PR #67 (netbox-branching 1.2.5) is merged as `1c40ef3`; `main` is at `454caa7` and CI on both is green.
- Branch `feat/auth-local` created from `origin/main` (`454caa7`).
- Step 30 is the third step of milestone 3. It adds local accounts, sessions, built-in roles, authorization middleware, sign-in and sign-out, CLI user commands, the audit vocabulary for web users, ADR 0047, tests and docs. No data pages yet.

## Findings from the code and docs

- `internal/config/schema.go` has the declarative `settings` table; each setting has a key, kind, flag, default, usage and `apply` function. Kinds are `kindString`, `kindPath`, `kindFile`, `kindScalar`, `kindBool`, `kindSources` and `kindList`. `validate.go` has `duration`, `integer`, `size`, `webListen`, `webBaseURL`, `webTheme`, `tlsMinVersion`, `trustedProxies` and cross-setting checks. `config.go` has `Settings` with `Log`, `DataDir`, `Database`, `NetBox`, `Web` and `Sources`. `config show` and flags come for free from the table.
- `internal/web/web.go`: `Config` already has `UserTheme`, `SetUserTheme` and `CurrentUser` hooks for step 30, and `User{Name, AuthMethod}`. `layoutData` has `SignedIn`, `User`, `Sections`, `Themes`, `Next`, `RequestID`; `navSections()` returns disabled placeholders; `layout.templ` shows the user block and theme form. `theme.go` has `safeLocalPath`, `cookiePath`, `secureCookies` and `isHTTPS`. `middleware.go` has `clientIP(r)`, `scheme(r)`, `rateLimit`, `crossOrigin`, `renderError`, `allowMethods` and the context keys. `ratelimit.go` has `defaultLimits` and `Limiter.Allow(route, subject)`. `web_test.go` uses `testServer`, `do` and `Config.testHandler` at `/__test`; `Config.Now` and `Config.Limits` are test hooks.
- `cmd/netbox-trueup-ai/serve.go` loads configuration, opens the store, builds `web.New`, listens through `a.listenFn`, serves and shuts down. `root.go` has `a.by(ctx)` for the CLI audit actor, `a.whoami` for tests, `a.openStore` in `migrate.go`, and `addOutputFlag`/`writeJSON` for `--output`.
- `internal/audit/audit.go`: `ActorKind` has only `OSUser`; `Through` has only `CommandLine`; `By` has `Actor`, `Through` and `ClientAddress`; `Actions()` lists the actions; `Known()` checks kinds and channels. `PrepareBy` requires a known kind, a name or ID, and a known channel. `cmd/netbox-trueup-ai/audit.go` validates `--action` against `audit.Actions()` and prints `eventJSON`; adding `auth_method` changes the JSON output (additive) and the text output.
- `internal/store`: `Store` interface in `store.go`; SQLite and PostgreSQL migrations are at `00011_branches.sql`; sqlc queries in `queries/`; shared tests in `storetest/`. SQLite enforces foreign keys (`checkForeignKeys` in `sqlite.go`). `PrepareBy`/`PrepareEvent` in `store/audit.go`; `RecordEvents` records events with no other change. Audit events are append-only with triggers on both engines.
- `go.mod`: `golang.org/x/crypto v0.60.0` is already an indirect dependency, so `golang.org/x/crypto/argon2` makes it direct. `golang.org/x/term` is not present; it is needed for a no-echo password prompt. `go-oidc` and `golang.org/x/oauth2` are not added in step 30; step 32 adds them.
- `docs/architecture.md` already describes local accounts, sessions, roles, actions, audit actor kind `web_user`, through `web`, the authentication method and the client address; `docs/configuration.md` has the settings table and "Web UI" section; `docs/usage.md` has the `serve` section; `docs/tooling.md` §3.5 lists `golang.org/x/crypto/argon2`, `scs` (spike) and `go-oidc` + `golang.org/x/oauth2`; `docs/roadmap.md` has step 30; `internal/web/README.md` has routes, middleware, security and tests.
- `mockups/shared-a.css` and `mockups/style-a/` show the Style A look: panels, `.search-form .field` labels and inputs, `.btn.primary`, `.muted`. The sign-in page should use the shell layout and these classes; no inline styles (strict CSP).
- `internal/web` tests use `httptest` and `Config.testHandler`; `cmd` tests use `app` hooks (`whoami`, `listenFn`, `wrapStore`); `storetest` runs every engine's tests on SQLite and PostgreSQL.

## Decisions to put to the maintainer

### 1. Settings names and defaults

**Recommendation:** add these settings to `internal/config/schema.go` and `docs/configuration.md`:

| Key | Env | Flag | Default | Bounds / values | Kind |
| --- | --- | --- | --- | --- | --- |
| `auth.local.enabled` | `TRUEUP_AUTH_LOCAL_ENABLED` | `--auth-local-enabled` | `true` | `true` or `false` | runtime (step 36); declared only in step 30 |
| `auth.session.idle_timeout` | `TRUEUP_AUTH_SESSION_IDLE_TIMEOUT` | `--auth-session-idle-timeout` | `12h` | `5m`–`7d` | runtime (step 36); declared only in step 30 |
| `auth.session.absolute_timeout` | `TRUEUP_AUTH_SESSION_ABSOLUTE_TIMEOUT` | `--auth-session-absolute-timeout` | `7d` | `1h`–`30d` | runtime (step 36); declared only in step 30 |
| `auth.session.cookie_name` | `TRUEUP_AUTH_SESSION_COOKIE_NAME` | `--auth-session-cookie-name` | `trueup_session` | RFC 6265 cookie name, 1–64 characters, not `trueup_theme` | process (declared only) |
| `auth.password.min_length` | `TRUEUP_AUTH_PASSWORD_MIN_LENGTH` | `--auth-password-min-length` | `12` | `8`–`128` | process (declared only) |

- **Process vs runtime.** `auth.local.enabled` and the two session timeouts are runtime settings in step 36 (the settings page edits authentication settings, and the session manager can read the timeouts per request); in step 30 they are declared only. `auth.session.cookie_name` and `auth.password.min_length` are process settings: the cookie name is fixed for the server's lifetime, and the password policy is read by the CLI and the server at startup.
- **Validation.**
  - `auth.local.enabled` is a boolean, as other booleans are.
  - `auth.session.idle_timeout` and `auth.session.absolute_timeout` use `ld.duration` with the bounds above. An idle timeout greater than the absolute timeout is a configuration error: the idle timeout could never apply.
  - `auth.session.cookie_name` must be a valid cookie name: non-empty, at most 64 characters, ASCII letters, digits and `!#$%&'*+-.^_`|~` only (RFC 6265's token), and not `trueup_theme` (reserved for the theme cookie). A helper `CookieNameProblem` in `internal/config` is used by the loader and the web server, as `WebBaseURLProblem` is.
  - `auth.password.min_length` is an integer from 8 to 128.
- **`auth.local.enabled` false.** Local sign-in is disabled and local users can be deleted (ADR 0046). `serve` refuses to start when no authentication method is enabled: in step 30 local accounts are the only method, so `serve` exits 3 with a configuration error naming `auth.local.enabled` and noting that OpenID Connect, SAML and proxy authentication arrive in later steps. The check is in `serve`, not in configuration validation, so `user list`, `user disable` and `user delete` still work when local auth is disabled (they are how local users are removed).
- **`user create` and `user passwd` when local auth is disabled.** Recommend refusing both with a clear error (exit 1, not a configuration error): a local user created or given a password while local sign-in is off can't sign in, and the message says to enable `auth.local.enabled` first. `user list`, `user disable` and `user delete` still work. Alternative: allow creating local users while disabled; I recommend refusing to avoid confusion.
- **Last-administrator guard.** Deleting the last enabled administrator is refused unless another authentication method is enabled (ADR 0046). In step 30 no other method exists, so the guard applies while `auth.local.enabled` is true; when `auth.local.enabled` is false, local users can be deleted, including the last local administrator. The same guard applies to `user disable` (see decision 6).
- **Warnings.** None new: the invalid combinations are errors, and `serve` refuses when no method is enabled.

**Alternative:** make `auth.session.cookie_name` and `auth.password.min_length` runtime settings too. I recommend process settings: the cookie name is read on every request but changing it invalidates every session, and the password policy is used by the CLI, which in step 30 has no database layer for runtime settings.

### 2. Password hashing

**Recommendation:**

- **Argon2id parameters:** time 1, memory 64 MiB (65536 KiB), threads 4, key length 32, salt length 16. These are the OWASP-recommended minimum for argon2id (19 MiB, t=2, p=1 is the floor; 64 MiB, t=1, p=4 is a common interactive setting) and fit a login in well under a second on a server. They are constants in `internal/auth`; changing them triggers rehashing on the next successful sign-in.
- **PHC string format:** `$argon2id$v=19$m=65536,t=1,p=4$<salt>$<hash>`, with unpadded standard base64 (`base64.RawStdEncoding`) for the salt and hash. Parsing is strict: exactly five `$`-separated fields, algorithm `argon2id`, version `19`, parameters `m`, `t`, `p` in that order, no unknown or duplicate parameters, salt 8–64 bytes, hash 16–64 bytes, and parameters within sane bounds (memory 1 KiB–1 GiB, time 1–10, threads 1–16) so a corrupt or hostile hash can't make verification allocate or spin without limit. A malformed hash fails verification (and is logged at warn, never shown to the user).
- **Verification:** decode the salt and hash, compute argon2id with the stored parameters, and compare with `crypto/subtle.ConstantTimeCompare`. Return `(ok bool, needsRehash bool)`; `needsRehash` is true when the algorithm, version or parameters differ from the current constants. On a successful sign-in with `needsRehash`, hash the supplied password with the current parameters and update the user's hash in the same transaction that creates the session and records `auth.signed_in`.
- **Timing for unknown and disabled users:** verify against a dummy argon2id hash with the current parameters (generated once lazily with `sync.Once`, or a constant PHC string with the current parameters) so an unknown username, a disabled user and a wrong password take about the same time. The error message is the same in every case (decision 7).
- **Password policy:** at least `auth.password.min_length` Unicode code points (runes), at most 1024 bytes, and no control characters (`unicode.IsControl`, which rejects NUL, CR, LF and other C0/C1 controls). No composition rules (no required upper/lower/digit/symbol): length is the useful measure, as NIST SP 800-63B says. Passwords are not trimmed; leading and trailing spaces are part of the password.
- **Reading passwords:** `golang.org/x/term.ReadPassword` when stdin is a terminal: prompt on stderr, no echo, read twice and compare for `user create` and `user passwd`. When stdin is not a terminal, read one line from stdin (strip a trailing `\n` and optional `\r`), with no confirmation, so scripts can pipe a password. Never accept a password as a flag or environment variable (ADR 0018). Add `golang.org/x/term` to `go.mod` and `docs/tooling.md`; `golang.org/x/crypto/argon2` makes the existing indirect `golang.org/x/crypto` direct.
- **CLI prompts:** `Password for alice:` and `Repeat password:` on stderr. A mismatch, an empty password, a too-short password or a control character is an error (exit 1) with a message that doesn't repeat the password. `user passwd` does not ask for the current password: the CLI runs as an operating system user with database access, and the action is audited as that user. Tests inject a password reader through `app` (a `readPassword` hook or `stdin` plus an `isTerminal` hook).

**Alternative:** argon2id with t=2, m=19 MiB, p=1 (the OWASP floor) uses less memory per login; I recommend 64 MiB, t=1, p=4 for a better memory-hardness margin on a server that handles few logins. Alternative for reading passwords: a `--password-file` flag; rejected because the handoff says passwords are never on the command line or in the environment, and stdin covers scripts.

### 3. Sessions

**Recommendation:** our own `sessions` table on both engines, with these columns:

| Column | Type | Notes |
| --- | --- | --- |
| `id` | integer primary key autoincrement / bigint identity | |
| `user_id` | integer/bigint not null references `users(id)` on delete cascade | index for revoking all of a user's sessions |
| `token_hash` | blob/bytea not null unique | SHA-256 of the 32-byte token; never the token itself |
| `auth_method` | text not null | `local` in step 30; `oidc`, `saml`, `proxy` later |
| `created_at` | timestamptz/text not null | UTC, microsecond precision, as other tables |
| `last_seen_at` | timestamptz/text not null | updated at most once a minute |
| `idle_expires_at` | timestamptz/text not null | `min(now + idle_timeout, absolute_expires_at)` |
| `absolute_expires_at` | timestamptz/text not null | never extended |
| `revoked_at` | timestamptz/text null | set on sign-out, disable, delete and password change |
| `client_address` | text not null | resolved client address from step 29 |
| `user_agent` | text null | truncated to 512 bytes, cleaned text |

- **Checks and indexes:** `CHECK (idle_expires_at <= absolute_expires_at)`, `CHECK (length(token_hash) = 32)` (SQLite) / `octet_length(token_hash) = 32` (PostgreSQL), `CHECK (client_address != '')`, `CHECK (auth_method != '')`. Unique index on `token_hash`; index on `user_id`; index on `absolute_expires_at` for cleanup.
- **Token:** 32 bytes from `crypto/rand`, encoded with `base64.RawURLEncoding` (43 characters) for the cookie. Only the SHA-256 hash is stored. SHA-256 is right here because the token is 256 bits of randomness, not a password; argon2 would add latency to every request for no gain. Lookup is by hash; a database leak doesn't yield usable session tokens.
- **Cookie:** name from `auth.session.cookie_name`; value the token; `Path` = base path or `/` (as the theme cookie); `HttpOnly`; `SameSite=Lax`; `Secure` when `isHTTPS(r)` (step 29); `Max-Age` = the absolute timeout in seconds; `Expires` = now + absolute timeout. On sign-out, clear it with `MaxAge: -1`, `Expires: time.Unix(1, 0)` and the same `Path`, `HttpOnly`, `SameSite` and `Secure`.
- **Rotation on sign-in:** every successful sign-in generates a new token. If the request carried a session cookie, that session is revoked in the same transaction that creates the new one (session fixation protection). A failed sign-in doesn't touch an existing session.
- **Idle and absolute expiry:** a store method `UseSession(ctx, tokenHash, now, idleTimeout)` looks up the session and its user in one transaction and returns an error wrapping `ErrNotFound` if the session is missing, revoked, past `absolute_expires_at`, past `idle_expires_at`, or the user is disabled. If valid and `now - last_seen_at >= 1m`, it updates `last_seen_at = now` and `idle_expires_at = min(now + idleTimeout, absolute_expires_at)`; otherwise it doesn't write. The web layer calls it once per HTML request (skipping `/healthz` and `/assets/`), puts the user and session in the request context, and clears an invalid cookie on the response.
- **Revocation:** sign-out revokes the current session; `user disable`, `user delete` and `user passwd` revoke all of the user's sessions in the same transaction as the change; role changes don't revoke sessions because authorization reads the user's grants on each request. A revoked session is rejected by `UseSession`.
- **Cleanup:** `DeleteExpiredSessions(ctx, now)` deletes rows with `absolute_expires_at <= now` (revoked or not). `serve` runs it once at startup and then hourly in a goroutine that stops on shutdown, logging errors at warn; step 37's job worker can take it over later. Tests call the store method directly.
- **`users` table** (needed by sessions and the CLI): `id`, `username` (lowercase, unique, 1–64 characters, `[a-z0-9][a-z0-9._-]*`), `kind` (`local` in step 30; `oidc`, `saml`, `proxy`, `scim` later), `password_hash` (nullable; non-empty for local users), `disabled_at` (nullable), `created_at`, `last_sign_in_at` (nullable, updated on successful sign-in), `theme` (nullable; `light`, `dark` or `netbox`, for the per-user theme preference the step 28 hooks expect). Checks: `username = lower(username)`, `length(username) BETWEEN 1 AND 64`, `kind != ''`, `kind != 'local' OR (password_hash IS NOT NULL AND password_hash != '')`.
- **`role_grants` table:** `id`, `user_id` references `users(id)` on delete cascade, `role` text not null (built-in role name in step 30; custom role names in step 31), `scope` text not null (`everything` in M3; no database CHECK so M4 can add scopes without a migration; validated in code), `created_at`; unique `(user_id, role, scope)`. Step 31 adds the `roles` table and `group_role_mappings`; `role_grants.role` stays the role name, so custom roles use the same column.
- **`scs` evaluation:** `scs` is mature and supports idle/absolute expiry, renewal and cookie flags, but its PostgreSQL store owns its own schema and token format, doesn't fit our sqlc/goose migrations, and revoking all sessions of a user or recording sign-in/sign-out in the same transaction as the session change needs custom store code. Our own table is small, fits the `Store` interface and the audit transaction model, and works on both engines. ADR 0047 records this evaluation.

**Alternative:** `scs` with its PostgreSQL store; rejected for the reasons above. Cookie-only sessions; rejected because they can't be revoked server-side and grow with session data.

### 4. Roles and actions

**Recommendation:**

- **Actions** (8, in `internal/policy`):
  - `view` — view pages, lists, objects, the audit log, and read-only settings and sources.
  - `import` — import objects, choose primaries, unlink, withdraw requests.
  - `edit` — override and edit (live edit in step 41, overrides in M5).
  - `plan` — build plans, finish or abandon runs.
  - `approve` — approve plans (M4; in M3 applying is approving, so `apply` alone suffices and `approve` is part of the matrix for M4).
  - `apply` — apply plans and recover an interrupted apply.
  - `branch` — create branches in NetBox (using a branch is part of `plan` and `apply`).
  - `admin` — administer sources, settings, policies, users, roles, webhooks and SCIM providers.
- **Built-in roles:**
  - **Viewer:** `view`.
  - **Operator:** `view`, `import`, `edit`, `plan`, `apply`.
  - **Approver:** `view`, `approve`, `apply`.
  - **Administrator:** all 8 actions.
- **Applying is approving in M3:** with approval policies off, a plan is applied by someone with `apply`, and the apply event records them as its approver. `approve` is unused by handlers in M3 but is in the matrix so step 31's custom roles and M4's approval policies have it.
- **Role grants:** scope `everything` in M3; a user's effective actions are the union of the actions of all their role grants. A disabled user has no actions (and their sessions are revoked). Nothing is granted by default: a user created without `--admin` has no roles and can sign in but sees only the home page and sign-out.
- **Custom roles (step 31):** `policy` exposes `Action`, `Role`, `BuiltinRoles()`, `ActionsForRoles(roles []string)`, `Allows(actions []Action, action Action)`, `ValidRole(name)`, `ValidAction(action)` and `AllActions()`. In step 30 `ActionsForRoles` resolves built-in names from a map; step 31 replaces the map lookup with a store lookup for custom roles, keeping the same interface. `role_grants.role` stores the role name, so custom roles need no change to the table.
- **Tests:** the full role × action matrix; unknown role and action; union of grants; Administrator has every action; Viewer only `view`; Operator and Approver as above; disabled user has no actions.

**Alternative:** split `admin` into `admin_sources`, `admin_settings`, `admin_users` and `admin_webhooks`. I recommend one `admin` action for M3, as the handoff lists it; step 31's ADR 0049 can split it if custom roles need finer control.

### 5. Authorization middleware

**Recommendation:**

- **Route table and deny by default.** Every route is registered from a table with its pattern, methods, required action (or `public` / `authenticated`), and handler. A test checks that every non-public route has an action, so a new route can't be added without one. Public routes: `/healthz`, `/assets/`, `/signin` (GET and POST), `/signout` (POST; needs a session to revoke but no action), `/theme` (POST; works signed in or not), `/` (GET; setup page, redirect or home) and the 404 handler. `/` requires authentication only when it shows the home page; every other page declares an action.
- **Wrapper.** `s.handle(action, handler)` loads the signed-in user from the request context (set by the session middleware):
  - not signed in: GET and HEAD redirect 303 to `/signin?next=<safe local path>`; other methods redirect 303 to `/signin` without `next` (M3 has no JSON API; a browser form gets the sign-in page);
  - signed in but lacking the action: 403 page in the shell layout, "Permission denied" / "You don't have permission to do that.", with a link home. No audit event: the action was refused before changing anything (ADR 0034).
- **Session middleware.** Loads the session cookie for HTML routes (skips `/healthz` and `/assets/`), calls `UseSession`, puts the user (ID, username, actions, auth method, theme) and session in the request context, and clears an invalid, expired or revoked cookie on the response. The layout uses the user for the sidebar, the user block and the theme preference.
- **Navigation.** `navSections(user)` filters items by their required action; items the user lacks are omitted. Disabled placeholders for future pages are filtered by their action too (for example, the Admin section is hidden from a Viewer). Anonymous pages (sign-in, setup) show the shell with the placeholders as step 28 does and "Not signed in".
- **403 page.** Reuse `renderError(w, r, http.StatusForbidden, "Permission denied")`, which renders the shell layout; add a sentence to the error page or a small `forbiddenPage` template if the message needs it. No new layout.
- **Tests:** each built-in role against each route (allowed, 403, or redirect); unauthenticated GET redirects with a safe `next`; unauthenticated POST redirects without `next`; the 403 page is in the shell layout; navigation hides items the user lacks; the route table has no non-public route without an action; an expired or revoked session is treated as signed out.

**Alternative:** return 401 for unauthenticated non-GET requests. I recommend the redirect because M3's forms are browser forms and a redirect to sign-in is friendlier; a JSON API can add 401 later.

### 6. CLI user commands

**Recommendation:** a `user` command group with:

- **`user create <username> [--admin]`** — creates a local user. Prompts for the password twice (or reads one line from stdin when not a terminal). `--admin` grants the Administrator role. Records `user.created` (details `{"admin": true|false}`) and, with `--admin`, `role.granted` (details `{"role": "administrator"}`) in the same transaction. Refuses a duplicate username, an invalid username, a password that fails the policy, and `auth.local.enabled` false.
- **`user passwd <username>`** — prompts for a new password twice (or reads stdin), updates the hash, revokes all of the user's sessions, and records `user.password_changed` (details `{"sessions_revoked": N}`) in the same transaction. Refuses an unknown user, a non-local user, and `auth.local.enabled` false.
- **`user list`** — lists users: username, status (enabled or disabled), roles, created, last sign-in. Takes `--output text|json`; JSON fields are `username`, `disabled`, `roles`, `created_at`, `last_sign_in_at` (null when never). Reading isn't audited.
- **`user disable <username>`** — sets `disabled_at`, revokes all sessions, and records `user.disabled` (details `{"sessions_revoked": N}`) in the same transaction. Idempotent: an already-disabled user succeeds with no event (nothing changed, ADR 0034). Refuses an unknown user and the last enabled administrator (see the guard below).
- **`user delete <username>`** — deletes the user, their sessions and their role grants, and records `user.deleted` (details `{"roles": [...], "sessions_revoked": N}`) in the same transaction. Refuses an unknown user and the last enabled administrator.
- **Usernames:** 1–64 characters, lowercase ASCII letters, digits, `.`, `_` and `-`, starting with a letter or digit; stored lowercase, so `Alice` and `alice` are the same user. The CLI normalizes to lowercase and rejects anything else with a usage error (exit 2).
- **Passwords:** as in decision 2; prompts on stderr, never a flag or environment variable; non-terminal stdin reads one line without confirmation. Tests inject a reader through `app`.
- **Audit as CLI actors:** every user command uses `a.by(ctx)` (the operating system user, through `cli`), and the store methods record the events in the same transaction as the change. The last-administrator guard is checked inside the transaction, with SQLite's write lock and a PostgreSQL row lock on the users and role grants (or an advisory lock), so two concurrent deletes or disables can't remove the last two administrators.
- **Last-administrator guard:** an enabled administrator is a user who isn't disabled and has an Administrator role grant with scope `everything`. `user delete` and `user disable` refuse the last enabled administrator unless `auth.local.enabled` is false or another authentication method is enabled (in step 30, only local exists, so the guard applies while local auth is enabled). The store method takes `allowLastAdmin bool` from the CLI (true when local auth is disabled or another method is enabled) and checks the guard in the transaction. The error says to create another administrator or enable another authentication method first.
- **First-administrator bootstrap:** `user create --admin`; no special command. The setup page shows it. A user created without `--admin` has no roles (nothing granted by default); step 31 adds role management.
- **`serve` refusing to start:** when no authentication method is enabled (in step 30, `auth.local.enabled` false), `serve` returns a configuration error (exit 3) naming `auth.local.enabled` and noting that OpenID Connect, SAML and proxy authentication arrive in later steps. The check is in `serve`, not in configuration validation, so the `user` commands still work.
- **Output:** all `user` commands take `--output text|json` (ADR 0018). `user create` prints `created user alice` (JSON `{"username": "alice", "admin": true}`); `user passwd` prints `changed password for alice (2 sessions revoked)` (JSON `{"username": "alice", "sessions_revoked": 2}`); `user disable` prints `disabled user alice (2 sessions revoked)` (JSON `{"username": "alice", "sessions_revoked": 2}`); `user delete` prints `deleted user alice` (JSON `{"username": "alice", "deleted": true}`); `user list` prints a table or `{"users": [...]}`.
- **Help text:** document the exit codes (0 success, 1 failure, 2 usage, 3 configuration), password prompting, the last-administrator guard and `auth.local.enabled`.

**Alternative:** allow `user create` and `user passwd` while local auth is disabled. I recommend refusing; the user couldn't sign in, and the message points to the setting. Alternative: guard only `user delete`, not `user disable`; I recommend guarding both, since disabling the last enabled administrator locks everyone out just as deleting them does.

### 7. Sign-in and sign-out

**Recommendation:**

- **Routes:**
  - `GET /signin` — if signed in, 303 to the safe `next` or home; if no users exist and no external authentication method is configured, 303 to `/` (the setup page); if local auth is disabled, show a panel saying local sign-in is disabled (and external methods when they exist); otherwise show the form: username, password, hidden `next`, submit.
  - `POST /signin` — rate limits (below), CSRF via `http.CrossOriginProtection`, parse the form, verify the password (with the dummy hash for unknown and disabled users), and on failure show the same generic message, "Invalid username or password.", for an unknown user, a wrong password and a disabled user. If local auth is disabled, show "Local sign-in is disabled." (a configuration fact, not user enumeration). On success: rotate the session (revoke any session the request's cookie names), create the session, set the cookie, update `last_sign_in_at`, record `auth.signed_in` in the same transaction, and redirect 303 to `safeLocalPath(next, basePath)` with `/signin` and `/signout` rejected as `next` (loop prevention), falling back to home.
  - `POST /signout` — if there is a session, revoke it, clear the cookie, record `auth.signed_out` in the same transaction, and redirect 303 to `/signin`; if there is no session, redirect 303 to `/signin` with no event. No GET sign-out.
  - `GET /` — if no users exist and no external authentication method is configured, show the setup page (existing); else if signed in, show a minimal home page (welcome, username, auth method, a note that data pages arrive in later steps; requires authentication only, so a user with no roles sees it); else redirect 303 to `/signin`.
- **Rate limits:** add `signin_ip` (10 per minute per IP, burst 10) and `signin_user` (5 per 15 minutes per IP and username, burst 5) to `defaultLimits`. The per-IP limit runs as middleware on `POST /signin`; the per-(IP, username) limit runs inside the handler after parsing the form, keyed by `rateLimitSubject(clientIP(r)) + "|" + normalizedUsername` (lowercase, trimmed, capped at 64 characters). Both count every POST attempt, success or failure, and a success doesn't reset them. A refused request gets 429 with `Retry-After` and a generic "Too many sign-in attempts" page. Rate-limited requests aren't audited (refused before verification).
- **CSRF:** `http.CrossOriginProtection` is already in the middleware chain; no hidden token. Tests cover a cross-origin POST refused (403) and a same-origin POST allowed.
- **Safe local `next`:** `safeLocalPath` (existing) plus rejecting `/signin` and `/signout` as targets; the hidden field and the query parameter are both validated; redirects never use `Host` or `X-Forwarded-Host`.
- **Setup page:** `/` shows it when no users exist and no external authentication method is configured; in step 30 that is "no users exist". Update the muted line to say to create the first administrator and then sign in.
- **Audit:** `auth.signed_in` (success), `auth.sign_in_failed` (credential failure; actor name is the attempted username or `(empty)`, ID is the user ID if the user exists else empty, through `web`, auth method `local`, client address, result failed, error `invalid credentials`), `auth.signed_out` (success). Details `{}`.
- **Look:** the sign-in page uses the shell layout with the sidebar (nav placeholders, theme switcher, "Not signed in") and a centered panel with the form, using Style A classes (`.panel`, `.form-field`, `.btn.primary`, `.muted`); add the form classes to `assets/src/components.css`; no inline styles; works without JavaScript.
- **Theme preference:** wire `Config.UserTheme` and `Config.SetUserTheme` to the signed-in user's `theme` column (decision 3); the theme cookie remains the fallback for anonymous pages. Changing the theme isn't audited (step 28 decision).

**Alternative:** audit rate-limited sign-in attempts too. I recommend not: a flood would bury the log, and ADR 0034 says an action refused before it changed anything isn't recorded. Alternative: reset the per-(IP, username) bucket on a successful sign-in; I recommend not resetting, so the limit is simple and strict.

### 8. Audit

**Recommendation:**

- **Vocabulary:** add `audit.ActorKind` `WebUser = "web_user"` and `audit.Through` `Web = "web"`; `Known()` accepts them. Add `AuthMethod string` to `audit.By` (next to `Through` and `ClientAddress`), and an `auth_method` column to `audit_events` on both engines (migration 00012; nullable, empty for CLI events). `PrepareBy` cleans it and requires it non-empty for `WebUser` and empty for `OSUser`. Values: `local` in step 30; `oidc`, `saml`, `proxy` later.
- **Actions:** add `auth.signed_in`, `auth.sign_in_failed`, `auth.signed_out`, `user.created`, `user.password_changed`, `user.disabled`, `user.deleted` and `role.granted` to `audit.Actions()`; update the `audit` command's help text and `--action` validation (it uses `Actions()`).
- **Events and details:**
  - `auth.signed_in`: actor `web_user` (name, ID), through `web`, auth method `local`, client address; result succeeded; details `{}`.
  - `auth.sign_in_failed`: actor `web_user` (name = attempted username or `(empty)`, ID = user ID if known else empty), through `web`, auth method `local`, client address; result failed; error `invalid credentials`; details `{}`.
  - `auth.signed_out`: actor `web_user`, through `web`, auth method `local`, client address; result succeeded; details `{}`.
  - `user.created`: actor CLI OS user, through `cli`; object type `user`, object username; result succeeded; details `{"admin": true|false}`; with `--admin`, also `role.granted` with details `{"role": "administrator"}`.
  - `user.password_changed`: actor CLI; object type `user`, object username; details `{"sessions_revoked": N}`.
  - `user.disabled`: actor CLI; object type `user`, object username; details `{"sessions_revoked": N}`.
  - `user.deleted`: actor CLI; object type `user`, object username; details `{"roles": [...], "sessions_revoked": N}`.
  - `role.granted`: actor CLI; object type `user`, object username; details `{"role": "administrator"}`.
- **Same transaction:** store methods record the events in the same transaction as the change; failed sign-in uses `RecordEvents` (no other change); sign-in creates the session, updates `last_sign_in_at` and records `auth.signed_in` in one transaction; sign-out revokes the session and records `auth.signed_out` in one transaction.
- **Append-only:** no changes to the triggers; the migration only adds a nullable column.
- **`audit` command:** add `auth_method` to `eventJSON` (additive field) and to the text output (for example, `through web (local) from 192.0.2.1`); update the `audit` tests and help text.

**Alternative:** put the authentication method in `Details` JSON instead of a column. I recommend a column: the architecture says every web UI event carries the authentication method, and a column makes it visible and filterable without parsing details.

### 9. ADR 0047

**Recommendation:** write `docs/adr/0047-sessions-and-openid-connect-library.md` (title: "Store sessions in our own table and sign in with OpenID Connect using go-oidc and oauth2") recording:

- our own `sessions` table on both engines, with hashed tokens (SHA-256 of 32 random bytes), rotation on sign-in, idle and absolute expiry, `last_seen` updated at most once a minute, revocation on sign-out, disable, delete and password change, cookie flags (`HttpOnly`, `SameSite=Lax`, `Secure` when HTTPS, `Path` base path or `/`, `Max-Age` absolute timeout), cleanup of expired sessions, and the authentication method recorded;
- the evaluation of `scs`: mature and capable, but its PostgreSQL store owns its schema and token format, doesn't fit our sqlc/goose migrations, and revoking all sessions of a user or recording sign-in/sign-out in the same transaction needs custom store code; our own table is small and fits the store interface and audit transaction model;
- the OpenID Connect library: `github.com/coreos/go-oidc/v3` plus `golang.org/x/oauth2`, authorization code flow with PKCE, state and nonce, ID token signature, issuer, audience, expiry and nonce checks, used in step 32;
- consequences and alternatives (scs, cookie-only sessions, gorilla/sessions).

Add a row to `docs/adr/README.md`.

### 10. Tests and mutations

**Recommendation:**

- **`internal/auth`:** password hashing (round trip, wrong password, PHC format and strict parsing, parameter bounds, rehash detection, malformed hash fails closed); password policy (min length in runes, max bytes, control characters, spaces kept); session token generation (32 bytes, base64url, hash, uniqueness); session lifecycle (create, use, idle expiry, absolute expiry, last-seen update at most once a minute, idle capped at absolute, rotation, revoke, revoke all for a user, cleanup); cookie flags (`HttpOnly`, `SameSite=Lax`, `Secure` when HTTPS, `Path` base path or `/`, `Max-Age` absolute timeout, clearing on sign-out); sign-in rate limits (10/minute per IP, 5/15 minutes per IP and username, independent keys, IPv6 /64, 429 with `Retry-After`); safe local `next` (reject `//evil`, `https://evil`, backslashes, control characters, `..`, outside the base path, `/signin` and `/signout`; accept local paths); generic error messages (unknown user, wrong password and disabled user give the same message); audit events (sign-in, failed sign-in, sign-out, user create/passwd/disable/delete, role grant; actor kind, through, auth method, client address, details).
- **`internal/policy`:** the full role × action matrix; unknown role and action; union of grants; Administrator has every action; Viewer only `view`; Operator and Approver as above; disabled user has no actions.
- **`internal/web`:** sign-in page GET and POST, sign-out POST, home page, setup page when no users, redirects; cookie flags on sign-in; session rotation (old cookie invalid after sign-in); sign-out clears the cookie and revokes; CSRF (cross-origin POST refused, same-origin allowed); authorization for each role and each route; unauthenticated redirects with a safe `next`; 403 page in the shell layout; navigation hides unavailable items; deny-by-default route table test; sign-in rate limits; audit events with the client address from a trusted proxy (step 29 integration); theme preference persisted for a signed-in user; `serve` refuses to start when `auth.local.enabled` is false (exit 3).
- **`internal/store` (`storetest` on both engines):** users (create, get by username, list, disable, delete, password update, last sign-in update, duplicate username, invalid username, local user requires a hash, theme update); role grants (create, list, delete, cascade on user delete, unique constraint); sessions (create, use, last-seen update, idle and absolute expiry, revoke, revoke all for a user, delete expired, disabled user rejected); audit events in the same transaction (user create + event, role grant + event, password change + event + session revocation, disable + event + session revocation, delete + event + sessions and grants deletion, sign-in + session + event, sign-out + revoke + event, failed sign-in event); last-administrator guard (last enabled admin refused, two admins allowed, disabled admin doesn't count, `allowLastAdmin` allows it, concurrent deletes can't remove both).
- **`cmd`:** `user create --admin`, `user create` without admin, duplicate username, password prompt through an injected reader, non-terminal stdin, password too short, local auth disabled refusal, audit events; `user passwd`; `user list` text and JSON; `user disable`; `user delete`; last-administrator guard; `serve` refuses when local auth is disabled (exit 3); help text.
- **Mutations** in `.cache/step30/mutate.py`: password verification (accept any password; skip rehash; accept a malformed hash); session expiry (ignore idle; ignore absolute; don't cap idle at absolute; don't update last seen); revocation (ignore `revoked_at`; don't revoke on sign-out, disable, delete or password change); role checks (allow all actions; give Viewer `admin`; bypass deny-by-default; show admin nav items to a Viewer); last-administrator guard (remove it; count disabled admins; allow when local auth is enabled); rate limits (remove per-IP; remove per-(IP, username); key by username alone); cookie flags (drop `HttpOnly`; drop `SameSite`; drop `Secure`; wrong `Path`; wrong `Max-Age`); CSRF (remove cross-origin protection; sign-in CSRF test); safe redirect (allow `//evil`; allow `/signin` as `next`); audit (skip failed sign-in; skip sign-out; wrong actor kind, through or auth method; skip user change events); `serve` auth check (allow start with local auth disabled); password policy (allow short passwords); session token (fixed token; no rotation on sign-in); generic error (different messages for unknown user and wrong password). Run each in a copy under `.cache/mut` and see the tests fail.

### 11. Docs

**Recommendation:**

- `docs/configuration.md`: the new `auth.*` settings rows, an "Authentication" section (local accounts, sessions, password policy, cookie, timeouts, `auth.local.enabled`, `serve` refusal, last-administrator guard), and an example config.
- `docs/usage.md`: the `user` commands (`create --admin`, `passwd`, `list`, `disable`, `delete`), first-administrator bootstrap, sign-in and sign-out, password prompting, the last-administrator guard, and `serve` with local auth disabled.
- `docs/architecture.md`: "Identity, access and audit" (local accounts, sessions, roles, actions, audit actor kind `web_user`, through `web`, auth method, client address), "Web UI (M3)" (sign-in and sign-out, authorization middleware, 403, navigation hiding), "Configuration" (new settings), "Package layout" (`internal/auth` and `internal/policy` exist), and "Trust boundaries" B4 (session cookies, CSRF, rate limits, role checks, audit).
- `internal/auth/README.md` and `internal/policy/README.md` (new packages).
- `docs/adr/0047-sessions-and-openid-connect-library.md` and `docs/adr/README.md`.
- `docs/tooling.md`: `golang.org/x/term` for the password prompt; `golang.org/x/crypto/argon2` is already listed as Use.
- `docs/roadmap.md`: mark step 30 done with the PR number after the PR opens.
- `docs/handoff/decisions/step30-auth-decisions.md` and a row in `docs/handoff/decisions/README.md`.
- `docs/handoff/state/step30/declined.md`: running list of declined review items.
- `docs/handoff/next-step.md`: update for step 31 at the end of the step.

## Summary of recommendations

1. **Settings:** five new keys; `auth.local.enabled` and the session timeouts runtime in step 36, `auth.session.cookie_name` and `auth.password.min_length` process settings; idle > absolute is an error; `serve` refuses when no method is enabled; `user create` and `user passwd` refuse when local auth is disabled.
2. **Passwords:** argon2id t=1, m=64 MiB, p=4, key 32, salt 16, PHC string, constant-time verify, rehash on sign-in, dummy hash for unknown and disabled users, min length in runes, max 1024 bytes, no control characters, terminal prompt or stdin, never a flag or environment variable.
3. **Sessions:** our own `sessions` table, 32-byte token, SHA-256 hash stored, cookie `HttpOnly`/`SameSite=Lax`/`Secure` when HTTPS/`Path` base path/`Max-Age` absolute timeout, rotation on sign-in, idle and absolute expiry, last seen at most once a minute, revocation on sign-out/disable/delete/password change, hourly cleanup in `serve`; `users` and `role_grants` tables; `scs` evaluated in ADR 0047.
4. **Roles and actions:** 8 actions; Viewer, Operator, Approver, Administrator; applying is approving in M3; scope `everything`; custom roles extend `policy` in step 31.
5. **Authorization:** route table with an action per route, deny by default, session middleware, 403 page in the shell, navigation filtered by action, tests for each role and route.
6. **CLI:** `user create --admin`, `user passwd`, `user list`, `user disable`, `user delete`; passwords prompted or from stdin; audited as CLI actors; last-administrator guard on delete and disable; `serve` refuses when no method is enabled.
7. **Sign-in and sign-out:** `/signin` GET and POST, `/signout` POST; generic errors; 10/minute per IP and 5/15 minutes per IP and username; CSRF via `http.CrossOriginProtection`; safe local `next`; setup page when no users; audit sign-in, failed sign-in and sign-out.
8. **Audit:** `WebUser`, `Web`, `AuthMethod` column, new actions, events in the same transaction, `audit` output updated.
9. **ADR 0047:** our own session table and `go-oidc` + `golang.org/x/oauth2`.
10. **Tests and mutations:** as listed.
11. **Docs:** as listed.

## Question for the maintainer

- Do you accept all 11 recommendations as drafted, or would you like changes? The sub-decisions to confirm are: `user create` and `user passwd` refused when `auth.local.enabled` is false; `user disable` guarded like `user delete`; usernames lowercase; `auth_method` as a column in `audit_events`; `users.kind` and `users.theme` columns; all `user` commands take `--output`; the home page requires authentication only; sign-in rate limits count all POST attempts; idle timeout greater than absolute is an error.
