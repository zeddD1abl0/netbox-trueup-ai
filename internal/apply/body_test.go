package apply

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
)

func TestWithIDs(t *testing.T) {
	t.Parallel()
	ids := map[int64]int64{1: 41, 2: 42}
	for _, tt := range []struct {
		body, want string
		err        bool
	}{
		{body: `{"name":"eth0"}`, want: `{"name":"eth0"}`},
		{body: `{"device_type":{"$operation":2},"name":"eth0"}`, want: `{"device_type":42,"name":"eth0"}`},
		{
			body: `{"rear_ports":[{"position":1,"rear_port":{"$operation":1},"rear_port_position":1}]}`,
			want: `{"rear_ports":[{"position":1,"rear_port":41,"rear_port_position":1}]}`,
		},
		{body: `{"u_height":1.50}`, want: `{"u_height":1.50}`},
		{body: `{"device_type":{"$operation":3}}`, err: true},
		{body: `{"device_type":{"$operation":"1"}}`, err: true},
		{body: `{"device_type":{"$operation":0}}`, err: true},
		{body: `{"device_type":{"$operation":1,"name":"x"}}`, err: true},
		{body: `{"name":`, err: true},
		{body: `{} {}`, err: true},
	} {
		got, err := withIDs(json.RawMessage(tt.body), ids)
		if (err != nil) != tt.err {
			t.Errorf("withIDs(%s) = %s, %v", tt.body, got, err)
			continue
		}
		if !tt.err && string(got) != tt.want {
			t.Errorf("withIDs(%s) = %s, want %s", tt.body, got, tt.want)
		}
		if tt.err && err != nil && !errors.Is(err, errPlaceholder) && json.Valid([]byte(tt.body)) {
			t.Errorf("withIDs(%s) fails with %v, not errPlaceholder", tt.body, err)
		}
	}
}

func TestPlaceholders(t *testing.T) {
	t.Parallel()
	got, err := placeholders(json.RawMessage(`{"z":{"$operation":3},"a":[{"$operation":1},{"b":{"$operation":2}}]}`))
	if err != nil || !cmp.Equal(got, []int64{1, 2, 3}) {
		t.Errorf("placeholders = %v, %v", got, err)
	}
	if _, err := placeholders(json.RawMessage(`{"a":{"$operation":-1}}`)); !errors.Is(err, errPlaceholder) {
		t.Errorf("placeholders of a negative one = %v", err)
	}
}

func TestCanonical(t *testing.T) {
	t.Parallel()
	same := [][2]string{
		{`{"a":1,"b":[3,1,2]}`, `{"b":[1,2,3],"a":1.0}`},
		{`1.50`, `1.5`},
		{`1e2`, `100`},
		{`[{"position":2},{"position":1}]`, `[{"position":1},{"position":2}]`},
		{`"é"`, `"é"`},
	}
	for _, p := range same {
		if !sameJSON(p[0], p[1]) {
			t.Errorf("%s and %s differ", p[0], p[1])
		}
	}
	differ := [][2]string{
		{`{"a":1}`, `{"a":"1"}`},
		{`[1,1]`, `[1]`},
		{`null`, `""`},
		{`{"a":1}`, `{"a":1,"b":null}`},
		{`1`, `x`},
	}
	for _, p := range differ {
		if sameJSON(p[0], p[1]) {
			t.Errorf("%s and %s are the same", p[0], p[1])
		}
	}
}

// matches compares what a write sent with what NetBox holds, as EncodeAPI
// writes NetBox's values: references by ID, choices by value, decimals by
// their value, and nested children in any order.
func TestMatches(t *testing.T) {
	t.Parallel()
	nb := newFakeNetBox()
	dell := nb.put("dcim.manufacturer", map[string]any{"name": "Dell", "slug": "dell"})
	dt := nb.put("dcim.devicetype", map[string]any{"manufacturer": dell, "model": "A", "slug": "dell-a", "u_height": 1.5})
	r1 := nb.put("dcim.rearporttemplate", map[string]any{"device_type": dt, "name": "R1", "type": "8p8c", "positions": 2})
	f1 := nb.put("dcim.frontporttemplate", map[string]any{
		"device_type": dt, "name": "F1", "type": "8p8c", "positions": 2,
		"rear_ports": []any{
			map[string]any{"position": 1, "rear_port": r1, "rear_port_position": 1},
			map[string]any{"position": 2, "rear_port": r1, "rear_port_position": 2},
		},
	})
	raw := func(typ string, id int64) json.RawMessage {
		b, err := json.Marshal(nb.get(typ, id))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	specs := dcim.Specs()
	for _, tt := range []struct {
		typ  string
		id   int64
		body string
		want bool
	}{
		{"dcim.devicetype", dt, `{"manufacturer":1,"model":"A","slug":"dell-a"}`, true},
		{"dcim.devicetype", dt, `{"u_height":1.50}`, true},
		{"dcim.devicetype", dt, `{"u_height":2}`, false},
		{"dcim.devicetype", dt, `{"manufacturer":2}`, false},
		{"dcim.devicetype", dt, `{"part_number":""}`, true},
		{"dcim.devicetype", dt, `{"not_a_field":"x"}`, false},
		{"dcim.frontporttemplate", f1, `{"type":"8p8c"}`, true},
		{
			"dcim.frontporttemplate", f1,
			`{"rear_ports":[{"position":2,"rear_port":1,"rear_port_position":2},{"position":1,"rear_port":1,"rear_port_position":1}]}`, true,
		},
		{"dcim.frontporttemplate", f1, `{"rear_ports":[]}`, false},
	} {
		got, err := matches(specs, tt.typ, json.RawMessage(tt.body), raw(tt.typ, tt.id))
		if err != nil || got != tt.want {
			t.Errorf("matches(%s, %s) = %v, %v, want %v", tt.typ, tt.body, got, err, tt.want)
		}
	}
	if _, err := matches(specs, "dcim.devicetype", json.RawMessage(`{}`), json.RawMessage(`{"id":1}`)); err == nil {
		t.Error("matches read an answer NetBox wouldn't give")
	}
	if _, err := matches(specs, "dcim.nothing", json.RawMessage(`{}`), raw("dcim.devicetype", dt)); err == nil {
		t.Error("matches compared a type with no spec")
	}
}
