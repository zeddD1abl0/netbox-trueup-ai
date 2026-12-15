package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/sqlite"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/storetest"
)

// harness is a store and a NetBox to apply plans to: NetBox has Dell, its
// device types B, with rear port R1 and front port F1 mapped to it, and D;
// the store has source lib's definitions of manufacturer AT&T and device
// types A, B and D, a request for A, a link to B and a request for D.
type harness struct {
	t      *testing.T
	s      store.Store
	nb     *fakeNetBox
	main   *fakeNetBox
	target store.Target
	lib    store.PlanSource
	lock   store.ApplyLock

	reqA, linkB, reqD  store.Link
	dell, b, d, r1, f1 int64
}

func openStore(t *testing.T) store.Store {
	t.Helper()
	s, _, err := sqlite.Open(t.Context(), sqlite.Options{Path: filepath.Join(t.TempDir(), "trueup.db")})
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close the store: %v", err)
		}
	})
	return s
}

// newHarness sets up the harness, its plans targeting main or, with branch,
// the seed's branch, where NetBox holds what main does, and D only in the
// branch.
func newHarness(t *testing.T, branch bool) *harness {
	t.Helper()
	h := &harness{t: t, s: openStore(t), nb: newFakeNetBox(), target: store.Target{NetBoxURL: storetest.SeedNetBox}}
	if branch {
		h.target, h.main = storetest.SeedBranch, newFakeNetBox()
	}
	for _, nb := range []*fakeNetBox{h.nb, h.main} {
		if nb == nil {
			continue
		}
		h.dell = nb.put("dcim.manufacturer", map[string]any{"name": "Dell", "slug": "dell"})
		h.b = nb.put("dcim.devicetype", map[string]any{"manufacturer": h.dell, "model": "B", "slug": "dell-b"})
		h.r1 = nb.put("dcim.rearporttemplate", map[string]any{"device_type": h.b, "name": "R1", "type": "8p8c", "positions": 2})
		h.f1 = nb.put("dcim.frontporttemplate", map[string]any{
			"device_type": h.b, "name": "F1", "type": "8p8c",
			"rear_ports": []any{map[string]any{"position": 1, "rear_port": h.r1, "rear_port_position": 1}},
		})
	}
	h.d = h.nb.put("dcim.devicetype", map[string]any{"manufacturer": h.dell, "model": "D", "slug": "dell-d"})
	h.lib = storetest.SeedLibrary(t, h.s, []string{"AT&T"}, []string{"A", "B", "D"})
	made := storetest.SeedLinks(t, h.s, h.lib, []store.LinkChange{
		{Link: store.Link{ObjectType: "dcim.devicetype", Follows: storetest.SeedFollows("", "A"), Object: storetest.SeedObject("", "A")}, Name: "Dell / A"},
		{Link: store.Link{ObjectType: "dcim.devicetype", NetBoxID: h.b, Follows: storetest.SeedFollows("", "B"), Object: storetest.SeedObject("", "B")}, Name: "Dell / B"},
		{Link: store.Link{ObjectType: "dcim.devicetype", Follows: storetest.SeedFollows("", "D"), Object: storetest.SeedObject("", "D")}, Name: "Dell / D"},
	})
	h.reqA, h.linkB, h.reqD = made[0].Link, made[1].Link, made[2].Link
	return h
}

// nested is a nested collection of an object NetBox has, as a plan records
// it: what DecodeAPI reads, as JSON.
func (h *harness) nested(typ string, id int64, col string) json.RawMessage {
	h.t.Helper()
	s := h.nb.spec(typ)
	raw, err := json.Marshal(h.nb.get(typ, id))
	if err != nil {
		h.t.Fatal(err)
	}
	_, obj, err := s.DecodeAPI(h.nb.specs, raw)
	if err != nil {
		h.t.Fatal(err)
	}
	out, err := json.Marshal(obj.Fields[col])
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func changes(path string, before json.RawMessage, after string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`[{"path":%q,"before":%s,"after":%s}]`, path, before, after))
}

// ops is the harness's plan: create AT&T, device type A with interfaces
// eth0 and eth1, update B's part number, clear F1's mappings and set them
// again, mapped to R1's second position, and link D.
func (h *harness) ops() []store.PlanOperation {
	atAndT := storetest.SeedFollows("AT&T", "")
	a := storetest.SeedObject("", "A")
	b := storetest.SeedObject("", "B")
	return []store.PlanOperation{
		{
			Seq: 1, Kind: "create", ObjectType: "dcim.manufacturer", Object: storetest.SeedObject("AT&T", ""), NewLink: &atAndT,
			Body: json.RawMessage(`{"name":"AT&T","slug":"at-t"}`), Source: storetest.SeedSource,
		},
		{
			Seq: 2, Kind: "create", ObjectType: "dcim.devicetype", Object: a, LinkID: h.reqA.ID,
			Body: json.RawMessage(`{"manufacturer":{"$operation":1},"model":"A","slug":"dell-a"}`), Source: storetest.SeedSource, File: "Dell/A.yaml",
		},
		{
			Seq: 3, Kind: "create", ObjectType: "dcim.interfacetemplate", Object: a, Path: "interfaces[eth0]", LinkID: h.reqA.ID,
			Body: json.RawMessage(`{"device_type":{"$operation":2},"name":"eth0","type":"1000base-t"}`), Source: storetest.SeedSource, File: "Dell/A.yaml",
		},
		{
			Seq: 4, Kind: "create", ObjectType: "dcim.interfacetemplate", Object: a, Path: "interfaces[eth1]", LinkID: h.reqA.ID,
			Body: json.RawMessage(`{"device_type":{"$operation":2},"name":"eth1","type":"1000base-t"}`), Source: storetest.SeedSource, File: "Dell/A.yaml",
		},
		{
			Seq: 5, Kind: "update", ObjectType: "dcim.devicetype", Object: b, NetBoxID: h.b, LinkID: h.linkB.ID, ETag: h.nb.etag("dcim.devicetype", h.b),
			Body: json.RawMessage(`{"part_number":"PN-B"}`), Changes: changes("part_number", json.RawMessage(`""`), `"PN-B"`),
			Source: storetest.SeedSource, File: "Dell/B.yaml",
		},
		{
			Seq: 6, Kind: "update", ObjectType: "dcim.frontporttemplate", Object: b, Path: "front_ports[F1]", NetBoxID: h.f1, LinkID: h.linkB.ID,
			ETag: h.nb.etag("dcim.frontporttemplate", h.f1), Body: json.RawMessage(`{"rear_ports":[]}`),
			Changes: changes("front_ports[F1].rear_ports", h.nested("dcim.frontporttemplate", h.f1, "rear_ports"), `[]`),
			Source:  storetest.SeedSource, File: "Dell/B.yaml",
		},
		{
			Seq: 7, Kind: "update", ObjectType: "dcim.frontporttemplate", Object: b, Path: "front_ports[F1]", NetBoxID: h.f1, LinkID: h.linkB.ID,
			ETagFrom: 6, Body: json.RawMessage(fmt.Sprintf(`{"rear_ports":[{"position":1,"rear_port":%d,"rear_port_position":2}]}`, h.r1)),
			Changes: changes("front_ports[F1].rear_ports", json.RawMessage(`[]`), `[{"position":1}]`),
			Source:  storetest.SeedSource, File: "Dell/B.yaml",
		},
		{
			Seq: 8, Kind: "link", ObjectType: "dcim.devicetype", Object: storetest.SeedObject("", "D"), NetBoxID: h.d, LinkID: h.reqD.ID,
			ETag: h.nb.etag("dcim.devicetype", h.d), Source: storetest.SeedSource, File: "Dell/D.yaml",
		},
	}
}

// record records a plan of ops in the target's run, and returns its ID.
func (h *harness) record(ops []store.PlanOperation) int64 {
	h.t.Helper()
	return storetest.SeedPlan(h.t, h.s, h.target, h.lib, "CHG-1", ops).PlanID
}

// applier is an Applier of the harness's NetBox, holding the apply lock,
// which every Applier of the harness shares, that waits for nothing.
func (h *harness) applier(s store.Store) *Applier {
	h.t.Helper()
	if h.lock == nil {
		lock, err := h.s.LockApply(h.t.Context(), storetest.SeedNetBox)
		if err != nil {
			h.t.Fatalf("LockApply: %v", err)
		}
		h.t.Cleanup(func() { _ = lock.Unlock() })
		h.lock = lock
	}
	a := &Applier{
		Store: s, NetBox: h.nb, Specs: h.nb.specs, Types: TypesOf(h.nb.specs), By: storetest.By, Lock: h.lock, Settle: -1,
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
	if h.main != nil {
		a.Main = h.main
	}
	return a
}

// begin starts applying a plan.
func (h *harness) begin(s store.Store, planID int64) store.ApplyStarted {
	h.t.Helper()
	started, err := s.BeginApply(h.t.Context(), store.ApplyStart{
		PlanID: planID, NetBoxURL: storetest.SeedNetBox, Verify: func(store.ApplyState) error { return nil }, Event: startEvent(planID),
	})
	if err != nil {
		h.t.Fatalf("BeginApply: %v", err)
	}
	return started
}

// startEvent is the plan.applied event an apply starts with.
func startEvent(planID int64) audit.Event {
	return audit.Event{By: storetest.By, Action: audit.PlanApplied, Result: audit.Started, PlanID: planID, Details: json.RawMessage(`{}`)}
}

// apply applies a plan, failing the test on an error.
func (h *harness) apply(a *Applier, planID int64) Result {
	h.t.Helper()
	r, err := a.Execute(h.t.Context(), h.begin(a.Store, planID))
	if err != nil {
		h.t.Fatalf("Execute: %v", err)
	}
	return r
}

// plan reads a plan, with its run.
func (h *harness) plan(id int64) (store.Run, store.Plan) {
	h.t.Helper()
	p, err := h.s.Plan(h.t.Context(), id)
	if err != nil {
		h.t.Fatalf("Plan: %v", err)
	}
	runs, err := h.s.Runs(h.t.Context())
	if err != nil {
		h.t.Fatalf("Runs: %v", err)
	}
	i := slices.IndexFunc(runs, func(r store.Run) bool { return r.ID == p.RunID })
	if i < 0 {
		h.t.Fatalf("plan %d's run %d isn't recorded", id, p.RunID)
	}
	return runs[i], p
}

// results are a plan's operations' results, in order, "" for one not
// reached.
func (h *harness) results(id int64) []string {
	h.t.Helper()
	_, p := h.plan(id)
	out := make([]string, len(p.Operations))
	for i, op := range p.Operations {
		out[i] = op.Result
	}
	return out
}

// link is a link as recorded now.
func (h *harness) link(id int64) store.Link {
	h.t.Helper()
	all, err := h.s.Links(h.t.Context())
	if err != nil {
		h.t.Fatalf("Links: %v", err)
	}
	for _, l := range all {
		if l.ID == id {
			return l
		}
	}
	h.t.Fatalf("link #%d isn't recorded", id)
	return store.Link{}
}

// linkFollowing is the link that follows f, or false.
func (h *harness) linkFollowing(f store.Follows) (store.Link, bool) {
	h.t.Helper()
	all, err := h.s.Links(h.t.Context())
	if err != nil {
		h.t.Fatalf("Links: %v", err)
	}
	for _, l := range all {
		if l.Follows == f {
			return l, true
		}
	}
	return store.Link{}, false
}

// events are the audit events of a plan, oldest first.
func (h *harness) events(planID int64) []audit.Recorded {
	h.t.Helper()
	var out []audit.Recorded
	page, err := h.s.Events(h.t.Context(), audit.Filter{PlanID: planID, Limit: 10000})
	if err != nil {
		h.t.Fatalf("Events: %v", err)
	}
	out = append(out, page.Events...)
	return out
}

// checkRecorded checks what a plan's record says against NetBox, after its
// apply ended, as every apply must leave it: no write still started, each
// event started completed once, each operation sent at most once, a create
// recorded succeeded held by NetBox as it was sent and linked as it should
// be, and one recorded as not made absent from NetBox.
func (h *harness) checkRecorded(planID int64) {
	h.t.Helper()
	run, p := h.plan(planID)
	if p.State == store.PlanApplying {
		h.t.Fatalf("plan %d is still applying", planID)
	}
	sent := map[string]int{}
	for _, w := range h.nb.received() {
		for _, b := range w.bodies {
			sent[w.typ+string(b)]++
		}
	}
	ids := map[int64]int64{}
	for _, op := range p.Operations {
		if op.Result == store.OpSucceeded && op.Kind == "create" {
			ids[op.Seq] = op.WrittenID
		}
	}
	// How many operations send each body.
	same := map[string]int{}
	for _, op := range p.Operations {
		if body, err := withIDs(op.Body, ids); err == nil && op.Kind != "link" {
			same[op.ObjectType+string(body)]++
		}
	}
	for _, op := range p.Operations {
		switch op.Result {
		case store.OpStarted:
			h.t.Errorf("operation %d is still started", op.Seq)
		case store.OpSucceeded:
			if op.Kind == "create" && h.nb.get(op.ObjectType, op.WrittenID) == nil {
				h.t.Errorf("operation %d made %s #%d, which NetBox hasn't got", op.Seq, op.ObjectType, op.WrittenID)
			}
			if op.Kind == "create" && op.Path == "" && op.LinkID != 0 {
				if l := h.link(op.LinkID); l.NetBoxID != op.WrittenID || l.BranchSchemaID != run.BranchSchemaID {
					h.t.Errorf("operation %d made #%d, and its request is linked to #%d in %q", op.Seq, op.WrittenID, l.NetBoxID, l.BranchSchemaID)
				}
			}
			if op.NewLink != nil {
				if l, ok := h.linkFollowing(*op.NewLink); !ok || l.NetBoxID != op.WrittenID {
					h.t.Errorf("operation %d made #%d, and its link is %+v", op.Seq, op.WrittenID, l)
				}
			}
		case store.OpNotMade, store.OpNotSent, store.OpRefused:
			if op.Kind == "create" && op.NewLink != nil {
				if _, ok := h.linkFollowing(*op.NewLink); ok {
					h.t.Errorf("operation %d is %s, and its link was made", op.Seq, op.Result)
				}
			}
		}
		if op.Kind != "link" {
			if body, err := withIDs(op.Body, ids); err == nil && sent[op.ObjectType+string(body)] > same[op.ObjectType+string(body)] {
				h.t.Errorf("operation %d was sent %d times", op.Seq, sent[op.ObjectType+string(body)])
			}
		}
		if op.Result == "" && (op.EventID != 0 || !op.StartedAt.IsZero()) {
			h.t.Errorf("operation %d has no result, but was started", op.Seq)
		}
	}
	// A write recorded as made left NetBox holding what it sent, unless a
	// later write of the object may have changed it since.
	for i, op := range p.Operations {
		if op.Result != store.OpSucceeded || op.Kind == "link" {
			continue
		}
		id := op.NetBoxID
		if op.Kind == "create" {
			id = op.WrittenID
		}
		if slices.ContainsFunc(p.Operations[i+1:], func(o store.PlanOperation) bool {
			return o.Kind == "update" && o.ObjectType == op.ObjectType && o.NetBoxID == id &&
				!slices.Contains([]string{"", store.OpNotSent, store.OpStale, store.OpRefused, store.OpNotMade}, o.Result)
		}) {
			continue
		}
		body, err := withIDs(op.Body, ids)
		if err != nil {
			h.t.Errorf("operation %d's body: %v", op.Seq, err)
			continue
		}
		raw, err := json.Marshal(h.nb.get(op.ObjectType, id))
		if err != nil {
			h.t.Fatal(err)
		}
		if ok, err := matches(h.nb.specs, op.ObjectType, body, raw); !ok || err != nil {
			h.t.Errorf("operation %d is recorded made, and NetBox holds %s (%v)", op.Seq, raw, err)
		}
	}
	completes := map[int64]int{}
	started := map[int64]bool{}
	for _, e := range h.events(planID) {
		if e.Result == audit.Started {
			started[e.ID] = true
		}
		if e.Completes != 0 {
			completes[e.Completes]++
		}
	}
	for id := range started {
		if completes[id] != 1 {
			h.t.Errorf("event %d was completed %d times", id, completes[id])
		}
	}
}

// checkCounts checks that a plan's end, r and its plan.applied completion,
// counts each operation reached by its result, as recorded.
func (h *harness) checkCounts(planID int64, r Result) {
	h.t.Helper()
	want := map[string]int{}
	for _, res := range h.results(planID) {
		if res != "" {
			want[res]++
		}
	}
	if diff := cmp.Diff(want, r.Results); diff != "" {
		h.t.Errorf("Results (-want +got):\n%s", diff)
	}
	ends := 0
	for _, e := range h.events(planID) {
		if e.Action != audit.PlanApplied || e.Completes == 0 {
			continue
		}
		ends++
		var end struct{ Results map[string]int }
		if err := json.Unmarshal(e.Details, &end); err != nil || !cmp.Equal(want, end.Results) {
			h.t.Errorf("plan.applied's completion = %s, %v", e.Details, err)
		}
	}
	if ends != 1 {
		h.t.Errorf("%d plan.applied completions", ends)
	}
}

// endFailingStore is a store whose EndApply fails, as when the process
// stops once every write is recorded.
type endFailingStore struct{ store.Store }

func (endFailingStore) EndApply(context.Context, store.ApplyEnd) error {
	return errors.New("the database went away")
}

// failingStore is a store whose nth CompleteWrites fails, as when the
// process stops between a write and its record.
type failingStore struct {
	store.Store
	n, calls int
}

func (f *failingStore) CompleteWrites(ctx context.Context, by audit.By, w store.WritesDone) ([]store.LinkChange, error) {
	f.calls++
	if f.calls == f.n {
		return nil, errors.New("the database went away")
	}
	return f.Store.CompleteWrites(ctx, by, w)
}

// recover recovers a plan left applying, with a new Applier, as a new
// process would.
func (h *harness) recover(planID int64) Result {
	h.t.Helper()
	return h.recoverGone(planID, false)
}

// recoverGone recovers a plan left applying, as recover does, its branch
// gone if branchGone.
func (h *harness) recoverGone(planID int64, branchGone bool) Result {
	h.t.Helper()
	run, p := h.plan(planID)
	r, err := h.applier(h.s).Recover(h.t.Context(), run, p, branchGone)
	if err != nil {
		h.t.Fatalf("Recover: %v", err)
	}
	return r
}
