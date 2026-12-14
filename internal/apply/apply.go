// Package apply applies plans to NetBox, once
// (docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md): each
// operation in order, each write recorded as started before it is sent and
// completed, with the links it makes, once its outcome is known, the first
// that doesn't succeed stopping the apply. A write whose outcome is uncertain
// is settled by reading NetBox, and an apply interrupted mid-write is
// recovered the same way.
package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// NetBox is what an apply writes to and reads from: NetBox's client, in the
// plan's target, main or a branch.
type NetBox interface {
	Create(ctx context.Context, t netbox.ObjectType, op netbox.Create) (netbox.Written, error)
	CreateAll(ctx context.Context, t netbox.ObjectType, ops []netbox.Create) ([]netbox.Written, error)
	Update(ctx context.Context, t netbox.ObjectType, id int64, etag string, patch json.RawMessage, message string) (netbox.Written, error)
	List(ctx context.Context, endpoint string, query url.Values, fn func(json.RawMessage) error) error
	ListByID(ctx context.Context, endpoint string, ids []int64, query url.Values, fn func(json.RawMessage) error) error
}

var _ NetBox = (*netbox.Client)(nil)

// The most objects, and bytes, one batch of creates sends.
const (
	maxBatch      = 100
	maxBatchBytes = 256 << 10
)

// DefaultSettle is how long after a write whose outcome is uncertain was sent
// to wait before reading NetBox to settle it: long enough for a request still
// in flight, or still being handled, to have ended.
const DefaultSettle = 10 * time.Second

// Applier applies a plan, or recovers one whose apply was interrupted.
type Applier struct {
	Store store.Store
	// NetBox is the client in the plan's target, and Main, for a branch's
	// run, the client in main, which says whether main holds an object a
	// link operation links; nil for main's run.
	NetBox NetBox
	Main   NetBox
	Specs  []*model.Spec
	// Types are the object types written, by name, such as dcim.devicetype.
	Types map[string]netbox.ObjectType
	// By is the person applying the plan, who approves it.
	By audit.By
	// Lock is the NetBox's apply lock, held throughout; checked before each
	// write.
	Lock store.ApplyLock
	// Name names an operation's object for its audit events and progress,
	// such as Dell / PowerEdge R640; nil names it by its identity's JSON.
	Name func(store.PlanOperation) string
	// Settle is how long to wait, after a write whose outcome is uncertain
	// failed, before reading NetBox to settle it: DefaultSettle if 0, or no
	// wait if negative.
	Settle time.Duration
	// Timeout is how long the client lets a request take, netbox.timeout:
	// recovery, which can't tell when a write it settles failed, waits
	// Settle from its start and Timeout.
	Timeout time.Duration
	// Stop, once closed, stops the apply before its next write.
	Stop <-chan struct{}
	// Progress, if not nil, is told of each operation's result.
	Progress func(Progress)
	// Sleep waits, or returns the context's error if it ends first; nil
	// waits on the clock.
	Sleep func(ctx context.Context, d time.Duration) error
}

// TypesOf are the object types of specs that NetBox has an endpoint for, by
// name, each with the models it writes nested in it, as an Applier writes
// them.
func TypesOf(specs []*model.Spec) map[string]netbox.ObjectType {
	out := map[string]netbox.ObjectType{}
	for _, s := range specs {
		if s.Endpoint == "" {
			continue
		}
		t := netbox.ObjectType{Name: s.Type, Endpoint: s.Endpoint}
		for _, c := range s.Children {
			if c.Nested {
				t.Nested = append(t.Nested, c.Type)
			}
		}
		out[s.Type] = t
	}
	return out
}

// Progress is one operation's result.
type Progress struct {
	// Reached is how many operations were reached, and Of how many the plan
	// has.
	Reached, Of int
	Operation   store.PlanOperation
	Name        string
	Result      string
	// WrittenID is the object a create made, or 0.
	WrittenID int64
}

// Result is how an apply, or a recovery, ended.
type Result struct {
	PlanID int64
	// State is store.PlanApplied, PlanStale or PlanFailed, with the reason
	// it stopped, the operation it stopped at, if any, and what went wrong.
	State      string
	StopReason string
	StoppedAt  int64
	StopError  string
	// Err is the error of the write that stopped it, such as a
	// *netbox.WriteError, or nil.
	Err error
	// Results counts the operations reached by their results.
	Results map[string]int
	// Links are the links the writes made.
	Links []store.LinkChange
}

// execution is one apply of one plan.
type execution struct {
	a       *Applier
	run     store.Run
	plan    store.Plan
	eventID int64
	message string
	links   map[int64]store.Link
	loads   []store.SourceLoad
	written map[int64]netbox.Written
	// ids are the IDs of the objects written, by operation, as withIDs
	// takes them, kept with written.
	ids     map[int64]int64
	reached int
	result  Result
}

// stop is why an apply stops at an operation.
type stop struct {
	state, reason string
	at            int64
	text          string
	err           error
}

// Execute applies a plan BeginApply started: each operation in order, until
// one doesn't succeed or Stop is closed, and then ends the apply. It returns
// an error, leaving the plan applying for recovery, if it can't record what
// it did, if the context ends, or if the apply lock may have been lost:
// whatever was written is then recorded as started, and recovery settles it.
func (a *Applier) Execute(ctx context.Context, started store.ApplyStarted) (Result, error) {
	ex, err := a.newExecution(ctx, started.Run, started.Plan, started.EventID)
	if err != nil {
		return Result{}, err
	}
	ops := ex.plan.Operations
	for i := 0; i < len(ops); {
		op := ops[i]
		select {
		case <-a.Stop:
			return ex.end(ctx, stop{
				state: store.PlanFailed, reason: store.StopStopped, at: op.Seq,
				text: fmt.Sprintf("stopped before operation %d", op.Seq),
			})
		default:
		}
		if err := ctx.Err(); err != nil {
			return ex.result, err
		}
		if err := a.Lock.Check(ctx); err != nil {
			return ex.result, fmt.Errorf("plan %d: stopped before operation %d, since this process may no longer hold the apply lock: %w", ex.plan.ID, op.Seq, err)
		}
		var s *stop
		n := 1
		switch op.Kind {
		case "link":
			s, err = ex.link(ctx, op)
		case "update":
			s, err = ex.update(ctx, op)
		case "create":
			batch, bodies, berr := ex.batch(ops[i:])
			if berr != nil {
				s, err = ex.notSent(ctx, op, berr)
				break
			}
			n = len(batch)
			s, err = ex.create(ctx, batch, bodies)
		default:
			err = fmt.Errorf("plan %d: operation %d is a %q; please report it", ex.plan.ID, op.Seq, op.Kind)
		}
		if err != nil {
			return ex.result, err
		}
		if s != nil {
			return ex.end(ctx, *s)
		}
		i += n
	}
	return ex.end(ctx, stop{state: store.PlanApplied})
}

func (a *Applier) newExecution(ctx context.Context, run store.Run, p store.Plan, eventID int64) (*execution, error) {
	all, err := a.Store.Links(ctx)
	if err != nil {
		return nil, fmt.Errorf("plan %d: %w", p.ID, err)
	}
	ex := &execution{
		a: a, run: run, plan: p, eventID: eventID, message: Message(p.ID, a.By), links: map[int64]store.Link{},
		written: map[int64]netbox.Written{}, ids: map[int64]int64{}, result: Result{PlanID: p.ID, Results: map[string]int{}},
	}
	for _, l := range all {
		if l.NetBoxURL == run.NetBoxURL {
			ex.links[l.ID] = l
		}
	}
	for _, src := range p.Sources {
		ex.loads = append(ex.loads, src.SourceLoad)
	}
	for _, op := range p.Operations {
		if op.Result == store.OpSucceeded && op.Kind != "link" {
			// Recovery reads the writes that succeeded before.
			ex.wrote(op.Seq, netbox.Written{ID: op.WrittenID})
		}
	}
	return ex, nil
}

// name names an operation's object.
func (ex *execution) name(op store.PlanOperation) string {
	if ex.a.Name != nil {
		if n := ex.a.Name(op); n != "" {
			return n
		}
	}
	return op.Object
}

// typ is the NetBox object type an operation writes.
func (ex *execution) typ(op store.PlanOperation) (netbox.ObjectType, error) {
	t, ok := ex.a.Types[op.ObjectType]
	if !ok {
		return netbox.ObjectType{}, fmt.Errorf("operation %d writes a %s, which this release doesn't write; please report it", op.Seq, op.ObjectType)
	}
	return t, nil
}

// wrote keeps what operation seq's write gave: its object's ID, as later
// bodies' placeholders take it, and its ETag, as a later update's etag_from
// takes it.
func (ex *execution) wrote(seq int64, w netbox.Written) {
	ex.written[seq] = w
	if w.ID > 0 {
		ex.ids[seq] = w.ID
	}
}

// batch chooses the creates to send in one request, starting with ops[0]: a
// standalone object alone, or consecutive templates of one type in one
// parent, whose placeholders name only operations done before, up to
// maxBatch of them and maxBatchBytes, so that NetBox creates them all or
// none. It returns them with their bodies, placeholders replaced.
func (ex *execution) batch(ops []store.PlanOperation) ([]store.PlanOperation, []json.RawMessage, error) {
	first := ops[0]
	body, err := withIDs(first.Body, ex.ids)
	if err != nil {
		return nil, nil, err
	}
	batch, bodies := ops[:1], []json.RawMessage{body}
	if first.Path == "" {
		return batch, bodies, nil
	}
	size := len(body) + len(ex.message) + 32
	for _, op := range ops[1:] {
		if len(batch) == maxBatch || op.Kind != "create" || op.Path == "" || op.ObjectType != first.ObjectType || op.Object != first.Object {
			break
		}
		b, ok := ex.batchBody(op)
		if !ok {
			break
		}
		if size += len(b) + len(ex.message) + 32; size > maxBatchBytes {
			break
		}
		batch, bodies = append(batch, op), append(bodies, b)
	}
	return batch, bodies, nil
}

// batchBody is the body of a create, placeholders replaced, if it can join
// a batch: none of its placeholders names an operation not yet done, such as
// one of the batch, which withIDs refuses. One whose body can't be read
// starts a batch of its own, which fails it.
func (ex *execution) batchBody(op store.PlanOperation) (json.RawMessage, bool) {
	b, err := withIDs(op.Body, ex.ids)
	return b, err == nil
}

// create sends a batch of creates, as batch chose them, and records their
// outcome.
func (ex *execution) create(ctx context.Context, ops []store.PlanOperation, bodies []json.RawMessage) (*stop, error) {
	t, err := ex.typ(ops[0])
	if err != nil {
		return nil, err
	}
	events, err := ex.startWrites(ctx, ops, audit.ObjectCreated)
	if err != nil {
		return nil, err
	}
	var written []netbox.Written
	if len(ops) == 1 {
		var w netbox.Written
		if w, err = ex.a.NetBox.Create(ctx, t, netbox.Create{Fields: bodies[0], Message: ex.message}); err == nil {
			written = []netbox.Written{w}
		}
	} else {
		creates := make([]netbox.Create, len(ops))
		for i := range ops {
			creates[i] = netbox.Create{Fields: bodies[i], Message: ex.message}
		}
		written, err = ex.a.NetBox.CreateAll(ctx, t, creates)
	}
	if err == nil && len(written) != len(ops) {
		err = fmt.Errorf("NetBox's client gave %d objects for %d creates; please report it", len(written), len(ops))
	}
	return ex.finish(ctx, ops, bodies, events, written, err, "")
}

// update sends an update, after checking what NetBox holds of the nested
// children it replaces, and records its outcome.
func (ex *execution) update(ctx context.Context, op store.PlanOperation) (*stop, error) {
	t, err := ex.typ(op)
	if err != nil {
		return nil, err
	}
	body, err := withIDs(op.Body, ex.ids)
	if err != nil {
		return ex.notSent(ctx, op, err)
	}
	etag := op.ETag
	if op.ETagFrom != 0 {
		w, done := ex.written[op.ETagFrom]
		if !done || w.ETag == "" {
			return ex.notSent(ctx, op, fmt.Errorf("operation %d gave no ETag for it; please report it", op.ETagFrom))
		}
		etag = w.ETag
	}
	if op.ETagFrom == 0 {
		changed, err := ex.nestedChanged(ctx, t, op)
		if err != nil {
			return ex.notSent(ctx, op, err)
		}
		if changed != "" {
			return ex.stale(ctx, op, changed)
		}
	}
	events, err := ex.startWrites(ctx, []store.PlanOperation{op}, audit.ObjectUpdated)
	if err != nil {
		return nil, err
	}
	w, err := ex.a.NetBox.Update(ctx, t, op.NetBoxID, etag, body, ex.message)
	return ex.finish(ctx, []store.PlanOperation{op}, []json.RawMessage{body}, events, []netbox.Written{w}, err, etag)
}

// nestedChanged reads, for an update that replaces an object's nested
// children, such as a front port's mappings, what NetBox holds of them now,
// and says how it differs from what the plan recorded before them, or "":
// NetBox's ETag, from when the object last changed, doesn't change with its
// mappings, so If-Match wouldn't tell.
func (ex *execution) nestedChanged(ctx context.Context, t netbox.ObjectType, op store.PlanOperation) (string, error) {
	spec := model.SpecOf(ex.a.Specs, op.ObjectType)
	if spec == nil {
		return "", nil
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(op.Body, &body); err != nil {
		return "", fmt.Errorf("its body isn't a JSON object: %w", err)
	}
	var changes []struct {
		Path   string          `json:"path"`
		Before json.RawMessage `json:"before"`
	}
	if err := json.Unmarshal(op.Changes, &changes); err != nil {
		return "", fmt.Errorf("its changes aren't as plans record them: %w", err)
	}
	var raw json.RawMessage
	for _, col := range spec.Children {
		if _, ok := body[col.Name]; !ok || !col.Nested {
			continue
		}
		var before json.RawMessage
		for _, c := range changes {
			if c.Path == joinPath(op.Path, col.Name) {
				before = c.Before
			}
		}
		if before == nil {
			continue
		}
		if raw == nil {
			found, ok, err := ex.read(ctx, ex.a.NetBox, t, op.NetBoxID)
			if err != nil {
				return "", err
			}
			if !ok {
				return fmt.Sprintf("NetBox no longer has %s #%d", op.ObjectType, op.NetBoxID), nil
			}
			raw = found
		}
		_, obj, err := spec.DecodeAPI(ex.a.Specs, raw)
		if err != nil {
			return "", fmt.Errorf("read %s #%d: %w", op.ObjectType, op.NetBoxID, err)
		}
		now, err := json.Marshal(obj.Fields[col.Name])
		if err != nil {
			return "", fmt.Errorf("read %s #%d's %s: %w", op.ObjectType, op.NetBoxID, col.Name, err)
		}
		if !sameJSON(string(now), string(before)) {
			return fmt.Sprintf("%s's %s changed in NetBox since the plan read them", ex.name(op)+" "+op.Path, col.Name), nil
		}
	}
	return "", nil
}

// joinPath is the path of a field of the object or template at path.
func joinPath(path, field string) string {
	if path == "" {
		return field
	}
	return path + "." + field
}

// read reads one object by its ID, as a listing gives it, and says whether
// NetBox has it.
func (ex *execution) read(ctx context.Context, nb NetBox, t netbox.ObjectType, id int64) (json.RawMessage, bool, error) {
	var found json.RawMessage
	err := nb.ListByID(ctx, t.Endpoint, []int64{id}, nil, func(raw json.RawMessage) error {
		found = raw
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("read %s #%d: %w", t.Name, id, err)
	}
	return found, found != nil, nil
}

// link links a request to the object NetBox has now, once NetBox shows the
// object unchanged since the plan read it: in a branch's run, as a link to an
// object only the branch holds where main hasn't got it.
func (ex *execution) link(ctx context.Context, op store.PlanOperation) (*stop, error) {
	t, err := ex.typ(op)
	if err != nil {
		return nil, err
	}
	raw, found, err := ex.read(ctx, ex.a.NetBox, t, op.NetBoxID)
	if err != nil {
		return ex.notSent(ctx, op, err)
	}
	if !found {
		return ex.stale(ctx, op, fmt.Sprintf("NetBox no longer has %s #%d", op.ObjectType, op.NetBoxID))
	}
	etag, err := netbox.ETagOf(raw)
	if err != nil {
		return ex.notSent(ctx, op, fmt.Errorf("%s #%d: %w", op.ObjectType, op.NetBoxID, err))
	}
	if etag != op.ETag {
		return ex.stale(ctx, op, fmt.Sprintf("%s #%d changed in NetBox since the plan read it", op.ObjectType, op.NetBoxID))
	}
	branch := ""
	if ex.run.BranchSchemaID != "" {
		if ex.a.Main == nil {
			return nil, errors.New("an apply in a branch needs main's client; please report it")
		}
		_, inMain, err := ex.read(ctx, ex.a.Main, t, op.NetBoxID)
		if err != nil {
			return ex.notSent(ctx, op, fmt.Errorf("in main: %w", err))
		}
		if !inMain {
			branch = ex.run.BranchSchemaID
		}
	}
	l, ok := ex.links[op.LinkID]
	if !ok {
		return nil, fmt.Errorf("plan %d: operation %d links request #%d, which has gone", ex.plan.ID, op.Seq, op.LinkID)
	}
	l.NetBoxID, l.BranchSchemaID = op.NetBoxID, branch
	done := store.WriteDone{Seq: op.Seq, Result: store.OpSucceeded}
	if err := ex.complete(ctx, []store.WriteDone{done}, []store.LinkChange{{Link: l, Name: ex.name(op)}}); err != nil {
		return nil, err
	}
	ex.progress(op, store.OpSucceeded, 0)
	return nil, nil
}

// notSent records an operation that wasn't sent, and stops the apply.
func (ex *execution) notSent(ctx context.Context, op store.PlanOperation, err error) (*stop, error) {
	text := errorText(err)
	if rerr := ex.complete(ctx, []store.WriteDone{{Seq: op.Seq, Result: store.OpNotSent, Error: text}}, nil); rerr != nil {
		return nil, rerr
	}
	ex.progress(op, store.OpNotSent, 0)
	return &stop{state: store.PlanFailed, reason: store.StopNotSent, at: op.Seq, text: text, err: err}, nil
}

// stale records an operation found stale before it was sent, and stops the
// apply.
func (ex *execution) stale(ctx context.Context, op store.PlanOperation, why string) (*stop, error) {
	if err := ex.complete(ctx, []store.WriteDone{{Seq: op.Seq, Result: store.OpStale, Error: why}}, nil); err != nil {
		return nil, err
	}
	ex.progress(op, store.OpStale, 0)
	return &stop{state: store.PlanStale, reason: store.StopStale, at: op.Seq, text: why}, nil
}

// startWrites records writes as started, before they are sent, and returns
// their events' IDs.
func (ex *execution) startWrites(ctx context.Context, ops []store.PlanOperation, action audit.Action) ([]int64, error) {
	w := store.WritesStart{PlanID: ex.plan.ID}
	for _, op := range ops {
		details := map[string]any{"operation": op.Seq, "message": ex.message}
		if op.Path != "" {
			details["path"] = op.Path
		}
		if len(ops) > 1 {
			details["batch"] = []int64{ops[0].Seq, ops[len(ops)-1].Seq}
		}
		raw, err := json.Marshal(details)
		if err != nil {
			return nil, fmt.Errorf("plan %d: operation %d's event: %w", ex.plan.ID, op.Seq, err)
		}
		w.Seqs = append(w.Seqs, op.Seq)
		w.Events = append(w.Events, audit.Event{
			By: ex.a.By, Action: action, Result: audit.Started, ObjectType: op.ObjectType, Object: ex.name(op),
			NetBoxID: op.NetBoxID, PlanID: ex.plan.ID, Details: raw,
		})
	}
	return ex.a.Store.StartWrites(ctx, w)
}

// finish records the outcome of writes sent together, as the client gave
// it, settling one that is uncertain by reading NetBox, and says whether the
// apply stops.
func (ex *execution) finish(ctx context.Context, ops []store.PlanOperation, bodies []json.RawMessage, events []int64,
	written []netbox.Written, err error, etag string,
) (*stop, error) {
	results := make([]settled, len(ops))
	var s *stop
	var we *netbox.WriteError
	switch {
	case err == nil:
		for i := range ops {
			results[i] = settled{result: store.OpSucceeded, written: written[i]}
		}
	case errors.As(err, &we) && we.Outcome == netbox.Refused && errors.Is(err, netbox.ErrPreconditionFailed):
		text := errorText(err)
		for i := range ops {
			results[i] = settled{result: store.OpStale, note: text}
		}
		s = &stop{state: store.PlanStale, reason: store.StopStale, at: ops[0].Seq, text: text, err: err}
	case errors.As(err, &we) && we.Outcome == netbox.Refused:
		text := errorText(err)
		for i := range ops {
			results[i] = settled{result: store.OpRefused, note: objectError(we, i, len(ops), text)}
		}
		s = &stop{state: store.PlanFailed, reason: store.StopRefused, at: ops[0].Seq, text: text, err: err}
	case errors.As(err, &we) && we.Outcome == netbox.NotSent:
		text := errorText(err)
		for i := range ops {
			results[i] = settled{result: store.OpNotSent, note: text}
		}
		s = &stop{state: store.PlanFailed, reason: store.StopNotSent, at: ops[0].Seq, text: text, err: err}
	default:
		// Uncertain: NetBox may have made it.
		if ctx.Err() != nil {
			// Stopped mid-write: recovery settles it.
			return nil, fmt.Errorf("plan %d: stopped while operation %d was sent, which NetBox may have made: %w", ex.plan.ID, ops[0].Seq, ctx.Err())
		}
		text := errorText(err)
		if err := ex.wait(ctx, time.Now()); err != nil {
			return nil, fmt.Errorf("plan %d: stopped while settling operation %d, which NetBox may have made: %w", ex.plan.ID, ops[0].Seq, err)
		}
		var serr error
		if results, serr = ex.settle(ctx, ops, bodies, etag, false); serr != nil {
			return nil, fmt.Errorf("plan %d: %w", ex.plan.ID, serr)
		}
		// Waiting to settle may have outlasted the lock, as in recovery.
		if err := ex.a.Lock.Check(ctx); err != nil {
			return nil, fmt.Errorf("plan %d: stopped after settling operation %d, which NetBox may have made, since this process may no longer hold the apply lock: %w", ex.plan.ID, ops[0].Seq, err)
		}
		for i := range results {
			results[i].note = strings.TrimSpace(text + "; " + results[i].note)
		}
		s = &stop{state: store.PlanFailed, reason: store.StopUncertain, at: ops[0].Seq, text: text, err: err}
	}
	if we != nil && we.RequestID != "" {
		// NetBox's changelog holds what the request made by it.
		for i := range results {
			results[i].written.RequestID = we.RequestID
		}
	}
	if err := ex.record(ctx, ops, events, results, false); err != nil {
		return nil, err
	}
	return s, nil
}

// settled is an operation's outcome as recorded: its result, the object it
// wrote, and what went wrong or how it was settled.
type settled struct {
	result  string
	written netbox.Written
	note    string
}

// record records writes' results, each completing its write's event, with
// the links the writes that succeeded make.
func (ex *execution) record(ctx context.Context, ops []store.PlanOperation, events []int64, results []settled, recovered bool) error {
	var done []store.WriteDone
	var links []store.LinkChange
	for i, op := range ops {
		r := results[i]
		d := store.WriteDone{Seq: op.Seq, Result: r.result, RequestID: r.written.RequestID}
		if r.result != store.OpSucceeded {
			d.Error = r.note
			if d.Error == "" {
				d.Error = r.result
			}
		}
		if op.Kind == "create" && r.result == store.OpSucceeded {
			d.WrittenID = r.written.ID
		}
		action, result := audit.ObjectCreated, audit.Succeeded
		if op.Kind == "update" {
			action = audit.ObjectUpdated
		}
		if r.result != store.OpSucceeded {
			result = audit.Failed
		}
		details := map[string]any{"operation": op.Seq, "result": r.result}
		if r.written.RequestID != "" {
			details["request_id"] = r.written.RequestID
		}
		if r.written.ETag != "" {
			details["etag"] = r.written.ETag
		}
		if recovered {
			details["recovered"] = true
		}
		if r.result == store.OpSucceeded && r.note != "" {
			details["settled"] = r.note
		}
		raw, err := json.Marshal(details)
		if err != nil {
			return fmt.Errorf("plan %d: operation %d's event: %w", ex.plan.ID, op.Seq, err)
		}
		id := op.NetBoxID
		if d.WrittenID != 0 {
			id = d.WrittenID
		}
		d.Event = &audit.Event{
			By: ex.a.By, Action: action, Result: result, Completes: events[i], Error: d.Error, ObjectType: op.ObjectType,
			Object: ex.name(op), NetBoxID: id, PlanID: ex.plan.ID, Details: raw,
		}
		done = append(done, d)
		if r.result == store.OpSucceeded {
			ex.wrote(op.Seq, r.written)
			if l, ok := ex.linkOf(op, d.WrittenID); ok {
				links = append(links, l)
			}
		}
	}
	if err := ex.complete(ctx, done, links); err != nil {
		return err
	}
	for i, op := range ops {
		ex.progress(op, results[i].result, done[i].WrittenID)
	}
	return nil
}

// linkOf is the link a create that succeeded makes, if it makes one: a
// prerequisite's, or its request's, linked to the object created; in a
// branch's run, a link to an object only the branch holds.
func (ex *execution) linkOf(op store.PlanOperation, id int64) (store.LinkChange, bool) {
	if op.Kind != "create" || id == 0 {
		return store.LinkChange{}, false
	}
	switch {
	case op.NewLink != nil:
		return store.LinkChange{Link: store.Link{
			ObjectType: op.ObjectType, NetBoxID: id, Follows: *op.NewLink, Object: op.Object, BranchSchemaID: ex.run.BranchSchemaID,
		}, Name: ex.name(op)}, true
	case op.Path == "" && op.LinkID != 0:
		l, ok := ex.links[op.LinkID]
		if !ok || !l.Requested() {
			return store.LinkChange{}, false
		}
		l.NetBoxID, l.BranchSchemaID = id, ex.run.BranchSchemaID
		return store.LinkChange{Link: l, Name: ex.name(op)}, true
	}
	return store.LinkChange{}, false
}

// complete records writes done and the links they make, and keeps the links
// made.
func (ex *execution) complete(ctx context.Context, done []store.WriteDone, links []store.LinkChange) error {
	w := store.WritesDone{PlanID: ex.plan.ID, Writes: done}
	if len(links) > 0 {
		w.Links, w.Loads = links, ex.loads
	}
	made, err := ex.a.Store.CompleteWrites(ctx, ex.a.By, w)
	if err != nil {
		return err
	}
	for _, c := range made {
		ex.links[c.Link.ID] = c.Link
	}
	ex.result.Links = append(ex.result.Links, made...)
	for _, d := range done {
		ex.result.Results[d.Result]++
	}
	return nil
}

// progress tells of an operation's result.
func (ex *execution) progress(op store.PlanOperation, result string, written int64) {
	ex.reached++
	if ex.a.Progress != nil {
		ex.a.Progress(Progress{Reached: ex.reached, Of: len(ex.plan.Operations), Operation: op, Name: ex.name(op), Result: result, WrittenID: written})
	}
}

// end ends the apply, completing its plan.applied event.
func (ex *execution) end(ctx context.Context, s stop) (Result, error) {
	ex.result.State, ex.result.StopReason, ex.result.StoppedAt, ex.result.StopError, ex.result.Err = s.state, s.reason, s.at, s.text, s.err
	end, err := ex.endOf(s, nil)
	if err != nil {
		return ex.result, err
	}
	if err := ex.a.Store.EndApply(ctx, end); err != nil {
		return ex.result, err
	}
	return ex.result, nil
}

// endOf is the record of an apply's end.
func (ex *execution) endOf(s stop, others []audit.Event) (store.ApplyEnd, error) {
	result := audit.Succeeded
	if s.state != store.PlanApplied {
		result = audit.Failed
	}
	counts, err := json.Marshal(map[string]any{"results": ex.result.Results, "stop_reason": s.reason, "stopped_at": s.at})
	if err != nil {
		return store.ApplyEnd{}, fmt.Errorf("plan %d: write its apply's end: %w", ex.plan.ID, err)
	}
	return store.ApplyEnd{
		PlanID: ex.plan.ID, State: s.state, StopReason: s.reason, StoppedAt: s.at, StopError: s.text,
		Event: audit.Event{
			By: ex.a.By, Action: audit.PlanApplied, Result: result, Completes: ex.eventID, Error: s.text, PlanID: ex.plan.ID, Details: counts,
		},
		Others: others,
	}, nil
}

// wait waits until the settle time has passed since from.
func (ex *execution) wait(ctx context.Context, from time.Time) error {
	d := ex.a.Settle
	switch {
	case d < 0:
		return nil
	case d == 0:
		d = DefaultSettle
	}
	d -= time.Since(from)
	if d <= 0 {
		return nil
	}
	if ex.a.Sleep != nil {
		return ex.a.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// errorText writes an error as an operation's record holds it: text, from
// NetBox's answer as much as from TrueUp, with NUL bytes and invalid UTF-8,
// which PostgreSQL's text can't hold, replaced. Commands escape the rest when
// they print it.
func errorText(err error) string {
	s := strings.Map(func(r rune) rune {
		if r == 0 || r == unicode.ReplacementChar {
			return unicode.ReplacementChar
		}
		return r
	}, strings.ToValidUTF8(err.Error(), string(unicode.ReplacementChar)))
	if s == "" {
		return "failed"
	}
	return s
}

// objectError is what NetBox said of the object at index i of a batch it
// refused, or what it said of all of them.
func objectError(we *netbox.WriteError, i, n int, all string) string {
	if n == 1 {
		return all
	}
	for _, o := range we.Objects {
		if o.Index != i {
			continue
		}
		var parts []string
		for _, f := range o.Errors {
			if f.Field != "" {
				parts = append(parts, f.Field+": "+f.Message)
			} else {
				parts = append(parts, f.Message)
			}
		}
		if len(parts) > 0 {
			return errorText(errors.New(strings.Join(parts, "; ")))
		}
	}
	return "NetBox refused the batch, which creates all of its objects or none: " + all
}
