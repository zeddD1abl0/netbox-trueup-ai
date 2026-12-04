package sync_test

import (
	"fmt"
	"testing"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
)

// gen draws choices from a fuzzer's bytes, and zeros once they run out.
type gen struct {
	data []byte
}

func (g *gen) n(max int) int {
	if len(g.data) == 0 || max <= 1 {
		return 0
	}
	b := g.data[0]
	g.data = g.data[1:]
	return int(b) % max
}

func (g *gen) bit() bool { return g.n(2) == 1 }

var ifTypes = []string{"1000base-t", "10gbase-x-sfpp", "virtual"}

// templates draws a device type's templates, as a definition gives them.
func (g *gen) templates() map[string]model.Value {
	out := map[string]model.Value{}
	rears := g.n(4)
	if rears > 0 {
		var rp model.Children
		for j := 1; j <= rears; j++ {
			rp = append(rp, rearPort(fmt.Sprintf("RP%d", j), int64(1+g.n(4))))
		}
		out["rear_ports"] = rp
		var fp model.Children
		for j := 1; j <= g.n(4); j++ {
			positions := 1 + g.n(4)
			var mappings []model.Object
			for k := 1; k <= g.n(positions+1); k++ {
				mappings = append(mappings, mapping(int64(k), fmt.Sprintf("RP%d", 1+g.n(rears)), int64(1+g.n(4))))
			}
			fp = append(fp, frontPort(fmt.Sprintf("FP%d", j), int64(positions), mappings...))
		}
		if len(fp) > 0 {
			out["front_ports"] = fp
		}
	}
	var ifs model.Children
	for j := 1; j <= g.n(3); j++ {
		f := map[string]model.Value{"type": model.Choice(ifTypes[g.n(len(ifTypes))])}
		if g.bit() {
			f["mgmt_only"] = model.Boolean(g.bit())
		}
		ifs = append(ifs, tmpl("interface", fmt.Sprintf("eth%d", j), f))
	}
	if len(ifs) > 0 {
		out["interfaces"] = ifs
	}
	psus := g.n(3)
	if psus > 0 {
		var pp, po model.Children
		for j := 1; j <= psus; j++ {
			pp = append(pp, tmpl("powerport", fmt.Sprintf("PSU%d", j), map[string]model.Value{"type": model.Choice("iec-60320-c14")}))
		}
		for j := 1; j <= g.n(3); j++ {
			f := map[string]model.Value{"type": model.Choice("iec-60320-c13")}
			if g.bit() {
				f["power_port"] = ref("dcim.powerporttemplate", fmt.Sprintf("PSU%d", 1+g.n(psus)))
			}
			po = append(po, tmpl("poweroutlet", fmt.Sprintf("O%d", j), f))
		}
		out["power_ports"] = pp
		if len(po) > 0 {
			out["power_outlets"] = po
		}
	}
	if g.bit() {
		out["part_number"] = model.String(fmt.Sprintf("P%d", g.n(3)))
	}
	return out
}

// netbox draws the templates NetBox holds of device type #dt, from IDs
// next on, as NetBox would hold them: each rear position mapped once at
// most, and no more mappings than a port's positions.
func (g *gen) netbox(nb *fakeNetBox, dt int64, next *int64) {
	id := func() int64 { *next++; return *next }
	lc := func(n int) map[string]model.Value {
		return map[string]model.Value{"type": model.Choice("lc"), "positions": model.Integer(n)}
	}
	var rears []int64
	rearPositions := map[int64]int{}
	for j := 1; j <= g.n(4); j++ {
		r := id()
		n := 1 + g.n(4)
		nb.tmpl(r, dt, "rearport", fmt.Sprintf("RP%d", j), lc(n))
		rears = append(rears, r)
		rearPositions[r] = n
	}
	used := map[string]bool{}
	for j := 1; j <= g.n(4); j++ {
		positions := 1 + g.n(4)
		fields := lc(positions)
		var mappings model.Children
		for k := 1; k <= g.n(positions+1) && len(rears) > 0; k++ {
			r := rears[g.n(len(rears))]
			rp := 1 + g.n(rearPositions[r])
			if key := fmt.Sprint(r, rp); !used[key] {
				used[key] = true
				mappings = append(mappings, nbMapping(int64(k), r, int64(rp)))
			}
		}
		fields["rear_ports"] = mappings
		nb.tmpl(id(), dt, "frontport", fmt.Sprintf("FP%d", j), fields)
	}
	for j := 1; j <= g.n(3); j++ {
		nb.tmpl(id(), dt, "interface", fmt.Sprintf("eth%d", j), map[string]model.Value{"type": model.Choice(ifTypes[g.n(len(ifTypes))])})
	}
	var psus []int64
	for j := 1; j <= g.n(3); j++ {
		p := id()
		nb.tmpl(p, dt, "powerport", fmt.Sprintf("PSU%d", j), map[string]model.Value{"type": model.Choice("iec-60320-c14")})
		psus = append(psus, p)
	}
	for j := 1; j <= g.n(3); j++ {
		f := map[string]model.Value{"type": model.Choice("iec-60320-c13")}
		if len(psus) > 0 && g.bit() {
			f["power_port"] = model.Reference{Type: "dcim.powerporttemplate", ID: psus[g.n(len(psus))]}
		}
		nb.tmpl(id(), dt, "poweroutlet", fmt.Sprintf("O%d", j), f)
	}
}

// FuzzPlan checks, for definitions, links and NetBoxes drawn at random,
// that a plan's operations are in an order NetBox takes, that the fake
// NetBox takes all of them, that planning again once they are applied plans
// nothing, and that the same input gives the same plan.
func FuzzPlan(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{1, 1, 2, 0, 1, 3, 2, 1, 3, 1, 0, 2, 2, 1, 1, 0, 3, 3, 2, 1, 1, 1, 2, 2, 0, 1, 3, 1, 2})
	f.Add([]byte{2, 0, 1, 1, 0, 0, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1})
	f.Add([]byte{0, 2, 1, 2, 2, 1, 0, 1, 2, 3, 0, 1, 2, 3, 3, 2, 1, 0, 3, 2, 1, 0, 0, 1, 1, 2, 2, 3, 3, 0, 1, 2, 3, 0, 1, 2})
	f.Fuzz(func(t *testing.T, data []byte) {
		g := &gen{data: data}
		w := newWorld()
		w.nb.dell()
		if g.bit() {
			acme := w.define(maker("Acme", "acme"))
			if g.bit() {
				w.link(acme, "dcim.manufacturer", map[string]model.Value{"name": model.String("Acme")}, 0)
			}
		}
		next := int64(100)
		for i := range 1 + g.n(3) {
			mk := []string{"Dell", "Acme", "Zeta"}[g.n(3)]
			name := fmt.Sprintf("M%d", i)
			follows := w.define(devType(mk, name, g.templates()))
			var id int64
			if mk == "Dell" && g.bit() {
				next++
				id = next
				w.nb.devType(id, name)
				g.netbox(w.nb, id, &next)
			}
			switch g.n(3) {
			case 0:
				w.link(follows, "dcim.devicetype", dt(mk, name), id)
			case 1:
				w.link(follows, "dcim.devicetype", dt(mk, name), 0)
			}
		}
		p := w.plan(t)
		if again := w.plan(t); opsText(again) != opsText(p) {
			t.Fatalf("planning twice gives two plans:\n%s\n%s", opsText(p), opsText(again))
		}
		w.settled(t, p)
	})
}
