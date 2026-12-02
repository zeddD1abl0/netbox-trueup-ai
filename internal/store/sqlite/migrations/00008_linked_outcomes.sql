-- The outcomes of a definition compared with the NetBox object that the link
-- claiming its object names, by its ID: linked, and missing where NetBox
-- hasn't got that object (docs/architecture.md, "Comparison engine";
-- docs/adr/0038-compare-linked-objects-by-id.md).

-- +goose Up
-- A comparison's outcome may now be linked or missing as well. A missing
-- comparison's netbox_id is the linked object's, which NetBox hasn't got.
--
-- SQLite can't change a CHECK in place, so the table is made again, as 00006
-- made it, with the outcomes widened. Nothing refers to comparisons, so no
-- key breaks meanwhile.
CREATE TABLE comparisons_with_links (
    source TEXT NOT NULL REFERENCES snapshots (source),
    definition_id INTEGER NOT NULL,
    branch TEXT NOT NULL CHECK (
        branch = '' OR (length(branch) = 8 AND branch NOT GLOB '*[^a-z0-9]*')
    ),
    branch_name TEXT,
    branch_netbox_id INTEGER,
    source_version TEXT NOT NULL,
    compared_at TEXT NOT NULL CHECK (
        compared_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'
    ),
    netbox_url TEXT NOT NULL,
    netbox_version TEXT NOT NULL,
    outcome TEXT NOT NULL CHECK (outcome IN ('candidate', 'absent', 'conflict', 'linked', 'missing')),
    netbox_id INTEGER CHECK (netbox_id > 0),
    differences INTEGER NOT NULL CHECK (differences >= 0),
    result TEXT NOT NULL,
    PRIMARY KEY (source, definition_id, branch),
    FOREIGN KEY (source, definition_id) REFERENCES definitions (source, id),
    CHECK (
        (branch = '' AND branch_name IS NULL AND branch_netbox_id IS NULL)
        OR (
            branch != '' AND branch_name IS NOT NULL AND branch_name != ''
            AND branch_netbox_id IS NOT NULL AND branch_netbox_id > 0
        )
    )
) STRICT;

INSERT INTO comparisons_with_links (
    source, definition_id, branch, branch_name, branch_netbox_id,
    source_version, compared_at, netbox_url, netbox_version, outcome,
    netbox_id, differences, result
)
SELECT
    source, definition_id, branch, branch_name, branch_netbox_id,
    source_version, compared_at, netbox_url, netbox_version, outcome,
    netbox_id, differences, result
FROM comparisons;

DROP TABLE comparisons;
ALTER TABLE comparisons_with_links RENAME TO comparisons;
