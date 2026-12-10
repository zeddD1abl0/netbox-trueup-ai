package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/sqlite/sqlitedb"
)

// Links returns every recorded link and request.
func (s *Store) Links(ctx context.Context) ([]store.Link, error) {
	rows, err := s.q.ListLinks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the links: %w", err)
	}
	return linksOf(rows)
}

// ChangeLinks changes a NetBox's links in one transaction, which holds
// SQLite's write lock from its start, so that loads and other changes to
// links wait for it, or it for them.
func (s *Store) ChangeLinks(ctx context.Context, by audit.By, run store.LinkRun, change func([]store.Link) ([]store.LinkChange, error)) ([]store.LinkChange, error) {
	by, err := store.PrepareBy(by)
	if err != nil {
		return nil, fmt.Errorf("change links: %w", err)
	}
	run, err = run.Prepare()
	if err != nil {
		return nil, fmt.Errorf("change links: %w", err)
	}
	var made []store.LinkChange
	err = s.inTx(ctx, nil, func(q *sqlitedb.Queries) error {
		if err := checkLoads(ctx, q, run.Loads); err != nil {
			return err
		}
		if err := checkApplying(ctx, q, run.NetBoxURL, 0); err != nil {
			return err
		}
		rows, err := q.ListNetBoxLinks(ctx, run.NetBoxURL)
		if err != nil {
			return fmt.Errorf("read the links: %w", err)
		}
		current, err := linksOf(rows)
		if err != nil {
			return err
		}
		changes, err := change(current)
		if err != nil {
			return err
		}
		if changes, err = store.PrepareLinkChanges(run, current, changes, time.Now()); err != nil {
			return err
		}
		if err := applyLinkChanges(ctx, q, changes); err != nil {
			return err
		}
		made = changes
		var events []audit.Event
		for _, c := range changes {
			if !c.Audited() {
				continue
			}
			e, err := store.LinkEvent(by, run, c)
			if err != nil {
				return err
			}
			events = append(events, e)
		}
		return insertEvents(ctx, q, events)
	})
	if err != nil {
		return nil, fmt.Errorf("change the links of NetBox %s: %w", run.NetBoxURL, err)
	}
	return made, nil
}

// applyLinkChanges makes changes, as PrepareLinkChanges returns them, and
// gives each link added its ID: removals first, then changes, then additions,
// so that a definition or object a change lets go can be taken up by another.
func applyLinkChanges(ctx context.Context, q *sqlitedb.Queries, changes []store.LinkChange) error {
	for _, pass := range []func(c *store.LinkChange) bool{
		func(c *store.LinkChange) bool { return c.Remove },
		func(c *store.LinkChange) bool { return !c.Remove && c.Was != nil },
		func(c *store.LinkChange) bool { return c.Was == nil },
	} {
		for i := range changes {
			if c := &changes[i]; pass(c) {
				if err := applyLinkChange(ctx, q, c); err != nil {
					return fmt.Errorf("%s: %w", c.Name, err)
				}
			}
		}
	}
	return nil
}

// checkApplying returns an error wrapping ErrApplying if a plan of a NetBox
// is being applied, or its apply was interrupted: of one run, if runID isn't
// 0, or of any.
func checkApplying(ctx context.Context, q *sqlitedb.Queries, netboxURL string, runID int64) error {
	rows, err := q.ListApplyingPlans(ctx, netboxURL)
	if err != nil {
		return fmt.Errorf("read the plans being applied: %w", err)
	}
	var ids []int64
	for _, r := range rows {
		if runID == 0 || r.RunID == runID {
			ids = append(ids, r.ID)
		}
	}
	return store.CheckApplying(ids)
}

// applyLinkChange makes one change, as PrepareLinkChanges returns it, and
// gives a link added its ID.
func applyLinkChange(ctx context.Context, q *sqlitedb.Queries, c *store.LinkChange) error {
	l := c.Link
	follows, source, path, identity := followsColumns(l.Follows)
	var n int64
	var err error
	switch {
	case c.Remove:
		n, err = q.DeleteLink(ctx, l.ID)
	case c.Was != nil:
		n, err = q.UpdateLink(ctx, sqlitedb.UpdateLinkParams{
			ID: l.ID, NetboxID: nullInt(l.NetBoxID), Follows: follows, Source: source, Path: path, Identity: identity,
			Object: l.Object, LinkedAt: timeColumn(l.LinkedAt), BranchSchemaID: nullString(l.BranchSchemaID),
		})
	default:
		c.Link.ID, err = q.InsertLink(ctx, sqlitedb.InsertLinkParams{
			NetboxUrl: l.NetBoxURL, ObjectType: l.ObjectType, NetboxID: nullInt(l.NetBoxID),
			Follows: follows, Source: source, Path: path, Identity: identity, Object: l.Object,
			RequestedAt: timeColumn(l.RequestedAt), LinkedAt: timeColumn(l.LinkedAt), BranchSchemaID: nullString(l.BranchSchemaID),
		})
		return err
	}
	if err != nil {
		return err
	}
	if n != 1 {
		// The transaction holds the write lock, and read the link.
		return fmt.Errorf("link #%d changed %d rows", l.ID, n)
	}
	return nil
}

// followsColumns returns what a link follows as the database holds it: the
// kind, and the source, path and identity, each NULL for NetBox.
func followsColumns(f store.Follows) (kind string, source, path, identity sql.NullString) {
	if f.NetBox() {
		return "netbox", sql.NullString{}, sql.NullString{}, sql.NullString{}
	}
	return "definition", sql.NullString{String: f.Source, Valid: true}, sql.NullString{String: f.Path, Valid: true},
		sql.NullString{String: f.Identity, Valid: true}
}

// timeColumn returns a time as the database holds it, or NULL for none.
func timeColumn(t time.Time) sql.NullString {
	if t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: t.UTC().Format(timeLayout), Valid: true}
}

// linksOf returns links as the database holds them.
func linksOf(rows []sqlitedb.Link) ([]store.Link, error) {
	out := make([]store.Link, len(rows))
	for i, r := range rows {
		l := store.Link{
			ID: r.ID, NetBoxURL: r.NetboxUrl, ObjectType: r.ObjectType, NetBoxID: r.NetboxID.Int64, Object: r.Object,
			BranchSchemaID: r.BranchSchemaID.String,
			Follows:        store.Follows{Source: r.Source.String, Path: r.Path.String, Identity: r.Identity.String},
		}
		for _, t := range []struct {
			to   *time.Time
			from sql.NullString
		}{{&l.RequestedAt, r.RequestedAt}, {&l.LinkedAt, r.LinkedAt}} {
			if !t.from.Valid {
				continue
			}
			at, err := parseTime(t.from.String)
			if err != nil {
				return nil, fmt.Errorf("link #%d: %w", r.ID, err)
			}
			*t.to = at
		}
		out[i] = l
	}
	return out, nil
}
