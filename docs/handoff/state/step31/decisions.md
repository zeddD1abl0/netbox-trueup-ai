# Step 31 decisions: `feat(auth): add custom roles and user and role management`

## State

- The design draft is the tracked plan
  [`plans/step31-custom-roles-and-user-management.md`](../../../../plans/step31-custom-roles-and-user-management.md),
  written on the `feat/custom-roles-admin` branch from `c0d0dd6` (step 30's merge, #69).
- The maintainer accepted all recommendations as drafted on 2026-12-23, so this
  step skipped the separate findings-and-recommendations record: the plan file
  is the draft, and the implementation record with the answers is
  [`decisions/step31-roles-admin-decisions.md`](../../decisions/step31-roles-admin-decisions.md).
- The declined items and the mutation-pass results are in
  [`declined.md`](declined.md).

## What the record holds

- Plan: goals, the `roles`/`role_actions`/`groups`/`group_role_mappings` shape,
  the pure policy resolution, the guard's redefinition by the admin action, the
  web pages, the CLI, the audit actions, the store interface, tests, docs, gates.
- Decisions: the eleven numbered answers as built, each pointing at the code,
  migration 00013 and ADR 0049 that carry them.
- Declined: what the review considered and set aside, with the reasons.
