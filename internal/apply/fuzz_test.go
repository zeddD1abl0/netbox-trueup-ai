package apply

import (
	"context"
	"testing"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// choices reads choices from a fuzzer's bytes, 0 once they run out.
type choices struct{ data []byte }

func (c *choices) n(below int) int {
	if len(c.data) == 0 {
		return 0
	}
	b := c.data[0]
	c.data = c.data[1:]
	return int(b) % below
}

// FuzzApply applies the harness's plan, in main or a branch, with NetBox
// changed since the plan read it or not, each write's outcome chosen, and the
// apply stopped, interrupted mid-write, or failing to record a write, then
// recovered if left applying. However it goes, the record must hold what
// NetBox does (harness.checkRecorded): no write sent twice, nothing left
// started, a create recorded made held by NetBox and linked, and one not
// made not linked; and the apply ends where its record says it stopped.
func FuzzApply(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 1, 0, 1, 0, 1, 3, 7, 0})
	f.Add([]byte{1, 2, 1, 0, 1, 0, 1, 5, 1, 4, 2, 0})
	f.Add([]byte{0, 3, 0, 1, 0, 1, 0, 1, 0, 1, 0, 1, 4, 3})
	f.Add([]byte{1, 0, 1, 3, 1, 4, 1, 2, 0, 0, 0, 0, 0, 0, 5, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		c := &choices{data: data}
		h := newHarness(t, c.n(2) == 1)
		id := h.record(h.ops())
		switch c.n(5) {
		case 1:
			h.nb.edit("dcim.devicetype", h.b, map[string]any{"comments": "edited"})
		case 2:
			h.nb.quietly("dcim.frontporttemplate", h.f1, "rear_ports", []any{})
		case 3:
			h.nb.edit("dcim.devicetype", h.d, map[string]any{"comments": "edited"})
		case 4:
			h.nb.remove("dcim.devicetype", h.d)
		}
		faults := make([]fault, len(harnessWrites))
		for i := range faults {
			if c.n(2) == 1 {
				faults[i] = fault(c.n(int(uncertainChanged) + 1))
			}
		}
		h.nb.fault = func(writes []fakeWrite) fault { return faults[len(writes)-1] }

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := h.s
		stopAt := int64(0)
		switch k := c.n(4); k {
		case 1:
			// Interrupted while a write is sent.
			at := c.n(len(harnessWrites))
			h.nb.onWrite = func(fakeWrite) {
				if len(h.nb.writes) == at {
					cancel()
				}
			}
		case 2:
			// Failing to record a write's outcome.
			s = &failingStore{Store: h.s, n: c.n(8) + 1}
		case 3:
			stopAt = int64(c.n(9))
		}
		a := h.applier(s)
		stop := make(chan struct{})
		a.Stop = stop
		a.Progress = func(p Progress) {
			if p.Operation.Seq == stopAt {
				close(stop)
			}
		}
		r, err := a.Execute(ctx, h.begin(h.s, id))
		if err != nil {
			if _, p := h.plan(id); p.State != store.PlanApplying {
				t.Fatalf("Execute failed with %v, leaving the plan %s", err, p.State)
			}
			r = h.recover(id, false)
			if r.StopReason != store.StopInterrupted {
				t.Fatalf("Recover = %+v", r)
			}
		}
		h.checkRecorded(id)

		_, p := h.plan(id)
		if p.State != r.State || p.Apply.StopReason != r.StopReason || p.Apply.StoppedAt != r.StoppedAt {
			t.Errorf("the plan is %s, %s at %d; the apply said %s, %s at %d",
				p.State, p.Apply.StopReason, p.Apply.StoppedAt, r.State, r.StopReason, r.StoppedAt)
		}
		reached := 0
		for i, op := range p.Operations {
			switch {
			case op.Result == "":
			case reached != i:
				t.Errorf("operation %d is %s, after one not reached", op.Seq, op.Result)
			default:
				reached++
			}
			if r.State == store.PlanApplied && op.Result != store.OpSucceeded {
				t.Errorf("the plan applied, and operation %d is %q", op.Seq, op.Result)
			}
		}
		if r.State != store.PlanApplied && r.StoppedAt != 0 {
			if at := p.Operations[r.StoppedAt-1]; at.Result == "" && r.StopReason != store.StopStopped {
				t.Errorf("the apply stopped at operation %d, not reached", r.StoppedAt)
			}
		}
	})
}
