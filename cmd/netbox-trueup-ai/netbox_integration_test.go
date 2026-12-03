//go:build integration

package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
)

// netboxEnv points TrueUp at the NetBox TestMain started, with token.
func netboxEnv(t *testing.T, token config.Secret) []string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "token", token.Reveal()+"\n")
	return []string{
		"TRUEUP_NETBOX_URL=" + nb.URL,
		"TRUEUP_NETBOX_TOKEN_FILE=" + filepath.Join(dir, "token"),
	}
}

// netbox check asks NetBox what each token may add and change: the
// superuser's may do everything, a read-only token nothing, whatever its
// user's permissions, and a write-enabled one what they allow.
func TestNetBoxCheckInNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const username, password = "cmd-check", "Insecure-test-only-check-1" // a dummy, for a disposable NetBox
	var user struct{ ID int64 }
	if err := nb.Post(ctx, "/api/users/users/", map[string]any{"username": username, "password": password}, &user); err != nil {
		t.Fatal(err)
	}
	all := names(writeTypes())
	for _, perm := range []map[string]any{
		{"name": "cmd check view", "object_types": all, "actions": []string{"view"}, "users": []int64{user.ID}},
		{"name": "cmd check add", "object_types": []string{"dcim.manufacturer", "dcim.devicetype"}, "actions": []string{"add"}, "users": []int64{user.ID}},
		{"name": "cmd check change", "object_types": all[1:], "actions": []string{"change"}, "users": []int64{user.ID}},
	} {
		if err := nb.Post(ctx, "/api/users/permissions/", perm, nil); err != nil {
			t.Fatal(err)
		}
	}
	readOnly, err := nb.UserToken(ctx, username, password)
	if err != nil {
		t.Fatal(err)
	}
	writer, err := nb.UserWriteToken(ctx, username, password)
	if err != nil {
		t.Fatal(err)
	}

	r := runCLI(t, nil, netboxEnv(t, nb.Token), "netbox", "check", "-o", "json")
	var got checkJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("netbox check -o json printed %q: %v\nstderr: %s", r.stdout, err, r.stderr)
	}
	if r.code != exitOK || !got.OK || !got.Readable || !got.Writable {
		t.Errorf("netbox check with the superuser's token: exit code %d, %+v\nstderr: %s", r.code, got, r.stderr)
	}

	r = runCLI(t, nil, netboxEnv(t, readOnly), "netbox", "check")
	if r.code != exitCannotWrite || !strings.Contains(r.stderr, "NetBox lets a token whose write_enabled is off add and change nothing, so check that too") {
		t.Errorf("netbox check with a read-only token: exit code %d, stderr %q", r.code, r.stderr)
	}

	r = runCLI(t, nil, netboxEnv(t, writer), "netbox", "check")
	want := "Error: the token can't add or change some of the 11 object types TrueUp writes: grant its user " +
		"the add permission on " + strings.Join(all[2:], ", ") + ", and the change permission on dcim.manufacturer\n"
	// With netbox-branching, a warning that netbox.branching is off comes
	// first.
	if r.code != exitCannotWrite || !strings.HasSuffix("\n"+r.stderr, "\n"+want) {
		t.Errorf("netbox check with a token that may write some: exit code %d, stderr %q; want %d and %q", r.code, r.stderr, exitCannotWrite, want)
	}
	if !strings.Contains(r.stdout, "\ndcim.manufacturer               /api/dcim/manufacturers/                  yes   yes  no\n") {
		t.Errorf("netbox check printed:\n%s", r.stdout)
	}
}
