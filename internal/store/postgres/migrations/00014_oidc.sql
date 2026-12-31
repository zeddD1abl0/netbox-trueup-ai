-- OpenID Connect sign-in: OIDC identities on users, OIDC groups and group
-- memberships (docs/handoff/decisions/step32-oidc-decisions.md).

-- +goose Up
ALTER TABLE users DROP CONSTRAINT users_kind_check;
ALTER TABLE users ADD CONSTRAINT users_kind_check CHECK (kind IN ('local', 'oidc'));
ALTER TABLE users
    ADD COLUMN oidc_issuer text COLLATE "C" CHECK (oidc_issuer <> ''),
    ADD COLUMN oidc_subject text COLLATE "C" CHECK (oidc_subject <> ''),
    ADD COLUMN email text CHECK (email <> ''),
    ADD COLUMN display_name text CHECK (display_name <> '');
ALTER TABLE users
    ADD CONSTRAINT users_oidc_pair_check CHECK ((oidc_issuer IS NULL) = (oidc_subject IS NULL)),
    ADD CONSTRAINT users_oidc_kind_check CHECK (
        kind <> 'oidc' OR (oidc_issuer IS NOT NULL AND oidc_subject IS NOT NULL AND password_hash IS NULL)
    ),
    ADD CONSTRAINT users_local_oidc_check CHECK (
        kind <> 'local' OR (oidc_issuer IS NULL AND oidc_subject IS NULL)
    );
CREATE UNIQUE INDEX users_by_oidc ON users (oidc_issuer, oidc_subject)
    WHERE oidc_issuer IS NOT NULL AND oidc_subject IS NOT NULL;

ALTER TABLE groups DROP CONSTRAINT groups_source_check;
ALTER TABLE groups ADD CONSTRAINT groups_source_check CHECK (source IN ('local', 'oidc'));

-- Which users are members of which groups, as sign-in methods report them.
CREATE TABLE user_groups (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id bigint NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id bigint NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    UNIQUE (user_id, group_id)
);
CREATE INDEX user_groups_by_group ON user_groups (group_id);
