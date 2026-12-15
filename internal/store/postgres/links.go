package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/postgres/postgresdb"
)

// Links returns every recorded link and request.
func (s *Store) Links(ctx context.Context) ([]store.Link, error) {
	rows, err := s.q.ListLinks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the links: %w", withoutUser(err))
	}
	return linksOf(rows)
}

// ChangeLinks changes a NetBox's links in one transaction, which first locks
// the links table, so that other changes to links wait for it while reads go
// on, and then each source read's row, in the order of their names, as
// fetches, loads and removals of a source do, so that a load can't replace
// the definitions read before the changes commit. It reads committed data,
// whatever the server's default, so that once it holds the locks it sees what
// a change or load it waited for recorded.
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
	err = s.inTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(q *postgresdb.Queries) error {
		if err := q.LockLinks(ctx); err != nil {
			return fmt.Errorf("lock the links: %w", err)
		}
		if err := lockAndCheckLoads(ctx, q, run.Loads); err != nil {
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
		return nil, fmt.Errorf("change the links of NetBox %s: %w", run.NetBoxURL, withoutUser(err))
	}
	return made, nil
}

// applyLinkChanges makes changes, as PrepareLinkChanges returns them, and
// gives each link added its ID: removals first, then changes, then additions,
// so that a definition or object a change lets go can be taken up by another.
func applyLinkChanges(ctx context.Context, q *postgresdb.Queries, changes []store.LinkChange) error {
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
func checkApplying(ctx context.Context, q *postgresdb.Queries, netboxURL string, runID int64) error {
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
func applyLinkChange(ctx context.Context, q *postgresdb.Queries, c *store.LinkChange) error {
	l := c.Link
	follows, source, path, identity := followsColumns(l.Follows)
	var n int64
	var err error
	switch {
	case c.Remove:
		n, err = q.DeleteLink(ctx, l.ID)
	case c.Was != nil:
		n, err = q.UpdateLink(ctx, postgresdb.UpdateLinkParams{
			ID: l.ID, NetboxID: optionalID(l.NetBoxID), Follows: follows, Source: source, Path: path, Identity: identity,
			Object: l.Object, LinkedAt: timeColumn(l.LinkedAt), BranchSchemaID: nullText(l.BranchSchemaID),
		})
	default:
		c.Link.ID, err = q.InsertLink(ctx, postgresdb.InsertLinkParams{
			NetboxUrl: l.NetBoxURL, ObjectType: l.ObjectType, NetboxID: optionalID(l.NetBoxID),
			Follows: follows, Source: source, Path: path, Identity: identity, Object: l.Object,
			RequestedAt: timeColumn(l.RequestedAt), LinkedAt: timeColumn(l.LinkedAt), BranchSchemaID: nullText(l.BranchSchemaID),
		})
		return err
	}
	if err != nil {
		return err
	}
	if n != 1 {
		// The transaction holds the links' lock, and read the link.
		return fmt.Errorf("link #%d changed %d rows", l.ID, n)
	}
	return nil
}

// followsColumns returns what a link follows as the database holds it: the
// kind, and the source, path and identity, each NULL for NetBox.
func followsColumns(f store.Follows) (kind string, source, path, identity pgtype.Text) {
	if f.NetBox() {
		return "netbox", pgtype.Text{}, pgtype.Text{}, pgtype.Text{}
	}
	return "definition", pgtype.Text{String: f.Source, Valid: true}, pgtype.Text{String: f.Path, Valid: true},
		pgtype.Text{String: f.Identity, Valid: true}
}

// optionalID returns an ID as the database holds it, or NULL for 0.
func optionalID(id int64) pgtype.Int8 { return pgtype.Int8{Int64: id, Valid: id != 0} }

// timeColumn returns a time as the database holds it, or NULL for none.
func timeColumn(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: !t.IsZero()}
}

// linksOf returns links as the database holds them.
func linksOf(rows []postgresdb.Link) ([]store.Link, error) {
	out := make([]store.Link, len(rows))
	for i, r := range rows {
		l := store.Link{
			ID: r.ID, NetBoxURL: r.NetboxUrl, ObjectType: r.ObjectType, NetBoxID: r.NetboxID.Int64, Object: r.Object,
			BranchSchemaID: r.BranchSchemaID.String,
			Follows:        store.Follows{Source: r.Source.String, Path: r.Path.String, Identity: r.Identity.String},
		}
		for _, t := range []struct {
			to   *time.Time
			from pgtype.Timestamptz
		}{{&l.RequestedAt, r.RequestedAt}, {&l.LinkedAt, r.LinkedAt}} {
			if !t.from.Valid {
				continue
			}
			at, err := readTime(t.from)
			if err != nil {
				return nil, fmt.Errorf("link #%d: %w", r.ID, err)
			}
			*t.to = at
		}
		out[i] = l
	}
	return out, nil
}
