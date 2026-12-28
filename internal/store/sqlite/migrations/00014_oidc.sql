-- OpenID Connect sign-in: OIDC identities on users, OIDC groups and group
-- memberships (docs/handoff/decisions/step32-oidc-decisions.md).

-- +goose Up
-- SQLite can't change a CHECK in place, so users and groups are made again,
-- as 00010 made plans: the rows that refer to them are set aside, the old
-- tables dropped, the new ones renamed, and the rows put back.
CREATE TABLE users_oidc (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    username TEXT NOT NULL CHECK (
        length(username) BETWEEN 1 AND 64
        AND username = lower(username)
        AND username GLOB '[a-z0-9]*'
        AND username NOT GLOB '*[^a-z0-9._-]*'
    ),
    -- How the user signs in: 'local' accounts have a password, 'oidc'
    -- accounts an OpenID Connect identity.
    kind TEXT NOT NULL CHECK (kind IN ('local', 'oidc')),
    password_hash TEXT CHECK (password_hash != ''),
    -- The OpenID Connect identity: the issuer and subject pair is unique.
    oidc_issuer TEXT CHECK (oidc_issuer != ''),
    oidc_subject TEXT CHECK (oidc_subject != ''),
    -- The user's email and display name from the identity provider, or NULL.
    email TEXT CHECK (email != ''),
    display_name TEXT CHECK (display_name != ''),
    created_at TEXT NOT NULL CHECK (
        created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    last_sign_in_at TEXT CHECK (
        last_sign_in_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    disabled_at TEXT CHECK (
        disabled_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    theme TEXT CHECK (theme IN ('light', 'dark', 'netbox')),
    UNIQUE (username),
    CHECK ((oidc_issuer IS NULL) = (oidc_subject IS NULL)),
    CHECK (kind != 'local' OR (password_hash IS NOT NULL AND oidc_issuer IS NULL AND oidc_subject IS NULL)),
    CHECK (kind != 'oidc' OR (oidc_issuer IS NOT NULL AND oidc_subject IS NOT NULL AND password_hash IS NULL))
) STRICT;

INSERT INTO users_oidc (
    id, username, kind, password_hash, created_at, last_sign_in_at, disabled_at, theme
)
SELECT id, username, kind, password_hash, created_at, last_sign_in_at, disabled_at, theme
FROM users;

-- Users' numbers are never reused: the new table carries on from the old
-- one's sequence, which may be past its last row.
INSERT INTO sqlite_sequence (name, seq)
SELECT 'users_oidc', 0
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'users_oidc');
UPDATE sqlite_sequence
SET seq = (SELECT max(seq) FROM sqlite_sequence WHERE name IN ('users', 'users_oidc'))
WHERE name = 'users_oidc';

CREATE TABLE sessions_kept AS SELECT * FROM sessions;
CREATE TABLE role_grants_kept AS SELECT * FROM role_grants;
DELETE FROM sessions;
DELETE FROM role_grants;
DROP TABLE users;
ALTER TABLE users_oidc RENAME TO users;
CREATE UNIQUE INDEX users_by_oidc ON users (oidc_issuer, oidc_subject)
    WHERE oidc_issuer IS NOT NULL AND oidc_subject IS NOT NULL;
INSERT INTO sessions SELECT * FROM sessions_kept;
INSERT INTO role_grants SELECT * FROM role_grants_kept;
DROP TABLE sessions_kept;
DROP TABLE role_grants_kept;

-- Groups may now come from OpenID Connect as well as local administration.
CREATE TABLE groups_oidc (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL CHECK (
        length(name) BETWEEN 1 AND 64
        AND name = lower(name)
        AND name GLOB '[a-z0-9]*'
        AND name NOT GLOB '*[^a-z0-9._-]*'
    ),
    source TEXT NOT NULL CHECK (source IN ('local', 'oidc')),
    created_at TEXT NOT NULL CHECK (
        created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    UNIQUE (name, source)
) STRICT;

INSERT INTO groups_oidc (id, name, source, created_at)
SELECT id, name, source, created_at FROM groups;

INSERT INTO sqlite_sequence (name, seq)
SELECT 'groups_oidc', 0
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'groups_oidc');
UPDATE sqlite_sequence
SET seq = (SELECT max(seq) FROM sqlite_sequence WHERE name IN ('groups', 'groups_oidc'))
WHERE name = 'groups_oidc';

CREATE TABLE group_role_mappings_kept AS SELECT * FROM group_role_mappings;
DELETE FROM group_role_mappings;
DROP TABLE groups;
ALTER TABLE groups_oidc RENAME TO groups;
INSERT INTO group_role_mappings SELECT * FROM group_role_mappings_kept;
DROP TABLE group_role_mappings_kept;

-- Which users are members of which groups, as sign-in methods report them.
CREATE TABLE user_groups (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id INTEGER NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    UNIQUE (user_id, group_id)
) STRICT;

CREATE INDEX user_groups_by_group ON user_groups (group_id);
