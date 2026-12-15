package sync_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// ops writes a plan's operations as kind, type, path, NetBox ID and body,
// one a line, for comparing.
func ops(p sync.PlanResult) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(opsText(p)), "\n") {
		if !strings.HasPrefix(line, "object ") && line != "" {
			out = append(out, line)
		}
	}
	return out
}

// actions writes what a plan does for each object, with its reasons.
func actions(p sync.PlanResult) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(opsText(p)), "\n") {
		if strings.HasPrefix(line, "object ") {
			out = append(out, strings.TrimPrefix(line, "object "))
		}
	}
	return out
}

func check(t *testing.T, p sync.PlanResult, wantOps, wantActions []string) {
	t.Helper()
	if diff := cmp.Diff(wantOps, ops(p)); diff != "" {
		t.Errorf("operations (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(wantActions, actions(p)); diff != "" {
		t.Errorf("objects (-want +got):\n%s", diff)
	}
}

func dt(mk, modelName string) map[string]model.Value {
	return map[string]model.Value{"manufacturer": makerRef(mk), "model": model.String(modelName)}
}

func TestPlanCreatesARequest(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	f := w.define(devType("Dell", "R670", map[string]model.Value{
		"part_number": model.String("R670-A"),
		"power_ports": model.Children{tmpl("powerport", "PSU1", map[string]model.Value{"type": model.Choice("iec-60320-c14")})},
		"power_outlets": model.Children{tmpl("poweroutlet", "O1", map[string]model.Value{
			"type": model.Choice("iec-60320-c13"), "power_port": ref("dcim.powerporttemplate", "PSU1"),
		})},
		"rear_ports":  model.Children{rearPort("RP1", 2)},
		"front_ports": model.Children{frontPort("FP1", 1, mapping(1, "RP1", 2))},
	}))
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 0)
	p := w.plan(t)
	check(t, p, []string{
		`1 create dcim.devicetype  link=1 {"manufacturer":1,"model":"R670","slug":"r670","part_number":"R670-A","u_height":1,"is_full_depth":false}`,
		`2 create dcim.powerporttemplate power_ports["PSU1"] link=1 {"device_type":{"$operation":1},"name":"PSU1","type":"iec-60320-c14"}`,
		`3 create dcim.poweroutlettemplate power_outlets["O1"] link=1 {"device_type":{"$operation":1},"name":"O1","type":"iec-60320-c13","power_port":{"$operation":2}}`,
		`4 create dcim.rearporttemplate rear_ports["RP1"] link=1 {"device_type":{"$operation":1},"name":"RP1","type":"lc","positions":2}`,
		`5 create dcim.frontporttemplate front_ports["FP1"] link=1 {"device_type":{"$operation":1},"name":"FP1","type":"lc","positions":1,"rear_ports":[{"position":1,"rear_port":{"$operation":4},"rear_port_position":2}]}`,
	}, []string{
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: create`,
	})
	w.settled(t, p)
}

// A request linked in another branch is, in this target, the request it was,
// but its object is that branch's: the plan leaves it out, and blocks what
// needs it.
func TestPlanLeavesOutWhatAnotherBranchHolds(t *testing.T) {
	t.Parallel()
	w := newWorld()
	acme := w.define(maker("Acme", "acme"))
	w.link(acme, "dcim.manufacturer", map[string]model.Value{"name": model.String("Acme")}, 0)
	w.links[len(w.links)-1].BranchSchemaID = "lab00001"
	f := w.define(devType("Acme", "X1", nil))
	w.link(f, "dcim.devicetype", dt("Acme", "X1"), 0)
	p := w.plan(t)
	check(t, p, nil, []string{
		`dcim.manufacturer map[name:"Acme"]: in_branch`,
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: blocked [needs manufacturer: needs dcim.manufacturer["Acme"], which only branch lab00001 holds]`,
	})
}

func TestPlanCreatesAMissingManufacturer(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.define(maker("Acme", "acme"))
	f := w.define(devType("Acme", "X1", nil))
	w.link(f, "dcim.devicetype", dt("Acme", "X1"), 0)
	p := w.plan(t)
	check(t, p, []string{
		`1 create dcim.manufacturer  new_link=lib {"name":"Acme","slug":"acme"}`,
		`2 create dcim.devicetype  link=1 {"manufacturer":{"$operation":1},"model":"X1","slug":"x1","u_height":1,"is_full_depth":false}`,
	}, []string{
		`dcim.manufacturer map[name:"Acme"]: create`,
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: create`,
	})
	w.settled(t, p)
}

func TestPlanBlocksWhatNeedsWhatNoSourceDefines(t *testing.T) {
	t.Parallel()
	w := newWorld()
	f := w.define(devType("Acme", "X1", nil))
	w.link(f, "dcim.devicetype", dt("Acme", "X1"), 0)
	p := w.plan(t)
	check(t, p, nil, []string{
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: blocked [needs manufacturer: needs dcim.manufacturer["Acme"], which NetBox hasn't got and no source read defines]`,
	})
}

func TestPlanBlocksWhatNeedsAConflict(t *testing.T) {
	t.Parallel()
	w := newWorld()
	// NetBox's Dell has the slug DELL's definition gives it.
	w.nb.dell()
	w.define(maker("DELL", "dell"))
	f := w.define(devType("DELL", "X1", nil))
	w.link(f, "dcim.devicetype", dt("DELL", "X1"), 0)
	p := w.plan(t)
	check(t, p, nil, []string{
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="DELL" model:"X1"]: blocked [needs manufacturer: needs dcim.manufacturer["DELL"], which is a conflict]`,
	})
}

func TestPlanUpdatesALinkedObject(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	w.nb.devType(10, "R670")
	w.nb.tmpl(20, 10, "interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t")})
	// Only NetBox has it: left alone.
	w.nb.tmpl(21, 10, "interface", "eth9", map[string]model.Value{"type": model.Choice("1000base-t")})
	f := w.define(devType("Dell", "R670", map[string]model.Value{
		"part_number": model.String("R670-A"),
		"interfaces": model.Children{
			tmpl("interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t"), "mgmt_only": model.Boolean(true)}),
			tmpl("interface", "eth1", map[string]model.Value{"type": model.Choice("10gbase-x-sfpp")}),
		},
	}))
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 10)
	p := w.plan(t)
	check(t, p, []string{
		`1 update dcim.devicetype  #10 link=1 {"part_number":"R670-A"}`,
		`2 create dcim.interfacetemplate interfaces["eth1"] link=1 {"device_type":10,"name":"eth1","type":"10gbase-x-sfpp"}`,
		`3 update dcim.interfacetemplate interfaces["eth0"] #20 link=1 {"mgmt_only":true}`,
	}, []string{
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: update`,
	})
	if p.Operations[0].ETag == "" || len(p.Operations[0].Changes) != 1 {
		t.Errorf("the device type's update has the ETag %q and the changes %v", p.Operations[0].ETag, p.Operations[0].Changes)
	}
	w.settled(t, p)
}

func TestPlanNeedsETags(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	w.nb.devType(10, "R670")
	f := w.define(devType("Dell", "R670", map[string]model.Value{"part_number": model.String("R670-A")}))
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 10)
	in := w.input(t)
	delete(in.ETags, sync.NetBoxObject{Type: "dcim.devicetype", ID: 10})
	if _, err := sync.Plan(in); err == nil || !strings.Contains(err.Error(), "no ETag") {
		t.Errorf("Plan of an object read without its ETag = %v, want it refused", err)
	}
}

// An object NetBox gives no ETag, having neither last_updated nor created,
// can't be written safely, since NetBox checks no If-Match for it: the plan
// blocks what would write it, and plans the rest.
func TestPlanBlocksWritesToObjectsWithoutETags(t *testing.T) {
	t.Parallel()
	const object = `dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: `
	why := func(what string) string {
		return `: NetBox gives ` + what + ` no ETag, since it has neither last_updated nor created, so a change made to it since it was read couldn't be told; editing it in NetBox gives it one]`
	}
	lc := func(n int64) map[string]model.Value {
		return map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(n)}
	}
	for _, tt := range []struct {
		name string
		nb   func(nb *fakeNetBox)
		def  map[string]model.Value
		// id is the NetBox object linked, or 0 for a request.
		id int64
		// none is the object NetBox gives no ETag.
		none    sync.NetBoxObject
		wantOps []string
		want    string
	}{{
		name: "its own update",
		def:  map[string]model.Value{"part_number": model.String("R670-A")},
		id:   10,
		none: sync.NetBoxObject{Type: "dcim.devicetype", ID: 10},
		want: object + `blocked [no_etag ` + why("it"),
	}, {
		// Blocked by the link, the update isn't encoded, nor its ETag
		// asked for.
		name: "a link and its update, said once",
		def:  map[string]model.Value{"part_number": model.String("R670-A")},
		none: sync.NetBoxObject{Type: "dcim.devicetype", ID: 10},
		want: object + `blocked [no_etag ` + why("it"),
	}, {
		// Linking writes nothing to NetBox, but the link's ETag is how
		// applying it tells that the object reviewed is still the same.
		name: "a link alone",
		none: sync.NetBoxObject{Type: "dcim.devicetype", ID: 10},
		want: object + `blocked [no_etag ` + why("it"),
	}, {
		name: "a template's update",
		nb: func(nb *fakeNetBox) {
			nb.tmpl(20, 10, "interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t")})
		},
		def: map[string]model.Value{"interfaces": model.Children{
			tmpl("interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t"), "mgmt_only": model.Boolean(true)}),
		}},
		id:   10,
		none: sync.NetBoxObject{Type: "dcim.interfacetemplate", ID: 20},
		want: object + `blocked [no_etag interfaces["eth0"]` + why(`interfaces["eth0"] (#20)`),
	}, {
		name: "a front port's clear, before its set",
		nb: func(nb *fakeNetBox) {
			nb.tmpl(30, 10, "rearport", "RP1", lc(4))
			fp := lc(1)
			fp["rear_ports"] = model.Children{nbMapping(1, 30, 1)}
			nb.tmpl(40, 10, "frontport", "FP1", fp)
		},
		def: map[string]model.Value{
			"rear_ports":  model.Children{rearPort("RP1", 4)},
			"front_ports": model.Children{frontPort("FP1", 1, mapping(1, "RP1", 2))},
		},
		id:   10,
		none: sync.NetBoxObject{Type: "dcim.frontporttemplate", ID: 40},
		want: object + `blocked [no_etag front_ports["FP1"]` + why(`front_ports["FP1"] (#40)`),
	}, {
		name: "nothing it doesn't write",
		nb: func(nb *fakeNetBox) {
			nb.tmpl(20, 10, "interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t")})
		},
		def: map[string]model.Value{"interfaces": model.Children{
			tmpl("interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t")}),
			tmpl("interface", "eth1", map[string]model.Value{"type": model.Choice("1000base-t")}),
		}},
		id: 10,
		// Neither the device type, a template's parent, nor its other
		// template is written.
		none:    sync.NetBoxObject{Type: "dcim.devicetype", ID: 10},
		wantOps: []string{`1 create dcim.interfacetemplate interfaces["eth1"] link=1 {"device_type":10,"name":"eth1","type":"1000base-t"}`},
		want:    object + `update`,
	}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			w.nb.dell()
			w.nb.devType(10, "R670")
			if tt.nb != nil {
				tt.nb(w.nb)
			}
			f := w.define(devType("Dell", "R670", tt.def))
			w.link(f, "dcim.devicetype", dt("Dell", "R670"), tt.id)
			in := w.input(t)
			delete(in.ETags, tt.none)
			in.NoETags = map[sync.NetBoxObject]bool{tt.none: true}
			p, err := sync.Plan(in)
			if err != nil {
				t.Fatal(err)
			}
			check(t, p, tt.wantOps, []string{tt.want})
		})
	}
}

func TestPlanClearsThenSetsMappings(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	w.nb.devType(10, "R670")
	lc := func(n int64) map[string]model.Value {
		return map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(n)}
	}
	w.nb.tmpl(30, 10, "rearport", "RP1", lc(4))
	w.nb.tmpl(31, 10, "rearport", "RP2", lc(1))
	// Its first mapping moves to RP1's second position, its second, which
	// only NetBox has, stays; it shrinks to the two.
	fp1 := lc(4)
	fp1["rear_ports"] = model.Children{nbMapping(1, 30, 1), nbMapping(2, 30, 3)}
	w.nb.tmpl(40, 10, "frontport", "FP1", fp1)
	// No mappings in NetBox: one PATCH.
	w.nb.tmpl(41, 10, "frontport", "FP2", lc(1))
	f := w.define(devType("Dell", "R670", map[string]model.Value{
		"rear_ports":  model.Children{rearPort("RP1", 4), rearPort("RP2", 1)},
		"front_ports": model.Children{frontPort("FP1", 2, mapping(1, "RP1", 2)), frontPort("FP2", 1, mapping(1, "RP2", 1))},
	}))
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 10)
	p := w.plan(t)
	check(t, p, []string{
		`1 update dcim.frontporttemplate front_ports["FP1"] #40 link=1 {"rear_ports":[]}`,
		`2 update dcim.frontporttemplate front_ports["FP1"] #40 etag_from=1 link=1 {"positions":2,"rear_ports":[{"position":1,"rear_port":30,"rear_port_position":2},{"position":2,"rear_port":30,"rear_port_position":3}]}`,
		`3 update dcim.frontporttemplate front_ports["FP2"] #41 link=1 {"rear_ports":[{"position":1,"rear_port":31,"rear_port_position":1}]}`,
	}, []string{
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: update`,
	})
	// The clear records what NetBox had, and so does a set with no clear
	// before it, which NetBox had none for.
	for k, want := range map[int][]string{
		0: {`front_ports["FP1"].rear_ports: [{"position":1,"rear_port":{"id":30},"rear_port_position":1},{"position":2,"rear_port":{"id":30},"rear_port_position":3}] → []`},
		// The set after a clear records only what changes.
		1: {`front_ports["FP1"].positions: 4 → 2`, `front_ports["FP1"].rear_ports[1].rear_port_position: 1 → 2`},
		2: {
			`front_ports["FP2"].rear_ports: [] → [{"position":1,"rear_port":{"name":"RP2"},"rear_port_position":1}]`,
			`front_ports["FP2"].rear_ports[1]: false → true`,
		},
	} {
		if diff := cmp.Diff(want, changesText(t, p.Operations[k])); diff != "" {
			t.Errorf("operation %d's changes (-want +got):\n%s", k+1, diff)
		}
	}
	w.settled(t, p)
}

// changesText writes an operation's changes, one to a line.
func changesText(t *testing.T, op sync.Operation) []string {
	t.Helper()
	var out []string
	for _, c := range op.Changes {
		before, err := json.Marshal(c.Before)
		if err != nil {
			t.Fatal(err)
		}
		after, err := json.Marshal(c.After)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s: %s → %s", c.Path, before, after))
	}
	return out
}

func TestPlanLinksARequestWhoseObjectAppeared(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	w.nb.devType(10, "R670")
	f := w.define(devType("Dell", "R670", map[string]model.Value{"part_number": model.String("P")}))
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 0)
	p := w.plan(t)
	check(t, p, []string{
		`1 link dcim.devicetype  #10 link=1`,
		`2 update dcim.devicetype  #10 link=1 {"part_number":"P"}`,
	}, []string{
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: link`,
	})
	w.settled(t, p)
}

func TestPlanBlocksMappingsNetBoxWouldRefuse(t *testing.T) {
	t.Parallel()
	lc := func(n int64) map[string]model.Value {
		return map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(n)}
	}
	for _, tt := range []struct {
		name string
		nb   func(nb *fakeNetBox)
		def  map[string]model.Value
		want string
	}{{
		name: "a rear position a port the plan keeps holds",
		nb: func(nb *fakeNetBox) {
			fp := lc(1)
			fp["rear_ports"] = model.Children{nbMapping(1, 30, 1)}
			nb.tmpl(40, 10, "frontport", "FP1", fp)
		},
		def: map[string]model.Value{
			"rear_ports":  model.Children{rearPort("RP1", 1)},
			"front_ports": model.Children{frontPort("FP2", 1, mapping(1, "RP1", 1))},
		},
		want: `blocked [mappings front_ports["FP2"].rear_ports[1]: front_ports["FP2"].rear_ports[1] maps a rear port position that front_ports["FP1"] maps too, which NetBox refuses]`,
	}, {
		name: "a rear port shrinking below the mappings it keeps",
		nb: func(nb *fakeNetBox) {
			fp := lc(2)
			fp["rear_ports"] = model.Children{nbMapping(1, 30, 1), nbMapping(2, 30, 2)}
			nb.tmpl(40, 10, "frontport", "FP1", fp)
		},
		def:  map[string]model.Value{"rear_ports": model.Children{rearPort("RP1", 1)}},
		want: `blocked [mappings rear_ports["RP1"]: the positions of rear_ports["RP1"] would drop to 1, below the 2 mappings of it that stay]`,
	}, {
		name: "a rear port shrinking below the mappings of a port created",
		nb:   func(*fakeNetBox) {},
		def: map[string]model.Value{
			"rear_ports":  model.Children{rearPort("RP1", 1)},
			"front_ports": model.Children{frontPort("FP1", 2, mapping(1, "RP1", 1), mapping(2, "RP1", 2))},
		},
		want: `blocked [mappings rear_ports["RP1"]: the positions of rear_ports["RP1"] would drop to 1, below the 2 mappings of it that stay]`,
	}, {
		name: "a front port shrinking below the mappings it keeps",
		nb: func(nb *fakeNetBox) {
			fp := lc(2)
			fp["rear_ports"] = model.Children{nbMapping(1, 30, 1), nbMapping(2, 30, 2)}
			nb.tmpl(40, 10, "frontport", "FP1", fp)
		},
		// Its mappings left to NetBox.
		def:  map[string]model.Value{"front_ports": model.Children{tmpl("frontport", "FP1", lc(1))}},
		want: `blocked [mappings front_ports["FP1"]: the positions of front_ports["FP1"] would drop to 1, below the 2 mappings it keeps]`,
	}, {
		name: "a rear position a set sends back twice",
		nb: func(nb *fakeNetBox) {
			fp := lc(2)
			fp["rear_ports"] = model.Children{nbMapping(1, 30, 1), nbMapping(2, 30, 2)}
			nb.tmpl(40, 10, "frontport", "FP1", fp)
		},
		// Its second position moves to the rear position its first, which
		// only NetBox has, keeps.
		def: map[string]model.Value{
			"rear_ports":  model.Children{rearPort("RP1", 2)},
			"front_ports": model.Children{frontPort("FP1", 2, mapping(2, "RP1", 1))},
		},
		want: `blocked [mappings front_ports["FP1"]: front_ports["FP1"] maps a rear port position that front_ports["FP1"].rear_ports[2] maps too, which NetBox refuses]`,
	}, {
		name: "a rear position a set takes from NetBox",
		nb: func(nb *fakeNetBox) {
			nb.tmpl(31, 10, "rearport", "RP2", lc(2))
			fp1 := lc(1)
			fp1["rear_ports"] = model.Children{nbMapping(1, 30, 2)}
			nb.tmpl(40, 10, "frontport", "FP1", fp1)
			fp2 := lc(1)
			fp2["rear_ports"] = model.Children{nbMapping(1, 31, 2)}
			nb.tmpl(41, 10, "frontport", "FP2", fp2)
		},
		// FP1 moves to RP2, leaving its rear position, 2, to NetBox: FP2
		// holds RP2's second position.
		def: map[string]model.Value{
			"rear_ports": model.Children{rearPort("RP1", 2), rearPort("RP2", 2)},
			"front_ports": model.Children{frontPort("FP1", 1, model.Object{Type: "dcim.porttemplatemapping", Fields: map[string]model.Value{
				"position": model.Integer(1), "rear_port": ref("dcim.rearporttemplate", "RP2"),
			}})},
		},
		want: `blocked [mappings front_ports["FP1"].rear_ports[1]: front_ports["FP1"].rear_ports[1] maps a rear port position that front_ports["FP2"] maps too, which NetBox refuses]`,
	}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			w.nb.dell()
			w.nb.devType(10, "R670")
			w.nb.tmpl(30, 10, "rearport", "RP1", lc(2))
			tt.nb(w.nb)
			f := w.define(devType("Dell", "R670", tt.def))
			w.link(f, "dcim.devicetype", dt("Dell", "R670"), 10)
			p := w.plan(t)
			check(t, p, nil, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: ` + tt.want})
		})
	}
}

func TestPlanReports(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	f := w.define(devType("Dell", "R670", nil))
	// Linked, but NetBox hasn't got it.
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 99)
	p := w.plan(t)
	check(t, p, nil, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: missing`})
}

func TestPlanReportsWhatTwoLinksClaim(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	w.link(w.define(devType("Dell", "R670", nil)), "dcim.devicetype", dt("Dell", "R670"), 0)
	w.link(w.define(from("other", devType("Dell", "R670", nil))), "dcim.devicetype", dt("Dell", "R670"), 0)
	check(t, w.plan(t), nil, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: conflict`})
}

func TestPlanDropsAPrerequisiteNothingPlannedNeeds(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.define(maker("Acme", "acme"))
	// Its name is longer than NetBox takes.
	f := w.define(devType("Acme", "X1", map[string]model.Value{
		"interfaces": model.Children{tmpl("interface", strings.Repeat("e", 65), map[string]model.Value{"type": model.Choice("1000base-t")})},
	}))
	w.link(f, "dcim.devicetype", dt("Acme", "X1"), 0)
	// Its name is refused, and not reported left out too; Acme isn't
	// created.
	check(t, w.plan(t), nil, []string{
		`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: blocked [invalid interfaces["` + strings.Repeat("e", 65) + `"]: name: has 65 characters, more than 64]`,
	})
}

// from moves a definition to another source.
func from(source string, d compare.Definition) compare.Definition {
	d.Source = source
	return d
}

// withField is dcim's specs, with one of a type's fields changed.
func withField(typ, name string, change func(*model.Field)) []*model.Spec {
	specs := dcim.Specs()
	for i, s := range specs {
		if s.Type != typ {
			continue
		}
		c := *s
		c.Fields = slices.Clone(s.Fields)
		change(c.Field(name))
		specs[i] = &c
	}
	return specs
}

func TestPlanChoosesWhereAPrerequisiteComesFrom(t *testing.T) {
	t.Parallel()
	x1, x2 := dt("Acme", "X1"), dt("Acme", "X2")
	for _, tt := range []struct {
		name string
		defs []compare.Definition
		// requested are the device types requested, by definition.
		requested   []int
		wantOps     []string
		wantActions []string
	}{{
		name:      "the needing object's source's",
		defs:      []compare.Definition{maker("Acme", "acme"), from("other", maker("Acme", "acme-other")), devType("Acme", "X1", nil)},
		requested: []int{2},
		wantOps: []string{
			`1 create dcim.manufacturer  new_link=lib {"name":"Acme","slug":"acme"}`,
			`2 create dcim.devicetype  link=1 {"manufacturer":{"$operation":1},"model":"X1","slug":"x1","u_height":1,"is_full_depth":false}`,
		},
		wantActions: []string{
			`dcim.manufacturer map[name:"Acme"]: create`,
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: create`,
		},
	}, {
		name:      "the only source's, where the needing object's hasn't got it",
		defs:      []compare.Definition{from("other", maker("Acme", "acme")), devType("Acme", "X1", nil)},
		requested: []int{1},
		wantOps: []string{
			`1 create dcim.manufacturer  new_link=other {"name":"Acme","slug":"acme"}`,
			`2 create dcim.devicetype  link=1 {"manufacturer":{"$operation":1},"model":"X1","slug":"x1","u_height":1,"is_full_depth":false}`,
		},
		wantActions: []string{
			`dcim.manufacturer map[name:"Acme"]: create`,
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: create`,
		},
	}, {
		name: "the first needing object's, where the sources define it alike",
		defs: []compare.Definition{
			maker("Acme", "acme"), from("other", maker("Acme", "acme")), devType("Acme", "X1", nil), from("other", devType("Acme", "X2", nil)),
		},
		requested: []int{2, 3},
		wantOps: []string{
			`1 create dcim.manufacturer  new_link=lib {"name":"Acme","slug":"acme"}`,
			`2 create dcim.devicetype  link=1 {"manufacturer":{"$operation":1},"model":"X1","slug":"x1","u_height":1,"is_full_depth":false}`,
			`3 create dcim.devicetype  link=2 {"manufacturer":{"$operation":1},"model":"X2","slug":"x2","u_height":1,"is_full_depth":false}`,
		},
		wantActions: []string{
			`dcim.manufacturer map[name:"Acme"]: create`,
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: create`,
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X2"]: create`,
		},
	}, {
		name: "none, where the needing objects' sources define it differently",
		defs: []compare.Definition{
			maker("Acme", "acme"), from("other", maker("Acme", "acme-other")), devType("Acme", "X1", nil), from("other", devType("Acme", "X2", nil)),
		},
		requested: []int{2, 3},
		wantActions: []string{
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: blocked [needs manufacturer: needs dcim.manufacturer["Acme"], which the needing objects' sources define differently (lib and other): import it from one]`,
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X2"]: blocked [needs manufacturer: needs dcim.manufacturer["Acme"], which the needing objects' sources define differently (lib and other): import it from one]`,
		},
	}, {
		name:      "none, where the needing object's source defines it twice",
		defs:      []compare.Definition{maker("Acme", "acme"), maker("Acme", "acme-2"), from("other", maker("Acme", "acme")), devType("Acme", "X1", nil)},
		requested: []int{3},
		wantActions: []string{
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: blocked [needs manufacturer: needs dcim.manufacturer["Acme"], which lib defines more than once]`,
		},
	}, {
		name:      "none, where only other sources define it",
		defs:      []compare.Definition{maker("Acme", "acme"), from("other", maker("Acme", "acme")), from("third", devType("Acme", "X1", nil))},
		requested: []int{2},
		wantActions: []string{
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: blocked [needs manufacturer: needs dcim.manufacturer["Acme"], which several sources define, but not the needing object's: import it from one]`,
		},
	}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			follows := make([]store.Follows, len(tt.defs))
			for i, d := range tt.defs {
				follows[i] = w.define(d)
			}
			for _, i := range tt.requested {
				identity := x1
				if tt.defs[i].Identity["model"] == model.String("X2") {
					identity = x2
				}
				w.link(follows[i], "dcim.devicetype", identity, 0)
			}
			p := w.plan(t)
			check(t, p, tt.wantOps, tt.wantActions)
			if len(tt.wantOps) > 0 {
				w.settled(t, p)
			}
		})
	}
}

func TestPlanBlocksWhatNeedsWhatItCantCreate(t *testing.T) {
	t.Parallel()
	const blocked = `dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: blocked [needs manufacturer: `
	for _, tt := range []struct {
		name  string
		setUp func(w *world)
		want  []string
	}{{
		name: "a manufacturer two requests claim",
		setUp: func(w *world) {
			identity := map[string]model.Value{"name": model.String("Acme")}
			w.link(w.define(maker("Acme", "acme")), "dcim.manufacturer", identity, 0)
			w.link(w.define(from("other", maker("Acme", "acme"))), "dcim.manufacturer", identity, 0)
		},
		want: []string{
			`dcim.manufacturer map[name:"Acme"]: conflict`,
			blocked + `needs dcim.manufacturer["Acme"], which is a conflict]`,
		},
	}, {
		name: "a manufacturer linked to an object NetBox no longer has",
		setUp: func(w *world) {
			w.link(w.define(maker("Acme", "acme")), "dcim.manufacturer", map[string]model.Value{"name": model.String("Acme")}, 99)
		},
		want: []string{
			`dcim.manufacturer map[name:"Acme"]: missing`,
			blocked + `needs dcim.manufacturer["Acme"], whose link #1 names an object NetBox no longer has]`,
		},
	}, {
		name: "a manufacturer a link the plan doesn't cover claims",
		setUp: func(w *world) {
			w.link(store.Follows{Source: "other", Path: "acme.yaml"}, "dcim.manufacturer", map[string]model.Value{"name": model.String("Acme")}, 0)
		},
		want: []string{blocked + `needs dcim.manufacturer["Acme"], which request #1 claims, but this plan doesn't cover: plan it too]`},
	}, {
		// The source read defines it too, but a request following another
		// claims it: creating it would link it twice.
		name: "a manufacturer a source read defines, which a link the plan doesn't cover claims",
		setUp: func(w *world) {
			w.define(maker("Acme", "acme"))
			w.link(store.Follows{Source: "other", Path: "acme.yaml"}, "dcim.manufacturer", map[string]model.Value{"name": model.String("Acme")}, 0)
		},
		want: []string{blocked + `needs dcim.manufacturer["Acme"], which request #1 claims, but this plan doesn't cover: plan it too]`},
	}, {
		name: "a manufacturer that is blocked itself",
		setUp: func(w *world) {
			w.define(maker("Acme", "acme!"))
		},
		want: []string{
			// Its slug is refused, and not reported left out too.
			`dcim.manufacturer map[name:"Acme"]: blocked [invalid slug: slug: "acme!" doesn't match [-a-zA-Z0-9_]+]`,
			blocked + `needs dcim.manufacturer["Acme"], which is blocked]`,
		},
	}, {
		name: "a manufacturer NetBox holds twice",
		setUp: func(w *world) {
			for _, id := range []int64{1, 2} {
				w.nb.add(compare.Observed{ID: id, Object: model.Object{Type: "dcim.manufacturer", Fields: map[string]model.Value{
					"name": model.String("Acme"), "slug": model.String(fmt.Sprintf("acme-%d", id)), "description": model.String(""), "comments": model.String(""),
				}}})
			}
		},
		// compare makes a reference NetBox holds several of a conflict.
		want: []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Acme" model:"X1"]: conflict`},
	}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			tt.setUp(w)
			w.link(w.define(devType("Acme", "X1", nil)), "dcim.devicetype", dt("Acme", "X1"), 0)
			check(t, w.plan(t), nil, tt.want)
		})
	}
}

func TestPlanOrdersTemplatesByTheirReferences(t *testing.T) {
	t.Parallel()
	iface := func(name, parent string) model.Object {
		fields := map[string]model.Value{"type": model.Choice("1000base-t")}
		if parent != "" {
			fields["parent"] = ref("dcim.interfacetemplate", parent)
		}
		return tmpl("interface", name, fields)
	}
	t.Run("a template after the one it refers to", func(t *testing.T) {
		t.Parallel()
		w := newWorld()
		w.nb.dell()
		f := w.define(devType("Dell", "R670", map[string]model.Value{"interfaces": model.Children{iface("a1", "b0"), iface("b0", "")}}))
		w.link(f, "dcim.devicetype", dt("Dell", "R670"), 0)
		p := w.plan(t)
		check(t, p, []string{
			`1 create dcim.devicetype  link=1 {"manufacturer":1,"model":"R670","slug":"r670","u_height":1,"is_full_depth":false}`,
			`2 create dcim.interfacetemplate interfaces["b0"] link=1 {"device_type":{"$operation":1},"name":"b0","type":"1000base-t"}`,
			`3 create dcim.interfacetemplate interfaces["a1"] link=1 {"device_type":{"$operation":1},"name":"a1","type":"1000base-t","parent":{"$operation":2}}`,
		}, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: create`})
	})
	t.Run("a new front port after the rear port positions it maps are added to", func(t *testing.T) {
		t.Parallel()
		w := newWorld()
		w.nb.dell()
		w.nb.devType(10, "R670")
		w.nb.tmpl(30, 10, "rearport", "RP1", map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(2)})
		f := w.define(devType("Dell", "R670", map[string]model.Value{
			"rear_ports":  model.Children{rearPort("RP1", 4)},
			"front_ports": model.Children{frontPort("FP1", 1, mapping(1, "RP1", 3))},
		}))
		w.link(f, "dcim.devicetype", dt("Dell", "R670"), 10)
		p := w.plan(t)
		// PortMappingBase.clean, which NetBox's UI and import run, refuses
		// a mapping beyond its rear port's positions.
		check(t, p, []string{
			`1 update dcim.rearporttemplate rear_ports["RP1"] #30 link=1 {"positions":4}`,
			`2 create dcim.frontporttemplate front_ports["FP1"] link=1 {"device_type":10,"name":"FP1","type":"lc","positions":1,"rear_ports":[{"position":1,"rear_port":30,"rear_port_position":3}]}`,
		}, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: update`})
		w.settled(t, p)
	})
	t.Run("a rear port's update after a template it refers to", func(t *testing.T) {
		t.Parallel()
		// No rear port refers to another template in NetBox 4.7, but one
		// that did would wait for it to be created, though a front port
		// created first could then map a position it adds.
		specs := dcim.Specs()
		outlet := model.SpecOf(specs, "dcim.poweroutlettemplate")
		for i, s := range specs {
			if s.Type == "dcim.rearporttemplate" {
				c := *s
				c.Fields = append(slices.Clone(s.Fields), *outlet.Field("power_port"))
				specs[i] = &c
			}
		}
		w := newWorld()
		w.specs, w.nb = specs, newFakeNetBox(specs)
		w.nb.dell()
		w.nb.devType(10, "R670")
		w.nb.tmpl(30, 10, "rearport", "RP1", map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(2)})
		w.nb.tmpl(41, 10, "frontport", "FP2", map[string]model.Value{
			"type": model.Choice("lc"), "positions": model.Integer(1), "rear_ports": model.Children{nbMapping(1, 30, 2)},
		})
		rp := rearPort("RP1", 4)
		rp.Fields["power_port"] = ref("dcim.powerporttemplate", "PSU1")
		f := w.define(devType("Dell", "R670", map[string]model.Value{
			"power_ports": model.Children{tmpl("powerport", "PSU1", map[string]model.Value{"type": model.Choice("iec-60320-c14")})},
			"rear_ports":  model.Children{rp},
			"front_ports": model.Children{frontPort("FP1", 1, mapping(1, "RP1", 1)), frontPort("FP2", 1, mapping(1, "RP1", 4))},
		}))
		w.link(f, "dcim.devicetype", dt("Dell", "R670"), 10)
		p := w.plan(t)
		// Still before the sets of mappings, which may need what it adds.
		check(t, p, []string{
			`1 update dcim.frontporttemplate front_ports["FP2"] #41 link=1 {"rear_ports":[]}`,
			`2 create dcim.powerporttemplate power_ports["PSU1"] link=1 {"device_type":10,"name":"PSU1","type":"iec-60320-c14"}`,
			`3 create dcim.frontporttemplate front_ports["FP1"] link=1 {"device_type":10,"name":"FP1","type":"lc","positions":1,"rear_ports":[{"position":1,"rear_port":30,"rear_port_position":1}]}`,
			`4 update dcim.rearporttemplate rear_ports["RP1"] #30 link=1 {"positions":4,"power_port":{"$operation":2}}`,
			`5 update dcim.frontporttemplate front_ports["FP2"] #41 etag_from=1 link=1 {"rear_ports":[{"position":1,"rear_port":30,"rear_port_position":4}]}`,
		}, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: update`})
		w.settled(t, p)
	})
	t.Run("none, where they refer to each other", func(t *testing.T) {
		t.Parallel()
		w := newWorld()
		w.nb.dell()
		f := w.define(devType("Dell", "R670", map[string]model.Value{"interfaces": model.Children{iface("a1", "b0"), iface("b0", "a1")}}))
		w.link(f, "dcim.devicetype", dt("Dell", "R670"), 0)
		check(t, w.plan(t), nil, []string{
			`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: blocked [cycle interfaces["a1"]: interfaces["a1"] refers to templates that refer back to it, in a cycle, so none of them can be created first]`,
		})
	})
}

func TestPlanBlocksWhatNetBoxWouldRefuse(t *testing.T) {
	t.Parallel()
	const object = `dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: `
	for _, tt := range []struct {
		name  string
		specs []*model.Spec
		nb    func(nb *fakeNetBox)
		def   map[string]model.Value
		// id is the NetBox object linked, or 0 for a request.
		id   int64
		want string
	}{{
		name: "a template NetBox holds twice",
		nb: func(nb *fakeNetBox) {
			nb.tmpl(20, 10, "interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t")})
			nb.tmpl(22, 10, "interface", "eth0", map[string]model.Value{"type": model.Choice("1000base-t")})
		},
		def: map[string]model.Value{"interfaces": model.Children{tmpl("interface", "eth0", map[string]model.Value{"mgmt_only": model.Boolean(true)})}},
		id:  10,
		// compare makes it a conflict; a definition holding one twice it
		// refuses.
		want: `conflict`,
	}, {
		name: "a mapping NetBox holds twice",
		nb: func(nb *fakeNetBox) {
			nb.tmpl(30, 10, "rearport", "RP1", map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(2)})
			// NetBox's unique constraints don't allow it.
			nb.tmpl(40, 10, "frontport", "FP1", map[string]model.Value{
				"type": model.Choice("lc"), "positions": model.Integer(1),
				"rear_ports": model.Children{nbMapping(1, 30, 1), nbMapping(1, 30, 2)},
			})
		},
		def: map[string]model.Value{
			"rear_ports":  model.Children{rearPort("RP1", 2)},
			"front_ports": model.Children{frontPort("FP1", 2, mapping(2, "RP1", 2))},
		},
		id:   10,
		want: `conflict`,
	}, {
		name: "a field NetBox requires, left out",
		def:  map[string]model.Value{"interfaces": model.Children{tmpl("interface", "eth1", nil)}},
		id:   10,
		want: `blocked [required interfaces["eth1"]: interfaces["eth1"] leaves out type, which NetBox requires]`,
	}, {
		name: "a value NetBox refuses, to create",
		def:  map[string]model.Value{"part_number": model.String(strings.Repeat("p", 51))},
		want: `blocked [invalid part_number: part_number: has 51 characters, more than 50]`,
	}, {
		name: "a value NetBox refuses, to update",
		def:  map[string]model.Value{"part_number": model.String(strings.Repeat("p", 51))},
		id:   10,
		want: `blocked [invalid part_number: part_number: has 51 characters, more than 50]`,
	}, {
		name:  "a field NetBox can't change once it is created",
		specs: withField("dcim.devicetype", "part_number", func(f *model.Field) { f.CreateOnly = true }),
		def:   map[string]model.Value{"part_number": model.String("P")},
		id:    10,
		want:  `blocked [create_only part_number: part_number differs, which NetBox can't change once it is created]`,
	}, {
		name:  "a field NetBox sets itself",
		specs: withField("dcim.devicetype", "part_number", func(f *model.Field) { f.ReadOnly = true }),
		def:   map[string]model.Value{"part_number": model.String("P")},
		want:  `blocked [invalid part_number: part_number is read-only]`,
	}} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			if tt.specs != nil {
				w.specs, w.nb = tt.specs, newFakeNetBox(tt.specs)
			}
			w.nb.dell()
			if tt.id != 0 {
				w.nb.devType(tt.id, "R670")
			}
			if tt.nb != nil {
				tt.nb(w.nb)
			}
			w.link(w.define(devType("Dell", "R670", tt.def)), "dcim.devicetype", dt("Dell", "R670"), tt.id)
			check(t, w.plan(t), nil, []string{object + tt.want})
		})
	}
}

func TestPlanTakesChoicesANetBoxMayHaveBeenGiven(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	// Not among NetBox's choices, but an administrator may have added it
	// (FIELD_CHOICES).
	f := w.define(devType("Dell", "R670", map[string]model.Value{"airflow": model.Choice("sideways")}))
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 0)
	check(t, w.plan(t), []string{
		`1 create dcim.devicetype  link=1 {"manufacturer":1,"model":"R670","slug":"r670","u_height":1,"is_full_depth":false,"airflow":"sideways"}`,
	}, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: create`})
}

func TestPlanSendsBackTheFieldsAMappingLeavesOut(t *testing.T) {
	t.Parallel()
	w := newWorld()
	w.nb.dell()
	w.nb.devType(10, "R670")
	lc := map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(2)}
	w.nb.tmpl(30, 10, "rearport", "RP1", lc)
	w.nb.tmpl(31, 10, "rearport", "RP2", lc)
	w.nb.tmpl(40, 10, "frontport", "FP1", map[string]model.Value{
		"type": model.Choice("lc"), "positions": model.Integer(1), "rear_ports": model.Children{nbMapping(1, 30, 2)},
	})
	// It moves to RP2, leaving the rear position to NetBox.
	moved := model.Object{Type: "dcim.porttemplatemapping", Fields: map[string]model.Value{
		"position": model.Integer(1), "rear_port": ref("dcim.rearporttemplate", "RP2"),
	}}
	f := w.define(devType("Dell", "R670", map[string]model.Value{
		"rear_ports":  model.Children{rearPort("RP1", 2), rearPort("RP2", 2)},
		"front_ports": model.Children{frontPort("FP1", 1, moved)},
	}))
	w.link(f, "dcim.devicetype", dt("Dell", "R670"), 10)
	p := w.plan(t)
	check(t, p, []string{
		`1 update dcim.frontporttemplate front_ports["FP1"] #40 link=1 {"rear_ports":[]}`,
		`2 update dcim.frontporttemplate front_ports["FP1"] #40 etag_from=1 link=1 {"rear_ports":[{"position":1,"rear_port":31,"rear_port_position":2}]}`,
	}, []string{`dcim.devicetype map[manufacturer:dcim.manufacturer name="Dell" model:"R670"]: update`})
	w.settled(t, p)
}
