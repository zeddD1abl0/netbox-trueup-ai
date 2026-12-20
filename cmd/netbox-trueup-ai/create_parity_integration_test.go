//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/format"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/postgres/pgtest"
)

// expectedDifferences lists the differences TestCreateParity accepts, by
// path, with the reason. It is empty: every difference in a field the specs
// describe is a parity bug to fix. Add an entry only for a difference that is
// a NetBox bug or a library quirk that can't be fixed, with a comment and a
// reference, and report it in the pull request.
var expectedDifferences = map[string]string{}

// TestCreateParity imports the test library (or a sample of a checkout of
// devicetype-library) through NetBox's own YAML import into one NetBox, and
// imports, plans and applies the same files with TrueUp into a second NetBox.
// It matches each device type and manufacturer the two made by NetBox's
// uniqueness rules, the fields that would reject a merge, and compares every
// other field the specs describe, defaults included, reporting each
// difference. Differences on expectedDifferences pass; any other fails.
//
// The two NetBoxes are needed because the two objects share the uniqueness
// fields, which one NetBox can't hold twice. The shared NetBox's objects use
// a unique manufacturer prefix, so they don't collide with other tests.
func TestCreateParity(t *testing.T) {
	t.Parallel()
	start := time.Now()
	// The library: the test library, or a sample of a checkout.
	var files map[string]string
	var paths []string
	if *parityLibrary != "" {
		files, paths = libraryTree(t, *parityLibrary, *paritySample)
	} else {
		files, paths = libraryTree(t, testLibrary, 0)
	}
	// The source holds only the sampled device types and the schemas.
	sourceFiles := map[string]string{}
	for p, content := range files {
		if strings.HasPrefix(p, "schema/") || slices.Contains(paths, p) {
			sourceFiles[p] = content
		}
	}
	// Rename each manufacturer to a unique name, so the objects don't
	// collide with other tests in the shared NetBox, and the two NetBoxes
	// can hold the same uniqueness fields. The index keeps the derived slugs
	// unique even for the library's slug-collision pairs.
	prefix := fmt.Sprintf("Parity %d %d", os.Getpid(), time.Now().UnixNano())
	originals := map[string]bool{}
	for _, p := range paths {
		originals[manufacturerOf(t, sourceFiles[p])] = true
	}
	names := slices.Sorted(maps.Keys(originals))
	renamed := map[string]string{}
	for i, name := range names {
		renamed[name] = fmt.Sprintf("%s %d %s", prefix, i, name)
	}
	for _, p := range paths {
		sourceFiles[p] = renameManufacturer(t, sourceFiles[p], renamed[manufacturerOf(t, sourceFiles[p])])
	}
	// The source repository, and the shared NetBox's environment.
	repo, pool, _ := gitRepoWith(t, sourceFiles)
	env := parityEnvFor(t, repo, nb)
	configure := trust(pool)
	fetched(t, pool, env)
	listed := listDefinitions(t, configure, env)
	// NetBox's own import, into the shared NetBox.
	importLibrary(t, env, configure, sourceFiles, paths)
	// TrueUp's import, plan and apply, into a second NetBox.
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Minute)
	defer cancel()
	nb2, err := netboxtest.Start(ctx)
	if err != nil {
		t.Fatalf("start the second NetBox: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer stopCancel()
		if err := nb2.Stop(stopCtx); err != nil {
			t.Errorf("stop the second NetBox: %v", err)
		}
	})
	env2 := parityEnvFor(t, repo, nb2)
	fetched(t, pool, env2)
	runLinks(t, configure, env2, exitOK, "import", "--all")
	plan := runPlanJSON(t, configure, env2, exitOK, "plan")
	applied := runApplyJSON(t, configure, env2, exitOK, "apply", strconv.FormatInt(*plan.Plan.ID, 10))
	if applied.Plan.State != store.PlanApplied || applied.Counts[store.OpSucceeded] != len(plan.Plan.Operations) {
		t.Fatalf("apply: state %s, %d of %d operations succeeded", applied.Plan.State, applied.Counts[store.OpSucceeded], len(plan.Plan.Operations))
	}
	// Compare each device type and its manufacturer.
	specs := dcim.Specs()
	var unexpected []string
	comparedMakers := map[string]bool{}
	var deviceTypes, templates, mappings int
	for _, p := range paths {
		def, ok := listed.DeviceTypes[p]
		if !ok {
			t.Fatalf("list defines no device type at %s", p)
		}
		makerName, modelName := def.manufacturerAndModel(t)
		importedDT, importedMaker, importedChildren := readDeviceType(t, ctx, nb, specs, makerName, modelName)
		trueupDT, trueupMaker, trueupChildren := readDeviceType(t, ctx, nb2, specs, makerName, modelName)
		// The device type.
		dtDef := definitionFrom(t, specs, importedDT, importedChildren, p)
		observed := append([]compare.Observed{trueupDT, trueupMaker}, trueupChildren...)
		r, diffs := compareObjects(t, specs, dtDef, observed)
		if r.Outcome != compare.Candidate {
			unexpected = append(unexpected, fmt.Sprintf("%s: %s, not matched: %s", p, r.Outcome, describeResult(r)))
		}
		for _, d := range diffs {
			if reason, ok := expectedDifferences[d.path]; ok {
				t.Logf("expected difference %s: %s: %s", p, d.text, reason)
				continue
			}
			unexpected = append(unexpected, p+": "+d.text)
		}
		// The manufacturer, once.
		if !comparedMakers[makerName] {
			comparedMakers[makerName] = true
			makerDef := manufacturerDefinition(t, specs, importedMaker)
			mr, mdiffs := compareObjects(t, specs, makerDef, []compare.Observed{trueupMaker})
			if mr.Outcome != compare.Candidate {
				unexpected = append(unexpected, fmt.Sprintf("manufacturer %s: %s, not matched: %s", makerName, mr.Outcome, describeResult(mr)))
			}
			for _, d := range mdiffs {
				if reason, ok := expectedDifferences[d.path]; ok {
					t.Logf("expected difference manufacturer %s: %s: %s", makerName, d.text, reason)
					continue
				}
				unexpected = append(unexpected, "manufacturer "+makerName+": "+d.text)
			}
		}
		deviceTypes++
		for _, c := range importedChildren {
			templates++
			if m, ok := c.Object.Fields["rear_ports"].(model.Children); ok {
				mappings += len(m)
			}
		}
	}
	// A change to a default field in TrueUp's object is reported, so the
	// comparison is known to compare every field, defaults included.
	if len(paths) > 0 {
		p := paths[0]
		def := listed.DeviceTypes[p]
		makerName, modelName := def.manufacturerAndModel(t)
		importedDT, _, importedChildren := readDeviceType(t, ctx, nb, specs, makerName, modelName)
		trueupDT, _, _ := readDeviceType(t, ctx, nb2, specs, makerName, modelName)
		was, ok := trueupDT.Object.Fields["is_full_depth"].(model.Boolean)
		if !ok {
			t.Fatalf("%s: is_full_depth is %v, not a boolean", p, trueupDT.Object.Fields["is_full_depth"])
		}
		path := "/api/dcim/device-types/" + strconv.FormatInt(trueupDT.ID, 10) + "/"
		if err := nb2.Patch(ctx, path, map[string]any{"is_full_depth": !bool(was)}, nil); err != nil {
			t.Fatalf("change %s's is_full_depth: %v", p, err)
		}
		changedDT, changedMaker, changedChildren := readDeviceType(t, ctx, nb2, specs, makerName, modelName)
		dtDef := definitionFrom(t, specs, importedDT, importedChildren, p)
		observed := append([]compare.Observed{changedDT, changedMaker}, changedChildren...)
		_, diffs := compareObjects(t, specs, dtDef, observed)
		if len(diffs) != 1 || diffs[0].path != "is_full_depth" {
			t.Errorf("changing %s's is_full_depth in TrueUp's object: differences %v, want only is_full_depth", p, diffs)
		}
		if err := nb2.Patch(ctx, path, map[string]any{"is_full_depth": bool(was)}, nil); err != nil {
			t.Fatalf("undo %s's is_full_depth: %v", p, err)
		}
	}
	t.Logf("compared %d device types, %d manufacturers, %d component templates, %d port mappings in %s",
		deviceTypes, len(comparedMakers), templates, mappings, time.Since(start))
	if len(unexpected) > 0 {
		t.Errorf("%d unexpected differences:\n%s", len(unexpected), strings.Join(unexpected, "\n"))
	}
}

// parityEnvFor configures the source lib at repo, the NetBox target, and a
// data directory and database of the test's own.
func parityEnvFor(t *testing.T, repo string, target *netboxtest.NetBox) []string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "token", target.Token.Reveal()+"\n")
	sources := `[{"name":"lib","kind":"git","url":"` + repo + `","format":"devicetype-library"}]`
	return []string{
		"TRUEUP_DATA_DIR=" + t.TempDir(),
		"TRUEUP_SOURCES=" + sources,
		"TRUEUP_NETBOX_URL=" + target.URL,
		"TRUEUP_NETBOX_TOKEN_FILE=" + dir + "/token",
		"TRUEUP_DATABASE_URL=" + pg.URL(pgtest.Superuser, pgtest.SuperuserPassword, pg.NewDatabase(t)),
	}
}

// listedDefinition is a definition as list's JSON gives it.
type listedDefinition struct {
	Type     string         `json:"type"`
	Identity map[string]any `json:"identity"`
	Path     *string        `json:"path"`
	Fields   map[string]any `json:"fields"`
}

// manufacturerAndModel returns the device type's manufacturer and model, as
// its identity gives them.
func (d listedDefinition) manufacturerAndModel(t *testing.T) (maker, model string) {
	t.Helper()
	makerMap, ok := d.Identity["manufacturer"].(map[string]any)
	if !ok {
		t.Fatalf("%s: identity has no manufacturer: %v", d.Type, d.Identity)
	}
	maker, _ = makerMap["name"].(string)
	model, _ = d.Identity["model"].(string)
	if maker == "" || model == "" {
		t.Fatalf("%s: identity has manufacturer %q and model %q", d.Type, maker, model)
	}
	return maker, model
}

// listedDefinitions are the definitions list gives, by path for device types
// and by name for manufacturers.
type listedDefinitions struct {
	DeviceTypes   map[string]listedDefinition
	Manufacturers map[string]listedDefinition
}

// listDefinitions runs list with JSON output and returns the definitions of
// the source lib.
func listDefinitions(t *testing.T, configure func(*app), env []string) listedDefinitions {
	t.Helper()
	r := runCLIApp(t, nil, configure, env, "list", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("list: exit code %d\nstderr: %s", r.code, r.stderr)
	}
	var out struct {
		Sources []struct {
			Definitions []listedDefinition `json:"definitions"`
		} `json:"sources"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
		t.Fatal(err)
	}
	listed := listedDefinitions{DeviceTypes: map[string]listedDefinition{}, Manufacturers: map[string]listedDefinition{}}
	for _, s := range out.Sources {
		for _, d := range s.Definitions {
			switch d.Type {
			case "dcim.devicetype":
				if d.Path != nil {
					listed.DeviceTypes[*d.Path] = d
				}
			case "dcim.manufacturer":
				if name, ok := d.Identity["name"].(string); ok {
					listed.Manufacturers[name] = d
				}
			}
		}
	}
	return listed
}

// manufacturerLine matches a device type file's top-level manufacturer line.
var manufacturerLine = regexp.MustCompile(`(?m)^manufacturer: *(.+?) *$`)

// manufacturerOf returns the manufacturer a device type file names.
func manufacturerOf(t *testing.T, content string) string {
	t.Helper()
	m := manufacturerLine.FindStringSubmatch(content)
	if m == nil {
		t.Fatal("the file has no manufacturer line")
	}
	return unquoteYAML(t, m[1])
}

// renameManufacturer replaces a device type file's manufacturer with name.
func renameManufacturer(t *testing.T, content, name string) string {
	t.Helper()
	quoted, err := json.Marshal(name)
	if err != nil {
		t.Fatal(err)
	}
	out := manufacturerLine.ReplaceAllString(content, "manufacturer: "+string(quoted))
	if out == content {
		t.Fatal("the file has no manufacturer line to rename")
	}
	return out
}

// unquoteYAML reads a YAML scalar as the library writes it: plain, or quoted
// with single or double quotes.
func unquoteYAML(t *testing.T, s string) string {
	t.Helper()
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var out string
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			t.Fatalf("unquote %q: %v", s, err)
		}
		return out
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

// readDeviceType reads a device type, its manufacturer and its component
// templates from target, through the specs, as NetBox's API gives them.
func readDeviceType(t *testing.T, ctx context.Context, target *netboxtest.NetBox, specs []*model.Spec, makerName, modelName string) (dt, maker compare.Observed, children []compare.Observed) {
	t.Helper()
	makerSpec := model.SpecOf(specs, "dcim.manufacturer")
	dtSpec := model.SpecOf(specs, "dcim.devicetype")
	// The manufacturer, by name.
	var makers struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := target.Get(ctx, makerSpec.Endpoint, url.Values{"name": {makerName}}, &makers); err != nil {
		t.Fatalf("read manufacturer %q: %v", makerName, err)
	}
	if len(makers.Results) != 1 {
		t.Fatalf("NetBox has %d manufacturers named %q, want 1", len(makers.Results), makerName)
	}
	makerID, makerObj, err := makerSpec.DecodeAPI(specs, makers.Results[0])
	if err != nil {
		t.Fatalf("decode manufacturer %q: %v", makerName, err)
	}
	maker = compare.Observed{ID: makerID, Object: makerObj}
	// The device type, by manufacturer and model.
	var types struct {
		Results []json.RawMessage `json:"results"`
	}
	query := url.Values{"manufacturer_id": {strconv.FormatInt(makerID, 10)}, "model": {modelName}}
	if err := target.Get(ctx, dtSpec.Endpoint, query, &types); err != nil {
		t.Fatalf("read device type %q of %q: %v", modelName, makerName, err)
	}
	if len(types.Results) != 1 {
		t.Fatalf("NetBox has %d device types %q of %q, want 1", len(types.Results), modelName, makerName)
	}
	dtID, dtObj, err := dtSpec.DecodeAPI(specs, types.Results[0])
	if err != nil {
		t.Fatalf("decode device type %q of %q: %v", modelName, makerName, err)
	}
	dt = compare.Observed{ID: dtID, Object: dtObj}
	// The component templates, collection by collection.
	for i := range dtSpec.Children {
		col := &dtSpec.Children[i]
		cs := model.SpecOf(specs, col.Type)
		var list struct {
			Results []json.RawMessage `json:"results"`
		}
		query := url.Values{"device_type_id": {strconv.FormatInt(dtID, 10)}}
		if err := target.Get(ctx, cs.Endpoint, query, &list); err != nil {
			t.Fatalf("read %s of %q of %q: %v", col.Name, modelName, makerName, err)
		}
		for _, raw := range list.Results {
			id, obj, err := cs.DecodeAPI(specs, raw)
			if err != nil {
				t.Fatalf("decode %s of %q of %q: %v", col.Name, modelName, makerName, err)
			}
			children = append(children, compare.Observed{ID: id, Object: obj})
		}
	}
	return dt, maker, children
}

// definitionFrom builds a definition from a NetBox object, as NetBox's own
// import made it: every field the spec describes, defaults included, with
// references by natural key, and children without their parent field.
func definitionFrom(t *testing.T, specs []*model.Spec, dt compare.Observed, children []compare.Observed, path string) compare.Definition {
	t.Helper()
	dtSpec := model.SpecOf(specs, "dcim.devicetype")
	fields := map[string]model.Value{}
	for i := range dtSpec.Fields {
		f := &dtSpec.Fields[i]
		v := dt.Object.Fields[f.Name]
		if f.Kind == model.KindReference {
			switch ref := v.(type) {
			case model.Reference:
				v = model.Reference{Type: ref.Type, Key: ref.Key}
			case model.Null:
			default:
				t.Fatalf("%s.%s: %v isn't a reference or null", dtSpec.Type, f.Name, v)
			}
		}
		fields[f.Name] = v
	}
	byCollection := map[string][]compare.Observed{}
	for _, c := range children {
		for i := range dtSpec.Children {
			col := &dtSpec.Children[i]
			if col.Type == c.Object.Type {
				byCollection[col.Name] = append(byCollection[col.Name], c)
				break
			}
		}
	}
	for i := range dtSpec.Children {
		col := &dtSpec.Children[i]
		cs := model.SpecOf(specs, col.Type)
		var list model.Children
		for _, c := range byCollection[col.Name] {
			list = append(list, childDefinition(t, specs, cs, col, c.Object, byCollection))
		}
		fields[col.Name] = list
	}
	identity := map[string]model.Value{}
	for _, name := range dtSpec.Identity {
		identity[name] = fields[name]
	}
	return compare.Definition{
		Source: "netbox-import",
		Definition: format.Definition{
			Object:   model.Object{Type: dtSpec.Type, Fields: fields},
			Identity: identity,
			Path:     path,
		},
	}
}

// childDefinition builds a definition's child from a NetBox child: every
// field the spec describes, without the parent field, references by key, and
// nested children.
func childDefinition(t *testing.T, specs []*model.Spec, cs *model.Spec, col *model.Collection, obj model.Object, byCollection map[string][]compare.Observed) model.Object {
	t.Helper()
	fields := map[string]model.Value{}
	for i := range cs.Fields {
		f := &cs.Fields[i]
		if f.Name == col.Parent {
			continue
		}
		v := obj.Fields[f.Name]
		if f.Kind == model.KindReference {
			switch ref := v.(type) {
			case model.Reference:
				if len(ref.Key) == 0 {
					v = model.Reference{Type: ref.Type, Key: childKeyByID(t, byCollection, ref.Type, ref.ID)}
				} else {
					v = model.Reference{Type: ref.Type, Key: ref.Key}
				}
			case model.Null:
			default:
				t.Fatalf("%s.%s: %v isn't a reference or null", cs.Type, f.Name, v)
			}
		}
		fields[f.Name] = v
	}
	for i := range cs.Children {
		nested := &cs.Children[i]
		ns := model.SpecOf(specs, nested.Type)
		var list model.Children
		if v, ok := obj.Fields[nested.Name].(model.Children); ok {
			for _, n := range v {
				list = append(list, nestedDefinition(t, ns, n, byCollection))
			}
		}
		fields[nested.Name] = list
	}
	return model.Object{Type: cs.Type, Fields: fields}
}

// nestedDefinition builds a definition's nested child from a NetBox nested
// child, resolving a reference that NetBox gives by ID alone to its key.
func nestedDefinition(t *testing.T, ns *model.Spec, obj model.Object, byCollection map[string][]compare.Observed) model.Object {
	t.Helper()
	fields := map[string]model.Value{}
	for i := range ns.Fields {
		f := &ns.Fields[i]
		v := obj.Fields[f.Name]
		if f.Kind == model.KindReference {
			switch ref := v.(type) {
			case model.Reference:
				if len(ref.Key) == 0 {
					v = model.Reference{Type: ref.Type, Key: childKeyByID(t, byCollection, ref.Type, ref.ID)}
				} else {
					v = model.Reference{Type: ref.Type, Key: ref.Key}
				}
			case model.Null:
			default:
				t.Fatalf("%s.%s: %v isn't a reference or null", ns.Type, f.Name, v)
			}
		}
		fields[f.Name] = v
	}
	return model.Object{Type: ns.Type, Fields: fields}
}

// childKeyByID returns the key of the device type's child of type typ with
// NetBox ID id, as the collection's key gives it.
func childKeyByID(t *testing.T, byCollection map[string][]compare.Observed, typ string, id int64) map[string]model.Value {
	t.Helper()
	for _, list := range byCollection {
		for _, c := range list {
			if c.Object.Type != typ || c.ID != id {
				continue
			}
			name, ok := c.Object.Fields["name"].(model.String)
			if !ok {
				t.Fatalf("%s #%d has no name", typ, id)
			}
			return map[string]model.Value{"name": name}
		}
	}
	t.Fatalf("no %s #%d among the device type's children", typ, id)
	return nil
}

// manufacturerDefinition builds a definition from a NetBox manufacturer, as
// NetBox's own import made it: every field the spec describes.
func manufacturerDefinition(t *testing.T, specs []*model.Spec, maker compare.Observed) compare.Definition {
	t.Helper()
	s := model.SpecOf(specs, "dcim.manufacturer")
	fields := map[string]model.Value{}
	for i := range s.Fields {
		f := &s.Fields[i]
		fields[f.Name] = maker.Object.Fields[f.Name]
	}
	identity := map[string]model.Value{}
	for _, name := range s.Identity {
		identity[name] = fields[name]
	}
	return compare.Definition{
		Source: "netbox-import",
		Definition: format.Definition{
			Object:   model.Object{Type: s.Type, Fields: fields},
			Identity: identity,
		},
	}
}

// difference is one differing row: its path, and the row as text.
type difference struct {
	path, text string
}

// compareObjects compares a definition built from NetBox's own import with
// the object TrueUp made, and returns the result and its differing rows.
func compareObjects(t *testing.T, specs []*model.Spec, def compare.Definition, observed []compare.Observed) (compare.Result, []difference) {
	t.Helper()
	results, err := compare.Compare(specs, []compare.Definition{def}, observed)
	if err != nil {
		t.Fatalf("compare %s: %v", def.Path, err)
	}
	r := results[0]
	var diffs []difference
	for _, row := range r.Rows {
		// A child only NetBox has is a difference too, though compare
		// doesn't manage it: TrueUp never removes one.
		if !row.Differs {
			continue
		}
		diffs = append(diffs, difference{
			path: row.Path.String(),
			text: fmt.Sprintf("%s: NetBox's import %s, TrueUp %s", row.Path, cellText(row.Cells, 0), cellText(row.Cells, 1)),
		})
	}
	return r, diffs
}

// cellText writes a row's cell for column i, or "unset".
func cellText(cells []model.Value, i int) string {
	if i >= len(cells) || cells[i] == nil {
		return "unset"
	}
	return cells[i].String()
}

// describeResult says why a definition didn't match, as its collisions and
// unresolved references give it.
func describeResult(r compare.Result) string {
	var parts []string
	for _, c := range r.Collisions {
		parts = append(parts, fmt.Sprintf("collides with #%d on %v", c.ID, c.Rule))
	}
	for _, u := range r.Unresolved {
		parts = append(parts, fmt.Sprintf("unresolved %s", u.Field))
	}
	if len(parts) == 0 {
		return "no collisions or unresolved references"
	}
	return strings.Join(parts, "; ")
}
