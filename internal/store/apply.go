package store

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
)

// Applying plans (docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md):
// one apply at a time for each NetBox, held by a lock that dies with the
// process (LockApply), and the plan's state, applying until it ends. Each write
// to NetBox is recorded as started before it is sent, and completed once its
// result is known, with the links it makes; a write left started is an
// interrupted apply's, which recovery completes by reading NetBox.

// The states of a plan that was applied, beside those of PlanReady's.
const (
	// PlanApplying is a plan being applied, or one whose apply was
	// interrupted, while no process holds its NetBox's apply lock.
	PlanApplying = "applying"
	// PlanApplied is a plan every operation of which succeeded.
	PlanApplied = "applied"
	// PlanStale is a plan whose apply stopped because NetBox changed since
	// it was built.
	PlanStale = "stale"
	// PlanFailed is a plan whose apply stopped at a write NetBox refused,
	// one that wasn't sent or whose outcome is uncertain, or one that was
	// stopped or interrupted.
	PlanFailed = "failed"
)

// The results of an operation, which is reached in order.
const (
	// OpStarted is a write recorded as started, which may have been sent.
	OpStarted = "started"
	// OpSucceeded is a write NetBox made, or a link recorded.
	OpSucceeded = "succeeded"
	// OpStale is an operation not sent, or refused with 412, because NetBox
	// changed since the plan read it.
	OpStale = "stale"
	// OpRefused is a write NetBox refused, which made no change.
	OpRefused = "refused"
	// OpNotSent is a write TrueUp didn't send.
	OpNotSent = "not_sent"
	// OpUncertain is a write that may have been made, which reading NetBox
	// again couldn't settle.
	OpUncertain = "uncertain"
	// OpNotMade is a write whose outcome was uncertain, that NetBox, read
	// again, showed wasn't made.
	OpNotMade = "not_made"
)

// Why an apply stopped.
const (
	StopStale       = "stale"
	StopRefused     = "refused"
	StopNotSent     = "not_sent"
	StopUncertain   = "uncertain"
	StopInterrupted = "interrupted"
	StopStopped     = "stopped"
)

// ErrApplying says that a plan of the NetBox is being applied, or that its
// apply was interrupted, so its links, or the run, can't change until it
// ends or is recovered.
var ErrApplying = errors.New("a plan of this NetBox is being applied, or its apply was interrupted")

// ErrApplyLocked says that another process holds the NetBox's apply lock.
var ErrApplyLocked = errors.New("another apply of this NetBox is running")

// ErrNotReady says that a plan can't be applied: it isn't its run's ready
// plan, or its run isn't open, or it is of another NetBox.
var ErrNotReady = errors.New("the plan can't be applied")

// ErrNotApplying says that a plan is no longer being applied, or that an
// operation isn't in the state a write's record needs, as when another
// process recovered the apply.
var ErrNotApplying = errors.New("the plan's apply isn't as this process left it")

// ApplyLock is a NetBox's apply lock, held by one process at a time, and
// released by the operating system or the database when the process dies.
type ApplyLock interface {
	// Check returns an error if the lock may no longer be held, as when the
	// connection that holds it on PostgreSQL has gone.
	Check(ctx context.Context) error
	// Unlock releases it.
	Unlock() error
}

// Apply is what a plan's record says of its apply.
type Apply struct {
	// StartedAt and EndedAt are when it started and ended, or zero.
	StartedAt, EndedAt time.Time
	// EventID is its plan.applied event recorded as started, or 0.
	EventID int64
	// StopReason is why it stopped, one of the Stop constants, or "";
	// StoppedAt the operation it stopped at, or 0; and StopError what went
	// wrong, or "".
	StopReason string
	StoppedAt  int64
	StopError  string
}

// Applied reports whether a plan in a state was applied, whole or in part:
// it keeps its operations and their results.
func Applied(state string) bool {
	return state == PlanApplying || state == PlanApplied || state == PlanStale || state == PlanFailed
}

// ApplyStart starts applying a plan.
type ApplyStart struct {
	PlanID    int64
	NetBoxURL string
	// Verify is called in the transaction that starts the apply, holding
	// the links lock, with the plan as it is recorded: its error, as when
	// the plan has gone stale, leaves everything as it was.
	Verify func(ApplyState) error
	// Event is the plan.applied event to record as started, which names the
	// person applying the plan, who approves it.
	Event audit.Event
}

// ApplyState is what ApplyStart.Verify decides from: the plan whole and its
// run, the NetBox's links as they are, and for each source the plan read,
// its loads and its latest snapshot's files.
type ApplyState struct {
	Run     Run
	Plan    Plan
	Links   []Link
	Sources map[string]SourceNow
}

// SourceNow is a source as it is recorded now.
type SourceNow struct {
	// Found says the source has a snapshot.
	Found  bool
	Status LoadStatus
	// Digests are its latest snapshot's files' digests, by path.
	Digests map[string]string
}

// ApplyStarted is what BeginApply started: the plan, and its event.
type ApplyStarted struct {
	Run     Run
	Plan    Plan
	EventID int64
}

// Check checks a start.
func (a ApplyStart) Check() error {
	switch {
	case a.PlanID <= 0:
		return fmt.Errorf("plan %d isn't a plan", a.PlanID)
	case a.NetBoxURL == "" || !isText(a.NetBoxURL):
		return fmt.Errorf("an apply must name its NetBox's URL as text, not %q", a.NetBoxURL)
	case a.Verify == nil:
		return errors.New("an apply must verify its plan")
	case a.Event.Action != audit.PlanApplied || a.Event.Result != audit.Started || a.Event.PlanID != a.PlanID:
		return fmt.Errorf("an apply records plan %d's plan.applied event as started", a.PlanID)
	}
	return nil
}

// CheckReady checks, in the transaction that starts an apply, that a plan
// can be applied: its run's ready plan, of the NetBox, in a run that is open.
func CheckReady(start ApplyStart, run Run, p Plan) error {
	switch {
	case run.NetBoxURL != start.NetBoxURL:
		return fmt.Errorf("%w: plan %d is of NetBox %s, not %s", ErrNotReady, p.ID, printable(run.NetBoxURL), start.NetBoxURL)
	case run.State != RunOpen:
		return fmt.Errorf("%w: plan %d's run, %d, is %s", ErrNotReady, p.ID, run.ID, run.State)
	case p.State == PlanApplying:
		return fmt.Errorf("%w: plan %d is being applied, or its apply was interrupted", ErrApplying, p.ID)
	case p.State != PlanReady:
		return fmt.Errorf("%w: plan %d is %s", ErrNotReady, p.ID, p.State)
	}
	return nil
}

// WritesStart records operations of a plan being applied as started, each
// with its write's audit event, before the writes are sent: those of one
// request, such as a bulk create.
type WritesStart struct {
	PlanID int64
	Seqs   []int64
	// Events are one for each operation, recorded as started.
	Events []audit.Event
}

// Check checks a start of writes.
func (w WritesStart) Check() error {
	switch {
	case w.PlanID <= 0:
		return fmt.Errorf("plan %d isn't a plan", w.PlanID)
	case len(w.Seqs) == 0 || len(w.Seqs) != len(w.Events):
		return fmt.Errorf("plan %d: writes started need one event for each operation, %d for %d", w.PlanID, len(w.Events), len(w.Seqs))
	}
	seen := map[int64]bool{}
	for i, seq := range w.Seqs {
		e := w.Events[i]
		switch {
		case seq <= 0 || seen[seq]:
			return fmt.Errorf("plan %d: operation %d started twice, or isn't one", w.PlanID, seq)
		case e.Result != audit.Started || e.PlanID != w.PlanID || (e.Action != audit.ObjectCreated && e.Action != audit.ObjectUpdated):
			return fmt.Errorf("plan %d: operation %d's write is recorded as an object's, started, of the plan", w.PlanID, seq)
		}
		seen[seq] = true
	}
	return nil
}

// WriteDone is an operation's result.
type WriteDone struct {
	Seq    int64
	Result string
	// WrittenID is the ID of the object a create made, or 0; RequestID
	// NetBox's request ID, or ""; Error what went wrong, or "".
	WrittenID int64
	RequestID string
	Error     string
	// Event completes the operation's started event; nil for an operation
	// that wasn't started, which sent nothing: a link, or one found stale
	// before it was sent.
	Event *audit.Event
}

// WritesDone records operations' results, and the links they make.
type WritesDone struct {
	PlanID int64
	Writes []WriteDone
	// Links are the links the writes make: a request linked, or a link
	// added, as LinkChange gives them, with Loads the plan's sources, which
	// their definitions must be of. Their events name the plan.
	Links []LinkChange
	Loads []SourceLoad
}

// Check checks writes done.
func (w WritesDone) Check() error {
	if w.PlanID <= 0 {
		return fmt.Errorf("plan %d isn't a plan", w.PlanID)
	}
	seen := map[int64]bool{}
	for _, d := range w.Writes {
		switch {
		case d.Seq <= 0 || seen[d.Seq]:
			return fmt.Errorf("plan %d: operation %d done twice, or isn't one", w.PlanID, d.Seq)
		case !slices.Contains([]string{OpSucceeded, OpStale, OpRefused, OpNotSent, OpUncertain, OpNotMade}, d.Result):
			return fmt.Errorf("plan %d: operation %d has no known result, %q", w.PlanID, d.Seq, d.Result)
		case d.WrittenID < 0 || d.WrittenID > 0 && d.Result != OpSucceeded:
			return fmt.Errorf("plan %d: operation %d names an object written, %d, but didn't succeed", w.PlanID, d.Seq, d.WrittenID)
		case !isText(d.RequestID) || !isText(d.Error):
			return fmt.Errorf("plan %d: operation %d's request ID and error must be text", w.PlanID, d.Seq)
		case (d.Result == OpSucceeded) != (d.Error == ""):
			return fmt.Errorf("plan %d: operation %d must say what went wrong if, and only if, it didn't succeed", w.PlanID, d.Seq)
		case d.Event != nil && (d.Event.Completes <= 0 || d.Event.PlanID != w.PlanID):
			return fmt.Errorf("plan %d: operation %d's event must complete its write's, of the plan", w.PlanID, d.Seq)
		}
		seen[d.Seq] = true
	}
	for _, c := range w.Links {
		if c.Remove {
			return fmt.Errorf("plan %d: an apply makes links, and removes none", w.PlanID)
		}
	}
	return nil
}

// CheckDone checks, in the transaction that records it, an operation's
// result against its record: one started is completed with its event, and
// one not started was reached but not sent, so has no event.
func CheckDone(planID int64, op PlanOperation, d WriteDone) error {
	switch {
	case op.Result == OpStarted && (d.Event == nil || d.Event.Completes != op.EventID):
		return fmt.Errorf("%w: plan %d's operation %d was started, so its result completes its event, %d", ErrNotApplying, planID, d.Seq, op.EventID)
	case op.Result == "" && d.Event != nil:
		return fmt.Errorf("%w: plan %d's operation %d wasn't started, so its result completes no event", ErrNotApplying, planID, d.Seq)
	case op.Result != "" && op.Result != OpStarted:
		return fmt.Errorf("%w: plan %d's operation %d is %s already", ErrNotApplying, planID, d.Seq, op.Result)
	case d.WrittenID != 0 && op.Kind != "create":
		return fmt.Errorf("plan %d: operation %d is a %s, which writes no new object", planID, d.Seq, op.Kind)
	}
	return nil
}

// ApplyEnd ends an apply.
type ApplyEnd struct {
	PlanID int64
	// State is PlanApplied, PlanStale or PlanFailed, with StopReason,
	// StoppedAt and StopError for the last two.
	State      string
	StopReason string
	StoppedAt  int64
	StopError  string
	// Event completes the plan.applied event recorded as started, and
	// Others are recorded with it, such as plan.recovered.
	Event  audit.Event
	Others []audit.Event
}

// Check checks an end.
func (e ApplyEnd) Check() error {
	switch {
	case e.PlanID <= 0:
		return fmt.Errorf("plan %d isn't a plan", e.PlanID)
	case e.State != PlanApplied && e.State != PlanStale && e.State != PlanFailed:
		return fmt.Errorf("plan %d: an apply ends applied, stale or failed, not %q", e.PlanID, e.State)
	case (e.State == PlanApplied) != (e.StopReason == ""):
		return fmt.Errorf("plan %d: an apply says why it stopped if, and only if, it did", e.PlanID)
	case e.StopReason != "" && !slices.Contains([]string{StopStale, StopRefused, StopNotSent, StopUncertain, StopInterrupted, StopStopped}, e.StopReason):
		return fmt.Errorf("plan %d: an apply stopped for no known reason, %q", e.PlanID, e.StopReason)
	case (e.State == PlanStale) != (e.StopReason == StopStale):
		return fmt.Errorf("plan %d: an apply is stale if, and only if, it stopped because NetBox changed", e.PlanID)
	case e.StoppedAt < 0 || e.StoppedAt > 0 && e.StopReason == "":
		return fmt.Errorf("plan %d: an apply stopped at operation %d with no reason", e.PlanID, e.StoppedAt)
	case !isText(e.StopError) || (e.StopReason == "") != (e.StopError == ""):
		return fmt.Errorf("plan %d: an apply that stopped says what went wrong, as text", e.PlanID)
	case e.Event.Action != audit.PlanApplied || e.Event.Completes <= 0 || e.Event.PlanID != e.PlanID:
		return fmt.Errorf("plan %d: an apply's end completes its plan.applied event", e.PlanID)
	case (e.State == PlanApplied) != (e.Event.Result == audit.Succeeded):
		return fmt.Errorf("plan %d: an apply's event succeeds if, and only if, the plan was applied", e.PlanID)
	}
	return nil
}

// WriteFilter chooses the writes history lists: operations that were
// reached, of applied plans.
type WriteFilter struct {
	// RunID, PlanID and ChangeRef choose by the plan, where they aren't 0 or
	// "", and Since and Until by when each was done, where they aren't zero.
	RunID, PlanID int64
	ChangeRef     string
	Since, Until  time.Time
	// Max is the most to return, the latest, or 0 for all.
	Max int
}

// Write is an operation that was reached, with its plan and run.
type Write struct {
	Run       Run
	PlanID    int64
	PlanState string
	ChangeRef string
	Operation PlanOperation
}

// LinksIn returns the links as a target sees them: a link to an object only
// another branch holds is, there, the request it was, with no NetBox ID and
// no time linked, keeping its BranchSchemaID to say where it is linked
// (InOtherBranch). branch is the target's branch's schema ID, or "" for main.
func LinksIn(links []Link, branch string) []Link {
	out := make([]Link, len(links))
	for i, l := range links {
		if l.BranchSchemaID != "" && l.BranchSchemaID != branch {
			l.NetBoxID, l.LinkedAt = 0, time.Time{}
		}
		out[i] = l
	}
	return out
}

// InOtherBranch reports whether a link, as LinksIn gives it, is linked only
// in another branch than the target's.
func (l Link) InOtherBranch() bool {
	return l.BranchSchemaID != "" && l.NetBoxID == 0
}

// RevertEvent is the event of a link to an object only a branch held, given
// back (Reverting): link.reverted for one that is a request again, or
// link.removed for one removed. It names the plan whose apply made the link,
// and its run, and why it was given back: reason, ReasonRunAbandoned, with
// the run abandoned, or ReasonBranchMerged or ReasonBranchDeleted, for a
// branch whose main hasn't got the object.
func RevertEvent(by audit.By, made BranchLink, remove bool, name, reason string, abandoned int64) (audit.Event, error) {
	was := made.Link
	action := audit.LinkReverted
	details := map[string]any{"link": was.ID, "follows": was.Follows, "linked_at": was.LinkedAt, "branch_only": true, "reason": reason}
	if remove {
		action = audit.LinkRemoved
	}
	if !was.RequestedAt.IsZero() {
		details["requested_at"] = was.RequestedAt
	}
	if abandoned != 0 {
		details["run_abandoned"] = abandoned
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", action, err)
	}
	return audit.Event{
		By: by, Action: action, Result: audit.Succeeded, Source: was.Follows.Source, ObjectType: was.ObjectType, Object: name,
		NetBoxURL: was.NetBoxURL, NetBoxBranch: was.BranchSchemaID, NetBoxID: was.NetBoxID,
		RunID: made.RunID, PlanID: made.PlanID, ChangeRef: made.ChangeRef, Details: raw,
	}, nil
}

// RevertChange returns how a link to an object only a branch held is given
// back, as a change, and its event (RevertEvent), named by name, or by its
// object's JSON if name is nil.
func RevertChange(by audit.By, made BranchLink, name func(Link) string, reason string, abandoned int64) (LinkChange, audit.Event, error) {
	was := made.Link
	n := linkName(was, name)
	back, remove := Reverting(was)
	e, err := RevertEvent(by, made, remove, n, reason, abandoned)
	if err != nil {
		return LinkChange{}, audit.Event{}, err
	}
	return LinkChange{Link: back, Remove: remove, Name: n, Was: &was}, e, nil
}

// ApplyLockKey names a NetBox's apply lock: the first four bytes of its URL's
// SHA-256. Two NetBoxes whose keys clash share a lock, so that their applies
// take turns, which is all that follows.
func ApplyLockKey(netboxURL string) uint32 {
	sum := sha256.Sum256([]byte(netboxURL))
	return binary.BigEndian.Uint32(sum[:4])
}

// ApplyEvent returns an event of a plan's apply as an engine records it,
// naming the plan, its run, its target and its change reference, whatever the
// caller gave.
func ApplyEvent(e audit.Event, run Run, planID int64, changeRef string) audit.Event {
	e.RunID, e.PlanID, e.ChangeRef = run.ID, planID, changeRef
	e.NetBoxURL, e.NetBoxBranch = run.NetBoxURL, run.BranchSchemaID
	return e
}

// ApplyLinkEvent returns the audit event of a link an apply makes, as
// LinkEvent does, naming the plan and its run.
func ApplyLinkEvent(by audit.By, linkRun LinkRun, c LinkChange, run Run, planID int64, changeRef string) (audit.Event, error) {
	e, err := LinkEvent(by, linkRun, c)
	if err != nil {
		return audit.Event{}, err
	}
	e.RunID, e.PlanID, e.ChangeRef = run.ID, planID, changeRef
	return e, nil
}

// CheckApplying checks that no plan of a NetBox is being applied, nor its
// apply interrupted, before its links change, given the plans that are: it
// returns an error wrapping ErrApplying otherwise.
func CheckApplying(applying []int64) error {
	if len(applying) == 0 {
		return nil
	}
	return fmt.Errorf("%w: plan %d", ErrApplying, applying[0])
}

// Reverting returns how a link to an object only a branch held is given back
// when the branch's run is abandoned: a request again, as it was before it
// was linked, or removed, for one made with no request, or that follows
// NetBox now, which no request may.
func Reverting(l Link) (back Link, remove bool) {
	if l.RequestedAt.IsZero() || l.Follows.NetBox() {
		return l, true
	}
	l.NetBoxID, l.LinkedAt, l.BranchSchemaID = 0, time.Time{}, ""
	return l, false
}

// CheckStart checks, in the transaction that records it, that an operation
// can be started: a write, not yet reached.
func CheckStart(planID int64, kind, result string, seq int64) error {
	switch {
	case kind == "link":
		return fmt.Errorf("plan %d: operation %d is a link, which writes nothing to NetBox", planID, seq)
	case result != "":
		return fmt.Errorf("%w: plan %d's operation %d is %s already", ErrNotApplying, planID, seq, result)
	}
	return nil
}

// CheckEnd checks, in the transaction that records it, that an apply can
// end: no write it started is left without its result.
func CheckEnd(end ApplyEnd, started int64) error {
	if started > 0 {
		return fmt.Errorf("plan %d: %d writes it started have no result yet", end.PlanID, started)
	}
	return nil
}
