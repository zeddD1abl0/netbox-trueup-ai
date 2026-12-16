package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/engine"
)

// runPlanJSON runs a command with JSON output, checks its exit code, and
// decodes what it prints, as plan and run show print it.
func runPlanJSON(t *testing.T, configure func(*app), env []string, code int, args ...string) planResultJSON {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, append(args, "-o", "json")...)
	if r.code != code {
		t.Fatalf("%v: exit code = %d, want %d\nstdout: %s\nstderr: %s", args, r.code, code, r.stdout, r.stderr)
	}
	var out planResultJSON
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("%v: output isn't JSON: %v\n%s", args, err, r.stdout)
	}
	return out
}

// storedRuns returns the runs the database records, with their plans.
func storedRuns(t *testing.T, dataDir string) []store.Run {
	t.Helper()
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	runs, err := s.Runs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return runs
}

// storedPlan returns a plan as the database records it, and the files of
// the source lib's snapshot, by path, with their digests.
func storedPlan(t *testing.T, dataDir string, id int64) (store.Plan, map[string]string) {
	t.Helper()
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	p, err := s.Plan(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(t.Context(), "lib")
	if err != nil {
		t.Fatal(err)
	}
	digests := map[string]string{}
	for _, f := range snap.Files {
		digests[f.Path] = f.Digest
	}
	return p, digests
}

// storedFiles gives a plan's files as "SOURCE PATH", checking each digest is
// the snapshot's.
func storedFiles(t *testing.T, p store.Plan, digests map[string]string) []string {
	t.Helper()
	var out []string
	for _, f := range p.Files {
		if f.Digest != digests[f.Path] {
			t.Errorf("plan %d records %s with the digest %q, not the snapshot's %q", p.ID, f.Path, f.Digest, digests[f.Path])
		}
		out = append(out, f.Source+" "+f.Path)
	}
	return out
}

// runsText gives each run as "RUN STATE TARGET: PLAN STATE CHANGE, ...".
func runsText(runs []store.Run) []string {
	var out []string
	for _, r := range runs {
		target := "main"
		if r.BranchSchemaID != "" {
			target = r.BranchName + "/" + r.BranchSchemaID
		}
		var plans []string
		for _, p := range r.Plans {
			plans = append(plans, strings.TrimSpace(fmt.Sprintf("%d %s %s", p.ID, p.State, p.ChangeRef)))
		}
		out = append(out, fmt.Sprintf("%d %s %s: %s", r.ID, r.State, target, strings.Join(plans, ", ")))
	}
	return out
}

// planOps gives each operation of a plan as "SEQ KIND TYPE PATH #ID
// link=ID new_link=FOLLOWS etag=ETAG etag_from=SEQ BODY", leaving out what
// it hasn't got.
func planOps(p planJSON) []string {
	var out []string
	for _, op := range p.Operations {
		s := fmt.Sprintf("%d %s %s %s", op.Seq, op.Kind, op.ObjectType, op.Path)
		if op.NetBoxID != nil {
			s += fmt.Sprintf(" #%d", *op.NetBoxID)
		}
		if op.LinkID != nil {
			s += fmt.Sprintf(" link=%d", *op.LinkID)
		}
		if op.NewLink != nil {
			raw, _ := json.Marshal(op.NewLink)
			s += " new_link=" + string(raw)
		}
		if op.ETag != nil {
			s += " etag=" + *op.ETag
		}
		if op.ETagFrom != nil {
			s += fmt.Sprintf(" etag_from=%d", *op.ETagFrom)
		}
		var body bytes.Buffer
		if err := json.Compact(&body, op.Body); err != nil {
			body.Reset()
			body.WriteString("(not JSON: " + string(op.Body) + ")")
		}
		out = append(out, s+" "+body.String())
	}
	return out
}

// planObjects gives each object of a plan as "ACTION TYPE NAME #ID
// [OPERATIONS]", with "prerequisite" and its reasons where it has them.
func planObjects(p planJSON) []string {
	var out []string
	for _, o := range p.Objects {
		s := fmt.Sprintf("%s %s %s", o.Action, o.Type, o.Name)
		if o.NetBoxID != nil {
			s += fmt.Sprintf(" #%d", *o.NetBoxID)
		}
		s += fmt.Sprint(" ", o.Operations)
		if o.Prerequisite {
			s += " prerequisite"
		}
		for _, r := range o.Reasons {
			s += " (" + r.Kind + ": " + r.Message + ")"
		}
		out = append(out, s)
	}
	return out
}

// rawField returns one field of a JSON object, as printed.
func rawField(t *testing.T, stdout, name string) string {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &fields); err != nil {
		t.Fatalf("output isn't a JSON object: %v\n%s", err, stdout)
	}
	return string(fields[name])
}

func TestPlanText(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, _, commit, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	r := runCLIApp(t, nil, configure, env, "plan", "--change", " CHG-1 ")
	want := `Plan 1 in run 1: main of ` + nb.srv.URL + ` (NetBox 4.7.2), change CHG-1
It starts run 1.
Sources: lib ` + commit + `

update   device type Huawei / NE8000-X8 #11  lib device-types/Huawei/NE8000-X8.yaml
           with 1 module bay template created
           u_height  15.5 → 16

1 object to update (2 operations); 3 in step.

Warnings:
  lib: manufacturers "NETGEAR" and "Netgear" would both get the slug "netgear", which NetBox gives to one manufacturer only: create one of them in NetBox with another slug, or spell them alike in the source

Review it again with 'netbox-trueup-ai run show', and apply it with 'netbox-trueup-ai apply 1'.
`
	if diff := cmp.Diff(want, r.stdout); r.code != exitOK || r.stderr != "" || diff != "" {
		t.Errorf("plan: exit code %d, stderr %q (-want +got):\n%s", r.code, r.stderr, diff)
	}
	// run show prints it as plan did, but for what plan did then.
	r = runCLIApp(t, nil, configure, env, "run", "show")
	want = strings.Replace(want, "It starts run 1.\n", "", 1)
	want = strings.Replace(want, "Review it again with 'netbox-trueup-ai run show', and apply it with", "Apply it with", 1)
	if diff := cmp.Diff(want, r.stdout); r.code != exitOK || r.stderr != "" || diff != "" {
		t.Errorf("run show: exit code %d, stderr %q (-want +got):\n%s", r.code, r.stderr, diff)
	}
}

func TestPlanJSON(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, commit, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	r := runCLIApp(t, nil, configure, env, "plan", "--change", "CHG-1", "-o", "json")
	if r.code != exitOK || r.stderr != "" {
		t.Fatalf("plan: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var out planResultJSON
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || !out.Recorded || !out.Started || out.Superseded != nil || len(out.Warnings) != 0 {
		t.Errorf("plan = %+v", out)
	}
	if out.Run == nil || out.Run.ID != 1 || out.Run.State != store.RunOpen || out.Run.NetBox.URL != nb.srv.URL || out.Run.NetBox.Branch != nil ||
		out.Run.StartedAt.IsZero() || out.Run.EndedAt != nil {
		t.Errorf("run = %+v", out.Run)
	}
	p := out.Plan
	if p.ID == nil || *p.ID != 1 || p.State != store.PlanReady || p.Change == nil || *p.Change != "CHG-1" || p.BuiltAt.IsZero() ||
		p.NetBox.URL != nb.srv.URL || p.NetBox.Version != "4.7.2" || p.NetBox.Branch != nil {
		t.Errorf("plan = %+v", p)
	}
	// No source named is every source, and an empty list, as no
	// manufacturer or model named is.
	var raw struct {
		Plan struct {
			Scope map[string]json.RawMessage `json:"scope"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &raw); err != nil {
		t.Fatal(err)
	}
	if p.Scope.Scope != "linked" || string(raw.Plan.Scope["sources"]) != "[]" || string(raw.Plan.Scope["manufacturers"]) != "[]" || string(raw.Plan.Scope["models"]) != "[]" {
		t.Errorf("scope = %s", raw.Plan.Scope)
	}
	if len(p.Sources) != 1 || p.Sources[0].Name != "lib" || p.Sources[0].Version != commit || p.Sources[0].Load.Version != commit {
		t.Errorf("sources = %+v", p.Sources)
	}
	// Its files' problems, as compare gives them.
	if s := p.Sources[0]; s.Files != 3 || s.InvalidFiles != 0 || len(s.Problems) != 1 || s.Problems[0].Severity != "warning" || !strings.Contains(s.Problems[0].Reason, `"NETGEAR" and "Netgear"`) {
		t.Errorf("source files = %+v", s.planSourceFilesJSON)
	}
	if diff := cmp.Diff(planCountsJSON{Update: 1, InStep: 3, Operations: 2}, p.Counts); diff != "" {
		t.Errorf("counts (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{
		"in_step dcim.manufacturer Huawei #2 []",
		"in_step dcim.manufacturer Netgear #1 []",
		"update dcim.devicetype Huawei / NE8000-X8 #11 [1 2]",
		"in_step dcim.devicetype Netgear / GS105 #10 []",
	}, planObjects(p)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	// The ETag NetBox gives the device type, from its last_updated.
	if diff := cmp.Diff([]string{
		`1 update dcim.devicetype  #11 link=3 etag=W/"2026-11-20T10:00:11.000001+00:00" {"u_height":16}`,
		`2 create dcim.modulebaytemplate module_bays["LPU 8"] link=3 {"device_type":11,"name":"LPU 8","position":"8"}`,
	}, planOps(p)); diff != "" {
		t.Errorf("operations (-want +got):\n%s", diff)
	}
	// Each field, as scripts read it.
	for _, want := range []string{
		`{"seq":1,"kind":"update","object_type":"dcim.devicetype","object":{"manufacturer":{"name":"Huawei"},"model":"NE8000-X8"},"path":"","netbox_id":11,"link_id":3,"new_link":null,"etag":"W/\"2026-11-20T10:00:11.000001+00:00\"","etag_from":null,"body":{"u_height":16},"changes":[{"path":"u_height","before":15.5,"after":16}],"source":"lib","file":"device-types/Huawei/NE8000-X8.yaml","result":null,"written_id":null,"request_id":null,"error":null,"started_at":null,"done_at":null}`,
		`"definition":{"source":"lib","path":null,"derived_from":["device-types/Huawei/NE8000-X8.yaml"],"follows":{"kind":"definition","source":"lib","path":"","identity":{"name":"Huawei"}}},"prerequisite":false,"reasons":[],"orphaned":null,"operations":[]}`,
	} {
		if !strings.Contains(compactJSON(t, r.stdout), want) {
			t.Errorf("plan -o json printed\n%s\nwant it to hold\n%s", r.stdout, want)
		}
	}

	// The files of the objects it writes, not those in step.
	stored, digests := storedPlan(t, dataDir, 1)
	if diff := cmp.Diff([]string{"lib device-types/Huawei/NE8000-X8.yaml"}, storedFiles(t, stored, digests)); diff != "" {
		t.Errorf("files (-want +got):\n%s", diff)
	}

	// run show gives the run and the plan as plan gave them.
	shown := runCLIApp(t, nil, configure, env, "run", "show", "-o", "json")
	if shown.code != exitOK {
		t.Fatalf("run show: exit code %d\nstderr: %s", shown.code, shown.stderr)
	}
	for _, field := range []string{"plan", "run"} {
		if diff := cmp.Diff(rawField(t, r.stdout, field), rawField(t, shown.stdout, field)); diff != "" {
			t.Errorf("run show's %s (-plan's +run show's):\n%s", field, diff)
		}
	}
}

func TestPlanSupersedesAndKeepsEachChange(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	runPlanJSON(t, configure, env, exitOK, "plan", "--change", "CHG-1")
	second := runPlanJSON(t, configure, env, exitOK, "plan")
	if !second.Recorded || second.Started || second.Run.ID != 1 || *second.Plan.ID != 2 || second.Superseded == nil || *second.Superseded != 1 ||
		second.Plan.Change != nil {
		t.Errorf("the second plan = %+v", second)
	}
	third := runPlanJSON(t, configure, env, exitOK, "plan", "--change", "https://tickets.example.com/browse/CHG-2?a=1&b=<2>")
	if third.Plan.Change == nil || *third.Plan.Change != "https://tickets.example.com/browse/CHG-2?a=1&b=<2>" {
		t.Errorf("the third plan's change = %v", third.Plan.Change)
	}
	if diff := cmp.Diff([]string{
		"1 open main: 1 superseded CHG-1, 2 superseded, 3 ready https://tickets.example.com/browse/CHG-2?a=1&b=<2>",
	}, runsText(storedRuns(t, dataDir))); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}

	// A superseded plan keeps what it did for each object, not its
	// operations.
	old := runPlanJSON(t, configure, env, exitOK, "run", "show", "--plan", "1")
	if old.Plan.State != store.PlanSuperseded || old.Plan.Operations != nil || len(old.Plan.Objects) != 4 || old.Plan.Change == nil ||
		*old.Plan.Change != "CHG-1" || old.Plan.Counts.Operations != 2 || old.Plan.Objects[2].Operations[1] != 2 {
		t.Errorf("plan 1 = %+v", old.Plan)
	}
	r := runCLIApp(t, nil, configure, env, "run", "show", "1", "--plan", "1")
	if !strings.Contains(r.stdout, "\nIt is superseded, and can't be applied: its operations were deleted.\n") ||
		!strings.Contains(r.stdout, "\nupdate   device type Huawei / NE8000-X8 #11  lib device-types/Huawei/NE8000-X8.yaml\n\n") {
		t.Errorf("run show 1 --plan 1 printed\n%s", r.stdout)
	}

	// Each plan's events carry its own change, and only its own.
	events := func(args ...string) []string {
		var got []string
		for _, e := range auditLog(t, env, args...).Events {
			s := fmt.Sprintf("%s run=%d plan=%d", e.Action, *e.RunID, *e.PlanID)
			if e.ChangeRef != nil {
				s += " change=" + *e.ChangeRef
			}
			got = append(got, s)
		}
		return got
	}
	for _, tt := range []struct {
		args []string
		want []string
	}{
		{[]string{"--change", "CHG-1"}, []string{"run.started run=1 plan=1 change=CHG-1", "plan.built run=1 plan=1 change=CHG-1"}},
		{[]string{"--plan", "2"}, []string{"plan.built run=1 plan=2"}},
		{[]string{"--run", "1", "--action", "plan.built"}, []string{
			"plan.built run=1 plan=1 change=CHG-1", "plan.built run=1 plan=2",
			"plan.built run=1 plan=3 change=https://tickets.example.com/browse/CHG-2?a=1&b=<2>",
		}},
		// Trimmed, as plan trims it.
		{[]string{"--change", " CHG-1\t"}, []string{"run.started run=1 plan=1 change=CHG-1", "plan.built run=1 plan=1 change=CHG-1"}},
		{[]string{"--change", "CHG"}, nil},
		{[]string{"--run", "2"}, nil},
	} {
		if diff := cmp.Diff(tt.want, events(tt.args...)); diff != "" {
			t.Errorf("audit %v (-want +got):\n%s", tt.args, diff)
		}
	}
	r = runCLIApp(t, nil, configure, env, "audit", "--plan", "2")
	if !strings.Contains(r.stdout, "    about NetBox "+nb.srv.URL+", run 1, plan 2\n") || !strings.Contains(r.stdout, "    supersedes: 1\n") {
		t.Errorf("audit --plan 2 printed\n%s", r.stdout)
	}
}

func TestPlanWithNothingToDo(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, commit, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitOK, "import", "--model", "GS105")
	// With no run open, nothing is recorded.
	r := runCLIApp(t, nil, configure, env, "plan")
	want := `Plan of main of ` + nb.srv.URL + ` (NetBox 4.7.2), not recorded: it has no operations, and no run is open
Sources: lib ` + commit + `

Nothing to do; 1 in step.

Warnings:
  lib: manufacturers "NETGEAR" and "Netgear" would both get the slug "netgear", which NetBox gives to one manufacturer only: create one of them in NetBox with another slug, or spell them alike in the source
`
	if diff := cmp.Diff(want, r.stdout); r.code != exitOK || r.stderr != "" || diff != "" {
		t.Errorf("plan: exit code %d, stderr %q (-want +got):\n%s", r.code, r.stderr, diff)
	}
	r = runCLIApp(t, nil, configure, env, "plan", "--change", "CHG-9")
	if want := `Plan of main of ` + nb.srv.URL + ` (NetBox 4.7.2), change CHG-9, not recorded: it has no operations, and no run is open
`; r.code != exitOK || !strings.HasPrefix(r.stdout, want) {
		t.Errorf("plan --change CHG-9: exit code %d, stdout:\n%s\nwant it to start\n%s", r.code, r.stdout, want)
	}
	out := runPlanJSON(t, configure, env, exitOK, "plan")
	if !out.OK || out.Recorded || out.Run != nil || out.Started || out.Plan.ID != nil || out.Plan.State != "unrecorded" || len(out.Plan.Operations) != 0 ||
		out.Plan.Operations == nil {
		t.Errorf("plan = %+v", out)
	}
	if runs := storedRuns(t, dataDir); len(runs) != 0 {
		t.Errorf("runs = %+v", runs)
	}
	if got := auditLog(t, env, "--action", "run.started", "--action", "plan.built").Events; len(got) != 0 {
		t.Errorf("events = %+v", got)
	}

	// With one open, it is, and supersedes the run's plan.
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	runPlanJSON(t, configure, env, exitOK, "plan")
	out = runPlanJSON(t, configure, env, exitOK, "plan", "--model", "GS105")
	if !out.Recorded || out.Started || out.Superseded == nil || *out.Superseded != 1 || *out.Plan.ID != 2 || len(out.Plan.Operations) != 0 ||
		out.Plan.Scope.Scope != "selection" || !slices.Equal(out.Plan.Scope.Models, []string{"GS105"}) {
		t.Errorf("plan --model GS105 = %+v", out)
	}
	if diff := cmp.Diff([]string{"1 open main: 1 superseded, 2 ready"}, runsText(storedRuns(t, dataDir))); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}
}

// An object NetBox gives no ETag, having neither last_updated nor created,
// is blocked where the plan would write it, and is no matter where it
// wouldn't; an answer without them, which plan asks for, fails the plan.
func TestPlanBlocksWhatNetBoxGivesNoETag(t *testing.T) {
	t.Parallel()
	t.Run("blocked", func(t *testing.T) {
		t.Parallel()
		nb := libraryNetBox(t)
		// Netgear, which the plan doesn't write, and the NE8000-X8, which it
		// updates.
		for _, o := range []map[string]any{nb.manufacturers[0], nb.deviceTypes[1]} {
			o["created"], o["last_updated"] = nil, nil
		}
		env, _, _, configure := compareEnv(t, nb)
		runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
		r := runCLIApp(t, nil, configure, env, "plan")
		want := "\nblocked  device type Huawei / NE8000-X8 #11  NetBox gives it no ETag, since it has neither last_updated nor created, " +
			"so a change made to it since it was read couldn't be told; editing it in NetBox gives it one\n"
		// With nothing to apply, and no run open, nothing is recorded.
		if r.code != exitPlanProblems || !strings.HasPrefix(r.stdout, "Plan of main of "+nb.srv.URL+" (NetBox 4.7.2), not recorded: it has no operations, and no run is open\n") ||
			!strings.Contains(r.stdout, want) || !strings.Contains(r.stdout, "\nNothing to do; 1 blocked; 3 in step.\n") {
			t.Errorf("plan: exit code %d, stderr %q, stdout:\n%s\nwant it to hold\n%s", r.code, r.stderr, r.stdout, want)
		}
		out := runPlanJSON(t, configure, env, exitPlanProblems, "plan")
		if got := planObjects(out.Plan); !slices.ContainsFunc(got, func(o string) bool {
			return strings.HasPrefix(o, "blocked dcim.devicetype Huawei / NE8000-X8 #11 [] (no_etag: ")
		}) {
			t.Errorf("objects %q, want the NE8000-X8 blocked for no_etag", got)
		}
	})
	t.Run("read without them", func(t *testing.T) {
		t.Parallel()
		nb := libraryNetBox(t)
		delete(nb.deviceTypes[0], "last_updated")
		env, _, _, configure := compareEnv(t, nb)
		runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
		r := runCLIApp(t, nil, configure, env, "plan")
		if want := "dcim.devicetype #10: the object has no last_updated"; r.code != exitFailure || !strings.Contains(r.stderr, want) {
			t.Errorf("plan: exit code %d, stderr %q; want %d, with %q", r.code, r.stderr, exitFailure, want)
		}
	})
}

func TestPlanBlocksWhatNeedsAConflict(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--all")
	r := runCLIApp(t, nil, configure, env, "plan")
	if r.code != exitPlanProblems || !strings.Contains(r.stderr, "Error: 1 object is blocked, orphaned, missing or in conflict\n") {
		t.Errorf("plan: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	for _, want := range []string{
		"\nblocked  device type NETGEAR / GS510TLP  needs dcim.manufacturer[\"NETGEAR\"], which is a conflict\n",
		"\n1 object to update (2 operations); 1 blocked; 3 in step.\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("plan printed\n%s\nwant it to hold\n%s", r.stdout, want)
		}
	}
	// Recorded all the same, for what it can do.
	if diff := cmp.Diff([]string{"1 open main: 1 ready"}, runsText(storedRuns(t, dataDir))); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}
	out := runPlanJSON(t, configure, env, exitPlanProblems, "plan")
	got := planObjects(out.Plan)
	if want := `blocked dcim.devicetype NETGEAR / GS510TLP [] (needs: needs dcim.manufacturer["NETGEAR"], which is a conflict)`; !slices.Contains(got, want) {
		t.Errorf("objects %q, want %q among them", got, want)
	}
	if out.Plan.Counts.Blocked != 1 || len(out.Plan.Operations) != 2 {
		t.Errorf("plan = %+v", out.Plan)
	}
}

func TestPlanCreatesWhatARequestNeeds(t *testing.T) {
	t.Parallel()
	// NetBox has neither Huawei nor its NE8000-X8.
	netgear := nbManufacturer(1, "Netgear", "netgear")
	nb := newCompareNetBox(t, []map[string]any{netgear}, []map[string]any{
		nbDeviceType(10, netgear, "GS105", "netgear-gs105", map[string]any{"is_full_depth": false}),
	})
	env, _, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitOK, "import", "--model", "NE8000-X8")
	r := runCLIApp(t, nil, configure, env, "plan")
	for _, want := range []string{
		"\ncreate   manufacturer Huawei  lib, derived from 1 file; linked when applied\n" +
			"create   device type Huawei / NE8000-X8  lib device-types/Huawei/NE8000-X8.yaml\n" +
			"           with 18 module bay templates created\n",
		"\n2 objects to create (20 operations).\n",
	} {
		if r.code != exitOK || !strings.Contains(r.stdout, want) {
			t.Errorf("plan: exit code %d, printed\n%s\nwant it to hold\n%s", r.code, r.stdout, want)
		}
	}
	out := runPlanJSON(t, configure, env, exitOK, "plan")
	ops := planOps(out.Plan)
	if len(ops) != 20 {
		t.Fatalf("operations = %q", ops)
	}
	if diff := cmp.Diff([]string{
		`1 create dcim.manufacturer  new_link={"kind":"definition","source":"lib","path":"","identity":{"name":"Huawei"}} {"name":"Huawei","slug":"huawei"}`,
		`2 create dcim.devicetype  link=1 {"manufacturer":{"$operation":1},"model":"NE8000-X8","slug":"huawei-ne8000-x8","part_number":"02351930","u_height":16,"is_full_depth":true,"airflow":"front-to-rear","weight":94,"weight_unit":"kg","comments":"[Huawei NE8000 X8](https://e.huawei.com/en/products/routers/ne8000)"}`,
		`3 create dcim.modulebaytemplate module_bays["LPU 1"] link=1 {"device_type":{"$operation":2},"name":"LPU 1","position":"1"}`,
	}, ops[:3]); diff != "" {
		t.Errorf("operations (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{
		"create dcim.manufacturer Huawei [1] prerequisite",
		"create dcim.devicetype Huawei / NE8000-X8 [2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20]",
	}, planObjects(out.Plan)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
}

func TestPlanRecordsTheFilesOfWhatItDerives(t *testing.T) {
	t.Parallel()
	// NetBox hasn't got Generic, which the library derives from two files.
	netgear := nbManufacturer(1, "Netgear", "netgear")
	nb := newCompareNetBox(t, []map[string]any{netgear}, []map[string]any{
		nbDeviceType(10, netgear, "GS105", "netgear-gs105", map[string]any{"is_full_depth": false}),
	})
	files := map[string]string{}
	for _, f := range []string{"device-types/Generic/shelf-2he.yaml", "device-types/Generic/wall-box-1-utp-plug.yaml"} {
		data, err := os.ReadFile(filepath.Join("../../internal/format/devicetypelib/testdata/library", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		files[f] = string(data)
	}
	repo, pool, _ := libraryRepo(t, files)
	env, dataDir := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	env = append(env, checkEnv(t, nb.srv, checkToken)...)
	configure := trust(pool)
	runLinks(t, configure, env, exitOK, "import", "--model", "shelf-2he")
	out := runPlanJSON(t, configure, env, exitOK, "plan")
	if diff := cmp.Diff([]string{
		"create dcim.manufacturer Generic [1] prerequisite",
		"create dcim.devicetype Generic / shelf-2he [2 3 4]",
	}, planObjects(out.Plan)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	stored, digests := storedPlan(t, dataDir, *out.Plan.ID)
	if diff := cmp.Diff([]string{
		"lib device-types/Generic/shelf-2he.yaml", "lib device-types/Generic/wall-box-1-utp-plug.yaml",
	}, storedFiles(t, stored, digests)); diff != "" {
		t.Errorf("files (-want +got):\n%s", diff)
	}
}

func TestPlanReportsInvalidFiles(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	repo, pool, commit := libraryRepo(t, map[string]string{"device-types/Netgear/Bad.yaml": "manufacturer: Netgear\nmodel: [\n"})
	lib := `{"name":"lib","kind":"git","url":"` + repo + `","format":"devicetype-library"}`
	env, dataDir := sourcesEnv(t, `[`+lib+`,{"name":"old","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	// The file NetBox's GS105 follows doesn't read, and the source its
	// Netgear follows isn't configured now, so both are orphaned, and the
	// plan says why, with the file's problems.
	recordLinks(t, dataDir, nb, deviceTypeLink(10, "device-types/Netgear/Bad.yaml", "GS105"),
		store.Link{ObjectType: "dcim.manufacturer", NetBoxID: 1, Follows: store.Follows{Source: "old", Identity: `{"name":"Netgear"}`}, Object: `{"name":"Netgear"}`})
	env[1] = "TRUEUP_SOURCES=[" + lib + "]"
	// A link of another NetBox is left out, with a warning, which the plan
	// records.
	recordLinks(t, dataDir, newCompareNetBox(t, nil, nil),
		store.Link{ObjectType: "dcim.manufacturer", NetBoxID: 1, Follows: store.Follows{Source: "lib", Identity: `{"name":"Netgear"}`}, Object: `{"name":"Netgear"}`})
	env, configure := append(env, checkEnv(t, nb.srv, checkToken)...), trust(pool)
	// import says so too, but imports what it can.
	runLinks(t, configure, env, exitLinksProblems, "import", "--model", "NE8000-X8")
	r := runCLIApp(t, nil, configure, env, "plan")
	want := `Plan 1 in run 1: main of ` + nb.srv.URL + ` (NetBox 4.7.2)
It starts run 1.
Sources: lib ` + commit + `

orphaned manufacturer Netgear #1  its link follows a source that isn't configured now: configure it again, or unlink it
update   device type Huawei / NE8000-X8 #11  lib device-types/Huawei/NE8000-X8.yaml
           with 1 module bay template created
           u_height  15.5 → 16
orphaned device type Netgear / GS105 #10  its link follows a file that doesn't read: fix it, as Invalid files says

1 object to update (2 operations); 2 orphaned.

Warnings:
  1 link or request is recorded for another NetBox URL than ` + nb.srv.URL + `, and isn't compared: 'netbox-trueup-ai links' counts it
  lib: manufacturers "NETGEAR" and "Netgear" would both get the slug "netgear", which NetBox gives to one manufacturer only: create one of them in NetBox with another slug, or spell them alike in the source

Invalid files:
  lib: device-types/Netgear/Bad.yaml:2: isn't valid YAML: did not find expected node content

Review it again with 'netbox-trueup-ai run show', and apply it with 'netbox-trueup-ai apply 1'.
`
	if diff := cmp.Diff(want, r.stdout); r.code != exitPlanProblems || !strings.Contains(r.stderr, "Error: 2 objects are blocked, orphaned, missing or in conflict; 1 file is invalid\n") || diff != "" {
		t.Errorf("plan: exit code %d\nstderr: %s\nstdout (-want +got):\n%s", r.code, r.stderr, diff)
	}
	// run show prints them as plan did.
	r = runCLIApp(t, nil, configure, env, "run", "show")
	want = strings.Replace(want, "It starts run 1.\n", "", 1)
	want = strings.Replace(want, "Review it again with 'netbox-trueup-ai run show', and apply it with", "Apply it with", 1)
	if diff := cmp.Diff(want, r.stdout); r.code != exitOK || diff != "" {
		t.Errorf("run show: exit code %d\nstderr: %s\nstdout (-want +got):\n%s", r.code, r.stderr, diff)
	}
	shown := runPlanJSON(t, configure, env, exitOK, "run", "show")
	if s := shown.Plan.Sources; len(s) != 1 || s[0].Files != 4 || s[0].InvalidFiles != 1 || len(s[0].Problems) != 2 {
		t.Errorf("sources = %+v", s)
	}
	orphaned := map[string]string{}
	for _, o := range shown.Plan.Objects {
		if o.Orphaned != nil {
			orphaned[o.Name] = *o.Orphaned
		}
	}
	if diff := cmp.Diff(map[string]string{"Netgear / GS105": orphanFileInvalid, "Netgear": orphanSourceNotConfigured}, orphaned); diff != "" {
		t.Errorf("orphaned (-want +got):\n%s", diff)
	}
	if len(shown.Warnings) != 1 || !strings.Contains(shown.Warnings[0].Message, "1 link or request is recorded for another NetBox URL") {
		t.Errorf("warnings = %+v", shown.Warnings)
	}
}

func TestPlanSaysInvalidFilesBeforeReview(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	repo, pool, _ := libraryRepo(t, map[string]string{"device-types/Netgear/Bad.yaml": "manufacturer: Netgear\nmodel: [\n"})
	// Without GS510TLP, whose NETGEAR makes a warning, only the invalid
	// file is reported.
	env, _ := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library","exclude":["device-types/Netgear/GS510TLP.yml"]}]`)
	fetched(t, pool, env)
	env, configure := append(env, checkEnv(t, nb.srv, checkToken)...), trust(pool)
	runLinks(t, configure, env, exitLinksProblems, "import", "--model", "NE8000-X8")
	r := runCLIApp(t, nil, configure, env, "plan")
	want := "1 object to update (2 operations).\n\nInvalid files:\n  lib: device-types/Netgear/Bad.yaml:2: isn't valid YAML: did not find expected node content\n\n" +
		"Review it again with 'netbox-trueup-ai run show', and apply it with 'netbox-trueup-ai apply 1'.\n"
	if r.code != exitPlanProblems || !strings.HasSuffix(r.stdout, want) || strings.Contains(r.stdout, "Warnings:") {
		t.Errorf("plan: exit code %d\nstderr: %s\nstdout:\n%s", r.code, r.stderr, r.stdout)
	}
}

func TestPlanClearsThenSetsMappings(t *testing.T) {
	t.Parallel()
	const wallBox = "device-types/Generic/wall-box-1-utp-plug.yaml"
	data, err := os.ReadFile(filepath.Join("../../internal/format/devicetypelib/testdata/library", filepath.FromSlash(wallBox)))
	if err != nil {
		t.Fatal(err)
	}
	// NetBox's front port maps the rear port's second position, which the
	// library's has not got.
	generic := nbManufacturer(3, "Generic", "generic")
	nb := newCompareNetBox(t, []map[string]any{generic}, []map[string]any{
		nbDeviceType(12, generic, "Wall box, 1 UTP plug", "generic-wall-box-1-utp-plug", map[string]any{"u_height": 0.0, "is_full_depth": false}),
	})
	dt := nb.deviceTypes[0]
	const rears, fronts = "/api/dcim/rear-port-templates/", "/api/dcim/front-port-templates/"
	nb.templates = map[string][]map[string]any{
		rears: {nbTemplate(rears, 300, dt, "Port 1", map[string]any{"type": choice("8p8c"), "color": "", "positions": 2})},
		fronts: {nbTemplate(fronts, 400, dt, "Port 1", map[string]any{
			"type": choice("8p8c"), "color": "", "positions": 1,
			"rear_ports": []any{map[string]any{"position": 1, "rear_port": 300, "rear_port_position": 2}},
		})},
	}
	repo, pool, _ := libraryRepo(t, map[string]string{wallBox: string(data)})
	env, _ := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	env = append(env, checkEnv(t, nb.srv, checkToken)...)
	runLinks(t, trust(pool), env, exitOK, "import", "--existing")

	out := runPlanJSON(t, trust(pool), env, exitOK, "plan")
	// Cleared, then the rear port's positions cut, then set, with the
	// ETag the clearing gives.
	if diff := cmp.Diff([]string{
		`1 update dcim.frontporttemplate front_ports["Port 1"] #400 link=2 etag=W/"2026-11-20T10:06:40.000001+00:00" {"rear_ports":[]}`,
		`2 update dcim.rearporttemplate rear_ports["Port 1"] #300 link=2 etag=W/"2026-11-20T10:05:00.000001+00:00" {"positions":1}`,
		`3 update dcim.frontporttemplate front_ports["Port 1"] #400 link=2 etag_from=1 {"rear_ports":[{"position":1,"rear_port":300,"rear_port_position":1}]}`,
	}, planOps(out.Plan)); diff != "" {
		t.Errorf("operations (-want +got):\n%s", diff)
	}
	r := runCLIApp(t, nil, trust(pool), env, "run", "show")
	want := "\nupdate   device type Generic / Wall box, 1 UTP plug #12  lib device-types/Generic/wall-box-1-utp-plug.yaml\n" +
		`           front_ports["Port 1"].rear_ports  cleared first, then set again: [{"position":1,"rear_port":{"id":300},"rear_port_position":2}] → []` + "\n" +
		`           rear_ports["Port 1"].positions  2 → 1` + "\n" +
		`           front_ports["Port 1"].rear_ports[1].rear_port_position  2 → 1` + "\n\n"
	if !strings.Contains(r.stdout, want) {
		t.Errorf("run show printed\n%s\nwant it to hold\n%s", r.stdout, want)
	}
}

func TestPlanRefuses(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	withBranches(nb)
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	listed := len(nb.listed("/api/dcim/manufacturers/"))
	bidi := "CHG-1" + string(rune(0x202e)) + "2"
	for _, tt := range []struct {
		args []string
		env  []string
		want string
	}{
		{[]string{"plan", "--change", ""}, nil, "--change needs a change reference, not white space alone"},
		{[]string{"plan", "--change", " \t"}, nil, "--change needs a change reference, not white space alone"},
		{[]string{"plan", "--change", "CHG-1\nCHG-2"}, nil, "--change can't hold a control character, a line break or a bidirectional control, such as U+000A"},
		{[]string{"plan", "--change", "CHG-1" + string(rune(0x2028)) + "2"}, nil, "such as U+2028"},
		{[]string{"plan", "--change", bidi}, nil, "such as U+202E"},
		{[]string{"plan", "--change", "CHG-1" + string(rune(0x85)) + "2"}, nil, "such as U+0085"},
		{[]string{"plan", "--change", strings.Repeat("é", 101)}, nil, "--change takes a change reference of at most 100 characters, not 101"},
		{[]string{"plan", "--branch", "lab"}, nil, "--branch reads through a NetBox branch, which needs netbox.branching on"},
		{[]string{"plan", "nope"}, nil, `"nope" isn't a configured source`},
		{[]string{"plan", "--manufacturer", " "}, nil, "--manufacturer needs a name"},
		{[]string{"plan"}, []string{"TRUEUP_NETBOX_BRANCHING=true"}, "main is protected (netbox.protect_main): name a branch with --branch"},
		{[]string{"plan", "--branch", " "}, []string{"TRUEUP_NETBOX_BRANCHING=true"}, "--branch needs"},
	} {
		r := runCLIApp(t, nil, configure, append(slices.Clone(env), tt.env...), tt.args...)
		if r.code != exitUsage || !strings.Contains(r.stderr, tt.want) || r.stdout != "" {
			t.Errorf("%q: exit code = %d, stdout %q, stderr %q; want %d and %q", tt.args, r.code, r.stdout, r.stderr, exitUsage, tt.want)
		}
	}
	if runs := storedRuns(t, dataDir); len(runs) != 0 {
		t.Errorf("runs = %+v", runs)
	}
	if got := len(nb.listed("/api/dcim/manufacturers/")); got != listed {
		t.Errorf("NetBox was read %d times", got-listed)
	}
	// What is checked is what is recorded: 100 characters, trimmed.
	out := runPlanJSON(t, configure, env, exitOK, "plan", "--change", " "+strings.Repeat("é", 100)+"\n")
	if out.Plan.Change == nil || *out.Plan.Change != strings.Repeat("é", 100) {
		t.Errorf("change = %v", out.Plan.Change)
	}
}

func TestPlanNeedsALinkOrRequest(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	r := runCLIApp(t, nil, configure, env, "plan")
	if r.code != exitPlanNothing || r.stdout != "Nothing was planned.\n" ||
		!strings.Contains(r.stderr, "Error: nothing chosen is linked or requested: 'netbox-trueup-ai import' imports it first") {
		t.Errorf("plan: exit code %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	out := runPlanJSON(t, configure, env, exitPlanNothing, "plan")
	if out.OK || out.Recorded || out.Run != nil {
		t.Errorf("plan = %+v", out)
	}
	if runs := storedRuns(t, dataDir); len(runs) != 0 {
		t.Errorf("runs = %+v", runs)
	}
}

func TestPlanRecordsNothingWhenTheLinksChange(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	// As if another process unlinked GS105 while plan read NetBox.
	var once sync.Once
	nb.onManufacturers = func() {
		once.Do(func() {
			s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = s.Close() }()
			if _, err := s.ChangeLinks(t.Context(), testBy, store.LinkRun{NetBoxURL: nb.srv.URL}, func(links []store.Link) ([]store.LinkChange, error) {
				return []store.LinkChange{{Link: links[len(links)-1], Remove: true, Name: "Netgear / GS105"}}, nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	out := runPlanJSON(t, configure, env, exitPlanNothing, "plan")
	if out.OK || out.Recorded || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0].Message, "nothing was recorded: ") ||
		!strings.Contains(out.Warnings[0].Message, store.ErrLinksChanged.Error()) {
		t.Errorf("plan = %+v", out)
	}
	if runs := storedRuns(t, dataDir); len(runs) != 0 {
		t.Errorf("runs = %+v", runs)
	}
	// Planned again, the links read are those recorded.
	runPlanJSON(t, configure, env, exitOK, "plan")
	if diff := cmp.Diff([]string{"1 open main: 1 ready"}, runsText(storedRuns(t, dataDir))); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}
}

func TestPlanReportsWhatTwoRequestsClaim(t *testing.T) {
	t.Parallel()
	const ne8000 = "device-types/Huawei/NE8000-X8.yaml"
	data, err := os.ReadFile(filepath.Join("../../internal/format/devicetypelib/testdata/library", filepath.FromSlash(ne8000)))
	if err != nil {
		t.Fatal(err)
	}
	netgear := nbManufacturer(1, "Netgear", "netgear")
	nb := newCompareNetBox(t, []map[string]any{netgear}, nil)
	repo, pool, _ := libraryRepo(t, map[string]string{ne8000: string(data)})
	env, dataDir := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"},`+
		`{"name":"mirror","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	env = append(env, checkEnv(t, nb.srv, checkToken)...)
	configure := trust(pool)
	runLinks(t, configure, env, exitOK, "import", "--model", "NE8000-X8", "lib")
	// A second request, following the mirror's definition, which import
	// wouldn't make.
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	run := store.LinkRun{NetBoxURL: nb.srv.URL}
	for _, name := range []string{"lib", "mirror"} {
		status, err := s.LoadStatus(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		run.Loads = append(run.Loads, store.SourceLoad{Source: name, Loaded: status.Loaded, LoadedAt: status.LoadedAt})
	}
	if _, err := s.ChangeLinks(t.Context(), testBy, run, func(links []store.Link) ([]store.LinkChange, error) {
		var out []store.LinkChange
		for _, l := range links {
			if l.ObjectType == "dcim.devicetype" {
				l.ID, l.Follows.Source = 0, "mirror"
				out = append(out, store.LinkChange{Link: l, Name: "Huawei / NE8000-X8"})
			}
		}
		return out, nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	out := runPlanJSON(t, configure, env, exitPlanProblems, "plan")
	if diff := cmp.Diff([]string{"conflict dcim.devicetype Huawei / NE8000-X8 []"}, planObjects(out.Plan)); diff != "" || out.Recorded {
		t.Errorf("plan recorded %v, with the objects (-want +got):\n%s", out.Recorded, diff)
	}
}

func TestPlanRecordsNothingWhenTheSourceIsLoadedAgain(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	var once sync.Once
	nb.onManufacturers = func() {
		once.Do(func() {
			loaded := storedDefinitions(t, dataDir)
			recordLoadIn(t, dataDir, store.Load{
				Source: "lib", Version: loaded.Loaded.Version, Reader: loaded.Loaded.Reader, Settings: loaded.Loaded.Settings, StartedAt: time.Now(),
				Files: loaded.Files, InvalidFiles: loaded.InvalidFiles, Definitions: loaded.Definitions,
			})
		})
	}
	// compare finds it out, as it checks the loads once it has read
	// NetBox.
	r := runCLIApp(t, nil, configure, env, "plan")
	if r.code != exitPlanNothing || r.stdout != "Nothing was planned.\n" ||
		!strings.Contains(r.stderr, "the source was fetched or loaded again while it was compared") ||
		!strings.Contains(r.stderr, "Error: nothing was planned, since source lib couldn't be read") {
		t.Errorf("plan: exit code %d, stdout %q\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	if runs := storedRuns(t, dataDir); len(runs) != 0 {
		t.Errorf("runs = %+v", runs)
	}
}

func TestPlanRecordsNothingWhenASourceChangesLater(t *testing.T) {
	t.Parallel()
	t.Run("loaded while prerequisites are compared", func(t *testing.T) {
		t.Parallel()
		const ne8000 = "device-types/Huawei/NE8000-X8.yaml"
		data, err := os.ReadFile(filepath.Join("../../internal/format/devicetypelib/testdata/library", filepath.FromSlash(ne8000)))
		if err != nil {
			t.Fatal(err)
		}
		// NetBox hasn't got Huawei, which the plan compares once it has
		// compared what is claimed.
		nb := newCompareNetBox(t, []map[string]any{nbManufacturer(1, "Netgear", "netgear")}, nil)
		repo, pool, _ := libraryRepo(t, map[string]string{ne8000: string(data)})
		env, dataDir := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
		fetched(t, pool, env)
		env, configure := append(env, checkEnv(t, nb.srv, checkToken)...), trust(pool)
		runLinks(t, configure, env, exitOK, "import", "--model", "NE8000-X8")
		var calls atomic.Int32
		nb.onManufacturers = func() {
			if calls.Add(1) == 2 {
				loaded := storedDefinitions(t, dataDir)
				recordLoadIn(t, dataDir, store.Load{
					Source: "lib", Version: loaded.Loaded.Version, Reader: loaded.Loaded.Reader, Settings: loaded.Loaded.Settings, StartedAt: time.Now(),
					Files: loaded.Files, InvalidFiles: loaded.InvalidFiles, Definitions: loaded.Definitions,
				})
			}
		}
		r := runCLIApp(t, nil, configure, env, "plan")
		if r.code != exitPlanNothing || r.stdout != "Nothing was planned.\n" ||
			!strings.Contains(r.stderr, "Error: nothing was recorded: source lib was fetched or loaded again while the plan was built: ") {
			t.Errorf("plan: exit code %d, stdout %q\nstderr: %s", r.code, r.stdout, r.stderr)
		}
		if runs := storedRuns(t, dataDir); len(runs) != 0 || calls.Load() != 2 {
			t.Errorf("runs = %+v, after %d listings of manufacturers", runs, calls.Load())
		}
	})
	t.Run("fetched before its files are read", func(t *testing.T) {
		t.Parallel()
		nb := libraryNetBox(t)
		env, dataDir, _, configure := compareEnv(t, nb)
		runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
		var once sync.Once
		nb.onManufacturers = func() {
			once.Do(func() {
				if err := recordFetchErr(t, dataDir, "lib", time.Now()); err != nil {
					t.Error(err)
				}
			})
		}
		out := runPlanJSON(t, configure, env, exitPlanNothing, "plan")
		if out.OK || out.Recorded || len(out.Warnings) != 1 ||
			!strings.Contains(out.Warnings[0].Message, "nothing was recorded: source lib was fetched again while the plan was built: ") {
			t.Errorf("plan = %+v", out)
		}
		if runs := storedRuns(t, dataDir); len(runs) != 0 {
			t.Errorf("runs = %+v", runs)
		}
	})
}

func TestRunShowPrintsNamesAsPlanDid(t *testing.T) {
	t.Parallel()
	att := nbManufacturer(1, "AT&T", "att")
	nb := newCompareNetBox(t, []map[string]any{att}, []map[string]any{
		nbDeviceType(10, att, "R&D <1>", "att-rd-1", map[string]any{"u_height": 2, "is_full_depth": false}),
	})
	repo, pool, _ := libraryRepo(t, map[string]string{
		"device-types/AT&T/R&D-1.yaml": "manufacturer: AT&T\nmodel: R&D <1>\nslug: att-rd-1\nu_height: 1\nis_full_depth: false\n",
	})
	env, _ := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	env, configure := append(env, checkEnv(t, nb.srv, checkToken)...), trust(pool)
	runLinks(t, configure, env, exitOK, "import", "--existing")
	r := runCLIApp(t, nil, configure, env, "plan", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("plan: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	planned := rawField(t, r.stdout, "plan")
	if !strings.Contains(planned, `"AT&T / R&D <1>"`) {
		t.Errorf("plan printed\n%s", planned)
	}
	r = runCLIApp(t, nil, configure, env, "run", "show", "-o", "json")
	if diff := cmp.Diff(planned, rawField(t, r.stdout, "plan")); r.code != exitOK || diff != "" {
		t.Errorf("run show: exit code %d, plan (-plan +run show):\n%s", r.code, diff)
	}
}

func TestPlanInABranch(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	withBranches(nb)
	nb.branchManufacturers, nb.branchDeviceTypes = nb.manufacturers, nb.deviceTypes
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	env = append(env, "TRUEUP_NETBOX_BRANCHING=true")
	paths := []string{"/api/dcim/manufacturers/", "/api/dcim/device-types/", "/api/dcim/module-bay-templates/"}
	before := map[string]int{}
	for _, path := range paths {
		before[path] = len(nb.branchesRead(path))
	}
	out := runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "lab")
	lab := &branchRefJSON{ID: 1, Name: "lab", SchemaID: "abcd1234"}
	open := store.BranchOpen
	labRun := &runBranchJSON{ID: 1, Name: "lab", SchemaID: "abcd1234", State: &open}
	if !out.Started || out.Run.ID != 1 || !cmp.Equal(out.Run.NetBox.Branch, labRun) || !cmp.Equal(out.Plan.NetBox.Branch, lab) {
		t.Errorf("plan --branch lab = %+v", out)
	}
	// What a plan's ETags come from is read through the branch.
	for _, path := range paths {
		if got := nb.branchesRead(path)[before[path]:]; len(got) == 0 || slices.ContainsFunc(got, func(h string) bool { return h != "abcd1234" }) {
			t.Errorf("%s was read through %q", path, got)
		}
	}
	if ops := planOps(out.Plan); len(ops) != 2 || !strings.Contains(ops[0], ` etag=W/"2026-11-20T10:00:11.000001+00:00" `) {
		t.Errorf("operations = %q", ops)
	}

	// Main is protected, as netbox.protect_main is by default.
	if r := runCLIApp(t, nil, configure, env, "plan"); r.code != exitUsage || !strings.Contains(r.stderr, "main is protected (netbox.protect_main): name a branch with --branch") {
		t.Errorf("plan: exit code %d\nstderr: %s", r.code, r.stderr)
	}

	// Main, unprotected, is another target, with a run of its own.
	unprotected := append(slices.Clone(env), "TRUEUP_NETBOX_PROTECT_MAIN=false")
	main := runPlanJSON(t, configure, unprotected, exitOK, "plan")
	if !main.Started || main.Run.ID != 2 || main.Run.NetBox.Branch != nil {
		t.Errorf("plan = %+v", main)
	}
	again := runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "lab")
	if again.Started || again.Run.ID != 1 || *again.Superseded != 1 {
		t.Errorf("plan --branch lab again = %+v", again)
	}

	// The branch's run is shown and finished by the branch's name.
	shown := runPlanJSON(t, configure, env, exitOK, "run", "show", "--branch", "lab")
	if *shown.Plan.ID != *again.Plan.ID || !cmp.Equal(shown.Plan.NetBox.Branch, lab) {
		t.Errorf("run show --branch lab = %+v", shown.Plan)
	}
	r := runCLIApp(t, nil, configure, env, "run", "finish", "--branch", "lab")
	if want := fmt.Sprintf("Finished run 1: branch lab (abcd1234) of %s; plan %d closed, unapplied.\n", nb.srv.URL, *again.Plan.ID); r.code != exitOK || r.stdout != want {
		t.Errorf("run finish --branch lab: exit code %d, stdout %q, want %q\nstderr: %s", r.code, r.stdout, want, r.stderr)
	}
	r = runCLIApp(t, nil, configure, env, "run", "show", "--branch", "lab")
	if r.code != exitNoOpenRun || !strings.Contains(r.stderr, "no run of a branch named lab is open") {
		t.Errorf("run show --branch lab: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if diff := cmp.Diff([]string{
		"2 open main: 2 ready",
		"1 finished lab/abcd1234: 1 superseded, 3 closed",
	}, runsText(storedRuns(t, dataDir))); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}
	page := auditLog(t, env, "--action", "run.finished")
	if len(page.Events) != 1 || page.Events[0].NetBoxBranch == nil || *page.Events[0].NetBoxBranch != "abcd1234" || *page.Events[0].PlanID != 3 {
		t.Errorf("run.finished events = %+v", page.Events)
	}

	// Two open runs of branches named alike are named by their IDs.
	runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "lab")
	nb.mu.Lock()
	nb.branches[0]["name"] = "old"
	nb.branches = append(nb.branches, nbBranch(9, "lab", "wxyz0000", "ready"))
	nb.mu.Unlock()
	runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "lab")
	for _, args := range [][]string{{"run", "show", "--branch", "lab"}, {"run", "abandon", "--branch", "lab"}} {
		if r := runCLIApp(t, nil, configure, env, args...); r.code != exitUsage || !strings.Contains(r.stderr, "2 open runs are of branches named lab: name one by its ID") {
			t.Errorf("%q: exit code %d\nstderr: %s", args, r.code, r.stderr)
		}
	}

	// A plan keeps the name its branch had when it was built; its run
	// takes the name the latest plan read.
	renamed := runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "old")
	older := runPlanJSON(t, configure, env, exitOK, "run", "show", "--plan", strconv.FormatInt(*renamed.Superseded, 10))
	if older.Run.NetBox.Branch.Name != "old" || !cmp.Equal(older.Plan.NetBox.Branch, lab) || renamed.Plan.NetBox.Branch.Name != "old" {
		t.Errorf("run show --plan %d = %+v, %+v", *renamed.Superseded, older.Run, older.Plan.NetBox)
	}
}

func TestRunCommands(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	run := func(args ...string) result {
		t.Helper()
		return runCLIApp(t, nil, configure, env, args...)
	}
	for _, tt := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"run", "show"}, exitNoOpenRun, "no run of main of " + nb.srv.URL + " is open"},
		{[]string{"run", "show", "7"}, exitNoOpenRun, "run 7 of " + nb.srv.URL + " isn't recorded"},
		{[]string{"run", "show", "--plan", "7"}, exitNoOpenRun, "plan 7 isn't recorded"},
		{[]string{"run", "show", "--branch", "lab"}, exitNoOpenRun, "no run of a branch named lab is open"},
		{[]string{"run", "finish"}, exitNoOpenRun, "no run of main is open"},
		{[]string{"run", "abandon", "7"}, exitNoOpenRun, "run 7 isn't recorded"},
		{[]string{"run", "show", "x"}, exitUsage, `a run is chosen by its ID, a whole number above 0, not "x"`},
		{[]string{"run", "finish", "0"}, exitUsage, `a run is chosen by its ID, a whole number above 0, not "0"`},
		{[]string{"run", "show", "--plan", "-1"}, exitUsage, `a plan is chosen by its ID, a whole number above 0, not "-1"`},
		{[]string{"run", "show", "1", "--branch", "lab"}, exitUsage, "a run is chosen by its ID or by --branch, not both"},
		{[]string{"run", "abandon", "1", "2"}, exitUsage, "takes one run's ID at most, but got 2 arguments"},
		{[]string{"run", "finish", "--branch", " "}, exitUsage, `--branch needs a branch's name, not " "`},
		{[]string{"run", "list", "1"}, exitUsage, `takes no arguments, but got "1"`},
		{[]string{"audit", "--run", "0"}, exitUsage, "--run takes a run's ID, a whole number above 0, not 0"},
		{[]string{"audit", "--plan", "-3"}, exitUsage, "--plan takes a plan's ID, a whole number above 0, not -3"},
		{[]string{"audit", "--change", ""}, exitUsage, "--change needs a change reference"},
		{[]string{"audit", "--change", " \t"}, exitUsage, "--change needs a change reference, not white space alone"},
	} {
		r := run(tt.args...)
		if r.code != tt.code || !strings.Contains(r.stderr, tt.want) || r.stdout != "" {
			t.Errorf("%q: exit code = %d, stdout %q, stderr %q; want %d and %q", tt.args, r.code, r.stdout, r.stderr, tt.code, tt.want)
		}
	}
	if r := run("run", "list"); r.code != exitOK || r.stdout != "No runs are recorded: 'netbox-trueup-ai plan' starts one.\n" {
		t.Errorf("run list: exit code %d, stdout %q", r.code, r.stdout)
	}
	if r := run("run", "list", "-o", "json"); r.code != exitOK || compactJSON(t, r.stdout) != `{"runs":[]}` {
		t.Errorf("run list -o json: exit code %d, stdout %q", r.code, r.stdout)
	}

	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	runPlanJSON(t, configure, env, exitOK, "plan", "--change", "CHG-1")
	times := regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ`)
	r := run("run", "list")
	want := "RUN  STATE  TARGET  BRANCH  STARTED  ENDED  BY  PLANS\n" +
		"1    open   main of " + nb.srv.URL + "  -  TIME  -  tester  1 ready\n"
	if got := regexp.MustCompile(` +`).ReplaceAllString(times.ReplaceAllString(r.stdout, "TIME"), " "); r.code != exitOK ||
		got != regexp.MustCompile(` +`).ReplaceAllString(want, " ") {
		t.Errorf("run list printed\n%s", r.stdout)
	}

	// Abandoned, with its plan.
	r = run("run", "abandon", "-o", "json")
	var ended runEndedJSON
	if err := json.Unmarshal([]byte(r.stdout), &ended); err != nil || r.code != exitOK {
		t.Fatalf("run abandon: exit code %d, %v\n%s", r.code, err, r.stdout)
	}
	if !ended.OK || ended.Run.ID != 1 || ended.Run.State != store.RunAbandoned || ended.Run.EndedAt == nil || !slices.Equal(ended.Plans, []int64{1}) {
		t.Errorf("run abandon = %+v", ended)
	}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"run", "abandon"}, "no run of main is open"},
		{[]string{"run", "finish", "1"}, "run 1 is abandoned already"},
	} {
		if r := run(tt.args...); r.code != exitNoOpenRun || !strings.Contains(r.stderr, tt.want) {
			t.Errorf("%q: exit code %d, stderr %q, want %q", tt.args, r.code, r.stderr, tt.want)
		}
	}
	r = run("run", "show", "1")
	if r.code != exitOK || !strings.Contains(r.stdout, "\nIt is abandoned, and can't be applied: its operations were deleted.\n") {
		t.Errorf("run show 1: exit code %d\n%s", r.code, r.stdout)
	}

	// The next plan starts a run, which is finished, closing its plan.
	runPlanJSON(t, configure, env, exitOK, "plan")
	if r := run("run", "show", "2", "--plan", "1"); r.code != exitNoOpenRun || !strings.Contains(r.stderr, "plan 1 is of run 1, not run 2") {
		t.Errorf("run show 2 --plan 1: exit code %d, stderr %q", r.code, r.stderr)
	}
	r = run("run", "finish", "2")
	if want := "Finished run 2: main of " + nb.srv.URL + "; plan 2 closed, unapplied.\n"; r.code != exitOK || r.stdout != want {
		t.Errorf("run finish 2: exit code %d, stdout %q, want %q", r.code, r.stdout, want)
	}
	r = run("run", "list", "-o", "json")
	var list runListJSON
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range list.Runs {
		s := fmt.Sprintf("%d %s by %s:", e.ID, e.State, *e.StartedBy)
		for _, p := range e.Plans {
			s += fmt.Sprintf(" %d %s", p.ID, p.State)
			if p.Change != nil {
				s += " " + *p.Change
			}
		}
		got = append(got, s)
	}
	if diff := cmp.Diff([]string{"2 finished by tester: 2 closed", "1 abandoned by tester: 1 abandoned CHG-1"}, got); diff != "" {
		t.Errorf("run list (-want +got):\n%s", diff)
	}
	var events []string
	for _, e := range auditLog(t, env, "--action", "run.finished", "--action", "run.abandoned").Events {
		events = append(events, fmt.Sprintf("%s run=%d plan=%d change=%v details=%s", e.Action, *e.RunID, *e.PlanID, e.ChangeRef != nil, compactJSON(t, string(e.Details))))
	}
	if diff := cmp.Diff([]string{
		`run.abandoned run=1 plan=1 change=true details={"plans":[1],"target":{"branch":null}}`,
		`run.finished run=2 plan=2 change=false details={"plans":[2],"target":{"branch":null}}`,
	}, events); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"2 finished main: 2 closed", "1 abandoned main: 1 abandoned CHG-1"}, runsText(storedRuns(t, dataDir))); diff != "" {
		t.Errorf("runs (-want +got):\n%s", diff)
	}

	// Another NetBox's command chooses none of this NetBox's runs.
	other := append(slices.Clone(env), "TRUEUP_NETBOX_URL=https://netbox.example.com")
	if r := runCLIApp(t, nil, configure, other, "run", "show", "2"); r.code != exitNoOpenRun || !strings.Contains(r.stderr, "run 2 of https://netbox.example.com isn't recorded") {
		t.Errorf("run show 2 of another NetBox: exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
}

// run list names who started a run, or gives their ID where the system had
// no name for them.
func TestWhoActed(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		actor audit.Actor
		want  string
	}{
		{audit.Actor{Kind: audit.OSUser, Name: "carol", ID: "1000"}, "carol"},
		{audit.Actor{Kind: audit.OSUser, ID: "1000"}, "uid 1000"},
		{audit.Actor{Kind: audit.OSUser, ID: "S-1-5-21-1-2-3-1001"}, "S-1-5-21-1-2-3-1001"},
	} {
		if got := whoActed(tt.actor); got != tt.want {
			t.Errorf("whoActed(%+v) = %q, want %q", tt.actor, got, tt.want)
		}
	}
}

func TestPlanCountsText(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		counts planCountsJSON
		want   string
	}{
		{planCountsJSON{Update: 1, Operations: 1}, "1 object to update (1 operation)."},
		{planCountsJSON{Create: 2, Update: 1, Link: 1, Operations: 9, Blocked: 1, InStep: 3}, "2 objects to create, 1 to update, 1 to link (9 operations); 1 blocked; 3 in step."},
		{planCountsJSON{InStep: 1}, "Nothing to do; 1 in step."},
	} {
		if got := planCountsText(tt.counts); got != tt.want {
			t.Errorf("planCountsText(%+v) = %q, want %q", tt.counts, got, tt.want)
		}
	}
}
