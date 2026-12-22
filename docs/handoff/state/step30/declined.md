# Step 30 declined review items

Items raised or considered during step 30's review and declined, with the
reason. Keep this list in the PR too.

## Mutation pass

The mutations from decisions §10 are in `.cache/step30/mutate.py`: each
breaks one auth, session, role, cookie or audit rule in a copy of the tree
under `.cache/mut` and runs the test that should notice. 54 mutations, all
killed except the two equivalent mutants below. Store mutations ran against
the SQLite engine; PostgreSQL runs the same `storetest` suite, only under
the integration build tag.

- **session: the absolute expiry is ignored** — equivalent. `SignIn` caps a
  session's idle expiry at its absolute one, and every touch caps the new
  idle expiry the same way, so the idle check already refuses a session at
  or after its absolute expiry; the absolute check in `UseSession` is
  never the deciding one.
- **session: a disabled user's session still works** — equivalent to
  today's data. Every path that disables or deletes a user revokes its
  sessions in the same transaction, and `SignIn` refuses a disabled user,
  so no live session can outlive its user being disabled. The
  `disabled_at` check in `UseSession` is defence in depth for rows written
  by anything else.

The pass found real gaps, closed in `test: close the auth coverage gaps the
step 30 mutations found` and `test: pin that a disabled administrator is
not another enabled one`: a session dying at its idle expiry before its
absolute one, the session cookie's exact `Max-Age`, `Secure` over HTTPS and
`Path` at the base path, the sign-in limits keyed per address, per account,
and per the pair, the guard's 403 for a signed-in user who lacks a route's
action, a failed sign-in naming an unknown user still being audited, and a
merely disabled administrator not lifting the last-administrator guard.

## Declined items

- **Audit refused sign-ins that hit the rate limit, and 403s** — declined:
  nothing was changed (ADR 0034), and both are the cheapest requests to
  flood a log with.
- **Filter the sidebar's links by the session's actions** — deferred to
  step 31, which adds the action-guarded routes the navigation would
  mirror; the guard itself is tested directly in the meantime
  (`TestGuardRequiresTheRoutesAction`).
- **Keep `Approver` distinct from `Operator` in behaviour** — accepted as
  is for milestone 3: the matrix differs (approve vs import/edit/plan), and
  milestone 4's approval policies give `Approver` its meaning.
