package storetest

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// planActions are the actions of runs and plans.
var planActions = []audit.Action{audit.RunStarted, audit.PlanBuilt, audit.RunFinished, audit.RunAbandoned}

// mainOf is main of the tests' NetBox.
var mainOf = store.Target{NetBoxURL: netboxURL}

// branch is the tests' NetBox's branch of a name, with schema ID lab00001
// and NetBox ID 7.
func branch(name string) store.Target {
	return store.Target{NetBoxURL: netboxURL, BranchSchemaID: "lab00001", BranchID: 7, BranchName: name}
}

// sourceLoad is a load as a plan reads it.
func (l loaded) sourceLoad() store.SourceLoad {
	return store.SourceLoad{Source: l.status.Source, Loaded: l.status.Loaded, LoadedAt: l.status.LoadedAt}
}

// planOf returns a plan, read from the loads given, of a derived
// manufacturer, AT&T, to create, and device types to create, update and
// link: the first operations of each kind a plan can hold.
func planOf(change string, loads ...loaded) store.Plan {
	p := store.Plan{
		ChangeRef: change, BuiltAt: t0.Add(time.Hour), NetBoxVersion: "4.7.2", Release: "v0.1.0",
		Scope:  json.RawMessage(`{"all":false,"manufacturers":[],"models":[]}`),
		Counts: json.RawMessage(`{"blocked":1,"create":3,"link":1,"update":3}`),
		Report: json.RawMessage(`{"objects":[{"action":"blocked","identity":{"model":"C"}}]}`),
	}
	for _, l := range loads {
		p.Sources = append(p.Sources, store.PlanSource{SourceLoad: l.sourceLoad(), Version: l.status.SnapshotVersion})
		p.Files = append(p.Files, store.PlanFile{Source: l.status.Source, Path: "Dell/a.yaml", Digest: file("Dell/a.yaml", "v1").Digest})
	}
	atAndT := follows("lib", "", "AT&T")
	p.Operations = []store.PlanOperation{
		{Seq: 1, Kind: "create", ObjectType: "dcim.manufacturer", Object: `{"name":"AT&T"}`, NewLink: &atAndT, Body: json.RawMessage(`{"name":"AT&T","slug":"at-t"}`), Source: "lib"},
		{
			Seq: 2, Kind: "create", ObjectType: "dcim.devicetype", Object: object("A"), LinkID: 5,
			Body: json.RawMessage(`{"manufacturer":{"$operation":1},"model":"A","slug":"dell-a"}`), Source: "lib", File: "Dell/a.yaml",
		},
		{
			Seq: 3, Kind: "create", ObjectType: "dcim.interfacetemplate", Object: object("A"), Path: "interfaces[eth0]", LinkID: 5,
			Body: json.RawMessage(`{"device_type":{"$operation":2},"name":"eth0","type":"1000base-t"}`), Source: "lib", File: "Dell/a.yaml",
		},
		{
			Seq: 4, Kind: "update", ObjectType: "dcim.devicetype", Object: object("B"), NetBoxID: 3, LinkID: 6, ETag: `W/"3-1"`,
			Body: json.RawMessage(`{"part_number":"PN-B"}`), Changes: json.RawMessage(`[{"path":"part_number","before":"","after":"PN-B"}]`),
			Source: "lib", File: "Dell/b.yaml",
		},
		{
			Seq: 5, Kind: "update", ObjectType: "dcim.frontporttemplate", Object: object("B"), Path: "front-ports[F1]", NetBoxID: 11, LinkID: 6,
			ETag: `W/"11-1"`, Body: json.RawMessage(`{"rear_ports":[]}`), Source: "lib", File: "Dell/b.yaml",
		},
		{
			Seq: 6, Kind: "update", ObjectType: "dcim.frontporttemplate", Object: object("B"), Path: "front-ports[F1]", NetBoxID: 11, LinkID: 6,
			ETagFrom: 5, Body: json.RawMessage(`{"rear_ports":[{"position":1,"rear_port":12,"rear_port_position":1}]}`),
			Changes: json.RawMessage(`[{"path":"rear_ports","before":[],"after":[{"position":1}]}]`), Source: "lib", File: "Dell/b.yaml",
		},
		{Seq: 7, Kind: "link", ObjectType: "dcim.devicetype", Object: object("D"), NetBoxID: 4, LinkID: 7, ETag: `W/"4-1"`, Source: "lib", File: "Dell/d.yaml"},
	}
	return p
}

// planRun returns a run of target recording p, which read links and the
// loads p's sources name.
func planRun(target store.Target, links []store.Link, p store.Plan) store.PlanRun {
	r := store.PlanRun{Target: target, Links: links, Start: true, Plan: p}
	for _, s := range p.Sources {
		r.Loads = append(r.Loads, s.SourceLoad)
	}
	return r
}

func recordPlan(t *testing.T, s store.Store, r store.PlanRun) store.PlanRecorded {
	t.Helper()
	got, err := s.RecordPlan(t.Context(), By, r)
	if err != nil {
		t.Fatalf("RecordPlan: %v", err)
	}
	return got
}

func runs(t *testing.T, s store.Store) []store.Run {
	t.Helper()
	got, err := s.Runs(t.Context())
	if err != nil {
		t.Fatalf("Runs: %v", err)
	}
	return got
}

func readPlan(t *testing.T, s store.Store, id int64) store.Plan {
	t.Helper()
	got, err := s.Plan(t.Context(), id)
	if err != nil {
		t.Fatalf("Plan(%d): %v", id, err)
	}
	return got
}

func endRun(t *testing.T, s store.Store, end store.RunEnd) store.RunEnded {
	t.Helper()
	got, err := s.EndRun(t.Context(), By, end)
	if err != nil {
		t.Fatalf("EndRun(%+v): %v", end, err)
	}
	return got
}

// withoutTimes leaves runs' times out of comparisons, which checkRunTimes
// checks.
var withoutTimes = cmpopts.IgnoreFields(store.Run{}, "StartedAt", "EndedAt")

// checkRunTimes checks that runs started, and those ended ended, between from
// and to, in UTC, and that open runs haven't ended.
func checkRunTimes(t *testing.T, got []store.Run, from, to time.Time) {
	t.Helper()
	from = from.Truncate(time.Microsecond)
	for _, r := range got {
		if r.StartedAt.Location() != time.UTC || r.StartedAt.Before(from) || r.StartedAt.After(to) {
			t.Errorf("run %d started at %v, not between %v and %v in UTC", r.ID, r.StartedAt, from, to)
		}
		switch {
		case r.State == store.RunOpen && !r.EndedAt.IsZero():
			t.Errorf("run %d is open, and ended at %v", r.ID, r.EndedAt)
		case r.State != store.RunOpen && (r.EndedAt.Location() != time.UTC || r.EndedAt.Before(r.StartedAt) || r.EndedAt.After(to)):
			t.Errorf("run %d is %s, and ended at %v, not between its start and %v in UTC", r.ID, r.State, r.EndedAt, to)
		}
	}
}

// stored is a plan as the store gives it back once recorded: ready, with
// its ID and run, changes of none as [].
func stored(p store.Plan, id, run int64) store.Plan {
	p.ID, p.RunID, p.State = id, run, store.PlanReady
	p.Operations = append([]store.PlanOperation(nil), p.Operations...)
	for i := range p.Operations {
		if p.Operations[i].Changes == nil {
			p.Operations[i].Changes = json.RawMessage(`[]`)
		}
	}
	return p
}

// emptied is a plan that can't be applied, without its files and
// operations.
func emptied(p store.Plan, state string) store.Plan {
	p.State, p.Files, p.Operations = state, nil, nil
	return p
}

func checkPlan(t *testing.T, s store.Store, want store.Plan) {
	t.Helper()
	// Bodies and changes compare as text, so an engine must give lists of
	// none as nil.
	if diff := cmp.Diff(want, readPlan(t, s, want.ID), asText); diff != "" {
		t.Errorf("plan %d (-want +got):\n%s", want.ID, diff)
	}
}

// runEvent and planEvent are the events of a run and a plan, of the tests'
// NetBox.
func runEvent(action audit.Action, run, plan int64, change, branch, details string) audit.Event {
	return audit.Event{
		By: By, Action: action, Result: audit.Succeeded, NetBoxURL: netboxURL, NetBoxBranch: branch, RunID: run, PlanID: plan,
		ChangeRef: change, Details: json.RawMessage(details),
	}
}

const (
	inMain      = `"target":{"branch":null}`
	planCounts  = `"counts":{"blocked":1,"create":3,"link":1,"update":3}`
	readLibAtV1 = `"sources":{"lib":"v1"}`
)

func testPlans(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	before := time.Now()

	// The first plan starts a run.
	first := planOf("CHG-1", lib)
	got := recordPlan(t, s, planRun(mainOf, nil, first))
	if !got.Started || got.Run.ID <= 0 || got.PlanID <= 0 || got.Superseded != 0 {
		t.Fatalf("RecordPlan = %+v, want a run started and a plan", got)
	}
	run := got.Run.ID
	wantRun := store.Run{ID: run, Target: mainOf, State: store.RunOpen}
	if diff := cmp.Diff(wantRun, got.Run, withoutTimes); diff != "" {
		t.Errorf("the run started (-want +got):\n%s", diff)
	}
	first = stored(first, got.PlanID, run)
	checkPlan(t, s, first)

	// The next supersedes it, and records only its own change reference.
	second := planOf("", lib)
	second.Counts = json.RawMessage(`{"create":0}`)
	second.Operations = second.Operations[:1]
	got = recordPlan(t, s, planRun(mainOf, nil, second))
	if got.Started || got.Run.ID != run || got.PlanID <= first.ID || got.Superseded != first.ID {
		t.Errorf("RecordPlan = %+v, want plan %d of run %d superseded", got, first.ID, run)
	}
	second = stored(second, got.PlanID, run)
	checkPlan(t, s, second)
	checkPlan(t, s, emptied(first, store.PlanSuperseded))

	wantRun.Plans = []store.PlanSummary{
		{ID: first.ID, State: store.PlanSuperseded, ChangeRef: "CHG-1", BuiltAt: first.BuiltAt},
		{ID: second.ID, State: store.PlanReady, BuiltAt: second.BuiltAt},
	}
	all := runs(t, s)
	if diff := cmp.Diff([]store.Run{wantRun}, all, withoutTimes); diff != "" {
		t.Errorf("Runs (-want +got):\n%s", diff)
	}
	checkRunTimes(t, all, before, time.Now())

	// Finishing the run closes its plan.
	ended := endRun(t, s, store.RunEnd{NetBoxURL: netboxURL, State: store.RunFinished})
	if ended.Run.ID != run || ended.Run.State != store.RunFinished || ended.Run.EndedAt.IsZero() || !cmp.Equal(ended.Plans, []int64{second.ID}) {
		t.Errorf("EndRun = %+v, want run %d finished, closing plan %d", ended, run, second.ID)
	}
	checkPlan(t, s, emptied(second, store.PlanClosed))
	if _, err := s.EndRun(t.Context(), By, store.RunEnd{NetBoxURL: netboxURL, State: store.RunFinished}); !errors.Is(err, store.ErrNoOpenRun) {
		t.Errorf("EndRun of a run ended = %v, want ErrNoOpenRun", err)
	}
	if _, err := s.EndRun(t.Context(), By, store.RunEnd{ID: run, State: store.RunAbandoned}); !errors.Is(err, store.ErrNoOpenRun) {
		t.Errorf("EndRun of run %d, ended = %v, want ErrNoOpenRun", run, err)
	}

	// The next plan starts another run, which is abandoned by its ID, with
	// its plan.
	third := planOf("CHG-3", lib)
	got = recordPlan(t, s, planRun(mainOf, nil, third))
	if !got.Started || got.Run.ID <= run {
		t.Errorf("RecordPlan after the run finished = %+v, want a run started", got)
	}
	third = stored(third, got.PlanID, got.Run.ID)
	ended = endRun(t, s, store.RunEnd{ID: got.Run.ID, NetBoxURL: netboxURL, State: store.RunAbandoned})
	if ended.Run.State != store.RunAbandoned || !cmp.Equal(ended.Plans, []int64{third.ID}) {
		t.Errorf("EndRun = %+v, want run %d abandoned with plan %d", ended, got.Run.ID, third.ID)
	}
	checkPlan(t, s, emptied(third, store.PlanAbandoned))
	all = runs(t, s)
	if len(all) != 2 || all[0].ID != got.Run.ID || all[1].ID != run || all[0].State != store.RunAbandoned || all[1].State != store.RunFinished {
		t.Errorf("Runs = %+v, want run %d abandoned, then run %d finished", all, got.Run.ID, run)
	}
	checkRunTimes(t, all, before, time.Now())

	if _, err := s.Plan(t.Context(), third.ID+1); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Plan of none = %v, want ErrNotFound", err)
	}

	page := listEvents(t, s, audit.Filter{Actions: planActions})
	checkEvents(t, page.Events, before, time.Now(),
		runEvent(audit.RunStarted, run, first.ID, "CHG-1", "", `{`+inMain+`}`),
		runEvent(audit.PlanBuilt, run, first.ID, "CHG-1", "", `{`+planCounts+`,`+readLibAtV1+`,"supersedes":null,`+inMain+`}`),
		runEvent(audit.PlanBuilt, run, second.ID, "", "", fmt.Sprintf(`{"counts":{"create":0},%s,"supersedes":%d,%s}`, readLibAtV1, first.ID, inMain)),
		runEvent(audit.RunFinished, run, second.ID, "", "", fmt.Sprintf(`{"plans":[%d],%s}`, second.ID, inMain)),
		runEvent(audit.RunStarted, got.Run.ID, third.ID, "CHG-3", "", `{`+inMain+`}`),
		runEvent(audit.PlanBuilt, got.Run.ID, third.ID, "CHG-3", "", `{`+planCounts+`,`+readLibAtV1+`,"supersedes":null,`+inMain+`}`),
		runEvent(audit.RunAbandoned, got.Run.ID, third.ID, "CHG-3", "", fmt.Sprintf(`{"plans":[%d],%s}`, third.ID, inMain)),
	)

	// Events are found by run, plan and change reference.
	for _, f := range []struct {
		filter audit.Filter
		want   int
	}{
		{audit.Filter{RunID: run}, 4},
		{audit.Filter{PlanID: second.ID}, 2},
		{audit.Filter{ChangeRef: "CHG-3"}, 3},
		{audit.Filter{RunID: run, ChangeRef: "CHG-3"}, 0},
	} {
		if got := listEvents(t, s, f.filter); len(got.Events) != f.want {
			t.Errorf("Events(%+v) gives %d, not %d", f.filter, len(got.Events), f.want)
		}
	}
}

func testPlansByTarget(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	before := time.Now()
	inMainRun := recordPlan(t, s, planRun(mainOf, nil, planOf("", lib)))
	lab := recordPlan(t, s, planRun(branch("lab"), nil, planOf("", lib)))
	other := recordPlan(t, s, planRun(store.Target{NetBoxURL: "https://other.example.com"}, nil, planOf("", lib)))
	if !inMainRun.Started || !lab.Started || !other.Started {
		t.Fatalf("plans of three targets started %v, %v and %v, not three runs", inMainRun.Started, lab.Started, other.Started)
	}

	// The branch renamed: its run follows it, by its schema ID.
	renamed := recordPlan(t, s, planRun(branch("lab-2"), nil, planOf("", lib)))
	if renamed.Started || renamed.Run.ID != lab.Run.ID || renamed.Run.BranchName != "lab-2" || renamed.Superseded != lab.PlanID {
		t.Errorf("RecordPlan in the branch renamed = %+v, want run %d, named lab-2", renamed, lab.Run.ID)
	}
	// RecordPlan gives the run's branch, as it records it now; main has none.
	if b := renamed.Run.Branch; b == nil || b.Name != "lab-2" || b.SchemaID != "lab00001" || b.State != store.BranchOpen || inMainRun.Run.Branch != nil {
		t.Errorf("RecordPlan gives the branches %+v and %+v, want lab-2's record and none for main", b, inMainRun.Run.Branch)
	}
	for _, end := range []store.RunEnd{
		{NetBoxURL: netboxURL, BranchName: "lab", State: store.RunFinished},
		{NetBoxURL: "https://none.example.com", State: store.RunFinished},
		{ID: other.Run.ID, NetBoxURL: netboxURL, State: store.RunFinished},
		{ID: other.Run.ID + 100, State: store.RunFinished},
	} {
		if _, err := s.EndRun(t.Context(), By, end); !errors.Is(err, store.ErrNoOpenRun) {
			t.Errorf("EndRun(%+v) = %v, want ErrNoOpenRun", end, err)
		}
	}
	ended := endRun(t, s, store.RunEnd{NetBoxURL: netboxURL, BranchName: "lab-2", State: store.RunFinished})
	if ended.Run.ID != lab.Run.ID || !cmp.Equal(ended.Plans, []int64{renamed.PlanID}) {
		t.Errorf("EndRun of lab-2 = %+v, want run %d with plan %d", ended, lab.Run.ID, renamed.PlanID)
	}
	if b := ended.Run.Branch; b == nil || b.Name != "lab-2" || b.SchemaID != "lab00001" {
		t.Errorf("EndRun of lab-2 gives the branch %+v, want its record", b)
	}
	// Two open runs of branches named alike: one is chosen by its ID.
	b2 := store.Target{NetBoxURL: netboxURL, BranchSchemaID: "lab00002", BranchID: 8, BranchName: "lab-2"}
	b3 := store.Target{NetBoxURL: netboxURL, BranchSchemaID: "lab00003", BranchID: 9, BranchName: "lab-2"}
	r2 := recordPlan(t, s, planRun(b2, nil, planOf("", lib)))
	r3 := recordPlan(t, s, planRun(b3, nil, planOf("", lib)))
	if _, err := s.EndRun(t.Context(), By, store.RunEnd{NetBoxURL: netboxURL, BranchName: "lab-2", State: store.RunAbandoned}); !errors.Is(err, store.ErrSeveralOpenRuns) {
		t.Errorf("EndRun of two runs named alike = %v, want an error naming them", err)
	}
	endRun(t, s, store.RunEnd{ID: r3.Run.ID, State: store.RunAbandoned})

	// Each run in a branch has the branch's record: open, with the name and
	// NetBox ID its latest plan read.
	recorded := func(t store.Target) *store.RecordedBranch {
		return &store.RecordedBranch{NetBoxURL: t.NetBoxURL, SchemaID: t.BranchSchemaID, ID: t.BranchID, Name: t.BranchName, State: store.BranchOpen}
	}
	wantRuns := []store.Run{
		{ID: inMainRun.Run.ID, Target: mainOf, State: store.RunOpen},
		{ID: other.Run.ID, Target: store.Target{NetBoxURL: "https://other.example.com"}, State: store.RunOpen},
		{ID: r2.Run.ID, Target: b2, State: store.RunOpen, Branch: recorded(b2)},
		{ID: r3.Run.ID, Target: b3, State: store.RunAbandoned, Branch: recorded(b3)},
		{ID: lab.Run.ID, Target: branch("lab-2"), State: store.RunFinished, Branch: recorded(branch("lab-2"))},
	}
	all := runs(t, s)
	for i := range all {
		all[i].Plans = nil
	}
	// Open runs first, then the rest, each latest first.
	sortWant := []store.Run{wantRuns[2], wantRuns[1], wantRuns[0], wantRuns[3], wantRuns[4]}
	if diff := cmp.Diff(sortWant, all, withoutTimes); diff != "" {
		t.Errorf("Runs (-want +got):\n%s", diff)
	}
	checkRunTimes(t, all, before, time.Now())
	page := listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.RunStarted}, RunID: lab.Run.ID})
	checkEvents(t, page.Events, before, time.Now(),
		runEvent(audit.RunStarted, lab.Run.ID, lab.PlanID, "", "lab00001", `{"target":{"branch":{"id":7,"name":"lab","schema_id":"lab00001"}}}`))
}

func testPlanWithoutRun(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	r := planRun(mainOf, nil, planOf("", lib))
	r.Start = false
	if got := recordPlan(t, s, r); !cmp.Equal(got, store.PlanRecorded{}, equateEmpty) {
		t.Errorf("RecordPlan without a run to start = %+v, want nothing recorded", got)
	}
	if got := runs(t, s); len(got) != 0 {
		t.Errorf("runs recorded: %+v", got)
	}
	if page := listEvents(t, s, audit.Filter{Actions: planActions}); len(page.Events) != 0 {
		t.Errorf("events recorded: %+v", page.Events)
	}
	// With a run open, a plan that wouldn't start one is recorded in it.
	started := recordPlan(t, s, planRun(mainOf, nil, planOf("", lib)))
	got := recordPlan(t, s, r)
	if got.Started || got.Run.ID != started.Run.ID || got.Superseded != started.PlanID {
		t.Errorf("RecordPlan in an open run = %+v, want it recorded in run %d", got, started.Run.ID)
	}
}

func testPlansNeedTheLinksAndLoads(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	a := store.Link{NetBoxURL: netboxURL, ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	change(t, s, linkRun(lib), func([]store.Link) []store.LinkChange { return []store.LinkChange{{Link: a, Name: "Dell / A"}} })
	read := links(t, s)
	other := store.Link{NetBoxURL: "https://other.example.com", ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	change(t, s, store.LinkRun{NetBoxURL: other.NetBoxURL, Loads: linkRun(lib).Loads}, func([]store.Link) []store.LinkChange {
		return []store.LinkChange{{Link: other, Name: "Dell / A"}}
	})
	// The other NetBox's links don't matter.
	recordPlan(t, s, planRun(mainOf, read[:1], planOf("", lib)))

	moved := read[0]
	moved.NetBoxID = 4
	for _, tt := range []struct {
		name  string
		links []store.Link
	}{
		{"none read", nil},
		{"another read", []store.Link{moved}},
		{"one more read", []store.Link{read[0], {ID: read[0].ID + 100, NetBoxURL: netboxURL, ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/b.yaml", "B"), Object: object("B")}}},
	} {
		if _, err := s.RecordPlan(t.Context(), By, planRun(mainOf, tt.links, planOf("", lib))); !errors.Is(err, store.ErrLinksChanged) {
			t.Errorf("%s: RecordPlan = %v, want ErrLinksChanged", tt.name, err)
		}
	}
	reload(t, s, "lib", "v1", t0.Add(time.Minute), definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1 again"))
	if _, err := s.RecordPlan(t.Context(), By, planRun(mainOf, read[:1], planOf("", lib))); !errors.Is(err, store.ErrSnapshotChanged) {
		t.Errorf("RecordPlan of a load replaced = %v, want ErrSnapshotChanged", err)
	}
	never := lib
	never.status.Source = "never"
	if _, err := s.RecordPlan(t.Context(), By, planRun(mainOf, read[:1], planOf("", never))); !errors.Is(err, store.ErrSnapshotChanged) {
		t.Errorf("RecordPlan of a source never fetched = %v, want ErrSnapshotChanged", err)
	}
	if got := runs(t, s); len(got) != 1 || len(got[0].Plans) != 1 {
		t.Errorf("Runs = %+v, want the one plan recorded", got)
	}
}

func testInvalidPlans(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	edit := func(f func(r *store.PlanRun)) store.PlanRun {
		r := planRun(mainOf, nil, planOf("", lib))
		r.Plan.Operations = append([]store.PlanOperation(nil), r.Plan.Operations...)
		f(&r)
		return r
	}
	op := func(i int, f func(o *store.PlanOperation)) func(r *store.PlanRun) {
		return func(r *store.PlanRun) { f(&r.Plan.Operations[i]) }
	}
	for _, tt := range []struct {
		name string
		run  store.PlanRun
		want string
	}{
		{"no NetBox", edit(func(r *store.PlanRun) { r.Target.NetBoxURL = "" }), "URL"},
		{"a branch without a name", edit(func(r *store.PlanRun) { r.Target = branch("") }), "name"},
		{"main with a branch's name", edit(func(r *store.PlanRun) { r.Target.BranchName = "lab" }), "main"},
		{"a bad schema ID", edit(func(r *store.PlanRun) { r.Target = branch("lab"); r.Target.BranchSchemaID = "LAB00001" }), "schema ID"},
		{"no release", edit(func(r *store.PlanRun) { r.Plan.Release = "" }), "release"},
		{"no time", edit(func(r *store.PlanRun) { r.Plan.BuiltAt = time.Time{} }), "built"},
		{"counts that aren't an object", edit(func(r *store.PlanRun) { r.Plan.Counts = json.RawMessage(`[]`) }), "counts"},
		{"a report that isn't JSON", edit(func(r *store.PlanRun) { r.Plan.Report = json.RawMessage(`{`) }), "report"},
		{"a change reference with a NUL", edit(func(r *store.PlanRun) { r.Plan.ChangeRef = "CHG\x00" }), "change reference"},
		{"a source twice", edit(func(r *store.PlanRun) { r.Plan.Sources = append(r.Plan.Sources, r.Plan.Sources[0]) }), "twice"},
		{"a file of no source read", edit(func(r *store.PlanRun) { r.Plan.Files[0].Source = "other" }), "doesn't read"},
		{"a file without a digest", edit(func(r *store.PlanRun) { r.Plan.Files[0].Digest = "" }), "digest"},
		{"operations out of order", edit(op(1, func(o *store.PlanOperation) { o.Seq = 3 })), "numbered"},
		{"an operation of no kind", edit(op(1, func(o *store.PlanOperation) { o.Kind = "delete" })), "kind"},
		{"a create of an object", edit(op(1, func(o *store.PlanOperation) { o.NetBoxID = 3 })), "NetBox ID"},
		{"an update of none", edit(op(3, func(o *store.PlanOperation) { o.NetBoxID = 0 })), "NetBox ID"},
		{"an update without an ETag", edit(op(3, func(o *store.PlanOperation) { o.ETag = "" })), "ETag"},
		{"an update with two ETags", edit(op(5, func(o *store.PlanOperation) { o.ETag = `"x"` })), "ETag"},
		{"an ETag from later", edit(op(4, func(o *store.PlanOperation) { o.ETag, o.ETagFrom = "", 6 })), "isn't before"},
		{"a create with an ETag", edit(op(1, func(o *store.PlanOperation) { o.ETag = `"x"` })), "ETag"},
		{"a link without an ETag", edit(op(6, func(o *store.PlanOperation) { o.ETag = "" })), "ETag"},
		{"a link with a body", edit(op(6, func(o *store.PlanOperation) { o.Body = json.RawMessage(`{}`) })), "body"},
		{"an update without one", edit(op(3, func(o *store.PlanOperation) { o.Body = nil })), "body"},
		{"a body that isn't an object", edit(op(3, func(o *store.PlanOperation) { o.Body = json.RawMessage(`[1]`) })), "body"},
		{"changes that aren't a list", edit(op(3, func(o *store.PlanOperation) { o.Changes = json.RawMessage(`{}`) })), "changes"},
		{"an identity that isn't an object", edit(op(1, func(o *store.PlanOperation) { o.Object = `"A"` })), "object"},
		{"a link and a new one", edit(op(0, func(o *store.PlanOperation) { o.LinkID = 5 })), "not both"},
		{"a new link to NetBox", edit(op(0, func(o *store.PlanOperation) { o.NewLink = &store.Follows{} })), "follows NetBox"},
		{"an update adding a link", edit(op(3, func(o *store.PlanOperation) { f := follows("lib", "Dell/a.yaml", "A"); o.LinkID, o.NewLink = 0, &f })), "adds no link"},
		{"a link of another NetBox", edit(func(r *store.PlanRun) { r.Links = []store.Link{{ID: 1, NetBoxURL: "https://other.example.com"}} }), "not the plan's"},
	} {
		if _, err := s.RecordPlan(t.Context(), By, tt.run); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: RecordPlan = %v, want an error about %q", tt.name, err, tt.want)
		}
	}
	if _, err := s.RecordPlan(t.Context(), audit.By{}, planRun(mainOf, nil, planOf("", lib))); err == nil {
		t.Error("RecordPlan took no actor")
	}
	for _, end := range []store.RunEnd{
		{NetBoxURL: netboxURL, State: store.RunOpen},
		{ID: -1, State: store.RunFinished},
		{State: store.RunFinished},
		{ID: 1, BranchName: "lab", State: store.RunFinished},
	} {
		if _, err := s.EndRun(t.Context(), By, end); err == nil || errors.Is(err, store.ErrNoOpenRun) {
			t.Errorf("EndRun(%+v) = %v, want it refused", end, err)
		}
	}
	if _, err := s.EndRun(t.Context(), audit.By{}, store.RunEnd{NetBoxURL: netboxURL, State: store.RunFinished}); err == nil {
		t.Error("EndRun took no actor")
	}
	if got := runs(t, s); len(got) != 0 {
		t.Errorf("runs recorded: %+v", got)
	}
	if page := listEvents(t, s, audit.Filter{Actions: planActions}); len(page.Events) != 0 {
		t.Errorf("events recorded: %+v", page.Events)
	}
}

// testLargePlan checks that a plan of many operations and files is recorded
// and read whole.
func testLargePlan(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	p := planOf("", lib)
	const n = 5000
	p.Operations, p.Files = nil, nil
	for i := range n {
		path := fmt.Sprintf("Dell/%05d.yaml", i)
		p.Files = append(p.Files, store.PlanFile{Source: "lib", Path: path, Digest: file(path, "v1").Digest})
		p.Operations = append(p.Operations, store.PlanOperation{
			Seq: int64(i + 1), Kind: "create", ObjectType: "dcim.devicetype", Object: object(fmt.Sprint(i)),
			Body: fmt.Appendf(nil, `{"model":"%d"}`, i), Source: "lib", File: path,
		})
	}
	got := recordPlan(t, s, planRun(mainOf, nil, p))
	checkPlan(t, s, stored(p, got.PlanID, got.Run.ID))
}

// testConcurrentPlans checks that plans of one target take turns: of several
// at once, one starts the run and each other supersedes the plan before it,
// and that a run ended meanwhile keeps no plan ready.
func testConcurrentPlans(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	const n = 8
	var wg sync.WaitGroup
	recorded := make([]store.PlanRecorded, n)
	errs := make([]error, 2*n)
	for i := range n {
		wg.Go(func() { recorded[i], errs[i] = s.RecordPlan(t.Context(), By, planRun(mainOf, nil, planOf("", lib))) })
	}
	wg.Wait()
	started, superseded := 0, map[int64]bool{}
	for i, r := range recorded {
		if errs[i] != nil {
			t.Fatalf("plan %d: %v", i, errs[i])
		}
		if r.Started {
			started++
		}
		if r.Superseded != 0 {
			superseded[r.Superseded] = true
		}
	}
	if started != 1 || len(superseded) != n-1 {
		t.Errorf("%d runs started and %d plans superseded, not 1 and %d", started, len(superseded), n-1)
	}

	// Plans and ends of runs at once.
	for i := range 2 * n {
		wg.Go(func() {
			if i%2 == 0 {
				_, errs[i] = s.RecordPlan(t.Context(), By, planRun(mainOf, nil, planOf("", lib)))
			} else if _, err := s.EndRun(t.Context(), By, store.RunEnd{NetBoxURL: netboxURL, State: store.RunFinished}); !errors.Is(err, store.ErrNoOpenRun) {
				errs[i] = err
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("%d: %v", i, err)
		}
	}
	open := 0
	for _, r := range runs(t, s) {
		ready := 0
		for _, p := range r.Plans {
			if p.State == store.PlanReady {
				ready++
			}
			if r.State != store.RunOpen && p.State == store.PlanReady || r.State == store.RunOpen && p.State == store.PlanClosed {
				t.Errorf("run %d is %s, with plan %d %s", r.ID, r.State, p.ID, p.State)
			}
		}
		if r.State == store.RunOpen {
			open++
		}
		if ready > 1 {
			t.Errorf("run %d has %d plans ready", r.ID, ready)
		}
	}
	if open > 1 {
		t.Errorf("%d runs of main are open", open)
	}
}

// CheckPlansSchema checks that the tables of runs and plans refuse rows that
// break their rules, inserted as they are with try, apart from the checks Go
// makes before recording them.
func CheckPlansSchema(t *testing.T, s store.Store, try func(statement string) error) {
	t.Helper()
	const at = "'2026-10-26T01:02:04.456789Z'"
	run := func(schemaID, branchID, branchName, state, endedAt string) string {
		return fmt.Sprintf(`INSERT INTO runs (netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at)
			VALUES ('https://netbox.example.com', %s, %s, %s, %s, %s, %s)`, schemaID, branchID, branchName, state, at, endedAt)
	}
	for _, refused := range []struct {
		name string
		row  string
	}{
		{"another state", run("NULL", "NULL", "NULL", "'closed'", at)},
		{"an open run that ended", run("NULL", "NULL", "NULL", "'open'", at)},
		{"a finished run that didn't end", run("NULL", "NULL", "NULL", "'finished'", "NULL")},
		{"a branch without a name", run("'lab00001'", "7", "NULL", "'open'", "NULL")},
		{"a name without a branch", run("NULL", "NULL", "'lab'", "'open'", "NULL")},
		{"a bad schema ID", run("'LAB00001'", "7", "'lab'", "'open'", "NULL")},
		{"a branch ID of 0", run("'lab00001'", "0", "'lab'", "'open'", "NULL")},
	} {
		if err := try(refused.row); err == nil {
			t.Errorf("the schema took a run with %s", refused.name)
		}
	}
	for i, row := range []string{
		run("NULL", "NULL", "NULL", "'open'", "NULL"),
		run("'lab00001'", "7", "'lab'", "'open'", "NULL"),
		run("NULL", "NULL", "NULL", "'finished'", at),
		run("NULL", "NULL", "NULL", "'abandoned'", at),
	} {
		if err := try(row); err != nil {
			t.Fatalf("the schema refused good run %d: %v", i, err)
		}
	}
	// One open run for each target.
	for _, row := range []string{run("NULL", "NULL", "NULL", "'open'", "NULL"), run("'lab00001'", "8", "'lab-2'", "'open'", "NULL")} {
		if err := try(row); err == nil {
			t.Errorf("the schema took a second open run like %s", row)
		}
	}

	// IDs as the database gave them: PostgreSQL's sequences move on for rows
	// refused.
	const firstRun, firstPlan = "(SELECT min(id) FROM runs)", "(SELECT min(id) FROM plans)"
	plan := func(runID, state, changeRef, counts string) string {
		return fmt.Sprintf(`INSERT INTO plans (run_id, state, change_ref, built_at, netbox_version, release, scope, counts, report)
			VALUES (%s, %s, %s, %s, '4.7.2', 'v0.1.0', '{}', %s, '{}')`, runID, state, changeRef, at, counts)
	}
	for _, refused := range []struct {
		name string
		row  string
	}{
		{"another state", plan(firstRun, "'open'", "NULL", "'{}'")},
		{"no run", plan("100000", "'ready'", "NULL", "'{}'")},
		{"an empty change reference", plan(firstRun, "'ready'", "''", "'{}'")},
		{"counts that aren't an object", plan(firstRun, "'ready'", "NULL", "'[]'")},
	} {
		if err := try(refused.row); err == nil {
			t.Errorf("the schema took a plan with %s", refused.name)
		}
	}
	if err := try(plan(firstRun, "'ready'", "'CHG-1'", "'{}'")); err != nil {
		t.Fatalf("the schema refused a good plan: %v", err)
	}
	if err := try(plan(firstRun, "'superseded'", "NULL", "'{}'")); err != nil {
		t.Fatalf("the schema refused a superseded plan: %v", err)
	}
	if err := try(plan(firstRun, "'ready'", "NULL", "'{}'")); err == nil {
		t.Error("the schema took a second plan ready in a run")
	}

	op := func(seq, kind, netboxID, linkID, newLink, etag, etagFrom, body, changes string) string {
		return fmt.Sprintf(`INSERT INTO plan_operations (
			plan_id, seq, kind, object_type, object, path, netbox_id, link_id, new_link, etag, etag_from, body, changes, source, file
		) VALUES (%s, %s, %s, 'dcim.devicetype', '{"model":"A"}', '', %s, %s, %s, %s, %s, %s, %s, 'lib', 'a.yaml')`,
			firstPlan, seq, kind, netboxID, linkID, newLink, etag, etagFrom, body, changes)
	}
	const newLink, etag, body, changes = `'{"kind":"definition"}'`, `'W/"1"'`, `'{"model":"A"}'`, "'[]'"
	for _, refused := range []struct {
		name string
		row  string
	}{
		{"a number of 0", op("0", "'create'", "NULL", "NULL", "NULL", "NULL", "NULL", body, changes)},
		{"another kind", op("1", "'delete'", "3", "NULL", "NULL", etag, "NULL", body, changes)},
		{"a create of an object", op("1", "'create'", "3", "NULL", "NULL", "NULL", "NULL", body, changes)},
		{"a create with an ETag", op("1", "'create'", "NULL", "NULL", "NULL", etag, "NULL", body, changes)},
		{"a create with a link and a new one", op("1", "'create'", "NULL", "5", newLink, "NULL", "NULL", body, changes)},
		{"an update of none", op("1", "'update'", "NULL", "NULL", "NULL", etag, "NULL", body, changes)},
		{"an update without an ETag", op("2", "'update'", "3", "NULL", "NULL", "NULL", "NULL", body, changes)},
		{"an update with two ETags", op("2", "'update'", "3", "NULL", "NULL", etag, "1", body, changes)},
		{"an ETag from itself", op("2", "'update'", "3", "NULL", "NULL", "NULL", "2", body, changes)},
		{"an update adding a link", op("2", "'update'", "3", "NULL", newLink, etag, "NULL", body, changes)},
		{"an update without a body", op("2", "'update'", "3", "NULL", "NULL", etag, "NULL", "NULL", changes)},
		{"a link without an ETag", op("1", "'link'", "3", "5", "NULL", "NULL", "NULL", "NULL", changes)},
		{"a link with a body", op("1", "'link'", "3", "5", "NULL", etag, "NULL", body, changes)},
		{"a body that isn't an object", op("1", "'create'", "NULL", "NULL", "NULL", "NULL", "NULL", "'[1]'", changes)},
		{"changes that aren't a list", op("1", "'create'", "NULL", "NULL", "NULL", "NULL", "NULL", body, "'{}'")},
		{"a new link that isn't an object", op("1", "'create'", "NULL", "NULL", "'[1]'", "NULL", "NULL", body, changes)},
	} {
		if err := try(refused.row); err == nil {
			t.Errorf("the schema took an operation with %s", refused.name)
		}
	}
	for i, row := range []string{
		op("1", "'create'", "NULL", "NULL", newLink, "NULL", "NULL", body, changes),
		op("2", "'update'", "3", "5", "NULL", etag, "NULL", body, changes),
		op("3", "'update'", "3", "5", "NULL", "NULL", "2", body, changes),
		op("4", "'link'", "4", "6", "NULL", etag, "NULL", "NULL", changes),
	} {
		if err := try(row); err != nil {
			t.Errorf("the schema refused good operation %d: %v", i, err)
		}
	}
	if err := try(op("1", "'create'", "NULL", "NULL", "NULL", "NULL", "NULL", body, changes)); err == nil {
		t.Error("the schema took a second operation 1")
	}
	for _, refused := range []string{
		`INSERT INTO plan_files (plan_id, source, path, digest) VALUES (100000, 'lib', 'a.yaml', 'sha256:00')`,
		`INSERT INTO plan_files (plan_id, source, path, digest) VALUES (` + firstPlan + `, 'lib', '', 'sha256:00')`,
		`INSERT INTO plan_sources (plan_id, source, version, load_version, reader, settings, loaded_at) VALUES (100000, 'lib', 'v1', 'v1', 'r', 's', ` + at + `)`,
		`INSERT INTO plan_sources (plan_id, source, version, load_version, reader, settings, loaded_at) VALUES (` + firstPlan + `, '', 'v1', 'v1', 'r', 's', ` + at + `)`,
	} {
		if err := try(refused); err == nil {
			t.Errorf("the schema took %s", refused)
		}
	}
	for _, good := range []string{
		`INSERT INTO plan_files (plan_id, source, path, digest) VALUES (` + firstPlan + `, 'lib', 'a.yaml', 'sha256:00')`,
		`INSERT INTO plan_sources (plan_id, source, version, load_version, reader, settings, loaded_at) VALUES (` + firstPlan + `, 'lib', 'v1', 'v1', 'r', 's', ` + at + `)`,
	} {
		if err := try(good); err != nil {
			t.Errorf("the schema refused %s: %v", good, err)
		}
	}
}

// FillForPlansMigration records, in a store at schema version 8, a source,
// a link and audit events, the fetch and the link's in SQL that db runs,
// since audit events have columns added since. It returns a function that
// checks that a store, migrated since, keeps them, gives the events no run,
// plan or change reference, and records plans.
func FillForPlansMigration(t *testing.T, s store.Store, db SQL) (check func(*testing.T, store.Store)) {
	t.Helper()
	l := loadDefinitionsInSQL(t, s, db, t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	db.Exec(t, `INSERT INTO links (netbox_url, object_type, netbox_id, follows, source, path, identity, object, linked_at)
		VALUES ('https://netbox.example.com', 'dcim.devicetype', 3, 'definition', 'lib', 'Dell/a.yaml', '', '`+object("A")+`', '2026-10-26T01:02:04.456789Z')`)
	db.Exec(t, `INSERT INTO audit_events (
		occurred_at, actor_kind, actor, actor_id, host, through, action, result, source, object_type, object, netbox_url, netbox_id, details
	) VALUES ('2026-10-26T01:02:04.456789Z', 'os_user', 'tester', '1000', 'test-host', 'cli', 'link.added', 'succeeded',
		'lib', 'dcim.devicetype', 'Dell / A', 'https://netbox.example.com', 3, '{}')`)
	a := store.Link{NetBoxURL: netboxURL, ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	return func(t *testing.T, s store.Store) {
		t.Helper()
		read := checkLinks(t, s, t0, time.Now(), a)
		page := listEvents(t, s, audit.Filter{})
		checkEvents(t, page.Events, t0, time.Now(), audit.Event{
			By: By, Action: audit.LinkAdded, Result: audit.Succeeded, Source: "lib", ObjectType: "dcim.devicetype", Object: "Dell / A",
			NetBoxURL: netboxURL, NetBoxID: 3, Details: json.RawMessage(`{}`),
		})
		got := recordPlan(t, s, planRun(mainOf, read, planOf("CHG-1", l)))
		checkPlan(t, s, stored(planOf("CHG-1", l), got.PlanID, got.Run.ID))
		if page := listEvents(t, s, audit.Filter{ChangeRef: "CHG-1"}); len(page.Events) != 2 {
			t.Errorf("events of CHG-1 = %+v, want the run's and the plan's", page.Events)
		}
	}
}
