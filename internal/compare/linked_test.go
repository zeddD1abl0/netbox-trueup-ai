package compare_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
)

// linked is d, claimed by a link to NetBox's object id, which follows d if
// primary.
func linked(d compare.Definition, id int64, primary bool) compare.Definition {
	d.Claimed, d.Primary, d.Linked = true, primary, id
	return d
}

// linkedNetBox has Dell #1 and HP #2, Dell's R640 #3 and R650 #4, and two
// manufacturers named Dup, #5 and #6, which NetBox's rules forbid.
func linkedNetBox() []compare.Observed {
	return []compare.Observed{
		nbManufacturer(1, "Dell", "dell"), nbManufacturer(2, "HP", "hp"),
		nbDeviceType(3, 1, "Dell", "R640", "dell-r640", nil), nbDeviceType(4, 1, "Dell", "R650", "dell-r650", nil),
		nbManufacturer(5, "Dup", "dup-1"), nbManufacturer(6, "Dup", "dup-2"),
	}
}

func TestCompareLinked(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		def     compare.Definition
		want    summary
		columns int
	}{
		{
			name: "as NetBox has it", def: linked(deviceType("Dell", "R640", "dell-r640", nil), 3, true),
			want: summary{Outcome: compare.Linked, NetBoxID: 3}, columns: 2,
		},
		{
			name: "renamed in its file", def: linked(deviceType("Dell", "R640 Gen14", "dell-r640", nil), 3, true),
			want: summary{Outcome: compare.Linked, NetBoxID: 3, Differences: 1, Differing: []string{"model"}}, columns: 2,
		},
		{
			// Its slug is the R650's, though: a plan renaming #3 would
			// collide with #4.
			name: "renamed into another's slug", def: linked(deviceType("Dell", "R640 Gen14", "dell-r650", nil), 3, true),
			want: summary{
				Outcome: compare.Conflict, NetBoxID: 3, Differences: 2, Differing: []string{"model", "slug"},
				Collisions: []string{"manufacturer,slug:4"},
			}, columns: 2,
		},
		{
			name: "renamed into another object", def: linked(deviceType("Dell", "R650", "dell-r650", nil), 3, true),
			want: summary{
				Outcome: compare.Conflict, NetBoxID: 3, Differences: 2, Differing: []string{"model", "slug"},
				Collisions: []string{"manufacturer,model:4", "manufacturer,slug:4"},
			}, columns: 2,
		},
		{
			// Not followed, but compared with the link's object all the
			// same, as its object's other definitions are.
			name: "beside the primary", def: linked(deviceType("Dell", "R640", "dell-r640", map[string]model.Value{"u_height": model.NewDecimal(2, 0)}), 3, false),
			want: summary{Outcome: compare.Linked, NetBoxID: 3, Differences: 1, Differing: []string{"u_height"}}, columns: 2,
		},
		{
			// NetBox has #3, but not #9: what creating it again would
			// collide with is a collision, but it stays missing.
			name: "missing", def: linked(deviceType("Dell", "R640", "dell-r640", nil), 9, true),
			want: summary{Outcome: compare.Missing, NetBoxID: 9, Collisions: []string{"manufacturer,model:3", "manufacturer,slug:3"}}, columns: 1,
		},
		{
			name: "missing, and nothing like it", def: linked(deviceType("Dell", "R700", "dell-r700", nil), 9, true),
			want: summary{Outcome: compare.Missing, NetBoxID: 9}, columns: 1,
		},
		{
			// A derived slug is never written to an object NetBox has.
			name: "a derived slug", def: linked(manufacturer("Dell", "hp"), 1, true),
			want: summary{Outcome: compare.Linked, NetBoxID: 1}, columns: 2,
		},
		{
			// But would be to one created again.
			name: "a derived slug, missing", def: linked(manufacturer("Dell", "hp"), 9, true),
			want: summary{Outcome: compare.Missing, NetBoxID: 9, Collisions: []string{"name:1", "slug:2"}}, columns: 1,
		},
		{
			name: "a manufacturer NetBox has twice", def: linked(deviceType("Dup", "X1", "dup-x1", nil), 3, true),
			want: summary{
				Outcome: compare.Conflict, NetBoxID: 3, Differences: 3, Differing: []string{"manufacturer", "model", "slug"},
				Unresolved: []string{"manufacturer:"},
			}, columns: 2,
		},
		{
			// A request's: matched by its identity, as an unclaimed one is.
			name: "requested", def: linked(deviceType("Dell", "R640", "dell-r640", nil), 0, true),
			want: summary{Outcome: compare.Candidate, NetBoxID: 3}, columns: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := run(t, []compare.Definition{tt.def}, linkedNetBox())[0]
			if diff := cmp.Diff(tt.want, summarize(r)); diff != "" {
				t.Errorf("result (-want +got):\n%s", diff)
			}
			if len(r.Columns) != tt.columns {
				t.Errorf("%d columns, want %d", len(r.Columns), tt.columns)
			}
			if r.Linked != (tt.def.Linked != 0) || !r.Claimed || r.Primary != tt.def.Primary {
				t.Errorf("Linked, Claimed, Primary = %v, %v, %v", r.Linked, r.Claimed, r.Primary)
			}
			if r.InStep() != (tt.want.Outcome == compare.Linked && tt.want.Differences == 0 || tt.want.Outcome == compare.Candidate) {
				t.Errorf("InStep = %v", r.InStep())
			}
			// Whatever it is, its comparison merges as one.
			if _, err := compare.Objects(dcim.Specs(), []compare.Result{r}); err != nil {
				t.Errorf("Objects: %v", err)
			}
		})
	}
}

func TestCompareLinkedRefuses(t *testing.T) {
	t.Parallel()
	r640 := deviceType("Dell", "R640", "dell-r640", nil)
	for _, tt := range []struct {
		name string
		def  compare.Definition
		want string
	}{
		{"linked, unclaimed", func() compare.Definition { d := r640; d.Linked = 3; return d }(), "though no link claims its object"},
		{"primary, unclaimed", func() compare.Definition { d := r640; d.Primary = true; return d }(), "though no link claims its object"},
		{"a negative ID", linked(r640, -3, true), "linked to the NetBox ID -3"},
	} {
		if _, err := compare.Compare(dcim.Specs(), []compare.Definition{tt.def}, linkedNetBox()); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want an error saying %q", tt.name, err, tt.want)
		}
	}
}

func TestMatchedLinked(t *testing.T) {
	t.Parallel()
	defs := []compare.Definition{
		// Renamed: matched by its link, not its identity.
		linked(deviceType("Dell", "R650", "dell-r650", nil), 3, true),
		// NetBox hasn't #9.
		linked(deviceType("Dell", "R700", "dell-r700", nil), 9, true),
	}
	got, err := compare.Matched(dcim.Specs(), defs, linkedNetBox(), "dcim.devicetype")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff([]int64{3}, got); diff != "" {
		t.Errorf("Matched (-want +got):\n%s", diff)
	}
}

func TestObjectsLinked(t *testing.T) {
	t.Parallel()
	specs := dcim.Specs()
	observed := linkedNetBox()
	tall := deviceType("Dell", "R640", "dell-r640", map[string]model.Value{"u_height": model.NewDecimal(2, 0)})
	shallow := other(deviceType("Dell", "R640", "dell-r640", map[string]model.Value{"is_full_depth": model.Boolean(false)}))

	// lib's, followed, is taller than NetBox's; other's, beside it, isn't
	// full depth: only what the primary manages differs.
	o := objectsOf(t, []compare.Definition{linked(tall, 3, true), linked(shallow, 3, false)}, observed)[0]
	if o.Outcome != compare.Linked || o.NetBoxID != 3 || !o.Claimed || o.Primary() != 0 || o.Differences != 1 || o.InStep() || o.OwnRows() {
		t.Errorf("object = %s #%d, claimed %v, primary %d, %d differences, own rows %v", o.Outcome, o.NetBoxID, o.Claimed, o.Primary(), o.Differences, o.OwnRows())
	}
	// Each definition's own comparison counts its own differences.
	if diff := cmp.Diff([]string{"library linked 1", "other linked 1", "#3"}, columnsOf(o)); diff != "" {
		t.Errorf("columns (-want +got):\n%s", diff)
	}
	flags := map[string][2]bool{}
	for _, row := range o.Rows {
		flags[row.Path.String()] = [2]bool{row.Differs, row.Managed}
	}
	for path, want := range map[string][2]bool{
		"u_height":      {true, true},
		"is_full_depth": {false, false},
		"model":         {false, true},
	} {
		if flags[path] != want {
			t.Errorf("row %s: differs, managed = %v, want %v", path, flags[path], want)
		}
	}

	// The primary second, in step with NetBox, though other's differs.
	o = objectsOf(t, []compare.Definition{linked(shallow, 3, false), linked(deviceType("Dell", "R640", "dell-r640", nil), 3, true)}, observed)[0]
	if o.Outcome != compare.Linked || o.Primary() != 1 || o.Differences != 0 || !o.InStep() {
		t.Errorf("object = %s, primary %d, %d differences", o.Outcome, o.Primary(), o.Differences)
	}

	// No primary among them: nothing is managed, so it is in step, though
	// its rows still say where they differ.
	o = objectsOf(t, []compare.Definition{linked(tall, 3, false)}, observed)[0]
	if o.Outcome != compare.Linked || o.Primary() != -1 || o.Differences != 0 || !o.InStep() || o.OwnRows() {
		t.Errorf("object without a primary = %s, primary %d, %d differences, own rows %v", o.Outcome, o.Primary(), o.Differences, o.OwnRows())
	}
	for _, row := range o.Rows {
		if row.Managed {
			t.Errorf("row %s is managed", row.Path)
		}
		if row.Path.String() == "u_height" && !row.Differs {
			t.Error("u_height doesn't differ")
		}
	}

	// Missing: no NetBox column, and nothing to differ from; a definition
	// defining it twice doesn't make it a conflict.
	o = objectsOf(t, []compare.Definition{linked(tall, 9, true), linked(tall, 9, false)}, observed)[0]
	if o.Outcome != compare.Missing || o.NetBoxID != 9 || o.HasNetBoxColumn() || o.Differences != 0 || len(o.DuplicatedIn) != 1 {
		t.Errorf("missing object = %s #%d, NetBox's column %v, %d differences, duplicated in %v", o.Outcome, o.NetBoxID, o.HasNetBoxColumn(), o.Differences, o.DuplicatedIn)
	}

	// A definition beside the primary that collides with another object
	// doesn't make it a conflict: a plan never writes its values. Nor does
	// one where nothing is primary, such as a link that follows NetBox.
	collides := other(deviceType("Dell", "R640", "dell-r650", nil))
	o = objectsOf(t, []compare.Definition{linked(deviceType("Dell", "R640", "dell-r640", nil), 3, true), linked(collides, 3, false)}, observed)[0]
	if o.Outcome != compare.Linked || !o.InStep() || o.Definitions[1].Outcome != compare.Conflict {
		t.Errorf("object with a colliding definition beside its primary = %s, its column %s", o.Outcome, o.Definitions[1].Outcome)
	}
	o = objectsOf(t, []compare.Definition{linked(collides, 3, false)}, observed)[0]
	if o.Outcome != compare.Linked || !o.InStep() {
		t.Errorf("object with a colliding definition and no primary = %s", o.Outcome)
	}
	// The primary colliding does.
	o = objectsOf(t, []compare.Definition{linked(collides, 3, true)}, observed)[0]
	if o.Outcome != compare.Conflict {
		t.Errorf("object whose primary collides = %s", o.Outcome)
	}

	// Another source defining it twice doesn't make it a conflict, nor any
	// with no primary; the primary's own source defining it twice does.
	r640 := deviceType("Dell", "R640", "dell-r640", nil)
	o = objectsOf(t, []compare.Definition{linked(r640, 3, true), linked(other(r640), 3, false), linked(other(r640), 3, false)}, observed)[0]
	if o.Outcome != compare.Linked || len(o.DuplicatedIn) != 1 || o.DuplicateDecides() {
		t.Errorf("object another source defines twice = %s, duplicated in %v", o.Outcome, o.DuplicatedIn)
	}
	o = objectsOf(t, []compare.Definition{linked(other(r640), 3, false), linked(other(r640), 3, false)}, observed)[0]
	if o.Outcome != compare.Linked {
		t.Errorf("object defined twice, with no primary = %s", o.Outcome)
	}
	o = objectsOf(t, []compare.Definition{linked(r640, 3, true), linked(r640, 3, false)}, observed)[0]
	if o.Outcome != compare.Conflict || !o.DuplicateDecides() {
		t.Errorf("object its primary's source defines twice = %s", o.Outcome)
	}

	// Of one definition, the primary: its own rows.
	o = objectsOf(t, []compare.Definition{linked(tall, 3, true)}, observed)[0]
	if !o.OwnRows() || o.Differences != 1 {
		t.Errorf("object of its primary alone: own rows %v, %d differences", o.OwnRows(), o.Differences)
	}

	// Two primaries, results linked to different objects, or some linked
	// and some not, are refused.
	results := func(defs ...compare.Definition) []compare.Result { return run(t, defs, observed) }
	for _, tt := range []struct {
		name    string
		results []compare.Result
		want    string
	}{
		{"two primaries", results(linked(tall, 3, true), linked(shallow, 3, true)), "two primary definitions"},
		{"different objects", results(linked(tall, 3, true), linked(shallow, 4, false)), "different NetBox objects"},
		{"some linked", results(linked(tall, 3, true), linked(deviceType("Dell", "R640", "dell-r640", nil), 0, false)), "weren't all compared as one link's object"},
		{"some claimed", results(deviceType("Dell", "R640", "dell-r640", nil), linked(shallow, 0, false)), "weren't all compared as one link's object"},
	} {
		if _, err := compare.Objects(specs, tt.results); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want an error saying %q", tt.name, err, tt.want)
		}
	}
	// A missing result beside one NetBox has can't be made from one reading
	// of NetBox.
	missing := run(t, []compare.Definition{linked(tall, 9, true)}, observed)[0]
	present := run(t, []compare.Definition{linked(shallow, 9, false)}, append(slices.Clone(observed), nbDeviceType(9, 1, "Dell", "R640x", "dell-r640x", nil)))[0]
	if _, err := compare.Objects(specs, []compare.Result{missing, present}); err == nil || !strings.Contains(err.Error(), "disagree on whether NetBox has #9") {
		t.Errorf("missing beside present: %v", err)
	}
}

func TestObjectsLinkedClash(t *testing.T) {
	t.Parallel()
	// Two objects compared with #3: the R640, which the link follows, and
	// another source's old name for it, whose slug is #3's. They don't
	// clash: one NetBox object would hold either.
	defs := []compare.Definition{
		linked(deviceType("Dell", "R640 Gen14", "dell-r640", nil), 3, true),
		other(linked(deviceType("Dell", "R640", "dell-r640", nil), 3, false)),
	}
	for _, o := range objectsOf(t, defs, linkedNetBox()) {
		if len(o.Clashes) > 0 || o.Outcome != compare.Linked {
			t.Errorf("%s: %s, clashes %v", describe(o), o.Outcome, clashesOf(o))
		}
	}
	// The primary renaming #3's slug to one another object compared would
	// give NetBox clashes with it; a definition beside a primary doesn't.
	defs = []compare.Definition{
		linked(deviceType("Dell", "R640", "dell-new", nil), 3, true),
		deviceType("Dell", "R700", "dell-new", nil),
		other(linked(deviceType("Dell", "R650", "dell-other", nil), 4, true)),
		linked(deviceType("Dell", "R650", "dell-other2", nil), 4, false),
		deviceType("Dell", "R800", "dell-other2", nil),
	}
	got := map[string]compare.Outcome{}
	for _, o := range objectsOf(t, defs, linkedNetBox()) {
		got[describe(o)] = o.Outcome
	}
	want := map[string]compare.Outcome{"R640": compare.Conflict, "R700": compare.Conflict, "R650": compare.Linked, "R800": compare.Absent}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("outcomes (-want +got):\n%s", diff)
	}
	// A missing object holds nothing NetBox holds now: created again, it
	// would clash with another object's slug, and stays missing itself.
	defs = []compare.Definition{
		linked(deviceType("Dell", "R640", "dell-new", nil), 9, true),
		deviceType("Dell", "R700", "dell-new", nil),
	}
	got = map[string]compare.Outcome{}
	for _, o := range objectsOf(t, defs, linkedNetBox()) {
		got[describe(o)] = o.Outcome
	}
	if diff := cmp.Diff(map[string]compare.Outcome{"R640": compare.Missing, "R700": compare.Conflict}, got); diff != "" {
		t.Errorf("outcomes beside a missing object (-want +got):\n%s", diff)
	}
}

// describe names a device type object by its model.
func describe(o compare.Object) string {
	m, _ := o.Identity["model"].(model.String)
	return string(m)
}
