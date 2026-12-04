//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/engine"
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
// manufacturer NetBox hasn't got. A harness applies each plan through the
// client's writes, as step 23's apply will: then compare finds every
// object in step, and planning again plans nothing.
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

	applyPlan(t, env, target.branch, *out.Plan.ID)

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
	if len(again.Plan.Operations) != 0 || again.Plan.Counts != (planCountsJSON{InStep: 5}) || *again.Superseded != *out.Plan.ID {
		t.Errorf("planned again: %+v\n%q", again.Plan.Counts, planOps(again.Plan))
	}
	if target.branch != "" {
		// Main is as it was.
		var main struct {
			UHeight float64 `json:"u_height"`
		}
		if err := nb.Get(ctx, "/api/dcim/device-types/"+strconv.FormatInt(first.ID, 10)+"/", nil, &main); err != nil || main.UHeight != 2 {
			t.Errorf("main's %s-1 is %gU (%v), want 2", target.code, main.UHeight, err)
		}
	}
}

// applyPlan applies a recorded plan as step 23's apply will, for tests: each
// operation in order through the client's writes, in main or the branch
// named, with each placeholder replaced by the ID its create gave, and each
// update sent with its ETag, as read or as the earlier write gave it; then
// the links the plan makes, through the store.
func applyPlan(t *testing.T, env []string, branch string, planID int64) {
	t.Helper()
	ctx := t.Context()
	s := storeOf(t, env)
	p, err := s.Plan(ctx, planID)
	if err != nil {
		t.Fatal(err)
	}
	c, err := netbox.Connect(ctx, netbox.Options{URL: nb.URL, Token: nb.Token, Writes: true, Branching: branch != ""})
	if err != nil {
		t.Fatal(err)
	}
	if branch != "" {
		b, err := c.FindBranch(ctx, branch)
		if err != nil {
			t.Fatal(err)
		}
		if c, err = c.InBranch(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	types := map[string]netbox.ObjectType{}
	for _, typ := range readTypes(false) {
		types[typ.Name] = typ
	}
	written := map[int64]netbox.Written{}
	const message = "TrueUp's plan tests"
	for _, op := range p.Operations {
		if op.Kind == "link" {
			// A link has no body: the store links it below.
			continue
		}
		body := withIDs(t, op.Body, written)
		var w netbox.Written
		switch op.Kind {
		case "create":
			w, err = c.Create(ctx, types[op.ObjectType], netbox.Create{Fields: body, Message: message})
		case "update":
			etag := op.ETag
			if op.ETagFrom != 0 {
				etag = written[op.ETagFrom].ETag
			}
			w, err = c.Update(ctx, types[op.ObjectType], op.NetBoxID, etag, body, message)
		default:
			t.Fatalf("operation %d: kind %q", op.Seq, op.Kind)
		}
		if err != nil {
			t.Fatalf("operation %d, %s %s %s: %v\n%s", op.Seq, op.Kind, op.ObjectType, op.Path, err, body)
		}
		written[op.Seq] = w
	}

	links, err := s.Links(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[int64]store.Link{}
	for _, l := range links {
		byID[l.ID] = l
	}
	var changes []store.LinkChange
	for _, op := range p.Operations {
		switch {
		case op.NewLink != nil:
			changes = append(changes, store.LinkChange{
				Link: store.Link{ObjectType: op.ObjectType, NetBoxID: written[op.Seq].ID, Follows: *op.NewLink, Object: op.Object}, Name: op.Object,
			})
		case op.Kind == "create" && op.Path == "" && op.LinkID != 0:
			l := byID[op.LinkID]
			l.NetBoxID = written[op.Seq].ID
			changes = append(changes, store.LinkChange{Link: l, Name: op.Object})
		case op.Kind == "link":
			l := byID[op.LinkID]
			l.NetBoxID = op.NetBoxID
			changes = append(changes, store.LinkChange{Link: l, Name: op.Object})
		}
	}
	run := store.LinkRun{NetBoxURL: nb.URL}
	for _, src := range p.Sources {
		run.Loads = append(run.Loads, src.SourceLoad)
	}
	if _, err := s.ChangeLinks(ctx, testBy, run, func([]store.Link) ([]store.LinkChange, error) { return changes, nil }); err != nil {
		t.Fatal(err)
	}
}

// storeOf opens the database env names, until the test ends.
func storeOf(t *testing.T, env []string) store.Store {
	t.Helper()
	var databaseURL string
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "TRUEUP_DATABASE_URL="); ok {
			databaseURL = v
		}
	}
	s, _, err := engine.Open(t.Context(), engine.Config{URL: config.NewSecret(databaseURL), DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// withIDs replaces each placeholder in a body, {"$operation": N}, with the
// ID operation N's create gave.
func withIDs(t *testing.T, body json.RawMessage, written map[int64]netbox.Written) json.RawMessage {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("body %s: %v", body, err)
	}
	var walk func(any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			if n, ok := v["$operation"].(json.Number); ok && len(v) == 1 {
				seq, err := n.Int64()
				w, done := written[seq]
				if err != nil || !done {
					t.Fatalf("placeholder %s names no operation done", n)
				}
				return w.ID
			}
			for k, x := range v {
				v[k] = walk(x)
			}
		case []any:
			for i, x := range v {
				v[i] = walk(x)
			}
		}
		return v
	}
	out, err := json.Marshal(walk(v))
	if err != nil {
		t.Fatal(err)
	}
	return out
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
