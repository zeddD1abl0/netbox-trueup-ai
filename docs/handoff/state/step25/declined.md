# Step 25 declined items

Items considered and declined, with the reason. Review rounds re-raise these;
give the reason once in the PR and don't re-litigate them.

- **A `netbox check` check for extra permissions or constraints.** Detecting
  extras needs `users.view_objectpermission`, `users.view_user` and
  `users.view_group`, which the export doesn't grant, so a least-privilege
  token couldn't run the check; `OPTIONS` can't see delete, merge, bypass or
  constraints. `netbox check` checks what TrueUp needs, not what else the token
  may do (decision 5, 2026-12-16).
- **Constraints in the export.** A constrained view hides objects and branches
  from TrueUp; following treats a hidden branch as deleted and gives back its
  links. The export grants view without constraints (decision 3, 2026-12-16).
- **Users or groups in the export.** TrueUp doesn't know NetBox user or group
  IDs, and the person importing chooses who gets the permissions (decision 3,
  2026-12-16).
- **A `netbox.write_enabled` setting.** `write_enabled` is a property of the
  NetBox token, not a TrueUp setting; the person creates a write-enabled token
  for a token that applies plans (decision 2, 2026-12-16).
- **`core.view_job`.** `create`'s failed provision doesn't read the job's
  error, since that needs `core.view_job`; don't add it to the export for that
  alone (step 24 finding, 2026-12-16).
- **`core.view_objectchange`.** TrueUp doesn't read NetBox's changelog, so it
  needs no view on it (step 24 finding, 2026-12-16).
- **`delete_branch`, `merge_branch`, `revert_branch`, `archive_branch`,
  `sync_branch`, `migrate_branch`, `change_branch`.** TrueUp never deletes,
  merges, reverts, archives, syncs or migrates a branch, and never changes one
  (decision 4, 2026-12-16).
- **NetBox Changes' `bypass`.** TrueUp doesn't integrate with NetBox Changes
  and must never export it (decision 4, 2026-12-16).
- **`dcim.porttemplatemapping`.** It has no endpoint and is nested in the front
  port template, so it needs no permission of its own (decision 1, 2026-12-16).
- **`netbox_branching.branchevent` and `netbox_branching.changediff`.** TrueUp
  doesn't read them (decision 4, 2026-12-16).
- **`users.*`, `extras.*`, and `dcim.*` beyond the 11 specs.** TrueUp doesn't
  read or write them (decision 4, 2026-12-16).
- **Auditing `permissions export`.** It changes nothing TrueUp manages, nothing
  NetBox holds, and reads no source; it doesn't open the database or connect to
  NetBox (decision 7, 2026-12-16).
- **A CSV or YAML file for NetBox's UI bulk import.** NetBox 4.7.2 has no UI
  bulk import for `ObjectPermission`; the API is the only stock import path
  (decision 3, 2026-12-16).
- **A NetBox custom script or `nbshell` snippet.** It runs code in NetBox,
  needs a script or shell access, and is more than a file NetBox imports
  (decision 3, 2026-12-16).
- **One permission per object type.** It is 11 to 13 permissions to read,
  assign and replace; one per action set is three to five (decision 3,
  2026-12-16).
- **A named user or group from the settings.** It needs a new setting and a
  NetBox lookup, and the export would name a user or group that may not exist
  in the NetBox it is imported into (decision 3, 2026-12-16).
