package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/apply"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/engine"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/version"
)

// fakeWrite is a write the fake NetBox received: its method, path, branch
// ("main" for none), If-Match header and body.
type fakeWrite struct {
	Method, Path, Branch, IfMatch, Body string
}

func (w fakeWrite) String() string {
	s := w.Method + " " + w.Path
	if w.Branch != "main" {
		s += " in " + w.Branch
	}
	if w.IfMatch != "" {
		s += " if " + w.IfMatch
	}
	return s + " " + w.Body
}

// write makes a create or an update as NetBox does: a create, of one object
// or of a list, gets the next ID; an update must name the object's ETag in
// If-Match, or is refused with 412. Manufacturers and device types are
// written in the branch the request names; templates are shared. It returns
// the status, the answer, and the ETag to give with a 412.
func (f *compareNetBox) write(t *testing.T, r *http.Request, branch string) (int, any, string) {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read %s %s: %v", r.Method, r.URL.Path, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, body); err != nil {
		t.Errorf("%s %s sent %q: %v", r.Method, r.URL.Path, body, err)
	}
	f.written = append(f.written, fakeWrite{Method: r.Method, Path: r.URL.Path, Branch: branch, IfMatch: r.Header.Get("If-Match"), Body: compacted.String()})
	if f.refuseWrite != nil {
		if status, v, ok := f.refuseWrite(r.Method, r.URL.Path); ok {
			return status, v, ""
		}
	}
	inBranch := branch != "main"
	makers, types := &f.manufacturers, &f.deviceTypes
	if inBranch {
		makers, types = &f.branchManufacturers, &f.branchDeviceTypes
	}
	byID := func(list []map[string]any, id any) map[string]any {
		n, _ := id.(float64)
		for _, o := range list {
			if o["id"] == int(n) {
				return o
			}
		}
		return nil
	}
	if r.Method == http.MethodPatch {
		endpoint, id, ok := strings.Cut(strings.TrimSuffix(r.URL.Path, "/"), "/api/dcim/")
		_ = endpoint
		kind, num, _ := strings.Cut(id, "/")
		n, _ := strconv.Atoi(num)
		var o map[string]any
		switch "/api/dcim/" + kind + "/" {
		case "/api/dcim/manufacturers/":
			o = byID(*makers, float64(n))
		case "/api/dcim/device-types/":
			o = byID(*types, float64(n))
		default:
			o = byID(f.templates["/api/dcim/"+kind+"/"], float64(n))
		}
		if !ok || o == nil {
			return http.StatusNotFound, map[string]any{"detail": "No object matches the given query."}, ""
		}
		if etag := etagOf(t, o); r.Header.Get("If-Match") != etag {
			return http.StatusPreconditionFailed, map[string]any{"detail": "Precondition failed."}, etag
		}
		var patch map[string]any
		_ = json.Unmarshal(body, &patch)
		delete(patch, "changelog_message")
		maps.Copy(o, patch)
		f.nextID++
		o["last_updated"] = fmt.Sprintf("2026-12-01T00:%02d:%02d.000001Z", f.nextID/60%60, f.nextID%60)
		return http.StatusOK, o, etagOf(t, o)
	}
	make1 := func(fields map[string]any) map[string]any {
		delete(fields, "changelog_message")
		f.nextID++
		id := 1000 + f.nextID
		switch r.URL.Path {
		case "/api/dcim/manufacturers/":
			name, _ := fields["name"].(string)
			slug, _ := fields["slug"].(string)
			o := nbManufacturer(id, name, slug)
			maps.Copy(o, fields)
			o["id"] = id
			*makers = append(*makers, o)
			return o
		case "/api/dcim/device-types/":
			maker := byID(*makers, fields["manufacturer"])
			delete(fields, "manufacturer")
			modelName, _ := fields["model"].(string)
			slug, _ := fields["slug"].(string)
			o := nbDeviceType(id, maker, modelName, slug, fields)
			*types = append(*types, o)
			return o
		}
		dt := byID(*types, fields["device_type"])
		delete(fields, "device_type")
		name, _ := fields["name"].(string)
		o := nbTemplate(r.URL.Path, id, dt, name, fields)
		if f.templates == nil {
			f.templates = map[string][]map[string]any{}
		}
		f.templates[r.URL.Path] = append(f.templates[r.URL.Path], o)
		return o
	}
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		var many []map[string]any
		_ = json.Unmarshal(body, &many)
		out := make([]map[string]any, len(many))
		for i, fields := range many {
			out[i] = make1(fields)
		}
		return http.StatusCreated, out, ""
	}
	var one map[string]any
	_ = json.Unmarshal(body, &one)
	o := make1(one)
	return http.StatusCreated, o, etagOf(t, o)
}

// etagOf is an object's ETag, as NetBox gives it.
func etagOf(t *testing.T, o map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	etag, err := netbox.ETagOf(raw)
	if err != nil {
		t.Errorf("ETagOf: %v", err)
	}
	return etag
}

// writesReceived returns the writes the fake received.
func (f *compareNetBox) writesReceived() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.written))
	for i, w := range f.written {
		out[i] = w.String()
	}
	return out
}

// applyResult is apply's JSON, as a script reads it.
type applyResult struct {
	OK   bool `json:"ok"`
	Plan *struct {
		ID     int64         `json:"id"`
		Run    int64         `json:"run"`
		State  string        `json:"state"`
		Target runNetBoxJSON `json:"target"`
		Change *string       `json:"change"`
	} `json:"plan"`
	Approver   string               `json:"approver"`
	Operations []applyOperationJSON `json:"operations"`
	Stopped    *applyStopJSON       `json:"stopped"`
	Recovered  []recoveredJSON      `json:"recovered"`
	Counts     map[string]int       `json:"counts"`
	Warnings   []warningJSON        `json:"warnings"`
}

func runApplyJSON(t *testing.T, configure func(*app), env []string, code int, args ...string) applyResult {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, append(args, "-o", "json")...)
	if r.code != code {
		t.Fatalf("%q: exit code %d, want %d\nstdout: %s\nstderr: %s", args, r.code, code, r.stdout, r.stderr)
	}
	var out applyResult
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatalf("%q printed %q: %v", args, r.stdout, err)
	}
	return out
}

// opResults lists operations as seq kind type path result #id.
func opResults(ops []applyOperationJSON) []string {
	var out []string
	for _, op := range ops {
		s := fmt.Sprintf("%d %s %s", op.Seq, op.Kind, op.ObjectType)
		if op.Path != "" {
			s += " " + op.Path
		}
		result := "-"
		if op.Result != nil {
			result = *op.Result
		}
		s += " " + result
		if op.NetBoxID != nil {
			s += fmt.Sprintf(" #%d", *op.NetBoxID)
		}
		out = append(out, s)
	}
	return out
}

// planned imports what NetBox has of the test library and plans it, with
// NetBox taking writes.
func planned(t *testing.T) (nb *compareNetBox, env []string, dataDir string, configure func(*app)) {
	t.Helper()
	nb = libraryNetBox(t)
	nb.writes = true
	env, dataDir, _, configure = compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	runPlanJSON(t, configure, env, exitOK, "plan", "--change", "CHG-1")
	return nb, env, dataDir, configure
}

func TestApplyText(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := planned(t)
	r := runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitOK || r.stderr != "" {
		t.Fatalf("apply 1: exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	head := "Applied plan 1 of run 1 to main of " + nb.srv.URL + ", approved by tester, change CHG-1\n\n" +
		"updated  device type Huawei / NE8000-X8 #11  with 1 template created\n\n" +
		"1 object updated, in 2 operations, in "
	tail := " s.\n'netbox-trueup-ai run finish 1' finishes the run; 'netbox-trueup-ai compare' shows the objects in step.\n"
	if !strings.HasPrefix(r.stdout, head) || !strings.HasSuffix(r.stdout, tail) {
		t.Errorf("apply 1 printed\n%s\nwant\n%s...%s", r.stdout, head, tail)
	}
	// Each write names the plan and who applied it, as NetBox's changelog
	// keeps it; the update names the ETag the plan read.
	if diff := cmp.Diff([]string{
		`PATCH /api/dcim/device-types/11/ if W/"2026-11-20T10:00:11.000001+00:00" {"changelog_message":"TrueUp plan 1 by tester","u_height":16}`,
		`POST /api/dcim/module-bay-templates/ {"changelog_message":"TrueUp plan 1 by tester","device_type":11,"name":"LPU 8","position":"8"}`,
	}, nb.writesReceived()); diff != "" {
		t.Errorf("writes (-want +got):\n%s", diff)
	}
	// run show gives what became of each operation.
	r = runCLIApp(t, nil, configure, env, "run", "show", "1")
	for _, want := range []string{
		"It was applied, ending at ",
		"update   device type Huawei / NE8000-X8 #11  lib device-types/Huawei/NE8000-X8.yaml\n" +
			"           with 1 module bay template created\n" +
			"           u_height  15.5 → 16\n" +
			"           applied\n",
	} {
		if r.code != exitOK || !strings.Contains(r.stdout, want) || strings.Contains(r.stdout, "Apply it with") {
			t.Errorf("run show 1: exit code %d, printed\n%s\nwant it to hold\n%s", r.code, r.stdout, want)
		}
	}
	// Applied, it can't be applied again.
	r = runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, "plan 1 is applied, and can't be applied") {
		t.Errorf("apply 1 again: exit code %d\nstderr: %s", r.code, r.stderr)
	}
}

func TestApplyJSON(t *testing.T) {
	t.Parallel()
	nb, env, dataDir, configure := planned(t)
	out := runApplyJSON(t, configure, env, exitOK, "apply", "1")
	if !out.OK || out.Plan == nil || out.Plan.ID != 1 || out.Plan.Run != 1 || out.Plan.State != store.PlanApplied ||
		out.Plan.Target.URL != nb.srv.URL || out.Plan.Target.Branch != nil || out.Plan.Change == nil || *out.Plan.Change != "CHG-1" ||
		out.Approver != "tester" || out.Stopped != nil || len(out.Recovered) != 0 || len(out.Warnings) != 0 {
		t.Errorf("apply 1 = %+v", out)
	}
	if diff := cmp.Diff([]string{
		"1 update dcim.devicetype succeeded #11",
		`2 create dcim.modulebaytemplate module_bays["LPU 8"] succeeded #1002`,
	}, opResults(out.Operations)); diff != "" {
		t.Errorf("operations (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]int{store.OpSucceeded: 2}, out.Counts); diff != "" {
		t.Errorf("counts (-want +got):\n%s", diff)
	}
	for _, op := range out.Operations {
		if op.RequestID != nil || op.Error != nil {
			t.Errorf("operation %d = %+v", op.Seq, op)
		}
	}
	// The apply is audited: the plan, as its approver's, and each write.
	page := auditLog(t, env, "--plan", "1")
	var got []string
	for _, e := range page.Events {
		got = append(got, e.Action+" "+e.Result)
	}
	if diff := cmp.Diff([]string{
		"run.started succeeded", "plan.built succeeded", "plan.applied started",
		"object.updated started", "object.updated succeeded",
		"object.created started", "object.created succeeded",
		"plan.applied succeeded",
	}, got); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
	if p, _ := storedPlan(t, dataDir, 1); p.State != store.PlanApplied || p.Apply.EndedAt.IsZero() {
		t.Errorf("plan = %+v", p.Apply)
	}
}

func TestApplyRefuses(t *testing.T) {
	t.Parallel()
	nb, env, dataDir, configure := planned(t)
	// A second plan supersedes the first.
	runPlanJSON(t, configure, env, exitOK, "plan")
	for _, c := range []struct {
		name   string
		env    []string
		args   []string
		code   int
		stderr string
	}{
		{"no plan", env, []string{"apply"}, exitUsage, "name the plan to apply by its number"},
		{"two plans", env, []string{"apply", "1", "2"}, exitUsage, "name the plan to apply by its number"},
		{"recover with a plan", env, []string{"apply", "--recover", "2"}, exitUsage, "--recover recovers every interrupted apply of the NetBox, and takes no plan"},
		{"not a number", env, []string{"apply", "two"}, exitUsage, `a plan is chosen by its ID, a whole number above 0, not "two"`},
		{"not recorded", env, []string{"apply", "9"}, exitApplyNothing, "plan 9 isn't recorded"},
		{"superseded", env, []string{"apply", "1"}, exitApplyNothing, "plan 1 is superseded, and can't be applied: its run's latest plan is 2"},
		{"another NetBox", withEnv(env, "TRUEUP_NETBOX_URL", "http://192.0.2.1"), []string{"apply", "2"}, exitApplyNothing, "plan 2 is of NetBox " + nb.srv.URL + ", not http://192.0.2.1"},
		{"main protected", append(slices.Clone(env), "TRUEUP_NETBOX_BRANCHING=true"), []string{"apply", "2"}, exitUsage, "plan 2 is of main, which netbox.protect_main protects"},
	} {
		r := runCLIApp(t, nil, configure, c.env, c.args...)
		if r.code != c.code || !strings.Contains(r.stderr, c.stderr) {
			t.Errorf("%s: %q: exit code %d, want %d\nstderr: %s\nwant it to hold %q", c.name, c.args, r.code, c.code, r.stderr, c.stderr)
		}
	}
	// A plan another release built, or that read another release of NetBox,
	// no longer holds.
	setRelease(t, dataDir, 2, "v0.0.1")
	r := runCLIApp(t, nil, configure, env, "apply", "2")
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, "plan 2 no longer holds: release v0.0.1 built it, and this is "+version.String()+"; plan again") {
		t.Errorf("apply 2, another release's: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	setRelease(t, dataDir, 2, version.String())
	nb.mu.Lock()
	nb.version = "4.7.3"
	nb.mu.Unlock()
	r = runCLIApp(t, nil, configure, env, "apply", "2")
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, "plan 2 no longer holds: it read NetBox 4.7.2, which is 4.7.3 now; plan again") {
		t.Errorf("apply 2, NetBox upgraded: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	nb.mu.Lock()
	nb.version = ""
	nb.mu.Unlock()
	if w := nb.writesReceived(); len(w) != 0 {
		t.Errorf("writes = %q", w)
	}
	// A plan whose link changed since is stale: nothing is written, and
	// the plan stays ready.
	runLinks(t, configure, env, exitOK, "unlink", "--model", "NE8000-X8")
	r = runCLIApp(t, nil, configure, env, "apply", "2")
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, "plan 2 is stale, so nothing was written: link #3") || !strings.HasSuffix(r.stderr, "has gone; plan again\n") {
		t.Errorf("apply 2, unlinked: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if w := nb.writesReceived(); len(w) != 0 {
		t.Errorf("writes = %q", w)
	}
	shown := runPlanJSON(t, configure, env, exitOK, "run", "show")
	if *shown.Plan.ID != 2 || shown.Plan.State != store.PlanReady {
		t.Errorf("run show = %+v", shown.Plan)
	}
	if page := auditLog(t, env, "--action", "plan.applied"); len(page.Events) != 0 {
		t.Errorf("plan.applied events = %+v", page.Events)
	}
}

func TestApplyStops(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// refuse answers the first write, or nil for the fake to make it;
		// edit changes NetBox before the apply.
		refuse  func(method, path string) (int, any, bool)
		edit    func(nb *compareNetBox)
		code    int
		state   string
		reason  string
		results []string
		hint    bool
	}{
		{
			name: "changed since",
			edit: func(nb *compareNetBox) {
				nb.mu.Lock()
				defer nb.mu.Unlock()
				nb.deviceTypes[1]["last_updated"] = "2026-12-01T09:00:00.000001Z"
			},
			code: exitApplyStopped, state: store.PlanStale, reason: store.StopStale,
			results: []string{"1 update dcim.devicetype stale #11", `2 create dcim.modulebaytemplate module_bays["LPU 8"] -`},
		},
		{
			name: "a value refused",
			refuse: func(method, _ string) (int, any, bool) {
				return http.StatusBadRequest, map[string]any{"u_height": []string{"Ensure this value is less than or equal to 10."}}, method == http.MethodPatch
			},
			code: exitApplyStopped, state: store.PlanFailed, reason: store.StopRefused,
			results: []string{"1 update dcim.devicetype refused #11", `2 create dcim.modulebaytemplate module_bays["LPU 8"] -`},
		},
		{
			name: "main protected, as a 400",
			refuse: func(string, string) (int, any, bool) {
				return http.StatusBadRequest, map[string]any{"detail": "Changes directly to main are not permitted."}, true
			},
			code: exitApplyStopped, state: store.PlanFailed, reason: store.StopRefused, hint: true,
			results: []string{"1 update dcim.devicetype refused #11", `2 create dcim.modulebaytemplate module_bays["LPU 8"] -`},
		},
		{
			name: "main protected, as a 403",
			refuse: func(method, _ string) (int, any, bool) {
				return http.StatusForbidden, map[string]any{"detail": "Changes directly to main are not permitted."}, method == http.MethodPost
			},
			code: exitApplyStopped, state: store.PlanFailed, reason: store.StopRefused, hint: true,
			results: []string{"1 update dcim.devicetype succeeded #11", `2 create dcim.modulebaytemplate module_bays["LPU 8"] refused`},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			nb, env, _, configure := planned(t)
			nb.refuseWrite = c.refuse
			if c.edit != nil {
				c.edit(nb)
			}
			out := runApplyJSON(t, configure, env, c.code, "apply", "1")
			if out.OK || out.Plan.State != c.state || out.Stopped == nil || out.Stopped.Reason != c.reason {
				t.Errorf("apply 1 = %+v, stopped %+v", out, out.Stopped)
			}
			if diff := cmp.Diff(c.results, opResults(out.Operations)); diff != "" {
				t.Errorf("operations (-want +got):\n%s", diff)
			}
			notReached := 0
			for _, r := range c.results {
				if strings.HasSuffix(r, " -") {
					notReached++
				}
			}
			if out.Counts["not_reached"] != notReached {
				t.Errorf("counts = %v, want %d not reached", out.Counts, notReached)
			}
			hinted := slices.ContainsFunc(out.Warnings, func(w warningJSON) bool { return strings.Contains(w.Message, "protect_main") })
			if hinted != c.hint {
				t.Errorf("warnings = %+v, want the protection hint: %t", out.Warnings, c.hint)
			}
			// Stopped, the plan can't be applied again: plan again.
			r := runCLIApp(t, nil, configure, env, "apply", "1")
			if r.code != exitApplyNothing {
				t.Errorf("apply 1 again: exit code %d\nstderr: %s", r.code, r.stderr)
			}
		})
	}
}

// An interrupt before anything is written leaves the plan ready; one
// between writes stops the apply before the next, the plan failed, and
// apply exits with 1.
func TestApplyStoppedAsAsked(t *testing.T) {
	t.Parallel()
	t.Run("before writing", func(t *testing.T) {
		t.Parallel()
		nb, env, _, configure := planned(t)
		stop := make(chan struct{})
		close(stop)
		r := runCLIApp(t, nil, func(a *app) { configure(a); a.stopApply = stop }, env, "apply", "1")
		if r.code != exitFailure || !strings.Contains(r.stderr, "plan 1 wasn't applied: stopped, as asked, before anything was written") || len(nb.writesReceived()) != 0 {
			t.Errorf("apply 1: exit code %d, %d writes\nstderr: %s", r.code, len(nb.writesReceived()), r.stderr)
		}
		if shown := runPlanJSON(t, configure, env, exitOK, "run", "show"); shown.Plan.State != store.PlanReady {
			t.Errorf("plan 1 is %s", shown.Plan.State)
		}
	})
	t.Run("between writes", func(t *testing.T) {
		t.Parallel()
		nb, env, _, configure := planned(t)
		stop := make(chan struct{})
		var once sync.Once
		nb.refuseWrite = func(string, string) (int, any, bool) {
			once.Do(func() { close(stop) })
			return 0, nil, false
		}
		out := runApplyJSON(t, func(a *app) { configure(a); a.stopApply = stop }, env, exitFailure, "apply", "1")
		if out.Plan.State != store.PlanFailed || out.Stopped == nil || out.Stopped.Reason != store.StopStopped || *out.Stopped.At != 2 {
			t.Errorf("apply 1 = %+v, stopped %+v", out.Plan, out.Stopped)
		}
		if diff := cmp.Diff([]string{"1 update dcim.devicetype succeeded #11", `2 create dcim.modulebaytemplate module_bays["LPU 8"] -`}, opResults(out.Operations)); diff != "" {
			t.Errorf("operations (-want +got):\n%s", diff)
		}
	})
	t.Run("between writes, as text", func(t *testing.T) {
		t.Parallel()
		nb, env, _, configure := planned(t)
		stop := make(chan struct{})
		var once sync.Once
		nb.refuseWrite = func(string, string) (int, any, bool) {
			once.Do(func() { close(stop) })
			return 0, nil, false
		}
		r := runCLIApp(t, nil, func(a *app) { configure(a); a.stopApply = stop }, env, "apply", "1")
		want := "partly   device type Huawei / NE8000-X8 #11  1 of 2 operations succeeded; the rest weren't reached\n"
		if r.code != exitFailure || !strings.Contains(r.stdout, want) {
			t.Errorf("apply 1: exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
		}
	})
}

func TestApplyStoppedText(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := planned(t)
	nb.refuseWrite = func(method, _ string) (int, any, bool) {
		return http.StatusBadRequest, map[string]any{"detail": "Changes directly to main are not permitted."}, method == http.MethodPost
	}
	r := runCLIApp(t, nil, configure, env, "apply", "1")
	want := "Stopped applying plan 1 of run 1 to main of " + nb.srv.URL + ", approved by tester, change CHG-1, at operation 2 of 2, since NetBox refused a write: "
	for _, w := range []string{
		want,
		"\nstopped  device type Huawei / NE8000-X8 #11  at operation 2, which refused: ",
		"\nDone: 1 operation. Not reached: 0.\n",
		"What was written is recorded: plan again with 'netbox-trueup-ai plan', and apply the new plan.\n",
		"\nWarnings:\n  Main may be protected, as NetBox Changes' protect_main protects it, so that every change goes through a branch.",
	} {
		if r.code != exitApplyStopped || !strings.Contains(r.stdout, w) {
			t.Errorf("apply 1: exit code %d, printed\n%s\nwant it to hold\n%s", r.code, r.stdout, w)
		}
	}
	if !strings.Contains(r.stderr, "Error: plan 1 stopped at operation 2: ") || !strings.Contains(r.stderr, ". Main may be protected") {
		t.Errorf("stderr: %s", r.stderr)
	}
}

func TestApplyWhileAnotherApplies(t *testing.T) {
	t.Parallel()
	nb, env, dataDir, configure := planned(t)
	s := openStoreIn(t, dataDir)
	lock, err := s.LockApply(t.Context(), nb.srv.URL)
	if err != nil {
		t.Fatalf("LockApply: %v", err)
	}
	defer func() { _ = lock.Unlock() }()
	r := runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, "another apply of this NetBox is running") {
		t.Errorf("apply 1: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if w := nb.writesReceived(); len(w) != 0 {
		t.Errorf("writes = %q", w)
	}
}

// settleWaits makes apply record the waits before it settles a write, rather
// than wait them.
func settleWaits(configure func(*app)) (func(*app), func() []time.Duration) {
	var mu sync.Mutex
	var waits []time.Duration
	return func(a *app) {
			configure(a)
			a.settleSleep = func(_ context.Context, d time.Duration) error {
				mu.Lock()
				defer mu.Unlock()
				waits = append(waits, d)
				return nil
			}
		}, func() []time.Duration {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(waits)
		}
}

func TestApplyRecovers(t *testing.T) {
	t.Parallel()
	nb, env, dataDir, configure := planned(t)
	configure, waits := settleWaits(configure)
	// Nothing to recover.
	r := runCLIApp(t, nil, configure, env, "apply", "--recover")
	if want := "No apply of " + nb.srv.URL + " was interrupted: there is nothing to recover.\n"; r.code != exitOK || r.stdout != want {
		t.Errorf("apply --recover: exit code %d, stdout %q, want %q\nstderr: %s", r.code, r.stdout, want, r.stderr)
	}
	// An apply interrupted as its update was sent, which NetBox never got.
	interrupt(t, dataDir, 1)
	r = runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitApplyStopped || !strings.Contains(r.stdout, "Recovered plan 1 of run 1 to main of "+nb.srv.URL+", whose apply was interrupted: it is failed now.\n"+
		"  operation 1, update device type: wasn't made: ") {
		t.Errorf("apply 1, interrupted: exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	if w := nb.writesReceived(); len(w) != 0 {
		t.Errorf("writes = %q", w)
	}
	// It waited, from the write's start, for the client's timeout,
	// netbox.timeout, to have ended it, and to settle.
	if w := waits(); len(w) != 1 || w[0] <= apply.DefaultSettle+25*time.Second || w[0] > apply.DefaultSettle+30*time.Second {
		t.Errorf("recovery waited %v", w)
	}
	page := auditLog(t, env, "--action", "plan.recovered")
	if len(page.Events) != 1 || *page.Events[0].PlanID != 1 {
		t.Errorf("plan.recovered events = %+v", page.Events)
	}

	// --recover recovers another plan's interrupted apply, and applies
	// nothing.
	runPlanJSON(t, configure, env, exitOK, "plan")
	interrupt(t, dataDir, 2)
	out := runApplyJSON(t, configure, env, exitOK, "apply", "--recover")
	if !out.OK || out.Plan != nil || len(out.Recovered) != 1 || out.Recovered[0].Plan.ID != 2 || out.Recovered[0].Plan.State != store.PlanFailed ||
		out.Recovered[0].Stopped == nil || out.Recovered[0].Stopped.Reason != store.StopInterrupted {
		t.Errorf("apply --recover = %+v", out)
	}
	if diff := cmp.Diff([]string{"1 update dcim.devicetype not_made #11"}, opResults(out.Recovered[0].Operations)); diff != "" {
		t.Errorf("recovered (-want +got):\n%s", diff)
	}
}

// A plan whose every write was made and recorded, but not its end, is
// recovered as applied: apply says so, with 0, and writes nothing.
func TestApplyRecoversAnApplyThatWroteEverything(t *testing.T) {
	t.Parallel()
	nb, env, dataDir, configure := planned(t)
	interruptAfterWriting(t, dataDir, 1)
	out := runApplyJSON(t, configure, env, exitOK, "apply", "1")
	if !out.OK || out.Plan == nil || out.Plan.State != store.PlanApplied || out.Stopped != nil ||
		len(out.Recovered) != 1 || out.Recovered[0].Plan.State != store.PlanApplied || out.Recovered[0].Stopped != nil {
		t.Errorf("apply 1 = %+v", out)
	}
	if diff := cmp.Diff(map[string]int{store.OpSucceeded: 2}, out.Counts); diff != "" {
		t.Errorf("counts (-want +got):\n%s", diff)
	}
	if w := nb.writesReceived(); len(w) != 0 {
		t.Errorf("writes = %q", w)
	}
}

// interrupt begins applying plan planID, and records its first operation as
// started, as an apply killed while it was sent leaves it.
func interrupt(t *testing.T, dataDir string, planID int64) {
	t.Helper()
	s := openStoreIn(t, dataDir)
	p := beginApplying(t, s, planID)
	startWrite(t, s, planID, p.Operations[0])
}

// interruptAfterWriting begins applying plan planID, and records each of its
// operations as made, as an apply whose end couldn't be recorded leaves it.
func interruptAfterWriting(t *testing.T, dataDir string, planID int64) {
	t.Helper()
	s := openStoreIn(t, dataDir)
	p := beginApplying(t, s, planID)
	for _, op := range p.Operations {
		d := store.WriteDone{Seq: op.Seq, Result: store.OpSucceeded}
		if op.Kind != "link" {
			action, event := startWrite(t, s, planID, op)
			d.Event = &audit.Event{By: testBy, Action: action, Result: audit.Succeeded, Completes: event, PlanID: planID, Details: json.RawMessage(`{}`)}
		}
		if op.Kind == "create" {
			d.WrittenID = 2000 + op.Seq
		}
		if _, err := s.CompleteWrites(t.Context(), testBy, store.WritesDone{PlanID: planID, Writes: []store.WriteDone{d}}); err != nil {
			t.Fatalf("CompleteWrites: %v", err)
		}
	}
}

// beginApplying begins applying plan planID, as apply does once the plan
// holds, and returns the plan.
func beginApplying(t *testing.T, s store.Store, planID int64) store.Plan {
	t.Helper()
	p, err := s.Plan(t.Context(), planID)
	if err != nil {
		t.Fatal(err)
	}
	runs, err := s.Runs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	url := runs[slices.IndexFunc(runs, func(r store.Run) bool { return r.ID == p.RunID })].NetBoxURL
	if _, err := s.BeginApply(t.Context(), store.ApplyStart{
		PlanID: planID, NetBoxURL: url, Verify: func(store.ApplyState) error { return nil },
		Event: audit.Event{By: testBy, Action: audit.PlanApplied, Result: audit.Started, PlanID: planID, Details: json.RawMessage(`{}`)},
	}); err != nil {
		t.Fatalf("BeginApply: %v", err)
	}
	return p
}

// startWrite records operation op of plan planID as started, and returns
// its event's action and ID.
func startWrite(t *testing.T, s store.Store, planID int64, op store.PlanOperation) (audit.Action, int64) {
	t.Helper()
	action := audit.ObjectUpdated
	if op.Kind == "create" {
		action = audit.ObjectCreated
	}
	events, err := s.StartWrites(t.Context(), store.WritesStart{
		PlanID: planID, Seqs: []int64{op.Seq},
		Events: []audit.Event{{By: testBy, Action: action, Result: audit.Started, PlanID: planID, Details: json.RawMessage(`{}`)}},
	})
	if err != nil {
		t.Fatalf("StartWrites: %v", err)
	}
	return action, events[0]
}

func TestHistory(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := planned(t)
	runApplyJSON(t, configure, env, exitOK, "apply", "1")
	r := runCLIApp(t, nil, configure, env, "history")
	for _, want := range []string{
		"Plan 1 of run 1, main of " + nb.srv.URL + ", approved by tester, change CHG-1\n",
		"     1  update device type Huawei / NE8000-X8 #11  succeeded\n        u_height  15.5 → 16\n",
		"     2  create module bay template module_bays[\"LPU 8\"] of Huawei / NE8000-X8 #1002  succeeded\n",
	} {
		if r.code != exitOK || !strings.Contains(r.stdout, want) {
			t.Errorf("history: exit code %d, printed\n%s\nwant it to hold\n%s", r.code, r.stdout, want)
		}
	}
	for _, c := range []struct {
		args []string
		want []int64
		more bool
	}{
		{nil, []int64{1, 2}, false},
		{[]string{"lib"}, []int64{1, 2}, false},
		{[]string{"other"}, nil, false},
		{[]string{"--model", "NE8000-X8"}, []int64{1, 2}, false},
		{[]string{"--model", "GS105"}, nil, false},
		{[]string{"--manufacturer", "Netgear"}, nil, false},
		{[]string{"--plan", "1"}, []int64{1, 2}, false},
		{[]string{"--plan", "2"}, nil, false},
		{[]string{"--change", "CHG-1"}, []int64{1, 2}, false},
		{[]string{"--limit", "1"}, []int64{2}, true},
		{[]string{"--limit", "1", "--model", "NE8000-X8"}, []int64{2}, true},
		{[]string{"--until", "2000-01-01T00:00:00Z"}, nil, false},
	} {
		r := runCLIApp(t, nil, configure, env, append([]string{"history", "-o", "json"}, c.args...)...)
		var out historyJSON
		if err := json.Unmarshal([]byte(r.stdout), &out); r.code != exitOK || err != nil {
			t.Fatalf("history %q: exit code %d, %v\nstderr: %s", c.args, r.code, err, r.stderr)
		}
		var seqs []int64
		for _, w := range out.Writes {
			seqs = append(seqs, w.Seq)
		}
		if !cmp.Equal(c.want, seqs) || out.More != c.more {
			t.Errorf("history %q = %v, more %t; want %v, more %t", c.args, seqs, out.More, c.want, c.more)
		}
	}
	r = runCLIApp(t, nil, configure, env, "history", "-o", "json", "--plan", "1")
	for _, want := range []string{
		`"plan":1,"run":1,"target":{"url":"` + nb.srv.URL + `","branch":null},"change":"CHG-1","approver":"tester","seq":1,"kind":"update","object_type":"dcim.devicetype","object":{"manufacturer":{"name":"Huawei"},"model":"NE8000-X8"},"name":"Huawei / NE8000-X8","path":"","netbox_id":11,"result":"succeeded","error":null,"request_id":null,"changes":[{"path":"u_height","before":15.5,"after":16}],"source":"lib","file":"device-types/Huawei/NE8000-X8.yaml"}`,
	} {
		if !strings.Contains(compactJSON(t, r.stdout), want) {
			t.Errorf("history -o json printed\n%s\nwant it to hold\n%s", r.stdout, want)
		}
	}
	if r := runCLIApp(t, nil, configure, env, "history", "--limit", "-1"); r.code != exitUsage {
		t.Errorf("history --limit -1: exit code %d", r.code)
	}
	// With GS105 written since, the latest write of NE8000-X8 is still its
	// latest, and there are more.
	nb.mu.Lock()
	nb.deviceTypes[0]["is_full_depth"] = true
	nb.mu.Unlock()
	runPlanJSON(t, configure, env, exitOK, "plan")
	runApplyJSON(t, configure, env, exitOK, "apply", "2")
	for _, c := range []struct {
		args  []string
		plans []int64
		more  bool
	}{
		{[]string{"--limit", "1", "--model", "NE8000-X8"}, []int64{1}, true},
		{[]string{"--model", "GS105"}, []int64{2}, false},
	} {
		r := runCLIApp(t, nil, configure, env, append([]string{"history", "-o", "json"}, c.args...)...)
		var out historyJSON
		if err := json.Unmarshal([]byte(r.stdout), &out); r.code != exitOK || err != nil {
			t.Fatalf("history %q: exit code %d, %v\nstderr: %s", c.args, r.code, err, r.stderr)
		}
		var plans []int64
		for _, w := range out.Writes {
			plans = append(plans, w.Plan)
		}
		if !cmp.Equal(c.plans, plans) || out.More != c.more {
			t.Errorf("history %q: plans %v, more %t; want %v, more %t", c.args, plans, out.More, c.plans, c.more)
		}
	}
}

// openStoreInPlan reads plan planID from the database in dataDir.
func openStoreInPlan(t *testing.T, dataDir string, planID int64) store.Plan {
	t.Helper()
	p, err := openStoreIn(t, dataDir).Plan(t.Context(), planID)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// setRelease records plan planID as built by release.
func setRelease(t *testing.T, dataDir string, planID int64, release string) {
	t.Helper()
	execIn(t, dataDir, "UPDATE plans SET release = ? WHERE id = ?", release, planID)
}

// execIn runs a statement in the database in dataDir, to record what the
// store's methods wouldn't.
func execIn(t *testing.T, dataDir, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dataDir, engine.DefaultFile))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

// openStoreIn opens the database in dataDir, closing it when the test ends.
func openStoreIn(t *testing.T, dataDir string) store.Store {
	t.Helper()
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestApplyInABranch(t *testing.T) {
	t.Parallel()
	// NetBox has neither Huawei nor its NE8000-X8, which are requested.
	netgear := nbManufacturer(1, "Netgear", "netgear")
	nb := newCompareNetBox(t, []map[string]any{netgear}, []map[string]any{
		nbDeviceType(10, netgear, "GS105", "netgear-gs105", map[string]any{"is_full_depth": false}),
	})
	withBranches(nb)
	nb.writes = true
	nb.branchManufacturers, nb.branchDeviceTypes = slices.Clone(nb.manufacturers), slices.Clone(nb.deviceTypes)
	env, _, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitOK, "import", "--model", "NE8000-X8")
	env = append(env, "TRUEUP_NETBOX_BRANCHING=true")
	runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "lab")

	// A client in the branch that can't be made, here since something drops
	// the branch's header, writes nothing and leaves the plan ready.
	nb.mu.Lock()
	nb.dropBranchHeader = true
	nb.mu.Unlock()
	r := runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitFailure || !strings.Contains(r.stderr, "X-NetBox-Branch") || len(nb.writesReceived()) != 0 {
		t.Errorf("apply 1, the header dropped: exit code %d, %d writes\nstderr: %s", r.code, len(nb.writesReceived()), r.stderr)
	}
	if shown := runPlanJSON(t, configure, env, exitOK, "run", "show", "--branch", "lab"); shown.Plan.State != store.PlanReady {
		t.Errorf("plan 1 is %s, the header dropped", shown.Plan.State)
	}
	nb.mu.Lock()
	nb.dropBranchHeader = false
	nb.mu.Unlock()
	// With netbox.branching off, a branch's plan isn't applied; with the
	// branch not ready, nothing is written.
	r = runCLIApp(t, nil, configure, slices.Clone(env[:len(env)-1]), "apply", "1")
	if r.code != exitUsage || !strings.Contains(r.stderr, "plan 1 is of branch lab, and netbox.branching is off") {
		t.Errorf("apply 1, branching off: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	nb.mu.Lock()
	nb.branches[0]["status"] = choice("syncing")
	nb.mu.Unlock()
	r = runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, "plan 1 can't be applied now: branch lab is syncing, not ready") {
		t.Errorf("apply 1, the branch syncing: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	nb.mu.Lock()
	nb.branches[0]["status"] = choice("ready")
	// Nor when the branch doesn't hold a type the plan writes, or what it
	// holds can't be read: both are found out before the plan is marked
	// applying, not as the first write is sent.
	nb.unbranched = []string{"dcim.modulebaytemplate"}
	nb.mu.Unlock()
	r = runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, "plan 1 can't be applied in branch lab: ") ||
		!strings.Contains(r.stderr, `branch "lab" doesn't hold dcim.modulebaytemplate, since`) {
		t.Errorf("apply 1, the branch without module bay templates: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	nb.mu.Lock()
	nb.unbranched = nil
	nb.onBranchable = func(w http.ResponseWriter) bool {
		w.WriteHeader(http.StatusNotFound)
		return true
	}
	nb.mu.Unlock()
	r = runCLIApp(t, nil, configure, env, "apply", "1")
	if r.code != exitFailure || !strings.Contains(r.stderr, "write through branch lab: read the models netbox-branching branches: ") {
		t.Errorf("apply 1, what the branch holds unread: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	nb.mu.Lock()
	nb.onBranchable = nil
	nb.mu.Unlock()
	if shown := runPlanJSON(t, configure, env, exitOK, "run", "show", "--branch", "lab"); shown.Plan.State != store.PlanReady {
		t.Errorf("plan 1 is %s, the branch's models refused or unread", shown.Plan.State)
	}
	if page := auditLog(t, env, "--action", "plan.applied"); len(page.Events) != 0 {
		t.Errorf("plan.applied events before any apply = %+v", page.Events)
	}
	if len(nb.writesReceived()) != 0 {
		t.Errorf("writes = %q", nb.writesReceived())
	}

	out := runApplyJSON(t, configure, env, exitOK, "apply", "1")
	open := store.BranchOpen
	lab := &runBranchJSON{ID: 1, Name: "lab", SchemaID: "abcd1234", State: &open}
	if !out.OK || out.Plan.State != store.PlanApplied || !cmp.Equal(out.Plan.Target.Branch, lab) || out.Counts[store.OpSucceeded] != 20 {
		t.Errorf("apply 1 = %+v", out)
	}
	// Every write is in the branch: the manufacturer, the device type, and
	// its 18 templates in one request.
	var writes []string
	for _, w := range nb.writesReceived() {
		method, rest, _ := strings.Cut(w, " ")
		path, _, _ := strings.Cut(rest, " {")
		path, _, _ = strings.Cut(path, " [")
		writes = append(writes, method+" "+path)
	}
	if diff := cmp.Diff([]string{
		"POST /api/dcim/manufacturers/ in abcd1234",
		"POST /api/dcim/device-types/ in abcd1234",
		"POST /api/dcim/module-bay-templates/ in abcd1234",
	}, writes); diff != "" {
		t.Errorf("writes (-want +got):\n%s", diff)
	}
	// The links serve only the branch, which alone holds the objects: main
	// sees the device type requested still.
	r = runCLIApp(t, nil, configure, env, "links")
	for _, want := range []string{" in branch abcd1234"} {
		if r.code != exitOK || strings.Count(r.stdout, want) != 2 {
			t.Errorf("links: exit code %d, printed\n%s\nwant 2 of %q", r.code, r.stdout, want)
		}
	}
	// Abandoned, the branch's run gives them back: the request is a
	// request again, and the manufacturer's link, which nothing requested,
	// goes.
	r = runCLIApp(t, nil, configure, env, "run", "abandon", "--branch", "lab")
	want := "Abandoned run 1: branch lab (abcd1234) of " + nb.srv.URL + "; it had no plan ready.\n" +
		"Link #1 to Huawei / NE8000-X8, which only the branch held, was requested again.\n" +
		"Link #2 to Huawei, which only the branch held, was removed, since nothing requested it.\n"
	if r.code != exitOK || r.stdout != want {
		t.Errorf("run abandon: exit code %d\nstdout: %s\nwant: %s\nstderr: %s", r.code, r.stdout, want, r.stderr)
	}
	page := auditLog(t, env, "--action", "link.reverted", "--action", "link.removed")
	if len(page.Events) != 2 {
		t.Errorf("events = %+v", page.Events)
	}
	for _, e := range page.Events {
		if e.Object == nil || (*e.Object != "Huawei / NE8000-X8" && *e.Object != "Huawei") {
			t.Errorf("event %s names %v", e.Action, e.Object)
		}
	}
}

func TestApplyingRefusesChanges(t *testing.T) {
	t.Parallel()
	_, env, dataDir, configure := planned(t)
	interrupt(t, dataDir, 1)
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"import", "--existing"}, exitLinksProblems},
		{[]string{"unlink", "--model", "NE8000-X8"}, exitLinksProblems},
		{[]string{"plan"}, exitPlanNothing},
		{[]string{"run", "finish"}, exitNoOpenRun},
		{[]string{"run", "abandon"}, exitNoOpenRun},
	} {
		r := runCLIApp(t, nil, configure, env, c.args...)
		if r.code != c.code || !strings.Contains(r.stderr, "a plan of this NetBox is being applied, or its apply was interrupted") ||
			!strings.Contains(r.stderr, "recover it with 'netbox-trueup-ai apply --recover'") {
			t.Errorf("%q: exit code %d, want %d\nstderr: %s", c.args, r.code, c.code, r.stderr)
		}
	}
}

// branchPlanned plans, in branch lab, the NE8000-X8 requested, which NetBox
// hasn't got, with NetBox taking writes.
func branchPlanned(t *testing.T) (nb *compareNetBox, env []string, dataDir string, configure func(*app)) {
	t.Helper()
	netgear := nbManufacturer(1, "Netgear", "netgear")
	nb = newCompareNetBox(t, []map[string]any{netgear}, []map[string]any{
		nbDeviceType(10, netgear, "GS105", "netgear-gs105", map[string]any{"is_full_depth": false}),
	})
	withBranches(nb)
	nb.writes = true
	nb.branchManufacturers, nb.branchDeviceTypes = slices.Clone(nb.manufacturers), slices.Clone(nb.deviceTypes)
	env, dataDir, _, configure = compareEnv(t, nb)
	runLinks(t, configure, env, exitOK, "import", "--model", "NE8000-X8")
	env = append(env, "TRUEUP_NETBOX_BRANCHING=true")
	runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "lab")
	return nb, env, dataDir, configure
}

// A write in a branch that NetBox refuses as a request isn't main's
// protection: no hint says so.
func TestApplyInABranchRefusedHintsNothing(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := branchPlanned(t)
	nb.refuseWrite = func(string, string) (int, any, bool) {
		return http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."}, true
	}
	out := runApplyJSON(t, configure, env, exitApplyStopped, "apply", "1")
	hinted := slices.ContainsFunc(out.Warnings, func(w warningJSON) bool { return strings.Contains(w.Message, "protect_main") })
	if out.Stopped == nil || out.Stopped.Reason != store.StopRefused || hinted {
		t.Errorf("apply 1 = %+v, stopped %+v", out, out.Stopped)
	}
}

// Recovering an apply in a branch merged, archived or deleted reads main,
// which holds what the branch wrote only if it was merged: a write main
// hasn't got wasn't made. A branch deleted can't say whether it was merged,
// so a write main holds is uncertain. A branch that isn't ready, or
// netbox.branching off, stops recovery.
func TestApplyRecoversInABranch(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		status string
		merged bool
		want   string
	}{
		{status: "gone", want: "1 create dcim.manufacturer not_made"},
		{status: "gone", merged: true, want: "1 create dcim.manufacturer uncertain"},
		{status: "merged", merged: true, want: "1 create dcim.manufacturer succeeded #5"},
		{status: "archived", want: "1 create dcim.manufacturer not_made"},
	} {
		t.Run(fmt.Sprintf("%s, merged %t", c.status, c.merged), func(t *testing.T) {
			t.Parallel()
			nb, env, dataDir, configure := branchPlanned(t)
			configure, _ = settleWaits(configure)
			interrupt(t, dataDir, 1)
			var sent struct{ Name, Slug string }
			if err := json.Unmarshal(openStoreInPlan(t, dataDir, 1).Operations[0].Body, &sent); err != nil {
				t.Fatal(err)
			}
			nb.mu.Lock()
			if c.status == "gone" {
				nb.branches = nb.branches[1:]
			} else {
				nb.branches[0]["status"] = choice(c.status)
			}
			if c.merged {
				nb.manufacturers = append(nb.manufacturers, nbManufacturer(5, sent.Name, sent.Slug))
			}
			nb.mu.Unlock()
			out := runApplyJSON(t, configure, env, exitOK, "apply", "--recover")
			if len(out.Recovered) != 1 || out.Recovered[0].Plan.State != store.PlanFailed {
				t.Fatalf("apply --recover = %+v", out)
			}
			if diff := cmp.Diff([]string{c.want}, opResults(out.Recovered[0].Operations)); diff != "" {
				t.Errorf("recovered (-want +got):\n%s", diff)
			}
			// plan.recovered says whether the branch had gone.
			var details struct {
				BranchGone *bool `json:"branch_gone"`
			}
			page := auditLog(t, env, "--action", "plan.recovered")
			if len(page.Events) != 1 || json.Unmarshal(page.Events[0].Details, &details) != nil || details.BranchGone == nil || *details.BranchGone != (c.status == "gone") {
				t.Errorf("plan.recovered events = %+v", page.Events)
			}
		})
	}
	t.Run("not ready", func(t *testing.T) {
		t.Parallel()
		nb, env, dataDir, configure := branchPlanned(t)
		interrupt(t, dataDir, 1)
		nb.mu.Lock()
		nb.branches[0]["status"] = choice("failed")
		nb.mu.Unlock()
		r := runCLIApp(t, nil, configure, env, "apply", "--recover")
		if r.code != exitFailure || !strings.Contains(r.stderr, "branch lab is failed: recover it once the branch is ready again, merged or deleted") {
			t.Errorf("apply --recover: exit code %d\nstderr: %s", r.code, r.stderr)
		}
		r = runCLIApp(t, nil, configure, slices.Clone(env[:len(env)-1]), "apply", "--recover")
		if r.code != exitUsage || !strings.Contains(r.stderr, "plan 1 is of branch lab, and netbox.branching is off: turn it on to recover it") {
			t.Errorf("apply --recover, branching off: exit code %d\nstderr: %s", r.code, r.stderr)
		}
	})
}

// A link given back that this release can't name, as of a type it doesn't
// know, is given back all the same, and run abandon says so, rather than
// failing what it did.
func TestAbandonNamesWhatItCan(t *testing.T) {
	t.Parallel()
	_, env, dataDir, configure := branchPlanned(t)
	runApplyJSON(t, configure, env, exitOK, "apply", "1")
	execIn(t, dataDir, "UPDATE links SET object_type = 'dcim.gadget' WHERE id = 2")
	execIn(t, dataDir, "UPDATE plan_operations SET object_type = 'dcim.gadget' WHERE plan_id = 1 AND seq = 1")
	r := runCLIApp(t, nil, configure, env, "run", "abandon", "--branch", "lab")
	if r.code != exitOK || !strings.Contains(r.stdout, "Link #2 to an object of type dcim.gadget, which only the branch held, was removed") ||
		!strings.Contains(r.stderr, "a link given back can't be named") {
		t.Errorf("run abandon: exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
}

// An apply that ended without recording its end says how far it had got, and
// that recovery ends it.
func TestExecuteError(t *testing.T) {
	t.Parallel()
	failed := errors.New("end an apply: the database went away")
	refused := &netbox.WriteError{Outcome: netbox.Refused, StatusCode: http.StatusForbidden}
	for _, c := range []struct {
		res  apply.Result
		want string
	}{
		{res: apply.Result{}, want: "apply plan 4: end an apply"},
		{res: apply.Result{State: store.PlanApplied}, want: "apply plan 4, once every operation was applied: end an apply"},
		{res: apply.Result{State: store.PlanFailed, StoppedAt: 2, StopError: "NetBox refused it"}, want: "apply plan 4, once it stopped at operation 2: NetBox refused it: end an apply"},
		{
			res:  apply.Result{State: store.PlanFailed, StoppedAt: 2, StopError: "NetBox refused it", Err: refused},
			want: "apply plan 4, once it stopped at operation 2: NetBox refused it. Main may be protected",
		},
	} {
		err := executeError(4, c.res, failed)
		if !errors.Is(err, failed) || !strings.HasPrefix(err.Error(), c.want) ||
			!strings.HasSuffix(err.Error(), "; the plan is left applying, and 'netbox-trueup-ai apply --recover' ends it, reading NetBox to settle any write sent but not recorded") {
			t.Errorf("executeError(%+v) = %v", c.res, err)
		}
	}
}

// An interrupt the command heard before apply listened for its own stops the
// apply before its first write, and doesn't end its context, as a first
// interrupt doesn't.
func TestApplySignalsHeardBefore(t *testing.T) {
	t.Parallel()
	parent, cancel := context.WithCancel(t.Context())
	cancel()
	a := &app{logger: slog.New(slog.DiscardHandler)}
	ctx, stop, done := a.applySignals(parent)
	defer done()
	select {
	case <-stop:
	case <-time.After(10 * time.Second):
		t.Fatal("an interrupt heard before didn't stop the apply")
	}
	if ctx.Err() != nil {
		t.Error("a first interrupt ended the apply's context")
	}
	// Heard by both handlers, it is one interrupt, not two.
	for range 20 {
		parent, cancel := context.WithCancel(t.Context())
		sig := make(chan os.Signal, 2)
		sig <- os.Interrupt
		cancel()
		a := &app{logger: slog.New(slog.DiscardHandler), interrupts: sig}
		ctx, stop, done := a.applySignals(parent)
		select {
		case <-stop:
		case <-time.After(10 * time.Second):
			t.Fatal("an interrupt heard by both didn't stop the apply")
		}
		time.Sleep(20 * time.Millisecond)
		if ctx.Err() != nil {
			t.Fatal("one interrupt, heard by both handlers, ended the apply's context")
		}
		done()
	}
}

// The types a branch must hold are those a plan's creates and updates write,
// each once: a link writes nothing, and a type this release doesn't write is
// the executor's to refuse.
func TestWrittenTypes(t *testing.T) {
	t.Parallel()
	p := store.Plan{Operations: []store.PlanOperation{
		{Seq: 1, Kind: "link", ObjectType: "dcim.manufacturer"},
		{Seq: 2, Kind: "create", ObjectType: "dcim.devicetype"},
		{Seq: 3, Kind: "create", ObjectType: "dcim.frontporttemplate"},
		{Seq: 4, Kind: "update", ObjectType: "dcim.devicetype"},
		{Seq: 5, Kind: "create", ObjectType: "dcim.widget"},
	}}
	var got []string
	for _, typ := range writtenTypes(p, dcim.Specs()) {
		got = append(got, typ.Name)
		if typ.Name == "dcim.frontporttemplate" && !slices.Contains(typ.Nested, "dcim.porttemplatemapping") {
			t.Errorf("dcim.frontporttemplate's nested models = %q", typ.Nested)
		}
	}
	if want := []string{"dcim.devicetype", "dcim.frontporttemplate"}; !slices.Equal(got, want) {
		t.Errorf("writtenTypes = %q, want %q", got, want)
	}
}

// A failure to release what applying held is a warning once the apply has
// its result, which is printed with its exit code, and an error otherwise.
func TestAfterApply(t *testing.T) {
	t.Parallel()
	release := errors.New("release the apply lock: connection reset")
	r := applyResultJSON{OK: true, Warnings: []warningJSON{}}
	if err := afterApply(&r, nil, release); err != nil || len(r.Warnings) != 1 || r.Warnings[0].Message != release.Error() || !r.OK {
		t.Errorf("afterApply after a result = %v, %+v", err, r)
	}
	failed := errors.New("plan 1: read NetBox")
	r = applyResultJSON{Warnings: []warningJSON{}}
	if err := afterApply(&r, failed, release); !errors.Is(err, failed) || !errors.Is(err, release) || len(r.Warnings) != 0 {
		t.Errorf("afterApply after an error = %v, %+v", err, r)
	}
}
