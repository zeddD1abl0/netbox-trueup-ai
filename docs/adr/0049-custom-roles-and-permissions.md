---
status: accepted
date: 2026-12-23
decision-makers: "@zeddD1abl0"
---

# Keep roles in the store: seeded built-ins, custom action subsets, grants to users and groups

## Context and problem

[ADR 0016](0016-permissions-and-approval-policies.md) decided TrueUp guards each action with named roles, and [ADR 0047](0047-sessions-and-openid-connect-library.md) and step 30 built the first piece: eight actions and four built-in roles held in `internal/policy` as a map in code, granted to users through `role_grants`. Step 31 adds custom roles — named subsets of the actions that administrators create, edit and delete — and the web pages and CLI commands to manage users, roles and group mappings. That raises where the truth about roles lives: a map in code cannot hold roles made at runtime, and sign-in methods from step 32 on (OpenID Connect groups, SAML attributes, SCIM, proxy headers) will map groups to roles, so groups and their mappings need a home now.

## Decision drivers

- `internal/policy` stays pure: no I/O, no store import ([ADR 0016](0016-permissions-and-approval-policies.md), the step 30 decisions).
- The store is the single source of truth for state on both engines, under sqlc and goose ([ADR 0011](0011-store-state-with-sqlc-and-goose.md)); roles that can be created at runtime must live there.
- Every change to who can do what is an audit event in the same transaction as the change ([ADR 0014](0014-audit-every-action.md), [ADR 0034](0034-audit-what-changes-what-trueup-manages.md)).
- Authorization is checked on every request against the deny-by-default route table ([ADR 0046](0046-sign-in-methods-and-proxy-authentication.md), step 30); resolving a user's actions must add no extra round-trip per request.
- The last-administrator guard must keep working when "administrator" is no longer one role name but whatever roles happen to grant `admin`.

## Considered options

For where roles live:

1. The store seeds the built-in roles as ordinary rows in migration 00013, marked `is_system` and immutable; one query answers for built-in and custom roles alike.
2. Built-ins stay in the code map and only custom roles go in the store; resolution merges the two sources.
3. Built-ins are seeded rows but editable, except that Administrator must keep `admin`.

For role action sets:

1. A `role_actions` table, one row per (role, action).
2. A JSON or comma-separated column on `roles`.

For group mappings:

1. A minimal `groups` table with `source` (only `local` for now) and `group_role_mappings`, inert until providers deliver memberships.
2. No groups table until step 32 adds one with its provider.

## Decision

Chosen: "the store seeds immutable built-ins", "the `role_actions` table", and "a minimal `groups` table now".

### Roles as store rows

Migration 00013, on both engines, adds `roles(name, description, is_system, created_at, updated_at)`, `role_actions(role_id, action)` with one row per action, `groups(name, source, created_at)` and `group_role_mappings(group_id, role)`. The migration seeds the four built-in roles and their action sets; `policy.BuiltinActionSets()` remains the oracle the seed is written from, and a storetest asserts the rows and the map agree. Role names follow the username rules; actions are validated against `policy.AllActions()` on write, and rows naming an unknown action are ignored on read, so removing an action in a later release can't wedge the store.

Built-in roles are immutable: renaming, re-actioning or deleting one is refused (`ErrSystemRole`), and a custom role can't take a built-in name. Custom roles cover every variation, and "Administrator holds every action" needs no special case. A role still granted to a user or mapped to a group can't be deleted (`ErrRoleInUse`): revoking is explicit, so no one loses actions silently.

### Resolution stays pure, per request

A user's effective actions are the union of the actions of every role they hold — through a direct grant or through a group mapping — in `policy`'s matrix order. The store resolves the union in one join and `store.Session` carries it, so a request is authorized from the session the middleware already loads; no caching, recomputed per request, so a grant or revoke takes effect on the next request without revoking sessions. `internal/policy` keeps its interface and gains `PolicyFromSets`, the same union for callers that already hold action sets; no I/O enters the package. `policy.ValidRole` keeps answering built-ins; whether any role exists is a store fact.

### The guard follows the admin action

"Administrator" for the last-administrator guard is now any enabled user who holds the `admin` action through any role, direct or mapped. The guard covers disabling, deleting, revoking a grant or deleting a role that would strip the last enabled administrator's `admin` — checked in the change's transaction under the step 30 lock discipline. Callers pass `allowLastAdmin` when local accounts no longer gate sign-in (`auth.local.enabled` false), mirroring step 30.

### Administration

The web pages `/admin/users`, `/admin/roles` and `/admin/groups` all require the `admin` action through the deny-by-default route table: list users with status, roles and last sign-in, create local users, disable, delete, grant and revoke; the role editor is a checkbox matrix of all actions; group mappings are administrable now and take effect when steps 32–35 deliver memberships. The CLI mirrors it all headless — `role list/create/update/delete` and `user grant/revoke` — over the same store methods, so every change carries the same audit events: `role.created`, `role.updated`, `role.deleted`, `role.granted` and the new `role.revoked` for grants, `group.added`, `group.removed`, `group.role_granted` and `group.role_revoked` for groups, each in the same transaction as the change.

### Consequences

- Good, because one store query answers every role question for every caller, engines included; there is no second source of truth to drift.
- Good, because seeded immutable built-ins mean the roles TrueUp depends on to never lock everyone out can't be edited into that situation.
- Good, because authorization adds no query beyond the session use and no cache to invalidate; a revoke is visible on the next request.
- Good, because groups and mappings exist before the providers that fill them, so steps 32–35 add memberships without touching roles again.
- Bad, because built-ins can't be tuned in place; a deployment that wants "Viewer plus plan" clones a custom role instead.
- Bad, because `groups` rows are inert in this step: mappings do nothing until a sign-in method makes anyone a member.

## Pros and cons of the options

### Store-seeded immutable built-ins

- Good, because one source answers built-in and custom roles with identical code paths and tests.
- Good, because immutability is the simplest rule that can't lock everyone out, and it removes the "Administrator must keep admin" special case.
- Bad, because a seeded row can't evolve with the code except through a new migration.

### Built-ins in code, customs in the store

- Good, because built-ins then can never drift from the code that assumes them.
- Bad, because every resolution path merges two sources and every store test needs a code-truth twin; two sources drift exactly when nobody looks.

### Editable built-ins except Administrator

- Good, because small installations can tune the stock roles.
- Bad, because editing Viewer or Operator can quietly remove the only path to `admin`, and the immutability check grows a per-role exception list.

### `role_actions` rows

- Good, because grants and the effective-actions union are plain joins on both engines, and an invalid action is refused by one code check with sane read semantics.
- Bad, because a role's actions are several rows instead of one column.

### A JSON or text column

- Good, because it is one column.
- Bad, because the union becomes application-side JSON parsing on every request path, and PostgreSQL and SQLite JSON differ; sqlc fits rows better.

### A minimal `groups` table now

- Good, because group mappings and their audit vocabulary exist and are administrable, and the provider steps only add memberships.
- Bad, because local groups have no members yet and map nothing until then.

### Groups in step 32

- Good, because nothing inert ships now.
- Bad, because the roadmap puts the Users and Roles page, mappings included, here; deferring splits one feature across two steps and adds a table migration to each provider step.

## More information

- [ADR 0016](0016-permissions-and-approval-policies.md): the actions, roles and scopes this builds on; scopes beyond `everything` stay in milestone 4.
- [ADR 0046](0046-sign-in-methods-and-proxy-authentication.md): the sign-in methods whose groups will use these mappings.
- [ADR 0047](0047-sessions-and-openid-connect-library.md): the sessions that carry the effective actions.
- `docs/handoff/decisions/step31-roles-admin-decisions.md`: the step 31 decisions behind this.
