-- The NetBox objects TrueUp manages, each with what it follows, and the
-- objects a person asked to import that NetBox hasn't got yet
-- (docs/architecture.md, "Linking, planning and applying";
-- docs/adr/0037-link-each-netbox-object-once-for-every-target.md).

-- +goose Up
-- One row for each NetBox object TrueUp manages: a link. An object has one ID
-- in main and in every branch, so one link serves every target. A request is
-- a row whose object NetBox hasn't got yet, which becomes a link in place.
--
-- Links outlive what they follow: nothing refers to sources or definitions
-- by a foreign key, and a link whose definition has gone, with its file or
-- its source, is orphaned until a person unlinks it.
CREATE TABLE links (
    -- Never reused, and kept when a request becomes a link.
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- The NetBox, by its URL as the client gives it: an object's ID means
    -- nothing in another NetBox.
    netbox_url text COLLATE "C" NOT NULL CHECK (netbox_url != ''),
    -- The object: its type, and its ID in NetBox, or NULL while requested.
    object_type text COLLATE "C" NOT NULL CHECK (object_type != ''),
    netbox_id bigint CHECK (netbox_id > 0),
    -- What it follows: a source's definition, or NetBox, which means "leave
    -- it as it is".
    follows text NOT NULL CHECK (follows IN ('definition', 'netbox')),
    -- The definition: its source and file, or for one the format derives,
    -- which has no file, '' and its identity as JSON, as definitions.identity
    -- holds it. A file's definition is followed whatever the file defines, so
    -- its identity is ''. All three are NULL for NetBox.
    source text COLLATE "C",
    path text COLLATE "C",
    identity text COLLATE "C",
    -- The object's identity as NetBox holds it, or would for a request,
    -- normalized, as JSON: what links are chosen and shown by. A cast that
    -- fails refuses the row too.
    object text NOT NULL CHECK (pg_catalog.json_typeof(object::pg_catalog.json) = 'object'),
    -- When it was requested, or NULL if it was linked at once, and when it
    -- was linked, or NULL while requested: never infinity, which nothing can
    -- read. Who did each is in the audit log.
    requested_at timestamptz CHECK (pg_catalog.isfinite(requested_at)),
    linked_at timestamptz CHECK (pg_catalog.isfinite(linked_at)),
    CHECK ((follows = 'definition') = (source IS NOT NULL)),
    CHECK ((source IS NULL) = (path IS NULL) AND (source IS NULL) = (identity IS NULL)),
    CHECK (
        source IS NULL
        OR (
            source != '' AND (path = '') != (identity = '')
            AND (identity = '' OR pg_catalog.json_typeof(identity::pg_catalog.json) = 'object')
        )
    ),
    CHECK ((netbox_id IS NULL) = (linked_at IS NULL)),
    CHECK (netbox_id IS NOT NULL OR (follows = 'definition' AND requested_at IS NOT NULL))
);

-- One link to each NetBox object.
CREATE UNIQUE INDEX links_by_object ON links (netbox_url, object_type, netbox_id)
WHERE netbox_id IS NOT NULL;
-- One link or request following each definition.
CREATE UNIQUE INDEX links_by_definition ON links (netbox_url, source, object_type, path, identity)
WHERE source IS NOT NULL;
-- A source's links, which is what selections and the audit log name.
CREATE INDEX links_by_source ON links (source, id);
