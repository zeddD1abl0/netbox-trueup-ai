-- Local accounts, their sessions and their role grants, for signing in to
-- the web UI (docs/adr/0047-sessions-and-openid-connect-library.md).

-- +goose Up
-- People TrueUp knows, however they sign in. Only local accounts exist in
-- step 30; later sign-in methods add kinds.
CREATE TABLE users (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- Lowercase, so that one name means one account however it is typed.
    username text COLLATE "C" NOT NULL CHECK (username ~ '^[a-z0-9][a-z0-9._-]{0,63}$'),
    -- How the user signs in. 'local' accounts have a password here.
    kind text NOT NULL CHECK (kind IN ('local')),
    -- An argon2id PHC string, set for a local account and never null for
    -- one. NULL for other kinds, until sign-in sets it.
    password_hash text CHECK (password_hash != ''),
    -- When the account was created, and when its user last signed in.
    created_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(created_at)),
    last_sign_in_at timestamptz CHECK (pg_catalog.isfinite(last_sign_in_at)),
    -- When the account was disabled, NULL while it can sign in.
    disabled_at timestamptz CHECK (pg_catalog.isfinite(disabled_at)),
    -- The user's theme, or NULL to take the default.
    theme text CHECK (theme IN ('light', 'dark', 'netbox')),
    UNIQUE (username),
    CHECK (kind <> 'local' OR password_hash IS NOT NULL)
);

-- Web sessions. The token itself is never stored: token_hash is the hex
-- SHA-256 of the token in the cookie, so a database read can't sign anyone
-- in. A session is live while revoked_at is NULL and now is before
-- idle_expires_at and absolute_expires_at; both are advanced as far as the
-- absolute limit allows on each use, and absolute_expires_at never moves.
CREATE TABLE sessions (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_hash text COLLATE "C" NOT NULL UNIQUE CHECK (token_hash ~ '^[0-9a-f]{64}$'),
    -- How the user signed in, as in audit events.
    auth_method text COLLATE "C" NOT NULL CHECK (auth_method != ''),
    created_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(created_at)),
    last_seen_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(last_seen_at)),
    idle_expires_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(idle_expires_at)),
    absolute_expires_at timestamptz NOT NULL CHECK (pg_catalog.isfinite(absolute_expires_at)),
    -- When the session was signed out, its user disabled or deleted, or its
    -- password changed; NULL while it may still be used.
    revoked_at timestamptz CHECK (pg_catalog.isfinite(revoked_at)),
    -- Where the sign-in came from, as far as it is known. user_agent is
    -- truncated to 512 bytes when recorded.
    client_address text,
    user_agent text NOT NULL
);

CREATE INDEX sessions_by_user ON sessions (user_id);
CREATE INDEX sessions_by_idle_expiry ON sessions (idle_expires_at);

-- The roles granted to each user. Everything TrueUp has today is scoped to
-- everything; custom per-source roles come later.
CREATE TABLE role_grants (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role text COLLATE "C" NOT NULL CHECK (role != ''),
    scope text COLLATE "C" NOT NULL CHECK (scope = 'everything'),
    UNIQUE (user_id, role, scope)
);

-- Which sign-in method an event's web user used (docs/adr/0034-audit-what-
-- changes-what-trueup-manages.md). Set only for a web_user actor, which the
-- store checks.
ALTER TABLE audit_events ADD COLUMN auth_method text CHECK (auth_method != '');
