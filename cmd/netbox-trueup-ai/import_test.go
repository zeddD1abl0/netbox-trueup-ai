package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/engine"
	trueupsync "github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// linksOut decodes what import, follow and unlink print as JSON.
type linksOut struct {
	OK       bool    `json:"ok"`
	Recorded bool    `json:"recorded"`
	Scope    *string `json:"scope"`
	NetBox   struct {
		URL     string  `json:"url"`
		Version *string `json:"version"`
	} `json:"netbox"`
	Sources []struct {
		Name     string  `json:"name"`
		OK       bool    `json:"ok"`
		Error    *string `json:"error"`
		Compared int     `json:"compared"`
	} `json:"sources"`
	Counts   map[string]int `json:"counts"`
	Objects  []linkedOut    `json:"objects"`
	Warnings []struct {
		Message string `json:"message"`
	} `json:"warnings"`
}

type linkedOut struct {
	Type     string `json:"type"`
	Identity struct {
		Name         string `json:"name"`
		Model        string `json:"model"`
		Manufacturer struct {
			Name string `json:"name"`
		} `json:"manufacturer"`
	} `json:"identity"`
	Outcome      *string           `json:"outcome"`
	NetBoxID     *int64            `json:"netbox_id"`
	Collisions   []json.RawMessage `json:"collisions"`
	DuplicatedIn []string          `json:"duplicated_in"`
	Columns      []struct {
		Kind   string `json:"kind"`
		Source string `json:"source"`
	} `json:"columns"`
	Action  string  `json:"action"`
	Why     *string `json:"why"`
	Link    *int64  `json:"link"`
	Follows *struct {
		Kind     string         `json:"kind"`
		Source   string         `json:"source"`
		Path     string         `json:"path"`
		Identity map[string]any `json:"identity"`
	} `json:"follows"`
	Reasons []string `json:"reasons"`
}

func (o linkedOut) name() string {
	if o.Type == "dcim.manufacturer" {
		return o.Identity.Name
	}
	return o.Identity.Manufacturer.Name + " " + o.Identity.Model
}

func decodeLinks(t *testing.T, stdout string) linksOut {
	t.Helper()
	var out linksOut
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("output isn't JSON: %v\n%s", err, stdout)
	}
	return out
}

// actions says what a command did with each object, as "NAME: ACTION", with
// why where it says.
func actions(out linksOut) []string {
	var got []string
	for _, o := range out.Objects {
		a := o.name() + ": " + o.Action
		if o.Why != nil {
			a += " (" + *o.Why + ")"
		}
		got = append(got, a)
	}
	return got
}

// runLinks runs a command with JSON output, checks its exit code, and
// decodes its output.
func runLinks(t *testing.T, configure func(*app), env []string, code int, args ...string) linksOut {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, append(args, "-o", "json")...)
	if r.code != code {
		t.Fatalf("%v: exit code = %d, want %d\nstdout: %s\nstderr: %s", args, r.code, code, r.stdout, r.stderr)
	}
	return decodeLinks(t, r.stdout)
}

func storedLinks(t *testing.T, dataDir string) []store.Link {
	t.Helper()
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	links, err := s.Links(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return links
}

// linkEvents returns the audit events of changes to links, as "ACTION
// OBJECT #ID DETAILS".
func linkEvents(t *testing.T, dataDir string) []audit.Recorded {
	t.Helper()
	s, _, err := engine.Open(t.Context(), engine.Config{DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	page, err := s.Events(t.Context(), audit.Filter{Actions: []audit.Action{
		audit.LinkAdded, audit.LinkPrimaryChanged, audit.LinkRemoved, audit.RequestAdded, audit.RequestWithdrawn,
	}})
	if err != nil {
		t.Fatal(err)
	}
	return page.Events
}

func eventsText(events []audit.Recorded) []string {
	var out []string
	for _, e := range events {
		out = append(out, fmt.Sprintf("%s %s %s #%d %s", e.Action, e.Source, e.Object, e.NetBoxID, e.Details))
	}
	return out
}

// withEnv returns env with name set to value, in place of any it has.
func withEnv(env []string, name, value string) []string {
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
	return append(out, name+"="+value)
}

func TestImportNeedsAScope(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"import"}, "say what to import"},
		{[]string{"import", "--existing", "--model", "GS105"}, "--existing imports every object"},
		{[]string{"import", "--existing", "--all"}, "--existing imports every object"},
		{[]string{"import", "--all", "--manufacturer", "Netgear"}, "--all imports every definition"},
		{[]string{"import", "--model", " "}, "--model needs a name"},
		{[]string{"import", "nope", "--all"}, `"nope" isn't a configured source`},
		{[]string{"follow", "--model", "GS105"}, "needs a source to follow, or --netbox"},
		{[]string{"follow", "lib", "--netbox", "--model", "GS105"}, "a source or --netbox, not both"},
		{[]string{"follow", "lib"}, "say what to follow"},
		{[]string{"follow", "lib", "ours", "--all"}, "accepts at most 1 arg"},
		{[]string{"follow", "nope", "--all"}, `"nope" isn't a configured source`},
		{[]string{"unlink"}, "say what to unlink"},
		{[]string{"unlink", "--all", "--model", "GS105"}, "--all chooses every one"},
		{[]string{"links", "--manufacturer", "\t"}, "--manufacturer needs a name"},
		{[]string{"unlink", "", "--all"}, `a source needs a name, not ""`},
		{[]string{"links", " "}, `a source needs a name, not " "`},
	} {
		r := runCLIApp(t, nil, configure, env, tt.args...)
		if r.code != exitUsage || !strings.Contains(r.stderr, tt.want) || r.stdout != "" {
			t.Errorf("%v: exit code = %d, stdout %q, stderr %q; want %d and %q", tt.args, r.code, r.stdout, r.stderr, exitUsage, tt.want)
		}
	}
	if links := storedLinks(t, dataDir); len(links) != 0 {
		t.Errorf("links recorded: %+v", links)
	}
	if got := nb.listed("/api/dcim/manufacturers/"); len(got) != 0 {
		t.Errorf("NetBox was read %d times", len(got))
	}
}

func TestImportText(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	r := runCLIApp(t, nil, configure, env, "import", "--existing")
	if r.code != exitLinksRefused {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	want := `NetBox:  ` + nb.srv.URL + `, release 4.7.2, main

ACTION  TYPE          MANUFACTURER  MODEL      NETBOX  FOLLOWS  FILE
linked  manufacturer  Huawei        -          #2      lib      derived
linked  manufacturer  Netgear       -          #1      lib      derived
linked  device type   Huawei        NE8000-X8  #11     lib      device-types/Huawei/NE8000-X8.yaml
linked  device type   Netgear       GS105      #10     lib      device-types/Netgear/GS105.yaml

Refused:
  manufacturer "NETGEAR": lib (1 file): its slug matches NetBox's manufacturer #1, "Netgear"

5 objects: 4 linked, 1 refused.
`
	if diff := cmp.Diff(want, r.stdout); diff != "" {
		t.Errorf("import (-want +got):\n%s", diff)
	}
	if !strings.Contains(r.stderr, "Error: 1 of the 5 objects chosen were refused") {
		t.Errorf("stderr: %s", r.stderr)
	}
	if links := storedLinks(t, dataDir); len(links) != 4 {
		t.Errorf("%d links recorded, want 4", len(links))
	}

	// Again: nothing changes, and nothing is recorded.
	before := linkEvents(t, dataDir)
	r = runCLIApp(t, nil, configure, env, "import", "--existing")
	want = `NetBox:  ` + nb.srv.URL + `, release 4.7.2, main

ACTION   TYPE          MANUFACTURER  MODEL      NETBOX  FOLLOWS  FILE
managed  manufacturer  Huawei        -          #2      lib      derived
managed  manufacturer  Netgear       -          #1      lib      derived
managed  device type   Huawei        NE8000-X8  #11     lib      device-types/Huawei/NE8000-X8.yaml
managed  device type   Netgear       GS105      #10     lib      device-types/Netgear/GS105.yaml

Refused:
  manufacturer "NETGEAR": lib (1 file): its slug matches NetBox's manufacturer #1, "Netgear"

5 objects: 4 linked already, 1 refused.
`
	if diff := cmp.Diff(want, r.stdout); r.code != exitLinksRefused || diff != "" {
		t.Errorf("import again: exit code %d (-want +got):\n%s", r.code, diff)
	}
	if after := linkEvents(t, dataDir); len(after) != len(before) {
		t.Errorf("import again recorded %d events", len(after)-len(before))
	}
}

func TestImportJSON(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, commit, configure := compareEnv(t, nb)
	out := runLinks(t, configure, env, exitLinksRefused, "import", "--all")
	if !out.OK || !out.Recorded || out.Scope == nil || *out.Scope != "all" || out.NetBox.URL != nb.srv.URL || out.NetBox.Version == nil || *out.NetBox.Version != "4.7.2" {
		t.Errorf("import = %+v", out)
	}
	if len(out.Sources) != 1 || !out.Sources[0].OK || out.Sources[0].Compared != 6 {
		t.Errorf("sources = %+v", out.Sources)
	}
	want := []string{
		"Huawei: linked", "NETGEAR: refused (conflict)", "Netgear: linked",
		"Huawei NE8000-X8: linked", "Netgear GS105: linked", "NETGEAR GS510TLP: requested",
	}
	if diff := cmp.Diff(want, actions(out)); diff != "" {
		t.Errorf("actions (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]int{"linked": 4, "requested": 1, "refused": 1}, out.Counts); diff != "" {
		t.Errorf("counts (-want +got):\n%s", diff)
	}
	netgear, gs105, gs510 := out.Objects[1], out.Objects[4], out.Objects[5]
	if netgear.Link != nil || netgear.Follows != nil || len(netgear.Collisions) != 1 || len(netgear.Reasons) != 1 ||
		netgear.Reasons[0] != `lib (1 file): its slug matches NetBox's manufacturer #1, "Netgear"` {
		t.Errorf("NETGEAR = %+v", netgear)
	}
	if len(netgear.Columns) != 1 || netgear.Columns[0].Kind != "definition" || netgear.Columns[0].Source != "lib" ||
		len(gs105.Columns) != 2 || gs105.Columns[1].Kind != "netbox" {
		t.Errorf("columns: NETGEAR %+v, GS105 %+v", netgear.Columns, gs105.Columns)
	}
	if gs105.Link == nil || gs105.NetBoxID == nil || *gs105.NetBoxID != 10 || gs105.Follows == nil || gs105.Follows.Kind != "definition" ||
		gs105.Follows.Source != "lib" || gs105.Follows.Path != "device-types/Netgear/GS105.yaml" || gs105.Follows.Identity != nil || gs105.Outcome == nil || *gs105.Outcome != "candidate" {
		t.Errorf("GS105 = %+v", gs105)
	}
	if gs510.Link == nil || gs510.NetBoxID != nil || gs510.Follows == nil || gs510.Follows.Path != "device-types/Netgear/GS510TLP.yml" {
		t.Errorf("GS510TLP = %+v", gs510)
	}
	huawei := out.Objects[0]
	if f := huawei.Follows; f == nil || f.Path != "" || f.Identity["name"] != "Huawei" {
		t.Errorf("Huawei follows %+v", huawei.Follows)
	}

	links := storedLinks(t, dataDir)
	if len(links) != 5 {
		t.Fatalf("%d links recorded, want 5", len(links))
	}
	for _, l := range links {
		if l.NetBoxURL != nb.srv.URL {
			t.Errorf("link #%d is of NetBox %s", l.ID, l.NetBoxURL)
		}
	}
	if l := links[4]; l.ID != *gs510.Link || !l.Requested() || l.Object != `{"manufacturer":{"name":"NETGEAR"},"model":"GS510TLP"}` || l.RequestedAt.IsZero() {
		t.Errorf("the request is %+v", l)
	}
	events := eventsText(linkEvents(t, dataDir))
	wantEvents := []string{
		fmt.Sprintf(`link.added lib Huawei #2 {"follows":{"kind":"definition","source":"lib","path":"","identity":{"name":"Huawei"}},"link":%d,"version":"%s"}`, *out.Objects[0].Link, commit),
		fmt.Sprintf(`link.added lib Netgear #1 {"follows":{"kind":"definition","source":"lib","path":"","identity":{"name":"Netgear"}},"link":%d,"version":"%s"}`, *out.Objects[2].Link, commit),
		fmt.Sprintf(`link.added lib Huawei / NE8000-X8 #11 {"follows":{"kind":"definition","source":"lib","path":"device-types/Huawei/NE8000-X8.yaml","identity":null},"link":%d,"version":"%s"}`, *out.Objects[3].Link, commit),
		fmt.Sprintf(`link.added lib Netgear / GS105 #10 {"follows":{"kind":"definition","source":"lib","path":"device-types/Netgear/GS105.yaml","identity":null},"link":%d,"version":"%s"}`, *gs105.Link, commit),
		fmt.Sprintf(`request.added lib NETGEAR / GS510TLP #0 {"follows":{"kind":"definition","source":"lib","path":"device-types/Netgear/GS510TLP.yml","identity":null},"link":%d,"version":"%s"}`, *gs510.Link, commit),
	}
	if diff := cmp.Diff(wantEvents, events); diff != "" {
		t.Errorf("events (-want +got):\n%s", diff)
	}
	// Nothing is written to NetBox, and no comparison recorded.
	if recorded := recordedResults(t, dataDir); len(recorded) != 0 {
		t.Errorf("import recorded %d comparisons", len(recorded))
	}

	// Again: every object is managed already.
	again := runLinks(t, configure, env, exitLinksRefused, "import", "--all")
	want = []string{
		"Huawei: already_linked", "NETGEAR: refused (conflict)", "Netgear: already_linked",
		"Huawei NE8000-X8: already_linked", "Netgear GS105: already_linked", "NETGEAR GS510TLP: already_requested",
	}
	if diff := cmp.Diff(want, actions(again)); diff != "" {
		t.Errorf("again (-want +got):\n%s", diff)
	}
	if again.Objects[4].Link == nil || *again.Objects[4].Link != *gs105.Link {
		t.Errorf("GS105's link is #%v, not #%d", again.Objects[4].Link, *gs105.Link)
	}
	if n := len(linkEvents(t, dataDir)); n != len(wantEvents) {
		t.Errorf("import again recorded %d events", n-len(wantEvents))
	}
}

func TestImportChoosesWhatItNames(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	// --model imports device types alone: their manufacturers are compared,
	// but left alone.
	out := runLinks(t, configure, env, exitOK, "import", "--model", " GS105 ", "--model", "GS510TLP")
	if diff := cmp.Diff([]string{"Netgear GS105: linked", "NETGEAR GS510TLP: requested"}, actions(out)); diff != "" {
		t.Errorf("--model (-want +got):\n%s", diff)
	}
	// --manufacturer imports the manufacturer and its device types.
	out = runLinks(t, configure, env, exitOK, "import", "--manufacturer", "Huawei")
	if diff := cmp.Diff([]string{"Huawei: linked", "Huawei NE8000-X8: linked"}, actions(out)); diff != "" {
		t.Errorf("--manufacturer (-want +got):\n%s", diff)
	}
	if links := storedLinks(t, dataDir); len(links) != 4 {
		t.Errorf("%d links recorded, want 4", len(links))
	}
	// With --model, --manufacturer narrows the device types alone.
	out = runLinks(t, configure, env, exitOK, "import", "--manufacturer", "Netgear", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: already_linked"}, actions(out)); diff != "" {
		t.Errorf("--manufacturer with --model (-want +got):\n%s", diff)
	}
	// Exit 4 for a name nothing defines says what was refused too.
	r := runCLIApp(t, nil, configure, env, "import", "--manufacturer", "NETGEAR", "--manufacturer", "Nope")
	if r.code != exitLinksProblems || !strings.Contains(r.stderr, `no source read defines the manufacturer "Nope"; 1 of the 2 objects chosen were refused`) {
		t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
	}
	// A name nothing defines: the rest is imported, but the exit code says
	// so.
	out = runLinks(t, configure, env, exitLinksProblems, "import", "--model", "GS105", "--model", "GS999")
	if out.OK || !out.Recorded || len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0].Message, `"GS999"`) {
		t.Errorf("a name nothing defines: %+v", out)
	}
}

func TestImportAcrossSources(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": oursGS105(t)})
	// Defined by both: the person chooses.
	out := runLinks(t, configure, env, exitLinksRefused, "import", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: refused (several_sources)"}, actions(out)); diff != "" {
		t.Errorf("both (-want +got):\n%s", diff)
	}
	if r := out.Objects[0].Reasons; len(r) != 1 || r[0] != `defined by lib and ours; to import it from one: netbox-trueup-ai import lib --manufacturer 'Netgear' --model 'GS105'` {
		t.Errorf("reasons = %q", r)
	}
	if links := storedLinks(t, dataDir); len(links) != 0 {
		t.Errorf("links recorded: %+v", links)
	}
	// Naming one source chooses it.
	out = runLinks(t, configure, env, exitOK, "import", "ours", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: linked"}, actions(out)); diff != "" || out.Objects[0].Follows.Source != "ours" || len(out.Sources) != 1 {
		t.Errorf("ours (-want +got):\n%s\n%+v", diff, out)
	}
	// Linked: both sources together leave it as it is.
	out = runLinks(t, configure, env, exitOK, "import", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: already_linked"}, actions(out)); diff != "" {
		t.Errorf("both, linked (-want +got):\n%s", diff)
	}
	// lib alone says it follows ours, and how to switch it.
	out = runLinks(t, configure, env, exitOK, "import", "lib", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: already_linked (follows_other)"}, actions(out)); diff != "" {
		t.Errorf("lib (-want +got):\n%s", diff)
	}
	if r := out.Objects[0].Reasons; len(r) != 1 || !strings.Contains(r[0], "following ours (device-types/Ours/GS105.yaml)") ||
		!strings.HasSuffix(r[0], `; to switch it: netbox-trueup-ai follow SOURCE --manufacturer 'Netgear' --model 'GS105'`) {
		t.Errorf("reasons = %q", r)
	}
	r := runCLIApp(t, nil, configure, env, "import", "lib", "--model", "GS105")
	if !strings.Contains(r.stdout, "\nNotes:\n  device type Netgear \"GS105\": linked already, following ours") {
		t.Errorf("text:\n%s", r.stdout)
	}

	// follow switches it to lib's definition, and back.
	out = runLinks(t, configure, env, exitOK, "follow", "lib", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: switched"}, actions(out)); diff != "" || out.Objects[0].Follows.Source != "lib" {
		t.Errorf("follow lib (-want +got):\n%s", diff)
	}
	out = runLinks(t, configure, env, exitOK, "follow", "lib", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: already"}, actions(out)); diff != "" {
		t.Errorf("follow lib again (-want +got):\n%s", diff)
	}
	// NetBox: plans leave it as it is.
	out = runLinks(t, configure, env, exitOK, "follow", "--netbox", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: switched"}, actions(out)); diff != "" || out.Objects[0].Follows.Kind != "netbox" {
		t.Errorf("follow --netbox (-want +got):\n%s", diff)
	}
	if links := storedLinks(t, dataDir); len(links) != 1 || !links[0].Follows.NetBox() || links[0].NetBoxID != 10 {
		t.Errorf("links = %+v", links)
	}
	events := eventsText(linkEvents(t, dataDir))
	// Each switch names the source followed after, or before, for NetBox.
	if len(events) != 3 || !strings.HasPrefix(events[1], "link.primary_changed lib Netgear / GS105 #10 ") || !strings.HasPrefix(events[2], "link.primary_changed lib Netgear / GS105 #10 ") ||
		!strings.Contains(events[2], `"after":{"kind":"netbox"}`) {
		t.Errorf("events = %q", events)
	}
}

func TestImportLinksARequestNetBoxHasNow(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	all := slices.Clone(nb.deviceTypes)
	nb.setDeviceTypes(all[1:])
	env, dataDir, _, configure := compareEnv(t, nb)
	out := runLinks(t, configure, env, exitOK, "import", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: requested"}, actions(out)); diff != "" {
		t.Errorf("without GS105 (-want +got):\n%s", diff)
	}
	request := storedLinks(t, dataDir)[0]

	// Someone creates it in NetBox: importing again links it, in place.
	nb.setDeviceTypes(all)
	out = runLinks(t, configure, env, exitOK, "import", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: linked"}, actions(out)); diff != "" {
		t.Errorf("with GS105 (-want +got):\n%s", diff)
	}
	links := storedLinks(t, dataDir)
	if len(links) != 1 || links[0].ID != request.ID || links[0].NetBoxID != 10 || !links[0].RequestedAt.Equal(request.RequestedAt) || links[0].LinkedAt.IsZero() {
		t.Errorf("links = %+v, the request was %+v", links, request)
	}
	events := linkEvents(t, dataDir)
	if len(events) != 2 || events[0].Action != audit.RequestAdded || events[1].Action != audit.LinkAdded || events[1].NetBoxID != 10 ||
		!strings.Contains(string(events[1].Details), `"requested_at":`) {
		t.Errorf("events = %q", eventsText(events))
	}
	// GS105 deleted from NetBox: the link stays, to #10, which the table
	// shows, though the definition matches nothing now.
	nb.setDeviceTypes(all[1:])
	r := runCLIApp(t, nil, configure, env, "import", "--model", "GS105")
	if r.code != exitOK || !strings.Contains(r.stdout, "\nmanaged  device type  Netgear       GS105  #10     lib ") ||
		!strings.Contains(r.stdout, "linked already, to NetBox's #10, following lib (device-types/Netgear/GS105.yaml), though this definition matches nothing in NetBox now") {
		t.Errorf("import, GS105 gone: exit code %d\n%s", r.code, r.stdout)
	}
	// follow --netbox can't take a request, but can a link.
	runLinks(t, configure, env, exitOK, "import", "--model", "NE8000-X8")
	out = runLinks(t, configure, env, exitOK, "follow", "--netbox", "--all")
	if diff := cmp.Diff([]string{"Netgear GS105: switched", "Huawei NE8000-X8: switched"}, actions(out)); diff != "" {
		t.Errorf("follow --netbox (-want +got):\n%s", diff)
	}
}

func TestFollowRefuses(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": oursGS105(t), "NE8000-X8.yaml": gs105As(t, "GS108", "netgear-gs108")})
	runLinks(t, configure, env, exitOK, "import", "lib", "--model", "GS510TLP")
	// Nothing chosen is linked, which is listed, since it was named; and a
	// request can't follow NetBox.
	out := runLinks(t, configure, env, exitLinksProblems, "follow", "ours", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: not_linked"}, actions(out)); diff != "" || out.Counts["not_linked"] != 1 || len(out.Warnings) != 1 ||
		!strings.Contains(out.Warnings[0].Message, "nothing chosen is linked or requested") ||
		out.Objects[0].Reasons[0] != `nothing links or requests it, so follow left it out; to import it: netbox-trueup-ai import --manufacturer 'Netgear' --model 'GS105'` {
		t.Errorf("not linked (-want +got):\n%s\n%+v", diff, out)
	}
	out = runLinks(t, configure, env, exitLinksRefused, "follow", "--netbox", "--model", "GS510TLP")
	if diff := cmp.Diff([]string{"NETGEAR GS510TLP: refused (request_not_netbox)"}, actions(out)); diff != "" {
		t.Errorf("a request (-want +got):\n%s", diff)
	}
	if r := out.Objects[0].Reasons; len(r) != 1 || !strings.HasSuffix(r[0], `; to withdraw it: netbox-trueup-ai unlink --manufacturer 'NETGEAR' --model 'GS510TLP'`) {
		t.Errorf("reasons = %q", r)
	}
	// A name the source doesn't define.
	out = runLinks(t, configure, env, exitLinksProblems, "follow", "ours", "--model", "GS510TLP")
	if out.OK || len(out.Warnings) != 1 || len(out.Objects) != 0 {
		t.Errorf("a name ours doesn't define: %+v", out)
	}
	if links := storedLinks(t, dataDir); len(links) != 1 || links[0].Follows.Source != "lib" {
		t.Errorf("links = %+v", links)
	}
}

func TestUnlink(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitLinksRefused, "import", "--all")
	// With --model, --manufacturer narrows the device types alone, as the
	// commands import's notes suggest choose one object: Huawei has no
	// GS510TLP, and Huawei itself isn't chosen.
	out := runLinks(t, configure, env, exitLinksProblems, "unlink", "--model", "GS510TLP", "--manufacturer", "Huawei")
	if len(out.Objects) != 0 || len(out.Warnings) != 1 ||
		out.Warnings[0].Message != `no link or request chosen is of a device type with the model "GS510TLP" of the manufacturer "Huawei"` {
		t.Errorf("unlink = %+v", out)
	}
	out = runLinks(t, configure, env, exitOK, "unlink", "--manufacturer", "Huawei", "--model", "NE8000-X8")
	if diff := cmp.Diff([]string{"Huawei NE8000-X8: unlinked"}, actions(out)); diff != "" {
		t.Errorf("unlink (-want +got):\n%s", diff)
	}
	out = runLinks(t, configure, env, exitOK, "unlink", "--model", "GS510TLP")
	if diff := cmp.Diff([]string{"NETGEAR GS510TLP: withdrawn"}, actions(out)); diff != "" {
		t.Errorf("unlink (-want +got):\n%s", diff)
	}
	// What matches nothing is said, and the rest unlinked.
	out = runLinks(t, configure, env, exitLinksProblems, "unlink", "--model", "GS105", "--model", "GS999")
	if diff := cmp.Diff([]string{"Netgear GS105: unlinked"}, actions(out)); diff != "" || out.OK || len(out.Warnings) != 1 {
		t.Errorf("unlink (-want +got):\n%s\n%+v", diff, out)
	}
	// A source no longer configured: its links can still be unlinked,
	// without reading NetBox.
	gone := withEnv(env, "TRUEUP_SOURCES", `[{"name":"other","kind":"git","url":"https://git.example.com/other.git","format":"devicetype-library"}]`)
	listed := len(nb.listed("/api/dcim/manufacturers/"))
	out = runLinks(t, configure, gone, exitOK, "unlink", "lib", "--all")
	if diff := cmp.Diff([]string{"Huawei: unlinked", "Netgear: unlinked"}, actions(out)); diff != "" {
		t.Errorf("unlink lib (-want +got):\n%s", diff)
	}
	if got := len(nb.listed("/api/dcim/manufacturers/")); got != listed {
		t.Error("unlink read NetBox")
	}
	if links := storedLinks(t, dataDir); len(links) != 0 {
		t.Errorf("links left: %+v", links)
	}
	out = runLinks(t, configure, gone, exitLinksProblems, "unlink", "lib", "--all")
	if len(out.Objects) != 0 || len(out.Warnings) != 1 || out.Warnings[0].Message != "no link or request chosen follows a definition of source lib" {
		t.Errorf("nothing left: %+v", out)
	}
	byAction := map[audit.Action]int{}
	for _, e := range linkEvents(t, dataDir) {
		byAction[e.Action]++
	}
	if byAction[audit.RequestWithdrawn] != 1 || byAction[audit.LinkRemoved] != 4 {
		t.Errorf("events by action: %v; want 1 withdrawn and 4 removed", byAction)
	}
}

func TestLinks(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, _, _, configure := compareEnv(t, nb)
	runLinks(t, configure, env, exitOK, "import", "--model", "GS105", "--model", "GS510TLP")
	r := runCLIApp(t, nil, configure, env, "links")
	want := `NetBox:  ` + nb.srv.URL + `

LINK  STATE      TYPE         MANUFACTURER  MODEL     NETBOX  FOLLOWS  FILE
#1    linked     device type  Netgear       GS105     #10     lib      device-types/Netgear/GS105.yaml
#2    requested  device type  NETGEAR       GS510TLP  -       lib      device-types/Netgear/GS510TLP.yml

1 linked, 1 requested.
`
	if diff := cmp.Diff(want, r.stdout); r.code != exitOK || diff != "" {
		t.Errorf("links: exit code %d (-want +got):\n%s", r.code, diff)
	}
	r = runCLIApp(t, nil, configure, env, "links", "--model", "GS510TLP", "-o", "json")
	var got struct {
		Links []struct {
			State       string  `json:"state"`
			RequestedAt *string `json:"requested_at"`
			LinkedAt    *string `json:"linked_at"`
		} `json:"links"`
		Counts struct {
			Linked    int `json:"linked"`
			Requested int `json:"requested"`
		} `json:"counts"`
		OtherNetBoxes []any `json:"other_netboxes"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil || r.code != exitOK {
		t.Fatalf("links -o json: %v, exit code %d\n%s", err, r.code, r.stdout)
	}
	if len(got.Links) != 1 || got.Links[0].State != "requested" || got.Links[0].RequestedAt == nil || got.Links[0].LinkedAt != nil ||
		got.Counts.Requested != 1 || got.Counts.Linked != 0 || len(got.OtherNetBoxes) != 0 {
		t.Errorf("links -o json = %+v", got)
	}
	// Another NetBox's links are only counted.
	other := withEnv(env, "TRUEUP_NETBOX_URL", "https://other.example.com")
	r = runCLIApp(t, nil, configure, other, "links")
	want = "NetBox:  https://other.example.com\n\n0 linked, 0 requested.\n2 more for another NetBox, " + nb.srv.URL + ", which TrueUp leaves alone.\n"
	if diff := cmp.Diff(want, r.stdout); r.code != exitOK || diff != "" {
		t.Errorf("links of another NetBox: exit code %d (-want +got):\n%s", r.code, diff)
	}
}

func TestImportRecordsNothingWhenASourceCantBeRead(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	var sources string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TRUEUP_SOURCES="); ok {
			sources = v
		}
	}
	// A second source, never fetched, which could define any of them.
	env = withEnv(env, "TRUEUP_SOURCES", strings.TrimSuffix(sources, "]")+`,{"name":"other","kind":"git","url":"https://git.example.com/other.git","format":"devicetype-library"}]`)
	out := runLinks(t, configure, env, exitLinksProblems, "import", "--model", "GS105")
	if out.OK || out.Recorded || len(out.Objects) != 0 || len(out.Sources) != 2 || out.Sources[1].Error == nil {
		t.Errorf("import = %+v", out)
	}
	r := runCLIApp(t, nil, configure, env, "import", "--model", "GS105")
	if !strings.Contains(r.stderr, "nothing was imported, since source other couldn't be read: fetch it with 'netbox-trueup-ai source fetch', or leave it out by naming the sources to import from") {
		t.Errorf("stderr: %s", r.stderr)
	}
	if links := storedLinks(t, dataDir); len(links) != 0 {
		t.Errorf("links recorded: %+v", links)
	}
	// Naming the source that can be read imports from it alone; follow of
	// the other can't leave it out.
	runLinks(t, configure, env, exitOK, "import", "lib", "--model", "GS105")
	r = runCLIApp(t, nil, configure, env, "follow", "other", "--all")
	if r.code != exitLinksProblems || !strings.HasSuffix(strings.TrimSpace(r.stderr), "nothing was switched, since source other couldn't be read: fetch it with 'netbox-trueup-ai source fetch'") {
		t.Errorf("follow other: exit code %d\nstderr: %s", r.code, r.stderr)
	}
}

func TestImportRecordsNothingWhenTheSourceIsLoadedAgain(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	// As if another process loaded the source again while import read
	// NetBox, having read every definition whole (--all) before.
	var once sync.Once
	nb.onManufacturers = func() {
		once.Do(func() {
			loaded := storedDefinitions(t, dataDir)
			recordLoadIn(t, dataDir, store.Load{
				Source: "lib", Version: loaded.Loaded.Version, Reader: loaded.Loaded.Reader, Settings: loaded.Loaded.Settings, StartedAt: time.Now(),
				Files: loaded.Files, InvalidFiles: loaded.InvalidFiles, Definitions: loaded.Definitions,
			})
		})
	}
	out := runLinks(t, configure, env, exitLinksProblems, "import", "--all")
	if out.OK || out.Recorded || len(out.Objects) != 0 {
		t.Errorf("import = %+v", out)
	}
	r := runCLIApp(t, nil, configure, env, "import", "--model", "GS105")
	if r.code != exitOK {
		t.Errorf("import again: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	links := storedLinks(t, dataDir)
	if len(links) != 1 {
		t.Errorf("links = %+v", links)
	}
}

// TestImportFindsRequestsByTheirObject checks that an object requested from
// one source isn't requested again, or linked beside its request, when
// another source's definition alone is compared.
func TestImportFindsRequestsByTheirObject(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	all := slices.Clone(nb.deviceTypes)
	nb.setDeviceTypes(all[1:])
	env, dataDir, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": oursGS105(t)})
	runLinks(t, configure, env, exitOK, "import", "lib", "--model", "GS105")
	out := runLinks(t, configure, env, exitOK, "import", "ours", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: already_requested (follows_other)"}, actions(out)); diff != "" {
		t.Errorf("absent (-want +got):\n%s", diff)
	}
	if r := out.Objects[0].Reasons; len(r) != 1 || !strings.HasPrefix(r[0], "requested already, following lib (device-types/Netgear/GS105.yaml); to switch it: ") {
		t.Errorf("reasons = %q", r)
	}
	// NetBox has it now: ours' definition leaves lib's request as it is,
	// rather than linking it, which its file may no longer define, or adding
	// a link beside it. follow switches it to ours', and importing from ours
	// then links it, in place.
	nb.setDeviceTypes(all)
	request := storedLinks(t, dataDir)[0]
	out = runLinks(t, configure, env, exitOK, "import", "ours", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: already_requested (follows_other)"}, actions(out)); diff != "" {
		t.Errorf("in NetBox (-want +got):\n%s", diff)
	}
	out = runLinks(t, configure, env, exitOK, "follow", "ours", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: switched (in_netbox)"}, actions(out)); diff != "" {
		t.Errorf("follow ours (-want +got):\n%s", diff)
	}
	if r := out.Objects[0].Reasons; len(r) != 1 || r[0] != `it is still requested, and NetBox has it now, as #10; to link it: netbox-trueup-ai import ours --manufacturer 'Netgear' --model 'GS105'` {
		t.Errorf("reasons = %q", r)
	}
	out = runLinks(t, configure, env, exitOK, "import", "ours", "--manufacturer", "Netgear", "--model", "GS105")
	if diff := cmp.Diff([]string{"Netgear GS105: linked"}, actions(out)); diff != "" {
		t.Errorf("import ours (-want +got):\n%s", diff)
	}
	links := storedLinks(t, dataDir)
	if len(links) != 1 || links[0].ID != request.ID || links[0].NetBoxID != 10 || links[0].Follows.Source != "ours" {
		t.Errorf("links = %+v, the request was #%d", links, request.ID)
	}
}

func TestShellQuote(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"PowerEdge R640": `'PowerEdge R640'`,
		"x$(id)`id`":     `'x$(id)` + "`id`" + `'`,
		"it's":           `'it'\''s'`,
		"":               `''`,
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestFillMade(t *testing.T) {
	t.Parallel()
	a := &store.LinkChange{Link: store.Link{ObjectType: "dcim.devicetype"}, Name: "Dell / A"}
	b := &store.LinkChange{Link: store.Link{ID: 4}, Remove: true, Name: "Dell / B"}
	decisions := []trueupsync.Decision{{Change: a}, {Action: trueupsync.ActionAlreadyLinked}, {Change: b}}
	made := []store.LinkChange{{Link: store.Link{ID: 9, ObjectType: "dcim.devicetype"}, Name: "Dell / A"}, {Link: store.Link{ID: 4, NetBoxID: 3}, Remove: true, Name: "Dell / B"}}
	if err := fillMade(decisions, made); err != nil || decisions[0].Link.ID != 9 || decisions[2].Link.NetBoxID != 3 || decisions[1].Link.ID != 0 {
		t.Errorf("fillMade = %v, %+v", err, decisions)
	}
	for name, made := range map[string][]store.LinkChange{
		"one short":    made[:1],
		"one more":     append(slices.Clone(made), made[1]),
		"out of order": {made[1], made[0]},
	} {
		if err := fillMade(slices.Clone(decisions), made); err == nil || !strings.Contains(err.Error(), "please report it") {
			t.Errorf("%s: fillMade = %v", name, err)
		}
	}
}

// closingStore is a store whose Close fails.
type closingStore struct{ store.Store }

func (closingStore) Close() error { return errors.New("disk full") }

func TestCloseAfterChanges(t *testing.T) {
	t.Parallel()
	err := closeAfterChanges(closingStore{}, linksResult{Recorded: true}, nil)
	if err == nil || !strings.Contains(err.Error(), "the changes were recorded, but closing the database failed: disk full") {
		t.Errorf("recorded: %v", err)
	}
	err = closeAfterChanges(closingStore{}, linksResult{}, errors.New("NetBox is down"))
	if err == nil || strings.Contains(err.Error(), "recorded") || !strings.Contains(err.Error(), "NetBox is down") || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("not recorded: %v", err)
	}
}

func TestImportStaleLoadSaysWhy(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, _, configure := compareEnv(t, nb)
	var once sync.Once
	nb.onManufacturers = func() {
		once.Do(func() {
			loaded := storedDefinitions(t, dataDir)
			recordLoadIn(t, dataDir, store.Load{
				Source: "lib", Version: loaded.Loaded.Version, Reader: loaded.Loaded.Reader, Settings: loaded.Loaded.Settings, StartedAt: time.Now(),
				Files: loaded.Files, InvalidFiles: loaded.InvalidFiles, Definitions: loaded.Definitions,
			})
		})
	}
	r := runCLIApp(t, nil, configure, env, "import", "--all")
	if r.code != exitLinksProblems || !strings.Contains(r.stderr, "nothing was imported: ") || !strings.Contains(r.stderr, "loaded again meanwhile; import again") ||
		!strings.HasSuffix(r.stdout, "\nWarnings:\n  "+strings.SplitN(strings.TrimPrefix(strings.TrimSpace(r.stderr[strings.LastIndex(r.stderr, "Error: "):]), "Error: "), "; 1 of", 2)[0]+"\n\nNothing was recorded.\n") {
		t.Errorf("exit code %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
	}
}

func TestImportReadsMainWithBranching(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	withBranches(nb)
	env, dataDir, _, configure := compareEnv(t, nb)
	env = append(env, "TRUEUP_NETBOX_BRANCHING=true")
	out := runLinks(t, configure, env, exitLinksRefused, "import", "--existing")
	if len(out.Objects) != 5 || out.Counts["linked"] != 4 {
		t.Errorf("import = %+v", out)
	}
	for _, path := range []string{"/api/dcim/manufacturers/", "/api/dcim/device-types/"} {
		for _, h := range nb.branchesRead(path) {
			if h != "main" {
				t.Errorf("%s was read through %s", path, h)
			}
		}
	}
	if got := nb.branchesRead(branchesPath); len(got) != 0 {
		t.Errorf("import read the branches: %v", got)
	}
	if links := storedLinks(t, dataDir); len(links) != 4 {
		t.Errorf("%d links", len(links))
	}
}

func TestImportEscapes(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, _, _, configure := compareEnv(t, nb)
	r := runCLIApp(t, nil, configure, env, "import", "--model", "GS105\u202e")
	if strings.ContainsRune(r.stdout+r.stderr, '\u202e') {
		t.Errorf("a name reached the terminal as it is:\n%s%s", r.stdout, r.stderr)
	}
}

// TestFollowAll checks that follow --all switches what is linked, and leaves
// out, counting them, the source's other objects.
func TestFollowAll(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	env, dataDir, configure := twoSourcesEnv(t, nb, nil, map[string]string{"GS105.yaml": oursGS105(t)})
	runLinks(t, configure, env, exitOK, "import", "ours", "--model", "GS105")
	out := runLinks(t, configure, env, exitOK, "follow", "lib", "--all")
	if diff := cmp.Diff([]string{"Netgear GS105: switched"}, actions(out)); diff != "" || out.Counts["not_linked"] != 5 || !out.OK {
		t.Errorf("follow lib --all (-want +got):\n%s\n%+v", diff, out)
	}
	if links := storedLinks(t, dataDir); len(links) != 1 || links[0].Follows.Source != "lib" {
		t.Errorf("links = %+v", links)
	}
	r := runCLIApp(t, nil, configure, env, "follow", "ours", "--all")
	if r.code != exitOK || !strings.Contains(r.stdout, "\n1 object: 1 switched.\n") {
		t.Errorf("follow ours --all: exit code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	r = runCLIApp(t, nil, configure, env, "follow", "lib", "--all")
	if r.code != exitOK || !strings.Contains(r.stdout, "\n5 objects the source defines among those chosen aren't linked or requested, so follow left them out.\n") {
		t.Errorf("follow lib --all: exit code %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}

// TestImportInvalidFilesNameTheirSource checks that an invalid file is
// reported, with its source, and the rest imported.
func TestImportInvalidFilesNameTheirSource(t *testing.T) {
	t.Parallel()
	nb := libraryNetBox(t)
	repo, pool, _ := libraryRepo(t, map[string]string{"device-types/Netgear/Bad.yaml": "---\nmanufacturer: Netgear\nmodel: [bad\n"})
	env, dataDir := sourcesEnv(t, `[{"name":"lib","kind":"git","url":"`+repo+`","format":"devicetype-library"}]`)
	fetched(t, pool, env)
	env = append(env, checkEnv(t, nb.srv, checkToken)...)
	r := runCLIApp(t, nil, trust(pool), env, "import", "--model", "GS105")
	if r.code != exitLinksProblems || !strings.Contains(r.stderr, "Error: source lib: 1 file is invalid") {
		t.Errorf("exit code %d\nstderr: %s", r.code, r.stderr)
	}
	if links := storedLinks(t, dataDir); len(links) != 1 {
		t.Errorf("links = %+v", links)
	}
}

func TestLinksResultChosen(t *testing.T) {
	t.Parallel()
	r := linksResult{notLinked: 498, Objects: []linkedObjectJSON{{Action: trueupsync.ActionSwitched}, {Action: trueupsync.ActionRefused}}}
	if n := r.chosen(); n != 500 {
		t.Errorf("chosen = %d, want 500", n)
	}
	r = linksResult{notLinked: 1, Objects: []linkedObjectJSON{{Action: trueupsync.ActionNotLinked}, {Action: trueupsync.ActionRefused}}}
	if n := r.chosen(); n != 2 {
		t.Errorf("chosen, listed = %d, want 2", n)
	}
}
