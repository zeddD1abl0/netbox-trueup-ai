package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/postgres/postgresdb"
)

// Branches returns what TrueUp records of a NetBox's branches, in one
// read-only transaction, which sees them as of one moment.
func (s *Store) Branches(ctx context.Context, netboxURL string) ([]store.BranchRecord, error) {
	var out []store.BranchRecord
	err := s.inTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(q *postgresdb.Queries) error {
		var err error
		out, err = branchRecords(ctx, q, netboxURL)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read the branches of NetBox %s: %w", netboxURL, withoutUser(err))
	}
	return out, nil
}

// branchRecords reads what TrueUp records of a NetBox's branches.
func branchRecords(ctx context.Context, q *postgresdb.Queries, netboxURL string) ([]store.BranchRecord, error) {
	rows, err := q.ListBranches(ctx, netboxURL)
	if err != nil {
		return nil, fmt.Errorf("read the branches: %w", err)
	}
	recorded := make([]store.RecordedBranch, len(rows))
	for i, r := range rows {
		if recorded[i], err = branchOf(r); err != nil {
			return nil, err
		}
	}
	compared, err := comparedBranches(ctx, q, netboxURL)
	if err != nil {
		return nil, err
	}
	counts, err := q.CountBranchLinks(ctx, netboxURL)
	if err != nil {
		return nil, fmt.Errorf("count the links to objects only a branch holds: %w", err)
	}
	links := make(map[string]int, len(counts))
	for _, c := range counts {
		links[c.BranchSchemaID.String] = int(c.Links)
	}
	return store.CollectBranches(netboxURL, recorded, compared, links), nil
}

// comparedBranches reads the branches a NetBox's comparisons were made in,
// each once.
func comparedBranches(ctx context.Context, q *postgresdb.Queries, netboxURL string) ([]store.Branch, error) {
	rows, err := q.ListComparedBranches(ctx, netboxURL)
	if err != nil {
		return nil, fmt.Errorf("read the branches compared in: %w", err)
	}
	var out []store.Branch
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].SchemaID != r.Branch {
			out = append(out, store.Branch{SchemaID: r.Branch, NetBoxID: r.BranchNetboxID.Int64, Name: r.BranchName.String})
		}
	}
	return out, nil
}

// branchOf returns a branch as the database holds it.
func branchOf(r postgresdb.Branch) (store.RecordedBranch, error) {
	b := store.RecordedBranch{
		NetBoxURL: r.NetboxUrl, SchemaID: r.SchemaID, ID: r.NetboxID, Name: r.Name, State: r.State, MergedBy: r.MergedBy.String,
	}
	for _, t := range []struct {
		to   *time.Time
		from pgtype.Timestamptz
	}{{&b.CreatedAt, r.CreatedAt}, {&b.MergedAt, r.MergedAt}, {&b.RevertedAt, r.RevertedAt}, {&b.EndedAt, r.EndedAt}} {
		var err error
		if *t.to, err = optionalTime(t.from); err != nil {
			return store.RecordedBranch{}, fmt.Errorf("branch %s: %w", r.SchemaID, err)
		}
	}
	return b, nil
}

// getBranch reads a branch's record, or nil if it has none.
func getBranch(ctx context.Context, q *postgresdb.Queries, netboxURL, schemaID string) (*store.RecordedBranch, error) {
	r, err := q.GetBranch(ctx, postgresdb.GetBranchParams{NetboxUrl: netboxURL, SchemaID: schemaID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("read branch %s: %w", schemaID, err)
	}
	b, err := branchOf(r)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// optionalTimeText writes a time the database may not hold.
func optionalTimeText(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t, Valid: !t.IsZero()}
}

// putBranch records a branch, as Prepare returns it, given its record before,
// or nil: inserted, or updated if it changed.
func putBranch(ctx context.Context, q *postgresdb.Queries, b store.RecordedBranch, was *store.RecordedBranch) error {
	if was == nil {
		if err := q.InsertBranch(ctx, postgresdb.InsertBranchParams{
			NetboxUrl: b.NetBoxURL, SchemaID: b.SchemaID, NetboxID: b.ID, Name: b.Name, State: b.State,
			CreatedAt: optionalTimeText(b.CreatedAt), MergedAt: optionalTimeText(b.MergedAt), MergedBy: nullText(b.MergedBy),
			RevertedAt: optionalTimeText(b.RevertedAt), EndedAt: optionalTimeText(b.EndedAt),
		}); err != nil {
			return fmt.Errorf("record branch %s: %w", b.SchemaID, err)
		}
		return nil
	}
	if b.Same(*was) {
		return nil
	}
	n, err := q.UpdateBranch(ctx, postgresdb.UpdateBranchParams{
		NetboxID: b.ID, Name: b.Name, State: b.State, MergedAt: optionalTimeText(b.MergedAt), MergedBy: nullText(b.MergedBy),
		RevertedAt: optionalTimeText(b.RevertedAt), EndedAt: optionalTimeText(b.EndedAt), NetboxUrl: b.NetBoxURL, SchemaID: b.SchemaID,
	})
	if err != nil {
		return fmt.Errorf("record branch %s: %w", b.SchemaID, err)
	}
	if n != 1 {
		return fmt.Errorf("record branch %s: the update changed %d rows", b.SchemaID, n)
	}
	return nil
}

// recordRunBranch records the branch a plan's run is in, open, with the name
// and NetBox ID the plan read, and returns its record, with its record
// before if it was recorded deleted and is open again, or refuses one
// recorded merged or archived (store.RunTarget).
func recordRunBranch(ctx context.Context, q *postgresdb.Queries, t store.Target) (b store.RecordedBranch, restored *store.RecordedBranch, err error) {
	was, err := getBranch(ctx, q, t.NetBoxURL, t.BranchSchemaID)
	if err != nil {
		return store.RecordedBranch{}, nil, err
	}
	b, reopened, err := store.RunTarget(t, was)
	if err != nil {
		return store.RecordedBranch{}, nil, err
	}
	if b, err = b.Prepare(); err != nil {
		return store.RecordedBranch{}, nil, err
	}
	if reopened {
		restored = was
	}
	return b, restored, putBranch(ctx, q, b, was)
}

// attachBranches gives each run of items that is in a branch its branch's
// record (store.Run.Branch).
func attachBranches[T any](ctx context.Context, q *postgresdb.Queries, items []T, run func(*T) *store.Run) error {
	rows, err := q.ListAllBranches(ctx)
	if err != nil {
		return fmt.Errorf("read the branches: %w", err)
	}
	type key struct{ url, schema string }
	byBranch := make(map[key]store.RecordedBranch, len(rows))
	for _, r := range rows {
		b, err := branchOf(r)
		if err != nil {
			return err
		}
		byBranch[key{b.NetBoxURL, b.SchemaID}] = b
	}
	for i := range items {
		r := run(&items[i])
		if b, ok := byBranch[key{r.NetBoxURL, r.BranchSchemaID}]; ok && r.BranchSchemaID != "" {
			r.Branch = &b
		}
	}
	return nil
}

// branchLinks reads the links to objects only a branch holds, with the plan
// whose apply made each.
func branchLinks(ctx context.Context, q *postgresdb.Queries, netboxURL, schemaID string) ([]store.BranchLink, error) {
	rows, err := q.ListBranchLinks(ctx, postgresdb.ListBranchLinksParams{NetboxUrl: netboxURL, BranchSchemaID: nullText(schemaID)})
	if err != nil {
		return nil, fmt.Errorf("read the links to objects only branch %s holds: %w", schemaID, err)
	}
	links, err := linksOf(rows)
	if err != nil {
		return nil, err
	}
	ops, err := q.ListBranchWrites(ctx, postgresdb.ListBranchWritesParams{NetboxUrl: netboxURL, BranchSchemaID: nullText(schemaID)})
	if err != nil {
		return nil, fmt.Errorf("read the writes of branch %s's runs: %w", schemaID, err)
	}
	writes := make([]store.BranchWrite, len(ops))
	for i, o := range ops {
		writes[i] = store.BranchWrite{PlanID: o.PlanID, RunID: o.RunID, ChangeRef: o.ChangeRef.String, ObjectType: o.ObjectType, NetBoxID: o.MadeID}
	}
	return store.MadeBy(links, writes), nil
}

// FollowBranch follows a branch in one transaction, which first locks the
// links table, as ChangeLinks does, so that changes to links, plans and
// applies wait for it, or it for them, and reads committed data.
func (s *Store) FollowBranch(ctx context.Context, by audit.By, f store.BranchFollow) (store.BranchFollowed, error) {
	by, err := store.PrepareBy(by)
	if err != nil {
		return store.BranchFollowed{}, fmt.Errorf("follow a branch: %w", err)
	}
	if err := f.Check(); err != nil {
		return store.BranchFollowed{}, fmt.Errorf("follow a branch: %w", err)
	}
	var out store.BranchFollowed
	err = s.inTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(q *postgresdb.Queries) error {
		out = store.BranchFollowed{}
		if err := q.LockLinks(ctx); err != nil {
			return fmt.Errorf("lock the links: %w", err)
		}
		if err := checkApplying(ctx, q, f.NetBoxURL, 0); err != nil {
			return err
		}
		st, err := followState(ctx, q, f.NetBoxURL, f.SchemaID)
		if err != nil {
			return err
		}
		c, err := f.Decide(st)
		if err != nil {
			return fmt.Errorf("%w: %w", store.ErrFollowRefused, err)
		}
		b, err := store.CheckFollow(f, st, c)
		if err != nil {
			return fmt.Errorf("%w: %w", store.ErrFollowRefused, err)
		}
		after := st.Record.RecordedBranch
		if b != nil {
			after = *b
		}
		made := map[int64]store.BranchLink{}
		for _, l := range st.Links {
			made[l.Link.ID] = l
		}
		var events []audit.Event
		for _, id := range c.Promote {
			lc, e, err := store.PromoteChange(by, made[id], f.Name)
			if err != nil {
				return err
			}
			if err := applyLinkChange(ctx, q, &lc); err != nil {
				return fmt.Errorf("promote link #%d: %w", id, err)
			}
			out.Promoted = append(out.Promoted, lc)
			events = append(events, e)
		}
		for _, id := range c.GiveBack {
			lc, e, err := store.RevertChange(by, made[id], f.Name, store.GiveBackReason(after), 0)
			if err != nil {
				return err
			}
			if err := applyLinkChange(ctx, q, &lc); err != nil {
				return fmt.Errorf("give back link #%d: %w", id, err)
			}
			out.GivenBack = append(out.GivenBack, lc)
			events = append(events, e)
		}
		if c.EndRun != "" {
			e, err := endFollowedRun(ctx, q, by, *st.Run, c, &out)
			if err != nil {
				return err
			}
			events = append(events, e)
		}
		if c.RemoveComparisons {
			if out.Comparisons, err = q.DeleteBranchComparisons(ctx, postgresdb.DeleteBranchComparisonsParams{NetboxUrl: f.NetBoxURL, Branch: f.SchemaID}); err != nil {
				return fmt.Errorf("remove the comparisons in branch %s: %w", f.SchemaID, err)
			}
		}
		if b != nil {
			var was *store.RecordedBranch
			if st.Record.State != "" {
				was = &st.Record.RecordedBranch
			}
			if err := putBranch(ctx, q, *b, was); err != nil {
				return err
			}
		}
		if after.State != "" {
			out.Branch = after
		}
		if c.Event != "" {
			e, err := store.BranchEvent(by, after, c, len(out.Promoted), len(out.GivenBack), out.Run)
			if err != nil {
				return err
			}
			events = append([]audit.Event{e}, events...)
			out.Event = c.Event
		}
		return insertEvents(ctx, q, events)
	})
	if err != nil {
		return store.BranchFollowed{}, fmt.Errorf("follow branch %s of NetBox %s: %w", f.SchemaID, f.NetBoxURL, withoutUser(err))
	}
	return out, nil
}

// followState reads what TrueUp records of a branch, for following to decide
// from.
func followState(ctx context.Context, q *postgresdb.Queries, netboxURL, schemaID string) (store.FollowState, error) {
	var st store.FollowState
	was, err := getBranch(ctx, q, netboxURL, schemaID)
	if err != nil {
		return st, err
	}
	st.Record.RecordedBranch = store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: schemaID}
	if was != nil {
		st.Record.RecordedBranch = *was
	}
	compared, err := comparedBranches(ctx, q, netboxURL)
	if err != nil {
		return st, err
	}
	for _, b := range compared {
		if b.SchemaID == schemaID {
			st.Record.Compared = true
			if was == nil {
				st.Record.ID, st.Record.Name = b.NetBoxID, b.Name
			}
		}
	}
	if st.Links, err = branchLinks(ctx, q, netboxURL, schemaID); err != nil {
		return st, err
	}
	st.Record.Links = len(st.Links)
	r, err := q.GetOpenRun(ctx, postgresdb.GetOpenRunParams{NetboxUrl: netboxURL, BranchSchemaID: pgtype.Text{String: schemaID, Valid: true}})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return st, fmt.Errorf("read branch %s's open run: %w", schemaID, err)
	default:
		run, err := runOf(r)
		if err != nil {
			return st, err
		}
		run.Branch = was
		st.Run = &run
	}
	return st, nil
}

// endFollowedRun ends a branch's open run as following decided, with its
// ready plan, and returns its event.
func endFollowedRun(ctx context.Context, q *postgresdb.Queries, by audit.By, run store.Run, c store.FollowChange, out *store.BranchFollowed) (audit.Event, error) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	n, err := q.EndRun(ctx, postgresdb.EndRunParams{State: c.EndRun, EndedAt: pgtype.Timestamptz{Time: now, Valid: true}, ID: run.ID})
	if err != nil {
		return audit.Event{}, fmt.Errorf("run %d: %w", run.ID, err)
	}
	if n != 1 {
		// The transaction holds the links' lock, and read the run open.
		return audit.Event{}, fmt.Errorf("run %d: ending it changed %d rows", run.ID, n)
	}
	run.State, run.EndedAt = c.EndRun, now
	plans, err := endReadyPlan(ctx, q, run.ID, store.EndedPlanState(c.EndRun))
	if err != nil {
		return audit.Event{}, err
	}
	var planID int64
	var changeRef string
	if len(plans) == 1 {
		p, err := q.GetPlan(ctx, plans[0])
		if err != nil {
			return audit.Event{}, fmt.Errorf("plan %d: %w", plans[0], err)
		}
		planID, changeRef = p.ID, p.ChangeRef.String
	}
	out.Run, out.Plans = &run, plans
	return store.RunEvent(by, store.EndAction(c.EndRun), run, planID, changeRef, plans, c.Reason)
}

// StartBranchCreate records a branch's create as started, and returns its
// event's ID.
func (s *Store) StartBranchCreate(ctx context.Context, c store.BranchCreate) (int64, error) {
	if err := c.Check(); err != nil {
		return 0, fmt.Errorf("record a branch's create: %w", err)
	}
	var id int64
	err := s.inTx(ctx, pgx.TxOptions{}, func(q *postgresdb.Queries) error {
		ids, err := insertEventIDs(ctx, q, []audit.Event{c.Event})
		if err != nil {
			return err
		}
		id = ids[0]
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("record a branch's create: %w", withoutUser(err))
	}
	return id, nil
}

// CompleteBranchCreate records a branch's create done, with the branch it
// made, in one transaction, which locks the links table first, as RecordPlan
// does, since both record branches.
func (s *Store) CompleteBranchCreate(ctx context.Context, c store.BranchCreated) error {
	c, err := c.Prepare()
	if err != nil {
		return fmt.Errorf("record a branch created: %w", err)
	}
	err = s.inTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(q *postgresdb.Queries) error {
		if err := q.LockLinks(ctx); err != nil {
			return fmt.Errorf("lock the links: %w", err)
		}
		if b := c.Branch; b != nil {
			was, err := getBranch(ctx, q, b.NetBoxURL, b.SchemaID)
			if err != nil {
				return err
			}
			if was == nil {
				if err := putBranch(ctx, q, *b, nil); err != nil {
					return err
				}
			} else if _, err := q.SetBranchCreated(ctx, postgresdb.SetBranchCreatedParams{
				CreatedAt: optionalTimeText(b.CreatedAt), NetboxUrl: b.NetBoxURL, SchemaID: b.SchemaID,
			}); err != nil {
				return fmt.Errorf("record branch %s as TrueUp's: %w", b.SchemaID, err)
			}
		}
		return insertEvents(ctx, q, []audit.Event{c.Event})
	})
	if err != nil {
		return fmt.Errorf("record a branch created: %w", withoutUser(err))
	}
	return nil
}
