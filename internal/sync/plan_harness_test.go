package sync_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"testing"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/format"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// world is what a plan is made from: definitions, the links and requests
// of a NetBox, and the NetBox, a fake that applies plans as NetBox's API
// would.
type world struct {
	specs []*model.Spec
	defs  []compare.Definition
	// follows are what a link following each definition follows.
	follows []store.Follows
	links   []store.Link
	nb      *fakeNetBox
}

func newWorld() *world {
	specs := dcim.Specs()
	return &world{specs: specs, nb: newFakeNetBox(specs)}
}

// define adds a definition, followed as a file's, or as a derived one's,
// by its identity, where it has no path.
func (w *world) define(d compare.Definition) store.Follows {
	f := store.Follows{Source: d.Source, Path: d.Path}
	if d.Path == "" {
		identity, err := compare.Identity(w.specs, d.Object.Type, d.Identity)
		if err != nil {
			panic(err)
		}
		raw, err := json.Marshal(identity)
		if err != nil {
			panic(err)
		}
		f.Identity = string(raw)
	}
	w.defs = append(w.defs, d)
	w.follows = append(w.follows, f)
	return f
}

// link adds a link to NetBox object id that follows f, or a request where
// id is 0.
func (w *world) link(f store.Follows, typ string, identity map[string]model.Value, id int64) {
	normalized, err := compare.Identity(w.specs, typ, identity)
	if err != nil {
		panic(err)
	}
	raw, err := json.Marshal(normalized)
	if err != nil {
		panic(err)
	}
	l := store.Link{
		ID: int64(len(w.links) + 1), NetBoxURL: "https://netbox.example.com", ObjectType: typ, NetBoxID: id, Follows: f, Object: string(raw),
	}
	w.links = append(w.links, l)
}

// input compares the definitions with the fake NetBox, as each link claims
// its object by the definition it follows, and gives the planner's input.
func (w *world) input(t *testing.T) sync.PlanInput {
	t.Helper()
	defs := slices.Clone(w.defs)
	groups, err := compare.Group(w.specs, defs)
	if err != nil {
		t.Fatal(err)
	}
	claimedBy := map[int][]store.Link{}
	for g, of := range groups {
		for _, i := range of {
			for _, l := range w.links {
				if l.ObjectType == defs[i].Object.Type && l.Follows == w.follows[i] {
					claimedBy[g] = append(claimedBy[g], l)
				}
			}
		}
		if len(claimedBy[g]) != 1 {
			continue
		}
		l := claimedBy[g][0]
		for _, i := range of {
			defs[i].Claimed, defs[i].Linked = true, l.NetBoxID
			defs[i].Primary = w.follows[i] == l.Follows
		}
	}
	results, err := compare.Compare(w.specs, defs, w.nb.observed())
	if err != nil {
		t.Fatal(err)
	}
	objects, err := compare.Objects(w.specs, results)
	if err != nil {
		t.Fatal(err)
	}
	in := sync.PlanInput{Specs: w.specs, Links: w.links, Observed: w.nb.observed(), ETags: maps.Clone(w.nb.etags)}
	for _, o := range objects {
		s := sync.Subject{Object: o}
		for _, i := range o.Results {
			s.Results = append(s.Results, results[i])
			s.Follows = append(s.Follows, w.follows[i])
		}
		// The group of its first definition.
		for g, of := range groups {
			if slices.Contains(of, o.Results[0]) {
				s.Links = claimedBy[g]
			}
		}
		switch {
		case len(s.Links) > 1:
			s.Object.Outcome = compare.Conflict
		case len(s.Links) == 1 && s.Links[0].Requested() && o.Outcome != compare.Conflict && o.Outcome != compare.Missing:
			s.Object.Outcome = compare.Requested
		}
		in.Subjects = append(in.Subjects, s)
	}
	return in
}

// plan compares and plans.
func (w *world) plan(t *testing.T) sync.PlanResult {
	t.Helper()
	p, err := sync.Plan(w.input(t))
	if err != nil {
		t.Fatal(err)
	}
	checkOrder(t, p)
	return p
}

// apply applies a plan to the fake NetBox, as the executor will, and
// records the links its operations add.
func (w *world) apply(t *testing.T, p sync.PlanResult) {
	t.Helper()
	ids, err := w.nb.apply(p)
	if err != nil {
		t.Fatalf("applying the plan: %v\n%s", err, opsText(p))
	}
	for k, op := range p.Operations {
		switch {
		case op.Kind == sync.OpLink:
			w.setLink(t, op.LinkID, op.NetBoxID)
		case op.Kind == sync.OpCreate && op.Path == nil && op.LinkID != 0:
			w.setLink(t, op.LinkID, ids[k+1])
		case op.Kind == sync.OpCreate && op.NewLink != nil:
			o := p.Objects[op.Object]
			w.link(*op.NewLink, o.Type, o.Identity, ids[k+1])
		}
	}
}

func (w *world) setLink(t *testing.T, id, netboxID int64) {
	t.Helper()
	for k := range w.links {
		if w.links[k].ID == id {
			if !w.links[k].Requested() {
				t.Fatalf("operation links #%d, which isn't a request", id)
			}
			w.links[k].NetBoxID = netboxID
			return
		}
	}
	t.Fatalf("operation links #%d, which isn't a link", id)
}

// settled applies a plan, then checks that planning again plans nothing:
// that NetBox holds what each object planned defines.
func (w *world) settled(t *testing.T, p sync.PlanResult) {
	t.Helper()
	w.apply(t, p)
	again := w.plan(t)
	if len(again.Operations) > 0 {
		t.Errorf("planning again plans:\n%s", opsText(again))
	}
	for _, o := range again.Objects {
		before := slices.IndexFunc(p.Objects, func(b sync.Planned) bool { return b.Type == o.Type && equalIdentity(b.Identity, o.Identity) })
		if before >= 0 && p.Objects[before].Action != sync.PlanBlocked && p.Objects[before].Action != o.Action &&
			o.Action != sync.PlanInStep {
			t.Errorf("%s was %s, and is %s once applied", o.Type, p.Objects[before].Action, o.Action)
		}
	}
}

func equalIdentity(a, b map[string]model.Value) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !model.Equal(v, b[k]) {
			return false
		}
	}
	return true
}

// checkOrder checks the properties every plan has: each placeholder and
// etag_from names an earlier operation, which creates, or updates the same
// object; and each template's create comes after its parent's.
func checkOrder(t *testing.T, p sync.PlanResult) {
	t.Helper()
	for k, op := range p.Operations {
		seq := k + 1
		for _, n := range placeholders(op.Body) {
			if n < 1 || n >= seq || p.Operations[n-1].Kind != sync.OpCreate {
				t.Errorf("operation %d holds a placeholder for operation %d, which isn't an earlier create", seq, n)
			}
		}
		if op.ETagFrom != 0 {
			if op.ETagFrom >= seq || p.Operations[op.ETagFrom-1].NetBoxID != op.NetBoxID || p.Operations[op.ETagFrom-1].Type != op.Type {
				t.Errorf("operation %d takes its ETag from operation %d, which isn't an earlier update of it", seq, op.ETagFrom)
			}
		}
		if (op.Kind == sync.OpUpdate || op.Kind == sync.OpLink) && op.ETag == "" && op.ETagFrom == 0 {
			t.Errorf("operation %d, %s, has no ETag", seq, op.Kind)
		}
		if op.Kind != sync.OpLink && !json.Valid(op.Body) {
			t.Errorf("operation %d's body isn't JSON: %s", seq, op.Body)
		}
		if p.Objects[op.Object].Operations == nil || !slices.Contains(p.Objects[op.Object].Operations, k) {
			t.Errorf("operation %d isn't one of its object's", seq)
		}
	}
}

// placeholders are the operation numbers a body's placeholders name.
func placeholders(body json.RawMessage) []int {
	var out []int
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if n, ok := v[sync.PlaceholderKey]; ok && len(v) == 1 {
				f, _ := n.(json.Number)
				i, _ := strconv.Atoi(string(f))
				out = append(out, i)
				return
			}
			for _, k := range slices.Sorted(maps.Keys(v)) {
				walk(v[k])
			}
		case []any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	if len(body) > 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		var v any
		if dec.Decode(&v) == nil {
			walk(v)
		}
	}
	return out
}

// opsText writes a plan's operations, one a line.
func opsText(p sync.PlanResult) string {
	var b bytes.Buffer
	for k, op := range p.Operations {
		fmt.Fprintf(&b, "%d %s %s %s", k+1, op.Kind, op.Type, op.Path)
		if op.NetBoxID != 0 {
			fmt.Fprintf(&b, " #%d", op.NetBoxID)
		}
		if op.ETagFrom != 0 {
			fmt.Fprintf(&b, " etag_from=%d", op.ETagFrom)
		}
		if op.LinkID != 0 {
			fmt.Fprintf(&b, " link=%d", op.LinkID)
		}
		if op.NewLink != nil {
			fmt.Fprintf(&b, " new_link=%s", op.NewLink.Source)
		}
		if op.Body != nil {
			fmt.Fprintf(&b, " %s", op.Body)
		}
		b.WriteByte('\n')
	}
	for _, o := range p.Objects {
		fmt.Fprintf(&b, "object %s %v: %s", o.Type, o.Identity, o.Action)
		for _, r := range o.Reasons {
			fmt.Fprintf(&b, " [%s %s: %s]", r.Kind, r.Path, r.Message)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// fakeNetBox holds objects as NetBox's API gives them, and applies plans
// as NetBox would: refusing a stale ETag, a name taken, a mapping's rear
// position taken, even by the port being written (finding 1), and positions
// below the mappings stored (finding 2).
type fakeNetBox struct {
	specs   []*model.Spec
	objects map[sync.NetBoxObject]model.Object
	order   []sync.NetBoxObject
	etags   map[sync.NetBoxObject]string
	next    int64
	writes  int
}

func newFakeNetBox(specs []*model.Spec) *fakeNetBox {
	return &fakeNetBox{specs: specs, objects: map[sync.NetBoxObject]model.Object{}, etags: map[sync.NetBoxObject]string{}, next: 1000}
}

// add adds an object NetBox holds.
func (nb *fakeNetBox) add(o compare.Observed) {
	k := sync.NetBoxObject{Type: o.Object.Type, ID: o.ID}
	if _, ok := nb.objects[k]; !ok {
		nb.order = append(nb.order, k)
	}
	nb.objects[k] = o.Object
	nb.writes++
	nb.etags[k] = fmt.Sprintf(`W/"%d"`, nb.writes)
}

func (nb *fakeNetBox) observed() []compare.Observed {
	out := make([]compare.Observed, len(nb.order))
	for i, k := range nb.order {
		out[i] = compare.Observed{ID: k.ID, Object: nb.objects[k]}
	}
	return out
}

// apply applies a plan's operations in order, stopping at the first NetBox
// would refuse, and returns the IDs its creates gave, by operation number.
func (nb *fakeNetBox) apply(p sync.PlanResult) (map[int]int64, error) {
	ids := map[int]int64{}
	etagAfter := map[int]string{}
	for k, op := range p.Operations {
		seq := k + 1
		s := model.SpecOf(nb.specs, op.Type)
		if s == nil {
			return nil, fmt.Errorf("operation %d: no spec of %s", seq, op.Type)
		}
		switch op.Kind {
		case sync.OpLink:
			if nb.etags[sync.NetBoxObject{Type: op.Type, ID: op.NetBoxID}] != op.ETag {
				return nil, fmt.Errorf("operation %d: link of a stale object", seq)
			}
		case sync.OpCreate:
			body, err := replacePlaceholders(op.Body, ids)
			if err != nil {
				return nil, fmt.Errorf("operation %d: %w", seq, err)
			}
			fields := defaults(s)
			nested, err := nb.decode(s, body, fields)
			if err != nil {
				return nil, fmt.Errorf("operation %d: %w", seq, err)
			}
			nb.next++
			if err := nb.check(s, nb.next, fields, nil, nested); err != nil {
				return nil, fmt.Errorf("operation %d: %w", seq, err)
			}
			ids[seq] = nb.next
			nb.add(compare.Observed{ID: nb.next, Object: model.Object{Type: s.Type, Fields: fields}})
		case sync.OpUpdate:
			key := sync.NetBoxObject{Type: op.Type, ID: op.NetBoxID}
			old, ok := nb.objects[key]
			if !ok {
				return nil, fmt.Errorf("operation %d: NetBox hasn't got %s #%d", seq, op.Type, op.NetBoxID)
			}
			etag := op.ETag
			if op.ETagFrom != 0 {
				etag = etagAfter[op.ETagFrom]
			}
			if nb.etags[key] != etag {
				return nil, fmt.Errorf("operation %d: 412, the ETag %s isn't %s", seq, etag, nb.etags[key])
			}
			body, err := replacePlaceholders(op.Body, ids)
			if err != nil {
				return nil, fmt.Errorf("operation %d: %w", seq, err)
			}
			fields := maps.Clone(old.Fields)
			nested, err := nb.decode(s, body, fields)
			if err != nil {
				return nil, fmt.Errorf("operation %d: %w", seq, err)
			}
			if err := nb.check(s, op.NetBoxID, fields, old.Fields, nested); err != nil {
				return nil, fmt.Errorf("operation %d: %w", seq, err)
			}
			nb.add(compare.Observed{ID: op.NetBoxID, Object: model.Object{Type: s.Type, Fields: fields}})
			etagAfter[seq] = nb.etags[key]
		}
	}
	return ids, nil
}

// defaults are a new object's fields: each field's default, and each
// nested collection empty.
func defaults(s *model.Spec) map[string]model.Value {
	fields := map[string]model.Value{}
	for _, f := range s.Fields {
		if f.Default != nil {
			fields[f.Name] = f.Default
		}
	}
	for _, col := range s.Children {
		if col.Nested {
			fields[col.Name] = model.Children{}
		}
	}
	return fields
}

// check refuses what NetBox would of an object written: a name its
// uniqueness rules hold taken, and of a front port, mappings whose rear
// position is stored already (finding 1) or given twice, and positions
// fewer than the mappings stored (finding 2). Like NetBox 4.7.2's API, it
// takes a mapping beyond its rear port's positions: reconcile_port_mappings
// creates mappings without PortMappingBase.clean, which its UI and import
// run.
func (nb *fakeNetBox) check(s *model.Spec, id int64, fields, old map[string]model.Value, nested bool) error {
	for _, u := range s.Unique {
		for _, k := range nb.order {
			if k.Type != s.Type || k.ID == id {
				continue
			}
			other := nb.objects[k].Fields
			// Nulls are distinct, as PostgreSQL has them.
			same := true
			for _, name := range u.Fields {
				if fields[name] == nil || fields[name].Kind() == model.KindNull || !model.Equal(fields[name], other[name]) {
					same = false
				}
			}
			if same {
				return fmt.Errorf("400: %s %v must make a unique set", s.Type, u.Fields)
			}
		}
	}
	switch s.Type {
	case "dcim.frontporttemplate":
		mappings, _ := fields["rear_ports"].(model.Children)
		oldMappings, _ := old["rear_ports"].(model.Children)
		if old != nil {
			if positions, ok := fields["positions"].(model.Integer); ok && int(positions) < len(oldMappings) && !model.Equal(positions, old["positions"]) {
				return fmt.Errorf("400: positions %d below the %d mappings stored", positions, len(oldMappings))
			}
		}
		if !nested {
			return nil
		}
		seen := map[string]bool{}
		for _, m := range mappings {
			k := pairKey(m.Fields)
			if seen[k] {
				return errors.New("500: a mapping's rear position twice in one set")
			}
			seen[k] = true
			if nb.stored(k) {
				return fmt.Errorf("400: rear_port, rear_port_position %s must make a unique set", k)
			}
		}
	case "dcim.rearporttemplate":
		if old == nil {
			return nil
		}
		positions, _ := fields["positions"].(model.Integer)
		if n := nb.mappedTo(id); n > int(positions) && !model.Equal(positions, old["positions"]) {
			return fmt.Errorf("400: positions %d below the %d mapped front ports", positions, n)
		}
	}
	return nil
}

func pairKey(m map[string]model.Value) string {
	ref, _ := m["rear_port"].(model.Reference)
	return fmt.Sprintf("%d:%s", ref.ID, m["rear_port_position"])
}

// stored reports whether a front port stores a mapping of the pair.
func (nb *fakeNetBox) stored(pair string) bool {
	for _, k := range nb.order {
		if k.Type != "dcim.frontporttemplate" {
			continue
		}
		mappings, _ := nb.objects[k].Fields["rear_ports"].(model.Children)
		for _, m := range mappings {
			if pairKey(m.Fields) == pair {
				return true
			}
		}
	}
	return false
}

// mappedTo counts the mappings stored to a rear port.
func (nb *fakeNetBox) mappedTo(id int64) int {
	n := 0
	for _, k := range nb.order {
		if k.Type != "dcim.frontporttemplate" {
			continue
		}
		mappings, _ := nb.objects[k].Fields["rear_ports"].(model.Children)
		for _, m := range mappings {
			if ref, _ := m.Fields["rear_port"].(model.Reference); ref.ID == id {
				n++
			}
		}
	}
	return n
}

// replacePlaceholders replaces each placeholder with the ID its create
// gave, and refuses one no create before it has.
func replacePlaceholders(body json.RawMessage, ids map[int]int64) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var failed error
	var walk func(v any) any
	walk = func(v any) any {
		switch v := v.(type) {
		case map[string]any:
			if n, ok := v[sync.PlaceholderKey]; ok && len(v) == 1 {
				num, _ := n.(json.Number)
				i, _ := strconv.Atoi(string(num))
				id, ok := ids[i]
				if !ok {
					failed = fmt.Errorf("400: a placeholder for operation %d, which created nothing before", i)
				}
				return json.Number(strconv.FormatInt(id, 10))
			}
			for k, e := range v {
				v[k] = walk(e)
			}
		case []any:
			for i, e := range v {
				v[i] = walk(e)
			}
		}
		return v
	}
	v = walk(v)
	if failed != nil {
		return nil, failed
	}
	return json.Marshal(v)
}

// decode reads a body into fields, as NetBox's serializer would, and says
// whether it held a nested collection, which replaces the whole set.
func (nb *fakeNetBox) decode(s *model.Spec, body json.RawMessage, fields map[string]model.Value) (bool, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return false, err
	}
	nested := false
	for _, name := range slices.Sorted(maps.Keys(raw)) {
		if col := s.Collection(name); col != nil && col.Nested {
			var items []json.RawMessage
			if err := json.Unmarshal(raw[name], &items); err != nil {
				return false, fmt.Errorf("%s: %w", name, err)
			}
			cs := model.SpecOf(nb.specs, col.Type)
			children := model.Children{}
			for _, item := range items {
				child := defaults(cs)
				if _, err := nb.decode(cs, item, child); err != nil {
					return false, fmt.Errorf("%s: %w", name, err)
				}
				children = append(children, model.Object{Type: cs.Type, Fields: child})
			}
			fields[name] = children
			nested = true
			continue
		}
		f := s.Field(name)
		if f == nil || f.ReadOnly {
			return false, fmt.Errorf("400: %s isn't a field NetBox takes", name)
		}
		v, err := nb.value(f, raw[name])
		if err != nil {
			return false, fmt.Errorf("400: %s: %w", name, err)
		}
		fields[name] = v
	}
	return nested, nil
}

// value reads one value as NetBox's serializer would, and gives it as
// NetBox's API would give it back.
func (nb *fakeNetBox) value(f *model.Field, raw json.RawMessage) (model.Value, error) {
	if string(raw) == "null" {
		switch {
		case f.Nullable:
			return model.Null{}, nil
		case f.Kind == model.KindChoice && f.Blank:
			return model.Choice(""), nil
		}
		return nil, errors.New("can't be null")
	}
	var err error
	switch f.Kind {
	case model.KindString:
		var s string
		err = json.Unmarshal(raw, &s)
		return model.String(model.StripSpace(s)), err
	case model.KindInteger:
		var i int64
		err = json.Unmarshal(raw, &i)
		return model.Integer(i), err
	case model.KindBoolean:
		var b bool
		err = json.Unmarshal(raw, &b)
		return model.Boolean(b), err
	case model.KindDecimal:
		return model.ParseDecimal(string(raw))
	case model.KindDate:
		var s string
		if err = json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		return model.ParseDate(s)
	case model.KindChoice:
		var s string
		if err = json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		if s == "" && f.Nullable {
			return model.Null{}, nil
		}
		return model.Choice(s), nil
	case model.KindReference:
		var id int64
		if err = json.Unmarshal(raw, &id); err != nil {
			return nil, fmt.Errorf("%s isn't an ID", raw)
		}
		typ := f.Ref.Types[0]
		target, ok := nb.objects[sync.NetBoxObject{Type: typ, ID: id}]
		if !ok {
			return nil, fmt.Errorf("%s #%d doesn't exist", typ, id)
		}
		ref := model.Reference{Type: typ, ID: id}
		if f.Ref.Shape == model.ShapeNested {
			ts := model.SpecOf(nb.specs, typ)
			ref.Key = map[string]model.Value{}
			for _, name := range ts.Identity {
				ref.Key[name] = target.Fields[name]
			}
		}
		return ref, nil
	case model.KindSet:
		var items []json.RawMessage
		if err = json.Unmarshal(raw, &items); err != nil {
			return nil, err
		}
		set := model.Set{}
		for _, item := range items {
			v, err := nb.value(f.Elem, item)
			if err != nil {
				return nil, err
			}
			set = append(set, v)
		}
		return set, nil
	default:
		return nil, fmt.Errorf("can't read %s", f.Kind)
	}
}

// Definitions and NetBox objects, as compare's tests make them.

const lib = "lib"

func ref(typ, name string) model.Reference {
	return model.Reference{Type: typ, Key: map[string]model.Value{"name": model.String(name)}}
}

func makerRef(name string) model.Reference { return ref("dcim.manufacturer", name) }

// maker is a manufacturer derived from a device type's file.
func maker(name, slug string) compare.Definition {
	return compare.Definition{Source: lib, Definition: format.Definition{
		Object:   model.Object{Type: "dcim.manufacturer", Fields: map[string]model.Value{"name": model.String(name), "slug": model.String(slug)}},
		Identity: map[string]model.Value{"name": model.String(name)}, DerivedFrom: []string{"device-types/" + name + "/x.yaml"},
		Derived: []string{"slug"},
	}}
}

// devType is a device type, with fields added or replaced.
func devType(mk, modelName string, fields map[string]model.Value) compare.Definition {
	slug := model.Slugify(modelName, 100)
	d := format.Definition{
		Object: model.Object{Type: "dcim.devicetype", Fields: map[string]model.Value{
			"manufacturer": makerRef(mk), "model": model.String(modelName), "slug": model.String(slug), "u_height": model.NewDecimal(1, 0),
		}},
		Identity: map[string]model.Value{"manufacturer": makerRef(mk), "model": model.String(modelName)},
		Path:     "device-types/" + mk + "/" + slug + ".yaml",
	}
	maps.Copy(d.Object.Fields, fields)
	return compare.Definition{Source: lib, Definition: d}
}

// tmpl is a component template of a definition.
func tmpl(typ, name string, fields map[string]model.Value) model.Object {
	o := model.Object{Type: "dcim." + typ + "template", Fields: map[string]model.Value{"name": model.String(name)}}
	maps.Copy(o.Fields, fields)
	return o
}

func rearPort(name string, positions int64) model.Object {
	return tmpl("rearport", name, map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(positions)})
}

func frontPort(name string, positions int64, mappings ...model.Object) model.Object {
	return tmpl("frontport", name, map[string]model.Value{
		"type": model.Choice("lc"), "positions": model.Integer(positions), "rear_ports": model.Children(mappings),
	})
}

func mapping(position int64, rear string, rearPosition int64) model.Object {
	return model.Object{Type: "dcim.porttemplatemapping", Fields: map[string]model.Value{
		"position": model.Integer(position), "rear_port": ref("dcim.rearporttemplate", rear), "rear_port_position": model.Integer(rearPosition),
	}}
}

// dell adds Dell to NetBox, as manufacturer #1.
func (nb *fakeNetBox) dell() {
	nb.add(compare.Observed{ID: 1, Object: model.Object{Type: "dcim.manufacturer", Fields: map[string]model.Value{
		"name": model.String("Dell"), "slug": model.String("dell"), "description": model.String(""), "comments": model.String(""),
	}}})
}

// devType adds a device type to NetBox, of manufacturer #1.
func (nb *fakeNetBox) devType(id int64, modelName string) {
	const mk = 1
	s := model.SpecOf(nb.specs, "dcim.devicetype")
	f := defaults(s)
	maker := nb.objects[sync.NetBoxObject{Type: "dcim.manufacturer", ID: mk}]
	f["manufacturer"] = model.Reference{Type: "dcim.manufacturer", ID: mk, Key: map[string]model.Value{"name": maker.Fields["name"]}}
	f["model"], f["slug"], f["u_height"] = model.String(modelName), model.String(model.Slugify(modelName, 100)), model.NewDecimal(10, 1)
	nb.add(compare.Observed{ID: id, Object: model.Object{Type: s.Type, Fields: f}})
}

// tmpl adds a template of device type #dt to NetBox, with its fields'
// defaults, and fields replaced.
func (nb *fakeNetBox) tmpl(id, dt int64, typ, name string, fields map[string]model.Value) {
	s := model.SpecOf(nb.specs, "dcim."+typ+"template")
	f := defaults(s)
	f["device_type"] = model.Reference{Type: "dcim.devicetype", ID: dt}
	f["name"] = model.String(name)
	maps.Copy(f, fields)
	nb.add(compare.Observed{ID: id, Object: model.Object{Type: s.Type, Fields: f}})
}

func nbMapping(position, rear, rearPosition int64) model.Object {
	return model.Object{Type: "dcim.porttemplatemapping", Fields: map[string]model.Value{
		"position": model.Integer(position), "rear_port": model.Reference{Type: "dcim.rearporttemplate", ID: rear},
		"rear_port_position": model.Integer(rearPosition),
	}}
}
