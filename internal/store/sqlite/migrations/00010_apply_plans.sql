-- Applying plans: what each apply did, each write it sent with its result,
-- and links to objects a run created in its branch, which only that branch
-- holds (docs/architecture.md, "Linking, planning and applying";
-- docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md).

-- +goose Up
-- A plan may now be applying, which it stays if its apply is interrupted,
-- and then applied, stale or failed, which it stays: an applied plan keeps
-- its operations and their results for good.
--
-- SQLite can't change a CHECK in place, so plans is made again, with the
-- states widened and its apply's columns. Dropping a table whose rows others
-- refer to would break their keys for good, as SQLite counts each broken key
-- and checks the count when the transaction commits; so the rows that refer
-- to plans are set aside, and put back once the new table takes its name.
-- plan_operations is made again too, with its results' columns and checks.
CREATE TABLE plans_applied (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id INTEGER NOT NULL REFERENCES runs (id),
    -- Ready to apply, or superseded by a later plan of its run, closed when
    -- its run finished, or abandoned with it; or being applied, or whose
    -- apply was interrupted, and then applied, stale when NetBox changed
    -- since it was built, or failed.
    state TEXT NOT NULL CHECK (
        state IN ('ready', 'superseded', 'closed', 'abandoned', 'applying', 'applied', 'stale', 'failed')
    ),
    -- The change reference its plan command was given, such as a ticket's
    -- number or URL, or NULL.
    change_ref TEXT CHECK (change_ref != ''),
    built_at TEXT NOT NULL CHECK (built_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    -- NetBox's version as it was read, and TrueUp's release that built it.
    netbox_version TEXT NOT NULL,
    release TEXT NOT NULL CHECK (release != ''),
    -- What it covered, what it counts, and what it blocked and reported,
    -- with the reasons, each as a JSON object.
    scope TEXT NOT NULL CHECK (json_valid(scope) AND json_type(scope) = 'object'),
    counts TEXT NOT NULL CHECK (json_valid(counts) AND json_type(counts) = 'object'),
    report TEXT NOT NULL CHECK (json_valid(report) AND json_type(report) = 'object'),
    -- When its apply started, with the plan.applied event recorded as
    -- started, and when it ended; NULL for a plan never applied.
    apply_started_at TEXT CHECK (apply_started_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    apply_event_id INTEGER CHECK (apply_event_id > 0),
    apply_ended_at TEXT CHECK (apply_ended_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    -- Why its apply stopped, the operation it stopped at, if it stopped at
    -- one, and what went wrong.
    stop_reason TEXT CHECK (
        stop_reason IN ('stale', 'refused', 'not_sent', 'uncertain', 'interrupted', 'stopped')
    ),
    stopped_at INTEGER CHECK (stopped_at > 0),
    stop_error TEXT CHECK (stop_error != ''),
    CHECK ((apply_started_at IS NOT NULL) = (state IN ('applying', 'applied', 'stale', 'failed'))),
    CHECK ((apply_event_id IS NULL) = (apply_started_at IS NULL)),
    CHECK ((apply_ended_at IS NOT NULL) = (state IN ('applied', 'stale', 'failed'))),
    CHECK ((stop_reason IS NOT NULL) = (state IN ('stale', 'failed'))),
    CHECK ((state = 'stale') = (stop_reason IS NOT NULL AND stop_reason = 'stale')),
    CHECK ((stop_error IS NULL) = (stop_reason IS NULL)),
    CHECK (stopped_at IS NULL OR stop_reason IS NOT NULL)
) STRICT;

INSERT INTO plans_applied (
    id, run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report
)
SELECT id, run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report
FROM plans;

-- Plan numbers are never reused: the new table carries on from the old
-- one's sequence, which may be past its last row.
INSERT INTO sqlite_sequence (name, seq)
SELECT 'plans_applied', 0
WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = 'plans_applied');
UPDATE sqlite_sequence
SET seq = (SELECT max(seq) FROM sqlite_sequence WHERE name IN ('plans', 'plans_applied'))
WHERE name = 'plans_applied';

CREATE TABLE plan_sources_kept AS SELECT * FROM plan_sources;
CREATE TABLE plan_files_kept AS SELECT * FROM plan_files;
CREATE TABLE plan_operations_kept AS SELECT * FROM plan_operations;
DELETE FROM plan_sources;
DELETE FROM plan_files;
DROP TABLE plan_operations;

DROP TABLE plans;
ALTER TABLE plans_applied RENAME TO plans;
CREATE INDEX plans_by_run ON plans (run_id, id);
-- One plan ready to apply in each run: a new one supersedes it.
CREATE UNIQUE INDEX plans_ready_by_run ON plans (run_id) WHERE state = 'ready';
-- The plans being applied, or whose apply was interrupted, which recovery
-- looks for.
CREATE INDEX plans_applying ON plans (id) WHERE state = 'applying';

INSERT INTO plan_sources SELECT * FROM plan_sources_kept;
INSERT INTO plan_files SELECT * FROM plan_files_kept;
DROP TABLE plan_sources_kept;
DROP TABLE plan_files_kept;

-- A plan's operations, in the order to apply them, each with its result.
CREATE TABLE plan_operations (
    plan_id INTEGER NOT NULL REFERENCES plans (id),
    -- Its number in the plan, from 1, which placeholders name.
    seq INTEGER NOT NULL CHECK (seq > 0),
    kind TEXT NOT NULL CHECK (kind IN ('create', 'update', 'link')),
    -- The type of the object written, the identity of the object it is
    -- for, as JSON, and the path of the template written in it, or ''.
    object_type TEXT NOT NULL CHECK (object_type != ''),
    object TEXT NOT NULL CHECK (json_valid(object) AND json_type(object) = 'object'),
    path TEXT NOT NULL,
    -- The object updated or linked.
    netbox_id INTEGER CHECK (netbox_id > 0),
    -- The link or request it acts for, as it was read: no key, since links
    -- can go. A prerequisite's create carries instead, as JSON, what the
    -- link it adds follows.
    link_id INTEGER CHECK (link_id > 0),
    new_link TEXT CHECK (json_valid(new_link) AND json_type(new_link) = 'object'),
    -- The object's ETag as it was read, or the number of the earlier
    -- operation whose answer gives it.
    etag TEXT CHECK (etag != ''),
    etag_from INTEGER CHECK (etag_from > 0 AND etag_from < seq),
    -- What is sent, with placeholders, and what an update changes.
    body TEXT CHECK (json_valid(body) AND json_type(body) = 'object'),
    changes TEXT NOT NULL CHECK (json_valid(changes) AND json_type(changes) = 'array'),
    -- The definition it comes from.
    source TEXT,
    file TEXT,
    -- What became of it when its plan was applied: NULL if it wasn't
    -- reached, started while its write may be in flight, and then its
    -- result.
    result TEXT CHECK (
        result IN ('started', 'succeeded', 'stale', 'refused', 'not_sent', 'uncertain', 'not_made')
    ),
    -- Its write's object.created or object.updated event recorded as
    -- started, and when; NULL for an operation that sent nothing.
    event_id INTEGER CHECK (event_id > 0),
    started_at TEXT CHECK (started_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    -- When its result was recorded.
    done_at TEXT CHECK (done_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    -- The object a create made, NetBox's request ID, and what went wrong.
    written_id INTEGER CHECK (written_id > 0),
    request_id TEXT CHECK (request_id != ''),
    error TEXT CHECK (error != ''),
    PRIMARY KEY (plan_id, seq),
    CHECK ((kind = 'create') = (netbox_id IS NULL)),
    CHECK ((kind = 'link') = (body IS NULL)),
    CHECK (kind != 'update' OR (etag IS NULL) != (etag_from IS NULL)),
    CHECK (kind != 'link' OR etag IS NOT NULL),
    CHECK (kind != 'create' OR (etag IS NULL AND etag_from IS NULL)),
    CHECK (kind = 'create' OR new_link IS NULL),
    CHECK (link_id IS NULL OR new_link IS NULL),
    CHECK ((event_id IS NULL) = (started_at IS NULL)),
    CHECK (result IS NOT NULL OR (event_id IS NULL AND done_at IS NULL AND request_id IS NULL)),
    CHECK (result IS NULL OR (result = 'started') = (done_at IS NULL)),
    CHECK (result IS NULL OR result != 'started' OR event_id IS NOT NULL),
    CHECK (kind != 'link' OR event_id IS NULL),
    CHECK (written_id IS NULL OR (kind = 'create' AND result = 'succeeded')),
    CHECK ((error IS NOT NULL) = (result IS NOT NULL AND result NOT IN ('started', 'succeeded')))
) STRICT;

INSERT INTO plan_operations (
    plan_id, seq, kind, object_type, object, path, netbox_id, link_id, new_link,
    etag, etag_from, body, changes, source, file
)
SELECT
    plan_id, seq, kind, object_type, object, path, netbox_id, link_id, new_link,
    etag, etag_from, body, changes, source, file
FROM plan_operations_kept;
DROP TABLE plan_operations_kept;

-- The branch, by its schema ID, that alone holds a linked object a run
-- created in it, or NULL for a link that serves main and every branch.
ALTER TABLE links ADD COLUMN branch_schema_id TEXT CHECK (
    branch_schema_id IS NULL
    OR (length(branch_schema_id) = 8 AND branch_schema_id NOT GLOB '*[^a-z0-9]*' AND netbox_id IS NOT NULL)
);
CREATE INDEX links_by_branch ON links (branch_schema_id) WHERE branch_schema_id IS NOT NULL;
