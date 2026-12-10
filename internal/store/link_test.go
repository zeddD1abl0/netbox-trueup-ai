package store_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

var (
	linkAt  = time.Date(2026, 11, 27, 1, 2, 3, 456789123, time.UTC)
	linkRun = store.LinkRun{
		NetBoxURL: "https://netbox.example.com",
		Loads:     []store.SourceLoad{{Source: "lib", Loaded: store.LoadKey{Version: "v1", Reader: "r/1", Settings: "s"}, LoadedAt: linkAt}},
	}
	fileA     = store.Follows{Source: "lib", Path: "Dell/a.yaml"}
	linkedA   = store.Link{ID: 1, NetBoxURL: "https://netbox.example.com", ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: fileA, Object: `{"model":"A"}`, LinkedAt: linkAt}
	requestB  = store.Link{ID: 2, NetBoxURL: "https://netbox.example.com", ObjectType: "dcim.devicetype", Follows: store.Follows{Source: "lib", Path: "Dell/b.yaml"}, Object: `{"model":"B"}`, RequestedAt: linkAt}
	byCarol   = audit.By{Actor: audit.Actor{Kind: audit.OSUser, Name: "carol", ID: "1000", Host: "ops1"}, Through: audit.CommandLine}
	linksNow  = []store.Link{linkedA, requestB}
	withLink  = func(l store.Link, edit func(*store.Link)) store.Link { edit(&l); return l }
	addedLink = store.Link{ObjectType: "dcim.devicetype", NetBoxID: 9, Follows: store.Follows{Source: "lib", Path: "Dell/c.yaml"}, Object: `{"model":"C"}`}
)

// TestPrepareLinkChangesRefusesWhatTheSchemaRefuses checks that
// PrepareLinkChanges itself refuses the links each engine's schema refuses
// too, and the changes the schema can't see, so that the error says what is
// wrong. The shared storage tests can't tell the two apart.
func TestPrepareLinkChangesRefusesWhatTheSchemaRefuses(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		run    store.LinkRun
		change store.LinkChange
		want   string
	}{
		{"no name", linkRun, store.LinkChange{Link: addedLink}, "name its object"},
		{"a name that isn't text", linkRun, store.LinkChange{Link: addedLink, Name: "C\xff"}, "name its object"},
		{"a request that follows NetBox", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.NetBoxID, l.Follows = 0, store.Follows{} }), Name: "C"}, "must follow a definition"},
		{"a source not read", store.LinkRun{NetBoxURL: linkRun.NetBoxURL}, store.LinkChange{Link: addedLink, Name: "C"}, "wasn't read"},
		{"a file and an identity", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Follows.Identity = `{"name":"Dell"}` }), Name: "C"}, "not both or neither"},
		{"neither file nor identity", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Follows.Path = "" }), Name: "C"}, "not both or neither"},
		{"NetBox with a file", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Follows.Source = "" }), Name: "C"}, "names no file"},
		{"NetBox with an identity", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Follows = store.Follows{Identity: `{"name":"Dell"}`} }), Name: "C"}, "names no file"},
		{"a path that isn't text", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Follows.Path = "c\x00.yaml" }), Name: "C"}, "isn't text"},
		{"an identity that isn't an object", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Follows = store.Follows{Source: "lib", Identity: `["Dell"]`} }), Name: "C"}, "isn't a JSON object"},
		{"an object that isn't one", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Object = `[1]` }), Name: "C"}, "isn't a JSON object"},
		{"an object that isn't JSON", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.Object = `{` }), Name: "C"}, "isn't a JSON object"},
		{"no object type", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.ObjectType = "" }), Name: "C"}, "object type"},
		{"a negative NetBox ID", linkRun, store.LinkChange{Link: withLink(addedLink, func(l *store.Link) { l.NetBoxID = -1 }), Name: "C"}, "negative"},
		{"a link added removed", linkRun, store.LinkChange{Link: addedLink, Remove: true, Name: "C"}, "one recorded"},
		{"a link removed that isn't recorded", linkRun, store.LinkChange{Link: store.Link{ID: 99}, Remove: true, Name: "C"}, "isn't one of"},
		{"another type", linkRun, store.LinkChange{Link: withLink(linkedA, func(l *store.Link) { l.ObjectType = "dcim.manufacturer"; l.Follows = store.Follows{} }), Name: "A"}, "is of a dcim.devicetype"},
		{"another NetBox object", linkRun, store.LinkChange{Link: withLink(linkedA, func(l *store.Link) { l.NetBoxID = 4 }), Name: "A"}, "can't make another"},
		{"a link back to a request", linkRun, store.LinkChange{Link: withLink(linkedA, func(l *store.Link) { l.NetBoxID = 0 }), Name: "A"}, "can't make another"},
		{"a request linked and switched", linkRun, store.LinkChange{Link: withLink(requestB, func(l *store.Link) { l.NetBoxID = 5; l.Follows.Path = "Dell/x.yaml" }), Name: "B"}, "keeps the definition"},
		{"nothing changed", linkRun, store.LinkChange{Link: linkedA, Name: "A"}, "neither links"},
		{"only the object changed", linkRun, store.LinkChange{Link: withLink(linkedA, func(l *store.Link) { l.Object = `{"model":"A2"}` }), Name: "A"}, "neither links"},
		{"a request switched to NetBox", linkRun, store.LinkChange{Link: withLink(requestB, func(l *store.Link) { l.Follows = store.Follows{} }), Name: "B"}, "must follow a definition"},
		{"a switch to a source not read", store.LinkRun{NetBoxURL: linkRun.NetBoxURL}, store.LinkChange{Link: withLink(linkedA, func(l *store.Link) { l.Follows.Path = "Dell/x.yaml" }), Name: "A"}, "wasn't read"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := store.PrepareLinkChanges(tt.run, linksNow, []store.LinkChange{tt.change}, linkAt)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("PrepareLinkChanges = %v, want an error saying %q", err, tt.want)
			}
		})
	}
	if _, err := store.PrepareLinkChanges(linkRun, linksNow, []store.LinkChange{
		{Link: linkedA, Remove: true, Name: "A"}, {Link: linkedA, Remove: true, Name: "A"},
	}, linkAt); err == nil || !strings.Contains(err.Error(), "two changes") {
		t.Errorf("two changes to a link: PrepareLinkChanges = %v", err)
	}
}

// TestARequestsObjectRefreshed checks that a request's object may change
// alone, recording no event, and a link's may not.
func TestARequestsObjectRefreshed(t *testing.T) {
	t.Parallel()
	refreshed := withLink(requestB, func(l *store.Link) { l.Object = `{"model":"B2"}` })
	got, err := store.PrepareLinkChanges(linkRun, linksNow, []store.LinkChange{{Link: refreshed, Name: "B2"}}, linkAt)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Link != refreshed || got[0].Audited() {
		t.Errorf("a request's object refreshed: %+v, audited %v", got[0], got[0].Audited())
	}
	for _, c := range []store.LinkChange{
		{Link: addedLink, Name: "C"},
		{Link: linkedA, Remove: true, Name: "A"},
		{Link: withLink(linkedA, func(l *store.Link) { l.Follows = store.Follows{} }), Name: "A"},
		{Link: withLink(requestB, func(l *store.Link) { l.NetBoxID = 5 }), Name: "B"},
	} {
		prepared, err := store.PrepareLinkChanges(linkRun, linksNow, []store.LinkChange{c}, linkAt)
		if err != nil || !prepared[0].Audited() {
			t.Errorf("%s: %v, audited %v", c.Name, err, err == nil && prepared[0].Audited())
		}
	}
}

func TestPrepareLinkChanges(t *testing.T) {
	t.Parallel()
	toNetBox := withLink(linkedA, func(l *store.Link) { l.Follows = store.Follows{} })
	fulfilled := withLink(requestB, func(l *store.Link) { l.NetBoxID, l.Object = 5, `{"model":"B2"}` })
	request := withLink(addedLink, func(l *store.Link) { l.NetBoxID = 0 })
	// Times a caller gives are set by PrepareLinkChanges.
	stray := withLink(addedLink, func(l *store.Link) { l.RequestedAt = linkAt.Add(-time.Hour) })
	now := linkAt.Add(time.Minute)
	got, err := store.PrepareLinkChanges(linkRun, linksNow, []store.LinkChange{
		{Link: stray, Name: "C"},
		{Link: request, Name: "D"},
		{Link: toNetBox, Name: "A"},
		{Link: fulfilled, Name: "B"},
	}, now.In(time.FixedZone("x", 3600)))
	if err != nil {
		t.Fatal(err)
	}
	at := now.Truncate(time.Microsecond)
	wantStray := withLink(addedLink, func(l *store.Link) { l.NetBoxURL, l.LinkedAt = linkRun.NetBoxURL, at })
	wantRequest := withLink(request, func(l *store.Link) { l.NetBoxURL, l.RequestedAt = linkRun.NetBoxURL, at })
	wantFulfilled := withLink(fulfilled, func(l *store.Link) { l.LinkedAt = at })
	want := []store.LinkChange{
		{Link: wantStray, Name: "C"},
		{Link: wantRequest, Name: "D"},
		{Link: toNetBox, Name: "A", Was: &linkedA},
		{Link: wantFulfilled, Name: "B", Was: &requestB},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("PrepareLinkChanges (-want +got):\n%s", diff)
	}
	for _, c := range got {
		for _, t2 := range []time.Time{c.Link.RequestedAt, c.Link.LinkedAt} {
			if !t2.IsZero() && t2.Location() != time.UTC {
				t.Errorf("%s: a time %v isn't in UTC", c.Name, t2)
			}
		}
	}
	// A removal is of the link as it is, whatever else the change gives.
	removed, err := store.PrepareLinkChanges(linkRun, linksNow, []store.LinkChange{{Link: store.Link{ID: 2, NetBoxID: 7}, Remove: true, Name: "B"}}, now)
	if err != nil || removed[0].Link != requestB || removed[0].Was == nil || *removed[0].Was != requestB {
		t.Errorf("a removal = %+v, %v; want the request as it is", removed, err)
	}
}

func TestPrepareLinkRun(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		edit func(*store.LinkRun)
	}{
		{"no NetBox", func(r *store.LinkRun) { r.NetBoxURL = "" }},
		{"a NetBox that isn't text", func(r *store.LinkRun) { r.NetBoxURL = "https://\xff" }},
		{"a load of no source", func(r *store.LinkRun) { r.Loads[0].Source = "" }},
		{"two loads of a source", func(r *store.LinkRun) { r.Loads = append(r.Loads, r.Loads[0]) }},
		{"a load with no time", func(r *store.LinkRun) { r.Loads[0].LoadedAt = time.Time{} }},
		{"a load with no version", func(r *store.LinkRun) { r.Loads[0].Loaded.Version = "" }},
		{"a load with no reader", func(r *store.LinkRun) { r.Loads[0].Loaded.Reader = "" }},
		{"a load with no settings", func(r *store.LinkRun) { r.Loads[0].Loaded.Settings = "" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := linkRun
			r.Loads = append([]store.SourceLoad(nil), linkRun.Loads...)
			tt.edit(&r)
			if _, err := r.Prepare(); err == nil {
				t.Error("Prepare took it")
			}
		})
	}
	got, err := linkRun.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if at := got.Loads[0].LoadedAt; !at.Equal(linkAt.Truncate(time.Microsecond)) || at.Nanosecond()%1000 != 0 {
		t.Errorf("a load's time is %v, not to the microsecond", at)
	}
	if linkRun.Loads[0].LoadedAt != linkAt {
		t.Error("Prepare changed the caller's loads")
	}
}

func TestFollowsJSON(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		follows store.Follows
		want    string
	}{
		{store.Follows{}, `{"kind":"netbox"}`},
		{fileA, `{"kind":"definition","source":"lib","path":"Dell/a.yaml","identity":null}`},
		{store.Follows{Source: "lib", Identity: `{"name":"Dell"}`}, `{"kind":"definition","source":"lib","path":"","identity":{"name":"Dell"}}`},
		{store.Follows{Source: "a<b", Identity: `{"name":"AT&T <x>"}`}, `{"kind":"definition","source":"a<b","path":"","identity":{"name":"AT&T <x>"}}`},
	} {
		got, err := store.FollowsColumn(tt.follows)
		if err != nil || got != tt.want {
			t.Errorf("FollowsColumn(%+v) = %s, %v; want %s", tt.follows, got, err, tt.want)
		}
		var back store.Follows
		if err := json.Unmarshal([]byte(got), &back); err != nil || back != tt.follows {
			t.Errorf("Unmarshal(%s) = %+v, %v; want %+v", got, back, err, tt.follows)
		}
	}
	// Read as written by any encoder, the identity compacted.
	var back store.Follows
	if err := json.Unmarshal([]byte(`{"kind":"definition","source":"lib","path":"","identity":{ "name" : "Dell" }}`), &back); err != nil ||
		back != (store.Follows{Source: "lib", Identity: `{"name":"Dell"}`}) {
		t.Errorf("Unmarshal of an identity spaced out = %+v, %v", back, err)
	}
	for _, refused := range []string{
		`{"kind":"netbox","source":"lib"}`,
		`{"kind":"netbox","identity":null}`,
		`{"kind":"definition","source":"lib"}`,
		`{"kind":"definition","path":"a.yaml"}`,
		`{"kind":"definition","source":"","path":"a.yaml","identity":null}`,
		`{"kind":"definition","source":"lib","path":"","identity":null}`,
		`{"kind":"definition","source":"lib","path":"a.yaml","identity":{"name":"Dell"}}`,
		`{"kind":"definition","source":"lib","path":"","identity":["Dell"]}`,
		`{"kind":"file","source":"lib","path":"a.yaml"}`,
		`{"kind":"netbox","extra":1}`,
		`[]`,
	} {
		back := store.Follows{Source: "kept"}
		if err := json.Unmarshal([]byte(refused), &back); err == nil || back != (store.Follows{Source: "kept"}) {
			t.Errorf("Unmarshal(%s) = %+v, %v; want it refused, changing nothing", refused, back, err)
		}
	}
}

func TestLinkEvent(t *testing.T) {
	t.Parallel()
	added := withLink(addedLink, func(l *store.Link) { l.ID, l.NetBoxURL, l.LinkedAt = 7, linkRun.NetBoxURL, linkAt })
	request := withLink(added, func(l *store.Link) { l.NetBoxID, l.LinkedAt, l.RequestedAt = 0, time.Time{}, linkAt })
	toNetBox := withLink(linkedA, func(l *store.Link) { l.Follows = store.Follows{} })
	fulfilled := withLink(requestB, func(l *store.Link) { l.NetBoxID, l.LinkedAt = 5, linkAt })
	file := func(path string) string {
		return `{"kind":"definition","source":"lib","path":"` + path + `","identity":null}`
	}
	at := `"2026-11-27T01:02:03.456789123Z"`
	for _, tt := range []struct {
		name     string
		change   store.LinkChange
		action   audit.Action
		source   string
		netboxID int64
		details  string
	}{
		{"a link added", store.LinkChange{Link: added, Name: "Dell / C"}, audit.LinkAdded, "lib", 9, `{"follows":` + file("Dell/c.yaml") + `,"link":7,"version":"v1"}`},
		{"a request added", store.LinkChange{Link: request, Name: "Dell / C"}, audit.RequestAdded, "lib", 0, `{"follows":` + file("Dell/c.yaml") + `,"link":7,"version":"v1"}`},
		{"a request linked", store.LinkChange{Link: fulfilled, Name: "Dell / B", Was: &requestB}, audit.LinkAdded, "lib", 5, `{"follows":` + file("Dell/b.yaml") + `,"link":2,"requested_at":` + at + `,"version":"v1"}`},
		{"a switch to NetBox", store.LinkChange{Link: toNetBox, Name: "Dell / A", Was: &linkedA}, audit.LinkPrimaryChanged, "lib", 3, `{"after":{"kind":"netbox"},"before":` + file("Dell/a.yaml") + `,"link":1}`},
		{"a switch from NetBox", store.LinkChange{Link: linkedA, Name: "Dell / A", Was: &toNetBox}, audit.LinkPrimaryChanged, "lib", 3, `{"after":` + file("Dell/a.yaml") + `,"before":{"kind":"netbox"},"link":1,"version":"v1"}`},
		{"a link removed", store.LinkChange{Link: linkedA, Remove: true, Name: "Dell / A", Was: &linkedA}, audit.LinkRemoved, "lib", 3, `{"follows":` + file("Dell/a.yaml") + `,"link":1,"linked_at":` + at + `}`},
		{"a request withdrawn", store.LinkChange{Link: requestB, Remove: true, Name: "Dell / B", Was: &requestB}, audit.RequestWithdrawn, "lib", 0, `{"follows":` + file("Dell/b.yaml") + `,"link":2,"requested_at":` + at + `}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := store.LinkEvent(byCarol, linkRun, tt.change)
			if err != nil {
				t.Fatal(err)
			}
			want := audit.Event{
				By: byCarol, Action: tt.action, Result: audit.Succeeded, Source: tt.source, ObjectType: "dcim.devicetype",
				Object: tt.change.Name, NetBoxURL: linkRun.NetBoxURL, NetBoxID: tt.netboxID, Details: json.RawMessage(tt.details),
			}
			if diff := cmp.Diff(want, got, cmp.Transformer("text", func(b json.RawMessage) string { return string(b) })); diff != "" {
				t.Errorf("LinkEvent (-want +got):\n%s", diff)
			}
			if _, err := store.PrepareEvent(got); err != nil {
				t.Errorf("the event isn't one the store records: %v", err)
			}
		})
	}
	if _, err := store.LinkEvent(byCarol, linkRun, store.LinkChange{Link: addedLink, Name: "C"}); err == nil {
		t.Error("LinkEvent took a link without an ID")
	}
	if _, err := store.LinkEvent(byCarol, linkRun, store.LinkChange{Link: linkedA, Name: "A", Was: &linkedA}); err == nil {
		t.Error("LinkEvent took a change that changes nothing")
	}
}
