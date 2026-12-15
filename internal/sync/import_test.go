package sync_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

var (
	libA  = store.Follows{Source: "lib", Path: "Dell/a.yaml"}
	libA2 = store.Follows{Source: "lib", Path: "Dell/a-moved.yaml"}
	ourA  = store.Follows{Source: "ours", Path: "Dell/a.yaml"}
	dell  = store.Follows{Source: "lib", Identity: `{"name":"Dell"}`}
)

// object is device type A, as compared.
func object(outcome compare.Outcome, netboxID int64, defs ...store.Follows) sync.Object {
	return sync.Object{Type: "dcim.devicetype", Object: `{"model":"A"}`, Name: "Dell / A", Outcome: outcome, NetBoxID: netboxID, Definitions: defs}
}

func link(id, netboxID int64, f store.Follows) store.Link {
	return store.Link{ID: id, NetBoxURL: "https://netbox.example.com", ObjectType: "dcim.devicetype", NetBoxID: netboxID, Follows: f, Object: `{"model":"A"}`}
}

func added(netboxID int64, f store.Follows) *store.LinkChange {
	return &store.LinkChange{Link: store.Link{ObjectType: "dcim.devicetype", NetBoxID: netboxID, Follows: f, Object: `{"model":"A"}`}, Name: "Dell / A"}
}

func TestImport(t *testing.T) {
	t.Parallel()
	linked3, request := link(1, 3, libA), link(2, 0, libA)
	fulfilled := request
	fulfilled.NetBoxID = 3
	// A request linked in a branch, as main sees it (store.LinksIn).
	inBranch := request
	inBranch.BranchSchemaID = "lab00001"
	for _, tt := range []struct {
		name   string
		object sync.Object
		links  []store.Link
		want   sync.Decision
	}{
		{"a candidate", object(compare.Candidate, 3, libA), nil, sync.Decision{Action: sync.ActionLinked, Link: added(3, libA).Link, Change: added(3, libA)}},
		{"an absent object", object(compare.Absent, 0, libA), nil, sync.Decision{Action: sync.ActionRequested, Link: added(0, libA).Link, Change: added(0, libA)}},
		{"a conflict", object(compare.Conflict, 3, libA), nil, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyConflict}},
		{"two sources", object(compare.Candidate, 3, libA, ourA), nil, sync.Decision{Action: sync.ActionRefused, Why: sync.WhySeveralSources, Sources: []string{"lib", "ours"}}},
		{"one source twice, but not a conflict", object(compare.Candidate, 3, libA, libA2), nil, sync.Decision{Action: sync.ActionRefused, Why: sync.WhySeveralSources, Sources: []string{"lib"}}},
		{"linked already", object(compare.Candidate, 3, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlreadyLinked, Link: linked3}},
		{"linked already, two sources now", object(compare.Candidate, 3, libA, ourA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlreadyLinked, Link: linked3}},
		{"linked from another source", object(compare.Candidate, 3, ourA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlreadyLinked, Why: sync.WhyFollowsOther, Link: linked3}},
		{"linked, following NetBox", object(compare.Candidate, 3, libA), []store.Link{link(1, 3, store.Follows{})}, sync.Decision{Action: sync.ActionAlreadyLinked, Why: sync.WhyFollowsOther, Link: link(1, 3, store.Follows{})}},
		{"linked, its definition now matching another object", object(compare.Candidate, 4, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlreadyLinked, Why: sync.WhyLinkedElsewhere, Link: linked3}},
		{"linked, its object gone", object(compare.Absent, 0, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlreadyLinked, Why: sync.WhyLinkedElsewhere, Link: linked3}},
		{"linked, a conflict now", object(compare.Conflict, 3, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlreadyLinked, Why: sync.WhyConflict, Link: linked3}},
		{"requested already", object(compare.Absent, 0, libA), []store.Link{request}, sync.Decision{Action: sync.ActionAlreadyRequested, Link: request}},
		{"requested, a conflict now", object(compare.Conflict, 0, libA), []store.Link{request}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyConflict, Link: request}},
		{"linked in a branch", object(compare.Absent, 0, libA), []store.Link{inBranch}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyInBranch, Link: inBranch}},
		{"linked in a branch, and in main now", object(compare.Candidate, 3, libA), []store.Link{inBranch}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyInBranch, Link: inBranch}},
		{"linked in a branch, a conflict now", object(compare.Conflict, 3, libA), []store.Link{inBranch}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyInBranch, Link: inBranch}},
		{"requested, and in NetBox now", object(compare.Candidate, 3, libA), []store.Link{request}, sync.Decision{Action: sync.ActionLinked, Link: fulfilled, Change: &store.LinkChange{Link: fulfilled, Name: "Dell / A"}}},
		{"requested from another source, and in NetBox now", object(compare.Candidate, 3, libA, ourA), []store.Link{link(2, 0, ourA)}, sync.Decision{
			Action: sync.ActionLinked, Link: link(2, 3, ourA), Change: &store.LinkChange{Link: link(2, 3, ourA), Name: "Dell / A"},
		}},
		{"claimed by two links", object(compare.Candidate, 3, libA, ourA), []store.Link{link(1, 3, store.Follows{}), link(2, 0, ourA)}, sync.Decision{
			Action: sync.ActionRefused, Why: sync.WhyTwoLinks, Others: []store.Link{link(1, 3, store.Follows{}), link(2, 0, ourA)},
		}},
		// Found by the identity they recorded: never a second.
		{"requested from a source not compared", object(compare.Absent, 0, ourA), []store.Link{request}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyFollowsOther, Link: request}},
		// A request found by its identity alone is left as it is, even once
		// NetBox has the object: its file may define another now.
		{"requested from a source not compared, and in NetBox now", object(compare.Candidate, 3, ourA), []store.Link{request}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyFollowsOther, Link: request}},
		{"requested from a file moved since, and in NetBox now", object(compare.Candidate, 3, libA2), []store.Link{request}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyFollowsOther, Link: request}},
		{"requested from a file moved since", object(compare.Absent, 0, libA2), []store.Link{request}, sync.Decision{Action: sync.ActionAlreadyRequested, Why: sync.WhyFollowsOther, Link: request}},
		{"linked from a source not compared, its object gone", object(compare.Absent, 0, ourA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlreadyLinked, Why: sync.WhyLinkedElsewhere, Link: linked3}},
		{"linked following NetBox, its object gone", object(compare.Absent, 0, libA), []store.Link{link(1, 3, store.Follows{})}, sync.Decision{Action: sync.ActionAlreadyLinked, Why: sync.WhyLinkedElsewhere, Link: link(1, 3, store.Follows{})}},
		{
			"another type's link to the same ID", object(compare.Candidate, 3, libA),
			[]store.Link{{ID: 1, ObjectType: "dcim.manufacturer", NetBoxID: 3, Follows: dell, Object: `{"name":"Dell"}`}},
			sync.Decision{Action: sync.ActionLinked, Link: added(3, libA).Link, Change: added(3, libA)},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := sync.Import([]sync.Object{tt.object}, tt.links)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff([]sync.Decision{tt.want}, got); diff != "" {
				t.Errorf("Import (-want +got):\n%s", diff)
			}
		})
	}
}

func TestImportRefusesWhatCompareDoesntGive(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		object sync.Object
	}{
		{"no definitions", object(compare.Candidate, 3)},
		{"a candidate without a NetBox object", object(compare.Candidate, 0, libA)},
		{"an absent object with one", object(compare.Absent, 3, libA)},
		{"an unknown outcome", object("maybe", 0, libA)},
		{"a definition of no source", object(compare.Candidate, 3, store.Follows{})},
	} {
		if _, err := sync.Import([]sync.Object{tt.object}, nil); err == nil {
			t.Errorf("%s: Import took it", tt.name)
		}
		if _, err := sync.Follow([]sync.Object{tt.object}, nil); err == nil {
			t.Errorf("%s: Follow took it", tt.name)
		}
	}
}

func TestFollow(t *testing.T) {
	t.Parallel()
	linked3, request := link(1, 3, libA), link(2, 0, libA)
	// A switch records the object as the definition followed now defines
	// it.
	switched := func(l store.Link, f store.Follows) sync.Decision {
		l.Follows, l.Object = f, `{"model":"A"}`
		return sync.Decision{Action: sync.ActionSwitched, Link: l, Change: &store.LinkChange{Link: l, Name: "Dell / A"}}
	}
	renamed := linked3
	renamed.Object = `{"model":"A-old"}`
	renamedRequest := request
	renamedRequest.Object = `{"model":"A-old"}`
	// A link only another branch holds, as main sees it: requested.
	inBranch := request
	inBranch.BranchSchemaID = "lab00001"
	for _, tt := range []struct {
		name   string
		object sync.Object
		links  []store.Link
		want   sync.Decision
	}{
		{"a link to another source", object(compare.Candidate, 3, ourA), []store.Link{linked3}, switched(linked3, ourA)},
		{"a link to another file", object(compare.Candidate, 3, libA2), []store.Link{linked3}, switched(linked3, libA2)},
		{"a link from NetBox", object(compare.Candidate, 3, libA), []store.Link{link(1, 3, store.Follows{})}, switched(link(1, 3, store.Follows{}), libA)},
		{"a request to another source", object(compare.Absent, 0, ourA), []store.Link{request}, switched(request, ourA)},
		{"a link renamed in NetBox since", object(compare.Candidate, 3, ourA), []store.Link{renamed}, switched(renamed, ourA)},
		{"following it already", object(compare.Candidate, 3, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionAlready, Link: linked3}},
		{"following it already, a conflict now", object(compare.Conflict, 3, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyConflict, Link: linked3}},
		{"following it already, matching another object now", object(compare.Candidate, 7, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyNotMatched, Link: linked3}},
		{"following it already, matching nothing now", object(compare.Absent, 0, libA), []store.Link{linked3}, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyNotMatched, Link: linked3}},
		{"a request following it already, in NetBox now", object(compare.Candidate, 3, libA), []store.Link{request}, sync.Decision{Action: sync.ActionAlready, Why: sync.WhyInNetBox, Link: request}},
		{"a link in another branch, following it already", object(compare.Absent, 0, libA), []store.Link{inBranch}, sync.Decision{Action: sync.ActionAlready, Why: sync.WhyInBranch, Link: inBranch}},
		{"a link in another branch, in main now", object(compare.Candidate, 3, libA), []store.Link{inBranch}, sync.Decision{Action: sync.ActionAlready, Why: sync.WhyInBranch, Link: inBranch}},
		{"a link in another branch, to another source, in main now", object(compare.Candidate, 3, ourA), []store.Link{inBranch}, func() sync.Decision {
			d := switched(inBranch, ourA)
			d.Why = sync.WhyInBranch
			return d
		}()},
		{"not linked", object(compare.Candidate, 3, ourA), nil, sync.Decision{Action: sync.ActionNotLinked}},
		{"a conflict", object(compare.Conflict, 3, ourA), []store.Link{linked3}, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyConflict, Link: linked3}},
		{"defined twice", object(compare.Candidate, 3, ourA, ourA), []store.Link{linked3}, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyConflict, Link: linked3}},
		{"another object", object(compare.Candidate, 4, ourA), []store.Link{linked3}, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyNotMatched, Link: linked3}},
		{"absent, for a link", object(compare.Absent, 0, ourA), []store.Link{linked3}, sync.Decision{Action: sync.ActionRefused, Why: sync.WhyNotMatched, Link: linked3}},
		{"a request in NetBox now", object(compare.Candidate, 3, ourA), []store.Link{renamedRequest}, sync.Decision{Action: sync.ActionNotLinked}},
		{"a request in NetBox now, by its definition", object(compare.Candidate, 3, ourA), []store.Link{link(2, 0, ourA)}, sync.Decision{Action: sync.ActionAlready, Why: sync.WhyInNetBox, Link: link(2, 0, ourA)}},
		{"a request found by its object, in NetBox now", object(compare.Candidate, 3, ourA), []store.Link{request}, func() sync.Decision {
			d := switched(request, ourA)
			d.Why = sync.WhyInNetBox
			return d
		}()},
		{"two links by the object", object(compare.Absent, 0, ourA), []store.Link{link(1, 3, libA), link(2, 0, libA2)}, sync.Decision{
			Action: sync.ActionRefused, Why: sync.WhyTwoLinks, Others: []store.Link{link(1, 3, libA), link(2, 0, libA2)},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := sync.Follow([]sync.Object{tt.object}, tt.links)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff([]sync.Decision{tt.want}, got); diff != "" {
				t.Errorf("Follow (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFollowNetBoxAndUnlink(t *testing.T) {
	t.Parallel()
	linked3, request, already := link(1, 3, libA), link(2, 0, libA), link(3, 4, store.Follows{})
	chosen := []sync.Linked{{Link: linked3, Name: "Dell / A"}, {Link: request, Name: "Dell / B"}, {Link: already, Name: "Dell / C"}}
	toNetBox := link(1, 3, store.Follows{})
	want := []sync.Decision{
		{Action: sync.ActionSwitched, Link: toNetBox, Change: &store.LinkChange{Link: toNetBox, Name: "Dell / A"}},
		{Action: sync.ActionRefused, Why: sync.WhyRequestNotNetBox, Link: request},
		{Action: sync.ActionAlready, Link: already},
	}
	if diff := cmp.Diff(want, sync.FollowNetBox(chosen)); diff != "" {
		t.Errorf("FollowNetBox (-want +got):\n%s", diff)
	}
	want = []sync.Decision{
		{Action: sync.ActionUnlinked, Link: linked3, Change: &store.LinkChange{Link: linked3, Remove: true, Name: "Dell / A"}},
		{Action: sync.ActionWithdrawn, Link: request, Change: &store.LinkChange{Link: request, Remove: true, Name: "Dell / B"}},
		{Action: sync.ActionUnlinked, Link: already, Change: &store.LinkChange{Link: already, Remove: true, Name: "Dell / C"}},
	}
	unlinked := sync.Unlink(chosen)
	if diff := cmp.Diff(want, unlinked); diff != "" {
		t.Errorf("Unlink (-want +got):\n%s", diff)
	}
	if got := sync.Changes(unlinked); len(got) != 3 || got[1].Name != "Dell / B" {
		t.Errorf("Changes = %+v", got)
	}
	if got := sync.Changes(sync.FollowNetBox(chosen)); len(got) != 1 || got[0].Name != "Dell / A" {
		t.Errorf("Changes = %+v", got)
	}
}

// TestImportsInOrder checks that each object's decision is its own, in the
// objects' order.
func TestImportsInOrder(t *testing.T) {
	t.Parallel()
	b := sync.Object{Type: "dcim.devicetype", Object: `{"model":"B"}`, Name: "Dell / B", Outcome: compare.Absent, Definitions: []store.Follows{{Source: "lib", Path: "Dell/b.yaml"}}}
	m := sync.Object{Type: "dcim.manufacturer", Object: `{"name":"Dell"}`, Name: "Dell", Outcome: compare.Candidate, NetBoxID: 2, Definitions: []store.Follows{dell}}
	got, err := sync.Import([]sync.Object{m, object(compare.Candidate, 3, libA), b}, nil)
	if err != nil {
		t.Fatal(err)
	}
	actions := []sync.Action{got[0].Action, got[1].Action, got[2].Action}
	if diff := cmp.Diff([]sync.Action{sync.ActionLinked, sync.ActionLinked, sync.ActionRequested}, actions); diff != "" {
		t.Errorf("actions (-want +got):\n%s", diff)
	}
	if got[0].Link.ObjectType != "dcim.manufacturer" || got[0].Link.Follows != dell || got[2].Change.Name != "Dell / B" {
		t.Errorf("decisions %+v", got)
	}
}

// TestImportLeavesARequestToTheObjectThatClaimsIt checks that a request one
// object claims by its definition isn't another's by the identity it
// recorded, which is stale once its file defines another model, whichever
// comes first.
func TestImportLeavesARequestToTheObjectThatClaimsIt(t *testing.T) {
	t.Parallel()
	request := link(2, 0, libA) // recorded as A; libA defines A2 now
	a2 := sync.Object{Type: "dcim.devicetype", Object: `{"model":"A2"}`, Name: "Dell / A2", Outcome: compare.Candidate, NetBoxID: 5, Definitions: []store.Follows{libA}}
	a := object(compare.Candidate, 9, ourA)
	fulfilled := request
	fulfilled.NetBoxID, fulfilled.Object = 5, `{"model":"A2"}`
	for _, order := range [][]sync.Object{{a2, a}, {a, a2}} {
		got, err := sync.Import(order, []store.Link{request})
		if err != nil {
			t.Fatal(err)
		}
		byName := map[string]sync.Decision{}
		for i, d := range got {
			byName[order[i].Name] = d
		}
		want := map[string]sync.Decision{
			"Dell / A2": {Action: sync.ActionLinked, Link: fulfilled, Change: &store.LinkChange{Link: fulfilled, Name: "Dell / A2"}},
			"Dell / A":  {Action: sync.ActionLinked, Link: added(9, ourA).Link, Change: added(9, ourA)},
		}
		if diff := cmp.Diff(want, byName); diff != "" {
			t.Errorf("Import (-want +got):\n%s", diff)
		}
		if changes := sync.Changes(got); len(changes) != 2 {
			t.Errorf("%d changes", len(changes))
		}
	}
	// follow likewise: A2 alone claims the request.
	got, err := sync.Follow([]sync.Object{a}, []store.Link{request})
	if err != nil || got[0].Action != sync.ActionSwitched {
		t.Errorf("follow A alone = %+v, %v", got, err)
	}
	got, err = sync.Follow([]sync.Object{a, a2}, []store.Link{request})
	if err != nil || got[0].Action != sync.ActionNotLinked || got[1].Action != sync.ActionAlready {
		t.Errorf("follow A and A2 = %+v, %v", got, err)
	}
}

// TestImportRefreshesARequestsObject checks that a request found by its
// definition records the object that definition defines now, so that a
// later identity lookup, or a selection, finds it as that.
func TestImportRefreshesARequestsObject(t *testing.T) {
	t.Parallel()
	request := link(2, 0, libA) // recorded as A
	for _, outcome := range []compare.Outcome{compare.Absent, compare.Conflict} {
		renamed := object(outcome, 0, libA)
		renamed.Object, renamed.Name = `{"model":"A2"}`, "Dell / A2"
		got, err := sync.Import([]sync.Object{renamed}, []store.Link{request})
		if err != nil {
			t.Fatal(err)
		}
		refreshed := request
		refreshed.Object = `{"model":"A2"}`
		want := sync.Decision{Action: sync.ActionAlreadyRequested, Link: refreshed, Change: &store.LinkChange{Link: refreshed, Name: "Dell / A2"}}
		if outcome == compare.Conflict {
			want.Why = sync.WhyConflict
		}
		if diff := cmp.Diff([]sync.Decision{want}, got); diff != "" {
			t.Errorf("%s: Import (-want +got):\n%s", outcome, diff)
		}
	}
	// Found by its identity alone, it is left as it is.
	got, err := sync.Import([]sync.Object{object(compare.Absent, 0, ourA)}, []store.Link{request})
	if err != nil || got[0].Change != nil {
		t.Errorf("by identity: %+v, %v", got, err)
	}
}

// TestClaimsAcrossObjects checks the two cases where objects claim one
// link in several ways: a link two objects claim, one by its NetBox object
// and one by the definition it follows, is the first's to switch; and a
// second request that recorded an object's identity is found beside the one
// its definition claims, and refused, rather than letting two requests ask
// for one object.
func TestClaimsAcrossObjects(t *testing.T) {
	t.Parallel()
	// Link L to #5 follows lib's a.yaml, which defines Y now, while X, #5,
	// moved to a-moved.yaml.
	l := link(1, 5, libA)
	l.Object = `{"model":"X"}`
	x := sync.Object{Type: "dcim.devicetype", Object: `{"model":"X"}`, Name: "Dell / X", Outcome: compare.Candidate, NetBoxID: 5, Definitions: []store.Follows{libA2}}
	y := sync.Object{Type: "dcim.devicetype", Object: `{"model":"Y"}`, Name: "Dell / Y", Outcome: compare.Absent, Definitions: []store.Follows{libA}}
	for _, order := range [][]sync.Object{{x, y}, {y, x}} {
		got, err := sync.Follow(order, []store.Link{l})
		if err != nil {
			t.Fatal(err)
		}
		byName := map[string]sync.Action{}
		for i, d := range got {
			byName[order[i].Name] = d.Action
		}
		if diff := cmp.Diff(map[string]sync.Action{"Dell / X": sync.ActionSwitched, "Dell / Y": sync.ActionNotLinked}, byName); diff != "" {
			t.Errorf("Follow (-want +got):\n%s", diff)
		}
	}
	// import leaves both as they are, Y's note saying whose link follows its
	// definition.
	got, err := sync.Import([]sync.Object{x, y}, []store.Link{l})
	if err != nil || got[0].Action != sync.ActionAlreadyLinked || got[0].Why != sync.WhyFollowsOther || got[1].Action != sync.ActionAlreadyLinked || got[1].Why != sync.WhyLinkedElsewhere {
		t.Errorf("Import = %+v, %v", got, err)
	}

	// Request A follows lib's a.yaml, recorded as X, whose model is Y now;
	// request B follows ours' file, recorded as Y.
	a, b := link(1, 0, libA), link(2, 0, ourA)
	a.Object, b.Object = `{"model":"X"}`, `{"model":"Y"}`
	got, err = sync.Import([]sync.Object{y}, []store.Link{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]sync.Decision{{Action: sync.ActionRefused, Why: sync.WhyTwoLinks, Others: []store.Link{a, b}}}, got); diff != "" {
		t.Errorf("Import (-want +got):\n%s", diff)
	}
}

// TestFollowRefusesADefinitionTaken checks that follow never switches a link
// to a definition another follows now, which the database would refuse: as
// when files move upstream, one now defining what another did.
func TestFollowRefusesADefinitionTaken(t *testing.T) {
	t.Parallel()
	// L1 (#1, model A) follows a.yaml; L2 (#2, model B) follows a-moved.yaml,
	// which defines A now, B having moved to ours' file.
	l1, l2 := link(1, 1, libA), link(2, 2, libA2)
	l2.Object = `{"model":"B"}`
	a := sync.Object{Type: "dcim.devicetype", Object: `{"model":"A"}`, Name: "Dell / A", Outcome: compare.Candidate, NetBoxID: 1, Definitions: []store.Follows{libA2}}
	b := sync.Object{Type: "dcim.devicetype", Object: `{"model":"B"}`, Name: "Dell / B", Outcome: compare.Candidate, NetBoxID: 2, Definitions: []store.Follows{ourA}}
	got, err := sync.Follow([]sync.Object{a, b}, []store.Link{l1, l2})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Action != sync.ActionRefused || got[0].Why != sync.WhyDefinitionMoving || got[0].Link != l1 || len(got[0].Others) != 1 || got[0].Others[0] != l2 {
		t.Errorf("A = %+v", got[0])
	}
	if got[1].Action != sync.ActionSwitched || got[1].Link.Follows != ourA {
		t.Errorf("B = %+v", got[1])
	}
	if changes := sync.Changes(got); len(changes) != 1 || changes[0].Link.ID != 2 {
		t.Errorf("changes = %+v", changes)
	}
	// B a conflict, still matching #2 by its identity: its link stays, so
	// A's switch would never be taken.
	b.Outcome = compare.Conflict
	got, err = sync.Follow([]sync.Object{a, b}, []store.Link{l1, l2})
	if err != nil || got[0].Why != sync.WhyDefinitionFollowed || got[1].Action != sync.ActionRefused || len(sync.Changes(got)) != 0 {
		t.Errorf("B a conflict: %+v, %v", got, err)
	}
	// Nothing claims B's #2: A is claimed by both links, and refused.
	b.NetBoxID = 0
	got, err = sync.Follow([]sync.Object{a, b}, []store.Link{l1, l2})
	if err != nil || got[0].Why != sync.WhyTwoLinks || len(sync.Changes(got)) != 0 {
		t.Errorf("B unmatched: %+v, %v", got, err)
	}
	// A renamed request following its definition records it.
	r := link(3, 0, libA)
	renamed := object(compare.Absent, 0, libA)
	renamed.Object = `{"model":"A2"}`
	got, err = sync.Follow([]sync.Object{renamed}, []store.Link{r})
	if err != nil || got[0].Action != sync.ActionAlready || got[0].Change == nil || got[0].Change.Link.Object != `{"model":"A2"}` {
		t.Errorf("a request renamed: %+v, %v", got, err)
	}
	// One linked only in another branch, which main sees as a request
	// (store.LinksIn), keeps the object it made there.
	r.BranchSchemaID = "lab00001"
	got, err = sync.Follow([]sync.Object{renamed}, []store.Link{r})
	if err != nil || got[0].Action != sync.ActionAlready || got[0].Change != nil {
		t.Errorf("a link in another branch renamed: %+v, %v", got, err)
	}
}
