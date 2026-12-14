package apply

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// Recover ends the apply of a plan left applying when the process applying
// it ended, holding the NetBox's apply lock, so that none is running: it
// settles each write recorded as started and not completed by reading NetBox,
// as an uncertain write is settled, records each one's result, with the
// links the creates found made make, and ends the plan failed, interrupted,
// with a plan.recovered event. Writes sent together are settled together. It
// reads a.NetBox, which the caller points at main when the plan's branch has
// been merged or has gone: main then holds what the branch wrote only if it
// was merged. A branch gone, branchGone, can't say whether it was, so a
// write main holds as it was sent, which someone may have made there, is
// recorded as uncertain, with no link. It reads all it needs before it
// records anything, and returns an error, changing nothing, if NetBox can't
// be read, or if, after waiting to read it, this process may no longer hold
// the apply lock.
func (a *Applier) Recover(ctx context.Context, run store.Run, p store.Plan, branchGone bool) (Result, error) {
	if p.State != store.PlanApplying {
		return Result{}, fmt.Errorf("plan %d is %s, not applying", p.ID, p.State)
	}
	ex, err := a.newExecution(ctx, run, p, p.Apply.EventID)
	if err != nil {
		return Result{}, err
	}
	// Each group was started together, in one request.
	var groups [][]store.PlanOperation
	for _, op := range p.Operations {
		if op.Result != store.OpStarted {
			continue
		}
		last := len(groups) - 1
		if last >= 0 && groups[last][0].StartedAt.Equal(op.StartedAt) && groups[last][0].Kind == op.Kind && op.Kind == "create" {
			groups[last] = append(groups[last], op)
			continue
		}
		groups = append(groups, []store.PlanOperation{op})
	}
	results := make([][]settled, len(groups))
	for g, ops := range groups {
		bodies := make([]json.RawMessage, len(ops))
		for i, op := range ops {
			if bodies[i], err = withIDs(op.Body, ex.ids); err != nil {
				return Result{}, fmt.Errorf("plan %d: operation %d: %w", p.ID, op.Seq, err)
			}
		}
		etag := ""
		if ops[0].Kind == "update" && ops[0].ETagFrom == 0 {
			etag = ops[0].ETag
		}
		// The process ended at some point while the write was sent, as
		// late as the client's timeout.
		if err := ex.wait(ctx, ops[0].StartedAt.Add(a.Timeout)); err != nil {
			return Result{}, err
		}
		if results[g], err = ex.settle(ctx, ops, bodies, etag, true); err != nil {
			return Result{}, fmt.Errorf("plan %d: %w", p.ID, err)
		}
		for i, r := range results[g] {
			if branchGone && r.result == store.OpSucceeded {
				results[g][i] = settled{result: store.OpUncertain, note: "its branch has gone, and main holds it as it was sent, which the branch's merge may have made, or someone in main"}
			}
		}
		// Later bodies may name the objects these made.
		for i, op := range ops {
			if results[g][i].result == store.OpSucceeded {
				ex.wrote(op.Seq, results[g][i].written)
			}
		}
	}
	// Waiting to settle may have outlasted the lock.
	if err := a.Lock.Check(ctx); err != nil {
		return Result{}, fmt.Errorf("plan %d: recovery stopped before recording anything, since this process may no longer hold the apply lock: %w", p.ID, err)
	}
	for g, ops := range groups {
		events := make([]int64, len(ops))
		for i, op := range ops {
			events[i] = op.EventID
		}
		if err := ex.record(ctx, ops, events, results[g], true); err != nil {
			return ex.result, err
		}
	}
	s := recordedEnd(p.Operations)
	if len(groups) > 0 {
		s = stop{
			state: store.PlanFailed, reason: store.StopInterrupted, at: groups[0][0].Seq,
			text: fmt.Sprintf("its apply was interrupted while operation %d was sent", groups[0][0].Seq),
		}
	}
	details, err := json.Marshal(map[string]any{"results": ex.result.Results, "branch_gone": branchGone})
	if err != nil {
		return ex.result, fmt.Errorf("plan %d: write its recovery's details: %w", p.ID, err)
	}
	// The apply's end counts every operation reached, those recorded before
	// it was interrupted too.
	for _, op := range p.Operations {
		if op.Result != "" && op.Result != store.OpStarted {
			ex.result.Results[op.Result]++
		}
	}
	recovered := audit.Event{By: a.By, Action: audit.PlanRecovered, Result: audit.Succeeded, PlanID: p.ID, Details: details}
	ex.result.State, ex.result.StopReason, ex.result.StoppedAt, ex.result.StopError = s.state, s.reason, s.at, s.text
	end, err := ex.endOf(s, []audit.Event{recovered})
	if err != nil {
		return ex.result, err
	}
	if err := a.Store.EndApply(ctx, end); err != nil {
		return ex.result, err
	}
	return ex.result, nil
}

// recordedEnd is the end of an apply that recorded the outcome of every write
// it sent, but not its end, as when recording the end failed: where the
// operations recorded say it stopped, as the executor stops at the first
// that didn't succeed, with the error the store requires it to have;
// applied, if every one succeeded; or interrupted between writes, at the
// first not reached, as a stop between writes is.
func recordedEnd(ops []store.PlanOperation) stop {
	for _, op := range ops {
		s := stop{state: store.PlanFailed, at: op.Seq, text: op.Error}
		switch op.Result {
		case store.OpSucceeded:
			continue
		case store.OpStale:
			s.state, s.reason = store.PlanStale, store.StopStale
		case store.OpRefused:
			s.reason = store.StopRefused
		case store.OpNotSent:
			s.reason = store.StopNotSent
		case store.OpUncertain, store.OpNotMade:
			s.reason = store.StopUncertain
		default:
			s.reason, s.text = store.StopInterrupted, "its apply was interrupted"
		}
		return s
	}
	return stop{state: store.PlanApplied}
}
