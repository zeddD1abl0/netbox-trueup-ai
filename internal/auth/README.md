# internal/auth

Passwords, session tokens and OpenID Connect sign-in
(docs/adr/0047-sessions-and-openid-connect-library.md). The store keeps the
strings this package produces. Passwords, tokens, the state cookie and the
username and claim helpers do no I/O; the OpenID Connect client is the one
part that does.

## Passwords

`HashPassword` hashes a password with argon2id and returns a PHC string,
`$argon2id$v=19$m=65536,t=1,p=4$<salt>$<hash>`, with a fresh 16-byte
`crypto/rand` salt and unpadded standard base64. The parameters are
constants here; changing them makes old hashes verify with
`needsRehash` true, so the web layer re-hashes on the next successful
sign-in.

`VerifyPassword` parses the stored string strictly — algorithm, version,
the `m`, `t` and `p` parameters in order, nothing unknown, every length
and parameter within bounds, so a corrupt or hostile hash can't make
verification allocate or spin without limit — computes argon2id with the
stored parameters, and compares with `crypto/subtle.ConstantTimeCompare`.
It returns `(ok, needsRehash, err)`; `err` wraps `ErrMalformedHash` and
is safe to log, never the password.

`VerifyDummy` burns the same work as a real check against a hash of a
password nobody knows, so an unknown username, a disabled account and a
wrong password take about the same time.

`CheckPasswordPolicy` enforces the `auth.password.min_length` floor, a
1024-byte ceiling, and no control characters. Passwords are not trimmed,
and there are no composition rules.

## Tokens

`NewToken` returns a session token — 32 `crypto/rand` bytes in
`base64.RawURLEncoding` — for the cookie and its lowercase hex SHA-256
for the store. The token itself never reaches the database, so a database
leak doesn't yield usable sessions. `TokenHash` hashes a cookie's token
the same way, for lookup.

## OpenID Connect

`OIDC` is a client for one provider, built by `NewOIDC` from the
`auth.oidc.*` settings. `NewOIDC` checks the settings and generates the
state key; it does no network I/O. Discovery runs on the first
`AuthCodeURL` or `Exchange` and is cached; a failure isn't cached, so the
next attempt tries again. The HTTP client has a 10-second timeout, a
1 MiB response limit, refuses redirects and verifies TLS.

- `AuthCodeURL` builds the provider's authorization URL with the state,
  nonce and PKCE S256 challenge.
- `Exchange` trades the code for tokens with the PKCE verifier, verifies
  the ID token with go-oidc (signature via JWKS, issuer, audience,
  expiry), checks the nonce in constant time, and returns the claims
  TrueUp uses: subject, email, name, preferred username and the groups
  claim.
- `ParseGroups` reads the groups claim as a JSON array of strings or a
  single string, trims and lowercases each name, keeps only names that
  match the group name rules, and refuses more than 1000 names.
- `DeriveUsername` picks the preferred username, the email's local part
  or the subject, normalized to a username, or a hash of the subject if
  none of them is.

`NewState` and `ParseState` carry a sign-in flow in a short-lived
HMAC-SHA256-signed cookie (`StateCookieName`, `StateTTL` ten minutes):
the state, nonce, PKCE verifier, safe `next` and expiry. The key is 32
random bytes per process, so a restart or another replica invalidates a
flow in flight. `ParseState` returns `ErrInvalidState` for a missing,
malformed or tampered cookie and `ErrStateExpired` past its expiry.

## Fake provider

`internal/auth/oidctest` is a fake OpenID Connect provider for tests: an
`httptest` server with a generated RSA key, discovery, JWKS, an
authorization endpoint and a token endpoint. It checks the client
credentials, the redirect URI and the PKCE verifier, issues one-time
codes, and signs ID tokens with configurable claims and failures (wrong
nonce, audience, issuer, expiry or signature; token endpoint errors;
discovery failures).

## Tests

Round-trips; wrong passwords, salts and parameters; every malformed PHC
string refused; rehash detection when parameters differ; policy bounds,
including multi-byte runes and control characters; token shape and
hashing; the OpenID Connect flow against the fake provider, including
wrong nonce, audience, issuer, expiry and signature, replayed codes,
wrong PKCE verifiers, discovery failures and caching, the response limit,
no redirects, state signing, tampering and expiry, username derivation
and groups claim parsing.
