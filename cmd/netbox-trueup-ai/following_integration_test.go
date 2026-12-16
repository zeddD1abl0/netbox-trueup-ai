//go:build integration

package main

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// followTarget sets up what each of TestFollowBranchesInNetBox's subtests
// follows: target's CODE-3, of target's New, which NetBox hasn't got,
// requested, and a plan applied in a branch that creates both, linked in
// the branch alone. It returns the environment, with netbox.branching on,
// and the branch.
func followTarget(t *testing.T, target planTarget) (env []string, configure func(*app), b netboxtest.Branch) {
	t.Helper()
	repo, pool, _ := libraryRepo(t, target.files())
	env = parityEnv(t, repo, false)
	configure = trust(pool)
	fetched(t, pool, env)
	runLinks(t, configure, env, exitOK, "import", "--model", target.code+"-3")
	b, err := nb.CreateBranch(t.Context(), target.branch, "TrueUp's following tests")
	if err != nil {
		t.Fatal(err)
	}
	env = append(slices.Clone(env), "TRUEUP_NETBOX_BRANCHING=true")
	out := runPlanJSON(t, configure, env, exitOK, "plan", "--branch", target.branch, "--model", target.code+"-3")
	runApplyJSON(t, configure, env, exitOK, "apply", strconv.FormatInt(*out.Plan.ID, 10))
	if n := linksIn(t, configure, env, b.SchemaID); n != 2 {
		t.Fatalf("%d links in branch %s after the apply, want 2", n, b.SchemaID)
	}
	return env, configure, b
}

// linksIn counts the links only branch schemaID holds, as links prints them.
func linksIn(t *testing.T, configure func(*app), env []string, schemaID string) int {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, "links")
	if r.code != exitOK {
		t.Fatalf("links: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	return strings.Count(r.stdout, " in branch "+schemaID)
}

// followNow runs netbox branches, which follows TrueUp's branches, and
// returns what it followed.
func followNow(t *testing.T, configure func(*app), env []string) []branchFollowedJSON {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, "netbox", "branches", "-o", "json")
	var got branchesJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || r.code != exitOK || len(got.Warnings) != 0 {
		t.Fatalf("netbox branches: exit code %d, %v\n%s\nstderr: %s", r.code, err, r.stdout, r.stderr)
	}
	return got.Followed
}

// followedWant is what a test expects following to have done to a branch.
type followedWant struct {
	state, event        string
	promoted, givenBack int
	run                 string // the run's state, or "" for no run ended
}

func checkFollowed(t *testing.T, got []branchFollowedJSON, b netboxtest.Branch, want followedWant) {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("followed %+v, want branch %s alone", got, b.Name)
	}
	f := got[0]
	runState := ""
	if f.Run != nil {
		runState = f.Run.State
	}
	if f.SchemaID != b.SchemaID || f.Name != b.Name || derefString(f.State) != want.state || derefString(f.Event) != want.event ||
		f.LinksPromoted != want.promoted || f.LinksGivenBack != want.givenBack || runState != want.run {
		t.Errorf("followed %+v (run %+v), want %+v", f, f.Run, want)
	}
}

// TestFollowBranchesInNetBox merges, reverts, archives and deletes branches
// in NetBox, as people do, through its API and its worker, and checks what
// TrueUp makes of each when it next connects (ADR 0042).
func TestFollowBranchesInNetBox(t *testing.T) {
	t.Parallel()
	if nb.Profile != netboxtest.Branching {
		t.Skip("netbox-branching is in the branching profile alone")
	}

	// Merged, the objects the branch made are main's, with the IDs they had
	// in it, so their links serve every target, and the branch's run is
	// finished. Archived later, the branch is recorded so, and nothing else
	// moves.
	t.Run("merged", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Follow Merged", code: "FM", branch: "cmd-follow-merged"}
		env, configure, b := followTarget(t, target)
		if err := nb.MergeBranch(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		checkFollowed(t, followNow(t, configure, env), b, followedWant{state: store.BranchMerged, event: "branch.merged", promoted: 2, run: store.RunFinished})
		if n := linksIn(t, configure, env, b.SchemaID); n != 0 {
			t.Errorf("%d links in the branch after the merge, want 0", n)
		}
		run := runOne(t, env)
		if br := run.NetBox.Branch; br == nil || br.MergedBy == nil || *br.MergedBy == "" || br.MergedAt == nil {
			t.Errorf("run 1's branch after the merge = %+v", br)
		}
		// Main has them, linked, in step.
		unprotected := append(slices.Clone(env), "TRUEUP_NETBOX_PROTECT_MAIN=false")
		got, code := compareJSONRun(t, unprotected, configure, "--manufacturer", target.prefix+" New")
		if diff := cmp.Diff([]string{
			"linked " + target.prefix + " New: in step", "linked " + target.code + "-3: in step",
		}, linkedNotInStep(got)); diff != "" || code != exitOK {
			t.Errorf("compare in main after the merge exits with %d, and finds (-want +got):\n%s", code, diff)
		}
		// Following again finds nothing to do.
		if again := followNow(t, configure, env); len(again) != 0 {
			t.Errorf("followed again: %+v", again)
		}

		if err := nb.ArchiveBranch(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		checkFollowed(t, followNow(t, configure, env), b, followedWant{state: store.BranchArchived})
		if n := eventCount(t, env, "branch.merged", "link.promoted", "run.finished"); n != 4 {
			t.Errorf("%d branch.merged, link.promoted and run.finished events after the archive, want 4", n)
		}
	})

	// Deleted unmerged, the objects only the branch held are gone: the
	// request comes back, the manufacturer nothing requested is unlinked,
	// and the branch's run is abandoned.
	t.Run("deleted", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Follow Deleted", code: "FD", branch: "cmd-follow-deleted"}
		env, configure, b := followTarget(t, target)
		if err := nb.DeleteBranch(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		checkFollowed(t, followNow(t, configure, env), b, followedWant{state: store.BranchDeleted, event: "branch.deleted", givenBack: 2, run: store.RunAbandoned})
		r := runCLIApp(t, nil, configure, env, "links")
		// CODE-3 is requested again, and New, which nothing requested, unlinked.
		if r.code != exitOK || strings.Contains(r.stdout, "in branch") || !strings.Contains(r.stdout, "requested  device type  "+target.prefix+" New  "+target.code+"-3") ||
			!strings.Contains(r.stdout, "\n0 linked, 1 requested.\n") {
			t.Errorf("links after the deletion: exit code %d\n%s", r.code, r.stdout)
		}
		deleted := auditLog(t, env, "--action", "branch.deleted").Events
		if len(deleted) != 1 || !strings.Contains(string(deleted[0].Details), `"merged": false`) {
			t.Errorf("branch.deleted events = %+v", deleted)
		}
	})

	// Merged and then deleted before TrueUp looked, the branch is found
	// merged by reading main.
	t.Run("merged then deleted", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Follow Gone", code: "FG", branch: "cmd-follow-gone"}
		env, configure, b := followTarget(t, target)
		if err := nb.MergeBranch(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		if err := nb.DeleteBranch(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		// compare follows it too, and says so.
		r := runCLIApp(t, nil, configure, env, "compare", "--branch", "main")
		want := "branch " + target.branch + " was deleted in NetBox, after it was merged: 2 links now serve every target; run 1 finished"
		if !strings.Contains(r.stderr, want) {
			t.Errorf("compare: exit code %d, want %q logged\nstderr: %s", r.code, want, r.stderr)
		}
		if run := runOne(t, env); run.State != store.RunFinished {
			t.Errorf("run 1 = %+v, want it finished", run)
		}
		if n := linksIn(t, configure, env, b.SchemaID); n != 0 {
			t.Errorf("%d links in the branch after it went, want 0", n)
		}
	})

	// Reverted, the merge is recorded undone, and no links move: main
	// hasn't got the objects now, which compare reports.
	t.Run("reverted", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Follow Reverted", code: "FR", branch: "cmd-follow-reverted"}
		env, configure, b := followTarget(t, target)
		if err := nb.MergeBranch(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		checkFollowed(t, followNow(t, configure, env), b, followedWant{state: store.BranchMerged, event: "branch.merged", promoted: 2, run: store.RunFinished})
		if err := nb.RevertBranch(t.Context(), b); err != nil {
			t.Fatal(err)
		}
		checkFollowed(t, followNow(t, configure, env), b, followedWant{state: store.BranchOpen, event: "branch.reverted"})
		unprotected := append(slices.Clone(env), "TRUEUP_NETBOX_PROTECT_MAIN=false")
		got, _ := compareJSONRun(t, unprotected, configure, "--manufacturer", target.prefix+" New")
		if diff := cmp.Diff([]string{
			"missing " + target.prefix + " New: in NetBox? no", "missing " + target.code + "-3: in NetBox? no",
		}, linkedNotInStep(got)); diff != "" {
			t.Errorf("compare in main after the revert finds (-want +got):\n%s", diff)
		}
		if n := eventCount(t, env, "branch.reverted"); n != 1 {
			t.Errorf("%d branch.reverted events, want 1", n)
		}
	})
}

// TestCreateBranchInNetBox creates a branch with branch management on, which
// TrueUp then marks as its own and plans in, and is refused with a token
// that may not add branches, or with branch management off.
func TestCreateBranchInNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := netboxEnv(t, nb.Token)
	env = append(env, "TRUEUP_DATA_DIR="+t.TempDir(), "TRUEUP_NETBOX_BRANCHING=true")
	if nb.Profile != netboxtest.Branching {
		// Branch management needs branching, which a NetBox without
		// netbox-branching can't do.
		r := runCLI(t, nil, append(env, "TRUEUP_NETBOX_MANAGE_BRANCHES=true"), "netbox", "branches", "create", "cmd-made", "-o", "json")
		if r.code == exitOK || !strings.Contains(r.stdout+r.stderr, "netbox-branching") {
			t.Errorf("netbox branches create on %s: exit code %d\nstdout: %s\nstderr: %s", nb.Profile, r.code, r.stdout, r.stderr)
		}
		return
	}

	r := runCLI(t, nil, env, "netbox", "branches", "create", "cmd-made")
	if r.code != exitUsage || !strings.Contains(r.stderr, "netbox.manage_branches") {
		t.Errorf("netbox branches create, branch management off: exit code %d\nstderr: %s", r.code, r.stderr)
	}

	managing := append(slices.Clone(env), "TRUEUP_NETBOX_MANAGE_BRANCHES=true")
	got := runCreateJSON(t, func(*app) {}, managing, exitOK, "cmd-made", "--change", "CHG-24")
	if !got.Created || !got.Ready || got.Branch == nil || got.Branch.Status != "ready" || !got.Branch.CreatedByTrueUp ||
		!strings.Contains(got.Branch.Description, "CHG-24") {
		t.Fatalf("netbox branches create = %+v, branch %+v", got, got.Branch)
	}
	r = runCLI(t, nil, managing, "netbox", "branches", "-o", "json")
	var listed branchesJSON
	if err := json.Unmarshal([]byte(r.stdout), &listed); err != nil || r.code != exitOK {
		t.Fatalf("netbox branches: exit code %d, %v\n%s", r.code, err, r.stdout)
	}
	i := slices.IndexFunc(listed.Branches, func(b branchJSON) bool { return b.Name == "cmd-made" })
	if i < 0 || !listed.Branches[i].CreatedByTrueUp {
		t.Errorf("netbox branches lists %+v, want cmd-made created by TrueUp", listed.Branches)
	}
	// A name NetBox has is refused before anything is sent.
	got = runCreateJSON(t, func(*app) {}, managing, exitCreateRefused, "cmd-made")
	if got.Created || got.RequestID != nil {
		t.Errorf("netbox branches create, again = %+v", got)
	}
	// Started, and completed: the name taken sent nothing.
	if created := auditLog(t, managing, "--action", "branch.created").Events; len(created) != 2 || created[0].Result == created[1].Result {
		t.Errorf("branch.created events = %+v, want the create's start and its completion", created)
	}

	// A token whose user may see branches but not add them is refused by
	// NetBox, and netbox check says so first.
	const username, password = "cmd-create", "Insecure-test-only-create-1" // a dummy, for a disposable NetBox
	var user struct{ ID int64 }
	if err := nb.Post(ctx, "/api/users/users/", map[string]any{"username": username, "password": password}, &user); err != nil {
		t.Fatal(err)
	}
	if err := nb.Post(ctx, "/api/users/permissions/", map[string]any{
		"name": "cmd create view", "object_types": append(names(writeTypes()), "netbox_branching.branch"), "actions": []string{"view"}, "users": []int64{user.ID},
	}, nil); err != nil {
		t.Fatal(err)
	}
	writer, err := nb.UserWriteToken(ctx, username, password)
	if err != nil {
		t.Fatal(err)
	}
	limited := append(netboxEnv(t, writer), "TRUEUP_DATA_DIR="+t.TempDir(), "TRUEUP_NETBOX_BRANCHING=true", "TRUEUP_NETBOX_MANAGE_BRANCHES=true")
	r = runCLI(t, nil, limited, "netbox", "check")
	if r.code != exitCannotWrite || !strings.Contains(r.stderr, "the add permission on") || !strings.Contains(r.stderr, "netbox_branching.branch") {
		t.Errorf("netbox check, a token that may not add branches: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	got = runCreateJSON(t, func(*app) {}, limited, exitCreateRefused, "cmd-refused")
	if got.Created || got.OK {
		t.Errorf("netbox branches create, refused = %+v", got)
	}
	var none struct{ Count int }
	if err := nb.Get(ctx, "/api/plugins/branching/branches/", map[string][]string{"name": {"cmd-refused"}}, &none); err != nil || none.Count != 0 {
		t.Errorf("NetBox has %d branches named cmd-refused (%v), want none", none.Count, err)
	}
}
