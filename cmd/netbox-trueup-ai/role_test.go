package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestRoleCommands walks the role and grant CLI against a fresh store:
// the built-ins are listed, custom roles are created, updated and
// deleted, and roles are granted to and revoked from accounts.
func TestRoleCommands(t *testing.T) {
	t.Parallel()
	env := userEnv(t)

	// A fresh store carries the four built-ins and nothing else.
	r := runCLI(t, nil, env, "role", "list")
	if r.code != exitOK {
		t.Fatalf("role list: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	for _, want := range []string{"viewer", "operator", "approver", "administrator"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("role list is missing %s:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "netops") {
		t.Errorf("a fresh store shouldn't list a custom role:\n%s", r.stdout)
	}

	// A name that isn't one after lowercasing is a usage error, and so
	// is an action TrueUp doesn't know: both before the store opens.
	if r := runCLI(t, nil, env, "role", "create", "Bad Role!"); r.code != exitUsage ||
		!strings.Contains(r.stderr, "not a valid name") {
		t.Errorf("role create Bad Role!: exit code %d, stderr %q; want %d", r.code, r.stderr, exitUsage)
	}
	if r := runCLI(t, nil, env, "role", "create", "netops", "--action", "teleport"); r.code != exitUsage ||
		!strings.Contains(r.stderr, "not one of TrueUp's actions") {
		t.Errorf("role create --action teleport: exit code %d, stderr %q; want %d", r.code, r.stderr, exitUsage)
	}
	// A role update with neither --action nor --description has
	// nothing to do.
	if r := runCLI(t, nil, env, "role", "update", "netops"); r.code != exitUsage ||
		!strings.Contains(r.stderr, "nothing to update") {
		t.Errorf("role update with no flags: exit code %d, stderr %q; want %d", r.code, r.stderr, exitUsage)
	}

	// Create netops with two actions, as JSON.
	r = runCLI(t, nil, env,
		"role", "create", "Netops", "--description", "Network operators.",
		"--action", "plan", "--action", "view", "--action", "view", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("role create Netops: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var created roleJSON
	if err := json.Unmarshal([]byte(r.stdout), &created); err != nil {
		t.Fatal(err)
	}
	// The name is stored lowercase; the actions are deduplicated and
	// sorted in the matrix's order.
	if created.Name != "netops" || created.System || created.Description != "Network operators." ||
		strings.Join(created.Actions, ",") != "view,plan" {
		t.Errorf("role create Netops = %+v", created)
	}

	// The same name again is refused, and so is a built-in's name.
	if r := runCLI(t, nil, env, "role", "create", "netops"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "already recorded") {
		t.Errorf("role create netops again: exit code %d, stderr %q", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "role", "create", "viewer"); r.code != exitFailure {
		t.Errorf("role create viewer: exit code %d, want %d\nstderr: %s", r.code, exitFailure, r.stderr)
	}

	// A built-in can't be updated or deleted.
	if r := runCLI(t, nil, env, "role", "update", "viewer", "--description", "nope"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "built-in role can't be changed") {
		t.Errorf("role update viewer: exit code %d, stderr %q", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "role", "delete", "viewer"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "built-in role can't be changed") {
		t.Errorf("role delete viewer: exit code %d, stderr %q", r.code, r.stderr)
	}

	// update --action replaces the whole set; --description alone
	// keeps the actions.
	r = runCLI(t, nil, env, "role", "update", "netops", "--action", "view")
	if r.code != exitOK || r.stdout != "updated role netops\n" {
		t.Fatalf("role update netops --action view: exit code %d, stdout %q\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	r = runCLI(t, nil, env, "role", "update", "netops", "--description", "Renamed.", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("role update netops --description: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var updated roleJSON
	if err := json.Unmarshal([]byte(r.stdout), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Description != "Renamed." || strings.Join(updated.Actions, ",") != "view" {
		t.Errorf("role update netops = %+v, want Renamed. with just view", updated)
	}
	// An unknown role is refused.
	if r := runCLI(t, nil, env, "role", "update", "nobody", "--action", "view"); r.code != exitFailure {
		t.Errorf("role update nobody: exit code %d, want %d\nstderr: %s", r.code, exitFailure, r.stderr)
	}

	// Alice has no roles; grant her viewer, then view again is
	// refused, and so are unknown names on either side.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "alice"); r.code != exitOK {
		t.Fatalf("user create alice: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	r = runCLI(t, nil, env, "user", "grant", "ALICE", "viewer", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("user grant alice viewer: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var grant userGrantJSON
	if err := json.Unmarshal([]byte(r.stdout), &grant); err != nil {
		t.Fatal(err)
	}
	if grant != (userGrantJSON{Username: "alice", Role: "viewer"}) {
		t.Errorf("user grant = %+v", grant)
	}
	if r := runCLI(t, nil, env, "user", "grant", "alice", "viewer"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "already holds role") {
		t.Errorf("user grant alice viewer again: exit code %d, stderr %q", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "grant", "alice", "nosuchrole"); r.code != exitFailure {
		t.Errorf("user grant a role that isn't recorded: exit code %d, want %d\nstderr: %s", r.code, exitFailure, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "revoke", "alice", "approver"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "does not hold role") {
		t.Errorf("user revoke a role alice doesn't hold: exit code %d, stderr %q", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "revoke", "alice", "viewer"); r.code != exitOK ||
		r.stdout != "revoked viewer from alice\n" {
		t.Errorf("user revoke alice viewer: exit code %d, stdout %q\nstderr: %s", r.code, r.stdout, r.stderr)
	}

	// Bob is the only enabled administrator, so he can't be demoted
	// while local accounts are on.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "bob", "--admin"); r.code != exitOK {
		t.Fatalf("user create bob --admin: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "revoke", "bob", "administrator"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "last enabled administrator") {
		t.Errorf("user revoke the last administrator: exit code %d, stderr %q", r.code, r.stderr)
	}
	// Once alice also holds administrator — here through a custom
	// role that grants admin — bob can go back to just viewer.
	if r := runCLI(t, nil, env, "role", "create", "overseer", "--action", "admin"); r.code != exitOK {
		t.Fatalf("role create overseer: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "grant", "alice", "overseer"); r.code != exitOK {
		t.Fatalf("user grant alice overseer: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "revoke", "bob", "administrator"); r.code != exitOK {
		t.Errorf("user revoke bob administrator once alice holds admin: exit code %d\nstderr: %s", r.code, r.stderr)
	}

	// A role still granted can't be deleted; alice holds overseer.
	if r := runCLI(t, nil, env, "role", "delete", "overseer"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "still granted or mapped") {
		t.Errorf("role delete a granted role: exit code %d, stderr %q", r.code, r.stderr)
	}
	// Alice is now the only enabled administrator, so she can't lose
	// overseer either: give bob the built-in back first, and the
	// revoke leaves overseer with no grants at all.
	if r := runCLI(t, nil, env, "user", "grant", "bob", "administrator"); r.code != exitOK {
		t.Fatalf("user grant bob administrator: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "revoke", "alice", "overseer"); r.code != exitOK {
		t.Fatalf("user revoke alice overseer: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	r = runCLI(t, nil, env, "role", "delete", "overseer", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("role delete overseer: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var deleted roleDeleteJSON
	if err := json.Unmarshal([]byte(r.stdout), &deleted); err != nil {
		t.Fatal(err)
	}
	if deleted != (roleDeleteJSON{Name: "overseer", Deleted: true}) {
		t.Errorf("role delete = %+v", deleted)
	}
	// Deleting an unknown role is refused.
	if r := runCLI(t, nil, env, "role", "delete", "overseer"); r.code != exitFailure {
		t.Errorf("role delete overseer again: exit code %d, want %d\nstderr: %s", r.code, exitFailure, r.stderr)
	}

	// The list shows netops as custom, granted to no one, with its
	// single action.
	r = runCLI(t, nil, env, "role", "list", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("role list -o json: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var list roleListJSON
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	var netops *roleJSON
	for i := range list.Roles {
		if list.Roles[i].Name == "netops" {
			netops = &list.Roles[i]
		}
	}
	if netops == nil {
		t.Fatalf("role list is missing netops: %s", r.stdout)
	}
	if netops.System || strings.Join(netops.Actions, ",") != "view" || netops.UserGrants != 0 {
		t.Errorf("role list netops = %+v", netops)
	}
}

// TestRoleUpdateLastAdminGuard checks that removing the admin action from a
// role that is the last enabled administrator's only source of it is refused
// while local accounts are on, and allowed once another administrator exists.
func TestRoleUpdateLastAdminGuard(t *testing.T) {
	t.Parallel()
	env := userEnv(t)

	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "alice", "--admin"); r.code != exitOK {
		t.Fatalf("user create alice --admin: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "role", "create", "onlyadmin", "--action", "admin"); r.code != exitOK {
		t.Fatalf("role create onlyadmin: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "grant", "alice", "onlyadmin"); r.code != exitOK {
		t.Fatalf("user grant alice onlyadmin: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "revoke", "alice", "administrator"); r.code != exitOK {
		t.Fatalf("user revoke alice administrator: exit code %d\nstderr: %s", r.code, r.stderr)
	}

	// Alice is now the only enabled administrator, through onlyadmin.
	if r := runCLI(t, nil, env, "role", "update", "onlyadmin", "--action", "view"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "last enabled administrator") {
		t.Errorf("role update removing the last admin's only admin action: exit code %d, stderr %q; want %d and the guard",
			r.code, r.stderr, exitFailure)
	}

	// With another administrator, the update is allowed.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "bob", "--admin"); r.code != exitOK {
		t.Fatalf("user create bob --admin: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "role", "update", "onlyadmin", "--action", "view"); r.code != exitOK {
		t.Errorf("role update with another administrator: exit code %d\nstderr: %s", r.code, r.stderr)
	}
}

// TestRoleCommandUsage checks the shared usage rules of the new commands.
func TestRoleCommandUsage(t *testing.T) {
	t.Parallel()
	env := userEnv(t)

	if r := runCLI(t, nil, env, "role", "list", "extra"); r.code != exitUsage {
		t.Errorf("role list with an argument: exit code %d, want %d", r.code, exitUsage)
	}
	if r := runCLI(t, nil, env, "role", "create"); r.code != exitUsage {
		t.Errorf("role create with no name: exit code %d, want %d", r.code, exitUsage)
	}
	if r := runCLI(t, nil, env, "user", "grant", "alice"); r.code != exitUsage {
		t.Errorf("user grant with no role: exit code %d, want %d", r.code, exitUsage)
	}
	if r := runCLI(t, nil, env, "user", "revoke"); r.code != exitUsage {
		t.Errorf("user revoke with no arguments: exit code %d, want %d", r.code, exitUsage)
	}
}
