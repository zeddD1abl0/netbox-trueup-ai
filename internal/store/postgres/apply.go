package postgres

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/postgres/postgresdb"
)

// applyClass is the first key of every NetBox's apply lock, "TRUA", and the
// NetBox's key (store.ApplyLockKey) the second: apart from lockClass's locks,
// so that no NetBox's key meets one of theirs.
const applyClass int32 = 0x54525541

// LockApply takes a NetBox's apply lock, a session advisory lock, without
// waiting, on a connection taken from the pool for as long as it is held. The
// server releases it when the connection ends, as it does when the process
// does.
func (s *Store) LockApply(ctx context.Context, netboxURL string) (store.ApplyLock, error) {
	pooled, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock the applies of NetBox %s: connect: %w", netboxURL, withoutUser(err))
	}
	// Out of the pool, so that no one else's statements run in the session
	// that holds the lock, and the pool doesn't close it.
	conn := pooled.Hijack()
	key := int32(store.ApplyLockKey(netboxURL)) //nolint:gosec // G115: a key's bits, not a number
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT pg_catalog.pg_try_advisory_lock($1::integer, $2::integer)", applyClass, key).Scan(&ok); err != nil {
		return nil, errors.Join(fmt.Errorf("lock the applies of NetBox %s: %w", netboxURL, withoutUser(err)), closeConn(ctx, conn))
	}
	if !ok {
		return nil, errors.Join(fmt.Errorf("lock the applies of NetBox %s: %w", netboxURL, store.ErrApplyLocked), closeConn(ctx, conn))
	}
	return &advisoryApplyLock{conn: conn, key: key}, nil
}

// closeConn closes a connection, for a moment at most, even once ctx has
// ended.
func closeConn(ctx context.Context, conn *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := conn.Close(ctx); err != nil {
		return fmt.Errorf("close the lock's connection: %w", withoutUser(err))
	}
	return nil
}

// advisoryApplyLock is an apply lock held by a connection's session.
type advisoryApplyLock struct {
	mu   sync.Mutex
	conn *pgx.Conn
	key  int32
}

// Check checks that the session that holds the lock is still there: one
// lost, as when the server restarted or the network broke, has released it.
func (l *advisoryApplyLock) Check(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil {
		return errors.New("the apply lock was released")
	}
	var held bool
	err := l.conn.QueryRow(ctx,
		"SELECT EXISTS (SELECT FROM pg_catalog.pg_locks WHERE locktype = 'advisory' AND pid = pg_catalog.pg_backend_pid() "+
			"AND classid::bigint = ($1::integer::bigint & 4294967295) AND objid::bigint = ($2::integer::bigint & 4294967295) "+
			"AND objsubid = 2 AND granted)",
		applyClass, l.key).Scan(&held)
	if err != nil {
		return fmt.Errorf("check the apply lock: %w", withoutUser(err))
	}
	if !held {
		return errors.New("the apply lock is no longer held")
	}
	return nil
}

// Unlock releases the lock, by ending its session.
func (l *advisoryApplyLock) Unlock() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn == nil {
		return nil
	}
	conn := l.conn
	l.conn = nil
	return closeConn(context.Background(), conn)
}

// applyTx runs fn in a transaction that reads committed data and first locks
// the links, as ChangeLinks does, so that an apply's records, changes to
// links, plans and ends of runs take turns.
func (s *Store) applyTx(ctx context.Context, fn func(*postgresdb.Queries) error) error {
	return s.inTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(q *postgresdb.Queries) error {
		if err := q.LockLinks(ctx); err != nil {
			return fmt.Errorf("lock the links: %w", err)
		}
		return fn(q)
	})
}

// BeginApply starts applying a plan in one transaction, which takes the
// links' lock, and then each of the plan's sources' rows, in the order of
// their names, as ChangeLinks does, so that what Verify decides from stays
// true until the plan is applying.
func (s *Store) BeginApply(ctx context.Context, start store.ApplyStart) (store.ApplyStarted, error) {
	if err := start.Check(); err != nil {
		return store.ApplyStarted{}, fmt.Errorf("start applying plan %d: %w", start.PlanID, err)
	}
	var out store.ApplyStarted
	err := s.applyTx(ctx, func(q *postgresdb.Queries) error {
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
		for _, src := range slices.SortedFunc(slices.Values(p.Sources), func(a, b store.PlanSource) int { return cmp.Compare(a.Source, b.Source) }) {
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
		n, err := q.StartApply(ctx, postgresdb.StartApplyParams{ApplyStartedAt: timeColumn(at), ApplyEventID: nullInt8(ids[0]), ID: p.ID})
		if err != nil {
			return fmt.Errorf("mark it applying: %w", err)
		}
		if n != 1 {
			// The transaction holds the links' lock, which every change to a
			// plan's state takes, and read the plan ready.
			return fmt.Errorf("marking it applying changed %d rows", n)
		}
		p.State, p.Apply = store.PlanApplying, store.Apply{StartedAt: at, EventID: ids[0]}
		out = store.ApplyStarted{Run: run, Plan: p, EventID: ids[0]}
		return nil
	})
	if err != nil {
		return store.ApplyStarted{}, fmt.Errorf("start applying plan %d: %w", start.PlanID, withoutUser(err))
	}
	return out, nil
}

// sourceNow locks a source's row, as lockAndCheckLoads does, and reads its
// latest load and its latest snapshot's files.
func sourceNow(ctx context.Context, q *postgresdb.Queries, source string) (store.SourceNow, error) {
	if _, err := q.LockSource(ctx, source); errors.Is(err, pgx.ErrNoRows) {
		return store.SourceNow{}, nil
	} else if err != nil {
		return store.SourceNow{}, fmt.Errorf("source %s: %w", source, err)
	}
	// Statements of their own, after the lock: see LockSource.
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
	err := s.applyTx(ctx, func(q *postgresdb.Queries) error {
		p, run, err := applyingPlan(ctx, q, w.PlanID)
		if err != nil {
			return err
		}
		events := make([]audit.Event, len(w.Events))
		for i, seq := range w.Seqs {
			o, err := q.GetPlanOperation(ctx, postgresdb.GetPlanOperationParams{PlanID: w.PlanID, Seq: seq})
			if errors.Is(err, pgx.ErrNoRows) {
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
		at := timeColumn(time.Now().UTC().Truncate(time.Microsecond))
		for i, seq := range w.Seqs {
			n, err := q.StartOperation(ctx, postgresdb.StartOperationParams{EventID: nullInt8(ids[i]), StartedAt: at, PlanID: w.PlanID, Seq: seq})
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
		return nil, fmt.Errorf("plan %d: record writes started: %w", w.PlanID, withoutUser(err))
	}
	return ids, nil
}

// applyingPlan reads a plan that must be applying, and its run.
func applyingPlan(ctx context.Context, q *postgresdb.Queries, id int64) (postgresdb.Plan, store.Run, error) {
	p, err := q.GetPlan(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return postgresdb.Plan{}, store.Run{}, fmt.Errorf("plan %d: %w", id, store.ErrNotFound)
	} else if err != nil {
		return postgresdb.Plan{}, store.Run{}, fmt.Errorf("read plan %d: %w", id, err)
	}
	if p.State != store.PlanApplying {
		return postgresdb.Plan{}, store.Run{}, fmt.Errorf("%w: plan %d is %s", store.ErrNotApplying, id, p.State)
	}
	run, err := readRun(ctx, q, p.RunID)
	return p, run, err
}

// readRun reads a run.
func readRun(ctx context.Context, q *postgresdb.Queries, id int64) (store.Run, error) {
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
	err = s.applyTx(ctx, func(q *postgresdb.Queries) error {
		made = nil
		p, run, err := applyingPlan(ctx, q, w.PlanID)
		if err != nil {
			return err
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		var events []audit.Event
		for _, d := range w.Writes {
			o, err := q.GetPlanOperation(ctx, postgresdb.GetPlanOperationParams{PlanID: w.PlanID, Seq: d.Seq})
			if errors.Is(err, pgx.ErrNoRows) {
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
			n, err := q.FinishOperation(ctx, postgresdb.FinishOperationParams{
				Result: nullText(d.Result), DoneAt: timeColumn(now), WrittenID: nullInt8(d.WrittenID),
				RequestID: nullText(d.RequestID), Error: nullText(d.Error), PlanID: w.PlanID, Seq: d.Seq,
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
		return nil, fmt.Errorf("plan %d: record writes done: %w", w.PlanID, withoutUser(err))
	}
	return made, nil
}

// EndApply ends a plan's apply in one transaction.
func (s *Store) EndApply(ctx context.Context, end store.ApplyEnd) error {
	if err := end.Check(); err != nil {
		return fmt.Errorf("end an apply: %w", err)
	}
	err := s.applyTx(ctx, func(q *postgresdb.Queries) error {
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
		n, err := q.EndApply(ctx, postgresdb.EndApplyParams{
			State: end.State, ApplyEndedAt: timeColumn(time.Now().UTC().Truncate(time.Microsecond)), StopReason: nullText(end.StopReason),
			StoppedAt: nullInt8(end.StoppedAt), StopError: nullText(end.StopError), ID: end.PlanID,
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
		return fmt.Errorf("plan %d: end its apply: %w", end.PlanID, withoutUser(err))
	}
	return nil
}

// Writes returns the operations reached of plans applied that a filter
// chooses, the latest first.
func (s *Store) Writes(ctx context.Context, f store.WriteFilter) ([]store.Write, error) {
	arg := postgresdb.ListWritesParams{
		RunID: nullInt8(f.RunID), PlanID: nullInt8(f.PlanID), ChangeRef: nullText(f.ChangeRef),
		Since: timeColumn(f.Since), Until: timeColumn(f.Until), Max: nullInt8(int64(f.Max)),
	}
	rows, err := s.q.ListWrites(ctx, arg)
	if err != nil {
		return nil, fmt.Errorf("list the writes: %w", withoutUser(err))
	}
	out := make([]store.Write, len(rows))
	for i, r := range rows {
		op, err := operationOf(postgresdb.PlanOperation{
			PlanID: r.PlanID, Seq: r.Seq, Kind: r.Kind, ObjectType: r.ObjectType, Object: r.Object, Path: r.Path,
			NetboxID: r.NetboxID, LinkID: r.LinkID, NewLink: r.NewLink, Etag: r.Etag, EtagFrom: r.EtagFrom,
			Changes: r.Changes, Source: r.Source, File: r.File, Result: r.Result, EventID: r.EventID,
			StartedAt: r.StartedAt, DoneAt: r.DoneAt, WrittenID: r.WrittenID, RequestID: r.RequestID, Error: r.Error,
		})
		if err != nil {
			return nil, fmt.Errorf("plan %d: %w", r.PlanID, err)
		}
		run, err := runOf(postgresdb.Run{
			ID: r.RunID, NetboxUrl: r.NetboxUrl, BranchSchemaID: r.BranchSchemaID, BranchID: r.BranchID, BranchName: r.BranchName,
			State: r.RunState, StartedAt: r.RunStartedAt, EndedAt: r.RunEndedAt,
		})
		if err != nil {
			return nil, err
		}
		out[i] = store.Write{Run: run, PlanID: r.PlanID, PlanState: r.PlanState, ChangeRef: r.ChangeRef.String, Operation: op}
	}
	if err := attachBranches(ctx, s.q, out, func(w *store.Write) *store.Run { return &w.Run }); err != nil {
		return nil, fmt.Errorf("list the writes: %w", withoutUser(err))
	}
	return out, nil
}
