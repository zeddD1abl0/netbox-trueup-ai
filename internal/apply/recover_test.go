package apply

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// quietly changes an object's field without moving its last_updated on, as
// a change to a front port's mappings made from the rear port's side does.
func (nb *fakeNetBox) quietly(typ string, id int64, field string, v any) {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	nb.objects[typ][id][field] = v
}

func (nb *fakeNetBox) remove(typ string, id int64) {
	nb.mu.Lock()
	defer nb.mu.Unlock()
	delete(nb.objects[typ], id)
}

// What NetBox changed since the plan read it stops the apply, the plan
// stale, at the operation it would change: an update NetBox refuses with
// 412, sent; a front port's mappings, or an object a link links, read again
// first, and nothing sent.
func TestApplyStale(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		change func(h *harness)
		at     int64
		writes int
		why    string
	}{
		{
			name:   "an object updated",
			change: func(h *harness) { h.nb.edit("dcim.devicetype", h.b, map[string]any{"comments": "edited"}) },
			at:     5, writes: 4, why: "412 Precondition Failed",
		},
		{
			name: "mappings changed from the rear port",
			change: func(h *harness) {
				h.nb.quietly("dcim.frontporttemplate", h.f1, "rear_ports", []any{})
			},
			at: 6, writes: 4, why: "rear_ports changed in NetBox since the plan read them",
		},
		{
			name:   "a front port deleted",
			change: func(h *harness) { h.nb.remove("dcim.frontporttemplate", h.f1) },
			at:     6, writes: 4, why: "NetBox no longer has dcim.frontporttemplate #1",
		},
		{
			name:   "a front port updated",
			change: func(h *harness) { h.nb.edit("dcim.frontporttemplate", h.f1, map[string]any{"label": "edited"}) },
			at:     6, writes: 5, why: "412 Precondition Failed",
		},
		{
			name:   "a linked object changed",
			change: func(h *harness) { h.nb.edit("dcim.devicetype", h.d, map[string]any{"comments": "edited"}) },
			at:     8, writes: 6, why: "changed in NetBox since the plan read it",
		},
		{
			name:   "a linked object deleted",
			change: func(h *harness) { h.nb.remove("dcim.devicetype", h.d) },
			at:     8, writes: 6, why: "NetBox no longer has dcim.devicetype #2",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			tt.change(h)
			r := h.apply(h.applier(h.s), id)
			if r.State != store.PlanStale || r.StopReason != store.StopStale || r.StoppedAt != tt.at || !strings.Contains(r.StopError, tt.why) {
				t.Errorf("Execute = %+v, want stale at %d: %q", r, tt.at, tt.why)
			}
			want := all("", 8)
			for i := range tt.at - 1 {
				want[i] = store.OpSucceeded
			}
			want[tt.at-1] = store.OpStale
			if diff := cmp.Diff(want, h.results(id)); diff != "" {
				t.Errorf("results (-want +got):\n%s", diff)
			}
			if got := len(h.nb.received()); got != tt.writes {
				t.Errorf("NetBox received %d writes, want %d", got, tt.writes)
			}
			h.checkRecorded(id)
		})
	}
}

// Stop, closed, stops the apply before its next write, the plan failed.
func TestApplyStop(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	a := h.applier(h.s)
	stop := make(chan struct{})
	a.Stop = stop
	a.Progress = func(p Progress) {
		if p.Operation.Seq == 2 {
			close(stop)
		}
	}
	r := h.apply(a, id)
	if r.State != store.PlanFailed || r.StopReason != store.StopStopped || r.StoppedAt != 3 || r.StopError != "stopped before operation 3" {
		t.Errorf("Execute = %+v", r)
	}
	if diff := cmp.Diff(append(all(store.OpSucceeded, 2), all("", 6)...), h.results(id)); diff != "" {
		t.Errorf("results (-want +got):\n%s", diff)
	}
	h.checkRecorded(id)
}

// lock is an apply lock whose Check fails once lost.
type lock struct {
	store.ApplyLock
	lost atomic.Bool
}

func (l *lock) Check(ctx context.Context) error {
	if l.lost.Load() {
		return errors.New("the database connection holding the lock ended")
	}
	return l.ApplyLock.Check(ctx)
}

// An apply that may have lost its lock, or whose context ends, stops before
// its next write, leaving the plan applying, for recovery to end.
func TestApplyStopsWithoutRecording(t *testing.T) {
	t.Parallel()
	for _, tt := range []string{"lock lost", "context ended"} {
		t.Run(tt, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			a := h.applier(h.s)
			l := &lock{ApplyLock: a.Lock}
			a.Lock = l
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.Progress = func(p Progress) {
				if p.Operation.Seq == 2 {
					l.lost.Store(tt == "lock lost")
					if tt == "context ended" {
						cancel()
					}
				}
			}
			if _, err := a.Execute(ctx, h.begin(h.s, id)); err == nil {
				t.Fatal("Execute succeeded")
			}
			if _, p := h.plan(id); p.State != store.PlanApplying {
				t.Fatalf("the plan is %s", p.State)
			}
			r := h.recover(id)
			if r.State != store.PlanFailed || r.StopReason != store.StopInterrupted || r.StoppedAt != 3 {
				t.Errorf("Recover = %+v", r)
			}
			if diff := cmp.Diff(append(all(store.OpSucceeded, 2), all("", 6)...), h.results(id)); diff != "" {
				t.Errorf("results (-want +got):\n%s", diff)
			}
			h.checkRecorded(id)
		})
	}
}

// An apply interrupted while a write was sent, or before its outcome was
// recorded, leaves the write started; recovery settles it by reading NetBox,
// records what it found, with the links a create made, and ends the plan
// failed, interrupted.
func TestRecover(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		// write is the write interrupted.
		write int
		fault fault
		// crash fails the write's record instead of ending the context.
		crash   bool
		results []string
	}{
		{name: "a create made", write: 0, fault: uncertainMade, results: []string{store.OpSucceeded}},
		{name: "a create not made", write: 0, fault: uncertainNotMade, results: []string{store.OpNotMade}},
		{name: "a create with a placeholder made", write: 1, fault: uncertainMade, results: all(store.OpSucceeded, 2)},
		{name: "a batch made", write: 2, fault: uncertainMade, results: all(store.OpSucceeded, 4)},
		{name: "a batch not made", write: 2, fault: uncertainNotMade, results: append(all(store.OpSucceeded, 2), all(store.OpNotMade, 2)...)},
		{name: "a batch changed", write: 2, fault: uncertainChanged, results: append(all(store.OpSucceeded, 2), all(store.OpUncertain, 2)...)},
		{name: "an update made", write: 3, fault: uncertainMade, results: all(store.OpSucceeded, 5)},
		{name: "an update not made", write: 3, fault: uncertainNotMade, results: append(all(store.OpSucceeded, 4), store.OpNotMade)},
		// Its ETag came from the clear, which recovery doesn't know, so
		// NetBox unchanged can't tell it wasn't made.
		{name: "a set not made", write: 5, fault: uncertainNotMade, results: append(all(store.OpSucceeded, 6), store.OpUncertain)},
		{name: "a set made", write: 5, fault: uncertainMade, results: all(store.OpSucceeded, 7)},
		{name: "a create made, its record failed", write: 0, crash: true, results: []string{store.OpSucceeded}},
		{name: "a batch made, its record failed", write: 2, crash: true, results: all(store.OpSucceeded, 4)},
		{name: "an update made, its record failed", write: 4, crash: true, results: all(store.OpSucceeded, 6)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := h.s
			if tt.crash {
				// The first records are writes 0 and 1's; a batch's is
				// one.
				s = &failingStore{Store: h.s, n: tt.write + 1}
			} else {
				h.nb.fault = faultAt(tt.write, tt.fault)
				h.nb.onWrite = func(fakeWrite) {
					if len(h.nb.writes) == tt.write {
						cancel()
					}
				}
			}
			if _, err := h.applier(s).Execute(ctx, h.begin(h.s, id)); err == nil {
				t.Fatal("Execute succeeded")
			}
			_, p := h.plan(id)
			if p.State != store.PlanApplying || p.Operations[len(tt.results)-1].Result != store.OpStarted {
				t.Fatalf("plan %s, operation %d %s", p.State, len(tt.results), p.Operations[len(tt.results)-1].Result)
			}
			// It stopped at the first write left started.
			at := p.Operations[slices.IndexFunc(p.Operations, func(op store.PlanOperation) bool { return op.Result == store.OpStarted })].Seq
			r := h.recover(id)
			if r.State != store.PlanFailed || r.StopReason != store.StopInterrupted || r.StoppedAt != at ||
				r.StopError != fmt.Sprintf("its apply was interrupted while operation %d was sent", at) {
				t.Errorf("Recover = %+v", r)
			}
			h.checkCounts(id, r)
			want := slices.Concat(tt.results, all("", 8-len(tt.results)))
			if diff := cmp.Diff(want, h.results(id)); diff != "" {
				t.Errorf("results (-want +got):\n%s", diff)
			}
			if got := len(h.nb.received()); got != tt.write+1 {
				t.Errorf("NetBox received %d writes, want %d", got, tt.write+1)
			}
			var recovered, completions int
			for _, e := range h.events(id) {
				if e.Action == audit.PlanRecovered {
					recovered++
				}
				if e.Completes != 0 && e.Action != audit.PlanApplied && details(t, e)["recovered"] == true {
					completions++
				}
			}
			if recovered != 1 || completions == 0 {
				t.Errorf("recovery recorded %d plan.recovered and %d completions", recovered, completions)
			}
			h.checkRecorded(id)
		})
	}
}

// Recovery that can't read NetBox changes nothing.
func TestRecoverCantRead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// write is the write interrupted, counted from 0; op its
		// operation's index.
		write, op int
	}{
		{name: "a create", write: 0, op: 0},
		{name: "an update", write: 3, op: 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h.nb.fault = faultAt(c.write, uncertainMade)
			writes := 0
			h.nb.onWrite = func(fakeWrite) {
				if writes++; writes == c.write+1 {
					cancel()
				}
			}
			if _, err := h.applier(h.s).Execute(ctx, h.begin(h.s, id)); err == nil {
				t.Fatal("Execute succeeded")
			}
			h.nb.readErr = func(string) error { return errors.New("NetBox is down") }
			run, p := h.plan(id)
			if _, err := h.applier(h.s).Recover(t.Context(), run, p, false); err == nil || !strings.Contains(err.Error(), "NetBox is down") {
				t.Errorf("Recover = %v", err)
			}
			if _, after := h.plan(id); after.State != store.PlanApplying || after.Operations[c.op].Result != store.OpStarted {
				t.Errorf("plan %s, operation %d %s", after.State, c.op+1, after.Operations[c.op].Result)
			}
			h.nb.readErr = nil
			if r := h.recover(id); r.State != store.PlanFailed {
				t.Errorf("Recover = %+v", r)
			}
			h.checkRecorded(id)
		})
	}
}

// Recovery that may have lost the apply lock while it waited to settle
// records nothing.
func TestRecoverWithoutTheLock(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.nb.fault = faultAt(0, uncertainMade)
	h.nb.onWrite = func(fakeWrite) { cancel() }
	if _, err := h.applier(h.s).Execute(ctx, h.begin(h.s, id)); err == nil {
		t.Fatal("Execute succeeded")
	}
	a := h.applier(h.s)
	l := &lock{ApplyLock: a.Lock}
	l.lost.Store(true)
	a.Lock = l
	run, p := h.plan(id)
	if _, err := a.Recover(t.Context(), run, p, false); err == nil || !strings.Contains(err.Error(), "may no longer hold the apply lock") {
		t.Errorf("Recover = %v", err)
	}
	if _, after := h.plan(id); after.State != store.PlanApplying || after.Operations[0].Result != store.OpStarted {
		t.Errorf("plan %s, operation 1 %s", after.State, after.Operations[0].Result)
	}
	if r := h.recover(id); r.State != store.PlanFailed {
		t.Errorf("Recover = %+v", r)
	}
	h.checkRecorded(id)
}

// A create is settled by what NetBox answers: an answer that will be the
// same when read again, such as 400 for a filter naming an object NetBox
// hasn't got, leaves it uncertain, and another rule may yet find it; a
// failure to read that may pass stops recovery, changing nothing.
func TestRecoverSettlesByNetBoxsAnswer(t *testing.T) {
	t.Parallel()
	answer := func(code int, fromNetBox bool) *netbox.StatusError {
		e := &netbox.StatusError{Path: "/api/dcim/manufacturers/", StatusCode: code, Message: "Select a valid choice."}
		if fromNetBox {
			e.APIVersion = "4.7"
		}
		return e
	}
	for _, c := range []struct {
		name string
		err  *netbox.StatusError
		// times is how many listings it fails: 1 lets the slug's rule look.
		times  int
		result string
		note   string
	}{
		{name: "400 for each rule", err: answer(http.StatusBadRequest, true), times: 2, result: store.OpUncertain, note: "NetBox's answer couldn't settle it: "},
		{name: "400 for the name's rule", err: answer(http.StatusBadRequest, true), times: 1, result: store.OpSucceeded},
		{name: "404", err: answer(http.StatusNotFound, true), times: 2, result: store.OpUncertain, note: "NetBox's answer couldn't settle it: "},
		{name: "403", err: answer(http.StatusForbidden, true), times: 2},
		{name: "503", err: answer(http.StatusServiceUnavailable, true), times: 2},
		{name: "429", err: answer(http.StatusTooManyRequests, true), times: 2},
		{name: "400 from a proxy", err: answer(http.StatusBadRequest, false), times: 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h.nb.fault = faultAt(0, uncertainMade)
			h.nb.onWrite = func(fakeWrite) { cancel() }
			if _, err := h.applier(h.s).Execute(ctx, h.begin(h.s, id)); err == nil {
				t.Fatal("Execute succeeded")
			}
			failed := 0
			h.nb.readErr = func(endpoint string) error {
				if endpoint != "/api/dcim/manufacturers/" || failed == c.times {
					return nil
				}
				failed++
				return c.err
			}
			run, p := h.plan(id)
			_, err := h.applier(h.s).Recover(t.Context(), run, p, false)
			_, after := h.plan(id)
			op := after.Operations[0]
			switch {
			case c.result == "":
				if err == nil || after.State != store.PlanApplying || op.Result != store.OpStarted {
					t.Errorf("Recover = %v; plan %s, operation 1 %s", err, after.State, op.Result)
				}
				// Once NetBox can be read, it is recovered.
				h.nb.readErr = nil
				h.recover(id)
			case err != nil || op.Result != c.result || !strings.Contains(op.Error, c.note):
				t.Errorf("Recover = %v; operation 1 %s: %s", err, op.Result, op.Error)
			}
			h.checkRecorded(id)
		})
	}
}

// An update is settled by what NetBox answers too: an answer reading again
// won't change leaves it uncertain; a failure that may pass stops recovery.
func TestRecoverSettlesAnUpdateByNetBoxsAnswer(t *testing.T) {
	t.Parallel()
	for _, code := range []int{http.StatusBadRequest, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			h.nb.fault = faultAt(3, uncertainMade)
			writes := 0
			h.nb.onWrite = func(fakeWrite) {
				if writes++; writes == 4 {
					cancel()
				}
			}
			if _, err := h.applier(h.s).Execute(ctx, h.begin(h.s, id)); err == nil {
				t.Fatal("Execute succeeded")
			}
			h.nb.readErr = func(endpoint string) error {
				if endpoint != "/api/dcim/device-types/" {
					return nil
				}
				return &netbox.StatusError{Path: endpoint, StatusCode: code, Message: "no", APIVersion: "4.7"}
			}
			run, p := h.plan(id)
			_, err := h.applier(h.s).Recover(t.Context(), run, p, false)
			_, after := h.plan(id)
			op := after.Operations[4]
			if code == http.StatusBadRequest {
				if err != nil || op.Result != store.OpUncertain || !strings.Contains(op.Error, "NetBox's answer couldn't settle it: ") {
					t.Errorf("Recover = %v; operation 5 %s: %s", err, op.Result, op.Error)
				}
			} else {
				if err == nil || op.Result != store.OpStarted {
					t.Errorf("Recover = %v; operation 5 %s", err, op.Result)
				}
				h.nb.readErr = nil
				h.recover(id)
			}
			h.checkRecorded(id)
		})
	}
}

// Only a plan applying can be recovered.
func TestRecoverRefusesAPlanNotApplying(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	run, p := h.plan(id)
	if _, err := h.applier(h.s).Recover(t.Context(), run, p, false); err == nil {
		t.Error("Recover recovered a plan ready to apply")
	}
}

// Recovery settles a batch as one request, waiting the settle time from
// when it was sent: one NetBox shows made in part is uncertain throughout.
func TestRecoverSettlesABatchTogether(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	madeInPart(h, 2)
	made := h.nb.onWrite
	h.nb.onWrite = func(w fakeWrite) {
		made(w)
		if len(h.nb.writes) == 2 {
			cancel()
		}
	}
	if _, err := h.applier(h.s).Execute(ctx, h.begin(h.s, id)); err == nil {
		t.Fatal("Execute succeeded")
	}
	run, p := h.plan(id)
	a := h.applier(h.s)
	a.Settle = 0 // DefaultSettle
	// The process may have ended as late as the client's timeout.
	a.Timeout = 30 * time.Second
	var waited []time.Duration
	a.Sleep = func(_ context.Context, d time.Duration) error {
		waited = append(waited, d)
		return nil
	}
	if _, err := a.Recover(t.Context(), run, p, false); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(waited) != 1 || waited[0] <= DefaultSettle+a.Timeout-time.Second || waited[0] > DefaultSettle+a.Timeout {
		t.Errorf("recovery waited %v", waited)
	}
	// A negative Settle waits for nothing, the timeout included.
	h2 := newHarness(t, false)
	id2 := h2.record(h2.ops())
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	h2.nb.fault = faultAt(0, uncertainMade)
	h2.nb.onWrite = func(fakeWrite) { cancel2() }
	if _, err := h2.applier(h2.s).Execute(ctx2, h2.begin(h2.s, id2)); err == nil {
		t.Fatal("Execute succeeded")
	}
	run2, p2 := h2.plan(id2)
	b := h2.applier(h2.s)
	b.Timeout = 30 * time.Second
	b.Sleep = func(_ context.Context, d time.Duration) error {
		t.Errorf("recovery waited %v with a negative Settle", d)
		return nil
	}
	if _, err := b.Recover(t.Context(), run2, p2, false); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if diff := cmp.Diff(append(all(store.OpSucceeded, 2), append(all(store.OpUncertain, 2), all("", 4)...)...), h.results(id)); diff != "" {
		t.Errorf("results (-want +got):\n%s", diff)
	}
	h.checkRecorded(id)
}

// An apply that recorded every write it sent, but not its end, is recovered
// as it ended: applied, or stopped where its writes say.
func TestRecoverWhereTheWritesSay(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		fault  func([]fakeWrite) fault
		change func(h *harness)
		state  string
		reason string
		at     int64
	}{
		{name: "every write made", state: store.PlanApplied},
		{name: "a write refused", fault: faultAt(2, refused), state: store.PlanFailed, reason: store.StopRefused, at: 3},
		{name: "a write not sent", fault: faultAt(0, notSent), state: store.PlanFailed, reason: store.StopNotSent, at: 1},
		{name: "a write uncertain", fault: faultAt(0, uncertainNotMade), state: store.PlanFailed, reason: store.StopUncertain, at: 1},
		{
			name:   "an object changed",
			change: func(h *harness) { h.nb.edit("dcim.devicetype", h.b, map[string]any{"comments": "edited"}) },
			state:  store.PlanStale, reason: store.StopStale, at: 5,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			h.nb.fault = c.fault
			if c.change != nil {
				c.change(h)
			}
			if _, err := h.applier(endFailingStore{h.s}).Execute(t.Context(), h.begin(h.s, id)); err == nil {
				t.Fatal("Execute succeeded")
			}
			r := h.recover(id)
			if r.State != c.state || r.StopReason != c.reason || r.StoppedAt != c.at {
				t.Errorf("Recover = %s, %s at %d; want %s, %s at %d", r.State, r.StopReason, r.StoppedAt, c.state, c.reason, c.at)
			}
			h.checkCounts(id, r)
			h.checkRecorded(id)
		})
	}
}

// An answer recovery can't settle by, which reading again won't change,
// leaves the write uncertain rather than stopping recovery for good.
func TestRecoverCantSettle(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.nb.fault = faultAt(0, uncertainMade)
	h.nb.onWrite = func(fakeWrite) { cancel() }
	if _, err := h.applier(h.s).Execute(ctx, h.begin(h.s, id)); err == nil {
		t.Fatal("Execute succeeded")
	}
	h.nb.mu.Lock()
	for _, o := range h.nb.objects["dcim.manufacturer"] {
		o["description"] = 7
	}
	h.nb.mu.Unlock()
	r := h.recover(id)
	_, p := h.plan(id)
	if op := p.Operations[0]; r.StopReason != store.StopInterrupted || op.Result != store.OpUncertain || !strings.Contains(op.Error, "NetBox's answer couldn't settle it") {
		t.Errorf("Recover = %+v; operation 1 is %s: %s", r, op.Result, op.Error)
	}
	h.checkRecorded(id)
}
