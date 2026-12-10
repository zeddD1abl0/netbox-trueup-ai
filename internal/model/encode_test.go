package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// placeholder resolves a reference without an ID to a placeholder named by
// its key, as a plan's would be.
func placeholder(r Reference) (json.RawMessage, error) {
	name, ok := r.Key["name"].(String)
	if !ok {
		return nil, errors.New("no name")
	}
	return json.RawMessage(`{"$operation":` + string(quote(string(name))) + `}`), nil
}

func TestEncodeAPI(t *testing.T) {
	t.Parallel()
	thing, specs := apiSpecs()
	tests := []struct {
		name   string
		fields map[string]Value
		want   string
	}{{
		name: "every kind, in the spec's order",
		fields: map[string]Value{
			"tags":      Set{String("a"), String("<b>&")},
			"name":      String("R670 ü"),
			"note":      Null{},
			"size":      NewDecimal(125, 1),
			"count":     Integer(-3),
			"ok":        Boolean(false),
			"airflow":   Choice("front-to-rear"),
			"type":      Choice(""),
			"eol":       mustDate(t, "2027-03-31"),
			"maker":     Reference{Type: "test.maker", ID: 5, Key: map[string]Value{"name": String("Dell")}},
			"parent":    Reference{Type: "test.thing", ID: 9},
			"component": Reference{Type: "test.b", ID: 4},
		},
		want: `{"name":"R670 ü","note":null,"size":12.5,"count":-3,"ok":false,"airflow":"front-to-rear","type":"",` +
			`"eol":"2027-03-31","maker":5,"parent":9,"component_type":"test.b","component_id":4,"tags":["a","<b>&"]}`,
	}, {
		name:   "the blank choice of a nullable field as null, and a generic reference that is null",
		fields: map[string]Value{"airflow": Choice(""), "component": Null{}, "eol": Null{}},
		want:   `{"airflow":null,"eol":null,"component_type":null,"component_id":null}`,
	}, {
		name: "references without IDs as resolved",
		fields: map[string]Value{
			"maker":     Reference{Type: "test.maker", Key: map[string]Value{"name": String("Acme")}},
			"component": Reference{Type: "test.a", Key: map[string]Value{"name": String("A1")}},
		},
		want: `{"maker":{"$operation":"Acme"},"component_type":"test.a","component_id":{"$operation":"A1"}}`,
	}, {
		name: "a nested collection, whose children have one of their own",
		fields: map[string]Value{"links": Children{
			{Type: "test.link", Fields: map[string]Value{
				"position": Integer(1), "target": Reference{Type: "test.thing", Key: map[string]Value{"name": String("T")}},
				"notes": Children{{Type: "test.note", Fields: map[string]Value{"text": String("a")}}},
			}},
			{Type: "test.link", Fields: map[string]Value{"position": Integer(2), "target": Reference{Type: "test.thing", ID: 4}}},
		}},
		want: `{"links":[{"position":1,"target":{"$operation":"T"},"notes":[{"text":"a"}]},{"position":2,"target":4}]}`,
	}, {
		name:   "nothing",
		fields: map[string]Value{},
		want:   `{}`,
	}, {
		name:   "no children",
		fields: map[string]Value{"links": Children{}, "tags": Set{}},
		want:   `{"tags":[],"links":[]}`,
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := thing.EncodeAPI(specs, tt.fields, placeholder)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("EncodeAPI =\n%s\nwant\n%s", got, tt.want)
			}
			if !json.Valid(got) {
				t.Errorf("EncodeAPI wrote JSON that isn't valid: %s", got)
			}
		})
	}
}

// TestEncodeAPIDecodes checks that what EncodeAPI writes, for the fields
// NetBox gives back as they were written, DecodeAPI reads back the same.
func TestEncodeAPIDecodes(t *testing.T) {
	t.Parallel()
	thing, specs := apiSpecs()
	fields := map[string]Value{
		"name": String("R670"), "note": String("x"), "size": NewDecimal(15, 1), "count": Integer(7), "ok": Boolean(true),
		"eol": mustDate(t, "2027-03-31"), "parent": Reference{Type: "test.thing", ID: 9},
		"component": Reference{Type: "test.a", ID: 4}, "tags": Set{String("a")},
		"links": Children{{Type: "test.link", Fields: map[string]Value{
			"position": Integer(1), "target": Reference{Type: "test.thing", ID: 3}, "notes": Children{},
		}}},
	}
	body, err := thing.EncodeAPI(specs, fields, nil)
	if err != nil {
		t.Fatal(err)
	}
	// What NetBox gives for the rest: an ID, the choices as value and
	// label, and the reference as a brief object.
	answer := strings.Replace(string(body), "{", `{"id":17,"airflow":null,"type":null,"maker":{"id":5,"name":"Dell"},`, 1)
	_, obj, err := thing.DecodeAPI(specs, []byte(answer))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range fields {
		if !Equal(obj.Fields[name], want) {
			t.Errorf("%s = %s, want %s", name, describe(obj.Fields[name]), want)
		}
	}
}

func TestEncodeAPIRefuses(t *testing.T) {
	t.Parallel()
	thing, specs := apiSpecs()
	readOnly := *thing
	readOnly.Fields = append([]Field{{Name: "display", Kind: KindString, ReadOnly: true}}, thing.Fields...)
	noElem := *thing
	noElem.Fields = []Field{{Name: "tags", Kind: KindSet}}
	failing := func(Reference) (json.RawMessage, error) { return nil, errors.New("nothing to refer to") }
	notJSON := func(Reference) (json.RawMessage, error) { return json.RawMessage(`{"$operation":`), nil }
	tests := []struct {
		name    string
		spec    *Spec
		fields  map[string]Value
		resolve Resolve
		want    string
	}{
		{"a field it hasn't", thing, map[string]Value{"colour": String("red")}, nil, "colour isn't one of its fields"},
		{"a read-only field", &readOnly, map[string]Value{"display": String("x")}, nil, "display is read-only"},
		{"no value", thing, map[string]Value{"name": nil}, nil, "name: has no value"},
		{"null where it can't be", thing, map[string]Value{"count": Null{}}, nil, "count: can't be null"},
		{"the wrong kind", thing, map[string]Value{"count": String("3")}, nil, "count: is a string, not an integer"},
		{"text that isn't UTF-8", thing, map[string]Value{"name": String("a\xffb")}, nil, "isn't UTF-8"},
		{"the zero date", thing, map[string]Value{"eol": Date{}}, nil, "the zero Date isn't a date"},
		{"a reference to a type it can't", thing, map[string]Value{"maker": Reference{Type: "test.thing", ID: 1}}, nil, `refers to a "test.thing"`},
		{"a generic reference to a type it can't", thing, map[string]Value{"component": Reference{Type: "test.c", ID: 1}}, nil, `refers to a "test.c"`},
		{"a generic reference of the wrong kind", thing, map[string]Value{"component": Integer(1)}, nil, "is an integer, not a reference"},
		{"a reference with a bad ID", thing, map[string]Value{"parent": Reference{Type: "test.thing", ID: -1}}, nil, "-1 isn't an ID"},
		{
			"a reference without an ID and nothing to resolve it", thing,
			map[string]Value{"maker": Reference{Type: "test.maker", Key: map[string]Value{"name": String("Acme")}}},
			nil, "has no NetBox ID",
		},
		{
			"a reference that can't be resolved", thing,
			map[string]Value{"maker": Reference{Type: "test.maker", Key: map[string]Value{"name": String("Acme")}}},
			failing, "nothing to refer to",
		},
		{
			"a reference resolved to something that isn't JSON", thing,
			map[string]Value{"maker": Reference{Type: "test.maker", Key: map[string]Value{"name": String("Acme")}}},
			notJSON, "isn't JSON",
		},
		{"a set without an element type", &noElem, map[string]Value{"tags": Set{String("a")}}, nil, "has no element type"},
		{"a set's element of the wrong kind", thing, map[string]Value{"tags": Set{Integer(1)}}, nil, "element 0 is an integer"},
		{"a collection with an endpoint", thing, map[string]Value{"parts": Children{}}, nil, "parts: has an endpoint of its own"},
		{"a nested collection that isn't children", thing, map[string]Value{"links": Set{}}, nil, "links: is a set, not children"},
		{
			"a child of the wrong type", thing,
			map[string]Value{"links": Children{{Type: "test.note", Fields: map[string]Value{}}}},
			nil, "links[0]: is a test.note, not a test.link",
		},
		{
			"a child's bad field", thing,
			map[string]Value{"links": Children{{Type: "test.link", Fields: map[string]Value{"position": String("1")}}}},
			nil, "links[0]: test.link: position",
		},
		{"children as a field", thing, map[string]Value{"name": Children{}}, nil, "name: is a children, not a string"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := tt.spec.EncodeAPI(specs, tt.fields, tt.resolve)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("EncodeAPI = %s, %v; want an error with %q", got, err, tt.want)
			}
		})
	}
}

func FuzzEncodeAPI(f *testing.F) {
	f.Add("R670", int64(3), int64(125), uint8(1), true, "front-to-rear", int64(4))
	f.Add("a\"\\\u2028<", int64(-1), int64(0), uint8(0), false, "", int64(0))
	f.Fuzz(func(t *testing.T, name string, count, coefficient int64, places uint8, ok bool, choice string, id int64) {
		thing, specs := apiSpecs()
		if id <= 0 {
			id = 1
		}
		fields := map[string]Value{
			"name": String(name), "count": Integer(count), "size": NewDecimal(coefficient, places%19), "ok": Boolean(ok),
			"airflow": Choice(choice), "parent": Reference{Type: "test.thing", ID: id},
			"maker": Reference{Type: "test.maker", Key: map[string]Value{"name": String(name)}},
		}
		body, err := thing.EncodeAPI(specs, fields, placeholder)
		if err != nil {
			if !strings.Contains(err.Error(), "isn't UTF-8") {
				t.Fatalf("EncodeAPI: %v", err)
			}
			return
		}
		var decoded map[string]any
		if err := json.Unmarshal(body, &decoded); err != nil {
			t.Fatalf("EncodeAPI wrote %s, which isn't a JSON object: %v", body, err)
		}
		if decoded["name"] != name {
			t.Errorf("name = %q, want %q", decoded["name"], name)
		}
		// Decimals and integers exactly, through DecodeAPI.
		answer := strings.Replace(string(body), "{", `{"id":1,"note":null,"type":null,"eol":null,"component_type":null,"component_id":null,"tags":[],"links":[],`, 1)
		answer = strings.Replace(answer, `"maker":{"$operation":`, `"maker":{"id":1,"name":`, 1)
		if choice != "" {
			answer = strings.Replace(answer, `"airflow":`+string(quote(choice)), `"airflow":{"value":`+string(quote(choice))+`}`, 1)
		}
		_, obj, err := thing.DecodeAPI(specs, []byte(answer))
		if err != nil {
			t.Fatalf("DecodeAPI of %s: %v", answer, err)
		}
		for _, name := range []string{"name", "count", "size", "ok", "parent"} {
			if !Equal(obj.Fields[name], fields[name]) {
				t.Errorf("%s = %s, want %s", name, describe(obj.Fields[name]), describe(fields[name]))
			}
		}
		if choice == "" && !Equal(obj.Fields["airflow"], Null{}) || choice != "" && !Equal(obj.Fields["airflow"], Choice(choice)) {
			t.Errorf("airflow = %s, from %q", describe(obj.Fields["airflow"]), choice)
		}
	})
}
