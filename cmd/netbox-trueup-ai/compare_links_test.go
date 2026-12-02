package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/format"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/engine"
)

// recordLinks records links of the fake NetBox nb, as import would, but as
// given: following files that may not be there, or recording objects that
// aren't, as upstream changes and edits in NetBox leave them.
func recordLinks(t *testing.T, dataDir string, nb *compareNetBox, links ...store.Link) {
	t.Helper()
	url, err := netbox.URLOf(nb.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	run := store.LinkRun{NetBoxURL: url}
	seen := map[string]bool{}
	var changes []store.LinkChange
	for _, l := range links {
		l.NetBoxURL = url
		changes = append(changes, store.LinkChange{Link: l, Name: l.Object})
		if src := l.Follows.Source; src != "" && !seen[src] {
			seen[src] = true
			status, err := s.LoadStatus(t.Context(), src)
			if err != nil {
				t.Fatal(err)
			}
			run.Loads = append(run.Loads, store.SourceLoad{Source: src, Loaded: status.Loaded, LoadedAt: status.LoadedAt})
		}
	}
	if _, err := s.ChangeLinks(t.Context(), testBy, run, func([]store.Link) ([]store.LinkChange, error) {
		return changes, nil
	}); err != nil {
		t.Fatalf("record links: %v", err)
	}
}

// deviceTypeLink is a link to NetBox's device type id, following lib's file
// path, which recorded the device type as Netgear's model.
func deviceTypeLink(id int64, path, modelName string) store.Link {
	return store.Link{
		ObjectType: "dcim.devicetype", NetBoxID: id, Follows: store.Follows{Source: "lib", Path: path},
		Object: `{"manufacturer":{"name":"Netgear"},"model":` + strconv.Quote(modelName) + `}`,
	}
}

// claimedOut is what the tests check of an object compare printed as
// JSON, with the links that claim it.
type claimedOut struct {
	objectJSON
	Links []struct {
		ID       int64  `json:"id"`
		State    string `json:"state"`
		NetBoxID *int64 `json:"netbox_id"`
	} `json:"links"`
	Primary  *int    `json:"primary"`
	Orphaned *string `json:"orphaned"`
}

// claimed decodes compare's JSON output, and says of each object its
// outcome, its NetBox ID, the links that claim it, its primary
// definition's column, why it is orphaned, and its differences.
func claimed(t *testing.T, stdout string) []string {
	t.Helper()
	var r struct {
		Objects []claimedOut `json:"objects"`
	}
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatalf("compare -o json printed %q: %v", stdout, err)
	}
	var out []string
	for _, o := range r.Objects {
		s := o.Outcome + " " + o.name()
		if o.NetBoxID != nil {
			s += fmt.Sprintf(" #%d", *o.NetBoxID)
		}
		for _, l := range o.Links {
			s += fmt.Sprintf(" %s#%d", l.State, l.ID)
		}
		if o.Primary != nil {
			s += fmt.Sprintf(" primary %d", *o.Primary)
		}
		if o.Orphaned != nil {
			s += " orphaned " + *o.Orphaned
		}
		s += fmt.Sprintf(" (%d)", o.Differences)
		out = append(out, s)
	}
	return out
}

// countsOf decodes compare's JSON counts.
func countsOf(t *testing.T, stdout string) compareCountsJSON {
	t.Helper()
	var r struct {
		Counts compareCountsJSON `json:"counts"`
	}
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatal(err)
	}
	return r.Counts
}

func TestCompareLinkedObjects(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, commit, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	// GS105 renamed in NetBox, as a model renamed in its file would leave
	// it, and NE8000-X8 deleted, and made again by hand, as #12.
	gs105, ne8000 := nb.deviceTypes[0], nb.deviceTypes[1]
	renamed := nbDeviceType(10, nb.manufacturers[0], "GS105-old", "netgear-gs105", map[string]any{"is_full_depth": false, "comments": gs105["comments"]})
	again := withFields(ne8000, map[string]any{"id": 12})
	nb.setDeviceTypes([]map[string]any{renamed, again})

	r := runCLIApp(t, nil, configure, env, "compare")
	if r.code != exitOK || r.stderr != "" {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	want := `NetBox:  ` + nb.srv.URL + `, release 4.7.2

SOURCE  REF     VERSION                                   COMPARED  IN STEP  DIFFERING  ABSENT  CONFLICTS  MISSING  INVALID  WARNINGS
lib     master  ` + commit + `  5         2        1          0       1          1        0        1

5 objects compared, 4 managed: 2 in step, 1 differing, 0 absent, 0 requested, 1 in conflict, 0 orphaned, 1 missing.

1 definition NetBox hasn't got wasn't compared: --all compares every definition, and --manufacturer or --model those named.

OUTCOME   TYPE          MANUFACTURER  MODEL      NETBOX  DIFFERENCES  SOURCE  FROM
conflict  manufacturer  NETGEAR       -          -       -            lib     1 file
missing   device type   Huawei        NE8000-X8  #11     -            lib     device-types/Huawei/NE8000-X8.yaml
linked    device type   Netgear       GS105      #10     1            lib     device-types/Netgear/GS105.yaml

Conflicts:
  manufacturer "NETGEAR": lib (1 file): its slug matches NetBox's manufacturer #1, "Netgear"

Missing:
  device type Huawei "NE8000-X8", link #3, following lib (device-types/Huawei/NE8000-X8.yaml): NetBox hasn't #11 any more, or the token can't see it ('netbox-trueup-ai netbox check' says what it can read); lib (device-types/Huawei/NE8000-X8.yaml): its manufacturer and model match NetBox's device type #12, Huawei "NE8000-X8"; its manufacturer and slug match NetBox's device type #12, Huawei "NE8000-X8"; to stop managing it: netbox-trueup-ai unlink lib --manufacturer 'Huawei' --model 'NE8000-X8', then import it again

Differences:
  device type Netgear "GS105", NetBox #10, in lib (device-types/Netgear/GS105.yaml), which link #4 follows:
    FIELD  lib      NETBOX
    model  "GS105"  "GS105-old"

Warnings:
  lib: manufacturers "NETGEAR" and "Netgear" would both get the slug "netgear", which NetBox gives to one manufacturer only: create one of them in NetBox with another slug, or spell them alike in the source
`
	if diff := cmp.Diff(want, r.stdout); diff != "" {
		t.Errorf("compare (-want +got):\n%s", diff)
	}

	r = runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--exit-code")
	if r.code != exitNotInStep || !strings.Contains(r.stderr, "3 of the 5 objects compared aren't in step with NetBox") {
		t.Errorf("compare --exit-code: exit code %d, stderr %q", r.code, r.stderr)
	}
	if diff := cmp.Diff([]string{
		"linked Huawei #2 linked#1 primary 0 (0)",
		"conflict NETGEAR (0)",
		"linked Netgear #1 linked#2 primary 0 (0)",
		"missing NE8000-X8 #11 linked#3 primary 0 (0)",
		"linked GS105 #10 linked#4 primary 0 (1)",
	}, claimed(t, r.stdout)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	if got, want := countsOf(t, r.stdout), (compareCountsJSON{Compared: 5, InStep: 2, Differing: 1, Conflicts: 1, Missing: 1, Managed: 4}); got != want {
		t.Errorf("counts = %+v, want %+v", got, want)
	}
	// Each definition's comparison is recorded as compared, by the link's ID.
	recorded := recordedComparisons(t, dataDir)
	for path, want := range map[string]store.RecordedComparison{
		"device-types/Netgear/GS105.yaml":    {Comparison: store.Comparison{Outcome: "linked", NetBoxID: 10, Differences: 1}},
		"device-types/Huawei/NE8000-X8.yaml": {Comparison: store.Comparison{Outcome: "missing", NetBoxID: 11}},
	} {
		got := recorded[path]
		if got.Outcome != want.Outcome || got.NetBoxID != want.NetBoxID || got.Differences != want.Differences {
			t.Errorf("recorded of %s: %s, #%d, %d differences; want %s, #%d, %d", path, got.Outcome, got.NetBoxID, got.Differences, want.Outcome, want.NetBoxID, want.Differences)
		}
	}
}

// withFields returns o with fields replaced.
func withFields(o, fields map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range o {
		out[k] = v
	}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

func TestCompareOrphanedLinks(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	cisco := nbManufacturer(3, "Cisco", "cisco")
	nb.manufacturers = append(nb.manufacturers, cisco)
	// Device types nothing defines: one of a manufacturer no definition
	// names, which compare reads by its ID, and one whose file doesn't read.
	nb.deviceTypes = append(nb.deviceTypes,
		nbDeviceType(13, cisco, "C9300", "cisco-c9300", nil),
		nbDeviceType(14, nb.manufacturers[0], "Bad", "netgear-bad", nil),
		nbDeviceType(15, nb.manufacturers[0], "GS510TLP-x", "netgear-gs510tlp-x", nil))
	repo, pool, _ := libraryRepo(t, map[string]string{"device-types/Netgear/Bad.yaml": "manufacturer: Netgear\nmodel: [\n"})
	env, dataDir := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	env, configure := append(env, checkEnv(t, nb.srv, checkToken)...), trust(pool)
	recordLinks(t, dataDir, nb,
		// A file gone, though another defines what NetBox's #10 is now.
		deviceTypeLink(10, "device-types/Netgear/GS105-old.yaml", "GS105"),
		// A derived manufacturer renamed upstream.
		store.Link{ObjectType: "dcim.manufacturer", NetBoxID: 2, Follows: store.Follows{Source: "lib", Identity: `{"name":"Huawei Technologies"}`}, Object: `{"name":"Huawei Technologies"}`},
		// As it should be.
		store.Link{ObjectType: "dcim.devicetype", NetBoxID: 11, Follows: store.Follows{Source: "lib", Path: "device-types/Huawei/NE8000-X8.yaml"}, Object: `{"manufacturer":{"name":"Huawei"},"model":"NE8000-X8"}`},
		// Files gone, which nothing else defines, and a request.
		// It recorded the C9300's old name: shown alone, it is named as
		// NetBox has it.
		store.Link{ObjectType: "dcim.devicetype", NetBoxID: 13, Follows: store.Follows{Source: "lib", Path: "device-types/Cisco/C9300.yaml"}, Object: `{"manufacturer":{"name":"Cisco"},"model":"C9300-old"}`},
		store.Link{ObjectType: "dcim.devicetype", Follows: store.Follows{Source: "lib", Path: "device-types/Netgear/Gone.yaml"}, Object: `{"manufacturer":{"name":"Netgear"},"model":"Gone"}`},
		// A file that doesn't read.
		deviceTypeLink(14, "device-types/Netgear/Bad.yaml", "Bad"),
		// A file gone, whose link recorded what another file defines, which
		// NetBox hasn't got: the link claims that object by what it recorded.
		store.Link{ObjectType: "dcim.devicetype", NetBoxID: 15, Follows: store.Follows{Source: "lib", Path: "device-types/Netgear/GS510TLP-old.yml"}, Object: `{"manufacturer":{"name":"NETGEAR"},"model":"GS510TLP"}`},
	)

	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	if r.code != exitCompareProblems {
		t.Fatalf("exit code = %d, want %d for the invalid file\nstderr: %s", r.code, exitCompareProblems, r.stderr)
	}
	if diff := cmp.Diff([]string{
		"orphaned Huawei #2 linked#2 orphaned identity_gone (0)",
		"conflict NETGEAR (0)",
		"candidate Netgear #1 (0)",
		"linked NE8000-X8 #11 linked#3 primary 0 (2)",
		"orphaned GS105 #10 linked#1 orphaned file_gone (0)",
		"orphaned GS510TLP #15 linked#7 orphaned file_gone (0)",
		"orphaned C9300 #13 linked#4 orphaned file_gone (0)",
		"orphaned Gone requested#5 orphaned file_gone (0)",
		"orphaned Bad #14 linked#6 orphaned file_invalid (0)",
	}, claimed(t, r.stdout)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	// Cisco's C9300 was read by its ID, as no definition names Cisco.
	var byID []string
	for _, q := range nb.listed("/api/dcim/device-types/") {
		if q.Has("id") {
			byID = append(byID, strings.Join(q["id"], ","))
		}
	}
	if diff := cmp.Diff([]string{"13"}, byID); diff != "" {
		t.Errorf("device types read by ID (-want +got):\n%s", diff)
	}
	// Manufacturers, listed whole, never are.
	for _, q := range nb.listed("/api/dcim/manufacturers/") {
		if q.Has("id") {
			t.Errorf("manufacturers were listed by ID: %v", q)
		}
	}

	r = runCLIApp(t, nil, configure, env, "compare")
	for _, want := range []string{
		"orphaned  device type   Cisco         C9300      #13     -            -       -\n",
		"orphaned  device type   Netgear       GS105      #10     -            lib     device-types/Netgear/GS105.yaml\n",
		`  manufacturer "Huawei", NetBox #2: link #2 follows a manufacturer that lib derived, which it no longer derives; to stop managing it, and its device types' that follow lib: netbox-trueup-ai unlink lib --manufacturer 'Huawei Technologies'; or to follow a definition beside it, and its device types': netbox-trueup-ai follow lib --manufacturer 'Huawei'` + "\n",
		`  device type Netgear "GS105", NetBox #10: link #1 follows lib's file device-types/Netgear/GS105-old.yaml, which it no longer has, or which defines no device type now; to stop managing it: netbox-trueup-ai unlink lib --manufacturer 'Netgear' --model 'GS105'; or to follow a definition beside it: netbox-trueup-ai follow lib --manufacturer 'Netgear' --model 'GS105'` + "\n",
		`  device type Netgear "Gone": request #5 follows lib's file device-types/Netgear/Gone.yaml, which it no longer has, or which defines no device type now; to withdraw it: netbox-trueup-ai unlink lib --manufacturer 'Netgear' --model 'Gone'` + "\n",
		`  device type Netgear "Bad", NetBox #14: link #6 follows lib's file device-types/Netgear/Bad.yaml, which doesn't read: its problems are under Invalid files; to stop managing it: netbox-trueup-ai unlink lib --manufacturer 'Netgear' --model 'Bad'` + "\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("compare's text has no %q:\n%s", want, r.stdout)
		}
	}
}

func TestCompareSourceNoLongerConfigured(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, _, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	// lib is gone from the configuration, and other, which takes its place,
	// was never fetched: every link is orphaned, and shown alone, as NetBox
	// has its object, read by its ID.
	env = withEnv(env, "TRUEUP_SOURCES", `[{"name":"other","kind":"git","url":"https://git.example.com/other.git","format":"devicetype-library"}]`)
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	if r.code != exitCompareProblems {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if diff := cmp.Diff([]string{
		"orphaned Huawei #2 linked#1 orphaned source_not_configured (0)",
		"orphaned Netgear #1 linked#2 orphaned source_not_configured (0)",
		"orphaned NE8000-X8 #11 linked#3 orphaned source_not_configured (0)",
		"orphaned GS105 #10 linked#4 orphaned source_not_configured (0)",
	}, claimed(t, r.stdout)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	for _, path := range []string{"/api/dcim/manufacturers/", "/api/dcim/device-types/"} {
		q := nb.listed(path)
		if last := q[len(q)-1]; !last.Has("id") {
			t.Errorf("%s was listed as %v, not by ID", path, last)
		}
	}
	// Naming a source leaves out the links of sources not configured.
	r = runCLIApp(t, nil, configure, env, "compare", "other", "-o", "json")
	if got := claimed(t, r.stdout); len(got) != 0 {
		t.Errorf("compare other: %q", got)
	}
}

func TestCompareFollowingNetBox(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, _, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	runLinks(t, configure, env, exitOK, "follow", "--netbox", "--model", "GS105")
	// NetBox's GS105 is full depth now, which lib says it isn't: leaving it
	// as NetBox has it, TrueUp manages none of its fields.
	nb.setDeviceTypes([]map[string]any{withFields(nb.deviceTypes[0], map[string]any{"is_full_depth": true}), nb.deviceTypes[1]})
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--exit-code")
	if r.code != exitNotInStep || !strings.Contains(r.stderr, "2 of the 5 objects compared") {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	got := claimed(t, r.stdout)
	if !slices.Contains(got, "linked GS105 #10 linked#4 (0)") {
		t.Errorf("objects: %q", got)
	}
	var objects struct {
		Objects []claimedOut `json:"objects"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &objects); err != nil {
		t.Fatal(err)
	}
	for _, o := range objects.Objects {
		if o.name() != "GS105" {
			continue
		}
		for _, row := range o.Rows {
			if row.Managed {
				t.Errorf("GS105's row %v is managed", row.Path)
			}
			if pathText(row.Path) == "is_full_depth" && !row.Differs {
				t.Error("GS105's is_full_depth doesn't differ")
			}
		}
	}
}

func TestCompareFollowingNetBoxAlone(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	nb.deviceTypes = append(nb.deviceTypes, nbDeviceType(13, nb.manufacturers[0], "GS999", "netgear-gs999", nil))
	env, dataDir, _, configure := compareEnv(t, nb)
	// Links that follow NetBox, to objects nothing compared defines: shown
	// alone, in step while NetBox has them.
	recordLinks(t, dataDir, nb,
		store.Link{ObjectType: "dcim.devicetype", NetBoxID: 13, Object: `{"manufacturer":{"name":"Netgear"},"model":"GS999"}`},
		store.Link{ObjectType: "dcim.devicetype", NetBoxID: 14, Object: `{"manufacturer":{"name":"Netgear"},"model":"GS998"}`},
		store.Link{ObjectType: "dcim.manufacturer", NetBoxID: 9, Object: `{"name":"Gone Co"}`},
	)
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	got := claimed(t, r.stdout)
	if diff := cmp.Diff([]string{"linked GS999 #13 linked#1 (0)", "missing GS998 #14 linked#2 (0)", "missing Gone Co #9 linked#3 (0)"}, got[len(got)-3:]); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	// Manufacturers are listed whole, so one they leave out is missing,
	// without asking for it by its ID.
	for _, q := range nb.listed("/api/dcim/manufacturers/") {
		if q.Has("id") {
			t.Errorf("manufacturers were listed by ID: %v", q)
		}
	}
	r = runCLIApp(t, nil, configure, env, "compare")
	if want := `  device type Netgear "GS998", link #2, following NetBox: NetBox hasn't #14 any more, or the token can't see it ('netbox-trueup-ai netbox check' says what it can read); to stop managing it: netbox-trueup-ai unlink --manufacturer 'Netgear' --model 'GS998'` + "\n"; !strings.Contains(r.stdout, want) {
		t.Errorf("compare's text has no %q:\n%s", want, r.stdout)
	}
	// Naming a source leaves them out.
	r = runCLIApp(t, nil, configure, env, "compare", "lib", "-o", "json")
	if got := claimed(t, r.stdout); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "GS99") }) {
		t.Errorf("compare lib: %q", got)
	}
}

func TestCompareRequested(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	all := slices.Clone(nb.deviceTypes)
	nb.setDeviceTypes(all[1:])
	env, _, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitOK, "import", "--model", "GS105")
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--exit-code")
	if r.code != exitNotInStep {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if got := claimed(t, r.stdout); !slices.Contains(got, "requested GS105 requested#1 primary 0 (0)") {
		t.Errorf("objects: %q", got)
	}
	if c := countsOf(t, r.stdout); c.Requested != 1 || c.Managed != 1 {
		t.Errorf("counts = %+v", c)
	}
	// NetBox has it now: still requested, until import or a plan links it.
	nb.setDeviceTypes(all)
	r = runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	if got := claimed(t, r.stdout); !slices.Contains(got, "requested GS105 #10 requested#1 primary 0 (0)") {
		t.Errorf("objects: %q", got)
	}
}

func TestCompareRenamedIntoAnotherObject(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	// #12 was the GS105-old, whose file now defines the GS105, which NetBox
	// has as #10.
	old := nbDeviceType(12, nb.manufacturers[0], "GS105-old", "netgear-gs105-old", nil)
	nb.deviceTypes = append(nb.deviceTypes, old)
	env, dataDir, _, configure := compareEnv(t, nb)
	recordLinks(t, dataDir, nb, deviceTypeLink(12, "device-types/Netgear/GS105.yaml", "GS105-old"))
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--model", "GS105")
	if got := claimed(t, r.stdout); !slices.Contains(got, "conflict GS105 #12 linked#1 primary 0 (10)") {
		t.Errorf("objects: %q", got)
	}
	r = runCLIApp(t, nil, configure, env, "compare", "--model", "GS105")
	if want := `  device type Netgear "GS105": lib (device-types/Netgear/GS105.yaml): its manufacturer and model match NetBox's device type #10, Netgear "GS105"; its manufacturer and slug match NetBox's device type #10, Netgear "GS105"` + "\n"; !strings.Contains(r.stdout, want) {
		t.Errorf("compare's text has no %q:\n%s", want, r.stdout)
	}

	// And a link to #10 too, following a file the source no longer has:
	// two links claim the GS105, which is compared by its identity.
	recordLinks(t, dataDir, nb, deviceTypeLink(10, "device-types/Netgear/GS105-new.yaml", "GS105"))
	r = runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--model", "GS105")
	if got := claimed(t, r.stdout); !slices.Contains(got, "conflict GS105 #10 linked#2 linked#1 (0)") {
		t.Errorf("objects: %q", got)
	}
	// Its definition is compared by its identity, and recorded so.
	if got := recordedComparisons(t, dataDir)["device-types/Netgear/GS105.yaml"]; got.Outcome != "candidate" || got.NetBoxID != 10 {
		t.Errorf("GS105's comparison recorded is %s with #%d, want a candidate with #10", got.Outcome, got.NetBoxID)
	}
	r = runCLIApp(t, nil, configure, env, "compare", "--model", "GS105")
	if want := `  device type Netgear "GS105": link #2, to NetBox's #10, following lib (device-types/Netgear/GS105-new.yaml) (orphaned: lib no longer has its file, or it defines no device type now) and link #1, to NetBox's #12, following lib (device-types/Netgear/GS105.yaml) claim it, so it is compared by its identity alone: unlink one, or switch one to another definition with follow` + "\n"; !strings.Contains(r.stdout, want) {
		t.Errorf("compare's text has no %q:\n%s", want, r.stdout)
	}
}

func TestCompareChoosesLinksByTheirObject(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	gs105 := nb.deviceTypes[0]
	nb.deviceTypes[0] = withFields(gs105, map[string]any{"model": "GS105-old"})
	env, dataDir, _, configure := compareEnv(t, nb)
	recordLinks(t, dataDir, nb, deviceTypeLink(10, "device-types/Netgear/GS105.yaml", "GS105-old"))
	// No source defines a GS105-old now, but a link recorded one: what its
	// file defines now is compared, by the link's ID.
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--model", "GS105-old")
	if r.code != exitOK {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if diff := cmp.Diff([]string{"candidate Netgear #1 (0)", "linked GS105 #10 linked#1 primary 0 (1)"}, claimed(t, r.stdout)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	// Another manufacturer's leaves it out.
	r = runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--manufacturer", "Huawei")
	if got := claimed(t, r.stdout); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "GS105") }) {
		t.Errorf("objects: %q", got)
	}
	// A name nothing defines, and no link recorded, is still unknown.
	r = runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--model", "GS106")
	if r.code != exitCompareProblems {
		t.Errorf("compare --model GS106: exit code %d", r.code)
	}
}

func TestCompareLinkedAcrossSources(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, _, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": oursGS105(t)})
	runLinks(t, configure, env, exitLinksRefused, "import", "lib", "--existing")
	// ours' GS105 differs from NetBox's, which lib's, followed, doesn't: in
	// step, with ours' shown beside it.
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--model", "GS105")
	if diff := cmp.Diff([]string{
		"linked Netgear #1 linked#2 primary 0 (0)",
		"linked GS105 #10 linked#4 primary 0 (0)",
	}, claimed(t, r.stdout)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
	// Compared alone, ours' definitions are of objects lib's links claim,
	// by their NetBox objects: nothing in them is managed.
	r = runCLIApp(t, nil, configure, env, "compare", "ours", "-o", "json")
	if diff := cmp.Diff([]string{
		"linked Netgear #1 linked#2 (0)",
		"linked GS105 #10 linked#4 (0)",
	}, claimed(t, r.stdout)); diff != "" {
		t.Errorf("compare ours (-want +got):\n%s", diff)
	}
	for _, o := range decodeCompare(t, r.stdout).Objects {
		for _, row := range o.Rows {
			if row.Managed {
				t.Errorf("compare ours: %s's row %s is managed", o.name(), pathText(row.Path))
			}
		}
	}
	// ours' GigabitEthernet/6, which NetBox hasn't got, is no difference
	// here, and isn't NetBox's alone.
	r = runCLIApp(t, nil, configure, env, "compare", "ours")
	if r.code != exitOK || strings.Contains(r.stdout, "Only in NetBox") || !strings.Contains(r.stdout, "2 objects compared, 2 managed: 2 in step") {
		t.Errorf("compare ours: exit code %d\n%s", r.code, r.stdout)
	}
}

func TestCompareRenamedUpstream(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	// NetBox's #10 is what the GS105's file defined before it was renamed:
	// nothing in it matches the GS105 now, but the link follows the file.
	nb.deviceTypes[0] = withFields(nb.deviceTypes[0], map[string]any{"model": "GS105-old", "slug": "netgear-gs105-old"})
	env, dataDir, _, configure := compareEnv(t, nb)
	recordLinks(t, dataDir, nb, deviceTypeLink(10, "device-types/Netgear/GS105.yaml", "GS105-old"))
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if got := claimed(t, r.stdout); !slices.Contains(got, "linked GS105 #10 linked#1 primary 0 (2)") {
		t.Errorf("objects: %q", got)
	}
}

func TestClaimFollowsNoneOfSeveral(t *testing.T) {
	t.Parallel()
	specs := dcim.Specs()
	version := "v1"
	dell := model.Reference{Type: "dcim.manufacturer", Key: map[string]model.Value{"name": model.String("Dell")}}
	def := func(m string) compare.Definition {
		return compare.Definition{Source: "lib", Definition: format.Definition{
			Object:   model.Object{Type: "dcim.devicetype", Fields: map[string]model.Value{"manufacturer": dell, "model": model.String(m)}},
			Identity: map[string]model.Value{"manufacturer": dell, "model": model.String(m)},
			Path:     "two.yaml",
		}}
	}
	row := func(m string) store.Definition {
		return store.Definition{DefinitionKey: store.DefinitionKey{ObjectType: "dcim.devicetype", Path: "two.yaml", Identity: `{"model":"` + m + `"}`}}
	}
	// A file that defines two device types now: the link to it follows
	// neither, though it claims both by the file.
	compared := []sourceCompared{{
		row:    &compareSourceJSON{Name: "lib", Version: &version},
		rows:   []store.Definition{row("A"), row("B")},
		unique: []compare.Definition{def("A"), def("B")},
	}}
	links := []store.Link{{ID: 1, ObjectType: "dcim.devicetype", NetBoxID: 3, Follows: store.Follows{Source: "lib", Path: "two.yaml"}, Object: `{"manufacturer":{"name":"Dell"},"model":"A"}`}}
	lc := locateLinks(links, []config.Source{{Name: "lib"}}, true, compared)
	if lc.orphaned[1] != orphanSeveralDefinitions {
		t.Fatalf("orphaned = %v", lc.orphaned)
	}
	claims, err := lc.claim(specs, compared, [][]definitionAt{{{0, 0}}, {{0, 1}}}, []int{0, 1}, func(definitionAt) (compare.Result, bool) {
		return compare.Result{Outcome: compare.Absent}, true
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(claims.byGroup[0]) != 1 || len(claims.byGroup[1]) != 1 {
		t.Errorf("claims = %+v", claims.byGroup)
	}
	for i, f := range compared[0].flags {
		if !f.claimed || f.primary || f.linked != 3 {
			t.Errorf("definition %d is compared as %+v", i, f)
		}
	}
}

func TestCompareLinkedInABranch(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	withBranches(nb)
	// The branch hasn't got the NE8000-X8.
	nb.branchManufacturers, nb.branchDeviceTypes = nb.manufacturers, nb.deviceTypes[:1]
	env, dataDir, _, configure := compareEnv(t, nb)
	env = append(env, "TRUEUP_NETBOX_BRANCHING=true")
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--branch", "lab")
	if got := claimed(t, r.stdout); !slices.Contains(got, "missing NE8000-X8 #11 linked#3 primary 0 (0)") {
		t.Errorf("objects in the branch: %q", got)
	}
	r = runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	if got := claimed(t, r.stdout); !slices.Contains(got, "linked NE8000-X8 #11 linked#3 primary 0 (2)") {
		t.Errorf("objects in main: %q", got)
	}
	// Each target's comparisons are its own.
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	all, err := s.Comparisons(t.Context(), "lib")
	if err != nil {
		t.Fatal(err)
	}
	byTarget := map[string]string{}
	for _, c := range all {
		if c.NetBoxID == 11 {
			target := ""
			if c.Branch != nil {
				target = c.Branch.SchemaID
			}
			byTarget[target] = c.Outcome
		}
	}
	if diff := cmp.Diff(map[string]string{"": "linked", "abcd1234": "missing"}, byTarget); diff != "" {
		t.Errorf("NE8000-X8's comparisons by target (-want +got):\n%s", diff)
	}
}

func TestLocateLinks(t *testing.T) {
	t.Parallel()
	row := func(path, identity string) store.Definition {
		return store.Definition{DefinitionKey: store.DefinitionKey{ObjectType: "dcim.devicetype", Path: path, Identity: identity}}
	}
	version := "v1"
	compared := []sourceCompared{
		{
			row: &compareSourceJSON{Name: "lib", Version: &version, Problems: []problemJSON{
				{Severity: "error", Path: new("bad.yaml")},
				// A directory the source couldn't read, and a warning.
				{Severity: "error", Path: new("skipped")},
				{Severity: "warning", Path: new("warned.yaml")},
			}},
			rows: []store.Definition{
				row("a.yaml", `{"model":"A"}`), row("two.yaml", `{"model":"B"}`), row("two.yaml", `{"model":"C"}`),
				{DefinitionKey: store.DefinitionKey{ObjectType: "dcim.manufacturer", Identity: `{"name":"Dell"}`}},
			},
		},
		{row: &compareSourceJSON{Name: "unread"}},
	}
	link := func(id int64, typ, source, path, identity string) store.Link {
		return store.Link{ID: id, ObjectType: typ, NetBoxID: id, Follows: store.Follows{Source: source, Path: path, Identity: identity}}
	}
	links := []store.Link{
		link(1, "dcim.devicetype", "lib", "a.yaml", ""),
		link(2, "dcim.devicetype", "lib", "two.yaml", ""),
		link(3, "dcim.devicetype", "lib", "gone.yaml", ""),
		link(4, "dcim.devicetype", "lib", "bad.yaml", ""),
		link(5, "dcim.manufacturer", "lib", "", `{"name":"Dell"}`),
		link(6, "dcim.manufacturer", "lib", "", `{"name":"HP"}`),
		link(7, "dcim.devicetype", "unread", "a.yaml", ""),
		link(8, "dcim.devicetype", "removed", "a.yaml", ""),
		link(9, "dcim.devicetype", "", "", ""),
		// Of another type than the file defines.
		link(10, "dcim.manufacturer", "lib", "a.yaml", ""),
		// In a directory the source couldn't read, and a file only warned of.
		link(11, "dcim.devicetype", "lib", "skipped/c.yaml", ""),
		link(12, "dcim.devicetype", "lib", "warned.yaml", ""),
		link(13, "dcim.devicetype", "lib", "skippedx/c.yaml", ""),
	}
	configured := []config.Source{{Name: "lib"}, {Name: "unread"}}
	for _, every := range []bool{true, false} {
		lc := locateLinks(links, configured, every, compared)
		if diff := cmp.Diff(map[int64]definitionAt{1: {0, 0}, 5: {0, 3}}, lc.primary, cmp.AllowUnexported(definitionAt{})); diff != "" {
			t.Errorf("primaries (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(map[int64]string{
			2: orphanSeveralDefinitions, 3: orphanFileGone, 4: orphanFileInvalid, 6: orphanIdentityGone,
			8: orphanSourceNotConfigured, 10: orphanFileGone,
			11: orphanFileInvalid, 12: orphanFileGone, 13: orphanFileGone,
		}, lc.orphaned); diff != "" {
			t.Errorf("orphaned (-want +got):\n%s", diff)
		}
		// A source not read can't say; with sources named, links of sources
		// no longer configured, and those following NetBox, aren't shown.
		want := map[int64]bool{1: true, 2: true, 3: true, 4: true, 5: true, 6: true, 8: every, 9: every, 10: true, 11: true, 12: true, 13: true}
		if diff := cmp.Diff(want, lc.shown); diff != "" {
			t.Errorf("shown with every source %v (-want +got):\n%s", every, diff)
		}
	}
}

func TestClaimedOutcome(t *testing.T) {
	t.Parallel()
	link, request := store.Link{ID: 1, NetBoxID: 3}, store.Link{ID: 2}
	orphaned := map[int64]string{3: orphanFileGone, 4: orphanFileGone}
	tests := []struct {
		was   compare.Outcome
		links []store.Link
		want  compare.Outcome
	}{
		{compare.Candidate, nil, compare.Candidate},
		{compare.Linked, []store.Link{link}, compare.Linked},
		{compare.Linked, []store.Link{link, request}, compare.Conflict},
		{compare.Absent, []store.Link{request}, compare.Requested},
		{compare.Candidate, []store.Link{request}, compare.Requested},
		{compare.Conflict, []store.Link{request}, compare.Conflict},
		{compare.Missing, []store.Link{link}, compare.Missing},
		{compare.Conflict, []store.Link{link}, compare.Conflict},
		{compare.Missing, []store.Link{{ID: 3, NetBoxID: 3}}, compare.Orphaned},
		{compare.Conflict, []store.Link{{ID: 4}}, compare.Orphaned},
		{compare.Linked, []store.Link{{ID: 3, NetBoxID: 3}, {ID: 4}}, compare.Conflict},
	}
	for _, tt := range tests {
		o := compare.Object{Outcome: tt.was}
		claimedOutcome(&o, tt.links, orphaned)
		if o.Outcome != tt.want {
			t.Errorf("%s claimed by %+v: %s, want %s", tt.was, tt.links, o.Outcome, tt.want)
		}
		if (o.Orphaned != "") != (tt.want == compare.Orphaned) {
			t.Errorf("%s claimed by %+v: orphaned %q", tt.was, tt.links, o.Orphaned)
		}
	}
}

func TestOnlyInNetBox(t *testing.T) {
	t.Parallel()
	o := compare.Object{Columns: []compare.Column{{Kind: compare.DefinitionColumn}, {Kind: compare.DefinitionColumn}, {Kind: compare.NetBoxColumn, ID: 3}}}
	child := compare.Path{{Field: "interfaces"}, {Key: map[string]model.Value{"name": model.String("eth0")}}}
	yes, no := model.Boolean(true), model.Boolean(false)
	for _, tt := range []struct {
		cells []model.Value
		want  bool
	}{
		{[]model.Value{no, no, yes}, true},
		{[]model.Value{nil, no, yes}, true},
		{[]model.Value{yes, no, yes}, false},
		// A definition's alone, which nothing manages in an object a link
		// following another claims.
		{[]model.Value{yes, no, no}, false},
		{[]model.Value{no, no, no}, false},
	} {
		if got := onlyInNetBox(o, compare.Row{Path: child, Cells: tt.cells}); got != tt.want {
			t.Errorf("cells %v: %v, want %v", tt.cells, got, tt.want)
		}
	}
	if onlyInNetBox(o, compare.Row{Path: child[:1], Cells: []model.Value{no, no, yes}}) {
		t.Error("a field's row is only in NetBox")
	}
	if onlyInNetBox(compare.Object{Columns: o.Columns[:2]}, compare.Row{Path: child, Cells: []model.Value{no, yes}}) {
		t.Error("an object without NetBox's column has children only in NetBox")
	}
}

func TestOrphanedAndMissingSayWhatConflicts(t *testing.T) {
	t.Parallel()
	dell := model.Reference{Type: "dcim.manufacturer", Key: map[string]model.Value{"name": model.String("Dell")}}
	identity := map[string]model.Value{"manufacturer": dell, "model": model.String("R640")}
	column := func(path string) compare.Column {
		return compare.Column{Kind: compare.DefinitionColumn, Source: "lib", Path: path}
	}
	// lib defines it twice, and one of them collides with #40.
	o := compare.Object{
		Type: "dcim.devicetype", Identity: identity, NetBoxID: 10, Outcome: compare.Orphaned, Orphaned: orphanFileGone,
		DuplicatedIn: []string{"lib"},
		Columns:      []compare.Column{column("a.yaml"), column("b.yaml"), {Kind: compare.NetBoxColumn, ID: 10}},
		Definitions: []compare.Result{
			{Columns: []compare.Column{column("a.yaml")}, Collisions: []compare.Collision{{Rule: []string{"manufacturer", "slug"}, ID: 40, Identity: identity}}},
			{Columns: []compare.Column{column("b.yaml")}},
		},
	}
	links := []store.Link{{ID: 1, ObjectType: "dcim.devicetype", NetBoxID: 10, Follows: store.Follows{Source: "lib", Path: "gone.yaml"}, Object: `{"manufacturer":{"name":"Dell"},"model":"R640"}`}}
	// An orphaned request can follow a definition beside it, as a link can.
	request := []store.Link{{ID: 2, ObjectType: "dcim.devicetype", Follows: store.Follows{Source: "lib", Path: "gone.yaml"}, Object: `{"manufacturer":{"name":"Dell"},"model":"R640"}`}}
	if text := orphanedText(dcim.Specs(), o, request); !strings.Contains(text, "to withdraw it: netbox-trueup-ai unlink lib --manufacturer 'Dell' --model 'R640'; or to follow a definition beside it: netbox-trueup-ai follow lib --manufacturer 'Dell' --model 'R640'") {
		t.Errorf("orphaned request: %q", text)
	}
	for name, text := range map[string]string{"orphaned": orphanedText(dcim.Specs(), o, links), "missing": missingText(dcim.Specs(), o, links)} {
		for _, want := range []string{
			"lib defines it twice, in a.yaml and b.yaml",
			`lib (a.yaml): its manufacturer and slug match NetBox's device type #40, Dell "R640"`,
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q has no %q", name, text, want)
			}
		}
	}
}

func TestCompareRefreshesReferencesToRequests(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	// NetBox has neither Huawei nor its NE8000-X8: both are requested, and
	// the NE8000-X8's reference to Huawei says so.
	nb.manufacturers = nb.manufacturers[:1]
	nb.deviceTypes = nb.deviceTypes[:1]
	env, _, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitOK, "import", "--manufacturer", "Huawei")
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json", "--manufacturer", "Huawei")
	got := decodeCompare(t, r.stdout)
	var outcomes []string
	for _, o := range got.Objects {
		outcomes = append(outcomes, o.Outcome+" "+o.name())
		if o.name() == "NE8000-X8" {
			if len(o.Unresolved) != 1 || o.Unresolved[0].Outcome == nil || *o.Unresolved[0].Outcome != "requested" {
				t.Errorf("NE8000-X8's unresolved references: %+v", o.Unresolved)
			}
		}
	}
	if diff := cmp.Diff([]string{"requested Huawei", "requested NE8000-X8"}, outcomes); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
}

func TestCompareOnlyInNetBoxForAPrimary(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	// NetBox's NE8000-X8 has a Fan 1, which lib's hasn't got and ours' has.
	ne8000 := libraryFiles(t, nil)["device-types/Huawei/NE8000-X8.yaml"]
	ours := strings.Replace(ne8000, "module-bays:\n", "module-bays:\n  - name: Fan 1\n    position: ''\n", 1)
	if ours == ne8000 {
		t.Fatal("NE8000-X8's file changed")
	}
	env, _, configure := twoSourcesEnv(t, nb, nil, map[string]string{"NE8000-X8.yaml": ours})
	runLinks(t, configure, env, exitLinksRefused, "import", "lib", "--existing")
	// Following lib's, a plan leaves the Fan 1 as it is: NetBox's alone.
	r := runCLIApp(t, nil, configure, env, "compare", "--model", "NE8000-X8")
	if want := `device type Huawei "NE8000-X8", NetBox #11: module_bays["Fan 1"] (#217) (not in lib (device-types/Huawei/NE8000-X8.yaml), which its link follows)`; !strings.Contains(r.stdout, "Only in NetBox, which TrueUp leaves as they are:\n  "+want+"\n") {
		t.Errorf("compare's text has no %q:\n%s", want, r.stdout)
	}
}

func TestCompareWarnsOfOtherNetBoxesLinks(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	// The same links, as if netbox.url named another host: compare leaves
	// them out, and says so.
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	links, err := s.Links(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeLinks(t.Context(), testBy, store.LinkRun{NetBoxURL: links[0].NetBoxURL}, func(current []store.Link) ([]store.LinkChange, error) {
		var out []store.LinkChange
		for _, l := range current {
			out = append(out, store.LinkChange{Link: store.Link{ID: l.ID}, Remove: true, Name: l.Object})
		}
		return out, nil
	}); err != nil {
		t.Fatal(err)
	}
	other := store.LinkRun{NetBoxURL: "https://netbox.example.com"}
	status, err := s.LoadStatus(t.Context(), "lib")
	if err != nil {
		t.Fatal(err)
	}
	other.Loads = []store.SourceLoad{{Source: "lib", Loaded: status.Loaded, LoadedAt: status.LoadedAt}}
	if _, err := s.ChangeLinks(t.Context(), testBy, other, func([]store.Link) ([]store.LinkChange, error) {
		return []store.LinkChange{{Link: store.Link{
			NetBoxURL: other.NetBoxURL, ObjectType: "dcim.devicetype", NetBoxID: 10,
			Follows: store.Follows{Source: "lib", Path: "device-types/Netgear/GS105.yaml"}, Object: `{"manufacturer":{"name":"Netgear"},"model":"GS105"}`,
		}, Name: "Netgear / GS105"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	got := decodeCompare(t, r.stdout)
	if r.code != exitOK || !slices.ContainsFunc(got.Warnings, func(w warningJSON) bool {
		return strings.HasPrefix(w.Message, "1 link or request is recorded for another NetBox URL than ")
	}) {
		t.Errorf("exit code %d, warnings %+v", r.code, got.Warnings)
	}
	if c := countsOf(t, r.stdout); c.Managed != 0 {
		t.Errorf("counts = %+v", c)
	}
}

func TestCompareRefreshKeepsTheComparedObjects(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	// NetBox holds Dup twice, which its rules forbid: the library's Dup is
	// a conflict, and so is its D1, whose manufacturer could be either. A
	// link that follows NetBox to one of them is shown alone, with Dup's
	// identity: D1's reference keeps the compared Dup's outcome.
	nb.manufacturers = append(nb.manufacturers, nbManufacturer(20, "Dup", "dup-1"), nbManufacturer(21, "Dup", "dup-2"))
	repo, pool, _ := libraryRepo(t, map[string]string{"device-types/Dup/D1.yaml": "manufacturer: Dup\nmodel: D1\nslug: dup-d1\nu_height: 1\nis_full_depth: false\n"})
	env, dataDir := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	env, configure := append(env, checkEnv(t, nb.srv, checkToken)...), trust(pool)
	// It recorded an older name, so it claims nothing compared.
	recordLinks(t, dataDir, nb, store.Link{ObjectType: "dcim.manufacturer", NetBoxID: 20, Object: `{"name":"Dup-old"}`})
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	got := decodeCompare(t, r.stdout)
	var outcomes []string
	for _, o := range got.Objects {
		if !strings.HasPrefix(o.name(), "D") {
			continue
		}
		outcomes = append(outcomes, o.Outcome+" "+o.name())
		if o.name() == "D1" && (len(o.Unresolved) != 1 || o.Unresolved[0].Outcome == nil || *o.Unresolved[0].Outcome != "conflict") {
			t.Errorf("D1's unresolved references: %+v", o.Unresolved)
		}
	}
	if diff := cmp.Diff([]string{"conflict Dup", "conflict D1", "linked Dup"}, outcomes); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
}

func TestCompareNamedSourcesLeaveOutOthersRequests(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	// NetBox hasn't got the GS105, which lib's request is for, and which
	// ours defines too.
	nb.deviceTypes = nb.deviceTypes[1:]
	env, _, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": oursGS105(t)})
	runLinks(t, configure, env, exitOK, "import", "lib", "--model", "GS105")
	r := runCLIApp(t, nil, configure, env, "compare", "-o", "json")
	if got := claimed(t, r.stdout); !slices.Contains(got, "requested GS105 requested#1 primary 0 (0)") {
		t.Errorf("compare: %q", got)
	}
	// Compared alone, ours' GS105 is absent, and the request of lib's, a
	// source not named, doesn't bring it in.
	r = runCLIApp(t, nil, configure, env, "compare", "ours", "-o", "json")
	if got := claimed(t, r.stdout); slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "GS105") }) {
		t.Errorf("compare ours: %q", got)
	}
}

func TestCompareConflictReasonsOfAPrimary(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	netgear := nb.manufacturers[0]
	// #12 holds lib's GS105's slug, which NetBox's rules forbid beside
	// #10's, and #13 the slug ours' GS105 gives it.
	nb.deviceTypes = append(nb.deviceTypes,
		nbDeviceType(12, netgear, "GS105X", "netgear-gs105", nil),
		nbDeviceType(13, netgear, "GS108", "netgear-gs108", nil))
	env, dataDir, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": gs105As(t, "GS105", "netgear-gs108")})
	recordLinks(t, dataDir, nb, deviceTypeLink(10, "device-types/Netgear/GS105.yaml", "GS105"))
	r := runCLIApp(t, nil, configure, env, "compare", "--model", "GS105")
	var line string
	for _, l := range strings.Split(r.stdout, "\n") {
		if strings.HasPrefix(l, `  device type Netgear "GS105": `) {
			line = l
		}
	}
	// lib's, followed, collides with #12, which makes it a conflict; ours'
	// collision with #13 is in its own column, not among the reasons.
	if !strings.Contains(line, "NetBox's device type #12") || strings.Contains(line, "#13") {
		t.Errorf("GS105's conflict: %q\n%s", line, r.stdout)
	}
}

func TestCompareDuplicatesBesideAPrimary(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	// #12 holds lib's GS105's slug beside #10, so the primary collides;
	// ours defines the GS105 twice, which the link doesn't follow.
	nb.deviceTypes = append(nb.deviceTypes, nbDeviceType(12, nb.manufacturers[0], "GS105X", "netgear-gs105", nil))
	gs105 := gs105As(t, "GS105", "netgear-gs105")
	env, dataDir, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": gs105, "GS105-again.yaml": gs105})
	recordLinks(t, dataDir, nb, deviceTypeLink(10, "device-types/Netgear/GS105.yaml", "GS105"))
	r := runCLIApp(t, nil, configure, env, "compare", "--model", "GS105")
	var line string
	for _, l := range strings.Split(r.stdout, "\n") {
		if strings.HasPrefix(l, `  device type Netgear "GS105": `) {
			line = l
		}
	}
	if !strings.Contains(line, "NetBox's device type #12") || strings.Contains(line, "twice") {
		t.Errorf("GS105's conflict: %q\n%s", line, r.stdout)
	}
}
