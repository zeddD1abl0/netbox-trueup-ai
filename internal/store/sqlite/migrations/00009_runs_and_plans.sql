-- Runs and the plans made in them: a person's work to true-up one target,
-- main or a branch, and what each plan would write to NetBox
-- (docs/architecture.md, "Linking, planning and applying";
-- docs/adr/0040-plan-in-runs-against-main-or-a-branch.md).

-- +goose Up
-- One row for each run. Who started and ended it is in the audit log.
CREATE TABLE runs (
    -- Never reused.
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    -- The NetBox, by its URL, as links key it.
    netbox_url TEXT NOT NULL CHECK (netbox_url != ''),
    -- The branch, by its schema ID, which never changes, with its NetBox ID
    -- and its name as the run's latest plan read it; all NULL for main.
    branch_schema_id TEXT CHECK (length(branch_schema_id) = 8 AND branch_schema_id NOT GLOB '*[^a-z0-9]*'),
    branch_id INTEGER CHECK (branch_id > 0),
    branch_name TEXT CHECK (branch_name != ''),
    state TEXT NOT NULL CHECK (state IN ('open', 'finished', 'abandoned')),
    started_at TEXT NOT NULL CHECK (started_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    -- When it was finished or abandoned, or NULL while it is open.
    ended_at TEXT CHECK (ended_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    CHECK ((branch_schema_id IS NULL) = (branch_id IS NULL) AND (branch_id IS NULL) = (branch_name IS NULL)),
    CHECK ((state = 'open') = (ended_at IS NULL))
) STRICT;

-- One open run for each target.
CREATE UNIQUE INDEX runs_open_by_target ON runs (netbox_url, coalesce(branch_schema_id, ''))
WHERE state = 'open';
CREATE INDEX runs_by_state ON runs (state, id);

-- One row for each plan: its number, as changelog messages name it, is its
-- ID, never reused.
CREATE TABLE plans (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    run_id INTEGER NOT NULL REFERENCES runs (id),
    -- Ready to apply, or superseded by a later plan of its run, closed when
    -- its run finished, or abandoned with it.
    state TEXT NOT NULL CHECK (state IN ('ready', 'superseded', 'closed', 'abandoned')),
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
    report TEXT NOT NULL CHECK (json_valid(report) AND json_type(report) = 'object')
) STRICT;

CREATE INDEX plans_by_run ON plans (run_id, id);
-- One plan ready to apply in each run: a new one supersedes it.
CREATE UNIQUE INDEX plans_ready_by_run ON plans (run_id) WHERE state = 'ready';

-- The sources a plan read: each one's snapshot and load, which applying it
-- checks.
CREATE TABLE plan_sources (
    plan_id INTEGER NOT NULL REFERENCES plans (id),
    source TEXT NOT NULL CHECK (source != ''),
    version TEXT NOT NULL,
    load_version TEXT NOT NULL,
    reader TEXT NOT NULL,
    settings TEXT NOT NULL,
    loaded_at TEXT NOT NULL CHECK (loaded_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    PRIMARY KEY (plan_id, source)
) STRICT;

-- The files a plan's definitions came from, each with its digest, which
-- applying it checks. Deleted, with the operations, once the plan can't be
-- applied.
CREATE TABLE plan_files (
    plan_id INTEGER NOT NULL REFERENCES plans (id),
    source TEXT NOT NULL CHECK (source != ''),
    path TEXT NOT NULL CHECK (path != ''),
    digest TEXT NOT NULL CHECK (digest != ''),
    PRIMARY KEY (plan_id, source, path)
) STRICT;

-- A plan's operations, in the order to apply them.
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
    PRIMARY KEY (plan_id, seq),
    CHECK ((kind = 'create') = (netbox_id IS NULL)),
    CHECK ((kind = 'link') = (body IS NULL)),
    CHECK (kind != 'update' OR (etag IS NULL) != (etag_from IS NULL)),
    CHECK (kind != 'link' OR etag IS NOT NULL),
    CHECK (kind != 'create' OR (etag IS NULL AND etag_from IS NULL)),
    CHECK (kind = 'create' OR new_link IS NULL),
    CHECK (link_id IS NULL OR new_link IS NULL)
) STRICT;

-- Every event about a run, a plan, or later what applying it writes, names
-- them, and the plan's change reference. The triggers that keep events from
-- changing cover the new columns too.
ALTER TABLE audit_events ADD COLUMN run_id INTEGER CHECK (run_id > 0);
ALTER TABLE audit_events ADD COLUMN plan_id INTEGER CHECK (plan_id > 0);
ALTER TABLE audit_events ADD COLUMN change_ref TEXT;
CREATE INDEX audit_events_by_run ON audit_events (run_id, id);
CREATE INDEX audit_events_by_plan ON audit_events (plan_id, id);
CREATE INDEX audit_events_by_change ON audit_events (change_ref, id);
