package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	trueupsync "github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// branchApplied is branchPlanned with plan 1 applied in branch lab, which
// alone holds Huawei and its NE8000-X8 now, linked in the branch.
func branchApplied(t *testing.T) (nb *compareNetBox, env []string, configure func(*app)) {
	t.Helper()
	nb, env, _, configure = branchPlanned(t)
	runApplyJSON(t, configure, env, exitOK, "apply", "1")
	return nb, env, configure
}

// inBranchLinks counts the links only a branch holds, as links prints them.
func inBranchLinks(t *testing.T, configure func(*app), env []string) int {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, "links")
	if r.code != exitOK {
		t.Fatalf("links: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	return strings.Count(r.stdout, " in branch abcd1234")
}

// runOne returns run 1 as run list gives it.
func runOne(t *testing.T, env []string) runEntryJSON {
	t.Helper()
	r := runCLI(t, nil, env, "run", "list", "-o", "json")
	var got runListJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || r.code != exitOK {
		t.Fatalf("run list: exit code %d, %v\n%s", r.code, err, r.stdout)
	}
	for _, run := range got.Runs {
		if run.ID == 1 {
			return run
		}
	}
	t.Fatalf("run list has no run 1:\n%s", r.stdout)
	return runEntryJSON{}
}

func eventCount(t *testing.T, env []string, actions ...string) int {
	t.Helper()
	var args []string
	for _, a := range actions {
		args = append(args, "--action", a)
	}
	return len(auditLog(t, env, args...).Events)
}

// A branch merged in NetBox is followed when a command next connects: its
// links serve every target, its run is finished, and it is recorded merged,
// once.
func TestFollowMergedBranch(t *testing.T) {
	t.Parallel()
	nb, env, configure := branchApplied(t)
	if n := inBranchLinks(t, configure, env); n != 2 {
		t.Fatalf("%d links in the branch before it is merged, want 2", n)
	}
	// Nothing to follow yet: the branch is open.
	r := runCLIApp(t, nil, configure, env, "compare")
	if strings.Contains(r.stderr, "branch lab") || eventCount(t, env, "branch.merged", "link.promoted") != 0 {
		t.Errorf("compare before the merge followed something\nstderr: %s", r.stderr)
	}

	nb.mergeLab()
	r = runCLIApp(t, nil, configure, env, "compare")
	want := "branch lab was merged in NetBox by alice: 2 links now serve every target; run 1 finished"
	if !strings.Contains(r.stderr, want) {
		t.Errorf("compare after the merge: exit code %d, want %q logged\nstderr: %s", r.code, want, r.stderr)
	}
	if n := inBranchLinks(t, configure, env); n != 0 {
		t.Errorf("%d links in the branch after it was merged, want 0", n)
	}
	run := runOne(t, env)
	b := run.NetBox.Branch
	if run.State != store.RunFinished || b == nil || b.State == nil || *b.State != store.BranchMerged ||
		b.MergedBy == nil || *b.MergedBy != "alice" || b.MergedAt == nil || b.CreatedByTrueUp {
		t.Errorf("run 1 after the merge = %+v, branch %+v", run, b)
	}
	if n := eventCount(t, env, "branch.merged"); n != 1 {
		t.Errorf("%d branch.merged events, want 1", n)
	}
	promoted := auditLog(t, env, "--action", "link.promoted").Events
	if len(promoted) != 2 || slices.ContainsFunc(promoted, func(e eventJSON) bool { return e.PlanID == nil || *e.PlanID != 1 }) {
		t.Errorf("link.promoted events = %+v, want 2, each of plan 1", promoted)
	}
	if n := eventCount(t, env, "run.finished"); n != 1 {
		t.Errorf("%d run.finished events, want 1", n)
	}

	// Following again finds nothing to do.
	r = runCLIApp(t, nil, configure, env, "compare")
	if strings.Contains(r.stderr, "was merged") || eventCount(t, env, "branch.merged", "link.promoted", "run.finished") != 4 {
		t.Errorf("compare again followed the merge again\nstderr: %s", r.stderr)
	}
	// The branch takes no more plans.
	r = runCLIApp(t, nil, configure, env, "plan", "--branch", "lab")
	if r.code != exitFailure || !strings.Contains(r.stderr, "branch \"lab\" is merged, not ready") {
		t.Errorf("plan --branch lab after the merge: exit code %d\nstderr: %s", r.code, r.stderr)
	}
}

// A branch deleted unmerged gives its links back, and its run is abandoned.
func TestFollowDeletedBranch(t *testing.T) {
	t.Parallel()
	nb, env, configure := branchApplied(t)
	nb.deleteBranch("abcd1234")
	r := runCLIApp(t, nil, configure, env, "netbox", "branches")
	want := "branch lab was deleted in NetBox, unmerged as far as main shows: 2 links given back; run 1 abandoned"
	if r.code != exitOK || !strings.Contains(r.stdout, "Followed in NetBox:\n  "+want+"\n") {
		t.Errorf("netbox branches: exit code %d, want %q\nstdout: %s\nstderr: %s", r.code, want, r.stdout, r.stderr)
	}
	r = runCLIApp(t, nil, configure, env, "links")
	if r.code != exitOK || strings.Contains(r.stdout, "in branch") || !strings.Contains(r.stdout, "NE8000-X8") || strings.Contains(r.stdout, "Huawei  -") {
		t.Errorf("links after the deletion: exit code %d\n%s", r.code, r.stdout)
	}
	run := runOne(t, env)
	if b := run.NetBox.Branch; run.State != store.RunAbandoned || b == nil || b.State == nil || *b.State != store.BranchDeleted {
		t.Errorf("run 1 after the deletion = %+v", run)
	}
	deleted := auditLog(t, env, "--action", "branch.deleted").Events
	if len(deleted) != 1 || !strings.Contains(string(deleted[0].Details), `"merged": false`) {
		t.Errorf("branch.deleted events = %+v", deleted)
	}
	given := auditLog(t, env, "--action", "link.reverted", "--action", "link.removed").Events
	if len(given) != 2 || slices.ContainsFunc(given, func(e eventJSON) bool {
		return e.PlanID == nil || *e.PlanID != 1 || !strings.Contains(string(e.Details), `"reason": "branch_deleted"`)
	}) {
		t.Errorf("events of the links given back = %+v", given)
	}

	// Nothing is left to follow: NetBox's branches aren't read.
	nb.mu.Lock()
	nb.branchesFail = http.StatusInternalServerError
	nb.mu.Unlock()
	r = runCLIApp(t, nil, configure, env, "compare")
	if strings.Contains(r.stderr, "weren't followed") {
		t.Errorf("compare after the deletion was followed read NetBox's branches\nstderr: %s", r.stderr)
	}
}

// A branch recorded deleted that NetBox has again, ready, is open again
// once planned in: NetBox hides a branch the token can't see as if it were
// deleted, and a NetBox can be restored from a backup.
func TestFollowedDeletionReopens(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := branchPlanned(t)
	nb.deleteBranch("abcd1234")
	if r := runCLIApp(t, nil, configure, env, "compare"); !strings.Contains(r.stderr, "branch lab was deleted in NetBox") {
		t.Fatalf("compare: want the deletion logged\nstderr: %s", r.stderr)
	}
	nb.mu.Lock()
	nb.branches = append(nb.branches, nbBranch(1, "lab", "abcd1234", "ready"))
	nb.mu.Unlock()
	out := runPlanJSON(t, configure, env, exitOK, "plan", "--branch", "lab")
	want := "branch lab was recorded deleted in NetBox"
	if out.Run == nil || out.Run.ID != 2 || !slices.ContainsFunc(out.Warnings, func(w warningJSON) bool { return strings.HasPrefix(w.Message, want) }) {
		t.Errorf("plan --branch lab restored = run %+v, warnings %+v; want run 2 and %q", out.Run, out.Warnings, want)
	}
	if b := out.Run.NetBox.Branch; b == nil || b.State == nil || *b.State != store.BranchOpen {
		t.Errorf("run 2's branch = %+v, want it open", b)
	}
	if run := runOne(t, env); run.State != store.RunAbandoned {
		t.Errorf("run 1 = %+v, want it abandoned still", run)
	}
	if n := eventCount(t, env, "branch.restored"); n != 1 {
		t.Errorf("%d branch.restored events, want 1", n)
	}
}

// A branch recorded merged takes no plans while following can't read what
// became of it.
func TestFollowedMergeRefusesPlans(t *testing.T) {
	t.Parallel()
	nb, env, dataDir, configure := branchPlanned(t)
	var url string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TRUEUP_NETBOX_URL="); ok {
			url = v
		}
	}
	merged := trueupsync.BranchNow{Found: true, ID: 1, Name: "lab", Status: "merged", MergedAt: time.Now(), MergedBy: "alice"}
	_, err := openStoreIn(t, dataDir).FollowBranch(t.Context(), testBy, store.BranchFollow{
		NetBoxURL: url, SchemaID: "abcd1234",
		Decide: func(st store.FollowState) (store.FollowChange, error) {
			return trueupsync.FollowBranch(st, merged, trueupsync.MainHolds{}, time.Now())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// NetBox has it, ready, as after a revert, but following can't read it.
	nb.mu.Lock()
	nb.unlisted = map[string]bool{"abcd1234": true}
	nb.byID = func(int) (int, any, bool) {
		return http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."}, true
	}
	nb.mu.Unlock()
	r := runCLIApp(t, nil, configure, env, "plan", "--branch", "lab")
	want := "branch lab is recorded merged, as TrueUp last found it, and no run can start in it"
	if r.code != exitPlanNothing || !strings.Contains(r.stderr, want) {
		t.Errorf("plan --branch lab: exit code %d, want %d and %q\nstderr: %s", r.code, exitPlanNothing, want, r.stderr)
	}
}

// A branch merged then deleted before TrueUp looked is found merged by
// reading main.
func TestFollowMergedThenDeleted(t *testing.T) {
	t.Parallel()
	nb, env, configure := branchApplied(t)
	nb.mergeLab()
	nb.deleteBranch("abcd1234")
	r := runCLIApp(t, nil, configure, env, "compare")
	want := "branch lab was deleted in NetBox, after it was merged: 2 links now serve every target; run 1 finished"
	if !strings.Contains(r.stderr, want) {
		t.Errorf("compare: want %q logged\nstderr: %s", want, r.stderr)
	}
	if n := inBranchLinks(t, configure, env); n != 0 {
		t.Errorf("%d links in the branch, want 0", n)
	}
	deleted := auditLog(t, env, "--action", "branch.deleted").Events
	if len(deleted) != 1 || !strings.Contains(string(deleted[0].Details), `"merged": true`) {
		t.Errorf("branch.deleted events = %+v", deleted)
	}
}

// A merge reverted is recorded, and the links stay.
func TestFollowRevertedMerge(t *testing.T) {
	t.Parallel()
	nb, env, configure := branchApplied(t)
	nb.mergeLab()
	runCLIApp(t, nil, configure, env, "compare")
	nb.mu.Lock()
	nb.manufacturers, nb.deviceTypes = nb.manufacturers[:1], nb.deviceTypes[:1]
	for _, b := range nb.branches {
		if b["schema_id"] == "abcd1234" {
			b["status"], b["merged_time"], b["merged_by"] = choice("ready"), nil, nil
		}
	}
	nb.mu.Unlock()
	r := runCLIApp(t, nil, configure, env, "netbox", "branches")
	if r.code != exitOK || !strings.Contains(r.stdout, "branch lab's merge was reverted in NetBox") || !strings.Contains(r.stdout, "run 1 finished") {
		t.Errorf("netbox branches: exit code %d, want the revert\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	if n := eventCount(t, env, "branch.reverted"); n != 1 {
		t.Errorf("%d branch.reverted events, want 1", n)
	}
	if n := inBranchLinks(t, configure, env); n != 0 {
		t.Errorf("%d links in the branch after the revert, want 0: they stay links for every target", n)
	}
	run := runOne(t, env)
	if b := run.NetBox.Branch; b == nil || b.State == nil || *b.State != store.BranchOpen || b.RevertedAt == nil || b.MergedAt != nil {
		t.Errorf("run 1's branch after the revert = %+v", b)
	}
}

// A plan whose branch was merged before it was applied isn't: following
// finishes its run first.
func TestApplyAfterTheBranchWasMerged(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := branchPlanned(t)
	nb.mergeLab()
	r := runCLIApp(t, nil, configure, env, "apply", "1")
	want := "plan 1 can't be applied: its run, 1, was finished, since branch lab was merged in NetBox"
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, want) || len(nb.writesReceived()) != 0 {
		t.Errorf("apply 1: exit code %d, %d writes, want %q\nstderr: %s", r.code, len(nb.writesReceived()), want, r.stderr)
	}
}

// What can't be followed is a warning, and the command goes on.
func TestFollowingWarns(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		break_ func(nb *compareNetBox)
		want   string
	}{
		{"branches unreadable", func(nb *compareNetBox) {
			nb.mu.Lock()
			defer nb.mu.Unlock()
			nb.branchesFail = http.StatusInternalServerError
		}, "TrueUp's branches weren't followed: list NetBox's branches"},
		{"branches denied", func(nb *compareNetBox) {
			nb.mu.Lock()
			defer nb.mu.Unlock()
			nb.denied = append(nb.denied, branchesPath)
		}, "TrueUp's branches weren't followed: list NetBox's branches"},
		{"main unreadable", func(nb *compareNetBox) {
			nb.mergeLab()
			nb.mu.Lock()
			defer nb.mu.Unlock()
			nb.denied = append(nb.denied, "/api/dcim/device-types/")
		}, "branch lab wasn't followed: read main for the objects its links name"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			nb, env, configure := branchApplied(t)
			tt.break_(nb)
			r := runCLIApp(t, nil, configure, env, "links")
			if r.code != exitOK {
				t.Fatalf("links: exit code %d", r.code)
			}
			r = runCLIApp(t, nil, configure, env, "netbox", "branches", "-o", "json")
			if !strings.Contains(r.stderr, tt.want) {
				t.Errorf("netbox branches: want %q logged\nstderr: %s", tt.want, r.stderr)
			}
			if tt.name == "main unreadable" && r.code != exitBranchesUnfollowed {
				t.Errorf("netbox branches: exit code %d, want %d", r.code, exitBranchesUnfollowed)
			}
			if n := inBranchLinks(t, configure, env); n != 2 {
				t.Errorf("%d links in the branch, want 2: nothing followed", n)
			}
			if n := eventCount(t, env, "branch.merged", "link.promoted"); n != 0 {
				t.Errorf("%d events recorded", n)
			}
		})
	}
}

// netbox branches marks the branches TrueUp runs in, and those it created.
func TestNetBoxBranchesMarksTrueUps(t *testing.T) {
	t.Parallel()
	_, env, configure := branchApplied(t)
	r := runCLIApp(t, nil, configure, env, "netbox", "branches", "-o", "json")
	var got branchesJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || r.code != exitOK {
		t.Fatalf("netbox branches: exit code %d, %v\nstderr: %s", r.code, err, r.stderr)
	}
	for _, b := range got.Branches {
		switch b.SchemaID {
		case "abcd1234":
			if b.Run == nil || b.Run.ID != 1 || b.Run.State != store.RunOpen || b.CreatedByTrueUp {
				t.Errorf("branch lab = %+v, run %+v", b, b.Run)
			}
		default:
			if b.Run != nil || b.CreatedByTrueUp {
				t.Errorf("branch %s = %+v", b.Name, b)
			}
		}
	}
	r = runCLIApp(t, nil, configure, env, "netbox", "branches")
	if !strings.Contains(r.stdout, "run 1 open") {
		t.Errorf("netbox branches printed\n%s", r.stdout)
	}
}

// Following waits for an interrupted apply of the NetBox to be recovered,
// which follows once it has.
func TestFollowingWaitsForRecovery(t *testing.T) {
	t.Parallel()
	nb, env, dataDir, configure := branchPlanned(t)
	configure, _ = settleWaits(configure)
	// Bare, compared in, is followed too.
	if r := runCLIApp(t, nil, configure, env, "compare", "--branch", "Bare"); r.code == exitConfig || r.code == exitUsage {
		t.Fatalf("compare --branch Bare: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	interrupt(t, dataDir, 1)
	nb.deleteBranch("abcd1234")
	nb.deleteBranch("ijkl9012")
	r := runCLIApp(t, nil, configure, env, "compare")
	if n := strings.Count(r.stderr, "TrueUp's branches weren't followed"); n != 1 || !strings.Contains(r.stderr, "apply --recover") {
		t.Errorf("compare: warned %d times, want once, naming apply --recover\nstderr: %s", n, r.stderr)
	}
	if n := eventCount(t, env, "branch.deleted", "run.abandoned"); n != 0 {
		t.Errorf("%d events recorded while the apply was interrupted", n)
	}
	r = runCLIApp(t, nil, configure, env, "apply", "--recover")
	want := "branch lab was deleted in NetBox, and main can't show whether it was merged first: no link was to an object only the branch held"
	if r.code != exitOK || !strings.Contains(r.stderr, want) {
		t.Errorf("apply --recover: exit code %d, want %q logged\nstderr: %s", r.code, want, r.stderr)
	}
	if run := runOne(t, env); run.State != store.RunAbandoned {
		t.Errorf("run 1 after recovery = %+v", run)
	}
}

// A branch NetBox's list leaves out is read by its ID: followed as gone only
// if NetBox hasn't got it, or its ID now names another branch.
func TestFollowingReadsUnlistedBranches(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		merge bool
		byID  func(id int) (int, any, bool)
		want  string
		links int
		state string
	}{
		{name: "still ready", links: 2, state: store.RunOpen},
		{name: "merged", merge: true, want: "branch lab was merged in NetBox by alice", state: store.RunFinished},
		{
			name: "its ID naming another branch", byID: func(id int) (int, any, bool) { return http.StatusOK, nbBranch(id, "lab", "zzzz9999", "ready"), true },
			want: "branch lab was deleted in NetBox, unmerged as far as main shows", state: store.RunAbandoned,
		},
		{
			name: "unreadable", byID: func(int) (int, any, bool) {
				return http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."}, true
			},
			want: "branch lab wasn't followed: read it by its ID, 1", links: 2, state: store.RunOpen,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			nb, env, configure := branchApplied(t)
			if tt.merge {
				nb.mergeLab()
			}
			nb.mu.Lock()
			nb.unlisted, nb.byID = map[string]bool{"abcd1234": true}, tt.byID
			nb.mu.Unlock()
			r := runCLIApp(t, nil, configure, env, "compare")
			if tt.want == "" && strings.Contains(r.stderr, "branch lab") || !strings.Contains(r.stderr, tt.want) {
				t.Errorf("compare: want %q logged\nstderr: %s", tt.want, r.stderr)
			}
			if n := inBranchLinks(t, configure, env); n != tt.links {
				t.Errorf("%d links in the branch, want %d", n, tt.links)
			}
			if run := runOne(t, env); run.State != tt.state {
				t.Errorf("run 1 = %+v, want it %s", run, tt.state)
			}
		})
	}
}

// A command that names a branch the list following read left out asks
// NetBox for it by name.
func TestNamedBranchFoundUnlisted(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := branchPlanned(t)
	nb.mu.Lock()
	nb.unlisted = map[string]bool{"abcd1234": true}
	nb.mu.Unlock()
	r := runCLIApp(t, nil, configure, env, "compare", "--branch", "lab", "-o", "json")
	if r.code == exitFailure || r.code == exitUsage || !strings.Contains(r.stdout, `"schema_id": "abcd1234"`) {
		t.Errorf("compare --branch lab: exit code %d\nstderr: %s", r.code, r.stderr)
	}
}

// apply finds its run's branch even when the list following read left it
// out.
func TestApplyFindsAnUnlistedBranch(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := branchPlanned(t)
	nb.mu.Lock()
	nb.unlisted, nb.unlistedOnce = map[string]bool{"abcd1234": true}, true
	nb.mu.Unlock()
	runApplyJSON(t, configure, env, exitOK, "apply", "1")
	if n := len(nb.writesReceived()); n == 0 {
		t.Error("apply 1 wrote nothing")
	}
}

// With netbox.branching off, nothing is followed.
func TestFollowingNeedsBranching(t *testing.T) {
	t.Parallel()
	nb, env, configure := branchApplied(t)
	nb.mergeLab()
	off := slices.DeleteFunc(slices.Clone(env), func(e string) bool { return strings.HasPrefix(e, "TRUEUP_NETBOX_BRANCHING=") })
	r := runCLIApp(t, nil, configure, append(off, "TRUEUP_NETBOX_BRANCHING=false"), "compare")
	if strings.Contains(r.stderr, "was merged") || strings.Contains(r.stderr, "weren't followed") || eventCount(t, env, "branch.merged") != 0 {
		t.Errorf("compare with branching off followed the merge\nstderr: %s", r.stderr)
	}
	if n := inBranchLinks(t, configure, env); n != 2 {
		t.Errorf("%d links in the branch, want 2", n)
	}
}

// unreadableLinks is a store whose links can't be read, as when the
// database is locked for too long.
type unreadableLinks struct{ store.Store }

func (unreadableLinks) Links(context.Context) ([]store.Link, error) {
	return nil, errors.New("database is locked")
}

// followFails is a store whose FollowBranch fails with err, recording
// nothing.
type followFails struct {
	store.Store
	err error
}

func (s followFails) FollowBranch(context.Context, audit.By, store.BranchFollow) (store.BranchFollowed, error) {
	return store.BranchFollowed{}, s.err
}

// TrueUp's database failing is no warning: the command stops. A decision
// the store refuses is one, and the command goes on.
func TestFollowingStopsWhenTheDatabaseFails(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		wrap  func(store.Store) store.Store
		code  int
		error string
	}{
		{"links unread", func(s store.Store) store.Store { return unreadableLinks{s} }, exitFailure, "follow TrueUp's branches: read its links: database is locked"},
		{
			"following unrecorded", func(s store.Store) store.Store { return followFails{s, errors.New("database is locked")} }, exitFailure,
			"follow TrueUp's branches: record what became of branch lab: database is locked",
		},
		{
			"following refused", func(s store.Store) store.Store { return followFails{s, fmt.Errorf("%w: no", store.ErrFollowRefused)} }, exitBranchesUnfollowed,
			"branch lab wasn't followed: following decided no change TrueUp can record: no",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			nb, env, configure := branchApplied(t)
			nb.mergeLab()
			r := runCLIApp(t, nil, func(a *app) {
				configure(a)
				a.wrapStore = tt.wrap
			}, env, "netbox", "branches")
			if r.code != tt.code || !strings.Contains(r.stderr, tt.error) {
				t.Errorf("netbox branches: exit code %d, want %d\nstderr: %s", r.code, tt.code, r.stderr)
			}
			if n := inBranchLinks(t, configure, env); n != 2 {
				t.Errorf("%d links in the branch, want 2: nothing followed", n)
			}
		})
	}
}

// plan says its branch's state only when it isn't plainly open.
func TestPlanTextSaysTheBranchsState(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	state := func(s string) *string { return &s }
	for _, tt := range []struct {
		name   string
		branch runBranchJSON
		want   string
	}{
		{"open", runBranchJSON{State: state(store.BranchOpen)}, ""},
		{"open, created by TrueUp", runBranchJSON{State: state(store.BranchOpen), CreatedByTrueUp: true}, ""},
		{"reverted", runBranchJSON{State: state(store.BranchOpen), RevertedAt: &at}, "Its branch is open, its merge reverted 2026-12-15T09:30:00Z.\n"},
		{"merged", runBranchJSON{State: state(store.BranchMerged), MergedAt: &at, CreatedByTrueUp: true}, "Its branch is merged, merged 2026-12-15T09:30:00Z, created by TrueUp.\n"},
	} {
		tt.branch.ID, tt.branch.Name, tt.branch.SchemaID = 1, "lab", "abcd1234"
		r := planResultJSON{Recorded: true, Run: &runJSON{ID: 1, State: store.RunOpen, NetBox: runNetBoxJSON{URL: "https://netbox.example.com", Branch: &tt.branch}}}
		id := int64(1)
		r.Plan.ID, r.Plan.State, r.Plan.NetBox.URL = &id, store.PlanReady, "https://netbox.example.com"
		var b strings.Builder
		if err := writePlanText(&b, r); err != nil {
			t.Fatalf("%s: writePlanText: %v", tt.name, err)
		}
		if got := b.String(); tt.want == "" && strings.Contains(got, "Its branch is") || !strings.Contains(got, tt.want) {
			t.Errorf("%s: plan printed\n%s\nwant %q", tt.name, got, tt.want)
		}
	}
}

// apply reads its run's branch afresh, not from the list following read.
func TestApplyReadsItsBranchNow(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := branchPlanned(t)
	nb.mu.Lock()
	nb.byID = func(id int) (int, any, bool) {
		return http.StatusOK, nbBranch(id, "lab", "abcd1234", "merging"), id == 1
	}
	nb.mu.Unlock()
	r := runCLIApp(t, nil, configure, env, "apply", "1")
	want := "plan 1 can't be applied now: branch lab is merging, not ready"
	if r.code != exitApplyNothing || !strings.Contains(r.stderr, want) || len(nb.writesReceived()) != 0 {
		t.Errorf("apply 1: exit code %d, %d writes, want %q\nstderr: %s", r.code, len(nb.writesReceived()), want, r.stderr)
	}
}

// apply finds its run's branch by its schema ID when its ID names another.
func TestApplyFindsItsBranchBySchema(t *testing.T) {
	t.Parallel()
	nb, env, _, configure := branchPlanned(t)
	nb.mu.Lock()
	nb.byID = func(id int) (int, any, bool) {
		return http.StatusOK, nbBranch(id, "other", "zzzz9999", "ready"), id == 1
	}
	nb.mu.Unlock()
	runApplyJSON(t, configure, env, exitOK, "apply", "1")
	writes := nb.writesReceived()
	if len(writes) == 0 || slices.ContainsFunc(writes, func(w string) bool { return !strings.Contains(w, " in abcd1234 ") }) {
		t.Errorf("apply wrote %d writes, want each in lab:\n%q", len(writes), writes)
	}
}
