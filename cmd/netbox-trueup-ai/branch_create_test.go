package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// creating is a fake NetBox with branches that creates them, and TrueUp's
// environment for it with branch management on, waits recorded rather than
// waited.
func creating(t *testing.T) (*compareNetBox, []string, func(*app), func() []time.Duration) {
	t.Helper()
	nb := branchingNetBox(t)
	nb.createBranches = true
	configure, waits := settleWaits(func(*app) {})
	return nb, branchingEnv(t, nb, "TRUEUP_NETBOX_MANAGE_BRANCHES=true"), configure, waits
}

func runCreateJSON(t *testing.T, configure func(*app), env []string, code int, args ...string) branchCreatedJSON {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, append(append([]string{"netbox", "branches", "create"}, args...), "-o", "json")...)
	if r.code != code {
		t.Fatalf("create %q: exit code %d, want %d\nstdout: %s\nstderr: %s", args, r.code, code, r.stdout, r.stderr)
	}
	var out branchCreatedJSON
	if r.stdout != "" {
		if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
			t.Fatalf("create %q printed %q: %v", args, r.stdout, err)
		}
	}
	return out
}

func TestCreateBranch(t *testing.T) {
	t.Parallel()
	nb, env, configure, waits := creating(t)
	out := runCreateJSON(t, configure, env, exitOK, "  lab-2  ", "--change", "CHG-7")
	b := out.Branch
	if !out.OK || !out.Created || !out.Ready || b == nil || b.Name != "lab-2" || b.Status != "ready" || !b.CreatedByTrueUp ||
		out.Change == nil || *out.Change != "CHG-7" {
		t.Fatalf("create = %+v, branch %+v", out, b)
	}
	// Read by its ID once a second, from new, through provisioning, to
	// ready.
	if got := waits(); !slices.Equal(got, []time.Duration{time.Second, time.Second}) {
		t.Errorf("waits = %v", got)
	}
	want := []string{"POST /api/plugins/branching/branches/ lab-2 / Created by NetBox TrueUp AI for tester, change CHG-7 / Created by NetBox TrueUp AI for tester, change CHG-7"}
	if got := nb.writesReceived(); !slices.Equal(got, want) {
		t.Errorf("writes = %q, want %q", got, want)
	}
	events := auditLog(t, env, "--action", "branch.created").Events
	if len(events) != 2 || events[0].Result != string(audit.Started) || events[1].Result != string(audit.Succeeded) ||
		events[1].NetBoxBranch == nil || *events[1].NetBoxBranch != b.SchemaID || events[1].ChangeRef == nil || *events[1].ChangeRef != "CHG-7" {
		t.Errorf("events = %+v", events)
	}
	// netbox branches marks it TrueUp's.
	r := runCLI(t, nil, env, "netbox", "branches")
	if !strings.Contains(r.stdout, "lab-2") || !strings.Contains(r.stdout, "created") {
		t.Errorf("netbox branches printed\n%s", r.stdout)
	}
	// A name NetBox has is refused, and nothing is sent.
	r = runCLIApp(t, nil, configure, env, "netbox", "branches", "create", "lab")
	if r.code != exitCreateRefused || !strings.Contains(r.stderr, `NetBox has a branch named "lab" already`) || len(nb.writesReceived()) != 1 {
		t.Errorf("create lab: exit code %d, %d writes\nstderr: %s", r.code, len(nb.writesReceived()), r.stderr)
	}
}

func TestCreateBranchUsage(t *testing.T) {
	t.Parallel()
	nb := branchingNetBox(t)
	nb.createBranches = true
	for _, tt := range []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"branch management off", nil, []string{"lab-2"}, "netbox.manage_branches turns on"},
		{"branching off", []string{"TRUEUP_NETBOX_BRANCHING=false", "TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, []string{"lab-2"}, "needs netbox.branching on"},
		{"no name", []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, nil, "name the branch to create"},
		{"two names", []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, []string{"a", "b"}, "name the branch to create"},
		{"white space", []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, []string{"  "}, "isn't a branch's name"},
		{"a line break", []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, []string{"a\nb"}, "isn't a branch's name"},
		{"too long", []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, []string{strings.Repeat("x", 101)}, "at most 100 characters"},
		{"a negative wait", []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, []string{"lab-2", "--wait", "-1s"}, "--wait takes a duration of 0 or more"},
		{"a bad change", []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"}, []string{"lab-2", "--change", " "}, "--change needs a change reference"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := runCLI(t, nil, branchingEnv(t, nb, tt.env...), append([]string{"netbox", "branches", "create"}, tt.args...)...)
			if r.code != exitUsage || !strings.Contains(r.stderr, tt.want) {
				t.Errorf("exit code %d, want %d and %q\nstderr: %s", r.code, exitUsage, tt.want, r.stderr)
			}
		})
	}
	if w := nb.writesReceived(); len(w) != 0 {
		t.Errorf("writes = %q", w)
	}
}

func TestCreateBranchOutcomes(t *testing.T) {
	t.Parallel()
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		nb, env, configure, _ := creating(t)
		nb.onCreate = func(string) (int, any, bool) {
			return http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."}, true
		}
		r := runCLIApp(t, nil, configure, env, "netbox", "branches", "create", "lab-2")
		if r.code != exitCreateRefused || !strings.Contains(r.stderr, "nothing was created") {
			t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
		}
		events := auditLog(t, env, "--action", "branch.created").Events
		if len(events) != 2 || events[1].Result != string(audit.Failed) || events[1].Error == nil || !strings.HasPrefix(*events[1].Error, store.OpRefused) {
			t.Errorf("events = %+v", events)
		}
	})
	t.Run("uncertain, made", func(t *testing.T) {
		t.Parallel()
		nb, env, configure, waits := creating(t)
		nb.onCreate = func(name string) (int, any, bool) {
			b := nbBranch(100, name, "made0100", "ready")
			b["owner"] = map[string]any{"id": 2, "username": "trueup"}
			nb.branches = append(nb.branches, b)
			return http.StatusBadGateway, map[string]any{"detail": "gateway"}, true
		}
		out := runCreateJSON(t, configure, env, exitOK, "lab-2")
		if !out.Created || out.Branch == nil || out.Branch.SchemaID != "made0100" {
			t.Errorf("create = %+v", out)
		}
		if got := waits(); len(got) == 0 || got[0] <= 9*time.Second || got[0] > 10*time.Second {
			t.Errorf("waits = %v, want 10 s first", got)
		}
		events := auditLog(t, env, "--action", "branch.created").Events
		if len(events) != 2 || events[1].Result != string(audit.Succeeded) || !strings.Contains(string(events[1].Details), "settled") {
			t.Errorf("events = %+v", events)
		}
	})
	t.Run("uncertain, someone else's", func(t *testing.T) {
		t.Parallel()
		nb, env, configure, _ := creating(t)
		nb.onCreate = func(name string) (int, any, bool) {
			nb.branches = append(nb.branches, nbBranch(100, name, "made0100", "ready"))
			return http.StatusBadGateway, map[string]any{"detail": "gateway"}, true
		}
		r := runCLIApp(t, nil, configure, env, "netbox", "branches", "create", "lab-2")
		if r.code != exitFailure || !strings.Contains(r.stderr, "owned by alice, not by the token's user, trueup") {
			t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
		}
		if records := branchRecords(t, env); len(records) != 0 {
			t.Errorf("branches recorded: %+v", records)
		}
	})
	t.Run("uncertain, not made", func(t *testing.T) {
		t.Parallel()
		nb, env, configure, _ := creating(t)
		nb.onCreate = func(string) (int, any, bool) {
			return http.StatusBadGateway, map[string]any{"detail": "gateway"}, true
		}
		r := runCLIApp(t, nil, configure, env, "netbox", "branches", "create", "lab-2")
		if r.code != exitFailure || !strings.Contains(r.stderr, `NetBox has no branch "lab-2"`) {
			t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
		}
	})
	t.Run("uncertain, not made, and not recorded", func(t *testing.T) {
		t.Parallel()
		nb, env, configure, _ := creating(t)
		nb.onCreate = func(string) (int, any, bool) {
			return http.StatusBadGateway, map[string]any{"detail": "gateway"}, true
		}
		r := runCLIApp(t, nil, func(a *app) {
			configure(a)
			a.wrapStore = func(s store.Store) store.Store { return unrecordedCreates{s} }
		}, env, "netbox", "branches", "create", "lab-2")
		if r.code != exitFailure || !strings.Contains(r.stderr, `NetBox has no branch "lab-2"`) || !strings.Contains(r.stderr, "database is locked") {
			t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
		}
	})
	t.Run("not ready", func(t *testing.T) {
		t.Parallel()
		_, env, configure, _ := creating(t)
		out := runCreateJSON(t, configure, env, exitCreateNotReady, "lab-2", "--wait", "0")
		if out.OK || !out.Created || out.Ready || out.Branch == nil || out.Branch.Status != "new" {
			t.Errorf("create --wait 0 = %+v", out)
		}
	})
	t.Run("failed", func(t *testing.T) {
		t.Parallel()
		nb, env, configure, _ := creating(t)
		nb.provisionedAs = "failed"
		r := runCLIApp(t, nil, configure, env, "netbox", "branches", "create", "lab-2")
		if r.code != exitCreateNotReady || !strings.Contains(r.stderr, "NetBox couldn't provision it") {
			t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
		}
	})
	t.Run("deleted while provisioned", func(t *testing.T) {
		t.Parallel()
		nb, env, configure, _ := creating(t)
		nb.byID = func(int) (int, any, bool) {
			return http.StatusNotFound, map[string]any{"detail": "No Branch matches the given query."}, true
		}
		r := runCLIApp(t, nil, configure, env, "netbox", "branches", "create", "lab-2")
		if r.code != exitCreateNotReady || !strings.Contains(r.stderr, "someone deleted it: NetBox has no branch with that ID") {
			t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		t.Parallel()
		nb, env, _, _ := creating(t)
		ctx, cancel := context.WithCancel(t.Context())
		configure := func(a *app) {
			a.settleSleep = func(context.Context, time.Duration) error {
				cancel()
				return context.Canceled
			}
		}
		r := runCLIIn(ctx, t, nil, configure, env, "netbox", "branches", "create", "lab-2")
		if r.code != exitCreateNotReady || !strings.Contains(r.stderr, "the wait was interrupted") || len(nb.writesReceived()) != 1 {
			t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
		}
		if records := branchRecords(t, env); len(records) != 1 || records[0].CreatedAt.IsZero() {
			t.Errorf("branches recorded: %+v", records)
		}
	})
}

// unrecordedCreates is a store that can't record what became of a branch's
// create, as when the database is locked for too long.
type unrecordedCreates struct{ store.Store }

func (unrecordedCreates) CompleteBranchCreate(context.Context, store.BranchCreated) error {
	return errors.New("database is locked")
}

// branchRecords are the branches TrueUp records, of any NetBox.
func branchRecords(t *testing.T, env []string) []store.BranchRecord {
	t.Helper()
	var dataDir, url string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TRUEUP_DATA_DIR="); ok {
			dataDir = v
		}
		if v, ok := strings.CutPrefix(kv, "TRUEUP_NETBOX_URL="); ok {
			url = v
		}
	}
	s := openStoreIn(t, dataDir)
	records, err := s.Branches(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

// With branch management on, netbox check checks that the token can create
// branches, in main.
func TestNetBoxCheckCreatesBranches(t *testing.T) {
	t.Parallel()
	nb := checking(branchingNetBox(t))
	env := branchingEnv(t, nb, "TRUEUP_NETBOX_MANAGE_BRANCHES=true")
	r := runCLI(t, nil, env, "netbox", "check", "-o", "json")
	var got checkJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || r.code != exitOK || !got.Writable {
		t.Fatalf("netbox check: exit code %d, %v\n%s\nstderr: %s", r.code, err, r.stdout, r.stderr)
	}
	for _, typ := range got.ObjectTypes {
		if typ.ObjectType == "netbox_branching.branch" && (typ.CanAdd == nil || !*typ.CanAdd || typ.CanChange != nil) {
			t.Errorf("branches = %+v", typ)
		}
	}
	nb.cantAdd = []string{branchesPath}
	r = runCLI(t, nil, env, "netbox", "check")
	if r.code != exitCannotWrite || !strings.Contains(r.stderr, "the add permission on netbox_branching.branch") {
		t.Errorf("netbox check, branches can't be added: exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	// A token whose write_enabled is off can add and change nothing, branches
	// included, which TrueUp never changes.
	var all []string
	for _, wt := range writeTypes() {
		all = append(all, wt.Endpoint)
	}
	nb.cantAdd, nb.cantChange = append(slices.Clone(all), branchesPath), all
	r = runCLI(t, nil, env, "netbox", "check")
	if r.code != exitCannotWrite || !strings.Contains(r.stderr, "NetBox lets a token whose write_enabled is off add and change nothing") {
		t.Errorf("netbox check, nothing can be written: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	nb.cantAdd, nb.cantChange = nil, nil
	// Through a branch, branches are still asked of main.
	r = runCLI(t, nil, env, "netbox", "check", "--branch", "lab")
	if got := nb.branchesRead("OPTIONS " + branchesPath); len(got) != 4 || slices.ContainsFunc(got, func(h string) bool { return h != "main" }) {
		t.Errorf("OPTIONS %s was sent as %q", branchesPath, got)
	}
}
