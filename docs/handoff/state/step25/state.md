# Step 25 state: `feat(netbox): export the permissions TrueUp's token needs`

## 2026-12-16

- PR #55 merged as `36b2eef`; all checks green. Local `main` fast-forwarded to `36b2eef`; branch `feat/export-permissions` created from it.
- Read: ADRs 0016, 0018, 0033, 0034, 0036, 0039, 0041, 0042; architecture (NetBox client, branches, linking/planning/applying, identity/access/audit, B3); configuration (netbox settings, token, branches); roadmap step 25; code: `internal/netbox` (client, request, list, write, branch, types), `internal/model/dcim` specs, `cmd/netbox-trueup-ai/netbox.go`, `following.go`, `branches.go`, `branch_create.go`, `internal/apply/apply.go`, `settle.go`, `internal/netboxtest/seed.go`, `token.go`; NetBox 4.7.2 `ObjectPermission`, serializer, viewset, views, bulk import forms, `TokenPermissions`, `ObjectPermissionBackend`, `EXEMPT_VIEW_PERMISSIONS`, `EXEMPT_EXCLUDE_MODELS`, `DEFAULT_PERMISSIONS`, `ContentTypeField`, `SerializedPKRelatedField`, `BulkCreateModelMixin`; netbox-branching 1.2.4 `Branch.Meta.permissions`, `BranchViewSet`, `BranchableModelViewSet`; netbox-labs skills `netbox-branching`, `netbox-changes`, `netbox-api-integration`, `netbox-administration`; memory notes `m2-plan-decisions`, `design-against-open-source-netbox`, `step21-netbox-writes-decisions`, `step23-apply-plans-decisions`, `step24-follow-branches-decisions`, `agent-environment-gotchas`.
- Findings: NetBox 4.7.2 has no UI bulk import for ObjectPermissions; the API `/api/users/permissions/` accepts a JSON array (bulk create, atomic). `ObjectPermission` fields: name, description, enabled, object_types (`app.model` strings), actions, constraints (null = none), users/groups (PKs on write). `TokenPermissions`: GET/HEAD view, POST add, PUT/PATCH change, DELETE delete; unsafe methods need token `write_enabled`. netbox-branching: `view_branch`, `add_branch`, `change_branch`, `delete_branch`, `merge_branch`, `revert_branch`, `archive_branch`, `sync_branch`, `migrate_branch`; TrueUp needs only view (branching on) and add (branching + manage_branches on). NetBox Changes bypass is the `bypass` action on `netbox_changes.policy`. No `netbox.write_enabled` setting in TrueUp; it's the token's `write_enabled`.
- Decisions 1-9 drafted in `.cache/step25/decisions.md`; put to the maintainer. No code yet.

## 2026-12-17

- Maintainer accepted decisions 1-9 (2026-12-16). Built on `feat/export-permissions`:
  - 17556f7 `feat(netbox): export the permissions TrueUp's token needs` (builder, command, `netbox check` hint, unit tests);
  - 26e858a `test(netbox): check the permissions export against NetBox` (integration tests);
  - 7843604 `docs(netbox): document the permissions export` (ADR 0043, architecture, configuration, usage, AGENTS.md);
  - 24d1bba `test(netbox): cover the permissions export's edge cases` (slice independence, default URL, hint only when not OK);
  - bdaae6d `test(netboxtest): raise PostgreSQL max_connections for tests` (200, for the branching profile's parallel tests).
- `make check` passed on 24d1bba-dirty (before bdaae6d) and again after bdaae6d.
- Mutations: all 29 killed (`.cache/step25/mutations.log`); the three survivors from the first run (p-clone, c-url, n-hint-always) were killed by 24d1bba.
- Integration: the first full branching run failed with PostgreSQL "sorry, too many clients already" in the new parallel permissions tests and `TestPlanAppliedInNetBox/branch`; raised `max_connections` to 200. The cmd package on the branching profile passed (310s, `.cache/step25/int-cmd-branching.log`). Full runs on both profiles passed from `.cache/int-tree25-final-{stock,branching}`: stock exit 0 (cmd 314.7s), branching exit 0 (cmd 303.7s), no FAIL lines.
- Review: manual code, security and silent-failure passes found no correctness bug; no Claude Code `/code-review` or `/security-review` available in this harness. Declined items in `.cache/step25/declined.md`.
- PR #56 opened: <https://github.com/zeddD1abl0/netbox-trueup-ai/pull/56>. Roadmap updated in c71dc18 (`docs(roadmap): record step 25's pull request`).
- CI on #56: all checks pass, including both integration jobs (stock 19m53s, branching 28m55s).
- Next: step 26 prompt in `.cache/next-session-prompt-step26.md`.
