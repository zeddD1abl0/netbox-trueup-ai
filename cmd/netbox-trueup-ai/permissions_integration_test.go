//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// permissionsEnv sets netbox.branching and netbox.manage_branches in env,
// replacing any earlier values.
func permissionsEnv(env []string, branching, manage bool) []string {
	out := make([]string, 0, len(env)+2)
	for _, kv := range env {
		if strings.HasPrefix(kv, "TRUEUP_NETBOX_BRANCHING=") || strings.HasPrefix(kv, "TRUEUP_NETBOX_MANAGE_BRANCHES=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		fmt.Sprintf("TRUEUP_NETBOX_BRANCHING=%t", branching),
		fmt.Sprintf("TRUEUP_NETBOX_MANAGE_BRANCHES=%t", manage),
	)
}

// withToken returns env with netbox.token_file pointing at token.
func withToken(t *testing.T, env []string, token config.Secret) []string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "token", token.Reveal()+"\n")
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "TRUEUP_NETBOX_TOKEN_FILE=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "TRUEUP_NETBOX_TOKEN_FILE="+filepath.Join(dir, "token"))
}

// exportPermissions runs permissions export and decodes its JSON.
func exportPermissions(t *testing.T, env []string, branching, manage bool) []netbox.ObjectPermission {
	t.Helper()
	r := runCLI(t, nil, permissionsEnv(env, branching, manage), "permissions", "export", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("permissions export: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var perms []netbox.ObjectPermission
	if err := json.Unmarshal([]byte(r.stdout), &perms); err != nil {
		t.Fatalf("permissions export -o json printed %q: %v", r.stdout, err)
	}
	return perms
}

// createdPermission is an ObjectPermission NetBox created from the export.
type createdPermission struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Actions     []string `json:"actions"`
	ObjectTypes []string `json:"object_types"`
}

// importPermissions POSTs the export to NetBox's permissions API, as a person
// importing the file does.
func importPermissions(t *testing.T, ctx context.Context, perms []netbox.ObjectPermission) []createdPermission {
	t.Helper()
	var created []createdPermission
	if err := nb.Post(ctx, "/api/users/permissions/", perms, &created); err != nil {
		t.Fatalf("import permissions: %v", err)
	}
	if len(created) != len(perms) {
		t.Fatalf("NetBox created %d permissions, want %d", len(created), len(perms))
	}
	return created
}

// createUser makes a regular NetBox user, not a superuser.
func createUser(t *testing.T, ctx context.Context, username, password string) int64 {
	t.Helper()
	var user struct{ ID int64 }
	if err := nb.Post(ctx, "/api/users/users/", map[string]any{"username": username, "password": password}, &user); err != nil {
		t.Fatalf("create user %s: %v", username, err)
	}
	return user.ID
}

// assignPermissions assigns each permission but omit to userID, adding the
// user to the permission's existing users.
func assignPermissions(t *testing.T, ctx context.Context, perms []createdPermission, userID int64, omit string) {
	t.Helper()
	for _, p := range perms {
		if p.Name == omit {
			continue
		}
		path := fmt.Sprintf("/api/users/permissions/%d/", p.ID)
		var current struct {
			Users []struct {
				ID int64 `json:"id"`
			} `json:"users"`
		}
		if err := nb.Get(ctx, path, nil, &current); err != nil {
			t.Fatalf("read permission %s: %v", p.Name, err)
		}
		ids := make([]int64, 0, len(current.Users)+1)
		for _, u := range current.Users {
			ids = append(ids, u.ID)
		}
		if !slices.Contains(ids, userID) {
			ids = append(ids, userID)
		}
		if err := nb.Patch(ctx, path, map[string]any{"users": ids}, nil); err != nil {
			t.Fatalf("assign %s to user %d: %v", p.Name, userID, err)
		}
	}
}

// userWithPermissions creates a regular user, assigns it the permissions but
// omit, and provisions a write-enabled token for it.
func userWithPermissions(t *testing.T, ctx context.Context, username, password string, perms []createdPermission, omit string) (config.Secret, int64) {
	t.Helper()
	userID := createUser(t, ctx, username, password)
	assignPermissions(t, ctx, perms, userID, omit)
	token, err := nb.UserWriteToken(ctx, username, password)
	if err != nil {
		t.Fatalf("provision token for %s: %v", username, err)
	}
	return token, userID
}

// checkPermissionsNever checks that the imported permissions grant none of
// the actions or object types TrueUp never needs.
func checkPermissionsNever(t *testing.T, perms []createdPermission) {
	t.Helper()
	forbiddenActions := []string{"delete", "merge", "revert", "archive", "sync", "migrate", "bypass"}
	forbiddenTypes := []string{
		"netbox_changes.policy", "core.job", "core.objectchange", "users.user", "users.token",
		"users.objectpermission", "extras.tag", "dcim.porttemplatemapping",
		"netbox_branching.branchevent", "netbox_branching.changediff",
	}
	for _, p := range perms {
		for _, a := range p.Actions {
			if slices.Contains(forbiddenActions, a) {
				t.Errorf("permission %s grants forbidden action %q", p.Name, a)
			}
		}
		for _, ot := range p.ObjectTypes {
			if slices.Contains(forbiddenTypes, ot) {
				t.Errorf("permission %s names forbidden object type %q", p.Name, ot)
			}
		}
	}
}

// checkUserHasOnly checks that userID has exactly the imported permissions
// but omit, and no others.
func checkUserHasOnly(t *testing.T, ctx context.Context, userID int64, perms []createdPermission, omit string) {
	t.Helper()
	var user struct {
		Permissions []struct {
			Name string `json:"name"`
		} `json:"permissions"`
	}
	if err := nb.Get(ctx, fmt.Sprintf("/api/users/users/%d/", userID), nil, &user); err != nil {
		t.Fatalf("read user %d: %v", userID, err)
	}
	var got, want []string
	for _, p := range user.Permissions {
		got = append(got, p.Name)
	}
	for _, p := range perms {
		if p.Name != omit {
			want = append(want, p.Name)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("user %d's permissions (-want +got):\n%s", userID, diff)
	}
}

// checkNetBoxWithToken runs netbox check with token and returns its result.
func checkNetBoxWithToken(t *testing.T, env []string, token config.Secret, branching, manage bool, wantCode int) checkJSON {
	t.Helper()
	r := runCLI(t, nil, withToken(t, permissionsEnv(env, branching, manage), token), "netbox", "check", "-o", "json")
	if r.code != wantCode {
		t.Fatalf("netbox check: exit code %d, want %d\nstdout: %s\nstderr: %s", r.code, wantCode, r.stdout, r.stderr)
	}
	var got checkJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("netbox check -o json printed %q: %v", r.stdout, err)
	}
	return got
}

// seedPermissionsTarget seeds NetBox with target's Co and CODE-1, with a rear
// port and a front port mapped to another position, as the plan's update
// needs.
func seedPermissionsTarget(t *testing.T, target planTarget) {
	t.Helper()
	ctx := t.Context()
	co := target.prefix + " Co"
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
}

// planForPermissions sets up target's source, seeds NetBox, imports the
// target's objects, and builds a plan in main (or in branch, when it isn't
// empty), returning the environment, the app configuration and the plan's ID.
func planForPermissions(t *testing.T, target planTarget, branching, manage bool, branch string) (env []string, configure func(*app), planID int64) {
	t.Helper()
	ctx := t.Context()
	repo, pool, _ := libraryRepo(t, target.files())
	env = parityEnv(t, repo, false)
	configure = trust(pool)
	fetched(t, pool, env)
	seedPermissionsTarget(t, target)
	co := target.prefix + " Co"
	runLinks(t, configure, env, exitOK, "import", "--manufacturer", co)
	runLinks(t, configure, env, exitOK, "import", "--model", target.code+"-3")
	planEnv := permissionsEnv(env, branching, manage)
	planArgs := []string{"plan"}
	if branch != "" {
		if _, err := nb.CreateBranch(ctx, branch, "TrueUp's permissions tests"); err != nil {
			t.Fatal(err)
		}
		planArgs = append(planArgs, "--branch", branch)
	} else if branching {
		planEnv = append(planEnv, "TRUEUP_NETBOX_PROTECT_MAIN=false")
	}
	out := runPlanJSON(t, configure, planEnv, exitOK, planArgs...)
	return env, configure, *out.Plan.ID
}

// TestPermissionsExportInNetBox imports the export into NetBox, gives a
// regular user only those permissions, and checks that its write-enabled
// token passes netbox check and applies a plan, in main and in a branch.
func TestPermissionsExportInNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("main", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Perm Main", code: "PM"}
		branching := nb.Profile == netboxtest.Branching
		env, configure, planID := planForPermissions(t, target, branching, false, "") //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, branching, false)                          //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		checkPermissionsNever(t, created)
		token, userID := userWithPermissions(t, ctx, "perm-main", "Insecure-test-only-perm-main-1", created, "")
		checkUserHasOnly(t, ctx, userID, created, "")
		got := checkNetBoxWithToken(t, env, token, branching, false, exitOK) //nolint:contextcheck // runCLI uses t.Context()
		if !got.OK || !got.Readable || !got.Writable {
			t.Errorf("netbox check with the least-privilege token = %+v", got)
		}
		applyEnv := withToken(t, permissionsEnv(env, branching, false), token)
		if branching {
			applyEnv = append(applyEnv, "TRUEUP_NETBOX_PROTECT_MAIN=false")
		}
		applied := runApplyJSON(t, configure, applyEnv, exitOK, "apply", strconv.FormatInt(planID, 10)) //nolint:contextcheck // runCLIApp uses t.Context()
		if applied.Plan.State != store.PlanApplied {
			t.Errorf("apply with the least-privilege token = %+v", applied)
		}
	})

	t.Run("branch", func(t *testing.T) {
		if nb.Profile != netboxtest.Branching {
			t.Skip("netbox-branching is in the branching profile alone")
		}
		t.Parallel()
		target := planTarget{prefix: "Perm Branch", code: "PB", branch: "cmd-perm-branch"}
		env, configure, planID := planForPermissions(t, target, true, false, target.branch) //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, true, false)                                     //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		checkPermissionsNever(t, created)
		token, userID := userWithPermissions(t, ctx, "perm-branch", "Insecure-test-only-perm-branch-1", created, "")
		checkUserHasOnly(t, ctx, userID, created, "")
		got := checkNetBoxWithToken(t, env, token, true, false, exitOK) //nolint:contextcheck // runCLI uses t.Context()
		if !got.OK || !got.Readable || !got.Writable {
			t.Errorf("netbox check with the least-privilege token = %+v", got)
		}
		applyEnv := withToken(t, permissionsEnv(env, true, false), token)
		applied := runApplyJSON(t, configure, applyEnv, exitOK, "apply", strconv.FormatInt(planID, 10)) //nolint:contextcheck // runCLIApp uses t.Context()
		if applied.Plan.State != store.PlanApplied {
			t.Errorf("apply in the branch with the least-privilege token = %+v", applied)
		}
	})

	t.Run("branch management", func(t *testing.T) {
		if nb.Profile != netboxtest.Branching {
			t.Skip("netbox-branching is in the branching profile alone")
		}
		t.Parallel()
		target := planTarget{prefix: "Perm Manage", code: "PG"}
		env, configure, _ := planForPermissions(t, target, true, true, "") //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, true, true)                     //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		checkPermissionsNever(t, created)
		token, userID := userWithPermissions(t, ctx, "perm-manage", "Insecure-test-only-perm-manage-1", created, "")
		checkUserHasOnly(t, ctx, userID, created, "")
		got := checkNetBoxWithToken(t, env, token, true, true, exitOK) //nolint:contextcheck // runCLI uses t.Context()
		if !got.OK || !got.Readable || !got.Writable {
			t.Errorf("netbox check with the least-privilege token = %+v", got)
		}
		// The least-privilege token creates a branch, then plans and applies
		// in it.
		createEnv := withToken(t, permissionsEnv(env, true, true), token)
		branch := "cmd-perm-created"
		if r := runCLIApp(t, nil, configure, createEnv, "netbox", "branches", "create", branch, "--wait", "2m"); r.code != exitOK { //nolint:contextcheck // runCLIApp uses t.Context()
			t.Fatalf("netbox branches create with the least-privilege token: exit code %d\nstderr: %s", r.code, r.stderr)
		}
		out := runPlanJSON(t, configure, createEnv, exitOK, "plan", "--branch", branch)                        //nolint:contextcheck // runCLIApp uses t.Context()
		applied := runApplyJSON(t, configure, createEnv, exitOK, "apply", strconv.FormatInt(*out.Plan.ID, 10)) //nolint:contextcheck // runCLIApp uses t.Context()
		if applied.Plan.State != store.PlanApplied {
			t.Errorf("apply in the created branch with the least-privilege token = %+v", applied)
		}
	})
}

// TestPermissionsOneFewerInNetBox checks that a token with one permission
// fewer fails where it should: netbox check, and the command that needs it.
func TestPermissionsOneFewerInNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	branching := nb.Profile == netboxtest.Branching

	t.Run("view", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Perm No View", code: "PV"}
		env, configure, _ := planForPermissions(t, target, branching, false, "") //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, branching, false)                     //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		token, _ := userWithPermissions(t, ctx, "perm-no-view", "Insecure-test-only-perm-no-view-1", created, "TrueUp: view")
		checkNetBoxWithToken(t, env, token, branching, false, exitCannotRead) //nolint:contextcheck // runCLI uses t.Context()
		compareEnv := withToken(t, permissionsEnv(env, branching, false), token)
		r := runCLIApp(t, nil, configure, compareEnv, "compare", "--manufacturer", target.prefix+" Co") //nolint:contextcheck // runCLIApp uses t.Context()
		if r.code != exitFailure || !strings.Contains(r.stderr, "403") {
			t.Errorf("compare without view: exit code %d, stderr %q; want 1 and a 403", r.code, r.stderr)
		}
	})

	t.Run("add", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Perm No Add", code: "PA"}
		env, configure, planID := planForPermissions(t, target, branching, false, "") //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, branching, false)                          //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		token, _ := userWithPermissions(t, ctx, "perm-no-add", "Insecure-test-only-perm-no-add-1", created, "TrueUp: add")
		checkNetBoxWithToken(t, env, token, branching, false, exitCannotWrite) //nolint:contextcheck // runCLI uses t.Context()
		applyEnv := withToken(t, permissionsEnv(env, branching, false), token)
		if branching {
			applyEnv = append(applyEnv, "TRUEUP_NETBOX_PROTECT_MAIN=false")
		}
		r := runCLIApp(t, nil, configure, applyEnv, "apply", strconv.FormatInt(planID, 10)) //nolint:contextcheck // runCLIApp uses t.Context()
		if r.code != exitApplyStopped || !strings.Contains(r.stderr, "NetBox made no change") {
			t.Errorf("apply without add: exit code %d, stderr %q; want 5 and a refusal", r.code, r.stderr)
		}
	})

	t.Run("change", func(t *testing.T) {
		t.Parallel()
		target := planTarget{prefix: "Perm No Change", code: "PC"}
		env, configure, planID := planForPermissions(t, target, branching, false, "") //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, branching, false)                          //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		token, _ := userWithPermissions(t, ctx, "perm-no-change", "Insecure-test-only-perm-no-change-1", created, "TrueUp: change")
		checkNetBoxWithToken(t, env, token, branching, false, exitCannotWrite) //nolint:contextcheck // runCLI uses t.Context()
		applyEnv := withToken(t, permissionsEnv(env, branching, false), token)
		if branching {
			applyEnv = append(applyEnv, "TRUEUP_NETBOX_PROTECT_MAIN=false")
		}
		r := runCLIApp(t, nil, configure, applyEnv, "apply", strconv.FormatInt(planID, 10)) //nolint:contextcheck // runCLIApp uses t.Context()
		if r.code != exitApplyStopped || !strings.Contains(r.stderr, "NetBox made no change") {
			t.Errorf("apply without change: exit code %d, stderr %q; want 5 and a refusal", r.code, r.stderr)
		}
	})

	t.Run("branch view", func(t *testing.T) {
		if !branching {
			t.Skip("netbox-branching is in the branching profile alone")
		}
		t.Parallel()
		target := planTarget{prefix: "Perm No Branch View", code: "PBV"}
		env, configure, _ := planForPermissions(t, target, true, false, "") //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, true, false)                     //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		token, _ := userWithPermissions(t, ctx, "perm-no-branch-view", "Insecure-test-only-perm-no-branch-view-1", created, "TrueUp: branch view")
		checkNetBoxWithToken(t, env, token, true, false, exitCannotRead) //nolint:contextcheck // runCLI uses t.Context()
		branchesEnv := withToken(t, permissionsEnv(env, true, false), token)
		r := runCLIApp(t, nil, configure, branchesEnv, "netbox", "branches") //nolint:contextcheck // runCLIApp uses t.Context()
		if r.code != exitFailure || !strings.Contains(r.stderr, "can't view NetBox's branches") {
			t.Errorf("netbox branches without branch view: exit code %d, stderr %q; want 1 and a view-permission error", r.code, r.stderr)
		}
	})

	t.Run("branch add", func(t *testing.T) {
		if !branching {
			t.Skip("netbox-branching is in the branching profile alone")
		}
		t.Parallel()
		target := planTarget{prefix: "Perm No Branch Add", code: "PBA"}
		env, configure, _ := planForPermissions(t, target, true, true, "") //nolint:contextcheck // parityEnv and runCLI use t.Context()
		perms := exportPermissions(t, env, true, true)                     //nolint:contextcheck // runCLI uses t.Context()
		created := importPermissions(t, ctx, perms)
		token, _ := userWithPermissions(t, ctx, "perm-no-branch-add", "Insecure-test-only-perm-no-branch-add-1", created, "TrueUp: branch add")
		checkNetBoxWithToken(t, env, token, true, true, exitCannotWrite) //nolint:contextcheck // runCLI uses t.Context()
		createEnv := withToken(t, permissionsEnv(env, true, true), token)
		r := runCLIApp(t, nil, configure, createEnv, "netbox", "branches", "create", "cmd-perm-refused", "--wait", "2m") //nolint:contextcheck // runCLIApp uses t.Context()
		if r.code != exitCreateRefused || !strings.Contains(r.stderr, "nothing was created") {
			t.Errorf("netbox branches create without branch add: exit code %d, stderr %q; want 4 and a refusal", r.code, r.stderr)
		}
	})
}
