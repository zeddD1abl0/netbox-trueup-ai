package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/sqlite/sqlitedb"
)

// RecordPlan records a plan in one transaction, which holds SQLite's write
// lock from its start, so that loads, changes to links and other plans wait
// for it, or it for them.
func (s *Store) RecordPlan(ctx context.Context, by audit.By, run store.PlanRun) (store.PlanRecorded, error) {
	by, err := store.PrepareBy(by)
	if err != nil {
		return store.PlanRecorded{}, fmt.Errorf("record a plan: %w", err)
	}
	if run, err = run.Prepare(); err != nil {
		return store.PlanRecorded{}, fmt.Errorf("record a plan: %w", err)
	}
	var out store.PlanRecorded
	err = s.inTx(ctx, nil, func(q *sqlitedb.Queries) error {
		out = store.PlanRecorded{}
		if err := checkLoads(ctx, q, run.Loads); err != nil {
			return err
		}
		rows, err := q.ListNetBoxLinks(ctx, run.Target.NetBoxURL)
		if err != nil {
			return fmt.Errorf("read the links: %w", err)
		}
		current, err := linksOf(rows)
		if err != nil {
			return err
		}
		if err := store.CheckLinks(run.Links, current); err != nil {
			return err
		}
		t := run.Target
		now := time.Now().UTC().Truncate(time.Microsecond)
		r, err := q.GetOpenRun(ctx, sqlitedb.GetOpenRunParams{NetboxUrl: t.NetBoxURL, BranchSchemaID: sql.NullString{String: t.BranchSchemaID, Valid: true}})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !run.Start {
				return nil
			}
			id, err := q.InsertRun(ctx, sqlitedb.InsertRunParams{
				NetboxUrl: t.NetBoxURL, BranchSchemaID: nullString(t.BranchSchemaID), BranchID: nullInt(t.BranchID),
				BranchName: nullString(t.BranchName), StartedAt: now.Format(timeLayout),
			})
			if err != nil {
				return fmt.Errorf("start a run: %w", err)
			}
			out.Run = store.Run{ID: id, Target: t, State: store.RunOpen, StartedAt: now}
			out.Started = true
		case err != nil:
			return fmt.Errorf("read the open run: %w", err)
		default:
			if out.Run, err = runOf(r); err != nil {
				return err
			}
			if err := checkApplying(ctx, q, t.NetBoxURL, r.ID); err != nil {
				return err
			}
			if out.Run.BranchID != t.BranchID || out.Run.BranchName != t.BranchName {
				if err := q.RenameRunBranch(ctx, sqlitedb.RenameRunBranchParams{BranchID: nullInt(t.BranchID), BranchName: nullString(t.BranchName), ID: r.ID}); err != nil {
					return fmt.Errorf("run %d: record its branch's name: %w", r.ID, err)
				}
				out.Run.Target = t
			}
			ended, err := endReadyPlan(ctx, q, r.ID, store.PlanSuperseded)
			if err != nil {
				return err
			}
			if len(ended) > 0 {
				out.Superseded = ended[0]
			}
		}
		if t.BranchSchemaID != "" {
			b, restored, err := recordRunBranch(ctx, q, t)
			if err != nil {
				return err
			}
			out.Run.Branch, out.Restored = &b, restored
		}
		p := run.Plan
		p.RunID, p.State = out.Run.ID, store.PlanReady
		if p.ID, err = insertPlan(ctx, q, p); err != nil {
			return err
		}
		var events []audit.Event
		if out.Started {
			e, err := store.RunEvent(by, audit.RunStarted, out.Run, p.ID, p.ChangeRef, nil, "")
			if err != nil {
				return err
			}
			events = append(events, e)
		}
		if out.Restored != nil {
			e, err := store.RestoredEvent(by, *out.Run.Branch, *out.Restored, out.Run)
			if err != nil {
				return err
			}
			events = append(events, e)
		}
		e, err := store.PlanEvent(by, out.Run, p, out.Superseded)
		if err != nil {
			return err
		}
		out.PlanID = p.ID
		return insertEvents(ctx, q, append(events, e))
	})
	if err != nil {
		return store.PlanRecorded{}, fmt.Errorf("record a plan of NetBox %s: %w", run.Target.NetBoxURL, err)
	}
	return out, nil
}

// checkLoads checks that each source's latest load is still the one read.
func checkLoads(ctx context.Context, q *sqlitedb.Queries, loads []store.SourceLoad) error {
	for _, l := range loads {
		status, err := loadStatus(ctx, q, l.Source)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("source %s: %w: it has no snapshot", l.Source, store.ErrSnapshotChanged)
		} else if err != nil {
			return fmt.Errorf("source %s: %w", l.Source, err)
		}
		if err := l.Check(status); err != nil {
			return fmt.Errorf("source %s: %w", l.Source, err)
		}
	}
	return nil
}

// insertPlan inserts a plan, with its sources, files and operations, and
// returns its ID.
func insertPlan(ctx context.Context, q *sqlitedb.Queries, p store.Plan) (int64, error) {
	id, err := q.InsertPlan(ctx, sqlitedb.InsertPlanParams{
		RunID: p.RunID, ChangeRef: nullString(p.ChangeRef), BuiltAt: p.BuiltAt.Format(timeLayout), NetboxVersion: p.NetBoxVersion,
		Release: p.Release, Scope: string(p.Scope), Counts: string(p.Counts), Report: string(p.Report),
	})
	if err != nil {
		return 0, fmt.Errorf("insert the plan: %w", err)
	}
	for _, src := range p.Sources {
		if err := q.InsertPlanSource(ctx, sqlitedb.InsertPlanSourceParams{
			PlanID: id, Source: src.Source, Version: src.Version, LoadVersion: src.Loaded.Version, Reader: src.Loaded.Reader,
			Settings: src.Loaded.Settings, LoadedAt: src.LoadedAt.Format(timeLayout),
		}); err != nil {
			return 0, fmt.Errorf("plan %d: source %s: %w", id, src.Source, err)
		}
	}
	for _, f := range p.Files {
		if err := q.InsertPlanFile(ctx, sqlitedb.InsertPlanFileParams{PlanID: id, Source: f.Source, Path: f.Path, Digest: f.Digest}); err != nil {
			return 0, fmt.Errorf("plan %d: file %s of source %s: %w", id, f.Path, f.Source, err)
		}
	}
	for _, op := range p.Operations {
		newLink, err := newLinkColumn(op.NewLink)
		if err != nil {
			return 0, fmt.Errorf("plan %d: operation %d: %w", id, op.Seq, err)
		}
		body := sql.NullString{String: string(op.Body), Valid: op.Body != nil}
		if err := q.InsertPlanOperation(ctx, sqlitedb.InsertPlanOperationParams{
			PlanID: id, Seq: op.Seq, Kind: op.Kind, ObjectType: op.ObjectType, Object: op.Object, Path: op.Path,
			NetboxID: nullInt(op.NetBoxID), LinkID: nullInt(op.LinkID), NewLink: newLink, Etag: nullString(op.ETag),
			EtagFrom: nullInt(op.ETagFrom), Body: body, Changes: string(op.Changes), Source: nullString(op.Source), File: nullString(op.File),
		}); err != nil {
			return 0, fmt.Errorf("plan %d: operation %d: %w", id, op.Seq, err)
		}
	}
	return id, nil
}

// newLinkColumn writes what a prerequisite's link follows, or NULL.
func newLinkColumn(f *store.Follows) (sql.NullString, error) {
	if f == nil {
		return sql.NullString{}, nil
	}
	s, err := store.FollowsColumn(*f)
	return sql.NullString{String: s, Valid: true}, err
}

// endReadyPlan ends a run's ready plan, if it has one, in a state, deleting
// its operations and files, and returns it.
func endReadyPlan(ctx context.Context, q *sqlitedb.Queries, runID int64, state string) ([]int64, error) {
	ended, err := q.EndReadyPlan(ctx, sqlitedb.EndReadyPlanParams{State: state, RunID: runID})
	if err != nil {
		return nil, fmt.Errorf("run %d: end its ready plan: %w", runID, err)
	}
	for _, id := range ended {
		if err := q.DeletePlanOperations(ctx, id); err != nil {
			return nil, fmt.Errorf("plan %d: delete its operations: %w", id, err)
		}
		if err := q.DeletePlanFiles(ctx, id); err != nil {
			return nil, fmt.Errorf("plan %d: delete its files: %w", id, err)
		}
	}
	return ended, nil
}

// EndRun finishes or abandons a run in one transaction.
func (s *Store) EndRun(ctx context.Context, by audit.By, end store.RunEnd) (store.RunEnded, error) {
	by, err := store.PrepareBy(by)
	if err != nil {
		return store.RunEnded{}, fmt.Errorf("end a run: %w", err)
	}
	if err := end.Check(); err != nil {
		return store.RunEnded{}, fmt.Errorf("end a run: %w", err)
	}
	var out store.RunEnded
	err = s.inTx(ctx, nil, func(q *sqlitedb.Queries) error {
		r, err := findRunToEnd(ctx, q, end)
		if err != nil {
			return err
		}
		run, err := runOf(r)
		if err != nil {
			return err
		}
		if err := checkApplying(ctx, q, run.NetBoxURL, run.ID); err != nil {
			return err
		}
		if run.BranchSchemaID != "" {
			if run.Branch, err = getBranch(ctx, q, run.NetBoxURL, run.BranchSchemaID); err != nil {
				return err
			}
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		n, err := q.EndRun(ctx, sqlitedb.EndRunParams{State: end.State, EndedAt: sql.NullString{String: now.Format(timeLayout), Valid: true}, ID: r.ID})
		if err != nil {
			return fmt.Errorf("run %d: %w", r.ID, err)
		}
		if n != 1 {
			// The transaction holds the write lock, and read the run open.
			return fmt.Errorf("run %d: ending it changed %d rows", r.ID, n)
		}
		run.State, run.EndedAt = end.State, now
		plans, err := endReadyPlan(ctx, q, r.ID, store.EndedPlanState(end.State))
		if err != nil {
			return err
		}
		var planID int64
		var changeRef string
		if len(plans) == 1 {
			p, err := q.GetPlan(ctx, plans[0])
			if err != nil {
				return fmt.Errorf("plan %d: %w", plans[0], err)
			}
			planID, changeRef = p.ID, p.ChangeRef.String
		}
		e, err := store.RunEvent(by, store.EndAction(end.State), run, planID, changeRef, plans, "")
		if err != nil {
			return err
		}
		out = store.RunEnded{Run: run, Plans: plans}
		events := []audit.Event{e}
		if end.State == store.RunAbandoned && run.BranchSchemaID != "" {
			links, err := branchLinks(ctx, q, run.NetBoxURL, run.BranchSchemaID)
			if err != nil {
				return err
			}
			for _, l := range links {
				if l.RunID != run.ID {
					// Another run of the branch made it, and finished.
					continue
				}
				c, e, err := store.RevertChange(by, l, end.Name, store.ReasonRunAbandoned, run.ID)
				if err != nil {
					return err
				}
				if err := applyLinkChange(ctx, q, &c); err != nil {
					return fmt.Errorf("give back link #%d: %w", l.Link.ID, err)
				}
				out.Reverted = append(out.Reverted, c)
				events = append(events, e)
			}
		}
		return insertEvents(ctx, q, events)
	})
	if err != nil {
		return store.RunEnded{}, fmt.Errorf("end a run: %w", err)
	}
	return out, nil
}

// findRunToEnd finds the open run a RunEnd chooses.
func findRunToEnd(ctx context.Context, q *sqlitedb.Queries, end store.RunEnd) (sqlitedb.Run, error) {
	switch {
	case end.ID != 0:
		r, err := q.GetRun(ctx, end.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return sqlitedb.Run{}, fmt.Errorf("%w: run %d isn't recorded", store.ErrNoOpenRun, end.ID)
		} else if err != nil {
			return sqlitedb.Run{}, fmt.Errorf("read run %d: %w", end.ID, err)
		}
		if end.NetBoxURL != "" && r.NetboxUrl != end.NetBoxURL {
			return sqlitedb.Run{}, fmt.Errorf("%w: run %d is of NetBox %s", store.ErrNoOpenRun, end.ID, r.NetboxUrl)
		}
		if r.State != store.RunOpen {
			return sqlitedb.Run{}, fmt.Errorf("%w: run %d is %s already", store.ErrNoOpenRun, end.ID, r.State)
		}
		return r, nil
	case end.BranchName == "":
		r, err := q.GetOpenRun(ctx, sqlitedb.GetOpenRunParams{NetboxUrl: end.NetBoxURL, BranchSchemaID: sql.NullString{Valid: true}})
		if errors.Is(err, sql.ErrNoRows) {
			return sqlitedb.Run{}, fmt.Errorf("%w: no run of main is open", store.ErrNoOpenRun)
		} else if err != nil {
			return sqlitedb.Run{}, fmt.Errorf("read main's open run: %w", err)
		}
		return r, nil
	}
	rs, err := q.ListOpenRunsByBranchName(ctx, sqlitedb.ListOpenRunsByBranchNameParams{NetboxUrl: end.NetBoxURL, BranchName: nullString(end.BranchName)})
	switch {
	case err != nil:
		return sqlitedb.Run{}, fmt.Errorf("read the open runs of branch %s: %w", end.BranchName, err)
	case len(rs) == 0:
		return sqlitedb.Run{}, fmt.Errorf("%w: no run of a branch named %s is open", store.ErrNoOpenRun, end.BranchName)
	case len(rs) > 1:
		return sqlitedb.Run{}, fmt.Errorf("%w: %d open runs are of branches named %s: name one by its ID", store.ErrSeveralOpenRuns, len(rs), end.BranchName)
	}
	return rs[0], nil
}

// Runs returns every run, with its plans, in one read-only transaction.
func (s *Store) Runs(ctx context.Context) ([]store.Run, error) {
	var out []store.Run
	err := s.inTx(ctx, &sql.TxOptions{ReadOnly: true}, func(q *sqlitedb.Queries) error {
		rows, err := q.ListRuns(ctx)
		if err != nil {
			return err
		}
		plans, err := q.ListPlans(ctx)
		if err != nil {
			return err
		}
		byRun := map[int64][]store.PlanSummary{}
		for _, p := range plans {
			at, err := parseTime(p.BuiltAt)
			if err != nil {
				return fmt.Errorf("plan %d: %w", p.ID, err)
			}
			byRun[p.RunID] = append(byRun[p.RunID], store.PlanSummary{ID: p.ID, State: p.State, ChangeRef: p.ChangeRef.String, BuiltAt: at})
		}
		out = make([]store.Run, len(rows))
		for i, r := range rows {
			if out[i], err = runOf(r); err != nil {
				return err
			}
			out[i].Plans = byRun[r.ID]
		}
		return attachBranches(ctx, q, out, func(r *store.Run) *store.Run { return r })
	})
	if err != nil {
		return nil, fmt.Errorf("list the runs: %w", err)
	}
	return out, nil
}

// Plan returns a plan whole, in one read-only transaction.
func (s *Store) Plan(ctx context.Context, id int64) (store.Plan, error) {
	var p store.Plan
	err := s.inTx(ctx, &sql.TxOptions{ReadOnly: true}, func(q *sqlitedb.Queries) error {
		var err error
		p, err = readPlan(ctx, q, id)
		return err
	})
	if err != nil {
		return store.Plan{}, fmt.Errorf("read plan %d: %w", id, err)
	}
	return p, nil
}

// readPlan reads a plan whole, or returns ErrNotFound.
func readPlan(ctx context.Context, q *sqlitedb.Queries, id int64) (store.Plan, error) {
	r, err := q.GetPlan(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Plan{}, store.ErrNotFound
	} else if err != nil {
		return store.Plan{}, err
	}
	p, err := planOf(r)
	if err != nil {
		return store.Plan{}, err
	}
	sources, err := q.ListPlanSources(ctx, id)
	if err != nil {
		return store.Plan{}, err
	}
	for _, src := range sources {
		at, err := parseTime(src.LoadedAt)
		if err != nil {
			return store.Plan{}, fmt.Errorf("source %s: %w", src.Source, err)
		}
		p.Sources = append(p.Sources, store.PlanSource{Version: src.Version, SourceLoad: store.SourceLoad{
			Source: src.Source, Loaded: store.LoadKey{Version: src.LoadVersion, Reader: src.Reader, Settings: src.Settings}, LoadedAt: at,
		}})
	}
	files, err := q.ListPlanFiles(ctx, id)
	if err != nil {
		return store.Plan{}, err
	}
	for _, f := range files {
		p.Files = append(p.Files, store.PlanFile{Source: f.Source, Path: f.Path, Digest: f.Digest})
	}
	ops, err := q.ListPlanOperations(ctx, id)
	if err != nil {
		return store.Plan{}, err
	}
	for _, o := range ops {
		op, err := operationOf(o)
		if err != nil {
			return store.Plan{}, err
		}
		p.Operations = append(p.Operations, op)
	}
	return p, nil
}

// planOf returns a plan as the database holds it, without what it holds.
func planOf(r sqlitedb.Plan) (store.Plan, error) {
	at, err := parseTime(r.BuiltAt)
	if err != nil {
		return store.Plan{}, err
	}
	p := store.Plan{
		ID: r.ID, RunID: r.RunID, State: r.State, ChangeRef: r.ChangeRef.String, BuiltAt: at, NetBoxVersion: r.NetboxVersion,
		Release: r.Release, Scope: json.RawMessage(r.Scope), Counts: json.RawMessage(r.Counts), Report: json.RawMessage(r.Report),
		Apply: store.Apply{
			EventID: r.ApplyEventID.Int64, StopReason: r.StopReason.String, StoppedAt: r.StoppedAt.Int64, StopError: r.StopError.String,
		},
	}
	if p.Apply.StartedAt, err = optionalTime(r.ApplyStartedAt); err != nil {
		return store.Plan{}, err
	}
	if p.Apply.EndedAt, err = optionalTime(r.ApplyEndedAt); err != nil {
		return store.Plan{}, err
	}
	return p, nil
}

// operationOf returns an operation as the database holds it.
func operationOf(o sqlitedb.PlanOperation) (store.PlanOperation, error) {
	op := store.PlanOperation{
		Seq: o.Seq, Kind: o.Kind, ObjectType: o.ObjectType, Object: o.Object, Path: o.Path, NetBoxID: o.NetboxID.Int64,
		LinkID: o.LinkID.Int64, ETag: o.Etag.String, ETagFrom: o.EtagFrom.Int64, Changes: json.RawMessage(o.Changes),
		Source: o.Source.String, File: o.File.String,
		Result: o.Result.String, EventID: o.EventID.Int64, WrittenID: o.WrittenID.Int64, RequestID: o.RequestID.String, Error: o.Error.String,
	}
	if o.Body.Valid {
		op.Body = json.RawMessage(o.Body.String)
	}
	if o.NewLink.Valid {
		var f store.Follows
		if err := json.Unmarshal([]byte(o.NewLink.String), &f); err != nil {
			return store.PlanOperation{}, fmt.Errorf("operation %d: the link it adds: %w", o.Seq, err)
		}
		op.NewLink = &f
	}
	var err error
	if op.StartedAt, err = optionalTime(o.StartedAt); err != nil {
		return store.PlanOperation{}, fmt.Errorf("operation %d: %w", o.Seq, err)
	}
	if op.DoneAt, err = optionalTime(o.DoneAt); err != nil {
		return store.PlanOperation{}, fmt.Errorf("operation %d: %w", o.Seq, err)
	}
	return op, nil
}

// optionalTime reads a time the database may not hold.
func optionalTime(s sql.NullString) (time.Time, error) {
	if !s.Valid {
		return time.Time{}, nil
	}
	return parseTime(s.String)
}

// runOf returns a run as the database holds it.
func runOf(r sqlitedb.Run) (store.Run, error) {
	run := store.Run{
		ID: r.ID, State: r.State,
		Target: store.Target{NetBoxURL: r.NetboxUrl, BranchSchemaID: r.BranchSchemaID.String, BranchID: r.BranchID.Int64, BranchName: r.BranchName.String},
	}
	var err error
	if run.StartedAt, err = parseTime(r.StartedAt); err != nil {
		return store.Run{}, fmt.Errorf("run %d: %w", r.ID, err)
	}
	if r.EndedAt.Valid {
		if run.EndedAt, err = parseTime(r.EndedAt.String); err != nil {
			return store.Run{}, fmt.Errorf("run %d: %w", r.ID, err)
		}
	}
	return run, nil
}
