-- Users, sessions and role grants (docs/adr/0047-sessions-and-openid-connect-library.md).
-- The engine's tests run through storetest, which every engine implements.

-- name: InsertUser :one
-- Records a local account, returning its ID.
INSERT INTO users (username, kind, password_hash, created_at)
VALUES (?, 'local', ?, ?)
RETURNING id;

-- name: GetUserByName :one
SELECT id, username, kind, password_hash, oidc_issuer, oidc_subject, email, display_name,
    disabled_at, created_at, last_sign_in_at, theme
FROM users
WHERE username = ?;

-- name: GetUserByOIDC :one
-- Reads the account an OpenID Connect identity belongs to.
SELECT id, username, kind, password_hash, oidc_issuer, oidc_subject, email, display_name,
    disabled_at, created_at, last_sign_in_at, theme
FROM users
WHERE oidc_issuer = ? AND oidc_subject = ?;

-- name: LockUserByName :one
-- Reads a user's ID and whether they are disabled, for a command that
-- changes or deletes them: a SQLite write transaction is exclusive, so the
-- read needs no separate lock.
SELECT id, disabled_at FROM users WHERE username = ?;

-- name: ListUsers :many
SELECT id, username, kind, oidc_issuer, oidc_subject, email, display_name,
    disabled_at, created_at, last_sign_in_at, theme
FROM users
ORDER BY username;

-- name: InsertOIDCUser :one
-- Records an OpenID Connect account, returning its ID.
INSERT INTO users (username, kind, oidc_issuer, oidc_subject, email, display_name, created_at)
VALUES (?, 'oidc', ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateOIDCUserProfile :exec
-- Updates the email and display name an OpenID Connect sign-in reported.
UPDATE users SET email = ?, display_name = ? WHERE id = ?;

-- name: CountUsers :one
SELECT count(*) FROM users;

-- name: SetPassword :exec
UPDATE users SET password_hash = ? WHERE id = ?;

-- name: DisableUser :execrows
UPDATE users SET disabled_at = ? WHERE id = ? AND disabled_at IS NULL;

-- name: DeleteUser :execrows
DELETE FROM users WHERE id = ?;

-- name: SetLastSignIn :exec
UPDATE users SET last_sign_in_at = ? WHERE id = ?;

-- name: SetUserTheme :execrows
UPDATE users SET theme = ? WHERE id = ?;

-- name: InsertSession :one
-- Records a new session; the caller hashes the token before it gets here.
INSERT INTO sessions (
    user_id, token_hash, auth_method, created_at, last_seen_at,
    idle_expires_at, absolute_expires_at, client_address, user_agent
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetSessionByToken :one
-- Reads a session and its user by the hash of the cookie's token. The
-- caller decides whether the session is live: it is when revoked_at is NULL
-- and the time is before both expiry times, and the user isn't disabled.
SELECT
    s.id, s.user_id, s.auth_method, s.last_seen_at, s.idle_expires_at,
    s.absolute_expires_at, s.revoked_at, u.username, u.disabled_at, u.theme
FROM sessions AS s
JOIN users AS u ON u.id = s.user_id
WHERE s.token_hash = ?;

-- name: TouchSession :exec
-- Extends a live session's idle expiry and records the use.
UPDATE sessions SET last_seen_at = ?, idle_expires_at = ? WHERE id = ?;

-- name: RevokeSession :exec
UPDATE sessions SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL;

-- name: RevokeUserSessions :execrows
UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL;

-- name: DeleteExpiredSessions :many
-- Removes sessions that are revoked or past either expiry, returning the
-- ID of each so the caller can say how many went.
DELETE FROM sessions
WHERE revoked_at IS NOT NULL OR idle_expires_at < ? OR absolute_expires_at < ?
RETURNING id;

-- name: InsertRoleGrant :exec
INSERT INTO role_grants (user_id, role, scope)
VALUES (?, ?, 'everything');

-- name: ListRoleGrants :many
SELECT role FROM role_grants WHERE user_id = ? ORDER BY role;
