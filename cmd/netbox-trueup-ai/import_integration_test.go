//go:build integration

package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/engine"
)

// importTestFiles are device types of a manufacturer no other test creates,
// so that what NetBox holds of them is this test's alone: IT-1, which the
// test creates in main, IT-2, which NetBox hasn't got, and IT-3, which it
// creates only in a branch, where NetBox has netbox-branching.
var importTestFiles = map[string]string{
	"device-types/Import Test Co/IT-1.yaml": "---\nmanufacturer: Import Test Co\nmodel: IT-1\nslug: import-test-co-it-1\nu_height: 1\nis_full_depth: false\n",
	"device-types/Import Test Co/IT-2.yaml": "---\nmanufacturer: Import Test Co\nmodel: IT-2\nslug: import-test-co-it-2\nu_height: 2\nis_full_depth: false\n",
	"device-types/Import Test Co/IT-3.yaml": "---\nmanufacturer: Import Test Co\nmodel: IT-3\nslug: import-test-co-it-3\nu_height: 1\nis_full_depth: false\n",
}

// TestImportInNetBox imports from the test library into the NetBox TestMain
// started, recording links in PostgreSQL: what main has is linked, the rest
// requested, and with netbox-branching, a device type created only in a
// branch is requested too, since import compares with main.
func TestImportInNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo, pool, commit := libraryRepo(t, importTestFiles)
	env := parityEnv(t, repo, false)
	configure := trust(pool)
	fetched(t, pool, env)

	var mfr struct{ ID int }
	if err := nb.Post(ctx, "/api/dcim/manufacturers/", map[string]any{"name": "Import Test Co", "slug": "import-test-co"}, &mfr); err != nil {
		t.Fatal(err)
	}
	var it1 struct{ ID int }
	if err := nb.Post(ctx, "/api/dcim/device-types/", map[string]any{
		"manufacturer": mfr.ID, "model": "IT-1", "slug": "import-test-co-it-1", "u_height": 1, "is_full_depth": false,
	}, &it1); err != nil {
		t.Fatal(err)
	}
	imports := env
	if nb.Profile == netboxtest.Branching {
		made, err := nb.CreateBranch(ctx, "cmd-import", "TrueUp's import tests")
		if err != nil {
			t.Fatal(err)
		}
		if err := nb.InBranch(made).Post(ctx, "/api/dcim/device-types/", map[string]any{
			"manufacturer": mfr.ID, "model": "IT-3", "slug": "import-test-co-it-3", "u_height": 1, "is_full_depth": false,
		}, nil); err != nil {
			t.Fatal(err)
		}
		// Main protected, as by default: import still compares with main.
		imports = append(slices.Clone(env), "TRUEUP_NETBOX_BRANCHING=true")
	}

	out := runLinks(t, configure, imports, exitOK, "import", "--manufacturer", "Import Test Co")
	want := []string{"Import Test Co: linked", "Import Test Co IT-1: linked", "Import Test Co IT-2: requested", "Import Test Co IT-3: requested"}
	if diff := cmp.Diff(want, actions(out)); diff != "" {
		t.Errorf("import (-want +got):\n%s", diff)
	}
	if o := out.Objects[1]; o.NetBoxID == nil || *o.NetBoxID != int64(it1.ID) || o.Link == nil {
		t.Errorf("IT-1 = %+v, want linked to #%d", o, it1.ID)
	}
	// Importing again changes nothing.
	again := runLinks(t, configure, imports, exitOK, "import", "--manufacturer", "Import Test Co")
	want = []string{"Import Test Co: already_linked", "Import Test Co IT-1: already_linked", "Import Test Co IT-2: already_requested", "Import Test Co IT-3: already_requested"}
	if diff := cmp.Diff(want, actions(again)); diff != "" {
		t.Errorf("import again (-want +got):\n%s", diff)
	}

	// IT-2 created in main: importing it links the request in place.
	var it2 struct{ ID int }
	if err := nb.Post(ctx, "/api/dcim/device-types/", map[string]any{
		"manufacturer": mfr.ID, "model": "IT-2", "slug": "import-test-co-it-2", "u_height": 2, "is_full_depth": false,
	}, &it2); err != nil {
		t.Fatal(err)
	}
	out = runLinks(t, configure, imports, exitOK, "import", "--model", "IT-2")
	if diff := cmp.Diff([]string{"Import Test Co IT-2: linked"}, actions(out)); diff != "" || *out.Objects[0].Link != *again.Objects[2].Link {
		t.Errorf("import IT-2 (-want +got):\n%s\nlink #%d, was #%d", diff, *out.Objects[0].Link, *again.Objects[2].Link)
	}

	runLinks(t, configure, env, exitOK, "follow", "--netbox", "--model", "IT-1")
	runLinks(t, configure, env, exitOK, "unlink", "--model", "IT-3")

	var databaseURL string
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "TRUEUP_DATABASE_URL="); ok {
			databaseURL = v
		}
	}
	s, _, err := engine.Open(ctx, engine.Config{URL: config.NewSecret(databaseURL), DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	links, err := s.Links(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range links {
		if l.NetBoxURL != nb.URL {
			t.Errorf("link #%d is of NetBox %s, not %s", l.ID, l.NetBoxURL, nb.URL)
		}
		got = append(got, l.Object+" "+l.Follows.Path+" "+map[bool]string{true: "requested", false: "linked"}[l.Requested()])
	}
	wantLinks := []string{
		`{"name":"Import Test Co"}  linked`,
		`{"manufacturer":{"name":"Import Test Co"},"model":"IT-1"}  linked`,
		`{"manufacturer":{"name":"Import Test Co"},"model":"IT-2"} device-types/Import Test Co/IT-2.yaml linked`,
	}
	if diff := cmp.Diff(wantLinks, got); diff != "" {
		t.Errorf("links (-want +got):\n%s", diff)
	}
	if links[0].Follows != (store.Follows{Source: "lib", Identity: `{"name":"Import Test Co"}`}) || !links[1].Follows.NetBox() {
		t.Errorf("links follow %+v and %+v", links[0].Follows, links[1].Follows)
	}
	page, err := s.Events(ctx, audit.Filter{Source: "lib", Actions: []audit.Action{
		audit.LinkAdded, audit.LinkPrimaryChanged, audit.LinkRemoved, audit.RequestAdded, audit.RequestWithdrawn,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	for _, e := range page.Events {
		events = append(events, string(e.Action)+" "+e.Object)
		if e.NetBoxURL != nb.URL || !strings.Contains(string(e.Details), commit) && e.Action != audit.LinkPrimaryChanged && e.Action != audit.RequestWithdrawn {
			t.Errorf("event %s %s: %+v", e.Action, e.Object, e)
		}
	}
	wantEvents := []string{
		"link.added Import Test Co", "link.added Import Test Co / IT-1", "request.added Import Test Co / IT-2", "request.added Import Test Co / IT-3",
		"link.added Import Test Co / IT-2", "link.primary_changed Import Test Co / IT-1", "request.withdrawn Import Test Co / IT-3",
	}
	if diff := cmp.Diff(wantEvents, events); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
}
