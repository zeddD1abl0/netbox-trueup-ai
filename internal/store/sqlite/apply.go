package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/filelock"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/sqlite/sqlitedb"
)

// applyLockSuffix names the file beside the database whose exclusive lock is
// a NetBox's apply lock, by the NetBox's key (store.ApplyLockKey).
const applyLockSuffix = "-apply-%08x.lock"

// LockApply takes a NetBox's apply lock, an exclusive lock on a file beside
// the database, without waiting. The operating system releases it when the
// process ends.
func (s *Store) LockApply(ctx context.Context, netboxURL string) (store.ApplyLock, error) {
	l, err := filelock.Exclusive(ctx, s.path+fmt.Sprintf(applyLockSuffix, store.ApplyLockKey(netboxURL)), 0, nil)
	if errors.Is(err, filelock.ErrTimeout) {
		return nil, fmt.Errorf("lock the applies of NetBox %s: %w", netboxURL, store.ErrApplyLocked)
	} else if err != nil {
		return nil, fmt.Errorf("lock the applies of NetBox %s: %w", netboxURL, err)
	}
	return fileApplyLock{l}, nil
}

// fileApplyLock is an apply lock on a file, held for as long as the file is
// open.
type fileApplyLock struct{ l *filelock.Lock }

func (fileApplyLock) Check(context.Context) error { return nil }

func (f fileApplyLock) Unlock() error { return f.l.Unlock() }

// BeginApply starts applying a plan in one transaction, which holds SQLite's
// write lock from its start, so that what Verify decides from stays true until
// the plan is applying.
func (s *Store) BeginApply(ctx context.Context, start store.ApplyStart) (store.ApplyStarted, error) {
	if err := start.Check(); err != nil {
		return store.ApplyStarted{}, fmt.Errorf("start applying plan %d: %w", start.PlanID, err)
	}
	var out store.ApplyStarted
	err := s.inTx(ctx, nil, func(q *sqlitedb.Queries) error {
		p, err := readPlan(ctx, q, start.PlanID)
		if err != nil {
			return err
		}
		run, err := readRun(ctx, q, p.RunID)
		if err != nil {
			return err
		}
		if err := store.CheckReady(start, run, p); err != nil {
			return err
		}
		if err := checkApplying(ctx, q, start.NetBoxURL, 0); err != nil {
			return err
		}
		rows, err := q.ListNetBoxLinks(ctx, start.NetBoxURL)
		if err != nil {
			return fmt.Errorf("read the links: %w", err)
		}
		links, err := linksOf(rows)
		if err != nil {
			return err
		}
		sources := make(map[string]store.SourceNow, len(p.Sources))
		for _, src := range p.Sources {
			if sources[src.Source], err = sourceNow(ctx, q, src.Source); err != nil {
				return err
			}
		}
		if err := start.Verify(store.ApplyState{Run: run, Plan: p, Links: links, Sources: sources}); err != nil {
			return err
		}
		ids, err := insertEventIDs(ctx, q, []audit.Event{store.ApplyEvent(start.Event, run, p.ID, p.ChangeRef)})
		if err != nil {
			return err
		}
		at := time.Now().UTC().Truncate(time.Microsecond)
		n, err := q.StartApply(ctx, sqlitedb.StartApplyParams{ApplyStartedAt: timeColumn(at), ApplyEventID: nullInt(ids[0]), ID: p.ID})
		if err != nil {
			return fmt.Errorf("mark it applying: %w", err)
		}
		if n != 1 {
			// The transaction holds the write lock, and read the plan ready.
			return fmt.Errorf("marking it applying changed %d rows", n)
		}
		p.State, p.Apply = store.PlanApplying, store.Apply{StartedAt: at, EventID: ids[0]}
		out = store.ApplyStarted{Run: run, Plan: p, EventID: ids[0]}
		return nil
	})
	if err != nil {
		return store.ApplyStarted{}, fmt.Errorf("start applying plan %d: %w", start.PlanID, err)
	}
	return out, nil
}

// sourceNow reads a source's latest load and its latest snapshot's files.
func sourceNow(ctx context.Context, q *sqlitedb.Queries, source string) (store.SourceNow, error) {
	status, err := loadStatus(ctx, q, source)
	if errors.Is(err, store.ErrNotFound) {
		return store.SourceNow{}, nil
	} else if err != nil {
		return store.SourceNow{}, fmt.Errorf("source %s: %w", source, err)
	}
	files, err := q.ListSnapshotFiles(ctx, source)
	if err != nil {
		return store.SourceNow{}, fmt.Errorf("source %s: its files: %w", source, err)
	}
	digests := make(map[string]string, len(files))
	for _, f := range files {
		digests[f.Path] = f.Digest
	}
	return store.SourceNow{Found: true, Status: status, Digests: digests}, nil
}

// StartWrites records writes as started in one transaction.
func (s *Store) StartWrites(ctx context.Context, w store.WritesStart) ([]int64, error) {
	if err := w.Check(); err != nil {
		return nil, fmt.Errorf("record writes started: %w", err)
	}
	var ids []int64
	err := s.inTx(ctx, nil, func(q *sqlitedb.Queries) error {
		p, run, err := applyingPlan(ctx, q, w.PlanID)
		if err != nil {
			return err
		}
		events := make([]audit.Event, len(w.Events))
		for i, seq := range w.Seqs {
			o, err := q.GetPlanOperation(ctx, sqlitedb.GetPlanOperationParams{PlanID: w.PlanID, Seq: seq})
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("plan %d has no operation %d", w.PlanID, seq)
			} else if err != nil {
				return fmt.Errorf("read operation %d: %w", seq, err)
			}
			if err := store.CheckStart(w.PlanID, o.Kind, o.Result.String, seq); err != nil {
				return err
			}
			events[i] = store.ApplyEvent(w.Events[i], run, p.ID, p.ChangeRef.String)
		}
		if ids, err = insertEventIDs(ctx, q, events); err != nil {
			return err
		}
		at := timeColumn(time.Now())
		for i, seq := range w.Seqs {
			n, err := q.StartOperation(ctx, sqlitedb.StartOperationParams{EventID: nullInt(ids[i]), StartedAt: at, PlanID: w.PlanID, Seq: seq})
			if err != nil {
				return fmt.Errorf("record operation %d started: %w", seq, err)
			}
			if n != 1 {
				return fmt.Errorf("recording operation %d started changed %d rows", seq, n)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("plan %d: record writes started: %w", w.PlanID, err)
	}
	return ids, nil
}

// applyingPlan reads a plan that must be applying, and its run.
func applyingPlan(ctx context.Context, q *sqlitedb.Queries, id int64) (sqlitedb.Plan, store.Run, error) {
	p, err := q.GetPlan(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlitedb.Plan{}, store.Run{}, fmt.Errorf("plan %d: %w", id, store.ErrNotFound)
	} else if err != nil {
		return sqlitedb.Plan{}, store.Run{}, fmt.Errorf("read plan %d: %w", id, err)
	}
	if p.State != store.PlanApplying {
		return sqlitedb.Plan{}, store.Run{}, fmt.Errorf("%w: plan %d is %s", store.ErrNotApplying, id, p.State)
	}
	run, err := readRun(ctx, q, p.RunID)
	return p, run, err
}

// readRun reads a run.
func readRun(ctx context.Context, q *sqlitedb.Queries, id int64) (store.Run, error) {
	r, err := q.GetRun(ctx, id)
	if err != nil {
		return store.Run{}, fmt.Errorf("read run %d: %w", id, err)
	}
	return runOf(r)
}

// CompleteWrites records writes' results, and the links they make, in one
// transaction.
func (s *Store) CompleteWrites(ctx context.Context, by audit.By, w store.WritesDone) ([]store.LinkChange, error) {
	by, err := store.PrepareBy(by)
	if err != nil {
		return nil, fmt.Errorf("record writes done: %w", err)
	}
	if err := w.Check(); err != nil {
		return nil, fmt.Errorf("record writes done: %w", err)
	}
	var made []store.LinkChange
	err = s.inTx(ctx, nil, func(q *sqlitedb.Queries) error {
		made = nil
		p, run, err := applyingPlan(ctx, q, w.PlanID)
		if err != nil {
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		var events []audit.Event
		for _, d := range w.Writes {
			o, err := q.GetPlanOperation(ctx, sqlitedb.GetPlanOperationParams{PlanID: w.PlanID, Seq: d.Seq})
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("plan %d has no operation %d", w.PlanID, d.Seq)
			} else if err != nil {
				return fmt.Errorf("read operation %d: %w", d.Seq, err)
			}
			op, err := operationOf(o)
			if err != nil {
				return err
			}
			if err := store.CheckDone(w.PlanID, op, d); err != nil {
				return err
			}
			n, err := q.FinishOperation(ctx, sqlitedb.FinishOperationParams{
				Result: nullString(d.Result), DoneAt: timeColumn(now), WrittenID: nullInt(d.WrittenID),
				RequestID: nullString(d.RequestID), Error: nullString(d.Error), PlanID: w.PlanID, Seq: d.Seq,
			})
			if err != nil {
				return fmt.Errorf("record operation %d's result: %w", d.Seq, err)
			}
			if n != 1 {
				return fmt.Errorf("recording operation %d's result changed %d rows", d.Seq, n)
			}
			if d.Event != nil {
				events = append(events, store.ApplyEvent(*d.Event, run, p.ID, p.ChangeRef.String))
			}
		}
		if len(w.Links) > 0 {
			linkRun, err := store.LinkRun{NetBoxURL: run.NetBoxURL, Loads: w.Loads}.Prepare()
			if err != nil {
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
			changes, err := store.PrepareLinkChanges(linkRun, current, w.Links, now)
			if err != nil {
				return err
			}
			if err := applyLinkChanges(ctx, q, changes); err != nil {
				return err
			}
			for _, c := range changes {
				if !c.Audited() {
					continue
				}
				e, err := store.ApplyLinkEvent(by, linkRun, c, run, p.ID, p.ChangeRef.String)
				if err != nil {
					return err
				}
				events = append(events, e)
			}
			made = changes
		}
		return insertEvents(ctx, q, events)
	})
	if err != nil {
		return nil, fmt.Errorf("plan %d: record writes done: %w", w.PlanID, err)
	}
	return made, nil
}

// EndApply ends a plan's apply in one transaction.
func (s *Store) EndApply(ctx context.Context, end store.ApplyEnd) error {
	if err := end.Check(); err != nil {
		return fmt.Errorf("end an apply: %w", err)
	}
	err := s.inTx(ctx, nil, func(q *sqlitedb.Queries) error {
		p, run, err := applyingPlan(ctx, q, end.PlanID)
		if err != nil {
			return err
		}
		started, err := q.CountStartedOperations(ctx, end.PlanID)
		if err != nil {
			return fmt.Errorf("count its writes started: %w", err)
		}
		if err := store.CheckEnd(end, started); err != nil {
			return err
		}
		n, err := q.EndApply(ctx, sqlitedb.EndApplyParams{
			State: end.State, ApplyEndedAt: timeColumn(time.Now()), StopReason: nullString(end.StopReason),
			StoppedAt: nullInt(end.StoppedAt), StopError: nullString(end.StopError), ID: end.PlanID,
		})
		if err != nil {
			return fmt.Errorf("record its end: %w", err)
		}
		if n != 1 {
			return fmt.Errorf("recording its end changed %d rows", n)
		}
		events := []audit.Event{store.ApplyEvent(end.Event, run, p.ID, p.ChangeRef.String)}
		for _, e := range end.Others {
			events = append(events, store.ApplyEvent(e, run, p.ID, p.ChangeRef.String))
		}
		return insertEvents(ctx, q, events)
	})
	if err != nil {
		return fmt.Errorf("plan %d: end its apply: %w", end.PlanID, err)
	}
	return nil
}

// Writes returns the operations reached of plans applied that a filter
// chooses, the latest first.
func (s *Store) Writes(ctx context.Context, f store.WriteFilter) ([]store.Write, error) {
	limit := int64(-1)
	if f.Max > 0 {
		limit = int64(f.Max)
	}
	arg := sqlitedb.ListWritesParams{Max: limit}
	if f.RunID != 0 {
		arg.RunID = f.RunID
	}
	if f.PlanID != 0 {
		arg.PlanID = f.PlanID
	}
	if f.ChangeRef != "" {
		arg.ChangeRef = f.ChangeRef
	}
	if !f.Since.IsZero() {
		arg.Since = f.Since.UTC().Format(timeLayout)
	}
	if !f.Until.IsZero() {
		arg.Until = f.Until.UTC().Format(timeLayout)
	}
	rows, err := s.q.ListWrites(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("list the writes: %w", err)
	}
	out := make([]store.Write, len(rows))
	for i, r := range rows {
		op, err := operationOf(sqlitedb.PlanOperation{
			PlanID: r.PlanID, Seq: r.Seq, Kind: r.Kind, ObjectType: r.ObjectType, Object: r.Object, Path: r.Path,
			NetboxID: r.NetboxID, LinkID: r.LinkID, NewLink: r.NewLink, Etag: r.Etag, EtagFrom: r.EtagFrom,
			Changes: r.Changes, Source: r.Source, File: r.File, Result: r.Result, EventID: r.EventID,
			StartedAt: r.StartedAt, DoneAt: r.DoneAt, WrittenID: r.WrittenID, RequestID: r.RequestID, Error: r.Error,
		})
		if err != nil {
			return nil, fmt.Errorf("plan %d: %w", r.PlanID, err)
		}
		run, err := runOf(sqlitedb.Run{
			ID: r.RunID, NetboxUrl: r.NetboxUrl, BranchSchemaID: r.BranchSchemaID, BranchID: r.BranchID, BranchName: r.BranchName,
			State: r.RunState, StartedAt: r.RunStartedAt, EndedAt: r.RunEndedAt,
		})
		if err != nil {
			return nil, err
		}
		out[i] = store.Write{Run: run, PlanID: r.PlanID, PlanState: r.PlanState, ChangeRef: r.ChangeRef.String, Operation: op}
	}
	if err := attachBranches(ctx, s.q, out, func(w *store.Write) *store.Run { return &w.Run }); err != nil {
		return nil, fmt.Errorf("list the writes: %w", err)
	}
	return out, nil
}
