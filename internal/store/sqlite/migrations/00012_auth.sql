-- Local accounts, their sessions and their role grants, for signing in to
-- the web UI (docs/adr/0047-sessions-and-openid-connect-library.md).

-- +goose Up
-- People TrueUp knows, however they sign in. Only local accounts exist in
-- step 30; later sign-in methods add kinds.
CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    -- Lowercase, so that one name means one account however it is typed.
    username TEXT NOT NULL CHECK (
        length(username) BETWEEN 1 AND 64
        AND username = lower(username)
        AND username GLOB '[a-z0-9]*'
        AND username NOT GLOB '*[^a-z0-9._-]*'
    ),
    -- How the user signs in. 'local' accounts have a password here.
    kind TEXT NOT NULL CHECK (kind IN ('local')),
    -- An argon2id PHC string, set for a local account and never null for
    -- one. NULL for other kinds, until sign-in sets it.
    password_hash TEXT CHECK (password_hash != ''),
    -- When the account was created, and when its user last signed in.
    created_at TEXT NOT NULL CHECK (
        created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    last_sign_in_at TEXT CHECK (
        last_sign_in_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    -- When the account was disabled, NULL while it can sign in.
    disabled_at TEXT CHECK (
        disabled_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    -- The user's theme, or NULL to take the default.
    theme TEXT CHECK (theme IN ('light', 'dark', 'netbox')),
    UNIQUE (username),
    CHECK (kind != 'local' OR password_hash IS NOT NULL)
) STRICT;

-- Web sessions. The token itself is never stored: token_hash is the hex
-- SHA-256 of the token in the cookie, so a database read can't sign anyone
-- in. A session is live while revoked_at is NULL and now is before
-- idle_expires_at and absolute_expires_at; both are advanced as far as the
-- absolute limit allows on each use, and absolute_expires_at never moves.
CREATE TABLE sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE CHECK (
        length(token_hash) = 64 AND token_hash NOT GLOB '*[^0-9a-f]*'
    ),
    -- How the user signed in, as in audit events.
    auth_method TEXT NOT NULL CHECK (auth_method != ''),
    created_at TEXT NOT NULL CHECK (
        created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    last_seen_at TEXT NOT NULL CHECK (
        last_seen_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    idle_expires_at TEXT NOT NULL CHECK (
        idle_expires_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    absolute_expires_at TEXT NOT NULL CHECK (
        absolute_expires_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    -- When the session was signed out, its user disabled or deleted, or its
    -- password changed; NULL while it may still be used.
    revoked_at TEXT CHECK (
        revoked_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    -- Where the sign-in came from, as far as it is known. user_agent is
    -- truncated to 512 bytes when recorded.
    client_address TEXT,
    user_agent TEXT NOT NULL
);

CREATE INDEX sessions_by_user ON sessions (user_id);
CREATE INDEX sessions_by_idle_expiry ON sessions (idle_expires_at);

-- The roles granted to each user. Everything TrueUp has today is scoped to
-- everything; custom per-source roles come later.
CREATE TABLE role_grants (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK (role != ''),
    scope TEXT NOT NULL CHECK (scope = 'everything'),
    UNIQUE (user_id, role, scope)
) STRICT;

-- Which sign-in method an event's web user used (docs/adr/0034-audit-what-
-- changes-what-trueup-manages.md). Set only for a web_user actor, which the
-- store checks.
ALTER TABLE audit_events ADD COLUMN auth_method TEXT CHECK (auth_method != '');
