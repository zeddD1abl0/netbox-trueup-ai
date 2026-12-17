---
status: accepted
date: 2026-12-16
decision-makers: "@zeddD1abl0"
---

# Export the permissions TrueUp's token needs

## Context and problem

TrueUp's NetBox token should have only the permissions TrueUp needs: view on what it reads, add and change on what it writes, and netbox-branching's view and add where branches are used. A person setting up a token has to work out which object types and actions that is, and keep it in step as TrueUp's specs grow. The questions are:

- What permissions does TrueUp's token need, and how are they derived so a new spec or request can't be missed?
- What file can a person import into NetBox, and how?
- What must the export never grant?
- How do the settings change it, and what does `netbox check` say about it?

NetBox 4.7.2 and netbox-branching 1.2.4, read and probed against the disposable NetBox, settle the facts behind the answers:

- **No UI bulk import for permissions.** `ObjectPermissionListView.actions` is `(AddObject, BulkExport, BulkEdit, BulkRename, BulkDelete)`; there is no `ObjectPermissionBulkImportView`, no `ObjectPermissionImportForm`, and no `bulk_import` URL for `users.objectpermission`. The UI can export permissions as CSV but cannot import them. The REST API `/api/users/permissions/` accepts JSON, one object or an array; `NetBoxModelViewSet.create` sends an array to `BulkCreateModelMixin`, which validates and creates each object in one transaction, rolling the whole batch back if any fails, and answers 201 with the created objects.
- **`ObjectPermission`.** Its fields are `name` (at most 100 characters), `description` (at most 200, blank), `enabled` (default true), `object_types` (M2M to `core.ObjectType`; the API takes `"app.model"` strings), `actions` (an array of strings), `constraints` (JSON, null for none), and `users` and `groups` (M2M; the API takes lists of PKs on write and gives nested objects on read). `ObjectPermissionSerializer` takes those fields; `ValidatedModelSerializer` calls `full_clean`, but `ObjectPermission` has no `clean`, so the API does not validate action names or constraints. `ContentTypeField` does check that each object type exists.
- **Enforcement.** `TokenPermissions` maps `GET`/`HEAD` to `view`, `POST` to `add`, `PUT`/`PATCH` to `change`, `DELETE` to `delete`, and `OPTIONS` to no model permission; unsafe methods also need the token's `write_enabled` on. `ObjectPermissionBackend` grants permissions from enabled `ObjectPermission` rows assigned to the user or their groups; superusers get all permissions implicitly. `EXEMPT_VIEW_PERMISSIONS` (default empty) can exempt view permissions; `EXEMPT_EXCLUDE_MODELS` excludes sensitive models from a wildcard `*` exemption; `DEFAULT_PERMISSIONS` grants every authenticated user some permissions on their own bookmarks, notifications, subscriptions and tokens. TrueUp needs none of those.
- **netbox-branching.** `Branch.Meta.permissions` adds `sync`, `merge`, `migrate`, `revert` and `archive`; the standard CRUD actions are `view`, `add`, `change` and `delete`. `BranchViewSet` is a plain DRF `ModelViewSet`, so it uses `TokenPermissions`: `GET` needs `view_branch`, `POST` needs `add_branch`, `PUT`/`PATCH` need `change_branch`, `DELETE` needs `delete_branch`, and the custom actions need `merge_branch`, `revert_branch`, `archive_branch`, `sync_branch` or `change_branch`. `BranchableModelViewSet` needs only an authenticated user. TrueUp needs only `view_branch` (branching on) and `add_branch` (branching and branch management on).
- **NetBox Changes' bypass** is the `bypass` custom action on `netbox_changes.policy`; superusers get it implicitly. TrueUp doesn't integrate with NetBox Changes and must never export it.
- **Constraints hide objects and branches.** A constrained view permission makes NetBox answer as if the hidden objects or branches didn't exist. Following treats a hidden branch as deleted and gives back its links, and compare sees hidden objects as absent. The export therefore grants view without constraints.
- **`netbox check` checks what TrueUp needs, not what else the token may do.** It already checks read on `readTypes(branching)` (the 11 spec types, plus `netbox_branching.branch` when branching is on), add and change on `writeTypes()` (the 11), and add on `netbox_branching.branch` when branch management is on. Detecting extra permissions would need `users.view_objectpermission`, `users.view_user` and `users.view_group`, which the export doesn't grant, so a least-privilege token couldn't run the check; `OPTIONS` can't see delete, merge or bypass, nor constraints.

## Decision drivers

- A least-privilege token that passes `netbox check` and applies a plan.
- The permissions come from the specs and the settings, not a hand-written list, so a new spec or request can't be missed.
- A file a person can import into stock NetBox 4.7.2, without TrueUp creating or changing permissions itself.
- Never grant delete, merge, revert, archive, sync, migrate, NetBox Changes' bypass, or a superuser.
- The export changes nothing in TrueUp or NetBox, and needs neither the database nor NetBox.

## Considered options

For the file format:

1. A JSON array for `POST /api/users/permissions/`
2. A CSV or YAML file for NetBox's UI bulk import
3. A NetBox custom script or `nbshell` snippet

For the permissions' shape:

1. One `ObjectPermission` per action set (`view`, `add`, `change`, branch view, branch add)
2. One `ObjectPermission` per object type

For the users and groups:

1. None: the person importing assigns the permissions
2. A named user or group from the settings

## Decision

Chosen options: a JSON array for the API, one permission per action set, and no users or groups.

- **What it covers.** From `dcim.Specs()` (the same source as `netbox check`'s `readTypes` and `writeTypes`) and the settings:
  - view on every spec type with an endpoint: `dcim.manufacturer`, `dcim.devicetype`, `dcim.consoleporttemplate`, `dcim.consoleserverporttemplate`, `dcim.powerporttemplate`, `dcim.poweroutlettemplate`, `dcim.interfacetemplate`, `dcim.rearporttemplate`, `dcim.frontporttemplate`, `dcim.modulebaytemplate` and `dcim.devicebaytemplate`;
  - add and change on the same 11 types;
  - view on `netbox_branching.branch` when `netbox.branching` is on;
  - add on `netbox_branching.branch` when `netbox.branching` and `netbox.manage_branches` are on.
  `dcim.porttemplatemapping` has no endpoint and is nested in the front port template, so it needs no permission of its own. The builder is `netbox.Permissions(types, branching, manageBranches)` in `internal/netbox`; `cmd` passes the spec types.
- **Settings.** `netbox.branching` off: view, add and change on the 11 types, and no branch permissions. `netbox.branching` on, `netbox.manage_branches` off: plus branch view. `netbox.branching` on, `netbox.manage_branches` on: plus branch add. `netbox.protect_main` does not change the export: it only changes whether runs target main or a branch. `netbox.manage_branches` on with `netbox.branching` off is a configuration warning and adds no branch permissions. There is no `netbox.write_enabled` setting: `write_enabled` is a property of the NetBox token, and the person must create a write-enabled token for a token that applies plans.
- **The format.** A bare JSON array of `ObjectPermission` objects, exactly what `POST /api/users/permissions/` takes. One permission per action set: `TrueUp: view`, `TrueUp: add`, `TrueUp: change`, plus `TrueUp: branch view` and `TrueUp: branch add` when the settings call for them. Each has `enabled: true`, its `object_types`, its `actions`, `constraints: null`, and a short `description`. It names no `users` or `groups`: the person importing assigns the permissions to the service account's user or group. It has no constraints: a constrained view hides objects and branches, and following treats a hidden branch as deleted and gives back its links. The JSON is imported with `curl -X POST -H "Authorization: Bearer $NETBOX_TOKEN" -H "Content-Type: application/json" --data @trueup-permissions.json https://netbox.example.com/api/users/permissions/`. NetBox doesn't enforce unique permission names, so importing twice creates duplicates; the docs say to import once, or delete the old TrueUp permissions first.
- **Never.** No `delete` on anything; no `change`, `delete`, `merge`, `revert`, `archive`, `sync` or `migrate` on `netbox_branching.branch`; no `netbox_changes.*` or `bypass`; no superuser; no `core.view_job`; no `core.view_objectchange`; no `users.*`, `extras.*`, `dcim.*` beyond the 11 specs, `netbox_branching.branchevent` or `netbox_branching.changediff`; no constraints. The builder only emits the allowed types and actions, and tests assert the exact set and the absence of every forbidden action and type.
- **`netbox check`.** It keeps checking the required permissions as it does today, and shares the type derivation with the export so they can't drift. Its help and text output point to `permissions export`. It does not check for extra permissions: that would need `users.*` permissions the export doesn't grant, and `OPTIONS` can't see delete, merge, bypass or constraints. The docs say it checks what TrueUp needs, not what else the token may do.
- **The command.** `netbox-trueup-ai permissions export`, with no arguments. It loads the configuration for `netbox.branching` and `netbox.manage_branches`, but does not require `netbox.url` or `netbox.token`, does not connect to NetBox, does not open the database, and is not audited. `--output json` prints the bare JSON array, the file NetBox imports; `--output text` (the default) prints a summary, the import command, and the notes about users, constraints, the write-enabled token and re-importing. It exits 0 on success, 1 when writing output fails, 2 for a usage error, and 3 for a configuration error.
- **Tests.** Unit tests cover every combination of `branching`, `manage_branches` and `protect_main`, the exact JSON, and the absence of forbidden actions and types. A coverage test records every request the client makes and fails if a path or method isn't covered by the export or is a known no-permission path (`/api/status/`, `/api/authentication-check/`, `/api/plugins/branching/branchable-models/`). Integration tests on both profiles import the export, give a regular user only those permissions, check that its write-enabled token passes `netbox check` and applies a plan in main and in a branch, and check that a token with one permission fewer fails where it should.

### Consequences

- Good, because a person can set up a least-privilege token from a file derived from the specs and settings, without working out the object types and actions by hand.
- Good, because the export is offline: it needs neither the database nor NetBox, and changes nothing.
- Good, because the coverage test fails when the client calls an endpoint the export doesn't cover, and the shared type derivation keeps `netbox check` and the export in step.
- Good, because the export never grants delete, merge, revert, archive, sync, migrate, NetBox Changes' bypass, or a superuser.
- Bad, because NetBox 4.7.2 has no UI bulk import for ObjectPermissions, so the file is imported through the API, not the UI.
- Bad, because NetBox doesn't enforce unique permission names, so importing twice creates duplicates.
- Bad, because the export can't set the token's `write_enabled`; the person must create a write-enabled token for a token that applies plans.
- Bad, because `netbox check` doesn't detect extra permissions or constraints; a token with more than it needs, or with constrained permissions, passes the check for what TrueUp needs.
- Bad, because a new client endpoint needs the export updated; the coverage test catches it, but the export must be changed with it.

## Pros and cons of the options

### A JSON array for the API

- Good, because it is the only stock NetBox 4.7.2 import path for ObjectPermissions, and the API creates the whole array atomically.
- Good, because the file is exactly what the API takes, with no conversion.
- Bad, because it is imported with a command, not the UI's import page.

### A CSV or YAML file for the UI bulk import

- Bad, because NetBox 4.7.2 has no UI bulk import for ObjectPermissions; the file can't be imported that way.

### A NetBox custom script or `nbshell` snippet

- Bad, because it runs code in NetBox, needs a script or shell access, and is more than a file NetBox imports.

### One permission per action set

- Good, because it is three to five permissions, easy to read, assign and replace.
- Good, because it matches `netbox check`'s READ, ADD and CHANGE columns.
- Bad, because a person can't grant one type's view without another's; the export is for TrueUp's token as a whole.

### One permission per object type

- Good, because it is more granular.
- Bad, because it is 11 to 13 permissions to read, assign and replace.

### No users or groups

- Good, because TrueUp doesn't know NetBox user or group IDs, and the person importing chooses who gets the permissions.
- Bad, because the person must assign the permissions after importing them.

### A named user or group from the settings

- Bad, because it needs a new setting and a NetBox lookup, and the export would name a user or group that may not exist in the NetBox it is imported into.

## More information

- [docs/configuration.md](../configuration.md#connecting-to-netbox), the token and the permissions export.
- [docs/usage.md](../usage.md#export-the-permissions-trueups-token-needs), the command and how to import the file.
- [docs/architecture.md](../architecture.md#netbox-client), the client's permissions.
- [ADR 0039](0039-write-to-netbox-once.md), the `OPTIONS` checks of what the token may add and change; [ADR 0042](0042-follow-a-runs-branch-and-create-branches.md), following branches and creating them.
- NetBox 4.7.2: `users/models/permissions.py` (`ObjectPermission`), `users/api/serializers_/permissions.py` (`ObjectPermissionSerializer`), `users/api/views.py` (`ObjectPermissionViewSet`), `users/views.py` (`ObjectPermissionListView` actions, no bulk import), `users/forms/bulk_import.py` (no `ObjectPermissionImportForm`), `netbox/api/viewsets/__init__.py` (`NetBoxModelViewSet.create`), `netbox/api/viewsets/mixins.py` (`BulkCreateModelMixin`), `netbox/api/authentication.py` (`TokenPermissions`), `netbox/authentication/__init__.py` (`ObjectPermissionBackend`), `utilities/permissions.py` (`permission_is_exempt`), `netbox/settings.py` (`EXEMPT_VIEW_PERMISSIONS`, `EXEMPT_EXCLUDE_MODELS`, `DEFAULT_PERMISSIONS`), `netbox/api/fields.py` (`ContentTypeField`, `SerializedPKRelatedField`).
- netbox-branching 1.2.4: `netbox_branching/models/branches.py` (`Branch.Meta.permissions`), `netbox_branching/api/views.py` (`BranchViewSet`, `BranchableModelViewSet`).
- netbox-changes: the `bypass` custom action on `Policy` (`netbox_changes.policy`), which superusers get implicitly.
