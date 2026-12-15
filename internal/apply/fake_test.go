package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
)

// fault is what becomes of a write the fake NetBox receives.
type fault int

const (
	// made: NetBox makes the write and answers.
	made fault = iota
	// notSent: the client refuses to send it.
	notSent
	// refused: NetBox refuses it with 400, and an error for its first
	// object.
	refused
	// uncertainMade: NetBox makes it, but its answer is lost.
	uncertainMade
	// uncertainNotMade: the request is lost before NetBox handles it.
	uncertainNotMade
	// uncertainChanged: NetBox makes it, its answer is lost, and someone
	// changes the object before it is read.
	uncertainChanged
)

// fakeWrite is a write the fake NetBox received.
type fakeWrite struct {
	// kind is create, create-all or update.
	kind    string
	typ     string
	id      int64
	etag    string
	bodies  []json.RawMessage
	message string
}

// fakeNetBox is NetBox 4.7 in memory, as the executor sees it through
// NetBox: it creates and updates objects of dcim's specs as NetBox's API
// does, refusing what breaks a uniqueness rule or names an object it hasn't
// got, refuses an update whose ETag isn't the object's with 412, lists them
// as NetBox's listings give them, with their filters, and makes each write's
// outcome what fault says.
type fakeNetBox struct {
	specs []*model.Spec

	mu      sync.Mutex
	objects map[string]map[int64]map[string]any // by type, then ID
	nextID  map[string]int64
	clock   int
	writes  []fakeWrite
	// fault decides the outcome of each write, given the writes received,
	// the last one being it; nil makes every write.
	fault func(writes []fakeWrite) fault
	// onWrite, if set, runs as a write is received, before it's made.
	onWrite func(w fakeWrite)
	// readErr, if set, is the error of a listing of an endpoint.
	readErr func(endpoint string) error
	reads   int
}

func newFakeNetBox() *fakeNetBox {
	return &fakeNetBox{specs: dcim.Specs(), objects: map[string]map[int64]map[string]any{}, nextID: map[string]int64{}}
}

var _ NetBox = (*fakeNetBox)(nil)

// fakeBase is when the fake's clock starts.
var fakeBase = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

// tick moves the clock on, and returns the time, as NetBox writes it.
func (nb *fakeNetBox) tick() string {
	nb.clock++
	return fakeBase.Add(time.Duration(nb.clock) * time.Second).Add(time.Microsecond).Format("2006-01-02T15:04:05.000000Z")
}

func (nb *fakeNetBox) spec(typ string) *model.Spec {
	s := model.SpecOf(nb.specs, typ)
	if s == nil {
		panic("no spec of " + typ)
	}
	return s
}

func (nb *fakeNetBox) specByEndpoint(endpoint string) *model.Spec {
	for _, s := range nb.specs {
		if s.Endpoint == endpoint {
			return s
		}
	}
	panic("no spec at " + endpoint)
}

// put stores an object, as a test sets NetBox up, from fields as a write
// takes them, and returns its ID.
func (nb *fakeNetBox) put(typ string, fields map[string]any) int64 {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	raw, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	o, err := nb.build(nb.spec(typ), raw, nil)
	if err != nil {
		panic(err)
	}
	return nb.store(typ, o)
}

// store keeps a new object, giving it an ID and its times.
func (nb *fakeNetBox) store(typ string, o map[string]any) int64 {
	nb.nextID[typ]++
	id := nb.nextID[typ]
	now := nb.tick()
	o["id"], o["created"], o["last_updated"] = id, now, now
	o["url"] = "http://192.0.2.1" + nb.spec(typ).Endpoint + strconv.FormatInt(id, 10) + "/"
	if nb.objects[typ] == nil {
		nb.objects[typ] = map[int64]map[string]any{}
	}
	nb.objects[typ][id] = o
	return id
}

// get returns a copy of an object, as NetBox's API gives it, or nil.
func (nb *fakeNetBox) get(typ string, id int64) map[string]any {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	o := nb.objects[typ][id]
	if o == nil {
		return nil
	}
	return clone(o)
}

// edit changes an object's fields, given as a write takes them, as someone
// editing NetBox would, moving its last_updated on.
func (nb *fakeNetBox) edit(typ string, id int64, fields map[string]any) {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	raw, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	o, err := nb.build(nb.spec(typ), raw, nb.objects[typ][id])
	if err != nil {
		panic(err)
	}
	o["last_updated"] = nb.tick()
	nb.objects[typ][id] = o
}

// etag is an object's ETag now.
func (nb *fakeNetBox) etag(typ string, id int64) string {
	raw, err := json.Marshal(nb.get(typ, id))
	if err != nil {
		panic(err)
	}
	e, err := netbox.ETagOf(raw)
	if err != nil {
		panic(err)
	}
	return e
}

// count is how many objects of a type NetBox has.
func (nb *fakeNetBox) count(typ string) int {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	return len(nb.objects[typ])
}

func (nb *fakeNetBox) received() []fakeWrite {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	return slices.Clone(nb.writes)
}

func clone(o map[string]any) map[string]any {
	raw, err := json.Marshal(o)
	if err != nil {
		panic(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

// message is an error as NetBox words it.
type message string

func (m message) Error() string { return string(m) }

// fieldError is NetBox's refusal of one object's field.
type fieldError struct{ field, message string }

func (e fieldError) Error() string { return e.field + ": " + e.message }

// build makes an object as NetBox's API gives it from a write's body, over
// old's fields for an update, or each field's default for a create, as
// NetBox would store it.
func (nb *fakeNetBox) build(s *model.Spec, body json.RawMessage, old map[string]any) (map[string]any, error) {
	fields, err := decodeObject(body)
	if err != nil {
		return nil, fieldError{"non_field_errors", "Invalid data. Expected a dictionary."}
	}
	o := map[string]any{}
	if old != nil {
		o = clone(old)
	} else {
		o["display"] = ""
	}
	for i := range s.Fields {
		f := &s.Fields[i]
		v, ok := fields[f.Name]
		switch {
		case ok && f.ReadOnly:
			continue
		case ok:
			a, err := nb.answerOf(f, v)
			if err != nil {
				return nil, fieldError{f.Name, err.Error()}
			}
			o[f.Name] = a
		case old != nil:
		case f.Default != nil:
			enc, err := s.EncodeAPI(nb.specs, map[string]model.Value{f.Name: f.Default}, nil)
			if err != nil {
				return nil, err
			}
			def, err := decodeObject(enc)
			if err != nil {
				return nil, err
			}
			if o[f.Name], err = nb.answerOf(f, def[f.Name]); err != nil {
				return nil, err
			}
		case f.Nullable:
			o[f.Name] = nil
		case f.Kind == model.KindChoice && f.Blank:
			o[f.Name] = nil
		case f.Kind == model.KindString:
			o[f.Name] = ""
		case f.Kind == model.KindBoolean:
			o[f.Name] = false
		case f.Kind == model.KindSet:
			o[f.Name] = []any{}
		default:
			return nil, fieldError{f.Name, "This field is required."}
		}
	}
	for _, col := range s.Children {
		if !col.Nested {
			continue
		}
		v, ok := fields[col.Name]
		switch {
		case ok:
			items, isList := v.([]any)
			if !isList {
				return nil, fieldError{col.Name, "Expected a list of items."}
			}
			cs := nb.spec(col.Type)
			out := []any{}
			for _, item := range items {
				raw, err := json.Marshal(item)
				if err != nil {
					return nil, err
				}
				child, err := nb.build(cs, raw, nil)
				if err != nil {
					return nil, err
				}
				delete(child, "display")
				out = append(out, child)
			}
			o[col.Name] = out
		case old == nil:
			o[col.Name] = []any{}
		}
	}
	return o, nil
}

// answerOf is a field's value, as a write takes it, as NetBox's API gives
// it: a choice with its label, and a reference to an object NetBox has as
// its brief form, with its identity.
func (nb *fakeNetBox) answerOf(f *model.Field, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch f.Kind {
	case model.KindChoice:
		s, ok := v.(string)
		if !ok {
			return nil, message("Not a valid choice.")
		}
		if s == "" {
			return nil, nil
		}
		return map[string]any{"value": s, "label": s}, nil
	case model.KindReference:
		n, ok := v.(json.Number)
		id, err := n.Int64()
		if !ok || err != nil {
			return nil, message("Incorrect type. Expected pk value.")
		}
		typ := f.Ref.Types[0]
		target := nb.objects[typ][id]
		if target == nil {
			return nil, message(fmt.Sprintf("Invalid pk %q - object does not exist.", n))
		}
		if f.Ref.Shape == model.ShapeID {
			return id, nil
		}
		brief := map[string]any{"id": id, "url": target["url"], "display": target["display"]}
		for _, name := range nb.spec(typ).Identity {
			brief[name] = target[name]
		}
		return brief, nil
	case model.KindSet:
		items, ok := v.([]any)
		if !ok {
			return nil, message("Expected a list of items.")
		}
		out := []any{}
		for _, e := range items {
			a, err := nb.answerOf(f.Elem, e)
			if err != nil {
				return nil, err
			}
			out = append(out, a)
		}
		return out, nil
	default:
		return v, nil
	}
}

// unique checks an object against NetBox's uniqueness rules, with the
// others of its type and those made with it.
func (nb *fakeNetBox) unique(s *model.Spec, id int64, o map[string]any, with []map[string]any) error {
	others := slices.Collect(maps.Values(nb.objects[s.Type]))
	others = append(others, with...)
	for _, u := range s.Unique {
		for _, other := range others {
			if id != 0 && canonicalAnswer(other["id"]) == strconv.FormatInt(id, 10) {
				continue
			}
			same := true
			for _, name := range u.Fields {
				if o[name] == nil || canonicalAnswer(o[name]) != canonicalAnswer(other[name]) {
					same = false
				}
			}
			if same {
				return fieldError{"__all__", fmt.Sprintf("%s with this %s already exists.", s.Type, strings.Join(u.Fields, " and "))}
			}
		}
	}
	return nil
}

// canonicalAnswer is a value of an answer, with a reference by its ID alone.
func canonicalAnswer(v any) string {
	if m, ok := v.(map[string]any); ok {
		if id, ok := m["id"]; ok {
			v = id
		}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var n any
	if err := json.Unmarshal(raw, &n); err != nil {
		panic(err)
	}
	return fmt.Sprint(n)
}

func decodeObject(raw []byte) (map[string]any, error) {
	v, err := decode(raw)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("not a JSON object")
	}
	return m, nil
}

// receive records a write, and decides its outcome.
func (nb *fakeNetBox) receive(w fakeWrite) fault {
	if nb.onWrite != nil {
		nb.onWrite(w)
	}
	nb.mu.Lock()
	defer nb.mu.Unlock()
	nb.writes = append(nb.writes, w)
	if nb.fault == nil {
		return made
	}
	return nb.fault(slices.Clone(nb.writes))
}

// requestID is the X-Request-ID of the nth write.
func requestID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

func (nb *fakeNetBox) writeError(t netbox.ObjectType, id int64, count int, f fault, err error) *netbox.WriteError {
	we := &netbox.WriteError{Method: http.MethodPost, Path: t.Endpoint, Type: t.Name, ID: id, Count: count, RequestID: requestID(len(nb.writes))}
	if id != 0 {
		we.Method, we.Path = http.MethodPatch, t.Endpoint+strconv.FormatInt(id, 10)+"/"
	}
	switch f {
	case notSent:
		we.Outcome, we.Err, we.RequestID = netbox.NotSent, errors.New("the token may not add objects"), ""
	case refused:
		we.Outcome, we.StatusCode, we.FromNetBox, we.Err = netbox.Refused, http.StatusBadRequest, true, errors.New("400 Bad Request")
		we.Objects = []netbox.ObjectError{{Index: 0, Errors: []netbox.FieldError{{Field: "name", Message: "refused by the test"}}}}
	default:
		we.Outcome, we.Err = netbox.Uncertain, errors.New("NetBox didn't answer in time")
	}
	if err != nil {
		var fe fieldError
		var objects []netbox.ObjectError
		if errors.As(err, &fe) {
			objects = []netbox.ObjectError{{Errors: []netbox.FieldError{{Field: fe.field, Message: fe.message}}}}
		}
		we.Outcome, we.StatusCode, we.FromNetBox, we.Err, we.Objects = netbox.Refused, http.StatusBadRequest, true, err, objects
	}
	return we
}

func (nb *fakeNetBox) Create(ctx context.Context, t netbox.ObjectType, op netbox.Create) (netbox.Written, error) {
	all, err := nb.create(ctx, t, []netbox.Create{op}, "create")
	if err != nil {
		return netbox.Written{}, err
	}
	return all[0], nil
}

func (nb *fakeNetBox) CreateAll(ctx context.Context, t netbox.ObjectType, ops []netbox.Create) ([]netbox.Written, error) {
	return nb.create(ctx, t, ops, "create-all")
}

func (nb *fakeNetBox) create(ctx context.Context, t netbox.ObjectType, ops []netbox.Create, kind string) ([]netbox.Written, error) {
	w := fakeWrite{kind: kind, typ: t.Name, message: ops[0].Message}
	for _, op := range ops {
		w.bodies = append(w.bodies, op.Fields)
		if err := netbox.CheckChangelogMessage(op.Message); err != nil {
			return nil, &netbox.WriteError{Outcome: netbox.NotSent, Err: err}
		}
	}
	f := nb.receive(w)
	nb.mu.Lock()
	defer nb.mu.Unlock()
	if f == notSent || f == refused || f == uncertainNotMade {
		return nil, nb.writeError(t, 0, len(ops), f, nil)
	}
	s := nb.spec(t.Name)
	var built []map[string]any
	for i, op := range ops {
		o, err := nb.build(s, op.Fields, nil)
		if err == nil {
			err = nb.unique(s, 0, o, built)
		}
		if err != nil && f != made {
			// Refused, but the answer was lost.
			return nil, nb.uncertain(ctx, t, len(ops))
		}
		if err != nil {
			we := nb.writeError(t, 0, len(ops), made, err)
			for k := range we.Objects {
				we.Objects[k].Index = i
			}
			return nil, we
		}
		built = append(built, o)
	}
	out := make([]netbox.Written, len(built))
	for i, o := range built {
		id := nb.store(t.Name, o)
		raw, err := json.Marshal(o)
		if err != nil {
			return nil, err
		}
		etag, err := netbox.ETagOf(raw)
		if err != nil {
			return nil, err
		}
		out[i] = netbox.Written{ID: id, ETag: etag, Object: raw, RequestID: requestID(len(nb.writes))}
	}
	if f != made {
		if f == uncertainChanged {
			for i, op := range ops {
				nb.someoneChanges(s, built[i], nil, op.Fields)
			}
		}
		return nil, nb.uncertain(ctx, t, len(ops))
	}
	return out, nil
}

// someoneChanges changes, as someone editing NetBox would, the fields of an
// object a write set that none of its type's uniqueness rules hold: text
// and choices to other values, and nested children to what they were
// before, or to none.
func (nb *fakeNetBox) someoneChanges(s *model.Spec, o, old map[string]any, body json.RawMessage) {
	fields, err := decodeObject(body)
	if err != nil {
		panic(err)
	}
	for name, v := range fields {
		if slices.ContainsFunc(s.Unique, func(u model.Unique) bool { return slices.Contains(u.Fields, name) }) {
			continue
		}
		if f := s.Field(name); f != nil {
			switch f.Kind {
			case model.KindString:
				o[name] = fmt.Sprint(v) + "-changed"
			case model.KindChoice:
				o[name] = map[string]any{"value": "other", "label": "other"}
			default:
			}
			continue
		}
		if items, ok := v.([]any); ok {
			o[name] = []any{}
			if len(items) == 0 && old != nil {
				o[name] = old[name]
			}
		}
	}
	o["last_updated"] = nb.tick()
}

// uncertain is the error of a write whose answer was lost: the context's
// if it ended, as when TrueUp is stopped mid-write.
func (nb *fakeNetBox) uncertain(ctx context.Context, t netbox.ObjectType, count int) error {
	we := nb.writeError(t, 0, count, uncertainMade, nil)
	if ctx.Err() != nil {
		we.Err = ctx.Err()
	}
	return we
}

func (nb *fakeNetBox) Update(ctx context.Context, t netbox.ObjectType, id int64, etag string, patch json.RawMessage, message string) (netbox.Written, error) {
	if err := netbox.CheckChangelogMessage(message); err != nil {
		return netbox.Written{}, &netbox.WriteError{Outcome: netbox.NotSent, Err: err}
	}
	f := nb.receive(fakeWrite{kind: "update", typ: t.Name, id: id, etag: etag, bodies: []json.RawMessage{patch}, message: message})
	nb.mu.Lock()
	defer nb.mu.Unlock()
	if f == notSent || f == refused || f == uncertainNotMade {
		return netbox.Written{}, nb.writeError(t, id, 1, f, nil)
	}
	old := nb.objects[t.Name][id]
	raw, err := json.Marshal(old)
	if err != nil {
		return netbox.Written{}, err
	}
	if now, _ := netbox.ETagOf(raw); f != made && (old == nil || now != etag) {
		// Refused, but the answer was lost.
		return netbox.Written{}, nb.uncertain(ctx, t, 1)
	}
	if old == nil {
		we := nb.writeError(t, id, 1, made, errors.New("404 Not Found"))
		we.StatusCode = http.StatusNotFound
		return netbox.Written{}, we
	}
	if now, _ := netbox.ETagOf(raw); now != etag {
		we := nb.writeError(t, id, 1, made, errors.New("412 Precondition Failed"))
		we.StatusCode, we.ETag, we.Objects = http.StatusPreconditionFailed, now, nil
		return netbox.Written{}, we
	}
	s := nb.spec(t.Name)
	o, err := nb.build(s, patch, old)
	if err == nil {
		err = nb.unique(s, id, o, nil)
	}
	if err != nil && f != made {
		return netbox.Written{}, nb.uncertain(ctx, t, 1)
	}
	if err != nil {
		return netbox.Written{}, nb.writeError(t, id, 1, made, err)
	}
	o["last_updated"] = nb.tick()
	nb.objects[t.Name][id] = o
	if f != made {
		if f == uncertainChanged {
			nb.someoneChanges(s, o, old, patch)
		}
		return netbox.Written{}, nb.uncertain(ctx, t, 1)
	}
	raw, err = json.Marshal(o)
	if err != nil {
		return netbox.Written{}, err
	}
	e, err := netbox.ETagOf(raw)
	if err != nil {
		return netbox.Written{}, err
	}
	return netbox.Written{ID: id, ETag: e, Object: raw, RequestID: requestID(len(nb.writes))}, nil
}

func (nb *fakeNetBox) List(ctx context.Context, endpoint string, query url.Values, fn func(json.RawMessage) error) error {
	return nb.list(ctx, endpoint, nil, query, fn)
}

func (nb *fakeNetBox) ListByID(ctx context.Context, endpoint string, ids []int64, query url.Values, fn func(json.RawMessage) error) error {
	if len(ids) == 0 {
		return nil
	}
	return nb.list(ctx, endpoint, ids, query, fn)
}

func (nb *fakeNetBox) list(ctx context.Context, endpoint string, ids []int64, query url.Values, fn func(json.RawMessage) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	nb.mu.Lock()
	nb.reads++
	if nb.readErr != nil {
		if err := nb.readErr(endpoint); err != nil {
			nb.mu.Unlock()
			return err
		}
	}
	s := nb.specByEndpoint(endpoint)
	var found []json.RawMessage
	for _, id := range slices.Sorted(maps.Keys(nb.objects[s.Type])) {
		o := nb.objects[s.Type][id]
		if ids != nil && !slices.Contains(ids, id) {
			continue
		}
		if !filtered(s, o, query) {
			continue
		}
		raw, err := json.Marshal(o)
		if err != nil {
			nb.mu.Unlock()
			return err
		}
		found = append(found, raw)
	}
	nb.mu.Unlock()
	for _, raw := range found {
		if err := fn(raw); err != nil {
			return err
		}
	}
	return nil
}

// filtered says whether an object passes a listing's filters, as NetBox's
// filter sets read them: field_id by a reference's ID, field by its value,
// and any other ignored, as NetBox ignores filters it doesn't know.
func filtered(s *model.Spec, o map[string]any, query url.Values) bool {
	for key, values := range query {
		name, byID := strings.CutSuffix(key, "_id")
		f := s.Field(name)
		if f == nil || byID != (f.Kind == model.KindReference) {
			continue
		}
		if !slices.Contains(values, strings.Trim(canonicalAnswer(o[name]), `"`)) {
			return false
		}
	}
	return true
}
