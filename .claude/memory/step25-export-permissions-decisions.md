---
name: step25-export-permissions-decisions
description: "Step 25 (export the permissions TrueUp's token needs): decisions accepted 2026-12-16; JSON array for POST /api/users/permissions/ (NetBox 4.7.2 has no UI bulk import for ObjectPermissions); one permission per action set; no users/groups/constraints; never delete/merge/revert/archive/sync/migrate/bypass/superuser; ADR 0043"
metadata:
  node_type: memory
  type: project
  originSessionId: 7026f340-477e-4777-ae07-59a73a5ebe8a
  modified: 2026-12-16T04:48:00.000Z
---

# Step 25: export the permissions TrueUp's token needs

Step 25, `feat(netbox): export the permissions TrueUp's token needs`, branch `feat/export-permissions` from main
`36b2eef` (PR #55, step 24, merged; all checks green). Full draft with findings and sources:
`.cache/step25/decisions.md`; state: `.cache/step25/state.md`; declined review items: `.cache/step25/declined.md`.

**Answers (2026-12-16):** "This all sounds good" — decisions 1-9 accepted as drafted, with the maintainer's
confirmation that the command only provides a set of permissions TrueUp needs, as a simple file a person imports
into NetBox; TrueUp does not define or create permissions itself. The maintainer chose the API JSON file:
`permissions export -o json` produces a JSON array to POST to `/api/users/permissions/` (the only stock NetBox
4.7.2 import path).

**Key finding:** NetBox 4.7.2 has no UI bulk import for `ObjectPermission`. `ObjectPermissionListView.actions` is
`(AddObject, BulkExport, BulkEdit, BulkRename, BulkDelete)`; there is no `ObjectPermissionBulkImportView`, no
`ObjectPermissionImportForm`, and no `bulk_import` URL for `users.objectpermission`. The UI can export permissions
(CSV) but not import them. The REST API `/api/users/permissions/` accepts JSON (one object or an array, bulk
create, atomic). So the export is a bare JSON array, not CSV/YAML.

**Decisions:**

1. Derive from `dcim.Specs()` (the same source as `netbox check`'s `readTypes`/`writeTypes`) and the settings:
   view on the 11 spec types with endpoints; add and change on the same 11; view on `netbox_branching.branch`
   when `netbox.branching` is on; add on `netbox_branching.branch` when `netbox.branching` and
   `netbox.manage_branches` are on. Builder in `internal/netbox` (`Permissions(types []ObjectType, branching,
   manageBranches bool)`), `cmd` passes the spec types. Coverage test: every client request path/method is
   covered by the export or is a known no-permission path (`/api/status/`, `/api/authentication-check/`,
   `/api/plugins/branching/branchable-models/`).
2. Settings: `branching` off -> view/add/change on the 11, no branch permissions; `branching` on,
   `manage_branches` off -> plus branch view; `branching` on, `manage_branches` on -> plus branch add.
   `netbox.protect_main` does not change the export. `manage_branches` on with `branching` off is a warning and
   adds no branch permissions. There is no `netbox.write_enabled` setting; the token's `write_enabled` is a
   NetBox token property, and the person must create a write-enabled token for a token that applies plans.
3. Format: bare JSON array of `ObjectPermission` objects for `POST /api/users/permissions/`. One permission per
   action set: `TrueUp: view`, `TrueUp: add`, `TrueUp: change`, plus `TrueUp: branch view` and
   `TrueUp: branch add` when the settings call for them. Each lists its object types, `actions`, `enabled: true`,
   `constraints: null`, and a short `description`. Omit `users` and `groups`; the person assigns them after
   import. No constraints: a constrained view hides objects and branches, and following treats a hidden branch as
   deleted and gives back its links; the docs say why. Import with `curl -X POST -H "Authorization: Bearer
   $NETBOX_TOKEN" -H "Content-Type: application/json" --data @trueup-permissions.json
   https://netbox.example.com/api/users/permissions/`. NetBox doesn't enforce unique permission names, so
   importing twice creates duplicates; document that.
4. Never exported: no `delete` on anything; no `change`, `delete`, `merge`, `revert`, `archive`, `sync` or
   `migrate` on `netbox_branching.branch`; no `netbox_changes.*` or `bypass`; no superuser; no `core.view_job`;
   no `core.view_objectchange`; no `users.*`, `extras.*`, `dcim.*` beyond the 11 specs,
   `netbox_branching.branchevent`/`changediff`, or `dcim.porttemplatemapping`; no constraints. Enforced by the
   builder only emitting the allowed types/actions, unit tests asserting the exact set and the absence of every
   forbidden action/type, the coverage test, and the integration test checking the imported permissions.
5. `netbox check`: keep checking the required permissions as today; it already matches the export. Add a hint in
   its help/error messages: "Run 'netbox-trueup-ai permissions export' for the permissions TrueUp needs." Share
   the type derivation so they can't drift. Do not add an extra-permissions check: detecting extras needs
   `users.view_objectpermission`/`users.view_user`/`users.view_group`, which the export doesn't grant, so a
   least-privilege token couldn't run the check; `OPTIONS` can't see delete/merge/bypass or constraints. The docs
   say `netbox check` checks what TrueUp needs, not what else the token may do.
6. CLI: `netbox-trueup-ai permissions export` (group `permissions`, subcommand `export`), no arguments. Loads
   the configuration for `netbox.branching` and `netbox.manage_branches`, but does not require `netbox.url` or
   `netbox.token`, does not connect to NetBox, does not open the database, and does not audit. `--output json`
   prints the bare JSON array (the file NetBox imports); `--output text` (default) prints a summary, the import
   `curl` command, the note to assign users/groups, the write-enabled-token note, and the re-import caveat. Exit
   codes: 0 success, 1 output failure, 2 usage, 3 configuration. No 4/5.
7. Audit: do not audit `permissions export`. It changes nothing TrueUp manages, nothing NetBox holds, and reads
   no source; it doesn't open the database or connect to NetBox. The person importing the file changes NetBox,
   and NetBox's changelog records that.
8. Tests: unit table for every combination of `branching` × `manage_branches` × `protect_main`; exact
   names/actions/object types, `constraints: null`, no users/groups, no forbidden actions/types; JSON shape;
   coverage test against a recording fake NetBox; `netbox check` and export agree on types. Integration on both
   profiles: generate the export, POST it to `/api/users/permissions/` with the superuser token, create a regular
   user, assign the permissions, provision a write-enabled token, run `netbox check` (expect 0, `ok: true`),
   apply a plan in main and in a branch (branching profile, `manage_branches` on and off). One permission fewer:
   missing view -> `netbox check` 4 and `compare` 1; missing add/change -> `netbox check` 5 and `apply` 5;
   missing branch view -> `netbox check` 4 and `netbox branches` 1; missing branch add -> `netbox check` 5 and
   `netbox branches create` 4. Check the imported permissions contain no
   delete/merge/revert/archive/sync/migrate/bypass/netbox_changes/superuser. Mutations in
   `.cache/step25/mutate.py`.
9. Docs and ADRs: ADR 0043: Export the permissions TrueUp's token needs. Update `docs/adr/README.md`,
   `docs/architecture.md` (NetBox client permissions, identity/access/audit, B3), `docs/configuration.md`
   (token and permissions), `docs/usage.md` (new command, import steps, exit codes), `docs/roadmap.md` (step 25
   as built, PR number), `AGENTS.md` (status/layout), and the `internal/netbox` README if it has one.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]).

**How to apply:** follow these in step 25; flag deviations in the PR and `.cache/step25/state.md`. Related:
[[step24-follow-branches-decisions]], [[step21-netbox-writes-decisions]], [[step23-apply-plans-decisions]],
[[design-against-open-source-netbox]].
