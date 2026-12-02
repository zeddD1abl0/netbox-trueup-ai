//go:build integration

package main

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
)

// linkedTestFiles are device types of a manufacturer no other test creates,
// so that what NetBox holds of them is this test's alone.
var linkedTestFiles = map[string]string{
	"device-types/Linked Test Co/LT-1.yaml": "---\nmanufacturer: Linked Test Co\nmodel: LT-1\nslug: linked-test-co-lt-1\nu_height: 1\nis_full_depth: false\n",
	"device-types/Linked Test Co/LT-2.yaml": "---\nmanufacturer: Linked Test Co\nmodel: LT-2\nslug: linked-test-co-lt-2\nu_height: 1\nis_full_depth: false\n",
	"device-types/Linked Test Co/LT-3.yaml": "---\nmanufacturer: Linked Test Co\nmodel: LT-3\nslug: linked-test-co-lt-3\nu_height: 1\nis_full_depth: false\n",
	"device-types/Linked Test Co/LT-4.yaml": "---\nmanufacturer: Linked Test Co\nmodel: LT-4\nslug: linked-test-co-lt-4\nu_height: 1\nis_full_depth: false\n",
}

// TestCompareLinkedInNetBox imports device types into TrueUp from the
// NetBox TestMain started, then changes them in NetBox: compare compares
// each with its linked object, by its ID, whatever NetBox calls it, or
// whichever manufacturer it is of, and finds the one deleted missing; with
// netbox-branching, in a branch alone.
func TestCompareLinkedInNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, pool, _ := libraryRepo(t, linkedTestFiles)
	env := parityEnv(t, repo, false)
	configure := trust(pool)
	fetched(t, pool, env)

	var mfr, other struct{ ID int }
	if err := nb.Post(ctx, "/api/dcim/manufacturers/", map[string]any{"name": "Linked Test Co", "slug": "linked-test-co"}, &mfr); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/dcim/manufacturers/", map[string]any{"name": "Linked Test Other", "slug": "linked-test-other"}, &other); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int{}
	for _, m := range []string{"LT-1", "LT-2", "LT-3", "LT-4"} {
		var dt struct{ ID int }
		if err := nb.Post(ctx, "/api/dcim/device-types/", map[string]any{
			"manufacturer": mfr.ID, "model": m, "slug": "linked-test-co-" + strings.ToLower(m), "u_height": 1, "is_full_depth": false,
		}, &dt); err != nil {
			t.Fatal(err)
		}
		ids[m] = dt.ID
	}
	runLinks(t, configure, env, exitOK, "import", "--manufacturer", "Linked Test Co")
	got, code := compareJSONRun(t, env, configure, "--manufacturer", "Linked Test Co", "--exit-code")
	if diff := cmp.Diff([]string{}, notInStep(got)); diff != "" || code != exitOK {
		t.Errorf("after importing: compare --exit-code exits with %d, and finds (-want +got):\n%s", code, diff)
	}

	// LT-1 renamed, LT-2 moved to a manufacturer no definition names, and
	// so read by its ID, and LT-3 deleted.
	path := func(m string) string { return "/api/dcim/device-types/" + strconv.Itoa(ids[m]) + "/" }
	if err := nb.Patch(ctx, path("LT-1"), map[string]any{"model": "LT-1 (old)"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := nb.Patch(ctx, path("LT-2"), map[string]any{"manufacturer": other.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if err := nb.Delete(ctx, path("LT-3")); err != nil {
		t.Fatal(err)
	}
	if nb.Profile == netboxtest.Branching {
		// LT-4 deleted in a branch alone.
		made, err := nb.CreateBranch(ctx, "cmd-compare-linked", "TrueUp's compare tests")
		if err != nil {
			t.Fatal(err)
		}
		if err := nb.InBranch(made).Delete(ctx, path("LT-4")); err != nil {
			t.Fatal(err)
		}
		inBranch := append(slices.Clone(env), "TRUEUP_NETBOX_BRANCHING=true")
		r := runCLIApp(t, nil, configure, inBranch, "compare", "-o", "json", "--manufacturer", "Linked Test Co", "--branch", "cmd-compare-linked")
		if r.code != exitOK {
			t.Fatalf("compare in the branch: exit code %d\nstderr: %s", r.code, r.stderr)
		}
		if diff := cmp.Diff([]string{
			"linked Linked Test Co: in step", "linked LT-1: model", "linked LT-2: manufacturer", "missing LT-3: in NetBox? no", "missing LT-4: in NetBox? no",
		}, linkedNotInStep(decodeCompare(t, r.stdout))); diff != "" {
			t.Errorf("compare in the branch (-want +got):\n%s", diff)
		}
	}
	got, code = compareJSONRun(t, env, configure, "--manufacturer", "Linked Test Co", "--exit-code")
	if diff := cmp.Diff([]string{
		"linked Linked Test Co: in step", "linked LT-1: model", "linked LT-2: manufacturer", "missing LT-3: in NetBox? no", "linked LT-4: in step",
	}, linkedNotInStep(got)); diff != "" || code != exitNotInStep {
		t.Errorf("compare exits with %d, and finds (-want +got):\n%s", code, diff)
	}
	for _, o := range got.Objects {
		if o.name() == "LT-2" && (o.NetBoxID == nil || *o.NetBoxID != ids["LT-2"]) {
			t.Errorf("LT-2 is compared with #%v, want #%d", o.NetBoxID, ids["LT-2"])
		}
	}
	checkRecorded(t, env, got)
}

// linkedNotInStep says of each object its outcome, name, and the rows that
// differ and are managed, or "in step", or for one NetBox hasn't got, so.
func linkedNotInStep(r compareResult) []string {
	var out []string
	for _, o := range r.Objects {
		line := o.Outcome + " " + o.name() + ": "
		var fields []string
		for _, row := range o.Rows {
			if row.Differs && row.Managed {
				fields = append(fields, pathText(row.Path))
			}
		}
		switch {
		case o.Outcome == "missing":
			line += "in NetBox? no"
		case o.InStep:
			line += "in step"
		default:
			line += strings.Join(fields, ", ")
		}
		out = append(out, line)
	}
	return out
}
