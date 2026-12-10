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

// netboxURL is the NetBox the links in these tests are of.
const netboxURL = "https://netbox.example.com"

// object returns a Dell device type's identity as a link records it, or the
// manufacturer's, for the name Dell.
func object(name string) string {
	if name == "Dell" {
		return `{"name":"Dell"}`
	}
	return fmt.Sprintf(`{"manufacturer":{"name":"Dell"},"model":%q}`, name)
}

// follows returns what a link to a definition of source follows: the file,
// or for path "", the derived manufacturer.
func follows(source, path, name string) store.Follows {
	if path == "" {
		return store.Follows{Source: source, Identity: key("", name).Identity}
	}
	return store.Follows{Source: source, Path: path}
}

// linkRun returns a run of the NetBox that read the loads given.
func linkRun(loads ...loaded) store.LinkRun {
	r := store.LinkRun{NetBoxURL: netboxURL}
	for _, l := range loads {
		r.Loads = append(r.Loads, store.SourceLoad{Source: l.status.Source, Loaded: l.status.Loaded, LoadedAt: l.status.LoadedAt})
	}
	return r
}

// change makes changes to the NetBox's links, given what they are, and
// returns the changes made.
func change(t *testing.T, s store.Store, run store.LinkRun, changes func([]store.Link) []store.LinkChange) []store.LinkChange {
	t.Helper()
	made, err := s.ChangeLinks(t.Context(), By, run, func(links []store.Link) ([]store.LinkChange, error) {
		return changes(links), nil
	})
	if err != nil {
		t.Fatalf("ChangeLinks: %v", err)
	}
	return made
}

func links(t *testing.T, s store.Store) []store.Link {
	t.Helper()
	got, err := s.Links(t.Context())
	if err != nil {
		t.Fatalf("Links: %v", err)
	}
	return got
}

// checkLinks checks the links recorded, with their times between from and
// to, and returns them.
func checkLinks(t *testing.T, s store.Store, from, to time.Time, want ...store.Link) []store.Link {
	t.Helper()
	got := links(t, s)
	for _, l := range got {
		for _, at := range []time.Time{l.RequestedAt, l.LinkedAt} {
			if !at.IsZero() && (at.Before(from.Truncate(time.Microsecond)) || at.After(to) || at.Location() != time.UTC) {
				t.Errorf("link #%d has the time %v, not between %v and %v in UTC", l.ID, at, from, to)
			}
		}
	}
	ignore := cmpopts.IgnoreFields(store.Link{}, "ID", "RequestedAt", "LinkedAt")
	if diff := cmp.Diff(want, got, ignore, equateEmpty); diff != "" {
		t.Errorf("links (-want +got):\n%s", diff)
	}
	return got
}

// linkActions are the actions of changes to links.
var linkActions = []audit.Action{audit.LinkAdded, audit.LinkPrimaryChanged, audit.LinkRemoved, audit.RequestAdded, audit.RequestWithdrawn}

// linkEvent is the event of a change to a link.
func linkEvent(action audit.Action, source, typ, name string, netboxID int64, details string) audit.Event {
	return audit.Event{
		By: By, Action: action, Result: audit.Succeeded, Source: source, ObjectType: typ, Object: name,
		NetBoxURL: netboxURL, NetBoxID: netboxID, Details: json.RawMessage(details),
	}
}

// details writes an event's details as the store does: a JSON object,
// marshalled.
func details(t *testing.T, fields map[string]any) string {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func testLinks(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "Dell", "v1"), definition("Dell/a.yaml", "A", "v1"), definition("Dell/b.yaml", "B", "v1"))
	ours := loadDefinitions(t, s, "ours", "o1", t0, definition("Dell/a2.yaml", "A", "o1"))
	run := linkRun(lib, ours)

	// A candidate linked, a request, and a derived manufacturer linked.
	before := time.Now()
	a := store.Link{ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	b := store.Link{ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/b.yaml", "B"), Object: object("B")}
	dell := store.Link{ObjectType: "dcim.manufacturer", NetBoxID: 2, Follows: follows("lib", "", "Dell"), Object: object("Dell")}
	var seen []store.Link
	made := change(t, s, run, func(current []store.Link) []store.LinkChange {
		seen = current
		return []store.LinkChange{{Link: a, Name: "Dell / A"}, {Link: b, Name: "Dell / B"}, {Link: dell, Name: "Dell"}}
	})
	after := time.Now()
	if len(seen) != 0 {
		t.Errorf("a NetBox without links has %v", seen)
	}
	want := []store.Link{a, b, dell}
	for i := range want {
		want[i].NetBoxURL = netboxURL
	}
	got := checkLinks(t, s, before, after, want...)
	if len(got) != 3 || len(made) != 3 {
		t.Fatalf("%d links recorded, %d made", len(got), len(made))
	}
	for i, l := range got {
		if l.ID <= 0 || made[i].Link.ID != l.ID || !made[i].Link.LinkedAt.Equal(l.LinkedAt) || !made[i].Link.RequestedAt.Equal(l.RequestedAt) {
			t.Errorf("link %d is recorded as %+v, but made as %+v", i, l, made[i].Link)
		}
		if l.Requested() == l.RequestedAt.IsZero() || l.Requested() != l.LinkedAt.IsZero() {
			t.Errorf("link #%d is requested %v, at %v, and linked at %v", l.ID, l.Requested(), l.RequestedAt, l.LinkedAt)
		}
	}
	if got[0].ID >= got[1].ID || got[1].ID >= got[2].ID {
		t.Errorf("links' IDs %d, %d, %d don't rise", got[0].ID, got[1].ID, got[2].ID)
	}
	idA, idB, idDell := got[0].ID, got[1].ID, got[2].ID
	requestedB := got[1].RequestedAt

	// The request linked, and A following ours' definition.
	before2 := time.Now()
	change(t, s, run, func(current []store.Link) []store.LinkChange {
		if diff := cmp.Diff(got, current); diff != "" {
			t.Errorf("change is given the links (-recorded +given):\n%s", diff)
		}
		linkedB, oursA := current[1], current[0]
		linkedB.NetBoxID = 5
		oursA.Follows = follows("ours", "Dell/a2.yaml", "A")
		return []store.LinkChange{{Link: linkedB, Name: "Dell / B"}, {Link: oursA, Name: "Dell / A"}}
	})
	after2 := time.Now()
	got2 := links(t, s)
	if got2[1].NetBoxID != 5 || got2[1].LinkedAt.Before(before2.Truncate(time.Microsecond)) || got2[1].LinkedAt.After(after2) || !got2[1].RequestedAt.Equal(requestedB) {
		t.Errorf("the request linked is %+v", got2[1])
	}
	if got2[0].Follows != follows("ours", "Dell/a2.yaml", "A") || !got2[0].LinkedAt.Equal(got[0].LinkedAt) {
		t.Errorf("the link switched is %+v", got2[0])
	}

	// A following NetBox, the manufacturer unlinked.
	change(t, s, run, func(current []store.Link) []store.LinkChange {
		toNetBox := current[0]
		toNetBox.Follows = store.Follows{}
		return []store.LinkChange{{Link: toNetBox, Name: "Dell / A"}, {Link: store.Link{ID: idDell}, Remove: true, Name: "Dell"}}
	})
	got3 := links(t, s)
	if len(got3) != 2 || got3[0].ID != idA || !got3[0].Follows.NetBox() || got3[1].ID != idB {
		t.Errorf("after following NetBox and unlinking, the links are %+v", got3)
	}

	// A request withdrawn.
	change(t, s, run, func([]store.Link) []store.LinkChange {
		return []store.LinkChange{{Link: store.Link{ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}, Name: "Dell / A"}}
	})
	got4 := links(t, s)
	idRequest := got4[len(got4)-1].ID
	requestedAt := got4[len(got4)-1].RequestedAt
	change(t, s, run, func([]store.Link) []store.LinkChange {
		return []store.LinkChange{{Link: store.Link{ID: idRequest}, Remove: true, Name: "Dell / A"}}
	})
	if got5 := links(t, s); len(got5) != 2 {
		t.Errorf("after withdrawing the request, the links are %+v", got5)
	}

	page := listEvents(t, s, audit.Filter{Actions: linkActions})
	fileA, fileA2 := `{"kind":"definition","source":"lib","path":"Dell/a.yaml","identity":null}`, `{"kind":"definition","source":"ours","path":"Dell/a2.yaml","identity":null}`
	fileB, derived := `{"kind":"definition","source":"lib","path":"Dell/b.yaml","identity":null}`, `{"kind":"definition","source":"lib","path":"","identity":{"name":"Dell"}}`
	netbox := `{"kind":"netbox"}`
	// Written as the store writes them, by marshalling, rather than spliced.
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	checkEvents(t, page.Events, before, time.Now(),
		linkEvent(audit.LinkAdded, "lib", "dcim.devicetype", "Dell / A", 3, details(t, map[string]any{"follows": raw(fileA), "link": idA, "version": "v1"})),
		linkEvent(audit.RequestAdded, "lib", "dcim.devicetype", "Dell / B", 0, details(t, map[string]any{"follows": raw(fileB), "link": idB, "version": "v1"})),
		linkEvent(audit.LinkAdded, "lib", "dcim.manufacturer", "Dell", 2, details(t, map[string]any{"follows": raw(derived), "link": idDell, "version": "v1"})),
		linkEvent(audit.LinkAdded, "lib", "dcim.devicetype", "Dell / B", 5, details(t, map[string]any{"follows": raw(fileB), "link": idB, "requested_at": requestedB, "version": "v1"})),
		linkEvent(audit.LinkPrimaryChanged, "ours", "dcim.devicetype", "Dell / A", 3, details(t, map[string]any{"after": raw(fileA2), "before": raw(fileA), "link": idA, "version": "o1"})),
		linkEvent(audit.LinkPrimaryChanged, "ours", "dcim.devicetype", "Dell / A", 3, details(t, map[string]any{"after": raw(netbox), "before": raw(fileA2), "link": idA})),
		linkEvent(audit.LinkRemoved, "lib", "dcim.manufacturer", "Dell", 2, details(t, map[string]any{"follows": raw(derived), "link": idDell, "linked_at": got[2].LinkedAt})),
		linkEvent(audit.RequestAdded, "lib", "dcim.devicetype", "Dell / A", 0, details(t, map[string]any{"follows": raw(fileA), "link": idRequest, "version": "v1"})),
		linkEvent(audit.RequestWithdrawn, "lib", "dcim.devicetype", "Dell / A", 0, details(t, map[string]any{"follows": raw(fileA), "link": idRequest, "requested_at": requestedAt})),
	)
}

// testRequestRefreshed checks that a request's object refreshed alone is
// recorded, and records no event.
func testRequestRefreshed(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("Dell/a.yaml", "A", "v1"))
	a := store.Link{ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	change(t, s, linkRun(lib), func([]store.Link) []store.LinkChange { return []store.LinkChange{{Link: a, Name: "Dell / A"}} })
	events := len(listEvents(t, s, audit.Filter{}).Events)
	change(t, s, linkRun(lib), func(current []store.Link) []store.LinkChange {
		r := current[0]
		r.Object = object("A2")
		return []store.LinkChange{{Link: r, Name: "Dell / A2"}}
	})
	if got := links(t, s); len(got) != 1 || got[0].Object != object("A2") || !got[0].Requested() || got[0].Follows != a.Follows {
		t.Errorf("links = %+v", got)
	}
	if n := len(listEvents(t, s, audit.Filter{}).Events); n != events {
		t.Errorf("a refresh recorded %d events", n-events)
	}
}

func testLinksByNetBox(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("Dell/a.yaml", "A", "v1"))
	a := store.Link{ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	other := linkRun(lib)
	other.NetBoxURL = "https://old.example.com"
	change(t, s, other, func([]store.Link) []store.LinkChange { return []store.LinkChange{{Link: a, Name: "Dell / A"}} })
	// Another NetBox's link is left alone: the same object and definition
	// can be linked again.
	change(t, s, linkRun(lib), func(current []store.Link) []store.LinkChange {
		if len(current) != 0 {
			t.Errorf("change is given another NetBox's links: %+v", current)
		}
		return []store.LinkChange{{Link: a, Name: "Dell / A"}}
	})
	got := links(t, s)
	if len(got) != 2 || got[0].NetBoxURL != netboxURL || got[1].NetBoxURL != "https://old.example.com" {
		t.Errorf("Links gives %+v, not one of each NetBox, sorted by URL", got)
	}
}

func testLinksNeedTheLoad(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("Dell/a.yaml", "A", "v1"))
	a := store.Link{ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	try := func(name string, run store.LinkRun) {
		t.Helper()
		called := false
		_, err := s.ChangeLinks(t.Context(), By, run, func([]store.Link) ([]store.LinkChange, error) {
			called = true
			return []store.LinkChange{{Link: a, Name: "Dell / A"}}, nil
		})
		if !errors.Is(err, store.ErrSnapshotChanged) {
			t.Errorf("%s: ChangeLinks gives %v, not ErrSnapshotChanged", name, err)
		}
		if called {
			t.Errorf("%s: change was called", name)
		}
	}
	reload(t, s, "lib", "v1", t0.Add(time.Minute), definition("Dell/a.yaml", "A", "v1 again"))
	try("loaded again", linkRun(lib))

	record(t, s, success("lib", "v2", t0.Add(2*time.Minute), "Dell/a.yaml"))
	try("fetched again", linkRun(lib))

	never := lib
	never.status.Source = "never"
	try("never fetched", linkRun(never))
	if got := links(t, s); len(got) != 0 {
		t.Errorf("links recorded: %+v", got)
	}
	if page := listEvents(t, s, audit.Filter{Actions: linkActions}); len(page.Events) != 0 {
		t.Errorf("events recorded: %+v", page.Events)
	}
}

func testLinksOutliveDefinitions(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("", "Dell", "v1"), definition("Dell/a.yaml", "A", "v1"), definition("Dell/b.yaml", "B", "v1"))
	want := []store.Link{
		{NetBoxURL: netboxURL, ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")},
		{NetBoxURL: netboxURL, ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/b.yaml", "B"), Object: object("B")},
		{NetBoxURL: netboxURL, ObjectType: "dcim.manufacturer", NetBoxID: 2, Follows: follows("lib", "", "Dell"), Object: object("Dell")},
	}
	change(t, s, linkRun(lib), func([]store.Link) []store.LinkChange {
		return []store.LinkChange{{Link: want[0], Name: "Dell / A"}, {Link: want[1], Name: "Dell / B"}, {Link: want[2], Name: "Dell"}}
	})
	// A's file now defines another model, B's file has gone, and Dell is
	// derived as DELL: the links stay as they were.
	renamed := definition("Dell/a.yaml", "A2", "v2")
	reload(t, s, "lib", "v1", t0.Add(time.Minute), renamed, definition("", "DELL", "v2"))
	checkLinks(t, s, t0, time.Now(), want...)

	// The source removed: they stay too.
	if _, err := s.RemoveSources(t.Context(), By, nil); err != nil {
		t.Fatal(err)
	}
	checkLinks(t, s, t0, time.Now(), want...)
}

func testLinkChangeErrors(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("Dell/a.yaml", "A", "v1"))
	a := store.Link{ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	refused := errors.New("refused")
	_, err := s.ChangeLinks(t.Context(), By, linkRun(lib), func([]store.Link) ([]store.LinkChange, error) {
		return []store.LinkChange{{Link: a, Name: "Dell / A"}}, refused
	})
	if !errors.Is(err, refused) {
		t.Errorf("ChangeLinks gives %v, not change's error", err)
	}
	if got := links(t, s); len(got) != 0 {
		t.Errorf("links recorded: %+v", got)
	}
	// Nobody to record as acting.
	if _, err := s.ChangeLinks(t.Context(), audit.By{}, linkRun(lib), func([]store.Link) ([]store.LinkChange, error) {
		t.Error("change was called without an actor")
		return nil, nil
	}); err == nil {
		t.Error("ChangeLinks took no actor")
	}
	// No changes: nothing recorded, no error.
	if made := change(t, s, linkRun(lib), func([]store.Link) []store.LinkChange { return nil }); len(made) != 0 {
		t.Errorf("no changes made %+v", made)
	}
}

func testInvalidLinkChanges(t *testing.T, s store.Store) {
	lib := loadDefinitions(t, s, "lib", "v1", t0, definition("Dell/a.yaml", "A", "v1"), definition("Dell/b.yaml", "B", "v1"))
	a := store.Link{ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
	b := store.Link{ObjectType: "dcim.devicetype", Follows: follows("lib", "Dell/b.yaml", "B"), Object: object("B")}
	change(t, s, linkRun(lib), func([]store.Link) []store.LinkChange {
		return []store.LinkChange{{Link: a, Name: "Dell / A"}, {Link: b, Name: "Dell / B"}}
	})
	recorded := links(t, s)
	events := listEvents(t, s, audit.Filter{})
	linkedA, requestB := recorded[0], recorded[1]
	with := func(l store.Link, edit func(*store.Link)) store.Link {
		edit(&l)
		return l
	}
	for _, tt := range []struct {
		name    string
		run     store.LinkRun
		changes []store.LinkChange
	}{
		{"no NetBox", store.LinkRun{Loads: linkRun(lib).Loads}, nil},
		{"two loads of a source", linkRun(lib, lib), nil},
		{"no name", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows = follows("lib", "Dell/c.yaml", "C") })}}},
		{"a request that follows NetBox", linkRun(lib), []store.LinkChange{{Link: store.Link{ObjectType: "dcim.devicetype", Object: object("C")}, Name: "Dell / C"}}},
		{"a source not read", linkRun(), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows.Path = "Dell/c.yaml" }), Name: "Dell / C"}}},
		{"a file and an identity", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows.Identity = `{"name":"Dell"}` }), Name: "Dell / C"}}},
		{"neither file nor identity", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows.Path = "" }), Name: "Dell / C"}}},
		{"NetBox with a file", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows.Source = "" }), Name: "Dell / C"}}},
		{"an identity that isn't an object", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows = store.Follows{Source: "lib", Identity: `"Dell"`} }), Name: "Dell"}}},
		{"an object that isn't JSON", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows.Path = "Dell/c.yaml"; l.Object = "{" }), Name: "Dell / C"}}},
		{"no object type", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows.Path = "Dell/c.yaml"; l.ObjectType = "" }), Name: "Dell / C"}}},
		{"a negative NetBox ID", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = -1; l.Follows.Path = "Dell/c.yaml" }), Name: "Dell / C"}}},
		{"a second link to an object", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.Follows.Path = "Dell/c.yaml" }), Name: "Dell / C"}}},
		{"a definition followed twice", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9 }), Name: "Dell / A"}}},
		{"a definition requested twice", linkRun(lib), []store.LinkChange{{Link: b, Name: "Dell / B"}}},
		{"a link removed that isn't recorded", linkRun(lib), []store.LinkChange{{Link: store.Link{ID: requestB.ID + 100}, Remove: true, Name: "Dell / C"}}},
		{"a link added removed", linkRun(lib), []store.LinkChange{{Link: with(a, func(l *store.Link) { l.NetBoxID = 9; l.Follows.Path = "Dell/c.yaml" }), Remove: true, Name: "Dell / C"}}},
		{"two changes to a link", linkRun(lib), []store.LinkChange{
			{Link: with(linkedA, func(l *store.Link) { l.Follows = store.Follows{} }), Name: "Dell / A"},
			{Link: linkedA, Remove: true, Name: "Dell / A"},
		}},
		{"another type", linkRun(lib), []store.LinkChange{{Link: with(linkedA, func(l *store.Link) { l.ObjectType = "dcim.manufacturer"; l.Follows = store.Follows{} }), Name: "Dell / A"}}},
		{"another NetBox object", linkRun(lib), []store.LinkChange{{Link: with(linkedA, func(l *store.Link) { l.NetBoxID = 4 }), Name: "Dell / A"}}},
		{"a link back to a request", linkRun(lib), []store.LinkChange{{Link: with(linkedA, func(l *store.Link) { l.NetBoxID = 0 }), Name: "Dell / A"}}},
		{"a request linked and switched", linkRun(lib), []store.LinkChange{{Link: with(requestB, func(l *store.Link) { l.NetBoxID = 5; l.Follows.Path = "Dell/a.yaml" }), Name: "Dell / B"}}},
		{"a change that changes nothing", linkRun(lib), []store.LinkChange{{Link: linkedA, Name: "Dell / A"}}},
		{"only the object changed", linkRun(lib), []store.LinkChange{{Link: with(linkedA, func(l *store.Link) { l.Object = object("A2") }), Name: "Dell / A"}}},
		{"a request following NetBox", linkRun(lib), []store.LinkChange{{Link: with(requestB, func(l *store.Link) { l.Follows = store.Follows{} }), Name: "Dell / B"}}},
		{"a good change, then a bad one", linkRun(lib), []store.LinkChange{
			{Link: with(linkedA, func(l *store.Link) { l.Follows = store.Follows{} }), Name: "Dell / A"},
			{Link: b, Name: "Dell / B"},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := s.ChangeLinks(t.Context(), By, tt.run, func([]store.Link) ([]store.LinkChange, error) { return tt.changes, nil })
			if err == nil {
				t.Fatal("ChangeLinks took it")
			}
			if diff := cmp.Diff(recorded, links(t, s)); diff != "" {
				t.Errorf("links (-before +after):\n%s", diff)
			}
			if got := listEvents(t, s, audit.Filter{}); len(got.Events) != len(events.Events) {
				t.Errorf("%d events recorded, not %d", len(got.Events), len(events.Events))
			}
		})
	}
}

// testConcurrentLinkChanges checks that commands changing links take turns,
// each deciding from the links as they are: of several imports of one object
// at once, each from another source's definition, which no unique index
// tells apart, one links it.
func testConcurrentLinkChanges(t *testing.T, s store.Store) {
	const n = 8
	var loads []loaded
	for i := range n {
		loads = append(loads, loadDefinitions(t, s, fmt.Sprintf("src%d", i), "v1", t0, definition("Dell/a.yaml", "A", "v1")))
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			_, errs[i] = s.ChangeLinks(t.Context(), By, linkRun(loads[i]), func(current []store.Link) ([]store.LinkChange, error) {
				for _, l := range current {
					if l.Object == object("A") {
						return nil, nil
					}
				}
				// Slow, so that the others would decide meanwhile if they
				// didn't wait.
				time.Sleep(20 * time.Millisecond)
				return []store.LinkChange{{
					Link: store.Link{ObjectType: "dcim.devicetype", Follows: follows(loads[i].status.Source, "Dell/a.yaml", "A"), Object: object("A")},
					Name: "Dell / A",
				}}, nil
			})
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("change %d: %v", i, err)
		}
	}
	if got := links(t, s); len(got) != 1 {
		var sources []string
		for _, l := range got {
			sources = append(sources, l.Follows.Source)
		}
		t.Errorf("%d requests of one object, from %s", len(got), strings.Join(sources, ", "))
	}
}

// CheckLinksSchema checks that the links table refuses rows that break its
// rules, inserted as they are with try, apart from the checks Go makes before
// recording one.
func CheckLinksSchema(t *testing.T, s store.Store, try func(statement string) error) {
	t.Helper()
	const at = "'2026-10-26T01:02:04.456789Z'"
	insert := func(netboxID, follows, source, path, identity, object, requestedAt, linkedAt string) string {
		return fmt.Sprintf(`INSERT INTO links (
			netbox_url, object_type, netbox_id, follows, source, path, identity, object, requested_at, linked_at
		) VALUES ('https://netbox.example.com', 'dcim.devicetype', %s, %s, %s, %s, %s, %s, %s, %s)`,
			netboxID, follows, source, path, identity, object, requestedAt, linkedAt)
	}
	obj := `'{"model":"A"}'`
	for _, refused := range []struct {
		name string
		row  [8]string
	}{
		{"an ID of 0", [8]string{"0", "'netbox'", "NULL", "NULL", "NULL", obj, "NULL", at}},
		{"another kind", [8]string{"3", "'file'", "'lib'", "'a.yaml'", "''", obj, "NULL", at}},
		{"a definition without a source", [8]string{"3", "'definition'", "NULL", "NULL", "NULL", obj, "NULL", at}},
		{"NetBox with a source", [8]string{"3", "'netbox'", "'lib'", "'a.yaml'", "''", obj, "NULL", at}},
		{"a source without a path", [8]string{"3", "'definition'", "'lib'", "NULL", "''", obj, "NULL", at}},
		{"a source without an identity", [8]string{"3", "'definition'", "'lib'", "'a.yaml'", "NULL", obj, "NULL", at}},
		{"an empty source", [8]string{"3", "'definition'", "''", "'a.yaml'", "''", obj, "NULL", at}},
		{"a file and an identity", [8]string{"3", "'definition'", "'lib'", "'a.yaml'", `'{"name":"Dell"}'`, obj, "NULL", at}},
		{"neither file nor identity", [8]string{"3", "'definition'", "'lib'", "''", "''", obj, "NULL", at}},
		{"an identity that isn't an object", [8]string{"3", "'definition'", "'lib'", "''", `'["Dell"]'`, obj, "NULL", at}},
		{"an object that isn't one", [8]string{"3", "'netbox'", "NULL", "NULL", "NULL", `'[1]'`, "NULL", at}},
		{"a link without its time", [8]string{"3", "'netbox'", "NULL", "NULL", "NULL", obj, "NULL", "NULL"}},
		{"a request with a link's time", [8]string{"NULL", "'definition'", "'lib'", "'a.yaml'", "''", obj, at, at}},
		{"a request without its time", [8]string{"NULL", "'definition'", "'lib'", "'a.yaml'", "''", obj, "NULL", "NULL"}},
		{"a request that follows NetBox", [8]string{"NULL", "'netbox'", "NULL", "NULL", "NULL", obj, at, "NULL"}},
	} {
		r := refused.row
		if err := try(insert(r[0], r[1], r[2], r[3], r[4], r[5], r[6], r[7])); err == nil {
			t.Errorf("the schema took a link with %s", refused.name)
		}
	}
	// The rows are otherwise good.
	for i, r := range [][8]string{
		{"3", "'netbox'", "NULL", "NULL", "NULL", obj, "NULL", at},
		{"4", "'definition'", "'lib'", "'a.yaml'", "''", obj, at, at},
		{"5", "'definition'", "'lib'", "''", `'{"name":"Dell"}'`, `'{"name":"Dell"}'`, "NULL", at},
		{"NULL", "'definition'", "'lib'", "'b.yaml'", "''", obj, at, "NULL"},
	} {
		if err := try(insert(r[0], r[1], r[2], r[3], r[4], r[5], r[6], r[7])); err != nil {
			t.Errorf("the schema refused good link %d: %v", i, err)
		}
	}
	// One link to an object, and one following a definition.
	for _, r := range [][8]string{
		{"3", "'definition'", "'lib'", "'c.yaml'", "''", obj, "NULL", at},
		{"NULL", "'definition'", "'lib'", "'a.yaml'", "''", obj, at, "NULL"},
		{"6", "'definition'", "'lib'", "''", `'{"name":"Dell"}'`, `'{"name":"Dell"}'`, "NULL", at},
	} {
		if err := try(insert(r[0], r[1], r[2], r[3], r[4], r[5], r[6], r[7])); err == nil {
			t.Errorf("the schema took a second link like %v", r)
		}
	}
}

// FillForLinksMigration records, in a store at schema version 6, a source,
// its definitions and their comparisons, and returns a function that checks
// that a store, migrated since, keeps them and records links. It records
// the fetch in SQL that db runs, since RecordFetch's audit events have
// columns added since.
func FillForLinksMigration(t *testing.T, s store.Store, db SQL) (check func(*testing.T, store.Store)) {
	t.Helper()
	l := loadDefinitionsInSQL(t, s, db, "lib", "v1", t0, definition("Dell/a.yaml", "A", "v1"))
	r := l.run(t0.Add(time.Minute), true, l.comparison(key("Dell/a.yaml", "A"), "candidate", 3))
	recordComparisons(t, s, r)
	return func(t *testing.T, s store.Store) {
		t.Helper()
		checkComparisons(t, s, "lib", recorded(r, l.comparison(key("Dell/a.yaml", "A"), "candidate", 3)))
		a := store.Link{NetBoxURL: netboxURL, ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: follows("lib", "Dell/a.yaml", "A"), Object: object("A")}
		change(t, s, linkRun(l), func([]store.Link) []store.LinkChange { return []store.LinkChange{{Link: a, Name: "Dell / A"}} })
		checkLinks(t, s, t0, time.Now(), a)
	}
}
