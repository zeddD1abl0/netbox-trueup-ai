package storetest

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// applyActions are the actions of applies.
var applyActions = []audit.Action{
	audit.PlanApplied, audit.ObjectCreated, audit.ObjectUpdated, audit.LinkAdded, audit.LinkReverted, audit.LinkRemoved, audit.PlanRecovered,
}

// applyFixture is a plan ready to apply, in main or a branch, with the
// links it acts for: a request for device type A, which operations 2 and 3
// create, a link to B, which operation 4 updates, and a request for D, which
// operation 5 links. Operation 1 creates the manufacturer AT&T, which gets a
// link of its own.
type applyFixture struct {
	lib               loaded
	run               store.Run
	plan              store.Plan
	reqA, linkB, reqD store.Link
}

func newApplyFixture(t *testing.T, s store.Store, target store.Target) applyFixture {
	t.Helper()
	f := applyFixture{lib: loadDefinitions(t, s, "lib", "v1", t0,
		definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"), definition("Dell/b.yaml", "B", "v1"), definition("Dell/d.yaml", "D", "v1"))}
	made := change(t, s, linkRun(f.lib), func([]store.Link) []store.LinkChange {
		return []store.LinkChange{
			{Link: store.Link{ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}, Name: "Dell / A"},
			{Link: store.Link{ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/b.yaml", "B"), Object: object("B")}, Name: "Dell / B"},
			{Link: store.Link{ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/d.yaml", "D"), Object: object("D")}, Name: "Dell / D"},
		}
	})
	f.reqA, f.linkB, f.reqD = made[0].Link, made[1].Link, made[2].Link
	atAndT := follows("lib", "", "AT&T")
	p := planOf("CHG-9", f.lib)
	p.Files = []store.PlanFile{{Source: "lib", Path: "Dell/a.yaml", Digest: file("Dell/a.yaml", "v1").Digest}}
	p.Operations = []store.PlanOperation{
		{Seq: 1, Kind: "create", ObjectType: "dcim.manufacturer", Object: `{"name":"AT&T"}`, NewLink: &atAndT, Body: json.RawMessage(`{"name":"AT&T","slug":"at-t"}`), Source: "lib"},
		{
			Seq: 2, Kind: "create", ObjectType: "dcim.devicetype", Object: object("A"), LinkID: f.reqA.ID,
			Body: json.RawMessage(`{"manufacturer":{"$operation":1},"model":"A","slug":"dell-a"}`), Source: "lib", File: "Dell/a.yaml",
		},
		{
			Seq: 3, Kind: "create", ObjectType: "dcim.interfacetemplate", Object: object("A"), Path: "interfaces[eth0]", LinkID: f.reqA.ID,
			Body: json.RawMessage(`{"device_type":{"$operation":2},"name":"eth0","type":"1000base-t"}`), Source: "lib", File: "Dell/a.yaml",
		},
		{
			Seq: 4, Kind: "update", ObjectType: "dcim.devicetype", Object: object("B"), NetBoxID: 3, LinkID: f.linkB.ID, ETag: `W/"3-1"`,
			Body: json.RawMessage(`{"part_number":"PN-B"}`), Changes: json.RawMessage(`[{"path":"part_number","before":"","after":"PN-B"}]`),
			Source: "lib", File: "Dell/b.yaml",
		},
		{Seq: 5, Kind: "link", ObjectType: "dcim.devicetype", Object: object("D"), NetBoxID: 4, LinkID: f.reqD.ID, ETag: `W/"4-1"`, Source: "lib", File: "Dell/d.yaml"},
	}
	got := recordPlan(t, s, planRun(target, links(t, s), p))
	f.run, f.plan = got.Run, stored(p, got.PlanID, got.Run.ID)
	return f
}

// start is an ApplyStart of the fixture's plan, which verifies nothing.
func (f applyFixture) start() store.ApplyStart {
	return store.ApplyStart{
		PlanID: f.plan.ID, NetBoxURL: netboxURL, Verify: func(store.ApplyState) error { return nil },
		Event: audit.Event{By: By, Action: audit.PlanApplied, Result: audit.Started, PlanID: f.plan.ID, Details: json.RawMessage(`{}`)},
	}
}

// loads are the plan's sources' loads.
func (f applyFixture) loads() []store.SourceLoad {
	return []store.SourceLoad{f.lib.sourceLoad()}
}

func beginApply(t *testing.T, s store.Store, start store.ApplyStart) store.ApplyStarted {
	t.Helper()
	got, err := s.BeginApply(t.Context(), start)
	if err != nil {
		t.Fatalf("BeginApply: %v", err)
	}
	return got
}

// writeEvent is the event of a write, started, of the fixture's plan.
func (f applyFixture) writeEvent(action audit.Action, op store.PlanOperation) audit.Event {
	return audit.Event{
		By: By, Action: action, Result: audit.Started, ObjectType: op.ObjectType, Object: op.Object, PlanID: f.plan.ID,
		NetBoxID: op.NetBoxID, Details: json.RawMessage(fmt.Sprintf(`{"operation":%d}`, op.Seq)),
	}
}

// startWrite records one operation's write as started, and returns its
// event's ID.
func (f applyFixture) startWrite(t *testing.T, s store.Store, seq int64) int64 {
	t.Helper()
	op := f.plan.Operations[seq-1]
	action := audit.ObjectCreated
	if op.Kind == "update" {
		action = audit.ObjectUpdated
	}
	ids, err := s.StartWrites(t.Context(), store.WritesStart{PlanID: f.plan.ID, Seqs: []int64{seq}, Events: []audit.Event{f.writeEvent(action, op)}})
	if err != nil {
		t.Fatalf("StartWrites(%d): %v", seq, err)
	}
	if len(ids) != 1 || ids[0] <= 0 {
		t.Fatalf("StartWrites(%d) = %v, want one event's ID", seq, ids)
	}
	return ids[0]
}

// done is an operation's write done, completing its started event.
func (f applyFixture) done(seq, event int64, result string, written int64, errText string) store.WriteDone {
	op := f.plan.Operations[seq-1]
	action, eventResult := audit.ObjectCreated, audit.Succeeded
	if op.Kind == "update" {
		action = audit.ObjectUpdated
	}
	if result != store.OpSucceeded {
		eventResult = audit.Failed
	}
	d := store.WriteDone{Seq: seq, Result: result, WrittenID: written, RequestID: fmt.Sprintf("req-%d", seq), Error: errText}
	if event != 0 {
		d.Event = &audit.Event{
			By: By, Action: action, Result: eventResult, Completes: event, Error: errText, ObjectType: op.ObjectType, Object: op.Object,
			PlanID: f.plan.ID, NetBoxID: max(op.NetBoxID, written), Details: json.RawMessage(`{}`),
		}
	}
	return d
}

func completeWrites(t *testing.T, s store.Store, w store.WritesDone) []store.LinkChange {
	t.Helper()
	got, err := s.CompleteWrites(t.Context(), By, w)
	if err != nil {
		t.Fatalf("CompleteWrites: %v", err)
	}
	return got
}

// end is the end of the fixture's apply, whose event was started.
func (f applyFixture) end(event int64, state, reason string, at int64, errText string) store.ApplyEnd {
	result := audit.Succeeded
	if state != store.PlanApplied {
		result = audit.Failed
	}
	return store.ApplyEnd{
		PlanID: f.plan.ID, State: state, StopReason: reason, StoppedAt: at, StopError: errText,
		Event: audit.Event{By: By, Action: audit.PlanApplied, Result: result, Completes: event, Error: errText, PlanID: f.plan.ID, Details: json.RawMessage(`{}`)},
	}
}

// applyAll applies the whole of the fixture's plan, with its writes made in
// the branch given, or "" for main, and returns the event its start
// recorded.
func (f applyFixture) applyAll(t *testing.T, s store.Store, branch string) int64 {
	t.Helper()
	started := beginApply(t, s, f.start())
	atAndT := store.Link{ObjectType: "dcim.manufacturer", NetBoxID: 21, Follows: follows("lib", "", "AT&T"), Object: `{"name":"AT&T"}`, BranchSchemaID: branch}
	a := f.reqA
	a.NetBoxID, a.BranchSchemaID = 22, branch
	d := f.reqD
	d.NetBoxID = 4
	completeWrites(t, s, store.WritesDone{
		PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(1, f.startWrite(t, s, 1), store.OpSucceeded, 21, "")},
		Links: []store.LinkChange{{Link: atAndT, Name: "AT&T"}}, Loads: f.loads(),
	})
	completeWrites(t, s, store.WritesDone{
		PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(2, f.startWrite(t, s, 2), store.OpSucceeded, 22, "")},
		Links: []store.LinkChange{{Link: a, Name: "Dell / A"}}, Loads: f.loads(),
	})
	completeWrites(t, s, store.WritesDone{PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(3, f.startWrite(t, s, 3), store.OpSucceeded, 23, "")}})
	completeWrites(t, s, store.WritesDone{PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(4, f.startWrite(t, s, 4), store.OpSucceeded, 0, "")}})
	completeWrites(t, s, store.WritesDone{
		PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(5, 0, store.OpSucceeded, 0, "")},
		Links: []store.LinkChange{{Link: d, Name: "Dell / D"}}, Loads: f.loads(),
	})
	if err := s.EndApply(t.Context(), f.end(started.EventID, store.PlanApplied, "", 0, "")); err != nil {
		t.Fatalf("EndApply: %v", err)
	}
	return started.EventID
}

// withoutApplyTimes leaves the times an apply records out of comparisons,
// which checkApplyTimes checks.
var withoutApplyTimes = cmp.Options{
	cmpopts.IgnoreFields(store.Apply{}, "StartedAt", "EndedAt"),
	cmpopts.IgnoreFields(store.PlanOperation{}, "StartedAt", "DoneAt"),
}

// checkApplyTimes checks the times of a plan's apply and its operations:
// between from and to, in UTC, each operation's start before its result,
// and the apply's end after both.
func checkApplyTimes(t *testing.T, p store.Plan, from, to time.Time) {
	t.Helper()
	from = from.Truncate(time.Microsecond)
	between := func(what string, at time.Time) {
		if at.Location() != time.UTC || at.Before(from) || at.After(to) {
			t.Errorf("plan %d: %s at %v, not between %v and %v in UTC", p.ID, what, at, from, to)
		}
	}
	between("its apply started", p.Apply.StartedAt)
	if !p.Apply.EndedAt.IsZero() {
		between("its apply ended", p.Apply.EndedAt)
	}
	for _, op := range p.Operations {
		if op.EventID != 0 {
			between(fmt.Sprintf("operation %d started", op.Seq), op.StartedAt)
		} else if !op.StartedAt.IsZero() {
			t.Errorf("plan %d: operation %d sent nothing, and started at %v", p.ID, op.Seq, op.StartedAt)
		}
		if op.Result != "" && op.Result != store.OpStarted {
			between(fmt.Sprintf("operation %d done", op.Seq), op.DoneAt)
		}
	}
}

func testApply(t *testing.T, s store.Store) {
	before := time.Now()
	f := newApplyFixture(t, s, mainOf)
	event := f.applyAll(t, s, "")

	want := f.plan
	want.State = store.PlanApplied
	want.Apply = store.Apply{EventID: event}
	results := []struct {
		written int64
		event   bool
	}{{21, true}, {22, true}, {23, true}, {0, true}, {0, false}}
	ops := append([]store.PlanOperation(nil), want.Operations...)
	for i, r := range results {
		ops[i].Result, ops[i].WrittenID, ops[i].RequestID = store.OpSucceeded, r.written, fmt.Sprintf("req-%d", i+1)
	}
	want.Operations = ops
	got := readPlan(t, s, f.plan.ID)
	for i, op := range got.Operations {
		if (op.EventID != 0) != results[i].event {
			t.Errorf("operation %d has event %d", op.Seq, op.EventID)
		}
		want.Operations[i].EventID = op.EventID
	}
	if diff := cmp.Diff(want, got, asText, withoutApplyTimes); diff != "" {
		t.Errorf("the plan applied (-want +got):\n%s", diff)
	}
	checkApplyTimes(t, got, before, time.Now())

	// The links the writes made, each naming the plan.
	atAndT := store.Link{NetBoxURL: netboxURL, ObjectType: "dcim.manufacturer", NetBoxID: 21, Follows: follows("lib", "", "AT&T"), Object: `{"name":"AT&T"}`}
	a, b, d := f.reqA, f.linkB, f.reqD
	a.NetBoxID, d.NetBoxID = 22, 4
	checkLinks(t, s, before, time.Now(), a, b, d, atAndT)

	page := listEvents(t, s, audit.Filter{PlanID: f.plan.ID, Actions: applyActions})
	byOp := func(action audit.Action, result audit.Result, completes int64, seq int64, netboxID int64, details string) audit.Event {
		op := f.plan.Operations[seq-1]
		return audit.Event{
			By: By, Action: action, Result: result, Completes: completes, ObjectType: op.ObjectType, Object: op.Object, NetBoxURL: netboxURL,
			NetBoxID: netboxID, RunID: f.run.ID, PlanID: f.plan.ID, ChangeRef: "CHG-9", Details: json.RawMessage(details),
		}
	}
	linkAdded := func(source, typ, name string, netboxID int64, fields map[string]any) audit.Event {
		e := linkEvent(audit.LinkAdded, source, typ, name, netboxID, details(t, fields))
		e.RunID, e.PlanID, e.ChangeRef = f.run.ID, f.plan.ID, "CHG-9"
		return e
	}
	events := page.Events
	if len(events) != 13 {
		t.Fatalf("the apply recorded %d events, not 13: %+v", len(events), events)
	}
	ids := func(i int) int64 { return events[i].ID }
	checkEvents(t, events, before, time.Now(),
		audit.Event{By: By, Action: audit.PlanApplied, Result: audit.Started, NetBoxURL: netboxURL, RunID: f.run.ID, PlanID: f.plan.ID, ChangeRef: "CHG-9", Details: json.RawMessage(`{}`)},
		byOp(audit.ObjectCreated, audit.Started, 0, 1, 0, `{"operation":1}`),
		byOp(audit.ObjectCreated, audit.Succeeded, ids(1), 1, 21, `{}`),
		linkAdded("lib", "dcim.manufacturer", "AT&T", 21, map[string]any{"link": links(t, s)[3].ID, "follows": follows("lib", "", "AT&T"), "version": "v1"}),
		byOp(audit.ObjectCreated, audit.Started, 0, 2, 0, `{"operation":2}`),
		byOp(audit.ObjectCreated, audit.Succeeded, ids(4), 2, 22, `{}`),
		linkAdded("lib", "dcim.devicetype", "Dell / A", 22, map[string]any{"link": a.ID, "follows": a.Follows, "version": "v1", "requested_at": a.RequestedAt}),
		byOp(audit.ObjectCreated, audit.Started, 0, 3, 0, `{"operation":3}`),
		byOp(audit.ObjectCreated, audit.Succeeded, ids(7), 3, 23, `{}`),
		byOp(audit.ObjectUpdated, audit.Started, 0, 4, 3, `{"operation":4}`),
		byOp(audit.ObjectUpdated, audit.Succeeded, ids(9), 4, 3, `{}`),
		linkAdded("lib", "dcim.devicetype", "Dell / D", 4, map[string]any{"link": d.ID, "follows": d.Follows, "version": "v1", "requested_at": d.RequestedAt}),
		audit.Event{By: By, Action: audit.PlanApplied, Result: audit.Succeeded, Completes: ids(0), NetBoxURL: netboxURL, RunID: f.run.ID, PlanID: f.plan.ID, ChangeRef: "CHG-9", Details: json.RawMessage(`{}`)},
	)

	// The writes, the latest first, as history lists them.
	all, err := s.Writes(t.Context(), store.WriteFilter{})
	if err != nil {
		t.Fatalf("Writes: %v", err)
	}
	var seqs []int64
	for _, w := range all {
		seqs = append(seqs, w.Operation.Seq)
		if w.PlanID != f.plan.ID || w.PlanState != store.PlanApplied || w.ChangeRef != "CHG-9" || w.Run.ID != f.run.ID || w.Run.NetBoxURL != netboxURL || w.Operation.Body != nil {
			t.Errorf("write %+v isn't plan %d's, applied, of run %d, without its body", w, f.plan.ID, f.run.ID)
		}
	}
	if !cmp.Equal(seqs, []int64{5, 4, 3, 2, 1}) {
		t.Errorf("Writes gives operations %v, not 5 to 1", seqs)
	}
	for _, c := range []struct {
		filter store.WriteFilter
		want   int
	}{
		{store.WriteFilter{Max: 2}, 2},
		{store.WriteFilter{PlanID: f.plan.ID}, 5},
		{store.WriteFilter{PlanID: f.plan.ID + 1}, 0},
		{store.WriteFilter{RunID: f.run.ID, ChangeRef: "CHG-9"}, 5},
		{store.WriteFilter{ChangeRef: "CHG-1"}, 0},
		{store.WriteFilter{Since: before}, 5},
		{store.WriteFilter{Until: before}, 0},
		{store.WriteFilter{Since: time.Now().Add(time.Hour)}, 0},
	} {
		got, err := s.Writes(t.Context(), c.filter)
		if err != nil {
			t.Fatalf("Writes(%+v): %v", c.filter, err)
		}
		if len(got) != c.want {
			t.Errorf("Writes(%+v) gives %d, not %d", c.filter, len(got), c.want)
		}
	}

	// The run lists the plan applied, and planning again supersedes nothing.
	next := recordPlan(t, s, planRun(mainOf, links(t, s), planOf("", f.lib)))
	if next.Started || next.Superseded != 0 {
		t.Errorf("RecordPlan after an apply = %+v, want the run's next plan, superseding none", next)
	}
	checkPlan(t, s, got)
	ended := endRun(t, s, store.RunEnd{ID: f.run.ID, State: store.RunFinished})
	if !cmp.Equal(ended.Plans, []int64{next.PlanID}) || len(ended.Reverted) != 0 {
		t.Errorf("EndRun = %+v, want plan %d closed and no links given back", ended, next.PlanID)
	}
	checkPlan(t, s, got)
}

func testApplyRefusals(t *testing.T, s store.Store) {
	f := newApplyFixture(t, s, mainOf)
	lab := recordPlan(t, s, planRun(branch("lab"), links(t, s), planOf("", f.lib)))
	before := listEvents(t, s, audit.Filter{})

	// Verify's error, and plans that can't be applied, record nothing.
	stale := errors.New("stale")
	start := f.start()
	start.Verify = func(st store.ApplyState) error {
		switch {
		case st.Plan.ID != f.plan.ID || st.Run.ID != f.run.ID || len(st.Plan.Operations) != 5:
			return fmt.Errorf("verifying %+v", st.Plan)
		case len(st.Links) != 3 || st.Links[0].ID != f.reqA.ID:
			return fmt.Errorf("verifying links %+v", st.Links)
		case !st.Sources["lib"].Found || st.Sources["lib"].Status.Loaded != f.lib.status.Loaded || st.Sources["lib"].Digests["Dell/a.yaml"] != file("Dell/a.yaml", "v1").Digest:
			return fmt.Errorf("verifying sources %+v", st.Sources)
		}
		return stale
	}
	if _, err := s.BeginApply(t.Context(), start); !errors.Is(err, stale) {
		t.Errorf("BeginApply, stale = %v, want Verify's error", err)
	}
	other := f.start()
	other.NetBoxURL = "https://other.example.com"
	if _, err := s.BeginApply(t.Context(), other); !errors.Is(err, store.ErrNotReady) {
		t.Errorf("BeginApply of another NetBox = %v, want ErrNotReady", err)
	}
	missing := f.start()
	missing.PlanID, missing.Event.PlanID = lab.PlanID+100, lab.PlanID+100
	if _, err := s.BeginApply(t.Context(), missing); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("BeginApply of no plan = %v, want ErrNotFound", err)
	}
	for _, bad := range []func(*store.ApplyStart){
		func(a *store.ApplyStart) { a.Verify = nil },
		func(a *store.ApplyStart) { a.Event.Result = audit.Succeeded },
		func(a *store.ApplyStart) { a.Event.PlanID++ },
		func(a *store.ApplyStart) { a.NetBoxURL = "" },
	} {
		a := f.start()
		bad(&a)
		if _, err := s.BeginApply(t.Context(), a); err == nil {
			t.Errorf("BeginApply(%+v) took it", a)
		}
	}
	checkPlan(t, s, f.plan)
	if after := listEvents(t, s, audit.Filter{}); len(after.Events) != len(before.Events) {
		t.Errorf("refusals recorded %d events", len(after.Events)-len(before.Events))
	}

	// While one plan of the NetBox applies, no other starts, its links
	// don't change, and its run neither plans nor ends; other targets plan.
	started := beginApply(t, s, f.start())
	if started.Plan.State != store.PlanApplying || started.Run.ID != f.run.ID || started.EventID <= 0 {
		t.Errorf("BeginApply = %+v, want plan %d applying", started, f.plan.ID)
	}
	labStart := f.start()
	labStart.PlanID, labStart.Event.PlanID = lab.PlanID, lab.PlanID
	for name, try := range map[string]func() error{
		"BeginApply again":             func() error { _, err := s.BeginApply(t.Context(), f.start()); return err },
		"BeginApply in another target": func() error { _, err := s.BeginApply(t.Context(), labStart); return err },
		"ChangeLinks": func() error {
			_, err := s.ChangeLinks(t.Context(), By, linkRun(f.lib), func([]store.Link) ([]store.LinkChange, error) { return nil, nil })
			return err
		},
		"RecordPlan": func() error {
			_, err := s.RecordPlan(t.Context(), By, planRun(mainOf, links(t, s), planOf("", f.lib)))
			return err
		},
		"EndRun": func() error {
			_, err := s.EndRun(t.Context(), By, store.RunEnd{ID: f.run.ID, State: store.RunAbandoned})
			return err
		},
	} {
		if err := try(); !errors.Is(err, store.ErrApplying) {
			t.Errorf("%s while applying = %v, want ErrApplying", name, err)
		}
	}
	if got := recordPlan(t, s, planRun(branch("lab"), links(t, s), planOf("", f.lib))); got.Superseded != lab.PlanID {
		t.Errorf("RecordPlan in another target = %+v, want plan %d superseded", got, lab.PlanID)
	}

	// Writes are started once, links send nothing, and a result completes
	// its write's event, if it was started.
	id := f.startWrite(t, s, 1)
	op := f.plan.Operations[0]
	for name, w := range map[string]store.WritesStart{
		"again":  {PlanID: f.plan.ID, Seqs: []int64{1}, Events: []audit.Event{f.writeEvent(audit.ObjectCreated, op)}},
		"a link": {PlanID: f.plan.ID, Seqs: []int64{5}, Events: []audit.Event{f.writeEvent(audit.ObjectCreated, f.plan.Operations[4])}},
		"none":   {PlanID: f.plan.ID, Seqs: []int64{9}, Events: []audit.Event{f.writeEvent(audit.ObjectCreated, op)}},
		"twice":  {PlanID: f.plan.ID, Seqs: []int64{2, 2}, Events: []audit.Event{f.writeEvent(audit.ObjectCreated, op), f.writeEvent(audit.ObjectCreated, op)}},
	} {
		if _, err := s.StartWrites(t.Context(), w); err == nil {
			t.Errorf("StartWrites %s took it", name)
		}
	}
	if err := s.EndApply(t.Context(), f.end(started.EventID, store.PlanFailed, store.StopStopped, 0, "stopped")); err == nil {
		t.Error("EndApply with a write started took it")
	}
	for name, w := range map[string]store.WritesDone{
		"without its event":      {PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(1, 0, store.OpSucceeded, 21, "")}},
		"of another's event":     {PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(1, started.EventID, store.OpSucceeded, 21, "")}},
		"not started, an event":  {PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(2, id, store.OpSucceeded, 22, "")}},
		"an update's written ID": {PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(4, 0, store.OpSucceeded, 3, "")}},
		"removing a link": {
			PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(1, id, store.OpSucceeded, 21, "")},
			Links: []store.LinkChange{{Link: f.linkB, Remove: true, Name: "Dell / B"}}, Loads: f.loads(),
		},
	} {
		if _, err := s.CompleteWrites(t.Context(), By, w); err == nil {
			t.Errorf("CompleteWrites %s took it", name)
		}
	}

	// The write refused fails the plan.
	completeWrites(t, s, store.WritesDone{PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(1, id, store.OpRefused, 0, "400: slug taken")}})
	if err := s.EndApply(t.Context(), f.end(started.EventID, store.PlanFailed, store.StopRefused, 1, "400: slug taken")); err != nil {
		t.Fatalf("EndApply: %v", err)
	}
	if err := s.EndApply(t.Context(), f.end(started.EventID, store.PlanFailed, store.StopRefused, 1, "400: slug taken")); !errors.Is(err, store.ErrNotApplying) {
		t.Errorf("EndApply again = %v, want ErrNotApplying", err)
	}
	if _, err := s.StartWrites(t.Context(), store.WritesStart{PlanID: f.plan.ID, Seqs: []int64{2}, Events: []audit.Event{f.writeEvent(audit.ObjectCreated, op)}}); !errors.Is(err, store.ErrNotApplying) {
		t.Errorf("StartWrites after the end = %v, want ErrNotApplying", err)
	}
	got := readPlan(t, s, f.plan.ID)
	if got.State != store.PlanFailed || got.Apply.StopReason != store.StopRefused || got.Apply.StoppedAt != 1 || got.Apply.StopError != "400: slug taken" ||
		got.Operations[0].Result != store.OpRefused || got.Operations[0].Error != "400: slug taken" || got.Operations[1].Result != "" {
		t.Errorf("the plan failed = %+v", got)
	}
	if _, err := s.BeginApply(t.Context(), f.start()); !errors.Is(err, store.ErrNotReady) {
		t.Errorf("BeginApply of a plan failed = %v, want ErrNotReady", err)
	}
	// Its run plans and ends again, keeping the plan failed.
	recordPlan(t, s, planRun(mainOf, links(t, s), planOf("", f.lib)))
	endRun(t, s, store.RunEnd{ID: f.run.ID, State: store.RunAbandoned})
	if got := readPlan(t, s, f.plan.ID); got.State != store.PlanFailed || len(got.Operations) != 5 {
		t.Errorf("the plan failed, once its run was abandoned, is %s with %d operations", got.State, len(got.Operations))
	}

	for _, bad := range []store.ApplyEnd{
		f.end(started.EventID, store.PlanReady, "", 0, ""),
		f.end(started.EventID, store.PlanApplied, store.StopStale, 0, "x"),
		f.end(started.EventID, store.PlanStale, store.StopRefused, 0, "x"),
		f.end(started.EventID, store.PlanFailed, store.StopRefused, 0, ""),
		f.end(started.EventID, store.PlanFailed, "", 2, ""),
		f.end(0, store.PlanApplied, "", 0, ""),
	} {
		if err := bad.Check(); err == nil {
			t.Errorf("ApplyEnd %+v checks", bad)
		}
	}
}

func testApplyInBranch(t *testing.T, s store.Store) {
	before := time.Now()
	lab := branch("lab")
	f := newApplyFixture(t, s, lab)
	f.applyAll(t, s, lab.BranchSchemaID)

	atAndT := store.Link{NetBoxURL: netboxURL, ObjectType: "dcim.manufacturer", NetBoxID: 21, Follows: follows("lib", "", "AT&T"), Object: `{"name":"AT&T"}`, BranchSchemaID: "lab00001"}
	a, b, d := f.reqA, f.linkB, f.reqD
	a.NetBoxID, a.BranchSchemaID, d.NetBoxID = 22, "lab00001", 4
	all := checkLinks(t, s, before, time.Now(), a, b, d, atAndT)

	// Other targets see the branch's objects as the requests they were.
	inMain := store.LinksIn(all, "")
	if !inMain[0].InOtherBranch() || inMain[0].NetBoxID != 0 || !inMain[0].LinkedAt.IsZero() || inMain[1].InOtherBranch() || !inMain[3].InOtherBranch() {
		t.Errorf("LinksIn main = %+v, want A and AT&T as requests linked in another branch", inMain)
	}
	if inLab := store.LinksIn(all, "lab00001"); !cmp.Equal(inLab, all) {
		t.Errorf("LinksIn the branch = %+v, want the links as they are", inLab)
	}

	// Each write's run has the branch's record.
	writes, err := s.Writes(t.Context(), store.WriteFilter{RunID: f.run.ID})
	if err != nil {
		t.Fatalf("Writes: %v", err)
	}
	wantBranch := store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: lab.BranchSchemaID, ID: lab.BranchID, Name: lab.BranchName, State: store.BranchOpen}
	if len(writes) == 0 || slices.ContainsFunc(writes, func(w store.Write) bool { return w.Run.Branch == nil || !w.Run.Branch.Same(wantBranch) }) {
		t.Errorf("Writes in the branch = %+v, want each run with the branch's record", writes)
	}

	// Abandoning the run gives them back: A is requested again, and AT&T's
	// link, made with no request, goes.
	at := time.Now()
	ended := endRun(t, s, store.RunEnd{ID: f.run.ID, State: store.RunAbandoned, Name: func(l store.Link) string {
		if l.ObjectType == "dcim.manufacturer" {
			return "AT&T"
		}
		return "Dell / A"
	}})
	if len(ended.Reverted) != 2 || ended.Reverted[0].Remove || !ended.Reverted[1].Remove {
		t.Errorf("EndRun gave back %+v, want A requested again and AT&T removed", ended.Reverted)
	}
	if ended.Run.Branch == nil || !ended.Run.Branch.Same(wantBranch) {
		t.Errorf("EndRun gives the run's branch as %+v, want its record", ended.Run.Branch)
	}
	checkLinks(t, s, before, time.Now(), f.reqA, b, d)
	page := listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.LinkReverted, audit.LinkRemoved}})
	a.LinkedAt, atAndT.LinkedAt = all[0].LinkedAt, all[3].LinkedAt
	reverted := linkEvent(audit.LinkReverted, "lib", "dcim.devicetype", "Dell / A", 22, details(t, map[string]any{
		"link": a.ID, "follows": a.Follows, "linked_at": a.LinkedAt, "branch_only": true, "run_abandoned": f.run.ID, "requested_at": a.RequestedAt,
		"reason": store.ReasonRunAbandoned,
	}))
	removed := linkEvent(audit.LinkRemoved, "lib", "dcim.manufacturer", "AT&T", 21, details(t, map[string]any{
		"link": all[3].ID, "follows": atAndT.Follows, "linked_at": atAndT.LinkedAt, "branch_only": true, "run_abandoned": f.run.ID,
		"reason": store.ReasonRunAbandoned,
	}))
	// Each names the plan whose apply made the link.
	for _, e := range []*audit.Event{&reverted, &removed} {
		e.NetBoxBranch, e.RunID, e.PlanID, e.ChangeRef = "lab00001", f.run.ID, f.plan.ID, "CHG-9"
	}
	checkEvents(t, page.Events, at, time.Now(), reverted, removed)
}

// Abandoning a run of a branch gives back only the links its own applies
// made: those an earlier run of the branch made, and finished, stay, as the
// branch holds their objects.
func testAbandonKeepsOtherRuns(t *testing.T, s store.Store) {
	lab := branch("lab")
	f := newApplyFixture(t, s, lab)
	f.applyAll(t, s, lab.BranchSchemaID)
	made := links(t, s)
	endRun(t, s, store.RunEnd{ID: f.run.ID, State: store.RunFinished})
	next := recordPlan(t, s, planRun(lab, made, planOf("", f.lib)))
	if next.Run.ID == f.run.ID {
		t.Fatalf("the next plan is of run %d, which finished", next.Run.ID)
	}
	ended := endRun(t, s, store.RunEnd{ID: next.Run.ID, State: store.RunAbandoned, Name: func(store.Link) string { return "x" }})
	if len(ended.Reverted) != 0 {
		t.Errorf("EndRun gave back %+v, which another run made", ended.Reverted)
	}
	if diff := cmp.Diff(made, links(t, s)); diff != "" {
		t.Errorf("links (-before +after):\n%s", diff)
	}
}

// Abandoning a run of a branch gives back a link its apply made to an
// object an earlier run of the branch created, and whose link that run's
// abandoning gave back: the link is the latest write's.
func testAbandonRelinked(t *testing.T, s store.Store) {
	lab := branch("lab")
	f := newApplyFixture(t, s, lab)
	f.applyAll(t, s, lab.BranchSchemaID)
	endRun(t, s, store.RunEnd{ID: f.run.ID, State: store.RunAbandoned, Name: func(store.Link) string { return "x" }})

	// A, requested again, is still in the branch: the next run links it.
	p := planOf("CHG-10", f.lib)
	p.Files = []store.PlanFile{{Source: "lib", Path: "Dell/a.yaml", Digest: file("Dell/a.yaml", "v1").Digest}}
	p.Operations = []store.PlanOperation{
		{Seq: 1, Kind: "link", ObjectType: "dcim.devicetype", Object: object("A"), NetBoxID: 22, LinkID: f.reqA.ID, ETag: `W/"22-1"`, Source: "lib", File: "Dell/a.yaml"},
	}
	got := recordPlan(t, s, planRun(lab, links(t, s), p))
	if got.Run.ID == f.run.ID {
		t.Fatalf("the next plan is of run %d, which was abandoned", got.Run.ID)
	}
	next := applyFixture{lib: f.lib, run: got.Run, plan: stored(p, got.PlanID, got.Run.ID), reqA: f.reqA}
	started := beginApply(t, s, next.start())
	a := f.reqA
	a.NetBoxID, a.BranchSchemaID = 22, lab.BranchSchemaID
	completeWrites(t, s, store.WritesDone{
		PlanID: next.plan.ID, Writes: []store.WriteDone{next.done(1, 0, store.OpSucceeded, 0, "")},
		Links: []store.LinkChange{{Link: a, Name: "Dell / A"}}, Loads: next.loads(),
	})
	if err := s.EndApply(t.Context(), next.end(started.EventID, store.PlanApplied, "", 0, "")); err != nil {
		t.Fatalf("EndApply: %v", err)
	}

	at := time.Now()
	ended := endRun(t, s, store.RunEnd{ID: next.run.ID, State: store.RunAbandoned, Name: func(store.Link) string { return "Dell / A" }})
	if len(ended.Reverted) != 1 || ended.Reverted[0].Remove || ended.Reverted[0].Link.ID != f.reqA.ID {
		t.Errorf("EndRun gave back %+v, want A requested again", ended.Reverted)
	}
	page := listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.LinkReverted}, Since: at})
	if len(page.Events) != 1 || page.Events[0].PlanID != next.plan.ID || page.Events[0].RunID != next.run.ID {
		t.Errorf("link.reverted events = %+v, want one naming plan %d, of run %d", page.Events, next.plan.ID, next.run.ID)
	}
}

func testApplyLock(t *testing.T, s store.Store) {
	held, err := s.LockApply(t.Context(), netboxURL)
	if err != nil {
		t.Fatalf("LockApply: %v", err)
	}
	if err := held.Check(t.Context()); err != nil {
		t.Errorf("Check: %v", err)
	}
	if _, err := s.LockApply(t.Context(), netboxURL); !errors.Is(err, store.ErrApplyLocked) {
		t.Errorf("LockApply again = %v, want ErrApplyLocked", err)
	}
	other, err := s.LockApply(t.Context(), "https://other.example.com")
	if err != nil {
		t.Fatalf("LockApply of another NetBox: %v", err)
	}
	if err := other.Unlock(); err != nil {
		t.Errorf("Unlock: %v", err)
	}
	if err := held.Unlock(); err != nil {
		t.Errorf("Unlock: %v", err)
	}
	again, err := s.LockApply(t.Context(), netboxURL)
	if err != nil {
		t.Fatalf("LockApply once unlocked: %v", err)
	}
	if err := again.Unlock(); err != nil {
		t.Errorf("Unlock: %v", err)
	}
}

// CheckApplySchema checks that the columns applies record refuse values that
// break their rules, set as they are with try, apart from the checks Go
// makes before recording them.
func CheckApplySchema(t *testing.T, s store.Store, try func(statement string) error) {
	t.Helper()
	f := newApplyFixture(t, s, mainOf)
	const at = "'2026-10-26T01:02:04.456789Z'"
	planSet := func(set string) string { return fmt.Sprintf("UPDATE plans SET %s WHERE id = %d", set, f.plan.ID) }
	for _, refused := range []struct{ name, set string }{
		{"another state", "state = 'running'"},
		{"applying without a start", "state = 'applying'"},
		{"a start while ready", "apply_started_at = " + at + ", apply_event_id = 1"},
		{"applying without its event", "state = 'applying', apply_started_at = " + at},
		{"applied without an end", "state = 'applied', apply_started_at = " + at + ", apply_event_id = 1"},
		{"failed without a reason", "state = 'failed', apply_started_at = " + at + ", apply_event_id = 1, apply_ended_at = " + at},
		{"applied with a reason", "state = 'applied', apply_started_at = " + at + ", apply_event_id = 1, apply_ended_at = " + at + ", stop_reason = 'refused', stop_error = 'x'"},
		{"stale for another reason", "state = 'stale', apply_started_at = " + at + ", apply_event_id = 1, apply_ended_at = " + at + ", stop_reason = 'refused', stop_error = 'x'"},
		{"failed as stale", "state = 'failed', apply_started_at = " + at + ", apply_event_id = 1, apply_ended_at = " + at + ", stop_reason = 'stale', stop_error = 'x'"},
		{"a reason without an error", "state = 'failed', apply_started_at = " + at + ", apply_event_id = 1, apply_ended_at = " + at + ", stop_reason = 'refused'"},
		{"another reason", "state = 'failed', apply_started_at = " + at + ", apply_event_id = 1, apply_ended_at = " + at + ", stop_reason = 'bored', stop_error = 'x'"},
	} {
		if err := try(planSet(refused.set)); err == nil {
			t.Errorf("the schema took a plan with %s", refused.name)
		}
	}
	for _, good := range []string{
		"state = 'applying', apply_started_at = " + at + ", apply_event_id = 1",
		"state = 'failed', apply_ended_at = " + at + ", stop_reason = 'interrupted', stopped_at = 2, stop_error = 'x'",
	} {
		if err := try(planSet(good)); err != nil {
			t.Errorf("the schema refused a plan with %s: %v", good, err)
		}
	}

	opSet := func(seq int, set string) string {
		return fmt.Sprintf("UPDATE plan_operations SET %s WHERE plan_id = %d AND seq = %d", set, f.plan.ID, seq)
	}
	for _, refused := range []struct {
		name string
		seq  int
		set  string
	}{
		{"another result", 1, "result = 'done', done_at = " + at},
		{"started without its event", 1, "result = 'started'"},
		{"an event without a start", 1, "result = 'started', event_id = 1"},
		{"started and done", 1, "result = 'started', event_id = 1, started_at = " + at + ", done_at = " + at},
		{"done without a time", 1, "result = 'succeeded'"},
		{"an event unreached", 1, "event_id = 1, started_at = " + at},
		{"a link's event", 5, "result = 'succeeded', event_id = 1, started_at = " + at + ", done_at = " + at},
		{"an update's object written", 4, "result = 'succeeded', done_at = " + at + ", written_id = 3"},
		{"an object written by a failure", 1, "result = 'refused', done_at = " + at + ", written_id = 3, error = 'x'"},
		{"a failure without an error", 1, "result = 'refused', done_at = " + at},
		{"a success with an error", 1, "result = 'succeeded', done_at = " + at + ", error = 'x'"},
	} {
		if err := try(opSet(refused.seq, refused.set)); err == nil {
			t.Errorf("the schema took an operation %s", refused.name)
		}
	}
	for _, good := range []struct {
		seq int
		set string
	}{
		{1, "result = 'started', event_id = 1, started_at = " + at},
		{1, "result = 'succeeded', done_at = " + at + ", written_id = 21, request_id = 'r'"},
		{4, "result = 'stale', done_at = " + at + ", error = '412'"},
		{5, "result = 'succeeded', done_at = " + at},
	} {
		if err := try(opSet(good.seq, good.set)); err != nil {
			t.Errorf("the schema refused an operation with %s: %v", good.set, err)
		}
	}

	linkSet := func(id int64, set string) string { return fmt.Sprintf("UPDATE links SET %s WHERE id = %d", set, id) }
	for _, refused := range []struct {
		name string
		id   int64
		set  string
	}{
		{"a request's branch", f.reqA.ID, "branch_schema_id = 'lab00001'"},
		{"a bad schema ID", f.linkB.ID, "branch_schema_id = 'LAB00001'"},
		{"a short schema ID", f.linkB.ID, "branch_schema_id = 'lab'"},
	} {
		if err := try(linkSet(refused.id, refused.set)); err == nil {
			t.Errorf("the schema took a link with %s", refused.name)
		}
	}
	if err := try(linkSet(f.linkB.ID, "branch_schema_id = 'lab00001'")); err != nil {
		t.Errorf("the schema refused a link to an object a branch holds: %v", err)
	}
}

// FillForApplyMigration records, in SQL that db runs on a store at schema
// version 9, a run with a plan ready, with its sources, files and
// operations, and a plan superseded, and a link, and deletes a later plan,
// so that its number is taken. It returns a function that checks that a
// store, migrated since, keeps them, gives no plan's number again, and
// applies the plan.
func FillForApplyMigration(t *testing.T, s store.Store, db SQL) (check func(*testing.T, store.Store)) {
	t.Helper()
	const at = "'2026-10-26T01:02:04.456789Z'"
	l := loadDefinitionsInSQL(t, s, db, t0, definition("Dell/a.yaml", "A", "v1"))
	db.Exec(t, `INSERT INTO links (netbox_url, object_type, netbox_id, follows, source, path, identity, object, linked_at)
		VALUES ('https://netbox.example.com', 'dcim.devicetype', 3, 'definition', 'lib', 'Dell/a.yaml', '', '`+object("A")+`', `+at+`)`)
	db.Exec(t, `INSERT INTO runs (netbox_url, state, started_at) VALUES ('https://netbox.example.com', 'open', `+at+`)`)
	plan := func(state, change string) string {
		return `INSERT INTO plans (run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report)
			VALUES ((SELECT max(id) FROM runs), '` + state + `', ` + change + `, ` + at + `, '4.7.2', 'v0.1.0', '{}', '{"update":1}', '{}')`
	}
	db.Exec(t, plan("superseded", "NULL"))
	db.Exec(t, plan("ready", "'CHG-1'"))
	db.Exec(t, plan("closed", "NULL"))
	db.Exec(t, `DELETE FROM plans WHERE id = (SELECT max(id) FROM plans)`)
	const ready = "(SELECT id FROM plans WHERE state = 'ready')"
	db.Exec(t, `INSERT INTO plan_sources (plan_id, source, version, load_version, reader, settings, loaded_at) VALUES (`+ready+`, 'lib', '`+
		l.status.SnapshotVersion+`', '`+l.status.Loaded.Version+`', '`+l.status.Loaded.Reader+`', '`+l.status.Loaded.Settings+`', '`+
		l.status.LoadedAt.Format("2006-01-02T15:04:05.000000Z")+`')`)
	db.Exec(t, `INSERT INTO plan_files (plan_id, source, path, digest) VALUES (`+ready+`, 'lib', 'Dell/a.yaml', '`+file("Dell/a.yaml", "v1").Digest+`')`)
	db.Exec(t, `INSERT INTO plan_operations (plan_id, seq, kind, object_type, object, path, netbox_id, link_id, etag, body, changes, source, file)
		VALUES (`+ready+`, 1, 'update', 'dcim.devicetype', '`+object("A")+`', '', 3, (SELECT max(id) FROM links), 'W/"3-1"', '{"part_number":"PN-A"}',
		'[{"path":"part_number","before":"","after":"PN-A"}]', 'lib', 'Dell/a.yaml')`)
	return func(t *testing.T, s store.Store) {
		t.Helper()
		all := runs(t, s)
		if len(all) != 1 || len(all[0].Plans) != 2 || all[0].Plans[0].State != store.PlanSuperseded || all[0].Plans[1].State != store.PlanReady {
			t.Fatalf("Runs = %+v, want one run with plans superseded and ready", all)
		}
		ready := readPlan(t, s, all[0].Plans[1].ID)
		if ready.ChangeRef != "CHG-1" || len(ready.Sources) != 1 || len(ready.Files) != 1 || len(ready.Operations) != 1 ||
			ready.Operations[0].Result != "" || ready.Apply != (store.Apply{}) {
			t.Errorf("the plan ready = %+v, kept as it was, without results", ready)
		}
		read := checkLinks(t, s, t0, time.Now(), store.Link{
			NetBoxURL: netboxURL, ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A"),
		})
		// The next plan takes a number never given.
		next := recordPlan(t, s, planRun(mainOf, read, planOf("", l)))
		if next.PlanID <= ready.ID+1 {
			t.Errorf("the next plan is %d, a number given before (plan %d was deleted)", next.PlanID, ready.ID+1)
		}
		// A plan recorded before the migration applies.
		f := applyFixture{lib: l, run: all[0], plan: readPlan(t, s, next.PlanID)}
		started := beginApply(t, s, f.start())
		id := f.startWrite(t, s, 1)
		completeWrites(t, s, store.WritesDone{PlanID: f.plan.ID, Writes: []store.WriteDone{f.done(1, id, store.OpSucceeded, 21, "")}})
		if got := readPlan(t, s, f.plan.ID); got.State != store.PlanApplying || got.Operations[0].Result != store.OpSucceeded || started.EventID == 0 {
			t.Errorf("the plan applying = %+v", got)
		}
	}
}
