# Step 32 declined review items

Items raised or considered during step 32's review and declined, with the
reason. Keep this list in the PR too.

## Mutation pass

The mutations are in `.cache/step32/mutate.py`: each breaks one OpenID
Connect client, state, username, group, store, web or CLI rule in a copy of
the tree under `.cache/mut` and runs the test that should notice. 45
mutations, all killed. Store mutations ran against the SQLite engine;
PostgreSQL runs the same `storetest` suite, only under the integration build
tag.

The pass covers PKCE (challenge and verifier), the nonce, signature, issuer,
audience and expiry checks, discovery caching, the response limit, the state
MAC and expiry, username derivation, group parsing and its cap, the client's
own configuration checks, the callback's state, provider-error and
missing-code checks, clearing the state cookie, failed sign-in audit, both
OIDC rate limits, the start route's access, the SSO link, `next` validation,
the store's identity lookup, group sync, group source, group lookup, the
last-administrator guard through groups, username collisions, provisioning
and sign-in audit events, disabled accounts, profile updates, and the CLI's
`user list` kind, `user passwd` refusal, `role update` guard and `serve`
wiring.

## Declined items

- **Link an OIDC identity to an existing local account by username or
  email** — declined by decision 2: an identity provider must never take
  over a local account, including an administrator. A local account and an
  OIDC account for the same person are separate rows; an explicit linking
  action can be added later if it is wanted.
- **Read email, name or groups from the userinfo endpoint** — declined by
  decision 3: the verified ID token is the only source, so a sign-in needs
  no second network call and the claims are covered by the token's
  signature. A provider that puts groups only in userinfo needs a claim
  mapper or a later change.
- **Check `email_verified`** — declined: email is display data only and is
  never used to match or link an account, so an unverified address grants
  nothing.
- **Check `azp` or `at_hash`** — declined: TrueUp uses the ID token alone
  and never the access token, and go-oidc's audience check covers the
  client the token was issued to. A provider that issues tokens for several
  audiences should be configured with TrueUp's client ID as the audience.
- **Server-side state table** — declined by decision 4: the state, nonce and
  PKCE verifier travel in an HMAC-signed cookie, so there is no new table
  and nothing to clean up. A restart or another replica invalidates a flow
  in flight; M6 revisits shared state for replicas.
- **Delete a group when its last member leaves or the claim drops it** —
  declined by decision 3: group rows are kept so their role mappings
  survive a claim that temporarily omits the group. An administrator
  deletes an empty group on the Groups page.
- **Widen the group name rules or escape arbitrary provider names in admin
  URLs** — declined by decision 3: names that aren't valid group names are
  ignored and logged at debug. Widening the CHECK and escaping URLs is the
  alternative, not taken now.
- **Audit group membership changes as separate events** — declined by
  decision 7: memberships are derived from the claim and visible in the
  sign-in event's `groups`; group rows created on sight record
  `group.added`.
- **Audit rate-limited OIDC starts and callbacks** — declined as in step 30:
  nothing was changed (ADR 0034).
- **Discover the provider at startup** — declined by decision 1: discovery
  runs on the first sign-in attempt, so a brief provider outage doesn't stop
  TrueUp from starting. A failure isn't cached and is retried on the next
  attempt.
- **Multiple OIDC providers** — out of scope: one `auth.oidc.*` provider per
  TrueUp, as the settings and ADR 0046 describe. A second provider would
  need its own settings shape and identity namespace.
- **Refresh tokens, token revocation or back-channel logout** — out of
  scope: TrueUp keeps its own session and doesn't call the provider after
  sign-in. Disabling the account or signing out ends the session.
- **OIDC settings in the web UI** — step 36 stores runtime settings and
  secrets in the database and adds the settings page; step 32 keeps them in
  the config file and environment.
- **SAML, proxy authentication and SCIM** — later steps 33, 34 and 35.
