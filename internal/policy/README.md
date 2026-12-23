# internal/policy

What a signed-in user may do, with no I/O: the actions TrueUp guards and
the roles that grant them (docs/adr/0016-permissions-and-approval-policies.md).

## Actions

Eight actions: `view`, `import`, `edit`, `plan`, `approve`, `apply`,
`branch` and `admin`. The web route table names the action each route
requires. `approve` is unused by milestone 3 handlers, where applying a
plan is approving it; the matrix carries it for milestone 4's approval
policies.

## Built-in roles

| Role | Actions |
| --- | --- |
| `viewer` | view |
| `operator` | view, import, edit, plan, apply |
| `approver` | view, approve, apply |
| `administrator` | every action |

## Grants

A user's effective actions are the union of the actions of their role
grants, resolved in matrix order. An unknown role grants nothing, and
nothing is granted by default: a user with no roles can sign in and see
the home page, and nothing else. A disabled user has no actions,
because the store revokes their sessions when they are disabled.

From step 31 the store is the source of truth: it seeds the built-in
roles and holds custom ones, and `store.Session` carries the user's
effective actions so callers need no lookup. `ActionsForRoles(names)`
stays as the pure built-in oracle behind the seed and the tests;
`PolicyFromSets(roleName -> actions)` does the same union for callers
that already hold action sets, ignoring unknown actions in a set on
read, as the store refuses them on write.

## Tests

The full role-by-action matrix; unions and repeats; unknown and empty
names; every action granted by some built-in role; name validity;
`PolicyFromSets` against the built-in sets.
