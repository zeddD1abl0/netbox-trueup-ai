# internal/auth

Passwords and session tokens, with no I/O: the store keeps the strings
this package produces (docs/adr/0047-sessions-and-openid-connect-library.md).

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

## Tests

Round-trips; wrong passwords, salts and parameters; every malformed PHC
string refused; rehash detection when parameters differ; policy bounds,
including multi-byte runes and control characters; token shape and
hashing.
