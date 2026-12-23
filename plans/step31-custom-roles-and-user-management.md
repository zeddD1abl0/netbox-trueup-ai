# Step 31 — `feat(auth): add custom roles and user and role management`

Working plan for roadmap step 31, milestone 3. Follows step 30 (PR #69: local accounts,
sessions, built-in roles). Decisions below are recommendations for the maintainer, per the
project rule that the maintainer settles each step's design before code; accepted answers get
recorded in `docs/handoff/decisions/step31-roles-admin-decisions.md`.

## Goals

- `roles`, `role_actions`, `groups` and `group_role_mappings` tables on both engines; built-in
  roles seeded; custom roles with any subset of actions.
- Role grants to users and groups; a user's effective actions are the union of their direct
  grants' role action sets, resolved through the store, recomputed per request.
- Users and Roles web pages: users list (status, roles, last sign-in), create local user,
  disable, delete, grant and revoke roles; roles list and editor with the action matrix;
  group mappings section.
- `internal/policy` stays I/O-free; the store becomes the single source of truth for role →
  action sets (built-ins included, since they are seeded rows).
- CLI `role` commands and `user grant`/`user revoke` so everything the pages do is reachable
  headless.
- Audit every role and grant change, in the same transaction as the change.
- ADR 0049: custom roles and permissions.

## Design decisions (for maintainer sign-off)

### 1. `roles` and `role_actions` tables

- `roles(id, name unique, description, is_system bool, created_at, updated_at)`. Name rules
  mirror usernames: `^[a-z0-9][a-z0-9._-]{0,63}$`, checked in code and by a table CHECK.
  Built-in role names are reserved: a custom role can't take one.
- Action subsets as `role_actions(role_id → roles ON DELETE CASCADE, action)` with one row
  per action, so grants and resolution are plain joins and work identically on both engines.
  `action` is validated in code against `policy.AllActions()` (no actions table).
- Built-in roles and their action sets are **seeded by migration 00013** on both engines,
  from `policy`'s built-in map (the map becomes the seeding oracle; a test asserts the two
  agree).
- **Built-in roles are immutable**: `is_system` roles can't be renamed, action-edited or
  deleted. This matches the accepted M3 plan ("built-in roles cannot be edited or deleted").
  The handoff's looser variant (edit action sets except Administrator) is the alternative;
  the stricter one is recommended — custom roles cover the need, and "Administrator must keep
  `admin`" stops being a special case. `policy` keeps `Administrator = all actions` in code.

```mermaid
flowchart LR
    U[users] --- RG[role_grants user_id + role name]
    G[groups] --- GRM[group_role_mappings group_id + role name]
    RG --> R[roles name + is_system]
    GRM --> R
    R --> RA[role_actions rows]
    RA --> A[policy actions]
```

### 2. Groups and group mappings

- Add a minimal `groups(id, name unique, source, created_at)` table with `source` checked to
  `local` for now; steps 32–35 add their sources and the membership joins.
- `group_role_mappings(group_id → groups, role name, scope 'everything')`, mirroring
  `role_grants`' shape and uniqueness.
- With no providers yet, mappings are inert (no user belongs to a local group). The page shows
  the section with local groups CRUD and a note that provider groups arrive with sign-in
  methods — per the roadmap, which lists group mappings on this page. Alternative: hide the
  section until step 32; recommend showing it since the tables exist and local groups are
  still administrable.

### 3. Policy resolution — store-backed, `policy` stays pure

- The store becomes the single source of truth: built-ins are seeded rows, so one query serves
  both. Effective actions for a user:

  ```sql
  SELECT DISTINCT ra.action
  FROM role_grants rg
  JOIN roles r ON r.name = rg.role
  JOIN role_actions ra ON ra.role_id = r.id
  WHERE rg.user_id = ?
  ```

  (union with the group-mapping join when memberships exist in step 32).
- `UseSession` (or its companion query) resolves actions in the same read that loads the
  session, so a request needs no second round-trip. `store.Session` gains `Actions []string`;
  `web`'s identity uses them instead of calling `policy.ActionsForRoles(sess.Roles)`.
- `internal/policy` keeps its surface: `ActionsForRoles` remains as the pure built-in oracle
  (used by seeding and tests); add `PolicyFromSets(roleName→actions sets)` shaped like it for
  callers that already hold action sets. No I/O enters `policy`. Recompute per request; no
  caching in M3. Unknown action strings in rows are ignored on read and refused on write.
- `policy.ValidRole` keeps answering built-ins; existence of any role (built-in or custom) is
  a store lookup, done in the store methods themselves when granting.

### 4. Last-administrator guard with custom roles

- Redefine "administrator" for the guard as **any enabled user holding the `admin` action**,
  directly or through any role (join through `role_actions`). The guard extends to: user
  disable/delete (already), role grant revoke and role delete that would strip `admin` from
  the last enabled administrator. Same lock discipline as step 30; the web UI surfaces the
  refusal as a form error.

### 5. Web pages

- Routes, all requiring the `admin` action, added to the deny-by-default route table:
  - `GET /admin/users` — list: username, kind, status, roles, last sign-in; links per user.
  - `POST /admin/users` — create a local user (only when `auth.local.enabled`): username,
    password fields (POST only, CSRF, never logged), initial roles.
  - `POST /admin/users/<name>/disable`, `POST /admin/users/<name>/delete` — existing store
    methods, including the guard.
  - `POST /admin/users/<name>/roles/grant`, `POST /admin/users/<name>/roles/revoke`.
  - `GET /admin/roles` — list with description, actions, grant counts; built-ins marked
    read-only.
  - `POST /admin/roles`, `POST /admin/roles/<name>` (update), `POST /admin/roles/<name>/delete`
    — the role editor is a checkbox matrix of `policy.AllActions()`.
  - `GET/POST /admin/groups` and group-role mapping endpoints, same shape.
- Sidebar: "Users and Roles" becomes a real link shown only to users holding `admin`;
  `navSections` gains action-filtering (step 30's declined item). `GET /admin/users` (and the
  other admin pages) also require `admin`; no new `policy.Action` values are needed.
- Role delete refuses while the role still has grants or mappings (the page shows counts);
  revoking grants is explicit, cascading deletes are not.
- SCIM providers and tokens: render nothing until step 35 (no dead placeholder beyond the
  tooltip-free note "SCIM arrives later in M3" in the auth section of the page, if any).
  Alternative: disabled section like Overrides; recommend nothing, since the roadmap lists it
  under the page but M3's scope-out keeps placeholders minimal.
- Open question: **set a user's password from the web** (admin reset). Not on the roadmap;
  recommend deferring to step 36's settings story unless the maintainer wants it now.

### 6. CLI

- `role list`, `role create NAME [--action a --action b] [--description d]`,
  `role update NAME [--action ...] [--description ...]`, `role delete NAME` (refuses built-ins
  and granted roles), `user grant USERNAME ROLE`, `user revoke USERNAME ROLE`.
- Same store methods and audit events as the web; `--output text|json`; exit codes per
  ADR 0018. Replaces step 30's `--admin` flag path only cosmetically (`user create --admin`
  stays).
- Alternative: defer CLI to step 36; recommend including it now — the store methods exist
  anyway and headless administration is a point of the CLI.

### 7. Audit

New `audit.Action` values, events in the same transaction as the change:

- `role.created`, `role.updated`, `role.deleted` — object type `role`, details carry the
  changed action set.
- `role.granted` (kept from step 30) and new `role.revoked` — object type `user`, details
  carry the role name.
- `group.added`, `group.removed`, `group.role_granted`, `group.role_revoked` — object type
  `group`.

### 8. Store interface additions (both engines, `storetest` suite)

- Types: `Role{Name, Description, IsSystem, Actions []string, UserGrantCount, GroupGrantCount}`,
  `Group{Name, Source, Roles []string}`.
- Methods: `ListRoles`, `CreateRole`, `UpdateRole`, `DeleteRole`, `GrantUserRole`,
  `RevokeUserRole`, `CreateGroup`, `DeleteGroup`, `GrantGroupRole`, `RevokeGroupRole`, plus the
  effective-actions resolution folded into `UseSession`.
- sqlc queries in each engine's `auth.sql`/new `roles.sql`; `make generate` after changing
  queries; both migrations carry number `00013_roles.sql` on both engines.

## Tests

- `storetest` on both engines: role CRUD and name rules, built-in protection (rename/edit/
  delete refused), action validation, grants to users and groups, mapping CRUD, guard
  extended to revoke/role-delete, effective-actions union, same-transaction audit.
- `internal/policy`: unchanged matrix tests plus `PolicyFromSets`; seeding-vs-migration
  agreement test.
- `internal/web`: every admin route per role (anonymous → sign-in redirect, Viewer/Operator →
  403, Administrator → 200), custom role granting `view` and its effect on the sidebar,
  create-user form (password not echoed), CSRF, guard refusal message, route-table
  completeness test still passing.
- `cmd`: `role` and `user grant/revoke` commands, JSON output, exit codes.
- Mutations in `.cache/step31/mutate.py`: grant union, built-in protection branches, the
  admin-action guard from web handlers, route actions, audit skips, custom-role resolution.

## Docs

- `docs/adr/0049-custom-roles-and-permissions.md` + row in `docs/adr/README.md`: named action
  subsets, store as source of truth with seeded immutable built-ins, grants to users and
  groups, guard by `admin` action, `policy` stays pure.
- `docs/usage.md` (new commands + pages), `docs/architecture.md` (identity/access section),
  `internal/policy/README.md`, `internal/web/README.md`, roadmap with the PR number after the
  PR opens, handoff note + `state/step31/declined.md` + `next-step.md`.
- No new settings expected; if the maintainer wants web password reset, still no new settings.

## Gates

`make check`, `make lint-repo`, `make generate-check`, the three review checklists,
mutations, declined-items list, docs as above. Branch from `main` only after #69 merges.

## Out of scope (reminders)

Group membership from providers (step 32), scoped permissions and approval policies (M4),
runtime settings page (step 36), SCIM endpoints and tokens (step 35).
