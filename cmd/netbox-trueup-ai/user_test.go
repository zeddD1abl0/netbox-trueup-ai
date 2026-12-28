package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// userPassword is a password that passes the default policy.
const userPassword = "correct horse battery"

// userEnv returns the environment of a command using a fresh database.
func userEnv(t *testing.T) []string {
	t.Helper()
	return []string{"TRUEUP_DATA_DIR=" + t.TempDir()}
}

// pipe returns a configure that makes the command read its passwords from
// stdin, as a script piping one does.
func pipe(password string) func(*app) {
	return func(a *app) { a.stdin = strings.NewReader(password) }
}

func TestUserCommands(t *testing.T) {
	t.Parallel()
	env := userEnv(t)

	// A password shorter than the policy is refused before anything is
	// written.
	r := runCLIApp(t, nil, pipe("short"), env, "user", "create", "alice")
	if r.code != exitFailure || !strings.Contains(r.stderr, "shorter than 12 characters") {
		t.Errorf("user create with a short password: exit code %d, stderr %q", r.code, r.stderr)
	}
	// An empty stdin has nothing to read.
	if r := runCLIApp(t, nil, pipe(""), env, "user", "create", "alice"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "no password on standard input") {
		t.Errorf("user create with no password: exit code %d, stderr %q", r.code, r.stderr)
	}
	// A username that isn't one after lowercasing is a usage error.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "Bad User!"); r.code != exitUsage ||
		!strings.Contains(r.stderr, "not a valid username") {
		t.Errorf("user create Bad User!: exit code %d, stderr %q; want %d", r.code, r.stderr, exitUsage)
	}
	// user create with no username at all is a usage error too.
	if r := runCLI(t, nil, env, "user", "create"); r.code != exitUsage {
		t.Errorf("user create with no username: exit code %d, want %d", r.code, exitUsage)
	}

	// Alice, with no roles; the username is stored lowercase.
	r = runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "ALICE")
	if r.code != exitOK || r.stdout != "created user alice\n" {
		t.Fatalf("user create ALICE: exit code %d, stdout %q\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	// The same name again is refused.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "alice"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "already recorded") {
		t.Errorf("user create alice again: exit code %d, stderr %q", r.code, r.stderr)
	}

	// Bob, an administrator, as JSON.
	r = runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "bob", "--admin", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("user create bob --admin: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var created userCreateJSON
	if err := json.Unmarshal([]byte(r.stdout), &created); err != nil {
		t.Fatal(err)
	}
	if created != (userCreateJSON{Username: "bob", Admin: true}) {
		t.Errorf("user create bob --admin = %+v", created)
	}

	// passwd an unknown user is refused.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "passwd", "nobody"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "not") || !strings.Contains(r.stderr, "nobody") {
		t.Errorf("user passwd nobody: exit code %d, stderr %q", r.code, r.stderr)
	}
	r = runCLIApp(t, nil, pipe("another correct horse"), env, "user", "passwd", "alice")
	if r.code != exitOK || r.stdout != "changed password for alice (0 sessions revoked)\n" {
		t.Errorf("user passwd alice: exit code %d, stdout %q", r.code, r.stdout)
	}

	// The last enabled administrator can't be disabled or deleted while
	// local accounts are enabled.
	if r := runCLI(t, nil, env, "user", "disable", "bob"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "create another administrator first") {
		t.Errorf("user disable the last administrator: exit code %d, stderr %q", r.code, r.stderr)
	}
	if r := runCLI(t, nil, env, "user", "delete", "bob"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "create another administrator first") {
		t.Errorf("user delete the last administrator: exit code %d, stderr %q", r.code, r.stderr)
	}

	// disable alice, then disabling her again changes nothing.
	r = runCLI(t, nil, env, "user", "disable", "alice", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("user disable alice: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var disabled userSessionsJSON
	if err := json.Unmarshal([]byte(r.stdout), &disabled); err != nil {
		t.Fatal(err)
	}
	if disabled != (userSessionsJSON{Username: "alice", SessionsRevoked: 0}) {
		t.Errorf("user disable alice = %+v", disabled)
	}
	if r := runCLI(t, nil, env, "user", "disable", "alice"); r.code != exitOK ||
		r.stdout != "disabled user alice (0 sessions revoked)\n" {
		t.Errorf("user disable alice again: exit code %d, stdout %q", r.code, r.stdout)
	}
	// passwd a disabled user still works: disabling isn't deleting.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "passwd", "alice"); r.code != exitOK {
		t.Errorf("user passwd alice after disabling: exit code %d\nstderr: %s", r.code, r.stderr)
	}

	// The list shows both, with their statuses and roles.
	r = runCLI(t, nil, env, "user", "list")
	if r.code != exitOK {
		t.Fatalf("user list: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	for _, want := range []string{"USERNAME", "KIND", "alice     local  disabled  -              ", "bob       local  enabled   administrator  "} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("user list is missing %q:\n%s", want, r.stdout)
		}
	}
	r = runCLI(t, nil, env, "user", "list", "-o", "json")
	var list userListJSON
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Users) != 2 {
		t.Fatalf("user list = %d users, want 2:\n%s", len(list.Users), r.stdout)
	}
	alice, bob := list.Users[0], list.Users[1]
	if alice.Username != "alice" || alice.Kind != "local" || !alice.Disabled || len(alice.Roles) != 0 ||
		alice.CreatedAt.IsZero() || alice.LastSignInAt != nil {
		t.Errorf("user list alice = %+v", alice)
	}
	if bob.Username != "bob" || bob.Kind != "local" || bob.Disabled || len(bob.Roles) != 1 || bob.Roles[0] != "administrator" ||
		bob.CreatedAt.IsZero() || bob.LastSignInAt != nil {
		t.Errorf("user list bob = %+v", bob)
	}

	// delete alice; bob stays.
	r = runCLI(t, nil, env, "user", "delete", "alice", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("user delete alice: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var deleted userDeleteJSON
	if err := json.Unmarshal([]byte(r.stdout), &deleted); err != nil {
		t.Fatal(err)
	}
	if deleted != (userDeleteJSON{Username: "alice", Deleted: true}) {
		t.Errorf("user delete alice = %+v", deleted)
	}
	if r := runCLI(t, nil, env, "user", "delete", "alice"); r.code != exitFailure {
		t.Errorf("user delete alice again: exit code %d, want %d", r.code, exitFailure)
	}

	// The audit log holds every change, as the command-line actor, with
	// no authentication method.
	events := auditLog(t, env, "--action", "user.created", "--action", "role.granted",
		"--action", "user.password_changed", "--action", "user.disabled", "--action", "user.deleted")
	type userEvent struct{ Action, Object, Details string }
	var got []userEvent
	for _, e := range events.Events {
		if e.Actor.Kind != "os_user" || e.Through != "cli" || e.AuthMethod != nil {
			t.Errorf("event %d: actor %s through %s, method %v; want tester at the command line with no method",
				e.ID, e.Actor.Kind, e.Through, e.AuthMethod)
		}
		var details bytes.Buffer
		if err := json.Compact(&details, e.Details); err != nil {
			t.Fatal(err)
		}
		got = append(got, userEvent{e.Action, *e.Object, details.String()})
	}
	want := []userEvent{
		{"user.created", "alice", `{"admin":false}`},
		{"user.created", "bob", `{"admin":true}`},
		{"role.granted", "bob", `{"role":"administrator"}`},
		{"user.password_changed", "alice", `{"sessions_revoked":0}`},
		{"user.disabled", "alice", `{"sessions_revoked":0}`},
		{"user.password_changed", "alice", `{"sessions_revoked":0}`},
		{"user.deleted", "alice", `{"roles":[],"sessions_revoked":0}`},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("audit (-want +got):\n%s", diff)
	}
}

func TestUserLocalDisabled(t *testing.T) {
	t.Parallel()
	env := []string{"TRUEUP_DATA_DIR=" + t.TempDir()}

	// Create an administrator while local accounts are enabled.
	if r := runCLIApp(t, nil, pipe(userPassword), env, "user", "create", "alice", "--admin"); r.code != exitOK {
		t.Fatalf("user create alice --admin: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	off := []string{env[0], "TRUEUP_AUTH_LOCAL_ENABLED=false"}

	// create and passwd refuse, naming the setting; they don't touch the
	// store first.
	if r := runCLIApp(t, nil, pipe(userPassword), off, "user", "create", "bob"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "auth.local.enabled") {
		t.Errorf("user create with local accounts disabled: exit code %d, stderr %q; want %d and the setting",
			r.code, r.stderr, exitFailure)
	}
	if r := runCLIApp(t, nil, pipe(userPassword), off, "user", "passwd", "alice"); r.code != exitFailure ||
		!strings.Contains(r.stderr, "auth.local.enabled") {
		t.Errorf("user passwd with local accounts disabled: exit code %d, stderr %q", r.code, r.stderr)
	}

	// list still works, and disable and delete lift the last-administrator
	// guard: that is how the last account goes once no one can sign in
	// with local accounts.
	if r := runCLI(t, nil, off, "user", "list"); r.code != exitOK || !strings.Contains(r.stdout, "alice") {
		t.Errorf("user list with local accounts disabled: exit code %d, stdout %q", r.code, r.stdout)
	}
	if r := runCLI(t, nil, off, "user", "disable", "alice"); r.code != exitOK ||
		r.stdout != "disabled user alice (0 sessions revoked)\n" {
		t.Errorf("user disable the last administrator with local accounts disabled: exit code %d, stdout %q\nstderr: %s",
			r.code, r.stdout, r.stderr)
	}
	if r := runCLI(t, nil, off, "user", "delete", "alice"); r.code != exitOK || r.stdout != "deleted user alice\n" {
		t.Errorf("user delete the last administrator with local accounts disabled: exit code %d, stdout %q\nstderr: %s",
			r.code, r.stdout, r.stderr)
	}
}

func TestServeNeedsASignInMethod(t *testing.T) {
	t.Parallel()
	env := []string{"TRUEUP_DATA_DIR=" + t.TempDir(), "TRUEUP_AUTH_LOCAL_ENABLED=false"}
	// serve won't start with no way to sign in, but says so as a
	// configuration error, without opening the database.
	r := runCLI(t, nil, env, "serve")
	if r.code != exitConfig || !strings.Contains(r.stderr, "auth.local.enabled") || !strings.Contains(r.stderr, "auth.oidc.enabled") {
		t.Errorf("serve with no sign-in method: exit code %d, stderr %q; want %d and the settings",
			r.code, r.stderr, exitConfig)
	}
}

// TestUserOIDCAccount checks that an account provisioned by OpenID Connect
// is listed with its kind and that user passwd refuses it by name.
func TestUserOIDCAccount(t *testing.T) {
	t.Parallel()
	dataDir := t.TempDir()
	env := []string{"TRUEUP_DATA_DIR=" + dataDir}
	s := openStoreIn(t, dataDir)
	_, tokenHash, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SignInOIDC(t.Context(), store.OIDCSignIn{
		Issuer: "https://idp.example.com", Subject: "sub-1",
		Email: "alice@example.com", DisplayName: "Alice",
		UsernameBase: "alice", Groups: []string{"netops"},
		TokenHash: tokenHash, AuthMethod: "oidc",
		IdleTimeout: time.Hour, AbsoluteTimeout: 24 * time.Hour,
		At: time.Now(),
	}); err != nil {
		t.Fatalf("SignInOIDC: %v", err)
	}

	r := runCLI(t, nil, env, "user", "list")
	if r.code != exitOK || !strings.Contains(r.stdout, "alice     oidc  enabled") {
		t.Errorf("user list with an OIDC account: exit code %d, stdout %q\nstderr: %s", r.code, r.stdout, r.stderr)
	}
	r = runCLI(t, nil, env, "user", "list", "-o", "json")
	var list userListJSON
	if err := json.Unmarshal([]byte(r.stdout), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Users) != 1 || list.Users[0].Username != "alice" || list.Users[0].Kind != "oidc" {
		t.Errorf("user list JSON = %+v", list.Users)
	}

	r = runCLIApp(t, nil, pipe(userPassword), env, "user", "passwd", "alice")
	if r.code != exitFailure || !strings.Contains(r.stderr, "OpenID Connect") {
		t.Errorf("user passwd an OIDC account: exit code %d, stderr %q; want %d naming OpenID Connect",
			r.code, r.stderr, exitFailure)
	}
}
