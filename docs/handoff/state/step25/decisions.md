# Step 25 decisions: `feat(netbox): export the permissions TrueUp's token needs`

Draft for the maintainer, 2026-12-16. No code written yet.

## PR #55 state

PR #55 is merged as `36b2eef`; all checks green. Local `main` fast-forwarded to `36b2eef`; branch `feat/export-permissions` created from it.

## Maintainer's confirmation (2026-12-16)

The maintainer accepted the decisions as drafted, with one confirmation: the command only provides a set of permissions TrueUp needs, as a simple file a person imports into NetBox; TrueUp does not define or create permissions itself. The idea is that a person who wants the minimum permissions can import the file to set up the permissions around a TrueUp token.

**Finding:** NetBox 4.7.2 has no UI bulk import for `ObjectPermission`. `ObjectPermissionListView.actions` is `(AddObject, BulkExport, BulkEdit, BulkRename, BulkDelete)`; `users/views.py` has no `ObjectPermissionBulkImportView`; `users/forms/bulk_import.py` has no `ObjectPermissionImportForm`; `users/urls.py` registers no `bulk_import` path for `objectpermission`. The UI can export permissions (CSV) but not import them. The REST API `/api/users/permissions/` accepts JSON (one object or an array, bulk create, atomic). So a CSV/YAML file cannot be imported through NetBox 4.7.2's UI for ObjectPermissions; the only stock import path is the API URL with JSON.

**Answer (2026-12-16):** use the API JSON file: `permissions export -o json` produces a JSON array to POST to `/api/users/permissions/` (the only stock NetBox 4.7.2 import path). Decisions 1-9 accepted as drafted.

## Findings from NetBox 4.7.2 and netbox-branching 1.2.4

### ObjectPermission

`users/models/permissions.py`:

- `name` (CharField, max 100), `description` (CharField, max 200, blank), `enabled` (Boolean, default true).
- `object_types` (M2M to `core.ObjectType`; the API takes `"app.model"` strings, e.g. `dcim.manufacturer`, `netbox_branching.branch`).
- `actions` (ArrayField of strings; `view`, `add`, `change`, `delete`, plus custom actions).
- `constraints` (JSONField, blank/null; null means no constraints).
- `users` and `groups` (M2M; the API takes lists of PKs on write, nested objects on read).

`users/api/serializers_/permissions.py`: `ObjectPermissionSerializer` exposes `name`, `description`, `enabled`, `object_types`, `actions`, `constraints`, `groups`, `users`. `users`/`groups` are `SerializedPKRelatedField(nested=True, required=False, many=True)`: writes take PKs, reads give nested objects. `object_types` is `ContentTypeField(many=True)`: writes take `"app.model"` strings. `ValidatedModelSerializer` calls `full_clean` on the model; `ObjectPermission` has no `clean`, so the API does not validate action names or constraints. `ContentTypeField` does validate that each object type exists.

`users/api/views.py`: `ObjectPermissionViewSet` is a `NetBoxModelViewSet`. `NetBoxModelViewSet.create` accepts a JSON array and calls `bulk_create` (`BulkCreateModelMixin`), which validates and creates each object in one transaction, rolling the whole batch back if any fails, and returns 201 with the created objects. A single object POST also works.

`users/views.py`: `ObjectPermissionListView.actions = (AddObject, BulkExport, BulkEdit, BulkRename, BulkDelete)`. There is **no BulkImport** for ObjectPermissions. `users/forms/bulk_import.py` has `GroupImportForm`, `OwnerGroupImportForm`, `OwnerImportForm`, `TokenImportForm`, `UserImportForm` — no `ObjectPermissionImportForm`. So NetBox 4.7.2 has **no UI bulk import** for permissions; the UI can export them (CSV) but not import them. The REST API is the only import path.

### Permissions enforcement

`netbox/api/authentication.py` `TokenPermissions`:

- `GET`/`HEAD` -> `view_<model>`; `POST` -> `add_<model>`; `PUT`/`PATCH` -> `change_<model>`; `DELETE` -> `delete_<model>`; `OPTIONS` -> none.
- Unsafe methods also require the token's `write_enabled` to be on.
- `OPTIONS` on a list endpoint needs only an authenticated user; its `actions` list `POST`/`PUT` only if the token may add/change and `write_enabled` is on.

`netbox/authentication/__init__.py` `ObjectPermissionBackend`:

- Grants permissions from enabled `ObjectPermission` rows assigned to the user or their groups.
- Superusers get all permissions implicitly.
- `EXEMPT_VIEW_PERMISSIONS` can exempt view permissions (`permission_is_exempt` in `utilities/permissions.py`); default is `[]`.
- `EXEMPT_EXCLUDE_MODELS` excludes `extras.configrevision`, `users.group`, `users.objectpermission`, `users.token`, `users.user` from a wildcard `*` exemption.
- `DEFAULT_PERMISSIONS` grants every authenticated user some permissions on their own bookmarks, notifications, subscriptions and tokens (with `$user` constraints). TrueUp doesn't need these.

### netbox-branching 1.2.4

`netbox_branching/models/branches.py` `Branch.Meta.permissions` adds `sync`, `merge`, `migrate`, `revert`, `archive`; standard CRUD actions are `view`, `add`, `change`, `delete`.

`netbox_branching/api/views.py` `BranchViewSet` is a plain DRF `ModelViewSet` (not `NetBoxModelViewSet`), so it uses NetBox's default `TokenPermissions`:

- `GET` list/retrieve -> `netbox_branching.view_branch`.
- `POST` create -> `netbox_branching.add_branch`.
- `PUT`/`PATCH` -> `netbox_branching.change_branch`.
- `DELETE` -> `netbox_branching.delete_branch`.
- `merge/` -> `merge_branch`; `revert/` -> `revert_branch`; `archive/` -> `archive_branch`; `sync/` -> `sync_branch`; `recover/` -> `change_branch`.
- `BranchableModelViewSet` has `permission_classes = [IsAuthenticatedOrLoginNotRequired]`, so `/api/plugins/branching/branchable-models/` needs no model permission.

TrueUp only needs `view_branch` (branching on) and `add_branch` (branching + branch management on). It never needs `change_branch`, `delete_branch`, `merge_branch`, `revert_branch`, `archive_branch`, `sync_branch` or `migrate_branch`.

### NetBox Changes bypass

The `netbox-changes` skill: the bypass permission is the `bypass` custom action on the `Policy` object (`netbox_changes.policy`), internally `bypass_policy`. Superusers get it implicitly. TrueUp doesn't integrate with NetBox Changes and must never export it.

### What TrueUp's client calls

- `Connect`: `GET /api/status/`, `GET /api/authentication-check/` — authenticated user only, no model permission.
- `netbox check`: `GET` list on `readTypes(branching)` (11 spec types + `netbox_branching.branch` when branching on); `OPTIONS` on `writeTypes()` (11 spec types); with `manage_branches`, `OPTIONS` on `netbox_branching.branch` in main.
- `compare`, `import`, `follow`, `plan`: `GET` listings on the 11 spec types; `ListByID` on any spec type; with branching on, `GET` branches list and `GET` branch by ID; `GET /api/plugins/branching/branchable-models/` when binding to a branch (no model permission).
- `apply`: reads the same; writes `POST`/`PATCH` on the 11 spec types; reads `ListByID`/`List` for settling and link operations; reads branch by ID; reads `branchable-models` in a branch.
- `netbox branches`: `GET` branches list; `GET` branch by ID; `ListByID` on spec types for following.
- `netbox branches create`: `GET` branches list; `GET` branch by ID; `POST /api/plugins/branching/branches/`; `ListByID` on spec types for following.
- `netbox check` with `--branch`: `GET` branch by name; `GET`/`OPTIONS` through the branch; `GET branchable-models`.

The 11 spec types with endpoints: `dcim.manufacturer`, `dcim.devicetype`, `dcim.consoleporttemplate`, `dcim.consoleserverporttemplate`, `dcim.powerporttemplate`, `dcim.poweroutlettemplate`, `dcim.interfacetemplate`, `dcim.rearporttemplate`, `dcim.frontporttemplate`, `dcim.modulebaytemplate`, `dcim.devicebaytemplate`. `dcim.porttemplatemapping` has no endpoint and is nested in the front port template; NetBox checks permission on the front port template view, not the nested model.

### Settings

- `netbox.branching`: off by default. On: TrueUp reads branches (view branch).
- `netbox.manage_branches`: off by default. On with branching: TrueUp creates branches (add branch).
- `netbox.protect_main`: on by default. Only changes targets (main vs branch); does not change the permissions.
- There is **no `netbox.write_enabled` setting** in TrueUp. `write_enabled` is a property of the NetBox token. The export cannot set it; the person must create a write-enabled token for a token that applies plans. A read-only token can read but `netbox check` exits 5 for the missing write rights.

## Decisions to put to the maintainer

### 1. What the export covers, and how it's derived from the specs and the client

**Recommendation:** derive the permission set from `dcim.Specs()` (the same source as `netbox check`'s `readTypes`/`writeTypes`) and the settings, not a hand-written list:

- **View** on every spec type with an endpoint (the 11 types above).
- **Add** and **change** on every spec type with an endpoint (the same 11).
- **View** on `netbox_branching.branch` when `netbox.branching` is on.
- **Add** on `netbox_branching.branch` when `netbox.branching` and `netbox.manage_branches` are on.
- No other object types or actions.

Put the builder in `internal/netbox` (e.g. `Permissions(types []ObjectType, branching, manageBranches bool) []ObjectPermission`), taking the spec types from `cmd` (which already derives them from `dcim.Specs()`). `netbox check` and `permissions export` share the same type derivation, so a new spec appears in both. Add a coverage test that records every request path/method the client makes (through a fake NetBox or a test hook) and fails if a path isn't covered by the export or is a known no-permission path (`/api/status/`, `/api/authentication-check/`, `/api/plugins/branching/branchable-models/`). Also test that the export's object types are exactly the specs' endpoints plus branch when branching on.

**Alternative:** a new `internal/permissions` package that imports `model` and `netbox`. I prefer `internal/netbox` to avoid a new package and keep the dependency rule (`netbox` doesn't import `model`; `cmd` passes the types).

### 2. How the settings change it

**Recommendation:**

| Settings | Permissions |
| --- | --- |
| `branching` off (whatever `manage_branches`/`protect_main`) | view, add, change on the 11 spec types. No branch permissions. |
| `branching` on, `manage_branches` off | the above + view on `netbox_branching.branch`. |
| `branching` on, `manage_branches` on | the above + add on `netbox_branching.branch`. |

- `netbox.protect_main` does **not** change the export: it only changes whether runs target main or a branch; the model-level permissions are the same.
- `netbox.manage_branches` on with `netbox.branching` off is a configuration warning and has no effect; the export omits branch permissions.
- There is no `netbox.write_enabled` setting. The export always includes add/change on what TrueUp writes. A read-only deployment can use the same file and ignore add/change, or we can add a `--read-only` flag later; I recommend one export for the full token TrueUp needs, as the roadmap says.
- The docs should say the token must be created with `write_enabled` on for a token that applies plans; the export cannot set it.

**Alternative:** a `--read-only` flag that omits add/change. Not in the roadmap; I'd leave it out unless you want it.

### 3. The format, and how a person imports it

**Recommendation:** a **bare JSON array** of `ObjectPermission` objects, exactly what `POST /api/users/permissions/` accepts (bulk create, atomic). NetBox 4.7.2 has no UI bulk import for ObjectPermissions, so the API is the import path. Example:

```json
[
  {
    "name": "TrueUp: view",
    "description": "Generated by NetBox TrueUp AI: view on the object types TrueUp reads",
    "enabled": true,
    "object_types": ["dcim.manufacturer", "dcim.devicetype", "..."],
    "actions": ["view"],
    "constraints": null
  },
  {
    "name": "TrueUp: add",
    "description": "Generated by NetBox TrueUp AI: add on the object types TrueUp writes",
    "enabled": true,
    "object_types": ["dcim.manufacturer", "dcim.devicetype", "..."],
    "actions": ["add"],
    "constraints": null
  },
  {
    "name": "TrueUp: change",
    "description": "Generated by NetBox TrueUp AI: change on the object types TrueUp writes",
    "enabled": true,
    "object_types": ["dcim.manufacturer", "dcim.devicetype", "..."],
    "actions": ["change"],
    "constraints": null
  }
]
```

When branching is on, add:

```json
  {
    "name": "TrueUp: branch view",
    "description": "Generated by NetBox TrueUp AI: view on netbox_branching.branch, to find and follow branches",
    "enabled": true,
    "object_types": ["netbox_branching.branch"],
    "actions": ["view"],
    "constraints": null
  }
```

When branch management is on, add:

```json
  {
    "name": "TrueUp: branch add",
    "description": "Generated by NetBox TrueUp AI: add on netbox_branching.branch, to create branches",
    "enabled": true,
    "object_types": ["netbox_branching.branch"],
    "actions": ["add"],
    "constraints": null
  }
```

- **One permission per action set** (`view`, `add`, `change`, branch view, branch add), not per type. The object types are listed in each permission. This is 3 to 5 permissions, easy to read and assign.
- **No `users` or `groups`**: omit them (or empty arrays). The person importing assigns the permissions to the service account's user or group in NetBox. TrueUp doesn't know NetBox user/group IDs and shouldn't guess.
- **No constraints**: `"constraints": null`. The docs must say why: a constrained view permission hides objects and branches from TrueUp; following treats a hidden branch as deleted and gives back its links, and compare sees hidden objects as absent. The export grants unconstrained view on what TrueUp reads. Add/change are also unconstrained.
- **No `id`, `url`, `display`** (read-only).
- **`enabled: true`** explicitly.
- **Import:** `netbox-trueup-ai permissions export -o json > trueup-permissions.json`, then `curl -X POST -H "Authorization: Bearer $NETBOX_TOKEN" -H "Content-Type: application/json" --data @trueup-permissions.json https://netbox.example.com/api/users/permissions/`. The importing token needs `users.add_objectpermission` (a superuser or an administrator has it). The text output should show this command.
- **Re-import caveat:** NetBox doesn't enforce unique permission names, so importing twice creates duplicates. The docs should say to import once, or delete the old TrueUp permissions first. (A future step could make it idempotent; not this one.)

**Alternative:** one permission per type (11+ permissions). More granular, but more objects to manage and assign. I recommend per action set.

### 4. What is never exported, and how that's enforced

**Recommendation:** never export:

- `delete` on any object type.
- `netbox_branching.branch` actions `change`, `delete`, `merge`, `revert`, `archive`, `sync`, `migrate`.
- Any `netbox_changes.*` object type, or the `bypass` action on `netbox_changes.policy`.
- Any superuser user or token; the export contains only `ObjectPermission` objects, no users/tokens.
- `core.view_job` (TrueUp doesn't read jobs; step 24 declined reading the provision job error).
- `core.view_objectchange` (TrueUp doesn't read the changelog; NetBox 4.7.2's changelog API 500s on port mapping changes).
- `users.*`, `extras.*`, `dcim.*` beyond the 11 spec types, `netbox_branching.branchevent`, `netbox_branching.changediff`.
- `dcim.porttemplatemapping` (no endpoint; nested in the front port template).
- Constraints (see decision 3).

**Enforcement:** the builder only emits the allowed object types and actions; it has no code path for `delete`, `merge`, `revert`, `archive`, `sync`, `migrate`, `bypass`, `netbox_changes`, `core.job`, `core.objectchange`, `users.*`, `extras.*`, or `dcim.porttemplatemapping`. Unit tests assert the exact set for every settings combination and assert the absence of every forbidden action/type. The coverage test asserts every client endpoint is covered by the export or is a known no-permission path. The integration test imports the export and checks the resulting permissions' actions and object types.

### 5. `netbox check` and the export

**Recommendation:** keep `netbox check` checking the required permissions as it does today; it already checks the same set as the export:

- read on `readTypes(branching)` (11 + branch when branching on),
- add/change on `writeTypes()` (11),
- add on branch when `manage_branches` is on.

Add a hint in its help and error messages: "Run 'netbox-trueup-ai permissions export' for the permissions TrueUp needs." Share the type derivation with the export so they can't drift.

**Do not** add an extra-permissions check. To see whether the token has more than it needs, `netbox check` would have to read the user's `ObjectPermission` rows (and groups, and whether the user is a superuser), which needs `users.view_objectpermission`, `users.view_user` and `users.view_group` — permissions the export doesn't grant. A least-privilege token couldn't run the check. `OPTIONS` can't see delete/merge/bypass or constraints. So `netbox check` says nothing about extra permissions; the docs say it checks what TrueUp needs, not what else the token may do. If you want an extra-permissions warning, it would need a different mechanism (e.g. a separate admin-only command), not this step.

**Alternative:** add a `--strict` check that reads `users.*` permissions when the token has them. I recommend against it for the chicken-and-egg reason.

### 6. CLI: command, output and exit codes

**Recommendation:**

- Command: `netbox-trueup-ai permissions export` (group `permissions`, subcommand `export`), as ADR 0018 names it. No arguments.
- It loads the configuration (for `netbox.branching` and `netbox.manage_branches`), but does **not** require `netbox.url` or `netbox.token`, does not connect to NetBox, does not open the database, and does not audit. (A broken config, including a missing `netbox.token_file` if set, is still exit 3, because the config loader reads all settings.)
- Output:
  - `--output json` (`-o json`): the bare JSON array, exactly the file NetBox imports. The person redirects it: `netbox-trueup-ai permissions export -o json > trueup-permissions.json`.
  - `--output text` (default): a human-readable summary: the settings used, the permissions (name, actions, object types), the import `curl` command, the note to assign users/groups, the note to use a write-enabled token, and the re-import caveat.
- Exit codes (ADR 0018): 0 success; 1 the command failed (e.g. writing output failed); 2 usage error (an argument was given, unknown flag); 3 configuration error. No 4/5 outcomes.
- The `permissions` group run alone prints its help.

**Alternative:** a `--file PATH` flag that writes the file and prints a summary. I recommend stdout with `-o json`; it follows ADR 0018 and needs no new flag.

### 7. Audit

**Recommendation:** do **not** audit `permissions export`. ADR 0034 audits actions that change what TrueUp manages, what NetBox holds, or what sources it reads. Exporting changes nothing: it reads the specs and settings and prints a file. It doesn't open the database or connect to NetBox. The person importing the file into NetBox changes NetBox, and NetBox's own changelog records that. No audit event, no actor lookup, no database.

### 8. Tests, including the least-privilege integration test

**Recommendation:**

- **Unit:**
  - Table-driven export tests for every combination of `branching` (off/on) × `manage_branches` (off/on) × `protect_main` (off/on): exact permission names, actions, object types, `constraints: null`, no `users`/`groups`, no forbidden actions/types. `protect_main` doesn't change the export. `manage_branches` on with `branching` off adds no branch permissions.
  - JSON shape test: the output unmarshals into the expected array and has the fields NetBox's `ObjectPermissionSerializer` accepts.
  - Coverage test: a fake NetBox records every request path/method made by the client/commands; every path is covered by the export or is a known no-permission path (`/api/status/`, `/api/authentication-check/`, `/api/plugins/branching/branchable-models/`). A new client endpoint not in the export fails the test.
  - `netbox check` and the export share the type derivation; a test asserts they agree for each settings combination.
- **Integration against the disposable NetBox, both profiles:**
  - **Least-privilege test:** generate the export for the profile's settings; POST the JSON array to `/api/users/permissions/` with the superuser token (proves the format is importable); create a regular user; assign the imported permissions to that user (or a group); provision a write-enabled token for that user; run `netbox check` and expect exit 0, `ok: true`, `readable: true`, `writable: true`; apply a plan in main (stock, or branching with `protect_main` off) and in a branch (branching profile, with `manage_branches` on and off). The token should succeed.
  - **One permission fewer:** remove one permission and check the failure where it should happen:
    - missing view on a type: `netbox check` exits 4; `compare` fails with 1;
    - missing add on a type: `netbox check` exits 5; `apply` fails with 5 when creating that type;
    - missing change on a type: `netbox check` exits 5; `apply` fails with 5 when updating that type;
    - missing view on branch (branching profile): `netbox check` exits 4; `netbox branches` fails with 1; following warns;
    - missing add on branch (branching profile, `manage_branches` on): `netbox check` exits 5; `netbox branches create` fails with 4.
  - **Never:** check the imported permissions contain no `delete`, no `merge`/`revert`/`archive`/`sync`/`migrate`, no `bypass`, no `netbox_changes.*`, no superuser.
  - **Both profiles:** stock and branching; on branching, test `manage_branches` on and off. On stock, test branching off (and `manage_branches` on with branching off, to check the warning and no branch permissions).
- **Mutations:** break the export builder (add `delete`, add `netbox_changes`, add branch add when `manage_branches` off, omit branch view when branching on, add constraints, add users/groups, wrong action names, omit a spec type, include `dcim.porttemplatemapping`), the coverage test, and `netbox check`'s shared derivation. Keep them in `.cache/step25/mutate.py`.

### 9. Docs and ADRs: does this need ADR 0043?

**Recommendation:** **yes, ADR 0043: Export the permissions TrueUp's token needs.** It records the significant decisions: the JSON array for the API (no UI bulk import), one permission per action set, no users/groups, no constraints, the settings that change the export, never delete/merge/revert/archive/sync/migrate/bypass/superuser, `netbox check` checks required permissions only, no audit, offline command, derivation from specs and the coverage test. Update `docs/adr/README.md`, `docs/architecture.md` (NetBox client permissions, identity/access/audit, B3), `docs/configuration.md` (the token section and a permissions section), `docs/usage.md` (the new command, import steps, exit codes), `docs/roadmap.md` (step 25 as built, PR number), `AGENTS.md` (status and layout if a new package is added), and the `internal/netbox` README if it has one.

## Sources followed

- NetBox 4.7.2: `users/models/permissions.py` (`ObjectPermission`), `users/api/serializers_/permissions.py` (`ObjectPermissionSerializer`), `users/api/views.py` (`ObjectPermissionViewSet`), `users/views.py` (`ObjectPermissionListView` actions, no bulk import), `users/forms/bulk_import.py` (no `ObjectPermissionImportForm`), `netbox/api/viewsets/__init__.py` (`NetBoxModelViewSet.create`), `netbox/api/viewsets/mixins.py` (`BulkCreateModelMixin`), `netbox/api/authentication.py` (`TokenPermissions`), `netbox/authentication/__init__.py` (`ObjectPermissionBackend`), `utilities/permissions.py` (`permission_is_exempt`), `netbox/settings.py` (`EXEMPT_VIEW_PERMISSIONS`, `EXEMPT_EXCLUDE_MODELS`, `DEFAULT_PERMISSIONS`), `netbox/api/fields.py` (`ContentTypeField`, `SerializedPKRelatedField`), `core/models/object_types.py` (`ObjectType`).
- netbox-branching 1.2.4: `netbox_branching/models/branches.py` (`Branch.Meta.permissions`), `netbox_branching/api/views.py` (`BranchViewSet`, `BranchableModelViewSet`).
- netbox-changes skill: `bypass` custom action on `Policy` (`netbox_changes.policy`), superusers get it implicitly.
- TrueUp code: `internal/netbox` (`client.go`, `request.go`, `list.go`, `write.go`, `branch.go`, `types.go`), `internal/model/dcim` (specs), `cmd/netbox-trueup-ai/netbox.go` (`readTypes`, `writeTypes`, `checkNetBox`), `cmd/netbox-trueup-ai/following.go`, `branches.go`, `branch_create.go`, `internal/apply/apply.go`, `settle.go`, `internal/netboxtest/seed.go`, `token.go`.
