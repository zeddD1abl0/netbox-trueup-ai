package apply

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/storetest"
)

func all(result string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = result
	}
	return out
}

// A plan applied in main: each operation in order, the interfaces created
// in one request, placeholders replaced by the IDs the creates gave, the
// front port's mappings set with the ETag its clear gave, every write with
// the plan's changelog message, and the links the writes make.
func TestApply(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	a := h.applier(h.s)
	var progress []string
	a.Progress = func(p Progress) {
		progress = append(progress, fmt.Sprintf("%d/%d %d %s", p.Reached, p.Of, p.Operation.Seq, p.Result))
	}
	r := h.apply(a, id)
	if r.State != store.PlanApplied || r.StopReason != "" || r.Err != nil || r.Results[store.OpSucceeded] != 8 {
		t.Errorf("Execute = %+v", r)
	}
	if diff := cmp.Diff(all(store.OpSucceeded, 8), h.results(id)); diff != "" {
		t.Errorf("results (-want +got):\n%s", diff)
	}
	wantProgress := []string{"1/8 1 succeeded", "2/8 2 succeeded", "3/8 3 succeeded", "4/8 4 succeeded", "5/8 5 succeeded", "6/8 6 succeeded", "7/8 7 succeeded", "8/8 8 succeeded"}
	if diff := cmp.Diff(wantProgress, progress); diff != "" {
		t.Errorf("progress (-want +got):\n%s", diff)
	}

	var kinds []string
	for _, w := range h.nb.received() {
		kinds = append(kinds, w.kind+" "+w.typ)
		if want := fmt.Sprintf("TrueUp plan %d by tester", id); w.message != want {
			t.Errorf("%s %s's message is %q, want %q", w.kind, w.typ, w.message, want)
		}
	}
	wantKinds := []string{
		"create dcim.manufacturer", "create dcim.devicetype", "create-all dcim.interfacetemplate",
		"update dcim.devicetype", "update dcim.frontporttemplate", "update dcim.frontporttemplate",
	}
	if diff := cmp.Diff(wantKinds, kinds); diff != "" {
		t.Errorf("writes (-want +got):\n%s", diff)
	}

	_, p := h.plan(id)
	atAndT, a1, eth0, eth1 := p.Operations[0].WrittenID, p.Operations[1].WrittenID, p.Operations[2].WrittenID, p.Operations[3].WrittenID
	if dt := h.nb.get("dcim.devicetype", a1); dt == nil || refID(dt["manufacturer"]) != float64(atAndT) {
		t.Errorf("device type A = %v, want it made by AT&T #%d", dt, atAndT)
	}
	for _, id := range []int64{eth0, eth1} {
		if it := h.nb.get("dcim.interfacetemplate", id); it == nil || refID(it["device_type"]) != float64(a1) {
			t.Errorf("interface template #%d = %v, want it on A #%d", id, it, a1)
		}
	}
	if b := h.nb.get("dcim.devicetype", h.b); b["part_number"] != "PN-B" {
		t.Errorf("B's part number is %v", b["part_number"])
	}
	if got := string(h.nested("dcim.frontporttemplate", h.f1, "rear_ports")); !strings.Contains(got, `"rear_port_position":2`) {
		t.Errorf("F1's mappings are %s", got)
	}

	if l := h.link(h.reqA.ID); l.NetBoxID != a1 || l.BranchSchemaID != "" || l.LinkedAt.IsZero() {
		t.Errorf("A's request is %+v, want it linked to #%d", l, a1)
	}
	if l := h.link(h.reqD.ID); l.NetBoxID != h.d || l.BranchSchemaID != "" {
		t.Errorf("D's request is %+v, want it linked to #%d", l, h.d)
	}
	if l, ok := h.linkFollowing(storetest.SeedFollows("AT&T", "")); !ok || l.NetBoxID != atAndT {
		t.Errorf("AT&T's link is %+v (%v), want it linked to #%d", l, ok, atAndT)
	}
	if len(r.Links) != 3 {
		t.Errorf("Execute made %d links, want 3: %+v", len(r.Links), r.Links)
	}

	var actions []string
	for _, e := range h.events(id) {
		if e.Action != audit.PlanBuilt && e.Action != audit.RunStarted {
			actions = append(actions, string(e.Action)+" "+string(e.Result))
		}
	}
	wantActions := []string{"plan.applied started"}
	for range 2 {
		wantActions = append(wantActions, "object.created started", "object.created succeeded")
	}
	wantActions = append(wantActions, "object.created started", "object.created started", "object.created succeeded", "object.created succeeded")
	for range 3 {
		wantActions = append(wantActions, "object.updated started", "object.updated succeeded")
	}
	wantActions = append(wantActions, "plan.applied succeeded")
	// The links' events, in the transactions of the writes that made them.
	var links int
	var rest []string
	for _, a := range actions {
		if strings.HasPrefix(a, "link.added") {
			links++
			continue
		}
		rest = append(rest, a)
	}
	if diff := cmp.Diff(wantActions, rest); diff != "" || links != 3 {
		t.Errorf("events (-want +got), and %d link.added:\n%s", links, diff)
	}
	h.checkRecorded(id)
}

// In a branch, the links the apply makes are to objects only the branch
// holds: those it created, and D, which main hasn't got.
func TestApplyInBranch(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	id := h.record(h.ops())
	r := h.apply(h.applier(h.s), id)
	if r.State != store.PlanApplied {
		t.Fatalf("Execute = %+v", r)
	}
	_, p := h.plan(id)
	if l := h.link(h.reqA.ID); l.NetBoxID != p.Operations[1].WrittenID || l.BranchSchemaID != storetest.SeedBranchID {
		t.Errorf("A's request is %+v, want it linked in the branch", l)
	}
	if l := h.link(h.reqD.ID); l.NetBoxID != h.d || l.BranchSchemaID != storetest.SeedBranchID {
		t.Errorf("D's request is %+v, want it linked in the branch", l)
	}
	if l, _ := h.linkFollowing(storetest.SeedFollows("AT&T", "")); l.BranchSchemaID != storetest.SeedBranchID {
		t.Errorf("AT&T's link is %+v, want it in the branch", l)
	}
	if h.main.count("dcim.manufacturer") != 1 || len(h.main.received()) != 0 {
		t.Errorf("main was written to: %+v", h.main.received())
	}
	h.checkRecorded(id)
}

// A link in a branch to an object main has too is a link for every target.
func TestApplyLinkInBranchToMainsObject(t *testing.T) {
	t.Parallel()
	h := newHarness(t, true)
	h.main.put("dcim.devicetype", map[string]any{"manufacturer": h.dell, "model": "D", "slug": "dell-d"})
	id := h.record(subset(h.ops(), 8))
	if r := h.apply(h.applier(h.s), id); r.State != store.PlanApplied {
		t.Fatalf("Execute = %+v", r)
	}
	if l := h.link(h.reqD.ID); l.NetBoxID != h.d || l.BranchSchemaID != "" {
		t.Errorf("D's request is %+v, want it linked for every target", l)
	}
}

// subset is some of a plan's operations, numbered again from 1, with the
// placeholders and etag_from that name them.
func subset(ops []store.PlanOperation, keep ...int64) []store.PlanOperation {
	seqs := map[int64]int64{}
	var out []store.PlanOperation
	for _, op := range ops {
		if !slices.Contains(keep, op.Seq) {
			continue
		}
		seqs[op.Seq] = int64(len(out) + 1)
		op.Seq = seqs[op.Seq]
		op.ETagFrom = seqs[op.ETagFrom]
		if op.Body != nil {
			body := string(op.Body)
			for from, to := range seqs {
				body = strings.ReplaceAll(body, fmt.Sprintf(`{"$operation":%d}`, from), fmt.Sprintf(`{"$operation":%d}`, to))
			}
			op.Body = json.RawMessage(body)
		}
		out = append(out, op)
	}
	return out
}

// refID is the ID of a reference as NetBox's API gives it, or nil.
func refID(v any) any {
	brief, _ := v.(map[string]any)
	return brief["id"]
}

// details reads an event's details.
func details(t *testing.T, e audit.Recorded) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(e.Details, &out); err != nil {
		t.Fatalf("event %d's details: %v", e.ID, err)
	}
	return out
}
