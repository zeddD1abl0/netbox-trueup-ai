//go:build integration

package dcim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/spectest"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
)

var nb *netboxtest.NetBox

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	ctx, cancel := context.WithTimeoutCause(context.Background(), 25*time.Minute,
		errors.New("NetBox didn't start within 25 minutes"))
	defer cancel()
	var err error
	if nb, err = netboxtest.Start(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "start NetBox:", err)
		if cause := context.Cause(ctx); cause != nil {
			fmt.Fprintln(os.Stderr, "Cause:", cause)
		}
		return 1
	}
	code := m.Run()
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stopCancel()
	if err := nb.Stop(stopCtx); err != nil {
		fmt.Fprintln(os.Stderr, "stop NetBox:", err)
		return 1
	}
	return code
}

// TestLiveSchema checks the specs against the schema of the disposable
// NetBox, and that the snapshot in testdata is that schema, trimmed. `make
// schema` runs it with -update to rewrite the snapshot.
func TestLiveSchema(t *testing.T) {
	schema, err := nb.Schema(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	spectest.Live(t, schema, Specs(), snapshot)
}

// created counts the objects the tests create, to name them apart.
var created atomic.Int64

func unique(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, created.Add(1))
}

// create makes an object through NetBox's REST API and returns the fields of
// NetBox's answer as JSON, or the error, which holds NetBox's reasons.
func create(t *testing.T, path string, body map[string]any) (map[string]json.RawMessage, error) {
	t.Helper()
	var out map[string]json.RawMessage
	err := nb.Post(t.Context(), path, body, &out)
	return out, err
}

func newManufacturer(t *testing.T) int64 {
	t.Helper()
	name := unique("maker")
	out, err := create(t, "/api/dcim/manufacturers/", map[string]any{"name": name, "slug": name})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := json.Unmarshal(out["id"], &id); err != nil {
		t.Fatal(err)
	}
	return id
}

// newDeviceType creates a device type that can have device bays, and
// returns its ID.
func newDeviceType(t *testing.T) int64 {
	t.Helper()
	name := unique("type")
	out, err := create(t, "/api/dcim/device-types/", map[string]any{
		"manufacturer": newManufacturer(t), "model": name, "slug": name, "subdevice_role": "parent",
	})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := json.Unmarshal(out["id"], &id); err != nil {
		t.Fatal(err)
	}
	return id
}

// observe reads a field as NetBox's API gives it, as a value of the field's
// kind: null, or a boolean, number, string or choice, as DecodeAPI reads
// them. It doesn't read references, which the defaults here don't include.
func observe(t *testing.T, f *model.Field, raw json.RawMessage) model.Value {
	t.Helper()
	if bytes.Equal(raw, []byte("null")) {
		if f.Kind == model.KindChoice && f.Blank && !f.Nullable {
			// NetBox's ChoiceField gives the blank choice as null.
			return model.Choice("")
		}
		return model.Null{}
	}
	var v model.Value
	var err error
	switch f.Kind {
	case model.KindBoolean:
		var b bool
		err = json.Unmarshal(raw, &b)
		v = model.Boolean(b)
	case model.KindDecimal:
		var n json.Number
		if err = json.Unmarshal(raw, &n); err == nil {
			v, err = model.ParseDecimal(n.String())
		}
	case model.KindInteger:
		var i int64
		err = json.Unmarshal(raw, &i)
		v = model.Integer(i)
	case model.KindString:
		var s string
		err = json.Unmarshal(raw, &s)
		v = model.String(s)
	case model.KindChoice:
		var c struct{ Value string }
		err = json.Unmarshal(raw, &c)
		v = model.Choice(c.Value)
	default:
		t.Fatalf("%s: can't read a %s", f.Name, f.Kind)
	}
	if err != nil {
		t.Fatalf("%s: read %s: %v", f.Name, raw, err)
	}
	return v
}

// factories create an object of each type with only its required fields,
// for TestDefaults.
var factories = map[string]func(t *testing.T) map[string]any{
	"dcim.manufacturer": func(*testing.T) map[string]any {
		name := unique("defaults")
		return map[string]any{"name": name, "slug": name}
	},
	"dcim.devicetype": func(t *testing.T) map[string]any {
		name := unique("defaults")
		return map[string]any{"manufacturer": newManufacturer(t), "model": name, "slug": name}
	},
	"dcim.consoleporttemplate":       template(nil),
	"dcim.consoleserverporttemplate": template(nil),
	"dcim.powerporttemplate":         template(nil),
	"dcim.poweroutlettemplate":       template(nil),
	"dcim.interfacetemplate":         template(map[string]any{"type": "1000base-t"}),
	"dcim.rearporttemplate":          template(map[string]any{"type": "8p8c"}),
	"dcim.frontporttemplate":         template(map[string]any{"type": "8p8c"}),
	"dcim.modulebaytemplate":         template(nil),
	"dcim.devicebaytemplate":         template(nil),
}

// template is the factory of a component template of a new device type,
// with fields.
func template(fields map[string]any) func(t *testing.T) map[string]any {
	return func(t *testing.T) map[string]any {
		body := map[string]any{"device_type": newDeviceType(t), "name": unique("defaults")}
		maps.Copy(body, fields)
		return body
	}
}

// TestDefaults creates an object of each type the package has a spec of,
// with only its required fields, and checks that NetBox gives every other
// field the default its spec says, which NetBox's schema shows for few
// fields. It compares what NetBox gives without normalizing it, so a blank
// choice where the spec says null is a difference.
func TestDefaults(t *testing.T) {
	t.Parallel()
	for _, spec := range Specs() {
		if spec.Endpoint == "" {
			// A type its parent carries, which TestNestedDefaults checks.
			continue
		}
		factory, ok := factories[spec.Type]
		if !ok {
			t.Errorf("%s: TestDefaults has no way to create one; add it to factories", spec.Type)
			continue
		}
		body := factory(t)
		obj, err := create(t, spec.Endpoint, body)
		if err != nil {
			t.Fatal(err)
		}
		for i := range spec.Fields {
			f := &spec.Fields[i]
			// A template's device type is optional only for a module
			// type's templates.
			if _, set := body[f.Name]; f.Required || f.ReadOnly || set {
				continue
			}
			raw, ok := obj[f.Name]
			if !ok {
				t.Errorf("%s.%s: NetBox's answer hasn't got it", spec.Type, f.Name)
				continue
			}
			if got := observe(t, f, raw); !model.Equal(got, f.Default) {
				t.Errorf("%s.%s: NetBox's default is %s, the spec's %s", spec.Type, f.Name, got, f.Default)
			}
		}
	}
}

// TestNestedDefaults creates a front port template with a mapping that has
// only its required fields, and checks that NetBox gives the mapping's
// other fields the defaults its spec says.
func TestNestedDefaults(t *testing.T) {
	t.Parallel()
	dt := newDeviceType(t)
	rear := createID(t, "/api/dcim/rear-port-templates/", map[string]any{"device_type": dt, "name": unique("rear"), "type": "8p8c"})
	front, err := create(t, "/api/dcim/front-port-templates/", map[string]any{
		"device_type": dt, "name": unique("front"), "type": "8p8c",
		"rear_ports": []any{map[string]any{"position": 1, "rear_port": rear}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var mappings []map[string]json.RawMessage
	if err := json.Unmarshal(front["rear_ports"], &mappings); err != nil || len(mappings) != 1 {
		t.Fatalf("NetBox gives the front port's mappings as %s (%v), want one", front["rear_ports"], err)
	}
	for i := range portTemplateMapping.Fields {
		f := &portTemplateMapping.Fields[i]
		if f.Required || f.ReadOnly {
			continue
		}
		if got := observe(t, f, mappings[0][f.Name]); !model.Equal(got, f.Default) {
			t.Errorf("%s.%s: NetBox's default is %s, the spec's %s", portTemplateMapping.Type, f.Name, got, f.Default)
		}
	}
}

// createID creates an object and returns its ID.
func createID(t *testing.T, endpoint string, body map[string]any) int64 {
	t.Helper()
	out, err := create(t, endpoint, body)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := json.Unmarshal(out["id"], &id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestImportDefaults imports a device type through NetBox's own YAML import,
// with one of each component template it reads, each with no more than
// NetBox needs, and checks that NetBox gives every other field of each the
// default its spec says for the import: ImportDefault, or Default where the
// import gives the REST API's. NetBox's import fills each field a list item
// leaves out from its form's initial value (BulkImportView._save_object in
// netbox/views/generic/bulk_views.py).
func TestImportDefaults(t *testing.T) {
	t.Parallel()
	maker := unique("maker")
	if _, err := create(t, "/api/dcim/manufacturers/", map[string]any{"name": maker, "slug": maker}); err != nil {
		t.Fatal(err)
	}
	name := unique("imported")
	file := "manufacturer: " + maker + "\nmodel: " + name + "\nslug: " + name + "\nu_height: 1\nsubdevice_role: parent\n" + `console-ports:
  - name: c1
console-server-ports:
  - name: s1
power-ports:
  - name: p1
    maximum_draw: 2.0
power-outlets:
  - name: o1
interfaces:
  - name: i1
    type: 1000base-t
module-bays:
  - name: m1
device-bays:
  - name: d1
rear-ports:
  - name: r1
    type: 8p8c
front-ports:
  - name: f1
    type: 8p8c
port-mappings:
  - front_port: f1
    rear_port: r1
`
	if err := nb.Import(t.Context(), "/dcim/device-types/import/", file); err != nil {
		t.Fatal(err)
	}
	var types struct {
		Results []struct {
			ID int64 `json:"id"`
		} `json:"results"`
	}
	if err := nb.Get(t.Context(), "/api/dcim/device-types/", url.Values{"slug": {name}}, &types); err != nil {
		t.Fatal(err)
	}
	if len(types.Results) != 1 {
		t.Fatalf("NetBox has %d device types with the slug %s", len(types.Results), name)
	}
	query := url.Values{"device_type_id": {strconv.FormatInt(types.Results[0].ID, 10)}}
	for _, col := range deviceType.Children {
		spec := model.SpecOf(Specs(), col.Type)
		var list struct {
			Results []map[string]json.RawMessage `json:"results"`
		}
		if err := nb.Get(t.Context(), spec.Endpoint, query, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Results) != 1 {
			t.Errorf("%s: NetBox's import made %d, want 1", col.Name, len(list.Results))
			continue
		}
		obj := list.Results[0]
		for i := range spec.Fields {
			f := &spec.Fields[i]
			switch f.Name {
			case col.Parent, "name", "type", "maximum_draw":
				continue
			}
			want := f.ImportDefault
			if want == nil {
				want = f.Default
			}
			if got := f.Normalize(observe(t, f, obj[f.Name])); !model.Equal(got, f.Normalize(want)) {
				t.Errorf("%s.%s: NetBox's import gives %s, the spec %s", spec.Type, f.Name, got, want)
			}
		}
		// The import reads 2.0 as a whole number, as the format does.
		if col.Name == "power_ports" {
			if got := observe(t, spec.Field("maximum_draw"), obj["maximum_draw"]); !model.Equal(got, model.Integer(2)) {
				t.Errorf("maximum_draw: 2.0 imported as %s, want 2", got)
			}
		}
		// A mapping left at the import's initial values: both positions 1,
		// the spec's import default for the front port's, which the REST
		// API requires, and the REST default for the rear port's.
		if col.Name == "front_ports" {
			var mappings []map[string]json.RawMessage
			if err := json.Unmarshal(obj["rear_ports"], &mappings); err != nil || len(mappings) != 1 {
				t.Fatalf("NetBox's import gives the front port the mappings %s (%v), want one", obj["rear_ports"], err)
			}
			for _, name := range []string{"position", "rear_port_position"} {
				f := portTemplateMapping.Field(name)
				if got := observe(t, f, mappings[0][name]); !model.Equal(got, f.ImportedDefault()) {
					t.Errorf("%s.%s: NetBox's import gives %s, the spec %s", portTemplateMapping.Type, name, got, f.ImportedDefault())
				}
			}
		}
	}
}

// TestMappingPositionsAgainstNetBox checks that a mapping's front port
// position is bounded as its spec says by NetBox's import, which runs the
// model's checks, but not by NetBox's REST API, which runs none of a
// mapping's: so the spec's bounds cite TighterBounds.
func TestMappingPositionsAgainstNetBox(t *testing.T) {
	t.Parallel()
	f := portTemplateMapping.Field("position")
	// The REST API takes any.
	dt := newDeviceType(t)
	rear := createID(t, "/api/dcim/rear-port-templates/", map[string]any{"device_type": dt, "name": unique("rear"), "type": "8p8c"})
	for i, position := range []int64{0, 1025} {
		_, err := create(t, "/api/dcim/front-port-templates/", map[string]any{
			"device_type": dt, "name": unique("front"), "type": "8p8c",
			"rear_ports": []any{map[string]any{"position": position, "rear_port": rear, "rear_port_position": i + 1}},
		})
		if err != nil || f.Validate(model.Integer(position)) == nil {
			t.Errorf("position %d: NetBox's API says %v, Validate %v; want the API to take it, and Validate to refuse it", position, err, f.Validate(model.Integer(position)))
		}
	}
	// NetBox's import takes what Validate does.
	maker := unique("maker")
	if _, err := create(t, "/api/dcim/manufacturers/", map[string]any{"name": maker, "slug": maker}); err != nil {
		t.Fatal(err)
	}
	for _, position := range []int64{0, 1, 1024, 1025} {
		name := unique("mapped")
		file := "manufacturer: " + maker + "\nmodel: " + name + "\nslug: " + name + "\nu_height: 1\n" + `rear-ports:
  - name: r1
    type: 8p8c
front-ports:
  - name: f1
    type: 8p8c
port-mappings:
  - front_port: f1
    front_port_position: ` + strconv.FormatInt(position, 10) + `
    rear_port: r1
    rear_port_position: 1
`
		nbErr := nb.Import(t.Context(), "/dcim/device-types/import/", file)
		if err := f.Validate(model.Integer(position)); (nbErr == nil) != (err == nil) {
			t.Errorf("position %d: NetBox's import says %v, Validate %v", position, nbErr, err)
		}
	}
}

// TestNormalizationAgainstNetBox writes values that the specs say NetBox
// changes, and checks that NetBox reads them back as Normalize does.
func TestNormalizationAgainstNetBox(t *testing.T) {
	t.Parallel()
	maker := newManufacturer(t)
	name := unique("normal")
	twoAndAHalf, err := model.ParseDecimal("2.50")
	if err != nil {
		t.Fatal(err)
	}
	written := map[string]model.Value{
		// Python's str.strip removes U+001C to U+001F, which Go's
		// unicode.IsSpace doesn't count as white space.
		"model":          model.String("\x1c\u00a0 " + name + " \t\x1f"),
		"description":    model.String("  padded \u3000"),
		"part_number":    model.String("\u2029"),
		"airflow":        model.Choice(""),
		"weight_unit":    model.Choice(""),
		"subdevice_role": model.Choice(""),
		"cooling_method": model.Choice(""),
		"u_height":       twoAndAHalf,
	}
	body := map[string]any{"manufacturer": maker, "slug": name}
	for field, v := range written {
		switch v := v.(type) {
		case model.String:
			body[field] = string(v)
		case model.Choice:
			body[field] = string(v)
		case model.Decimal:
			body[field] = json.Number(v.String())
		}
	}
	out, err := create(t, "/api/dcim/device-types/", body)
	if err != nil {
		t.Fatal(err)
	}
	for field, v := range written {
		f := deviceType.Field(field)
		got := observe(t, f, out[field])
		if want := f.Normalize(v); !model.Equal(want, got) {
			t.Errorf("%s: wrote %s, NetBox gives %s, Normalize %s", field, v, got, want)
		}
	}
}

// TestValidationAgainstNetBox writes values to NetBox and checks that it
// accepts those Validate accepts and refuses the others.
func TestValidationAgainstNetBox(t *testing.T) {
	t.Parallel()
	maker := newManufacturer(t)
	tests := []struct {
		field string
		json  any
		value model.Value
	}{
		{"u_height", 0.5, model.NewDecimal(5, 1)},
		{"u_height", 0, model.NewDecimal(0, 0)},
		{"u_height", 999.5, model.NewDecimal(9995, 1)},
		{"u_height", 1.25, model.NewDecimal(125, 2)},
		{"u_height", 1.1, model.NewDecimal(11, 1)},
		{"u_height", -1, model.NewDecimal(-1, 0)},
		{"u_height", 1000, model.NewDecimal(1000, 0)},
		{"weight", 999999.99, model.NewDecimal(99999999, 2)},
		{"weight", 1000000, model.NewDecimal(1000000, 0)},
		{"weight", 12.345, model.NewDecimal(12345, 3)},
		{"weight", 0, model.NewDecimal(0, 0)},
		{"weight", -5, model.NewDecimal(-5, 0)},
		{"part_number", strings.Repeat("p", 50), model.String(strings.Repeat("p", 50))},
		{"part_number", strings.Repeat("p", 51), model.String(strings.Repeat("p", 51))},
		{"part_number", strings.Repeat("ä", 50), model.String(strings.Repeat("ä", 50))},
		{"airflow", "passive", model.Choice("passive")},
		{"airflow", "sideways", model.Choice("sideways")},
		{"cooling_method", "immersion", model.Choice("immersion")},
		{"subdevice_role", "child", model.Choice("child")},
		{"weight_unit", "st", model.Choice("st")},
	}
	for _, tt := range tests {
		name := unique("valid")
		body := map[string]any{"manufacturer": maker, "model": name, "slug": name, tt.field: tt.json}
		if tt.field == "subdevice_role" {
			body["u_height"] = 0 // a child device type is 0U
		}
		if tt.field == "weight" {
			body["weight_unit"] = "kg" // a weight needs a unit
		}
		_, nbErr := create(t, "/api/dcim/device-types/", body)
		f := deviceType.Field(tt.field)
		err := f.Validate(f.Normalize(tt.value))
		if (nbErr == nil) != (err == nil) {
			t.Errorf("%s = %v: NetBox says %v, Validate %v", tt.field, tt.json, nbErr, err)
		}
	}
	// Component templates' bounds and choices.
	dt := newDeviceType(t)
	for _, tt := range []struct {
		endpoint string
		field    string
		json     any
		value    model.Value
	}{
		{"/api/dcim/power-port-templates/", "maximum_draw", 1, model.Integer(1)},
		{"/api/dcim/power-port-templates/", "maximum_draw", 0, model.Integer(0)},
		{"/api/dcim/power-port-templates/", "allocated_draw", 2147483647, model.Integer(2147483647)},
		{"/api/dcim/power-port-templates/", "allocated_draw", 2147483648, model.Integer(2147483648)},
		{"/api/dcim/interface-templates/", "channels", 1024, model.Integer(1024)},
		{"/api/dcim/interface-templates/", "channels", 1025, model.Integer(1025)},
		{"/api/dcim/interface-templates/", "poe_mode", "pd", model.Choice("pd")},
		{"/api/dcim/interface-templates/", "poe_mode", "pse+", model.Choice("pse+")},
		{"/api/dcim/console-port-templates/", "type", "", model.Choice("")},
		{"/api/dcim/console-port-templates/", "type", "rs-232", model.Choice("rs-232")},
		{"/api/dcim/module-bay-templates/", "position", strings.Repeat("p", 30), model.String(strings.Repeat("p", 30))},
		{"/api/dcim/module-bay-templates/", "position", strings.Repeat("p", 31), model.String(strings.Repeat("p", 31))},
		{"/api/dcim/power-outlet-templates/", "color", "ff00ff", model.String("ff00ff")},
		{"/api/dcim/power-outlet-templates/", "color", "FF00FF", model.String("FF00FF")},
		{"/api/dcim/rear-port-templates/", "positions", 1024, model.Integer(1024)},
		{"/api/dcim/rear-port-templates/", "positions", 1025, model.Integer(1025)},
		{"/api/dcim/front-port-templates/", "positions", 0, model.Integer(0)},
		{"/api/dcim/front-port-templates/", "color", "00ff00", model.String("00ff00")},
		{"/api/dcim/front-port-templates/", "color", "00FF00", model.String("00FF00")},
		{"/api/dcim/rear-port-templates/", "type", "mpo", model.Choice("mpo")},
		{"/api/dcim/rear-port-templates/", "type", "mpo-16", model.Choice("mpo-16")},
	} {
		body := map[string]any{"device_type": dt, "name": unique("valid"), tt.field: tt.json}
		switch tt.endpoint {
		case "/api/dcim/interface-templates/":
			body["type"] = "1000base-t"
		case "/api/dcim/rear-port-templates/", "/api/dcim/front-port-templates/":
			if tt.field != "type" {
				body["type"] = "8p8c"
			}
		}
		_, nbErr := create(t, tt.endpoint, body)
		var spec *model.Spec
		for _, s := range Specs() {
			if s.Endpoint == tt.endpoint {
				spec = s
			}
		}
		f := spec.Field(tt.field)
		err := f.Validate(f.Normalize(tt.value))
		if (nbErr == nil) != (err == nil) {
			t.Errorf("%s %s = %v: NetBox says %v, Validate %v", spec.Type, tt.field, tt.json, nbErr, err)
		}
	}
	for _, slug := range []string{"Upper_and-lower-1", "has space", "dotted.slug", "ünï"} {
		_, nbErr := create(t, "/api/dcim/device-types/", map[string]any{"manufacturer": maker, "model": unique("slug"), "slug": slug})
		err := deviceType.Field("slug").Validate(model.String(slug))
		if (nbErr == nil) != (err == nil) {
			t.Errorf("slug %q: NetBox says %v, Validate %v", slug, nbErr, err)
		}
	}
}

// TestEncodeAPIAgainstNetBox creates an object of each type from what
// EncodeAPI writes, with every field that can be written, most of them not
// their defaults, and checks that NetBox gives back each value written, as
// DecodeAPI reads it: what a plan sends is what NetBox stores.
func TestEncodeAPIAgainstNetBox(t *testing.T) {
	t.Parallel()
	specs := Specs()
	maker, dt := newManufacturer(t), newDeviceType(t)
	text := "a <b> & \"c\" é ✓"
	decimal := func(s string) model.Value {
		d, err := model.ParseDecimal(s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	endOfLife, err := model.ParseDate("2031-12-31")
	if err != nil {
		t.Fatal(err)
	}
	ref := func(typ string, id int64) model.Value { return model.Reference{Type: typ, ID: id} }
	// An interface template for another to bridge to.
	bridge := createID(t, "/api/dcim/interface-templates/", map[string]any{"device_type": dt, "name": unique("bridge"), "type": "1000base-t"})
	// The IDs of what the loop creates, for later types to refer to.
	made := map[string]int64{}
	template := func(fields map[string]model.Value) map[string]model.Value {
		out := map[string]model.Value{
			"device_type": ref("dcim.devicetype", dt), "name": model.String(unique("encoded")),
			"label": model.String("Label <1>"), "description": model.String(text),
		}
		maps.Copy(out, fields)
		return out
	}
	values := func(typ string) map[string]model.Value {
		name := unique("encoded")
		switch typ {
		case "dcim.manufacturer":
			return map[string]model.Value{
				"name": model.String(name), "slug": model.String(name), "description": model.String(text), "comments": model.String("**md** & <x>\nline 2"),
			}
		case "dcim.devicetype":
			return map[string]model.Value{
				"manufacturer": ref("dcim.manufacturer", maker), "model": model.String(name), "slug": model.String(name),
				"part_number": model.String("PN-<&>"), "u_height": decimal("2.5"), "exclude_from_utilization": model.Boolean(true),
				"is_full_depth": model.Boolean(false), "subdevice_role": model.Choice("parent"), "airflow": model.Choice("rear-to-front"),
				"cooling_method": model.Choice("liquid"), "weight": decimal("12.34"), "weight_unit": model.Choice("lb"),
				"end_of_life": endOfLife, "description": model.String(text), "comments": model.String("**md** & <x>\nline 2"),
			}
		case "dcim.consoleporttemplate", "dcim.consoleserverporttemplate":
			return template(map[string]model.Value{"type": model.Choice("rj-45")})
		case "dcim.powerporttemplate":
			return template(map[string]model.Value{
				"type": model.Choice("iec-60320-c14"), "maximum_draw": model.Integer(500), "allocated_draw": model.Integer(250),
			})
		case "dcim.poweroutlettemplate":
			return template(map[string]model.Value{
				"type": model.Choice("iec-60320-c13"), "color": model.String("aa1409"),
				"power_port": ref("dcim.powerporttemplate", made["dcim.powerporttemplate"]), "feed_leg": model.Choice("B"),
			})
		case "dcim.interfacetemplate":
			return template(map[string]model.Value{
				"type": model.Choice("1000base-t"), "enabled": model.Boolean(false), "mgmt_only": model.Boolean(true),
				"bridge": ref("dcim.interfacetemplate", bridge), "poe_mode": model.Choice("pse"), "poe_type": model.Choice("type1-ieee802.3af"),
			})
		case "dcim.rearporttemplate":
			return template(map[string]model.Value{"type": model.Choice("lc"), "color": model.String("00ff00"), "positions": model.Integer(4)})
		case "dcim.frontporttemplate":
			rear := ref("dcim.rearporttemplate", made["dcim.rearporttemplate"])
			mapping := func(position, rearPosition int64) model.Object {
				return model.Object{Type: "dcim.porttemplatemapping", Fields: map[string]model.Value{
					"position": model.Integer(position), "rear_port": rear, "rear_port_position": model.Integer(rearPosition),
				}}
			}
			return template(map[string]model.Value{
				"type": model.Choice("lc"), "positions": model.Integer(2), "rear_ports": model.Children{mapping(1, 3), mapping(2, 4)},
			})
		case "dcim.modulebaytemplate":
			return template(map[string]model.Value{"position": model.String("slot <2>"), "enabled": model.Boolean(false)})
		case "dcim.devicebaytemplate":
			return template(map[string]model.Value{"enabled": model.Boolean(false)})
		}
		return nil
	}
	for _, spec := range specs {
		if spec.Endpoint == "" {
			// Its parent carries it, as the front port template carries
			// its mappings.
			continue
		}
		fields := values(spec.Type)
		if fields == nil {
			t.Errorf("%s: TestEncodeAPIAgainstNetBox has no values for it; add them", spec.Type)
			continue
		}
		// Every other field that can be written, as its default.
		for i := range spec.Fields {
			f := &spec.Fields[i]
			if _, set := fields[f.Name]; !set && !f.ReadOnly && !f.Required && f.Default != nil {
				fields[f.Name] = f.Default
			}
		}
		body, err := spec.EncodeAPI(specs, fields, nil)
		if err != nil {
			t.Fatalf("%s: %v", spec.Type, err)
		}
		var answer json.RawMessage
		if err := nb.Post(t.Context(), spec.Endpoint, body, &answer); err != nil {
			t.Fatalf("%s: NetBox refuses %s: %v", spec.Type, body, err)
		}
		id, got, err := spec.DecodeAPI(specs, answer)
		if err != nil {
			t.Fatal(err)
		}
		made[spec.Type] = id
		for name, want := range fields {
			if f := spec.Field(name); f != nil {
				if !sameEncoded(f, want, got.Fields[name]) {
					t.Errorf("%s.%s: wrote %s, NetBox gives %s", spec.Type, name, want, got.Fields[name])
				}
				continue
			}
			// A nested collection: its children in order, each field
			// alike.
			wantKids, _ := want.(model.Children)
			gotKids, _ := got.Fields[name].(model.Children)
			if len(wantKids) != len(gotKids) {
				t.Errorf("%s.%s: wrote %d, NetBox gives %d", spec.Type, name, len(wantKids), len(gotKids))
				continue
			}
			for i, kid := range wantKids {
				kidSpec := model.SpecOf(specs, kid.Type)
				for field, v := range kid.Fields {
					if !sameEncoded(kidSpec.Field(field), v, gotKids[i].Fields[field]) {
						t.Errorf("%s.%s[%d].%s: wrote %s, NetBox gives %s", spec.Type, name, i, field, v, gotKids[i].Fields[field])
					}
				}
			}
		}
	}
}

// sameEncoded says whether NetBox gives back a value written: the same
// object for a reference, by its ID, and the same value, normalized, for
// the rest.
func sameEncoded(f *model.Field, written, got model.Value) bool {
	if r, ok := written.(model.Reference); ok {
		g, ok := got.(model.Reference)
		return ok && g.Type == r.Type && g.ID == r.ID
	}
	return model.Equal(f.Normalize(written), f.Normalize(got))
}
