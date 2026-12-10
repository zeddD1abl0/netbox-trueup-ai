package apply

import (
	"context"
	"errors"
	"fmt"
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
	a.Settle = DefaultSettle
	var waited []string
	a.Sleep = func(_ context.Context, d time.Duration) error {
		waited = append(waited, fmt.Sprintf("%d reads", h.nb.reads))
		if d <= 0 || d > DefaultSettle {
			t.Errorf("waits %v", d)
		}
		return nil
	}
	reads := 0
	h.nb.onWrite = func(w fakeWrite) {
		if w.kind == "update" && w.typ == "dcim.devicetype" {
			reads = h.nb.reads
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
