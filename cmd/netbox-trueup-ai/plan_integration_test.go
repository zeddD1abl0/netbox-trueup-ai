//go:build integration

package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// planTarget is what one half of TestPlanAppliedInNetBox names its own: its
// manufacturers, prefix Co, which NetBox has, and prefix New, which it
// hasn't, its models' code, and the branch it plans in, or "" for main.
type planTarget struct {
	prefix, code, branch string
}

func (p planTarget) slug() string { return strings.ToLower(strings.ReplaceAll(p.prefix, " ", "-")) }

// files are the target's device types: CODE-1 of Co, which NetBox has with
// another height and its front port mapping another rear position; CODE-2
// of Co, which NetBox hasn't when it is imported, and then has, by hand, at
// another height and without its interface; and CODE-3 of New, which a plan
// creates with New.
func (p planTarget) files() map[string]string {
	co, made := p.prefix+" Co", p.prefix+" New"
	return map[string]string{
		"device-types/" + co + "/" + p.code + "-1.yaml": "---\nmanufacturer: " + co + "\nmodel: " + p.code + "-1\nslug: " + p.slug() + "-co-1\n" +
			"u_height: 1\nis_full_depth: false\n" +
			"front-ports:\n  - name: FP1\n    type: 8p8c\n    positions: 1\n" +
			"rear-ports:\n  - name: RP1\n    type: 8p8c\n    positions: 1\n" +
			"port-mappings:\n  - front_port: FP1\n    front_port_position: 1\n    rear_port: RP1\n    rear_port_position: 1\n",
		"device-types/" + co + "/" + p.code + "-2.yaml": "---\nmanufacturer: " + co + "\nmodel: " + p.code + "-2\nslug: " + p.slug() + "-co-2\n" +
			"u_height: 1\nis_full_depth: false\n" +
			"interfaces:\n  - name: eth0\n    type: 1000base-t\n",
		"device-types/" + made + "/" + p.code + "-3.yaml": "---\nmanufacturer: " + made + "\nmodel: " + p.code + "-3\nslug: " + p.slug() + "-new-3\n" +
			"u_height: 2\nis_full_depth: true\ncomments: \"Made by a <plan> & applied\"\n" +
			"console-ports:\n  - name: Console\n    type: rj-45\n" +
			"interfaces:\n  - name: eth0\n    type: 1000base-t\n    mgmt_only: true\n  - name: eth1\n    type: 10gbase-x-sfpp\n" +
			"front-ports:\n  - name: FP1\n    type: lc\n    positions: 1\n  - name: FP2\n    type: lc\n    positions: 1\n" +
			"rear-ports:\n  - name: RP1\n    type: lc\n    positions: 2\n" +
			"port-mappings:\n  - front_port: FP1\n    front_port_position: 1\n    rear_port: RP1\n    rear_port_position: 1\n" +
			"  - front_port: FP2\n    front_port_position: 1\n    rear_port: RP1\n    rear_port_position: 2\n",
	}
}

// TestPlanAppliedInNetBox plans, in main and on netbox-branching in a
// branch, for a device type that differs, its front port's mapping among
// what does; a request whose object NetBox has since; and a request whose
// manufacturer NetBox hasn't got. apply applies each plan: then compare
// finds every object in step, and planning again plans nothing. In the
// branch, main is untouched, sees what the branch alone holds as requested,
// and gets its requests back when the branch's run is abandoned.
func TestPlanAppliedInNetBox(t *testing.T) {
	t.Parallel()
	t.Run("main", func(t *testing.T) {
		t.Parallel()
		testPlanApplied(t, planTarget{prefix: "Plan Main", code: "PM"})
	})
	t.Run("branch", func(t *testing.T) {
		if nb.Profile != netboxtest.Branching {
			t.Skip("netbox-branching is in the branching profile alone")
		}
		t.Parallel()
		testPlanApplied(t, planTarget{prefix: "Plan Branch", code: "PB", branch: "cmd-plan"})
	})
}

func testPlanApplied(t *testing.T, target planTarget) {
	ctx := t.Context()
	repo, pool, _ := libraryRepo(t, target.files())
	env := parityEnv(t, repo, false)
	configure := trust(pool)
	fetched(t, pool, env)
	co, made := target.prefix+" Co", target.prefix+" New"

	var mfr, first, rear struct{ ID int64 }
	if err := nb.Post(ctx, "/api/dcim/manufacturers/", map[string]any{"name": co, "slug": target.slug() + "-co"}, &mfr); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/dcim/device-types/", map[string]any{
		"manufacturer": mfr.ID, "model": target.code + "-1", "slug": target.slug() + "-co-1", "u_height": 2, "is_full_depth": false,
	}, &first); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/dcim/rear-port-templates/", map[string]any{
		"device_type": first.ID, "name": "RP1", "type": "8p8c", "positions": 2,
	}, &rear); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/dcim/front-port-templates/", map[string]any{
		"device_type": first.ID, "name": "FP1", "type": "8p8c", "positions": 1,
		"rear_ports": []any{map[string]any{"position": 1, "rear_port": rear.ID, "rear_port_position": 2}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	// Co and CODE-1 linked, CODE-2 requested; and CODE-3 requested, with
	// New compared but not imported.
	runLinks(t, configure, env, exitOK, "import", "--manufacturer", co)
	runLinks(t, configure, env, exitOK, "import", "--model", target.code+"-3")

	planEnv, planArgs := env, []string{"plan"}
	post := nb.Post
	if target.branch != "" {
		b, err := nb.CreateBranch(ctx, target.branch, "TrueUp's plan tests")
		if err != nil {
			t.Fatal(err)
		}
		post = nb.InBranch(b).Post
		planEnv = append(slices.Clone(env), "TRUEUP_NETBOX_BRANCHING=true")
		planArgs = append(planArgs, "--branch", target.branch)
		// Main is protected.
		if r := runCLIApp(t, nil, configure, planEnv, "plan"); r.code != exitUsage || !strings.Contains(r.stderr, "main is protected") {
			t.Errorf("plan in main: exit code %d\nstderr: %s", r.code, r.stderr)
		}
	}
	// CODE-2 made by hand, in the target alone.
	if err := post(ctx, "/api/dcim/device-types/", map[string]any{
		"manufacturer": mfr.ID, "model": target.code + "-2", "slug": target.slug() + "-co-2", "u_height": 2, "is_full_depth": false,
	}, nil); err != nil {
		t.Fatal(err)
	}

	out := runPlanJSON(t, configure, planEnv, exitOK, append(planArgs, "--change", "CHG-"+target.code)...)
	objects := planObjects(out.Plan)
	for i, o := range objects {
		// Leave out the IDs and operations, which NetBox chooses and
		// the plan orders.
		objects[i], _, _ = strings.Cut(o, " #")
		objects[i], _, _ = strings.Cut(objects[i], " [")
	}
	slices.Sort(objects)
	if diff := cmp.Diff([]string{
		"create dcim.devicetype " + made + " / " + target.code + "-3",
		"create dcim.manufacturer " + made,
		"in_step dcim.manufacturer " + co,
		"link dcim.devicetype " + co + " / " + target.code + "-2",
		"update dcim.devicetype " + co + " / " + target.code + "-1",
	}, objects); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}

	applied := runApplyJSON(t, configure, planEnv, exitOK, "apply", strconv.FormatInt(*out.Plan.ID, 10))
	if applied.Plan.State != store.PlanApplied || applied.Counts[store.OpSucceeded] != len(out.Plan.Operations) {
		t.Errorf("apply = %+v", applied)
	}
	if target.branch == "" {
		// NetBox's changelog names the plan and who applied it.
		var changes struct {
			Results []struct {
				Message string `json:"message"`
			} `json:"results"`
		}
		if err := nb.Get(ctx, "/api/core/object-changes/", map[string][]string{
			"changed_object_type": {"dcim.devicetype"}, "changed_object_id": {strconv.FormatInt(first.ID, 10)},
		}, &changes); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("TrueUp plan %d by %s", *out.Plan.ID, applied.Approver)
		if n := len(changes.Results); n == 0 || changes.Results[0].Message != want {
			t.Errorf("changelog of %s-1 = %+v, want its latest to say %q", target.code, changes.Results, want)
		}
	}

	compareArgs := []string{"--manufacturer", co, "--manufacturer", made}
	if target.branch != "" {
		compareArgs = append(compareArgs, "--branch", target.branch)
	}
	got, code := compareJSONRun(t, planEnv, configure, compareArgs...)
	if diff := cmp.Diff([]string{
		"linked " + co + ": in step", "linked " + made + ": in step",
		"linked " + target.code + "-1: in step", "linked " + target.code + "-2: in step", "linked " + target.code + "-3: in step",
	}, linkedNotInStep(got)); diff != "" || code != exitOK {
		t.Errorf("after applying, compare exits with %d, and finds (-want +got):\n%s", code, diff)
	}
	again := runPlanJSON(t, configure, planEnv, exitOK, planArgs...)
	// The plan applied isn't superseded: it keeps its operations.
	if len(again.Plan.Operations) != 0 || again.Plan.Counts != (planCountsJSON{InStep: 5}) || again.Superseded != nil {
		t.Errorf("planned again: %+v, superseding %v\n%q", again.Plan.Counts, again.Superseded, planOps(again.Plan))
	}
	if target.branch != "" {
		// Main is as it was.
		var main struct {
			UHeight float64 `json:"u_height"`
		}
		if err := nb.Get(ctx, "/api/dcim/device-types/"+strconv.FormatInt(first.ID, 10)+"/", nil, &main); err != nil || main.UHeight != 2 {
			t.Errorf("main's %s-1 is %gU (%v), want 2", target.code, main.UHeight, err)
		}
		// Main sees what only the branch holds as requested, and plans
		// nothing for it.
		unprotected := append(slices.Clone(planEnv), "TRUEUP_NETBOX_PROTECT_MAIN=false")
		inMain := runPlanJSON(t, configure, unprotected, exitOK, "plan", "--manufacturer", made)
		if inMain.Plan.Counts.InBranch != 2 || len(inMain.Plan.Operations) != 0 {
			t.Errorf("planned in main: %+v\n%q", inMain.Plan.Counts, planOps(inMain.Plan))
		}
		// Abandoned, the branch's run gives back its links: CODE-3 is
		// requested again, and New, which nothing requested, unlinked.
		r := runCLIApp(t, nil, configure, planEnv, "run", "abandon", "--branch", target.branch)
		for _, want := range []string{
			"Link #", " to " + made + " / " + target.code + "-3, which only the branch held, was requested again.\n",
			" to " + made + ", which only the branch held, was removed, since nothing requested it.\n",
		} {
			if r.code != exitOK || !strings.Contains(r.stdout, want) {
				t.Errorf("run abandon: exit code %d, printed\n%s\nwant it to hold %q\nstderr: %s", r.code, r.stdout, want, r.stderr)
			}
		}
	}
}

// TestPlanAgainstNetBox plans in the NetBox TestMain started, as a person
// would: a request is planned with the ETags read, and nothing is written.
func TestPlanAgainstNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	target := planTarget{prefix: "Plan Read", code: "PR"}
	repo, pool, _ := libraryRepo(t, target.files())
	env := parityEnv(t, repo, false)
	configure := trust(pool)
	fetched(t, pool, env)
	runLinks(t, configure, env, exitOK, "import", "--model", target.code+"-3")
	out := runPlanJSON(t, configure, env, exitOK, "plan")
	if len(out.Plan.Operations) != 8 || out.Plan.Counts.Create != 2 {
		t.Errorf("plan: %+v\n%q", out.Plan.Counts, planOps(out.Plan))
	}
	// Planning wrote nothing.
	var page struct {
		Count int `json:"count"`
	}
	if err := nb.Get(ctx, "/api/dcim/manufacturers/", map[string][]string{"name": {target.prefix + " New"}}, &page); err != nil || page.Count != 0 {
		t.Errorf("NetBox has %d manufacturers named %s New (%v)", page.Count, target.prefix, err)
	}
	r := runCLIApp(t, nil, configure, env, "run", "show")
	if want := fmt.Sprintf("Plan %d in run %d: main of %s (NetBox ", *out.Plan.ID, out.Run.ID, nb.URL); r.code != exitOK || !strings.HasPrefix(r.stdout, want) {
		t.Errorf("run show: exit code %d, printed\n%s", r.code, r.stdout)
	}
}
