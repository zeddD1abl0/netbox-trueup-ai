package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
)

// Branches (docs/adr/0042-follow-a-runs-branch-and-create-branches.md): TrueUp
// records each branch of a NetBox it has run in or created, and follows what
// people do to it in NetBox. A branch merged, archived or deleted takes no
// more runs, and its links to objects only it held either serve every target,
// where main holds their objects, or are given back.

// A branch's states, as TrueUp records them.
const (
	// BranchOpen is a branch TrueUp hasn't seen merged, archived or
	// deleted, or whose merge was reverted.
	BranchOpen = "open"
	// BranchMerged is a branch NetBox said was merged.
	BranchMerged = "merged"
	// BranchArchived is a branch NetBox said was archived, which it does
	// only to a merged branch, dropping its schema.
	BranchArchived = "archived"
	// BranchDeleted is a branch NetBox no longer has.
	BranchDeleted = "deleted"
)

// Why following ended a branch's run, as its event's details give it.
const (
	ReasonBranchMerged  = "branch_merged"
	ReasonBranchDeleted = "branch_deleted"
	// ReasonRunAbandoned is why abandoning a run gives back its branch's
	// links.
	ReasonRunAbandoned = "run_abandoned"
)

// ErrBranchEnded says that a branch was recorded merged or archived,
// so no plan can be recorded in it.
var ErrBranchEnded = errors.New("the branch was merged or archived in NetBox")

// ErrFollowRefused is FollowBranch's error, recording nothing, when its
// decision fails or makes a change CheckFollow refuses: the branch can be
// followed again later, unlike when the database fails.
var ErrFollowRefused = errors.New("following decided no change TrueUp can record")

// RecordedBranch is a branch of a NetBox that TrueUp has run in or created,
// as the database holds it.
type RecordedBranch struct {
	NetBoxURL string
	// SchemaID is its schema ID, which never changes; ID and Name are its
	// NetBox ID and name, as TrueUp last read them.
	SchemaID string
	ID       int64
	Name     string
	State    string
	// CreatedAt is when TrueUp created it, or zero for a branch someone
	// else created.
	CreatedAt time.Time
	// MergedAt is when NetBox says it was merged, and MergedBy the user who
	// merged it, or "" if NetBox didn't say; both are zero while TrueUp
	// doesn't know it merged. A merged or archived branch has MergedAt.
	MergedAt time.Time
	MergedBy string
	// RevertedAt is when TrueUp found its merge reverted, until it is
	// merged again, or zero.
	RevertedAt time.Time
	// EndedAt is when TrueUp found it archived or deleted, or zero.
	EndedAt time.Time
}

// Ended reports whether a branch in a state takes no more plans: merged,
// archived or deleted.
func Ended(state string) bool {
	return state == BranchMerged || state == BranchArchived || state == BranchDeleted
}

// Check checks a branch as the database records it.
func (b RecordedBranch) Check() error {
	switch {
	case b.NetBoxURL == "" || !isText(b.NetBoxURL):
		return fmt.Errorf("a branch must name its NetBox's URL as text, not %q", b.NetBoxURL)
	case !schemaID.MatchString(b.SchemaID):
		return fmt.Errorf("a branch's schema ID is eight lower-case letters and digits, not %q", b.SchemaID)
	case b.ID <= 0 || b.Name == "" || !isText(b.Name):
		return fmt.Errorf("branch %s needs its NetBox ID and its name as text", b.SchemaID)
	case !slices.Contains([]string{BranchOpen, BranchMerged, BranchArchived, BranchDeleted}, b.State):
		return fmt.Errorf("branch %s is in no known state, %q", b.SchemaID, b.State)
	case (b.State == BranchMerged || b.State == BranchArchived) && b.MergedAt.IsZero():
		return fmt.Errorf("branch %s is %s, so it needs the time it was merged", b.SchemaID, b.State)
	case b.State == BranchOpen && (!b.MergedAt.IsZero() || b.MergedBy != ""):
		return fmt.Errorf("branch %s is open, so it isn't merged", b.SchemaID)
	case b.MergedBy != "" && (b.MergedAt.IsZero() || !isText(b.MergedBy)):
		return fmt.Errorf("branch %s: who merged it is text, with when", b.SchemaID)
	case !b.RevertedAt.IsZero() && b.State != BranchOpen && b.State != BranchDeleted:
		return fmt.Errorf("branch %s is %s, so its merge stands", b.SchemaID, b.State)
	case (b.State == BranchArchived || b.State == BranchDeleted) == b.EndedAt.IsZero():
		return fmt.Errorf("branch %s says when it ended if, and only if, it was archived or deleted", b.SchemaID)
	}
	return nil
}

// Same reports whether two records of a branch say the same.
func (b RecordedBranch) Same(o RecordedBranch) bool {
	return b.NetBoxURL == o.NetBoxURL && b.SchemaID == o.SchemaID && b.ID == o.ID && b.Name == o.Name && b.State == o.State &&
		b.CreatedAt.Equal(o.CreatedAt) && b.MergedAt.Equal(o.MergedAt) && b.MergedBy == o.MergedBy &&
		b.RevertedAt.Equal(o.RevertedAt) && b.EndedAt.Equal(o.EndedAt)
}

// Prepare checks a branch and returns it as an engine records it, with its
// times in UTC to the microsecond.
func (b RecordedBranch) Prepare() (RecordedBranch, error) {
	for _, t := range []*time.Time{&b.CreatedAt, &b.MergedAt, &b.RevertedAt, &b.EndedAt} {
		if !t.IsZero() {
			*t = t.UTC().Truncate(time.Microsecond)
		}
	}
	return b, b.Check()
}

// BranchRecord is what TrueUp records of one branch of a NetBox.
type BranchRecord struct {
	// RecordedBranch is its record, whose State is "" for a branch TrueUp
	// holds comparisons or links of but never ran in nor created: its NetBox
	// ID and name are then those its comparisons recorded, if any.
	RecordedBranch
	// Compared says comparisons were recorded in it.
	Compared bool
	// Links counts the links to objects only it holds.
	Links int
}

// Followed reports whether following reads what became of a branch: one
// recorded open or merged, so that a merge, a revert or a deletion is seen,
// and one with comparisons or links that only it holds, until they are
// removed or given back.
func (r BranchRecord) Followed() bool {
	return r.State == BranchOpen || r.State == BranchMerged || r.Compared || r.Links > 0
}

// BranchLink is a link to an object only a branch holds, with the plan whose
// apply made it.
type BranchLink struct {
	Link Link
	// PlanID and RunID are the plan whose operation, applied, made the
	// link, and its run, and ChangeRef its change reference; zero if no
	// operation recorded says, as for a link an interrupted apply's
	// recovery made.
	PlanID, RunID int64
	ChangeRef     string
}

// BranchWrite is an operation of a run in a branch that made a link: a
// create that succeeded, with the object it created, or a link.
type BranchWrite struct {
	PlanID, RunID int64
	ChangeRef     string
	ObjectType    string
	// NetBoxID is the object created or linked.
	NetBoxID int64
}

// MadeBy returns a branch's links with the plan whose operation made each:
// the latest of writes that created or linked its object, of its type, in
// the plans' order. A NetBox object has one link at a time, and a plan
// creates or links an object only while it has none, so an earlier write
// made a link since given back, by abandoning its run or following.
func MadeBy(links []Link, writes []BranchWrite) []BranchLink {
	type key struct {
		typ string
		id  int64
	}
	latest := make(map[key]BranchWrite, len(writes))
	for _, w := range writes {
		k := key{w.ObjectType, w.NetBoxID}
		if f, ok := latest[k]; !ok || w.PlanID > f.PlanID {
			latest[k] = w
		}
	}
	out := make([]BranchLink, len(links))
	for i, l := range links {
		out[i] = BranchLink{Link: l}
		if w, ok := latest[key{l.ObjectType, l.NetBoxID}]; ok {
			out[i].PlanID, out[i].RunID, out[i].ChangeRef = w.PlanID, w.RunID, w.ChangeRef
		}
	}
	return out
}

// BranchFollow follows one branch of a NetBox.
type BranchFollow struct {
	NetBoxURL string
	SchemaID  string
	// Decide decides what to change, in the transaction, from what TrueUp
	// records of the branch; it is given what NetBox said by its caller. It
	// runs while the database is locked for writing, so it must be quick and
	// do no I/O, and an error it returns is returned, wrapped, recording
	// nothing.
	Decide func(FollowState) (FollowChange, error)
	// Name names a link for its audit event, such as Dell / PowerEdge
	// R640; nil names it by its object's JSON.
	Name func(Link) string
}

// FollowState is what TrueUp records of a branch, in the transaction that
// follows it.
type FollowState struct {
	Record BranchRecord
	// Run is its open run, or nil.
	Run *Run
	// Links are the links to objects only it holds, by ID.
	Links []BranchLink
}

// FollowChange is what following a branch changes.
type FollowChange struct {
	// Branch is the branch as it is to be recorded from now on, or nil to
	// leave its record as it is, or without one.
	Branch *RecordedBranch
	// Event is the branch's audit event: BranchMerged, BranchReverted or
	// BranchDeleted, or "" for none. Merged says, for a branch deleted,
	// whether it was merged as far as TrueUp can tell.
	Event  audit.Action
	Merged bool
	// Promote are links of the state's, by ID, to serve every target from
	// now on, since main holds their objects; GiveBack those to give back,
	// since it hasn't got them (Reverting).
	Promote, GiveBack []int64
	// EndRun ends the state's open run, RunFinished or RunAbandoned, or ""
	// to leave it, with Reason, ReasonBranchMerged or ReasonBranchDeleted.
	EndRun string
	Reason string
	// RemoveComparisons removes the comparisons recorded in the branch.
	RemoveComparisons bool
}

// BranchFollowed is what following a branch changed.
type BranchFollowed struct {
	// Branch is the branch's record after, or the zero RecordedBranch for
	// none; Event its event, if it had one.
	Branch RecordedBranch
	Event  audit.Action
	// Promoted and GivenBack are the links changed, as LinkChange gives
	// them.
	Promoted, GivenBack []LinkChange
	// Run is the run following ended, with Plans its plans closed or
	// abandoned, or nil.
	Run   *Run
	Plans []int64
	// Comparisons counts the comparisons removed.
	Comparisons int64
}

// Changed reports whether following changed anything.
func (f BranchFollowed) Changed() bool {
	return f.Event != "" || len(f.Promoted) > 0 || len(f.GivenBack) > 0 || f.Run != nil || f.Comparisons > 0
}

// Check checks a follow.
func (f BranchFollow) Check() error {
	switch {
	case f.NetBoxURL == "" || !isText(f.NetBoxURL):
		return fmt.Errorf("a branch followed must name its NetBox's URL as text, not %q", f.NetBoxURL)
	case !schemaID.MatchString(f.SchemaID):
		return fmt.Errorf("a branch's schema ID is eight lower-case letters and digits, not %q", f.SchemaID)
	case f.Decide == nil:
		return errors.New("following a branch needs its decision")
	}
	return nil
}

// CheckFollow checks, in the transaction, a change following decided against
// the state it decided from, and returns the branch to record, prepared, if
// any: every link it changes is one only the branch holds, once; an event
// goes with a record; and a branch recorded merged, archived or deleted keeps
// no open run.
func CheckFollow(f BranchFollow, st FollowState, c FollowChange) (*RecordedBranch, error) {
	links := map[int64]bool{}
	for _, l := range st.Links {
		links[l.Link.ID] = true
	}
	seen := map[int64]bool{}
	for _, id := range slices.Concat(c.Promote, c.GiveBack) {
		switch {
		case !links[id]:
			return nil, fmt.Errorf("branch %s: link #%d isn't one to an object only the branch holds", f.SchemaID, id)
		case seen[id]:
			return nil, fmt.Errorf("branch %s: link #%d is changed twice", f.SchemaID, id)
		}
		seen[id] = true
	}
	switch {
	case c.EndRun != "" && st.Run == nil:
		return nil, fmt.Errorf("branch %s has no open run to end", f.SchemaID)
	case c.EndRun != "" && c.EndRun != RunFinished && c.EndRun != RunAbandoned:
		return nil, fmt.Errorf("branch %s: a run ends finished or abandoned, not %q", f.SchemaID, c.EndRun)
	case (c.EndRun == "") != (c.Reason == ""):
		return nil, fmt.Errorf("branch %s: a run following ends says why, and only then", f.SchemaID)
	case c.Reason != "" && c.Reason != ReasonBranchMerged && c.Reason != ReasonBranchDeleted:
		return nil, fmt.Errorf("branch %s: a run ends for no known reason, %q", f.SchemaID, c.Reason)
	case c.Event != "" && c.Branch == nil:
		return nil, fmt.Errorf("branch %s: an event goes with the branch's record", f.SchemaID)
	case c.Event != "" && c.Event != audit.BranchMerged && c.Event != audit.BranchReverted && c.Event != audit.BranchDeleted:
		return nil, fmt.Errorf("branch %s: following records no %s", f.SchemaID, c.Event)
	}
	if c.Branch == nil {
		if Ended(st.Record.State) && st.Run != nil && c.EndRun == "" {
			return nil, fmt.Errorf("branch %s is %s, so its open run must end", f.SchemaID, st.Record.State)
		}
		return nil, nil
	}
	b, err := c.Branch.Prepare()
	if err != nil {
		return nil, err
	}
	switch {
	case b.NetBoxURL != f.NetBoxURL || b.SchemaID != f.SchemaID:
		return nil, fmt.Errorf("branch %s: the record is of branch %s of NetBox %s", f.SchemaID, b.SchemaID, printable(b.NetBoxURL))
	case Ended(b.State) && st.Run != nil && c.EndRun == "":
		return nil, fmt.Errorf("branch %s is to be %s, so its open run must end", f.SchemaID, b.State)
	case !st.Record.CreatedAt.Equal(b.CreatedAt):
		return nil, fmt.Errorf("branch %s: following doesn't change when TrueUp created it", f.SchemaID)
	}
	return &b, nil
}

// BranchEvent returns the audit event of what following found of a branch,
// as by's action: the branch, its state, when NetBox says it was merged and
// by whom, whether main showed it merged, and the links promoted and given
// back, and the run it ended, if any.
func BranchEvent(by audit.By, b RecordedBranch, c FollowChange, promoted, givenBack int, run *Run) (audit.Event, error) {
	details := map[string]any{
		"branch": map[string]any{"schema_id": b.SchemaID, "id": b.ID, "name": b.Name},
		"state":  b.State, "links_promoted": promoted, "links_given_back": givenBack, "run": nil,
	}
	if !b.MergedAt.IsZero() {
		details["merged_at"] = b.MergedAt
	}
	if b.MergedBy != "" {
		details["merged_by"] = b.MergedBy
	}
	if c.Event == audit.BranchDeleted {
		details["merged"] = c.Merged
	}
	var runID int64
	if run != nil {
		runID = run.ID
		details["run"] = run.ID
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", c.Event, err)
	}
	return audit.Event{
		By: by, Action: c.Event, Result: audit.Succeeded, Object: b.Name,
		NetBoxURL: b.NetBoxURL, NetBoxBranch: b.SchemaID, RunID: runID, Details: raw,
	}, nil
}

// PromoteChange returns how following makes a link to an object only a
// branch held serve every target, as a change, and its event, link.promoted,
// naming the plan whose apply made it.
func PromoteChange(by audit.By, made BranchLink, name func(Link) string) (LinkChange, audit.Event, error) {
	was := made.Link
	n := linkName(was, name)
	l := was
	l.BranchSchemaID = ""
	details := map[string]any{"link": was.ID, "follows": was.Follows, "linked_at": was.LinkedAt, "branch_only": false}
	if !was.RequestedAt.IsZero() {
		details["requested_at"] = was.RequestedAt
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return LinkChange{}, audit.Event{}, fmt.Errorf("the details of %s: %w", audit.LinkPromoted, err)
	}
	e := audit.Event{
		By: by, Action: audit.LinkPromoted, Result: audit.Succeeded, Source: was.Follows.Source, ObjectType: was.ObjectType, Object: n,
		NetBoxURL: was.NetBoxURL, NetBoxBranch: was.BranchSchemaID, NetBoxID: was.NetBoxID,
		RunID: made.RunID, PlanID: made.PlanID, ChangeRef: made.ChangeRef, Details: raw,
	}
	return LinkChange{Link: l, Name: n, Was: &was}, e, nil
}

// linkName names a link for its event, by name if it gives text, or by its
// object's JSON.
func linkName(l Link, name func(Link) string) string {
	if name == nil {
		return l.Object
	}
	if n := name(l); n != "" && isText(n) {
		return n
	}
	return l.Object
}

// BranchCreate is a branch TrueUp is about to create: the event of its write,
// recorded as started before it is sent.
type BranchCreate struct {
	Event audit.Event
}

// Check checks a create.
func (c BranchCreate) Check() error {
	switch {
	case c.Event.Action != audit.BranchCreated || c.Event.Result != audit.Started:
		return fmt.Errorf("a branch's create records its %s event as started", audit.BranchCreated)
	case c.Event.Object == "":
		return errors.New("a branch's create names the branch")
	}
	return nil
}

// BranchCreated is a branch's create done: the event that completes its
// write's, and the branch, if NetBox made it.
type BranchCreated struct {
	Event audit.Event
	// Branch is the branch made, open, with when TrueUp created it, or nil
	// if it wasn't, or TrueUp can't tell.
	Branch *RecordedBranch
}

// Prepare checks a create done and returns it as an engine records it.
func (c BranchCreated) Prepare() (BranchCreated, error) {
	switch {
	case c.Event.Action != audit.BranchCreated || c.Event.Completes <= 0:
		return BranchCreated{}, fmt.Errorf("a branch's create completes its %s event", audit.BranchCreated)
	case (c.Branch != nil) != (c.Event.Result == audit.Succeeded):
		return BranchCreated{}, errors.New("a branch's create records the branch if, and only if, it succeeded")
	case c.Branch == nil:
		return c, nil
	case c.Branch.State != BranchOpen || c.Branch.CreatedAt.IsZero():
		return BranchCreated{}, fmt.Errorf("branch %s: a branch created is open, with when TrueUp created it", c.Branch.SchemaID)
	}
	b, err := c.Branch.Prepare()
	if err != nil {
		return BranchCreated{}, err
	}
	c.Branch = &b
	return c, nil
}

// RunTarget returns the branch a plan's run records, as TrueUp records it
// when the run is in it: open, with the name and NetBox ID the plan read,
// keeping what it recorded before; or ErrBranchEnded if it was recorded
// merged or archived. A branch recorded deleted is open again, and restored
// says so: NetBox answers alike for a branch deleted and one the token
// can't see, so a branch the plan found ready may have been hidden, or
// restored from a backup. Its merge, if it was recorded merged before it
// was deleted, is forgotten, since NetBox shows it unmerged now. was is the
// branch's record, or nil.
func RunTarget(t Target, was *RecordedBranch) (b RecordedBranch, restored bool, err error) {
	if was == nil {
		return RecordedBranch{NetBoxURL: t.NetBoxURL, SchemaID: t.BranchSchemaID, ID: t.BranchID, Name: t.BranchName, State: BranchOpen}, false, nil
	}
	b = *was
	b.ID, b.Name = t.BranchID, t.BranchName
	switch was.State {
	case BranchMerged, BranchArchived:
		return RecordedBranch{}, false, fmt.Errorf("%w: branch %s is recorded %s", ErrBranchEnded, printable(t.BranchName), was.State)
	case BranchDeleted:
		b.State, b.MergedAt, b.MergedBy, b.EndedAt = BranchOpen, time.Time{}, "", time.Time{}
		return b, true, nil
	}
	return b, false, nil
}

// RestoredEvent returns branch.restored for a branch recorded deleted, was,
// that a plan of run found in NetBox again and recorded open, b.
func RestoredEvent(by audit.By, b, was RecordedBranch, run Run) (audit.Event, error) {
	details := map[string]any{
		"branch":     map[string]any{"schema_id": b.SchemaID, "id": b.ID, "name": b.Name},
		"state":      b.State,
		"deleted_at": was.EndedAt,
		"run":        run.ID,
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", audit.BranchRestored, err)
	}
	return audit.Event{
		By: by, Action: audit.BranchRestored, Result: audit.Succeeded, Object: b.Name,
		NetBoxURL: b.NetBoxURL, NetBoxBranch: b.SchemaID, RunID: run.ID, Details: raw,
	}, nil
}

// CollectBranches returns what TrueUp records of a NetBox's branches, by
// schema ID: the branches recorded, those comparisons were made in, each with
// the NetBox ID and name the first of compared gives it (the lowest, as the
// engines sort them, not the latest: following takes NetBox's own once it
// reads the branch), and the counts of links to objects only a branch holds,
// by schema ID.
func CollectBranches(netboxURL string, recorded []RecordedBranch, compared []Branch, links map[string]int) []BranchRecord {
	by := map[string]*BranchRecord{}
	var order []string
	get := func(schema string) *BranchRecord {
		r, ok := by[schema]
		if !ok {
			r = &BranchRecord{RecordedBranch: RecordedBranch{NetBoxURL: netboxURL, SchemaID: schema}}
			by[schema] = r
			order = append(order, schema)
		}
		return r
	}
	for _, b := range recorded {
		get(b.SchemaID).RecordedBranch = b
	}
	for _, b := range compared {
		r := get(b.SchemaID)
		if r.State == "" && r.ID == 0 {
			r.ID, r.Name = b.NetBoxID, b.Name
		}
		r.Compared = true
	}
	for schema, n := range links {
		get(schema).Links = n
	}
	slices.Sort(order)
	out := make([]BranchRecord, len(order))
	for i, s := range order {
		out[i] = *by[s]
	}
	return out
}

// GiveBackReason is why following gives back a branch's links: the branch
// was merged, as its record says after, or deleted.
func GiveBackReason(after RecordedBranch) string {
	if after.State == BranchMerged || after.State == BranchArchived {
		return ReasonBranchMerged
	}
	return ReasonBranchDeleted
}
