package compare_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
)

// fuzzMissingID is an ID that no NetBox object fuzzing makes has.
const fuzzMissingID = 999

// linkedOracle works out the plain way how a definition compares with
// NetBox's object id, of its type, by its ID: every other object that one
// of the type's rules, its identity included, matches is a collision, but
// a derived value counts only where NetBox hasn't got the object, as
// creating it again would write it. Where NetBox hasn't, it is missing;
// otherwise a conflict where anything collides, or a reference is
// ambiguous, and linked where nothing does.
func linkedOracle(d compare.Definition, observed []compare.Observed, id int64) expected {
	text := func(v model.Value) string { s, _ := v.(model.String); return string(s) }
	trim := func(v model.Value) string { return strings.TrimSpace(text(v)) }
	str := func(o compare.Observed, name string) string { return text(o.Object.Fields[name]) }
	makerOf := func(o compare.Observed) int64 {
		ref, _ := o.Object.Fields["manufacturer"].(model.Reference)
		return ref.ID
	}
	present := slices.ContainsFunc(observed, func(o compare.Observed) bool { return o.ID == id && o.Object.Type == d.Object.Type })
	collide := map[int64]bool{}
	ambiguous := false
	if d.Object.Type == "dcim.manufacturer" {
		slug, hasSlug := d.Object.Fields["slug"]
		derived := slices.Contains(d.Derived, "slug")
		for _, o := range observed {
			if o.Object.Type != "dcim.manufacturer" || o.ID == id {
				continue
			}
			if str(o, "name") == trim(d.Object.Fields["name"]) || hasSlug && (!derived || !present) && str(o, "slug") == trim(slug) {
				collide[o.ID] = true
			}
		}
	} else {
		ref, _ := d.Object.Fields["manufacturer"].(model.Reference)
		var makers []int64
		for _, o := range observed {
			if o.Object.Type == "dcim.manufacturer" && str(o, "name") == text(ref.Key["name"]) {
				makers = append(makers, o.ID)
			}
		}
		ambiguous = len(makers) > 1
		for _, o := range observed {
			if o.Object.Type == "dcim.devicetype" && o.ID != id && slices.Contains(makers, makerOf(o)) &&
				(str(o, "model") == trim(d.Object.Fields["model"]) || str(o, "slug") == trim(d.Object.Fields["slug"])) {
				collide[o.ID] = true
			}
		}
	}
	e := expected{match: id}
	for c := range collide {
		e.collisions = append(e.collisions, c)
	}
	slices.Sort(e.collisions)
	switch {
	case !present:
		e.outcome = compare.Missing
	case len(e.collisions) > 0 || ambiguous:
		e.outcome = compare.Conflict
	default:
		e.outcome = compare.Linked
	}
	return e
}

// checkLinked checks each definition, linked to each of NetBox's objects of
// its type and to one NetBox hasn't got, against linkedOracle, with its
// children as childOracle compares them with the linked object; that it
// never collides with that object; that cut down to its unique values, it
// gets the same, but for children NetBox holds twice; and that linked to
// what its identity matches, it compares as matching it, but for its
// outcome.
func checkLinked(t *testing.T, defs []compare.Definition, observed []compare.Observed) {
	t.Helper()
	specs := dcim.Specs()
	// NetBox's objects that stand on their own, without their children, as
	// compare's default scope first matches unique values with them.
	var standalone []compare.Observed
	for _, o := range observed {
		if s := model.SpecOf(specs, o.Object.Type); s != nil && len(s.Identity) > 0 {
			standalone = append(standalone, o)
		}
	}
	for i, d := range defs {
		ids := []int64{fuzzMissingID}
		for _, o := range observed {
			if o.Object.Type == d.Object.Type {
				ids = append(ids, o.ID)
			}
		}
		for _, id := range ids {
			r := run(t, []compare.Definition{linked(d, id, true)}, observed)[0]
			want := linkedOracle(d, observed, id)
			var kids expectedChildren
			if want.outcome != compare.Missing {
				if kids = childOracle(d, observed, id); len(kids.twice) > 0 {
					want.outcome = compare.Conflict
				}
			}
			if r.Outcome != want.outcome || r.NetBoxID != id || !r.Linked || !r.Claimed || !r.Primary {
				t.Fatalf("definition %d (%v) linked to #%d: %s matching #%d, want %s", i, d.Object.Fields, id, r.Outcome, r.NetBoxID, want.outcome)
			}
			if columns := 1 + boolInt(want.outcome != compare.Missing); len(r.Columns) != columns {
				t.Fatalf("definition %d linked to #%d has %d columns, want %d", i, id, len(r.Columns), columns)
			}
			var got, gotTwice []int64
			for _, c := range r.Collisions {
				if len(c.Path) > 0 {
					gotTwice = append(gotTwice, c.ID)
					continue
				}
				if c.ID == id {
					t.Fatalf("definition %d collides with the object it is linked to, #%d", i, id)
				}
				got = append(got, c.ID)
			}
			slices.Sort(got)
			if !slices.Equal(slices.Compact(got), want.collisions) {
				t.Fatalf("definition %d linked to #%d collides with %v, want %v", i, id, got, want.collisions)
			}
			slices.Sort(gotTwice)
			if !slices.Equal(gotTwice, kids.twice) {
				t.Fatalf("definition %d linked to #%d: NetBox's children %v share keys, want %v", i, id, gotTwice, kids.twice)
			}
			var differ, onlyNetBox []string
			for _, row := range r.Rows {
				switch {
				case len(row.Path) < 2 || !row.Differs:
				case row.Managed:
					differ = append(differ, row.Path.String())
				default:
					onlyNetBox = append(onlyNetBox, row.Path.String())
				}
			}
			slices.Sort(differ)
			slices.Sort(onlyNetBox)
			if want.outcome != compare.Missing && (!slices.Equal(differ, kids.differ) || !slices.Equal(onlyNetBox, kids.onlyNetBox)) {
				t.Fatalf("definition %d linked to #%d: its children differ in %q and NetBox alone has %q; want %q and %q",
					i, id, differ, onlyNetBox, kids.differ, kids.onlyNetBox)
			}
			checkRows(t, r)

			// Cut down to its unique values, as compare's default scope
			// matches a definition first.
			unique, err := compare.UniqueValues(specs, d.Definition)
			if err != nil {
				t.Fatalf("definition %d's unique values: %v", i, err)
			}
			c := run(t, []compare.Definition{linked(compare.Definition{Source: d.Source, Definition: unique}, id, true)}, standalone)[0]
			if wantCut := linkedOracle(d, observed, id); c.Outcome != wantCut.outcome || c.NetBoxID != id {
				t.Fatalf("definition %d cut down, linked to #%d: %s matching #%d, want %s", i, id, c.Outcome, c.NetBoxID, wantCut.outcome)
			}
			if a, b := collisionsText(ownCollisions(c)), collisionsText(ownCollisions(r)); !slices.Equal(a, b) {
				t.Fatalf("definition %d cut down, linked to #%d, collides with %q, the whole with %q", i, id, a, b)
			}
		}

		// Linked to what its identity matches, it is compared as matching
		// it: the same rows and collisions, linked rather than a candidate.
		alone := run(t, []compare.Definition{d}, observed)[0]
		if alone.NetBoxID == 0 {
			continue
		}
		byID := run(t, []compare.Definition{linked(d, alone.NetBoxID, true)}, observed)[0]
		if alone.Outcome == compare.Candidate {
			alone.Outcome = compare.Linked
		}
		a, _ := json.Marshal(alone)
		b, _ := json.Marshal(byID)
		if string(a) != string(b) {
			t.Fatalf("definition %d linked to #%d, which its identity matches:\n%s\nwant as matched:\n%s", i, alone.NetBoxID, b, a)
		}
	}
}

// ownCollisions returns a result's collisions with objects that stand on
// their own, not children.
func ownCollisions(r compare.Result) []compare.Collision {
	return slices.DeleteFunc(slices.Clone(r.Collisions), func(c compare.Collision) bool { return len(c.Path) > 0 })
}

// checkLinkedObjects links each object the definitions define to an object
// NetBox has, its identity's match where it has one, or to one it hasn't
// got, following its first definition, its last, or none, and checks what
// Objects makes of them: one link's object, compared by its ID, missing
// where NetBox hasn't got it, and otherwise a conflict where its primary
// is, its primary's source defines it twice, or it clashes, and linked; managed only where the primary manages
// a row, which differs where the primary's cell and NetBox's do, or with no
// primary, where any two do; and its differences those rows.
func checkLinkedObjects(t *testing.T, defs []compare.Definition, observed []compare.Observed, results []compare.Result) {
	t.Helper()
	specs := dcim.Specs()
	groups, err := compare.Group(specs, defs)
	if err != nil {
		t.Fatal(err)
	}
	claimed := slices.Clone(defs)
	ids := make([]int64, len(groups))
	primaries := make([]int, len(groups))
	for g, of := range groups {
		ids[g] = results[of[0]].NetBoxID
		for _, o := range observed {
			if ids[g] == 0 && o.Object.Type == defs[of[0]].Object.Type {
				ids[g] = o.ID
			}
		}
		if ids[g] == 0 {
			ids[g] = fuzzMissingID
		}
		primaries[g] = []int{0, len(of) - 1, -1}[g%3]
		for c, i := range of {
			claimed[i] = linked(defs[i], ids[g], c == primaries[g])
		}
	}
	linkedResults := run(t, claimed, observed)
	objects, err := compare.Objects(specs, linkedResults)
	if err != nil {
		t.Fatalf("Objects of linked objects: %v", err)
	}
	if len(objects) != len(groups) {
		t.Fatalf("%d linked objects, want %d", len(objects), len(groups))
	}
	for g, o := range objects {
		of, p := groups[g], primaries[g]
		present := slices.ContainsFunc(observed, func(x compare.Observed) bool { return x.ID == ids[g] && x.Object.Type == o.Type })
		want := compare.Linked
		switch {
		case !present:
			want = compare.Missing
		case len(o.Clashes) > 0 || p >= 0 && (linkedResults[of[p]].Outcome == compare.Conflict || slices.Contains(o.DuplicatedIn, defs[of[p]].Source)):
			want = compare.Conflict
		}
		if o.Outcome != want || o.NetBoxID != ids[g] || !o.Claimed || o.Primary() != p || o.HasNetBoxColumn() != present {
			t.Fatalf("linked object %d: %s #%d, claimed %v, primary %d, NetBox's column %v; want %s #%d, primary %d",
				g, o.Outcome, o.NetBoxID, o.Claimed, o.Primary(), o.HasNetBoxColumn(), want, ids[g], p)
		}
		// The primary's own rows, by path.
		own := map[string]compare.Row{}
		if p >= 0 {
			for _, row := range linkedResults[of[p]].Rows {
				own[row.Path.String()] = row
			}
		}
		differences := 0
		for _, row := range o.Rows {
			mine, ok := own[row.Path.String()]
			wantManaged := p >= 0 && ok && mine.Managed
			var wantDiffers bool
			switch {
			case p < 0:
				wantDiffers = anyTwoDiffer(row.Cells)
			case present:
				wantDiffers = anyTwoDiffer([]model.Value{row.Cells[p], row.Cells[len(of)]})
			}
			if row.Managed != wantManaged || row.Differs != wantDiffers {
				t.Fatalf("linked object %d's row %s: managed %v, differs %v; want %v, %v", g, row.Path, row.Managed, row.Differs, wantManaged, wantDiffers)
			}
			if row.Managed && row.Differs {
				differences++
			}
		}
		if o.Differences != differences || o.InStep() != (want == compare.Linked && differences == 0) {
			t.Fatalf("linked object %d counts %d differences, in step %v; its rows give %d", g, o.Differences, o.InStep(), differences)
		}
		if p >= 0 && len(of) == 1 {
			a, _ := json.Marshal(compare.Result{Rows: o.Rows})
			b, _ := json.Marshal(compare.Result{Rows: linkedResults[of[0]].Rows})
			if !o.OwnRows() || string(a) != string(b) {
				t.Fatalf("linked object %d of its primary alone has other rows than its comparison", g)
			}
		}
	}
}

// anyTwoDiffer reports whether two of the values that are set differ.
func anyTwoDiffer(cells []model.Value) bool {
	var first model.Value
	for _, v := range cells {
		switch {
		case v == nil:
		case first == nil:
			first = v
		case !model.Equal(first, v):
			return true
		}
	}
	return false
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
