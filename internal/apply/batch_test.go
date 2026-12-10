package apply

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/storetest"
)

// templates is a plan creating device type A, and after it the templates
// given, each of type typ on A, with body's fields.
func (h *harness) templates(bodies ...string) []store.PlanOperation {
	a := storetest.SeedObject("", "A")
	ops := []store.PlanOperation{{
		Seq: 1, Kind: "create", ObjectType: "dcim.devicetype", Object: a, LinkID: h.reqA.ID,
		Body: json.RawMessage(fmt.Sprintf(`{"manufacturer":%d,"model":"A","slug":"dell-a"}`, h.dell)), Source: storetest.SeedSource, File: "Dell/A.yaml",
	}}
	for _, b := range bodies {
		typ, fields, _ := strings.Cut(b, " ")
		var name struct{ Name string }
		if err := json.Unmarshal([]byte("{"+fields+"}"), &name); err != nil {
			panic(err)
		}
		ops = append(ops, store.PlanOperation{
			Seq: int64(len(ops) + 1), Kind: "create", ObjectType: typ, Object: a, Path: "templates[" + name.Name + "]", LinkID: h.reqA.ID,
			Body: json.RawMessage(`{"device_type":{"$operation":1},` + fields + `}`), Source: storetest.SeedSource, File: "Dell/A.yaml",
		})
	}
	return ops
}

// batches are the number of objects each write NetBox received created or
// updated.
func batches(nb *fakeNetBox) []int {
	var out []int
	for _, w := range nb.received() {
		out = append(out, len(w.bodies))
	}
	return out
}

func interfaces(n int, extra string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf(`dcim.interfacetemplate "name":"eth%d","type":"1000base-t"%s`, i, extra)
	}
	return out
}

// Templates of one type in one parent are created in batches of up to 100
// objects and 256 KiB; another type, a placeholder for an object of the
// batch, and a standalone object each start another.
func TestApplyBatches(t *testing.T) {
	t.Parallel()
	long := `,"description":"` + strings.Repeat("d", 200) + `"`
	for _, tt := range []struct {
		name   string
		bodies []string
		want   []int
	}{
		{name: "100 at a time", bodies: interfaces(250, ""), want: []int{1, 100, 100, 50}},
		{name: "256 KiB at a time", bodies: interfaces(150, long+`,"label":"`+strings.Repeat("l", 3000)+`"`), want: []int{1, 78, 72}},
		{
			name: "types apart",
			bodies: []string{
				`dcim.interfacetemplate "name":"eth0","type":"1000base-t"`,
				`dcim.interfacetemplate "name":"eth1","type":"1000base-t"`,
				`dcim.consoleporttemplate "name":"con0"`,
				`dcim.interfacetemplate "name":"eth2","type":"1000base-t"`,
			},
			want: []int{1, 2, 1, 1},
		},
		{
			name: "a placeholder for one of the batch",
			bodies: []string{
				`dcim.interfacetemplate "name":"eth0","type":"1000base-t"`,
				`dcim.interfacetemplate "name":"eth0.1","type":"virtual","parent":{"$operation":2}`,
				`dcim.interfacetemplate "name":"eth1","type":"1000base-t"`,
				`dcim.interfacetemplate "name":"eth1.1","type":"virtual","parent":{"$operation":2}`,
			},
			want: []int{1, 1, 3},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.templates(tt.bodies...))
			if r := h.apply(h.applier(h.s), id); r.State != store.PlanApplied {
				t.Fatalf("Execute = %+v", r)
			}
			if diff := cmp.Diff(tt.want, batches(h.nb)); diff != "" {
				t.Errorf("batches (-want +got):\n%s", diff)
			}
			for _, w := range h.nb.received() {
				size := 0
				for _, b := range w.bodies {
					size += len(b) + len(w.message) + 32
				}
				if size > maxBatchBytes {
					t.Errorf("a write of %d objects is %d bytes", len(w.bodies), size)
				}
			}
			if got := h.nb.count("dcim.interfacetemplate") + h.nb.count("dcim.consoleporttemplate"); got != len(tt.bodies) {
				t.Errorf("NetBox has %d templates, want %d", got, len(tt.bodies))
			}
			h.checkRecorded(id)
		})
	}
}

// A batch NetBox refuses for one object creates none, and records each
// object's error.
func TestApplyBatchRefusedForOneObject(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.templates(
		`dcim.interfacetemplate "name":"eth0","type":"1000base-t"`,
		`dcim.interfacetemplate "name":"eth0","type":"1000base-t"`,
		`dcim.interfacetemplate "name":"eth1","type":"1000base-t"`,
	))
	r := h.apply(h.applier(h.s), id)
	if r.State != store.PlanFailed || r.StopReason != store.StopRefused || r.StoppedAt != 2 {
		t.Errorf("Execute = %+v", r)
	}
	_, p := h.plan(id)
	if e := p.Operations[2].Error; !strings.Contains(e, "already exists") {
		t.Errorf("operation 3's error = %q", e)
	}
	if e := p.Operations[1].Error; !strings.HasPrefix(e, "NetBox refused the batch") {
		t.Errorf("operation 2's error = %q", e)
	}
	if h.nb.count("dcim.interfacetemplate") != 0 {
		t.Error("NetBox created some of a batch it refused")
	}
	h.checkRecorded(id)
}

// Templates of one type for different parents, one after another, are
// created apart: a batch belongs to one object.
func TestApplyBatchesOneParentAtATime(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	a, b := storetest.SeedObject("", "A"), storetest.SeedObject("", "B")
	ops := h.templates(`dcim.interfacetemplate "name":"eth0","type":"1000base-t"`)
	ops = append(ops, store.PlanOperation{
		Seq: 3, Kind: "create", ObjectType: "dcim.interfacetemplate", Object: b, Path: "interfaces[eth9]", LinkID: h.linkB.ID,
		Body: json.RawMessage(fmt.Sprintf(`{"device_type":%d,"name":"eth9","type":"1000base-t"}`, h.b)), Source: storetest.SeedSource, File: "Dell/B.yaml",
	}, store.PlanOperation{
		Seq: 4, Kind: "create", ObjectType: "dcim.interfacetemplate", Object: a, Path: "interfaces[eth1]", LinkID: h.reqA.ID,
		Body: json.RawMessage(`{"device_type":{"$operation":1},"name":"eth1","type":"1000base-t"}`), Source: storetest.SeedSource, File: "Dell/A.yaml",
	})
	id := h.record(ops)
	if r := h.apply(h.applier(h.s), id); r.State != store.PlanApplied {
		t.Fatalf("Execute = %+v", r)
	}
	if diff := cmp.Diff([]int{1, 1, 1, 1}, batches(h.nb)); diff != "" {
		t.Errorf("batches (-want +got):\n%s", diff)
	}
	h.checkRecorded(id)
}
