---
status: accepted
date: 2026-12-21
decision-makers: "@zeddD1abl0"
---

# Store sessions in our own table and sign in with OpenID Connect using go-oidc and oauth2

## Context and problem

[ADR 0046](0046-sign-in-methods-and-proxy-authentication.md) decided TrueUp signs people in with local accounts, OpenID Connect, SAML, trusted proxy headers or SCIM, and left the session store and the OpenID Connect library to this record. Step 30 builds local accounts and sessions now; step 32 adds OpenID Connect. The web server is stateless apart from the database, and every state change goes through the store interface with its audit event in the same transaction, so sessions have to fit that model.

## Decision drivers

- Sessions live in TrueUp's own database, on both SQLite and PostgreSQL, managed by our sqlc queries and goose migrations ([ADR 0011](0011-store-state-with-sqlc-and-goose.md)).
- A stolen database read must not let anyone sign in: store a hash of the token, never the token.
- Revoking a user's sessions — on sign-out, disable, delete or password change — must happen in the same transaction as the change, next to its audit event.
- Cookies carry a random token only; no data lives in the cookie.
- The OpenID Connect library is well-maintained, standard-library-shaped (net/http), and does the protocol checks we must not get wrong.
- Prefer few, small dependencies ([ADR 0046](0046-sign-in-methods-and-proxy-authentication.md) drivers).

## Considered options

1. Our own `sessions` table, written by our store engines.
2. The `alexedwards/scs` session manager with its SQLite or PostgreSQL store.
3. Cookie-only sessions: keep state in a signed and encrypted cookie, no table.
4. `gorilla/sessions` with a file or database store.

For OpenID Connect:

1. `github.com/coreos/go-oidc/v3` for discovery and ID token verification, plus `golang.org/x/oauth2` for the authorization code flow.
2. A hand-rolled OIDC client on net/http.
3. A larger framework that bundles OIDC with a session store and login pages.

## Decision

Chosen option: "Our own `sessions` table" and "`go-oidc/v3` plus `golang.org/x/oauth2`".

### Sessions

Both engines get a `sessions` table (migration 00012) alongside `users` and `role_grants`:

- **Token.** Sign-in generates 32 random bytes from `crypto/rand`, base64url-encodes them into the cookie, and stores only the hex SHA-256 of the token. The cookie is `HttpOnly`, `SameSite=Lax`, `Secure` when served over HTTPS, and its `Path` is TrueUp's base path.
- **Rotation.** Signing in rotates the token: the old session row is revoked and its token no longer works, so a session cookie captured before sign-in is dead.
- **Expiry.** Each session has an idle deadline and an absolute deadline from `auth.session.idle_timeout` and `auth.session.absolute_timeout`. Each use pushes the idle deadline forward, capped at the absolute one, and updates `last_seen` at most once a minute. `serve` deletes expired sessions hourly.
- **Revocation.** A session is live while `revoked_at` is NULL and now is before both deadlines. Sessions are revoked when the user signs out, is disabled or deleted, or changes their password — in the store transaction that makes the change, beside its audit event. A disabled user's sessions stop working even if their rows linger.
- **Recorded.** Each session row keeps the authentication method (`auth_method`, recorded in audit events too), the client address, and the user agent.

`serve` refuses to start when no sign-in method is enabled, so the server never runs with no way to sign in.

### OpenID Connect

Step 32 uses `github.com/coreos/go-oidc/v3` for provider discovery and ID token verification, and `golang.org/x/oauth2` for the authorization code flow with PKCE. We drive the flow ourselves: random `state` and `nonce`, verified on the callback, and the ID token's signature, issuer, audience, expiry and nonce are all checked before a session is created. The session created is the same table as above, with `auth_method` set to the provider.

### Consequences

- Good, because sessions are ordinary store queries: one schema under goose, one code path per engine, and revocation joins the change's transaction and audit event for free.
- Good, because the database holds only token hashes; a dump can't be replayed as a cookie.
- Good, because go-oidc is the standard Go OIDC verifier — widely deployed, reviewable, and it does the token checks we must not get wrong — and x/oauth2 is the same lineage with no heavy dependency tree.
- Bad, because we maintain the session lifecycle ourselves: expiry, cleanup, and the store tests for both engines.
- Bad, because scs is a mature shortcut we chose not to take; if we later adopt a library store, this ADR is superseded.

## Pros and cons of the options

### Our own sessions table

- Good, because it fits the sqlc/goose migrations, the store interface, and the audit-in-the-transaction rule exactly.
- Good, because revoking all of a user's sessions is one query in the transaction that disables them.
- Bad, because the lifecycle is ours to test and keep correct.

### scs with its database store

- Good, because it is mature and handles rotation and expiry out of the box.
- Bad, because its PostgreSQL store owns its own schema and token format, which doesn't fit our migrations or sqlc, and revoking all sessions of a user or writing the audit event in the same transaction needs custom store code anyway.

### Cookie-only sessions

- Good, because there is nothing to store or clean up.
- Bad, because a cookie can't be revoked before it expires — disable, delete and password change demand immediate revocation — and it would put user state in a client we don't control.

### gorilla/sessions

- Good, because it is simple.
- Bad, because it predates SameSite-aware defaults, its database stores have the same fit problems as scs, and it adds a dependency for less than we already need.

### Hand-rolled OpenID Connect

- Good, because it avoids a dependency.
- Bad, because ID token verification and discovery have sharp edges (key rotation, audience, nonce) that a battle-tested library handles better.

## More information

- [ADR 0046](0046-sign-in-methods-and-proxy-authentication.md): the sign-in methods this supports.
- [ADR 0011](0011-store-state-with-sqlc-and-goose.md): the store this lives in.
- [go-oidc](https://github.com/coreos/go-oidc), [golang.org/x/oauth2](https://pkg.go.dev/golang.org/x/oauth2), [scs](https://github.com/alexedwards/scs).
- `docs/handoff/state/step30/decisions.md`: the step 30 decisions behind this.
