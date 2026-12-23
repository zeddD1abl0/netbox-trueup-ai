# Step 31 declined review items

Items raised or considered during step 31's review and declined, with the
reason. Keep this list in the PR too.

## Mutation pass

The mutations are in `.cache/step31/mutate.py`: each breaks one custom-role,
grant, group, effective-action, admin-route or revoke-guard rule in a copy of
the tree under `.cache/mut` and runs the test that should notice. 30
mutations, all killed except the two equivalent mutants below. Store
mutations ran against the SQLite engine; PostgreSQL runs the same `storetest`
suite, only under the integration build tag.

- **policy: an unknown action in a set is kept** — equivalent.
  `PolicyFromSets` collects into a set and then emits only the actions in
  `AllActions()`'s order, so an action the drop of the `ValidAction` check
  let into the set can never appear in the result; the check only skips work.
  `TestPolicyFromSets` still pins the behaviour the check guards (an unknown
  action doesn't leak).
- **web: an unknown session action is honoured** — equivalent to today's
  routes. The guard compares the session's actions against each route's
  action, and every route names a real `policy.Action`, so an unknown name
  can never equal one and granting it changes no decision. `sessionActions`'
  filter is defence in depth for rows written by anything else, mirroring
  `store.EffectiveActions` on the store side.

The pass found one real gap, closed in `test: pin the description bound's
message`: a role description over `MaxRoleDescription` was refused, but only
because the SQL `CHECK` rejected the insert; the storetest assertion now
pins the store's own message naming the limit, so a widened Go check can't
silently shift the refusal down to the database.

## Declined items

- **Resolve a user's group mappings into the session's actions** — deferred
  with the groups themselves (decisions §2): step 31 records groups and
  their mappings, but no sign-in method makes anyone a member of one until
  steps 32–35, so there is nothing to resolve. The effective-actions query
  notes where the join will go.
- **Audit refused admin POSTs (403s, guard refusals)** — declined as in
  step 30: nothing was changed (ADR 0034), and the guard's 403 carries no
  more risk here than on step 30's guarded routes.
- **Cache the effective actions on the session row** — declined per
  decisions §3: the actions are read with the session on every request, so
  a grant or revoke reaches a live session immediately (storetest pins
  this); caching would trade that freshness for nothing at milestone 3's
  scale. Revisit if a real page ever makes the join hot.
- **Let `user grant`/`role create` work through a group's members** — out of
  scope: groups have no members until provisioning arrives (steps 32–35),
  and granting by group is the `group` mappings' job, reachable on the
  groups page.
- **SCIM placeholder on the groups page** — declined: the roadmap lists it
  for the Users and Roles page, but an empty disabled section would read as
  a bug; step 35 adds the section with its first real content.
