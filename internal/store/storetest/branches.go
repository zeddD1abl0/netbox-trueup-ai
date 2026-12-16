package storetest

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// branchActions are the actions following and creating branches record.
var branchActions = []audit.Action{
	audit.BranchCreated, audit.BranchMerged, audit.BranchReverted, audit.BranchDeleted, audit.BranchRestored,
	audit.LinkPromoted, audit.LinkReverted, audit.LinkRemoved, audit.RunFinished, audit.RunAbandoned,
}

// mergedAt is when NetBox merged a branch, in the tests.
var mergedAt = time.Date(2026, 12, 15, 9, 30, 0, 123456000, time.UTC)

// branchesOf returns what the store records of the test NetBox's branches.
func branchesOf(t *testing.T, s store.Store) []store.BranchRecord {
	t.Helper()
	got, err := s.Branches(t.Context(), netboxURL)
	if err != nil {
		t.Fatalf("Branches: %v", err)
	}
	return got
}

// follow follows the lab branch as decide decides.
func follow(t *testing.T, s store.Store, decide func(store.FollowState) (store.FollowChange, error)) store.BranchFollowed {
	t.Helper()
	got, err := s.FollowBranch(t.Context(), By, store.BranchFollow{NetBoxURL: netboxURL, SchemaID: "lab00001", Decide: decide, Name: nameLink})
	if err != nil {
		t.Fatalf("FollowBranch: %v", err)
	}
	return got
}

// nameLink names the fixture's links for their events.
func nameLink(l store.Link) string {
	if l.ObjectType == "dcim.manufacturer" {
		return "AT&T"
	}
	return "Dell / " + map[string]string{object("A"): "A", object("B"): "B", object("D"): "D"}[l.Object]
}

// merged returns a decision that records the branch merged, promoting the
// links whose NetBox IDs main holds and giving back the rest, finishing its
// open run and removing its comparisons, as following a merge does.
func merged(main ...int64) func(store.FollowState) (store.FollowChange, error) {
	return func(st store.FollowState) (store.FollowChange, error) {
		b := st.Record.RecordedBranch
		var c store.FollowChange
		if b.State != store.BranchMerged {
			b.State, b.MergedAt, b.MergedBy, b.RevertedAt = store.BranchMerged, mergedAt, "alice", time.Time{}
			c.Branch, c.Event = &b, audit.BranchMerged
		}
		for _, l := range st.Links {
			if slices.Contains(main, l.Link.NetBoxID) {
				c.Promote = append(c.Promote, l.Link.ID)
			} else {
				c.GiveBack = append(c.GiveBack, l.Link.ID)
			}
		}
		if st.Run != nil {
			c.EndRun, c.Reason = store.RunFinished, store.ReasonBranchMerged
		}
		c.RemoveComparisons = st.Record.Compared
		return c, nil
	}
}

// labComparison records a comparison of A in the lab branch, and returns
// main's, which stays.
func labComparison(t *testing.T, s store.Store, l loaded, branch string) {
	t.Helper()
	at := t0.Add(time.Minute)
	main := l.run(at, false, l.comparison(key("Dell/b.yaml", "B"), "candidate", 3))
	main.NetBoxURL = netboxURL
	recordComparisons(t, s, main)
	lab := inBranch(l.run(at, false, l.comparison(key("Dell/a.yaml", "A"), "candidate", 22)), branch, "lab", 7)
	lab.NetBoxURL = netboxURL
	recordComparisons(t, s, lab)
}

// comparedTargets returns the targets of a source's comparisons, by branch
// schema ID, "" for main.
func comparedTargets(t *testing.T, s store.Store, source string) []string {
	t.Helper()
	got, err := s.Comparisons(t.Context(), source)
	if err != nil {
		t.Fatalf("Comparisons: %v", err)
	}
	var out []string
	for _, c := range got {
		b := ""
		if c.Branch != nil {
			b = c.Branch.SchemaID
		}
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// Plans in a branch record it, and Branches gives it with the branches
// comparisons were made in and those that alone hold links' objects.
func testBranches(t *testing.T, s store.Store) {
	f := newApplyFixture(t, s, branch("lab"))
	f.applyAll(t, s, "lab00001")
	labComparison(t, s, f.lib, "lab00001")
	other := inBranch(f.lib.run(t0.Add(time.Minute), false, f.lib.comparison(key("Dell/b.yaml", "B"), "candidate", 3)), "0ther000", "other", 8)
	other.NetBoxURL = netboxURL
	recordComparisons(t, s, other)

	want := []store.BranchRecord{
		{RecordedBranch: store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "0ther000", ID: 8, Name: "other"}, Compared: true},
		{
			RecordedBranch: store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: store.BranchOpen},
			Compared:       true, Links: 2,
		},
	}
	if diff := cmp.Diff(want, branchesOf(t, s)); diff != "" {
		t.Errorf("Branches (-want +got):\n%s", diff)
	}
	if got, err := s.Branches(t.Context(), "https://other.example.com"); err != nil || len(got) != 0 {
		t.Errorf("Branches of another NetBox = %v, %v, want none", got, err)
	}
	for _, r := range want {
		if !r.Followed() {
			t.Errorf("%s isn't followed", r.SchemaID)
		}
	}
	for _, r := range []store.BranchRecord{
		{RecordedBranch: store.RecordedBranch{State: store.BranchArchived}},
		{RecordedBranch: store.RecordedBranch{State: store.BranchDeleted}},
		{},
	} {
		if r.Followed() {
			t.Errorf("%+v is followed, with nothing left of it", r)
		}
	}

	// A plan of the branch renamed records its name.
	renamed := branch("lab-2")
	recordPlan(t, s, planRun(renamed, links(t, s), planOf("", f.lib)))
	got := branchesOf(t, s)
	if got[1].Name != "lab-2" || got[1].State != store.BranchOpen {
		t.Errorf("the branch renamed = %+v, want lab-2, open", got[1])
	}
	all := runs(t, s)
	if all[0].Branch == nil || all[0].Branch.Name != "lab-2" {
		t.Errorf("Runs gives the run's branch as %+v, want its record", all[0].Branch)
	}
}

// Following a merge promotes the links whose objects main holds, gives back
// the rest, finishes the run, closing its ready plan, removes the comparisons
// in the branch, and records it merged, each with its event; and then
// refuses plans in it.
func testFollowMerged(t *testing.T, s store.Store) {
	lab := branch("lab")
	f := newApplyFixture(t, s, lab)
	f.applyAll(t, s, "lab00001")
	labComparison(t, s, f.lib, "lab00001")
	ready := recordPlan(t, s, planRun(lab, links(t, s), planOf("CHG-10", f.lib)))
	all := links(t, s)
	atAndT, a := all[3], all[0]

	at := time.Now()
	var seen store.FollowState
	got := follow(t, s, func(st store.FollowState) (store.FollowChange, error) {
		seen = st
		return merged(21)(st)
	})
	run := f.run
	run.Target = lab
	wantSeen := store.FollowState{
		Record: store.BranchRecord{
			RecordedBranch: store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: store.BranchOpen},
			Compared:       true, Links: 2,
		},
		Run: &run,
		Links: []store.BranchLink{
			{Link: a, PlanID: f.plan.ID, RunID: f.run.ID, ChangeRef: "CHG-9"},
			{Link: atAndT, PlanID: f.plan.ID, RunID: f.run.ID, ChangeRef: "CHG-9"},
		},
	}
	if diff := cmp.Diff(wantSeen, seen, withoutTimes, cmpopts.IgnoreFields(store.Run{}, "Plans")); diff != "" {
		t.Errorf("FollowBranch decided from (-want +got):\n%s", diff)
	}
	wantBranch := store.RecordedBranch{
		NetBoxURL: netboxURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: store.BranchMerged, MergedAt: mergedAt, MergedBy: "alice",
	}
	if !got.Changed() || got.Event != audit.BranchMerged || !got.Branch.Same(wantBranch) || len(got.Promoted) != 1 || len(got.GivenBack) != 1 ||
		got.Run == nil || got.Run.State != store.RunFinished || !cmp.Equal(got.Plans, []int64{ready.PlanID}) || got.Comparisons != 1 {
		t.Errorf("FollowBranch = %+v", got)
	}

	// AT&T serves every target; A, which main hasn't got, is requested
	// again; D, linked in main, is as it was.
	promoted := atAndT
	promoted.BranchSchemaID = ""
	checkLinks(t, s, t0, time.Now(), f.reqA, f.linkB, all[2], promoted)
	if r := runs(t, s)[0]; r.State != store.RunFinished || r.Branch == nil || !r.Branch.Same(wantBranch) {
		t.Errorf("the run after = %+v, want it finished, of the branch merged", r)
	}
	if p := readPlan(t, s, ready.PlanID); p.State != store.PlanClosed {
		t.Errorf("the ready plan is %s, not closed", p.State)
	}
	if got := comparedTargets(t, s, "lib"); !slices.Equal(got, []string{""}) {
		t.Errorf("comparisons are of %q, want main's alone", got)
	}
	if got := branchesOf(t, s); len(got) != 1 || !got[0].Same(wantBranch) || got[0].Compared || got[0].Links != 0 || !got[0].Followed() {
		t.Errorf("Branches = %+v, want lab merged, followed for a revert", got)
	}

	page := listEvents(t, s, audit.Filter{Actions: branchActions, Since: at})
	branchEvent := audit.Event{
		By: By, Action: audit.BranchMerged, Result: audit.Succeeded, Object: "lab", NetBoxURL: netboxURL, NetBoxBranch: "lab00001",
		RunID: f.run.ID, Details: json.RawMessage(details(t, map[string]any{
			"branch": map[string]any{"schema_id": "lab00001", "id": 7, "name": "lab"}, "state": "merged",
			"merged_at": mergedAt, "merged_by": "alice", "links_promoted": 1, "links_given_back": 1, "run": f.run.ID,
		})),
	}
	promotedEvent := linkEvent(audit.LinkPromoted, "lib", "dcim.manufacturer", "AT&T", 21, details(t, map[string]any{
		"link": atAndT.ID, "follows": atAndT.Follows, "linked_at": atAndT.LinkedAt, "branch_only": false,
	}))
	revertedEvent := linkEvent(audit.LinkReverted, "lib", "dcim.devicetype", "Dell / A", 22, details(t, map[string]any{
		"link": a.ID, "follows": a.Follows, "linked_at": a.LinkedAt, "branch_only": true, "requested_at": a.RequestedAt,
		"reason": store.ReasonBranchMerged,
	}))
	for _, e := range []*audit.Event{&promotedEvent, &revertedEvent} {
		e.NetBoxBranch, e.RunID, e.PlanID, e.ChangeRef = "lab00001", f.run.ID, f.plan.ID, "CHG-9"
	}
	runEvent := audit.Event{
		By: By, Action: audit.RunFinished, Result: audit.Succeeded, NetBoxURL: netboxURL, NetBoxBranch: "lab00001",
		RunID: f.run.ID, PlanID: ready.PlanID, ChangeRef: "CHG-10", Details: json.RawMessage(details(t, map[string]any{
			"target": map[string]any{"branch": map[string]any{"schema_id": "lab00001", "id": 7, "name": "lab"}},
			"plans":  []int64{ready.PlanID}, "reason": store.ReasonBranchMerged,
		})),
	}
	checkEvents(t, page.Events, at, time.Now(), branchEvent, promotedEvent, revertedEvent, runEvent)

	// Following again changes nothing, and records nothing.
	again := follow(t, s, merged(21))
	if again.Changed() || !again.Branch.Same(wantBranch) {
		t.Errorf("FollowBranch again = %+v, want nothing changed", again)
	}
	if n := len(listEvents(t, s, audit.Filter{Actions: branchActions, Since: at}).Events); n != 4 {
		t.Errorf("following again recorded %d events, not none", n-4)
	}

	// A plan in the merged branch records nothing.
	before := links(t, s)
	if _, err := s.RecordPlan(t.Context(), By, planRun(lab, before, planOf("", f.lib))); !errors.Is(err, store.ErrBranchEnded) {
		t.Errorf("RecordPlan in a merged branch = %v, want ErrBranchEnded", err)
	}
	if n := len(runs(t, s)); n != 1 {
		t.Errorf("RecordPlan in a merged branch left %d runs, not 1", n)
	}

	// The merge reverted: the branch is open again, links stay, and plans
	// start a run in it.
	revertedAt := time.Now()
	follow(t, s, func(st store.FollowState) (store.FollowChange, error) {
		b := st.Record.RecordedBranch
		b.State, b.MergedAt, b.MergedBy, b.RevertedAt = store.BranchOpen, time.Time{}, "", revertedAt
		return store.FollowChange{Branch: &b, Event: audit.BranchReverted}, nil
	})
	checkLinks(t, s, t0, time.Now(), before...)
	next := recordPlan(t, s, planRun(lab, before, planOf("", f.lib)))
	if !next.Started {
		t.Errorf("RecordPlan in the branch reverted = %+v, want a run started", next)
	}
	if got := branchesOf(t, s); len(got) != 1 || got[0].State != store.BranchOpen || !got[0].RevertedAt.Equal(revertedAt.UTC().Truncate(time.Microsecond)) {
		t.Errorf("Branches after the revert = %+v", got)
	}
}

// Following a deletion: a branch only compared in loses its comparisons, with
// no record and no event; a branch run in, unmerged, is recorded deleted, its
// links given back and its run abandoned.
func testFollowDeleted(t *testing.T, s store.Store) {
	lab := branch("lab")
	f := newApplyFixture(t, s, lab)
	f.applyAll(t, s, "lab00001")
	other := inBranch(f.lib.run(t0.Add(time.Minute), false, f.lib.comparison(key("Dell/b.yaml", "B"), "candidate", 3)), "0ther000", "other", 8)
	other.NetBoxURL = netboxURL
	recordComparisons(t, s, other)

	at := time.Now()
	got, err := s.FollowBranch(t.Context(), By, store.BranchFollow{
		NetBoxURL: netboxURL, SchemaID: "0ther000",
		Decide: func(st store.FollowState) (store.FollowChange, error) {
			if st.Record.State != "" || !st.Record.Compared || st.Record.ID != 8 || st.Record.Name != "other" || st.Run != nil || len(st.Links) != 0 {
				t.Errorf("FollowBranch decided from %+v", st)
			}
			return store.FollowChange{RemoveComparisons: true}, nil
		},
	})
	if err != nil || got.Comparisons != 1 || got.Branch != (store.RecordedBranch{}) || got.Event != "" {
		t.Errorf("FollowBranch of a branch compared in = %+v, %v", got, err)
	}
	if got := comparedTargets(t, s, "lib"); len(got) != 0 {
		t.Errorf("comparisons are of %q, want none", got)
	}

	all := links(t, s)
	ended := time.Now()
	got = follow(t, s, func(st store.FollowState) (store.FollowChange, error) {
		b := st.Record.RecordedBranch
		b.State, b.EndedAt = store.BranchDeleted, ended
		c := store.FollowChange{Branch: &b, Event: audit.BranchDeleted, EndRun: store.RunAbandoned, Reason: store.ReasonBranchDeleted}
		for _, l := range st.Links {
			c.GiveBack = append(c.GiveBack, l.Link.ID)
		}
		return c, nil
	})
	if got.Run == nil || got.Run.State != store.RunAbandoned || len(got.GivenBack) != 2 || got.Branch.State != store.BranchDeleted {
		t.Errorf("FollowBranch of a branch deleted = %+v", got)
	}
	checkLinks(t, s, t0, time.Now(), f.reqA, f.linkB, all[2])
	page := listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.BranchDeleted, audit.RunAbandoned, audit.LinkRemoved}, Since: at})
	if len(page.Events) != 3 || page.Events[0].Action != audit.BranchDeleted || page.Events[2].Action != audit.RunAbandoned {
		t.Fatalf("events = %+v, want the branch deleted, AT&T removed, the run abandoned", page.Events)
	}
	var d, r map[string]any
	if err := json.Unmarshal(page.Events[0].Details, &d); err != nil || d["merged"] != false || d["state"] != "deleted" {
		t.Errorf("branch.deleted details = %s, %v, want it not merged", page.Events[0].Details, err)
	}
	if err := json.Unmarshal(page.Events[2].Details, &r); err != nil || r["reason"] != store.ReasonBranchDeleted {
		t.Errorf("run.abandoned details = %s, %v, want why", page.Events[2].Details, err)
	}
	if got := branchesOf(t, s); len(got) != 1 || got[0].State != store.BranchDeleted || got[0].EndedAt.IsZero() || got[0].Followed() {
		t.Errorf("Branches = %+v, want lab deleted, no longer followed", got)
	}

	// A plan in it, found in NetBox again, reopens it: NetBox hides a branch
	// the token can't see as if it were deleted.
	deleted := branchesOf(t, s)[0].RecordedBranch
	at = time.Now()
	renamed := lab
	renamed.BranchName = "lab-again"
	recorded := recordPlan(t, s, planRun(renamed, links(t, s), planOf("CHG-11", f.lib)))
	if !recorded.Started || recorded.Run.ID == f.run.ID || recorded.Restored == nil || !recorded.Restored.Same(deleted) {
		t.Errorf("RecordPlan in a branch recorded deleted = %+v, want a run started, restoring %+v", recorded, deleted)
	}
	wantOpen := store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "lab00001", ID: lab.BranchID, Name: "lab-again", State: store.BranchOpen}
	if b := recorded.Run.Branch; b == nil || !b.Same(wantOpen) {
		t.Errorf("RecordPlan gives the run's branch as %+v, want %+v", b, wantOpen)
	}
	if got := branchesOf(t, s); len(got) != 1 || !got[0].Same(wantOpen) {
		t.Errorf("Branches = %+v, want lab open again", got)
	}
	if run := runs(t, s)[1]; run.ID != f.run.ID || run.State != store.RunAbandoned {
		t.Errorf("the run its deletion abandoned = %+v, want it abandoned still", run)
	}
	restored := listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.BranchRestored}, Since: at}).Events
	var rd map[string]any
	if len(restored) != 1 || restored[0].RunID != recorded.Run.ID || restored[0].NetBoxBranch != "lab00001" || restored[0].Object != "lab-again" {
		t.Fatalf("branch.restored events = %+v", restored)
	}
	if err := json.Unmarshal(restored[0].Details, &rd); err != nil || rd["state"] != "open" || rd["deleted_at"] == nil {
		t.Errorf("branch.restored details = %s, %v", restored[0].Details, err)
	}
	// Then it is open, as any other.
	if again := recordPlan(t, s, planRun(renamed, links(t, s), planOf("CHG-12", f.lib))); again.Restored != nil || again.Run.ID != recorded.Run.ID {
		t.Errorf("RecordPlan again = %+v, want the same run, nothing restored", again)
	}
}

// Following refuses, recording nothing: while a plan of the NetBox is being
// applied, when the decision fails, and a change CheckFollow refuses.
func testFollowRefusals(t *testing.T, s store.Store) {
	lab := branch("lab")
	f := newApplyFixture(t, s, lab)
	f.applyAll(t, s, "lab00001")
	all := links(t, s)
	at := time.Now()

	mainFixture := recordPlan(t, s, planRun(mainOf, all, planOf("", f.lib)))
	m := applyFixture{lib: f.lib, run: mainFixture.Run, plan: readPlan(t, s, mainFixture.PlanID)}
	started := beginApply(t, s, m.start())
	called := false
	_, err := s.FollowBranch(t.Context(), By, store.BranchFollow{NetBoxURL: netboxURL, SchemaID: "lab00001", Decide: func(st store.FollowState) (store.FollowChange, error) {
		called = true
		return merged(21)(st)
	}})
	if !errors.Is(err, store.ErrApplying) || called {
		t.Errorf("FollowBranch while applying = %v, called %v, want ErrApplying before deciding", err, called)
	}
	if err := s.EndApply(t.Context(), m.end(started.EventID, store.PlanApplied, "", 0, "")); err != nil {
		t.Fatal(err)
	}

	open := func(st store.FollowState) store.RecordedBranch { return st.Record.RecordedBranch }
	for _, tt := range []struct {
		name   string
		decide func(store.FollowState) (store.FollowChange, error)
	}{
		{"a decision that fails", func(store.FollowState) (store.FollowChange, error) { return store.FollowChange{}, errors.New("no") }},
		{"a link not the branch's", func(store.FollowState) (store.FollowChange, error) {
			return store.FollowChange{Promote: []int64{f.linkB.ID}}, nil
		}},
		{"a link changed twice", func(st store.FollowState) (store.FollowChange, error) {
			id := st.Links[0].Link.ID
			return store.FollowChange{Promote: []int64{id}, GiveBack: []int64{id}}, nil
		}},
		{"a branch merged with its run open", func(st store.FollowState) (store.FollowChange, error) {
			b := open(st)
			b.State, b.MergedAt = store.BranchMerged, mergedAt
			return store.FollowChange{Branch: &b, Event: audit.BranchMerged}, nil
		}},
		{"a run ended without a reason", func(st store.FollowState) (store.FollowChange, error) {
			return store.FollowChange{EndRun: store.RunFinished}, nil
		}},
		{"an event without the branch's record", func(st store.FollowState) (store.FollowChange, error) {
			return store.FollowChange{Event: audit.BranchMerged}, nil
		}},
		{"another event", func(st store.FollowState) (store.FollowChange, error) {
			b := open(st)
			return store.FollowChange{Branch: &b, Event: audit.LinkAdded}, nil
		}},
		{"a branch claimed as TrueUp's", func(st store.FollowState) (store.FollowChange, error) {
			b := open(st)
			b.CreatedAt = at
			return store.FollowChange{Branch: &b}, nil
		}},
		{"another branch's record", func(st store.FollowState) (store.FollowChange, error) {
			b := open(st)
			b.SchemaID = "0ther000"
			return store.FollowChange{Branch: &b}, nil
		}},
		{"a record merged without when", func(st store.FollowState) (store.FollowChange, error) {
			b := open(st)
			b.State = store.BranchMerged
			return store.FollowChange{Branch: &b, EndRun: store.RunFinished, Reason: store.ReasonBranchMerged}, nil
		}},
		{"a run ended for no known reason", func(st store.FollowState) (store.FollowChange, error) {
			return store.FollowChange{EndRun: store.RunFinished, Reason: "bored"}, nil
		}},
	} {
		if _, err := s.FollowBranch(t.Context(), By, store.BranchFollow{NetBoxURL: netboxURL, SchemaID: "lab00001", Decide: tt.decide}); !errors.Is(err, store.ErrFollowRefused) {
			t.Errorf("FollowBranch with %s = %v, want ErrFollowRefused", tt.name, err)
		}
	}
	for _, f := range []store.BranchFollow{
		{SchemaID: "lab00001", Decide: merged()},
		{NetBoxURL: netboxURL, SchemaID: "LAB", Decide: merged()},
		{NetBoxURL: netboxURL, SchemaID: "lab00001"},
	} {
		if _, err := s.FollowBranch(t.Context(), By, f); err == nil {
			t.Errorf("FollowBranch(%+v) succeeded", f)
		}
	}
	if _, err := s.FollowBranch(t.Context(), audit.By{}, store.BranchFollow{NetBoxURL: netboxURL, SchemaID: "lab00001", Decide: merged()}); err == nil {
		t.Error("FollowBranch by no one succeeded")
	}
	checkLinks(t, s, t0, time.Now(), all...)
	if r := runs(t, s); r[1].State != store.RunOpen {
		t.Errorf("the branch's run is %s after refusals", r[1].State)
	}
	if got := branchesOf(t, s); len(got) != 1 || got[0].State != store.BranchOpen {
		t.Errorf("Branches after refusals = %+v", got)
	}
	if n := len(listEvents(t, s, audit.Filter{Actions: branchActions, Since: at}).Events); n != 0 {
		t.Errorf("refusals recorded %d events", n)
	}
}

// Two processes following one branch at once take turns: the second finds
// it done.
func testConcurrentFollows(t *testing.T, s store.Store) {
	f := newApplyFixture(t, s, branch("lab"))
	f.applyAll(t, s, "lab00001")
	at := time.Now()
	var wg sync.WaitGroup
	results := make([]store.BranchFollowed, 2)
	errs := make([]error, 2)
	for i := range results {
		wg.Go(func() {
			results[i], errs[i] = s.FollowBranch(t.Context(), By, store.BranchFollow{NetBoxURL: netboxURL, SchemaID: "lab00001", Decide: merged(21, 22)})
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("FollowBranch: %v", err)
		}
	}
	if results[0].Changed() == results[1].Changed() {
		t.Errorf("FollowBranch changed %v and %v, want one of them only", results[0].Changed(), results[1].Changed())
	}
	page := listEvents(t, s, audit.Filter{Actions: branchActions, Since: at})
	if len(page.Events) != 4 {
		t.Errorf("following twice at once recorded %d events, want 4: merged, two links promoted, the run finished", len(page.Events))
	}
}

// A branch's create is recorded as started and then done, with the branch,
// which is then TrueUp's.
func testBranchCreate(t *testing.T, s store.Store) {
	at := time.Now()
	start := audit.Event{By: By, Action: audit.BranchCreated, Result: audit.Started, Object: "lab", NetBoxURL: netboxURL, Details: json.RawMessage(`{}`)}
	for _, bad := range []store.BranchCreate{
		{Event: audit.Event{By: By, Action: audit.BranchMerged, Result: audit.Started, Object: "lab"}},
		{Event: audit.Event{By: By, Action: audit.BranchCreated, Result: audit.Succeeded, Object: "lab"}},
		{Event: audit.Event{By: By, Action: audit.BranchCreated, Result: audit.Started}},
	} {
		if _, err := s.StartBranchCreate(t.Context(), bad); err == nil {
			t.Errorf("StartBranchCreate(%+v) succeeded", bad.Event)
		}
	}
	id, err := s.StartBranchCreate(t.Context(), store.BranchCreate{Event: start})
	if err != nil || id <= 0 {
		t.Fatalf("StartBranchCreate = %d, %v", id, err)
	}
	created := time.Now()
	b := store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: store.BranchOpen, CreatedAt: created}
	done := audit.Event{
		By: By, Action: audit.BranchCreated, Result: audit.Succeeded, Completes: id, Object: "lab", NetBoxURL: netboxURL,
		NetBoxBranch: "lab00001", Details: json.RawMessage(`{}`),
	}
	for name, bad := range map[string]store.BranchCreated{
		"succeeded without the branch":      {Event: done},
		"failed with a branch":              {Event: withResult(done, audit.Failed), Branch: &b},
		"a branch not open":                 {Event: done, Branch: &store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: store.BranchMerged, MergedAt: at, CreatedAt: created}},
		"a branch without when it was made": {Event: done, Branch: &store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: store.BranchOpen}},
		"another action":                    {Event: withAction(done, audit.BranchMerged), Branch: &b},
	} {
		if err := s.CompleteBranchCreate(t.Context(), bad); err == nil {
			t.Errorf("CompleteBranchCreate with %s succeeded", name)
		}
	}
	if err := s.CompleteBranchCreate(t.Context(), store.BranchCreated{Event: done, Branch: &b}); err != nil {
		t.Fatalf("CompleteBranchCreate: %v", err)
	}
	if err := s.CompleteBranchCreate(t.Context(), store.BranchCreated{Event: done, Branch: &b}); err == nil {
		t.Error("CompleteBranchCreate completed a create twice")
	}
	got := branchesOf(t, s)
	b.CreatedAt = created.UTC().Truncate(time.Microsecond)
	if len(got) != 1 || !got[0].Same(b) {
		t.Errorf("Branches = %+v, want %+v", got, b)
	}
	page := listEvents(t, s, audit.Filter{Actions: []audit.Action{audit.BranchCreated}})
	if len(page.Events) != 2 || page.Events[1].Completes != id || page.Events[1].NetBoxBranch != "lab00001" {
		t.Errorf("events = %+v, want the create started and completed", page.Events)
	}

	// A plan in it keeps it TrueUp's.
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "AT&T", "v1"), definition("Dell/a.yaml", "A", "v1"))
	recordPlan(t, s, planRun(branch("lab-2"), nil, planOf("", lib)))
	if got := branchesOf(t, s); len(got) != 1 || !got[0].CreatedAt.Equal(b.CreatedAt) || got[0].Name != "lab-2" {
		t.Errorf("Branches after a plan = %+v, want it still TrueUp's", got)
	}

	// A create that failed records no branch; one of a branch a plan
	// recorded first marks it TrueUp's.
	id2, err := s.StartBranchCreate(t.Context(), store.BranchCreate{Event: start})
	if err != nil {
		t.Fatal(err)
	}
	failed := withResult(done, audit.Failed)
	failed.Completes, failed.Error, failed.NetBoxBranch = id2, "400 a branch named lab exists", ""
	if err := s.CompleteBranchCreate(t.Context(), store.BranchCreated{Event: failed}); err != nil {
		t.Fatalf("CompleteBranchCreate of a failure: %v", err)
	}
	other := store.Target{NetBoxURL: netboxURL, BranchSchemaID: "0ther000", BranchID: 8, BranchName: "other"}
	recordPlan(t, s, planRun(other, nil, planOf("", lib)))
	id3, err := s.StartBranchCreate(t.Context(), store.BranchCreate{Event: start})
	if err != nil {
		t.Fatal(err)
	}
	third := done
	third.Completes, third.NetBoxBranch = id3, "0ther000"
	ob := store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "0ther000", ID: 8, Name: "other", State: store.BranchOpen, CreatedAt: created}
	if err := s.CompleteBranchCreate(t.Context(), store.BranchCreated{Event: third, Branch: &ob}); err != nil {
		t.Fatalf("CompleteBranchCreate of a branch recorded: %v", err)
	}
	if got := branchesOf(t, s); len(got) != 2 || got[0].SchemaID != "0ther000" || got[0].CreatedAt.IsZero() {
		t.Errorf("Branches = %+v, want other TrueUp's", got)
	}
}

func withResult(e audit.Event, r audit.Result) audit.Event {
	e.Result = r
	if r != audit.Succeeded {
		e.Error = "refused"
	}
	return e
}

func withAction(e audit.Event, a audit.Action) audit.Event {
	e.Action = a
	return e
}

// CheckBranchesSchema checks that the schema refuses a branch whose record
// says what can't be, through try, which runs a statement.
func CheckBranchesSchema(t *testing.T, try func(statement string) error) {
	t.Helper()
	const at = "'2026-10-26T01:02:04.456789Z'"
	insert := func(n int, cols, values string) string {
		return fmt.Sprintf(`INSERT INTO branches (netbox_url, schema_id, netbox_id, name, state%s) VALUES ('%s', 'lab%05d', 7, 'lab'%s)`, cols, netboxURL, n, values)
	}
	for i, refused := range []struct{ name, cols, values string }{
		{"another state", "", ", 'gone'"},
		{"merged without when", "", ", 'merged'"},
		{"archived without when", ", ended_at", ", 'archived', " + at},
		{"open and merged", ", merged_at", ", 'open', " + at},
		{"who merged it without when", ", merged_by", ", 'deleted', 'alice'"},
		{"no one merging it", ", merged_at, merged_by", ", 'merged', " + at + ", ''"},
		{"a merge reverted while merged", ", merged_at, reverted_at", ", 'merged', " + at + ", " + at},
		{"deleted without when", "", ", 'deleted'"},
		{"open, but ended", ", ended_at", ", 'open', " + at},
	} {
		if err := try(insert(i, refused.cols, refused.values)); err == nil {
			t.Errorf("the schema took a branch with %s", refused.name)
		}
	}
	for i, good := range []struct{ cols, values string }{
		{", created_at", ", 'open', " + at},
		{", merged_at, merged_by", ", 'merged', " + at + ", 'alice'"},
		{", merged_at, ended_at", ", 'archived', " + at + ", " + at},
		{", reverted_at, ended_at", ", 'deleted', " + at + ", " + at},
		{", reverted_at", ", 'open', " + at},
	} {
		if err := try(insert(100+i, good.cols, good.values)); err != nil {
			t.Errorf("the schema refused a branch with %s: %v", good.cols, err)
		}
	}
	for _, refused := range []string{
		`INSERT INTO branches (netbox_url, schema_id, netbox_id, name, state) VALUES ('', 'lab00200', 7, 'lab', 'open')`,
		`INSERT INTO branches (netbox_url, schema_id, netbox_id, name, state) VALUES ('x', 'LAB00200', 7, 'lab', 'open')`,
		`INSERT INTO branches (netbox_url, schema_id, netbox_id, name, state) VALUES ('x', 'lab00200', 0, 'lab', 'open')`,
		`INSERT INTO branches (netbox_url, schema_id, netbox_id, name, state) VALUES ('x', 'lab00200', 7, '', 'open')`,
		insert(100, "", ", 'open'"),
	} {
		if err := try(refused); err == nil {
			t.Errorf("the schema took %s", refused)
		}
	}
}

// FillForBranchesMigration fills a store, at the schema before the branches
// table, with runs in branches, through db, and returns a check that the
// migration recorded each branch as its latest run read it.
func FillForBranchesMigration(t *testing.T, _ store.Store, db SQL) (check func(*testing.T, store.Store)) {
	t.Helper()
	const at = "'2026-10-26T01:02:04.456789Z'"
	run := func(url, schema string, id int, name, state string) {
		ended := "NULL"
		if state != "open" {
			ended = at
		}
		db.Exec(t, fmt.Sprintf(`INSERT INTO runs (netbox_url, branch_schema_id, branch_id, branch_name, state, started_at, ended_at)
			VALUES ('%s', '%s', %d, '%s', '%s', %s, %s)`, url, schema, id, name, state, at, ended))
	}
	db.Exec(t, `INSERT INTO runs (netbox_url, state, started_at) VALUES ('`+netboxURL+`', 'open', `+at+`)`)
	run(netboxURL, "lab00001", 7, "lab", "finished")
	run(netboxURL, "lab00001", 7, "lab-2", "open")
	run(netboxURL, "0ther000", 8, "other", "abandoned")
	run("https://other.example.com", "lab00001", 3, "elsewhere", "open")
	return func(t *testing.T, s store.Store) {
		t.Helper()
		want := []store.BranchRecord{
			{RecordedBranch: store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "0ther000", ID: 8, Name: "other", State: store.BranchOpen}},
			{RecordedBranch: store.RecordedBranch{NetBoxURL: netboxURL, SchemaID: "lab00001", ID: 7, Name: "lab-2", State: store.BranchOpen}},
		}
		if diff := cmp.Diff(want, branchesOf(t, s)); diff != "" {
			t.Errorf("Branches after the migration (-want +got):\n%s", diff)
		}
		got, err := s.Branches(t.Context(), "https://other.example.com")
		if err != nil || len(got) != 1 || got[0].Name != "elsewhere" || got[0].ID != 3 {
			t.Errorf("Branches of the other NetBox = %+v, %v", got, err)
		}
		all := runs(t, s)
		if len(all) != 5 {
			t.Fatalf("Runs = %+v, want the five", all)
		}
		for _, r := range all {
			if (r.BranchSchemaID == "") != (r.Branch == nil) {
				t.Errorf("run %d's branch = %+v", r.ID, r.Branch)
			}
		}
	}
}
