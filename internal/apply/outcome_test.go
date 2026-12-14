package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// faultAt makes the nth write's outcome f, and makes every other.
func faultAt(n int, f fault) func([]fakeWrite) fault {
	return func(writes []fakeWrite) fault {
		if len(writes) == n+1 {
			return f
		}
		return made
	}
}

// The harness plan's writes: the operations each sends.
var harnessWrites = [][]int{{1}, {2}, {3, 4}, {5}, {6}, {7}}

// Each outcome a write can have, at each write of the harness's plan: the
// apply stops there, the plan failed, with the write's operations recorded
// as the client's answer says, or as settling an uncertain one finds, and
// those after it not reached.
func TestApplyOutcomes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		fault  fault
		reason string
		// results are each write's operations' results, by write.
		results []string
	}{
		{notSent, store.StopNotSent, all(store.OpNotSent, 6)},
		{refused, store.StopRefused, all(store.OpRefused, 6)},
		{uncertainMade, store.StopUncertain, all(store.OpSucceeded, 6)},
		{uncertainNotMade, store.StopUncertain, all(store.OpNotMade, 6)},
		// AT&T and A have no fields but those NetBox keeps unique, which
		// find them, so they hold what was sent.
		{uncertainChanged, store.StopUncertain, append(all(store.OpSucceeded, 2), all(store.OpUncertain, 4)...)},
	} {
		for w, seqs := range harnessWrites {
			name := fmt.Sprintf("fault %d at write %d", tt.fault, w)
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, false)
				id := h.record(h.ops())
				h.nb.fault = faultAt(w, tt.fault)
				r := h.apply(h.applier(h.s), id)
				if r.State != store.PlanFailed || r.StopReason != tt.reason || r.StoppedAt != int64(seqs[0]) || r.Err == nil {
					t.Errorf("Execute = %+v, want failed, %s, at %d", r, tt.reason, seqs[0])
				}
				want := all("", 8)
				for i := range seqs[0] - 1 {
					want[i] = store.OpSucceeded
				}
				for _, seq := range seqs {
					want[seq-1] = tt.results[w]
				}
				if diff := cmp.Diff(want, h.results(id)); diff != "" {
					t.Errorf("results (-want +got):\n%s", diff)
				}
				if got := len(h.nb.received()); got != w+1 {
					t.Errorf("NetBox received %d writes, want %d", got, w+1)
				}
				_, p := h.plan(id)
				for _, seq := range seqs {
					op := p.Operations[seq-1]
					if (op.Error == "") != (op.Result == store.OpSucceeded) {
						t.Errorf("operation %d is %s with error %q", seq, op.Result, op.Error)
					}
				}
				if tt.fault == refused && len(seqs) > 1 {
					if e0, e1 := p.Operations[seqs[0]-1].Error, p.Operations[seqs[1]-1].Error; e0 != "name: refused by the test" ||
						!strings.HasPrefix(e1, "NetBox refused the batch, which creates all of its objects or none: ") {
						t.Errorf("a batch refused records %q and %q", e0, e1)
					}
				}
				h.checkRecorded(id)
			})
		}
	}
}

// An uncertain write is settled only once the settle time has passed since
// it was sent, and is recorded with NetBox's request ID and what settling
// found.
func TestApplySettlesAfterWaiting(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	h.nb.fault = faultAt(3, uncertainMade)
	a := h.applier(h.s)
	a.Settle = 0 // DefaultSettle
	var waited []string
	a.Sleep = func(_ context.Context, d time.Duration) error {
		waited = append(waited, fmt.Sprintf("%d reads", h.nb.reads))
		if d <= DefaultSettle-time.Second || d > DefaultSettle {
			t.Errorf("waits %v", d)
		}
		return nil
	}
	reads := 0
	h.nb.onWrite = func(w fakeWrite) {
		if w.kind == "update" && w.typ == "dcim.devicetype" {
			reads = h.nb.reads
			// The wait counts from when the write failed, not from its
			// start: NetBox may still be making a write the client
			// gave up on.
			time.Sleep(1500 * time.Millisecond)
		}
	}
	r := h.apply(a, id)
	if r.StopReason != store.StopUncertain || len(waited) != 1 || waited[0] != fmt.Sprintf("%d reads", reads) {
		t.Errorf("Execute = %+v, waiting %v, with %d reads before the write", r, waited, reads)
	}
	_, p := h.plan(id)
	op := p.Operations[4]
	if op.Result != store.OpSucceeded || op.RequestID != requestID(4) || op.Error != "" {
		t.Errorf("operation 5 = %s, request %q, error %q", op.Result, op.RequestID, op.Error)
	}
	var completion audit.Recorded
	for _, e := range h.events(id) {
		if e.Action == audit.ObjectUpdated && e.Result != audit.Started && e.Completes == op.EventID {
			completion = e
		}
	}
	if d := details(t, completion); d["settled"] == nil || d["request_id"] != requestID(4) {
		t.Errorf("operation 5's completion = %v", d)
	}
	if !strings.Contains(r.StopError, "NetBox didn't answer in time") {
		t.Errorf("the plan stopped with %q", r.StopError)
	}
}

// An apply that may have lost its lock while it waited to settle a write
// records nothing of it, leaving it started for recovery.
func TestApplyLosesTheLockSettling(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	h.nb.fault = faultAt(0, uncertainMade)
	a := h.applier(h.s)
	l := &lock{ApplyLock: a.Lock}
	a.Lock = l
	a.Settle = 0 // DefaultSettle
	a.Sleep = func(context.Context, time.Duration) error {
		l.lost.Store(true)
		return nil
	}
	if _, err := a.Execute(t.Context(), h.begin(h.s, id)); err == nil || !strings.Contains(err.Error(), "stopped after settling operation 1") ||
		!strings.Contains(err.Error(), "may no longer hold the apply lock") {
		t.Errorf("Execute = %v", err)
	}
	if _, p := h.plan(id); p.State != store.PlanApplying || p.Operations[0].Result != store.OpStarted {
		t.Errorf("plan %s, operation 1 %s", p.State, p.Operations[0].Result)
	}
	if r := h.recover(id); r.State != store.PlanFailed || r.StoppedAt != 1 {
		t.Errorf("Recover = %+v", r)
	}
	h.checkRecorded(id)
}

// A write whose outcome NetBox can't be read to settle stays uncertain.
func TestApplyCantSettle(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	h.nb.fault = faultAt(0, uncertainMade)
	h.nb.readErr = func(string) error { return errors.New("NetBox is down") }
	r := h.apply(h.applier(h.s), id)
	_, p := h.plan(id)
	if op := p.Operations[0]; r.StopReason != store.StopUncertain || op.Result != store.OpUncertain || !strings.Contains(op.Error, "NetBox is down") {
		t.Errorf("Execute = %+v; operation 1 = %s, %q", r, op.Result, op.Error)
	}
	if _, ok := h.linkFollowing(*p.Operations[0].NewLink); ok {
		t.Error("an uncertain create was linked")
	}
	h.checkRecorded(id)
}

// A create is looked for by each of its uniqueness rules: one that finds
// nothing, as when NetBox keeps a value otherwise than it was sent, doesn't
// make it not made while another finds it.
func TestApplySettlesByEveryRule(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	h.nb.fault = faultAt(0, uncertainMade)
	a := h.applier(h.s)
	a.Settle = 0 // DefaultSettle
	a.Sleep = func(context.Context, time.Duration) error {
		// Found by its slug, not its name.
		h.nb.mu.Lock()
		defer h.nb.mu.Unlock()
		for _, o := range h.nb.objects["dcim.manufacturer"] {
			if o["name"] == "AT&T" {
				o["name"] = "AT&T Inc."
			}
		}
		return nil
	}
	r := h.apply(a, id)
	_, p := h.plan(id)
	if op := p.Operations[0]; r.StopReason != store.StopUncertain || op.Result != store.OpUncertain || !strings.Contains(op.Error, "NetBox has such an object, but not as it was sent") {
		t.Errorf("Execute = %+v; operation 1 = %s, %q", r, op.Result, op.Error)
	}
	h.checkRecorded(id)
}

// A create is settled only by what NetBox keeps unique: one of a type with
// no spec, or whose body sets no uniqueness rule's fields, stays uncertain.
func TestSettleCreateWithoutARule(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	ex := &execution{a: h.applier(h.s)}
	for _, c := range []struct{ typ, body, note string }{
		{typ: "dcim.interfacetemplate", body: `{"type":"1000base-t"}`, note: "the body sets no fields NetBox keeps unique"},
		{typ: "dcim.gadget", body: `{"name":"Gadget"}`, note: "dcim.gadget has no spec to settle it by"},
	} {
		op := store.PlanOperation{Seq: 1, Kind: "create", ObjectType: c.typ}
		s, err := ex.settleCreate(t.Context(), netbox.ObjectType{Name: c.typ, Endpoint: "/api/dcim/interface-templates/"}, op, json.RawMessage(c.body))
		if err != nil || s.result != store.OpUncertain || !strings.Contains(s.note, c.note) {
			t.Errorf("settleCreate(%s, %s) = %+v, %v", c.typ, c.body, s, err)
		}
	}
	if h.nb.reads != 0 {
		t.Errorf("NetBox was read %d times", h.nb.reads)
	}
}

// Writes sent together are made whole or not at all: settled otherwise, each
// is uncertain, keeping what was found of it.
func TestBatchSettled(t *testing.T) {
	t.Parallel()
	ops := []store.PlanOperation{{Seq: 3}, {Seq: 4}, {Seq: 5}}
	made := settled{result: store.OpSucceeded, note: "NetBox has it, as it was sent"}
	notMade := settled{result: store.OpNotMade, note: "NetBox has no such object"}
	unread := settled{result: store.OpUncertain, note: "NetBox couldn't be read to settle it: timeout"}
	mix := "NetBox shows some of the batch made and some not, though it makes a batch whole or not at all"
	for _, c := range []struct {
		name string
		in   []settled
		want []string
	}{
		{name: "all made", in: []settled{made, made, made}, want: []string{"succeeded: NetBox has it, as it was sent", "succeeded: NetBox has it, as it was sent", "succeeded: NetBox has it, as it was sent"}},
		{name: "some made", in: []settled{made, notMade, made}, want: []string{"uncertain: " + mix, "uncertain: " + mix, "uncertain: " + mix}},
		{name: "one unsettled", in: []settled{made, unread, notMade}, want: []string{
			"uncertain: NetBox has it, as it was sent, but operation 4 of its batch couldn't be settled, and NetBox makes a batch whole or not at all",
			"uncertain: NetBox couldn't be read to settle it: timeout",
			"uncertain: NetBox has no such object, but operation 4 of its batch couldn't be settled, and NetBox makes a batch whole or not at all",
		}},
		{name: "two unsettled", in: []settled{unread, made, unread}, want: []string{
			"uncertain: NetBox couldn't be read to settle it: timeout",
			"uncertain: NetBox has it, as it was sent, but operation 3 of its batch couldn't be settled, and NetBox makes a batch whole or not at all",
			"uncertain: NetBox couldn't be read to settle it: timeout",
		}},
	} {
		var got []string
		for _, s := range batchSettled(ops, slices.Clone(c.in)) {
			got = append(got, s.result+": "+s.note)
		}
		if diff := cmp.Diff(c.want, got); diff != "" {
			t.Errorf("%s (-want +got):\n%s", c.name, diff)
		}
	}
}

// A refusal's WriteError is the Result's Err, for the command to explain.
func TestApplyRefusalIsTheResultsError(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	h.nb.fault = faultAt(1, refused)
	r := h.apply(h.applier(h.s), id)
	var we *netbox.WriteError
	if !errors.As(r.Err, &we) || we.Outcome != netbox.Refused {
		t.Errorf("Execute's Err = %v", r.Err)
	}
}

// madeInPart makes NetBox, as someone else would, the first object of the
// batch at write n, as it was sent, while the batch itself is lost.
func madeInPart(h *harness, n int) {
	h.nb.fault = faultAt(n, uncertainNotMade)
	h.nb.onWrite = func(w fakeWrite) {
		if len(h.nb.received()) == n && len(w.bodies) > 1 {
			var fields map[string]any
			if err := json.Unmarshal(w.bodies[0], &fields); err != nil {
				h.t.Error(err)
			}
			h.nb.put(w.typ, fields)
		}
	}
}

// Settling reads NetBox by each object's uniqueness rule, its parent by ID,
// so that another parent's template of the same name isn't taken for it; a
// batch NetBox shows made in part, which it makes whole or not at all, is
// uncertain throughout; and an update whose object has gone is uncertain.
func TestApplySettles(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		setUp   func(h *harness)
		at      int64
		results []string
	}{
		{
			name: "a template another parent has too",
			setUp: func(h *harness) {
				h.nb.put("dcim.interfacetemplate", map[string]any{"device_type": h.b, "name": "eth0", "type": "1000base-t"})
				h.nb.fault = faultAt(2, uncertainMade)
			},
			at: 3, results: all(store.OpSucceeded, 4),
		},
		{
			name: "a batch made in part", setUp: func(h *harness) { madeInPart(h, 2) },
			at: 3, results: append(all(store.OpSucceeded, 2), all(store.OpUncertain, 2)...),
		},
		{
			name: "an update whose object has gone",
			setUp: func(h *harness) {
				h.nb.fault = faultAt(3, uncertainNotMade)
				h.nb.onWrite = func(w fakeWrite) {
					if w.kind == "update" && w.typ == "dcim.devicetype" {
						h.nb.remove("dcim.devicetype", h.b)
					}
				}
			},
			at: 5, results: append(all(store.OpSucceeded, 4), store.OpUncertain),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			tt.setUp(h)
			r := h.apply(h.applier(h.s), id)
			if r.StopReason != store.StopUncertain || r.StoppedAt != tt.at {
				t.Errorf("Execute = %+v", r)
			}
			if diff := cmp.Diff(slices.Concat(tt.results, all("", 8-len(tt.results))), h.results(id)); diff != "" {
				t.Errorf("results (-want +got):\n%s", diff)
			}
			h.checkRecorded(id)
		})
	}
}
