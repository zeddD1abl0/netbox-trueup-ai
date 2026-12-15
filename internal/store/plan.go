package store

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
)

// Runs and plans (docs/adr/0040-plan-in-runs-against-main-or-a-branch.md):
// a run is a person's work to true-up one target, main or a branch, from
// its first plan until it is finished or abandoned; each plan in it records
// what applying it would write to NetBox, and what it was built from.

// A run's states.
const (
	RunOpen      = "open"
	RunFinished  = "finished"
	RunAbandoned = "abandoned"
)

// A plan's states.
const (
	// PlanReady is a run's latest plan, which can be applied.
	PlanReady = "ready"
	// PlanSuperseded is a plan a later plan of its run replaced.
	PlanSuperseded = "superseded"
	// PlanClosed and PlanAbandoned are a ready plan whose run was finished
	// or abandoned.
	PlanClosed    = "closed"
	PlanAbandoned = "abandoned"
)

// ErrLinksChanged says that a NetBox's links or requests changed while a
// plan was built from them, so it must be built again.
var ErrLinksChanged = errors.New("the links or requests changed while the plan was built")

// ErrNoOpenRun says that no open run matches.
var ErrNoOpenRun = errors.New("no open run matches")

// ErrSeveralOpenRuns says that a branch name matches several open runs,
// of branches of that name, so the run must be named by its ID.
var ErrSeveralOpenRuns = errors.New("several open runs match")

// Target is what a run trues up: a NetBox's main, or one of its branches.
type Target struct {
	NetBoxURL string
	// BranchSchemaID is the branch's schema ID, which never changes, or ""
	// for main; BranchID and BranchName are its NetBox ID and name.
	BranchSchemaID string
	BranchID       int64
	BranchName     string
}

// Check checks a target as the database records it.
func (t Target) Check() error {
	switch {
	case t.NetBoxURL == "" || !isText(t.NetBoxURL):
		return fmt.Errorf("a target must name its NetBox's URL as text, not %q", t.NetBoxURL)
	case t.BranchSchemaID == "" && (t.BranchID != 0 || t.BranchName != ""):
		return errors.New("main has no branch ID or name")
	case t.BranchSchemaID == "":
		return nil
	case !schemaID.MatchString(t.BranchSchemaID):
		return fmt.Errorf("a branch's schema ID is eight lower-case letters and digits, not %q", t.BranchSchemaID)
	case t.BranchID <= 0 || t.BranchName == "" || !isText(t.BranchName):
		return fmt.Errorf("branch %s needs its NetBox ID and its name as text", t.BranchSchemaID)
	}
	return nil
}

// Run is a run, as the database holds it.
type Run struct {
	ID int64
	Target
	State     string
	StartedAt time.Time
	// EndedAt is when it was finished or abandoned, or zero while open.
	EndedAt time.Time
	// Plans are its plans, oldest first, without what each holds: Runs
	// gives them.
	Plans []PlanSummary
	// Branch is its branch as TrueUp records it now, which Runs, Writes,
	// RecordPlan and EndRun give, or nil for main.
	Branch *RecordedBranch
}

// PlanSummary is a plan without what it holds.
type PlanSummary struct {
	ID        int64
	State     string
	ChangeRef string
	BuiltAt   time.Time
}

// Plan is a plan, as the database holds it.
type Plan struct {
	ID, RunID int64
	State     string
	// ChangeRef is the change reference its command was given, or "".
	ChangeRef string
	BuiltAt   time.Time
	// NetBoxVersion is NetBox's version as it was read, and Release the
	// release of TrueUp that built it.
	NetBoxVersion string
	Release       string
	// Scope, Counts and Report are JSON objects: what it covered, its
	// counts, and the objects it blocked or reported, with the reasons.
	Scope, Counts, Report json.RawMessage
	// Sources are the sources it read; Files the files its definitions
	// came from; Operations what it writes, in order. A plan that can no
	// longer be applied keeps its sources, but not its files or operations.
	Sources    []PlanSource
	Files      []PlanFile
	Operations []PlanOperation
	// Apply is what its apply recorded, if it was applied.
	Apply Apply
}

// PlanSource is a source a plan read: its snapshot's version, and its load.
type PlanSource struct {
	SourceLoad
	Version string
}

// PlanFile is a file a plan's definitions came from, and its digest.
type PlanFile struct {
	Source, Path, Digest string
}

// PlanOperation is one of a plan's operations.
type PlanOperation struct {
	// Seq is its number in the plan, from 1.
	Seq  int64
	Kind string
	// ObjectType is the type of the object written; Object the identity of
	// the object it is for, as JSON; Path the template's path in it, or "".
	ObjectType string
	Object     string
	Path       string
	// NetBoxID is the object updated or linked, or 0 for a create.
	NetBoxID int64
	// LinkID is the link or request it acts for, or 0; NewLink, for a
	// prerequisite's create, what the link it adds follows.
	LinkID  int64
	NewLink *Follows
	// ETag is the object's ETag, as it was read; or ETagFrom the number of
	// the earlier operation whose answer gives it.
	ETag     string
	ETagFrom int64
	// Body is what is sent, a JSON object, or nil for a link; Changes, a
	// JSON array, what an update changes.
	Body    json.RawMessage
	Changes json.RawMessage
	// Source and File are the definition's it comes from, or "".
	Source, File string

	// Result is what became of it when its plan was applied, one of the Op
	// constants, or "" if it wasn't reached. EventID is its write's event
	// recorded as started, or 0; StartedAt when it was, and DoneAt when its
	// result was recorded, or zero. WrittenID is the object a create made,
	// RequestID NetBox's request ID, and Error what went wrong, each zero or
	// "" where it doesn't apply.
	Result            string
	EventID           int64
	StartedAt, DoneAt time.Time
	WrittenID         int64
	RequestID, Error  string
}

// PlanRun is a plan to record, with what it was built from.
type PlanRun struct {
	Target Target
	// Loads are one for each source read, each still its source's latest.
	Loads []SourceLoad
	// Links are the NetBox's links and requests as the plan read them,
	// still exactly those recorded.
	Links []Link
	// Start says to start a run if the target has none open; without it,
	// nothing is recorded then.
	Start bool
	// Plan is the plan: its ID, run and state are the store's.
	Plan Plan
}

// PlanRecorded is what RecordPlan recorded.
type PlanRecorded struct {
	// Run is the run the plan is in, or the zero Run if nothing was
	// recorded; Started says the plan started it.
	Run     Run
	Started bool
	// PlanID is the plan's ID, or 0 if nothing was recorded; Superseded the
	// run's plan it superseded, or 0.
	PlanID     int64
	Superseded int64
	// Restored is the branch's record before the plan, when it was recorded
	// deleted and is open again (RunTarget), or nil.
	Restored *RecordedBranch
}

// RunEnd chooses a run to finish or abandon: by its ID, of the NetBox
// named if one is, or the open run of a NetBox's main, or of its branch of
// a name, as the run's latest plan read it.
type RunEnd struct {
	ID         int64
	NetBoxURL  string
	BranchName string
	// State is RunFinished or RunAbandoned.
	State string
	// Name names a link an abandoned run gives back for its audit event,
	// such as Dell / PowerEdge R640; nil names it by its object's JSON.
	Name func(Link) string
}

// RunEnded is what EndRun ended.
type RunEnded struct {
	Run Run
	// Plans are the plans it closed or abandoned.
	Plans []int64
	// Reverted are the links to objects only the run's branch held that
	// abandoning it gave back: requests again, or removed (Reverting).
	Reverted []LinkChange
}

// Prepare checks a plan to record, and returns it as an engine records it:
// times in UTC to the microsecond, and JSON compacted.
func (r PlanRun) Prepare() (PlanRun, error) {
	if err := r.Target.Check(); err != nil {
		return PlanRun{}, err
	}
	run, err := LinkRun{NetBoxURL: r.Target.NetBoxURL, Loads: r.Loads}.Prepare()
	if err != nil {
		return PlanRun{}, err
	}
	r.Loads = run.Loads
	p := &r.Plan
	switch {
	case p.ChangeRef != "" && !isText(p.ChangeRef):
		return PlanRun{}, fmt.Errorf("a plan's change reference must be text, not %q", p.ChangeRef)
	case p.Release == "" || !isText(p.Release):
		return PlanRun{}, fmt.Errorf("a plan must name the release that built it as text, not %q", p.Release)
	case !isText(p.NetBoxVersion):
		return PlanRun{}, fmt.Errorf("a plan's NetBox version must be text, not %q", p.NetBoxVersion)
	case p.BuiltAt.IsZero():
		return PlanRun{}, errors.New("a plan must say when it was built")
	}
	p.BuiltAt = p.BuiltAt.UTC().Truncate(time.Microsecond)
	for _, j := range []struct {
		name string
		v    *json.RawMessage
	}{{"scope", &p.Scope}, {"counts", &p.Counts}, {"report", &p.Report}} {
		if *j.v, err = compactJSON(*j.v, '{'); err != nil {
			return PlanRun{}, fmt.Errorf("a plan's %s: %w", j.name, err)
		}
	}
	sources := map[string]bool{}
	for k, s := range p.Sources {
		switch {
		case s.Source == "" || !isText(s.Source) || !isText(s.Version) || s.Version == "":
			return PlanRun{}, fmt.Errorf("a plan's source must be named, with its version, as text: %q at %q", s.Source, s.Version)
		case sources[s.Source]:
			return PlanRun{}, fmt.Errorf("a plan reads source %s twice", s.Source)
		case s.LoadedAt.IsZero():
			return PlanRun{}, fmt.Errorf("source %s: a plan's load must say when it started", s.Source)
		}
		for _, v := range []string{s.Loaded.Version, s.Loaded.Reader, s.Loaded.Settings} {
			if v == "" || !isText(v) {
				return PlanRun{}, fmt.Errorf("source %s: a plan's load needs its version, reader and settings as text", s.Source)
			}
		}
		sources[s.Source] = true
		p.Sources[k].LoadedAt = s.LoadedAt.UTC().Truncate(time.Microsecond)
	}
	files := map[PlanFile]bool{}
	for _, f := range p.Files {
		key := PlanFile{Source: f.Source, Path: f.Path}
		switch {
		case !sources[f.Source]:
			return PlanRun{}, fmt.Errorf("file %s of source %s, which the plan doesn't read", printable(f.Path), printable(f.Source))
		case f.Path == "" || !isText(f.Path) || !validDigest(f.Digest):
			return PlanRun{}, fmt.Errorf("file %s of source %s needs a path as text and a digest", printable(f.Path), f.Source)
		case files[key]:
			return PlanRun{}, fmt.Errorf("file %s of source %s is listed twice", f.Path, f.Source)
		}
		files[key] = true
	}
	for k := range p.Operations {
		if err := prepareOperation(&p.Operations[k], int64(k+1)); err != nil {
			return PlanRun{}, fmt.Errorf("a plan's operation %d: %w", k+1, err)
		}
	}
	for _, l := range r.Links {
		if l.NetBoxURL != r.Target.NetBoxURL {
			return PlanRun{}, fmt.Errorf("link #%d is of NetBox %s, not the plan's", l.ID, printable(l.NetBoxURL))
		}
	}
	return r, nil
}

// prepareOperation checks an operation, numbered seq, as the database
// records it.
func prepareOperation(op *PlanOperation, seq int64) error {
	var err error
	switch {
	case op.Seq != seq:
		return fmt.Errorf("is numbered %d", op.Seq)
	case op.Kind != "create" && op.Kind != "update" && op.Kind != "link":
		return fmt.Errorf("is of no known kind, %q", op.Kind)
	case op.ObjectType == "" || !isText(op.ObjectType) || !isText(op.Path) || !isText(op.Source) || !isText(op.File):
		return errors.New("must name its object's type, and its path, source and file, as text")
	case (op.Kind == "create") != (op.NetBoxID == 0) || op.NetBoxID < 0:
		return fmt.Errorf("a %s has a NetBox ID if, and only if, it isn't a create", op.Kind)
	case op.LinkID < 0 || op.LinkID != 0 && op.NewLink != nil:
		return errors.New("acts for a link, or adds one, not both")
	case op.Kind != "create" && op.NewLink != nil:
		return fmt.Errorf("a %s adds no link", op.Kind)
	case op.Kind == "create" && (op.ETag != "" || op.ETagFrom != 0):
		return errors.New("a create has no ETag")
	case op.Kind == "update" && (op.ETag == "") == (op.ETagFrom == 0):
		return errors.New("an update needs an ETag, or the operation whose answer gives it")
	case op.Kind == "link" && (op.ETag == "" || op.ETagFrom != 0):
		return errors.New("a link needs the object's ETag")
	case op.ETagFrom < 0 || op.ETagFrom >= seq:
		return fmt.Errorf("takes its ETag from operation %d, which isn't before it", op.ETagFrom)
	case !isText(op.ETag):
		return errors.New("its ETag isn't text")
	case (op.Kind == "link") != (op.Body == nil):
		return errors.New("has a body if, and only if, it isn't a link")
	case op.Result != "" || op.EventID != 0 || !op.StartedAt.IsZero() || !op.DoneAt.IsZero() || op.WrittenID != 0 || op.RequestID != "" || op.Error != "":
		return errors.New("a plan recorded has applied nothing yet")
	}
	if op.NewLink != nil {
		if err := op.NewLink.check(); err != nil || op.NewLink.NetBox() {
			return fmt.Errorf("adds a link that follows no definition: %w", cmp.Or(err, errors.New("it follows NetBox")))
		}
	}
	object, err := compactJSON(json.RawMessage(op.Object), '{')
	if err != nil {
		return fmt.Errorf("its object: %w", err)
	}
	op.Object = string(object)
	if op.Body != nil {
		if op.Body, err = compactJSON(op.Body, '{'); err != nil {
			return fmt.Errorf("its body: %w", err)
		}
	}
	if op.Changes == nil {
		op.Changes = json.RawMessage(`[]`)
	}
	if op.Changes, err = compactJSON(op.Changes, '['); err != nil {
		return fmt.Errorf("its changes: %w", err)
	}
	return nil
}

// compactJSON compacts a JSON object ('{') or array ('['), in UTF-8, with
// no NUL bytes, which PostgreSQL's text can't hold (an escaped one is six
// characters of text).
func compactJSON(raw json.RawMessage, kind byte) (json.RawMessage, error) {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return nil, fmt.Errorf("isn't JSON: %w", err)
	}
	out := b.Bytes()
	if len(out) == 0 || out[0] != kind || !isText(string(out)) {
		return nil, fmt.Errorf("isn't a JSON %s in UTF-8, without NUL bytes", map[byte]string{'{': "object", '[': "array"}[kind])
	}
	return out, nil
}

// CheckLinks checks that the links a plan read are the NetBox's links and
// requests as they are recorded now: the same, and no more.
func CheckLinks(read, current []Link) error {
	byID := func(a, b Link) int { return cmp.Compare(a.ID, b.ID) }
	read, current = slices.SortedFunc(slices.Values(read), byID), slices.SortedFunc(slices.Values(current), byID)
	if len(read) != len(current) {
		return fmt.Errorf("%w: %d were read, and %d are recorded", ErrLinksChanged, len(read), len(current))
	}
	for k, r := range read {
		c := current[k]
		if r.ID != c.ID || r.ObjectType != c.ObjectType || r.NetBoxID != c.NetBoxID || r.Follows != c.Follows ||
			r.Object != c.Object || !r.RequestedAt.Equal(c.RequestedAt) || !r.LinkedAt.Equal(c.LinkedAt) {
			return fmt.Errorf("%w: #%d", ErrLinksChanged, cmp.Or(r.ID, c.ID))
		}
	}
	return nil
}

// RunEvent is the event of a run started, finished or abandoned, with the
// plans it closed or abandoned, if any.
func RunEvent(by audit.By, action audit.Action, run Run, planID int64, changeRef string, plans []int64, reason string) (audit.Event, error) {
	details := map[string]any{"target": targetDetails(run.Target)}
	if action != audit.RunStarted {
		if plans == nil {
			plans = []int64{}
		}
		details["plans"] = plans
	}
	if reason != "" {
		details["reason"] = reason
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return audit.Event{}, fmt.Errorf("write run %d's event: %w", run.ID, err)
	}
	return audit.Event{
		By: by, Action: action, Result: audit.Succeeded, NetBoxURL: run.NetBoxURL, NetBoxBranch: run.BranchSchemaID,
		RunID: run.ID, PlanID: planID, ChangeRef: changeRef, Details: raw,
	}, nil
}

// PlanEvent is the event of a plan built: its counts, the sources' versions,
// and the plan it superseded.
func PlanEvent(by audit.By, run Run, p Plan, superseded int64) (audit.Event, error) {
	versions := map[string]string{}
	for _, s := range p.Sources {
		versions[s.Source] = s.Version
	}
	details := map[string]any{"target": targetDetails(run.Target), "counts": p.Counts, "sources": versions, "supersedes": nil}
	if superseded != 0 {
		details["supersedes"] = superseded
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return audit.Event{}, fmt.Errorf("write plan %d's event: %w", p.ID, err)
	}
	return audit.Event{
		By: by, Action: audit.PlanBuilt, Result: audit.Succeeded, NetBoxURL: run.NetBoxURL, NetBoxBranch: run.BranchSchemaID,
		RunID: run.ID, PlanID: p.ID, ChangeRef: p.ChangeRef, Details: raw,
	}, nil
}

// targetDetails is a target as events' details give it.
func targetDetails(t Target) map[string]any {
	if t.BranchSchemaID == "" {
		return map[string]any{"branch": nil}
	}
	return map[string]any{"branch": map[string]any{"schema_id": t.BranchSchemaID, "id": t.BranchID, "name": t.BranchName}}
}

// Check checks how a run to end is chosen.
func (e RunEnd) Check() error {
	switch {
	case e.State != RunFinished && e.State != RunAbandoned:
		return fmt.Errorf("a run ends finished or abandoned, not %q", e.State)
	case e.ID < 0:
		return fmt.Errorf("run %d isn't a run", e.ID)
	case e.ID == 0 && (e.NetBoxURL == "" || !isText(e.NetBoxURL) || !isText(e.BranchName)):
		return errors.New("a run to end is chosen by its ID, or by its NetBox's URL and branch's name as text")
	case e.ID != 0 && e.BranchName != "":
		return errors.New("a run to end is chosen by its ID or its branch, not both")
	}
	return nil
}

// EndedPlanState is the state a run's ready plan takes when the run ends.
func EndedPlanState(runState string) string {
	if runState == RunAbandoned {
		return PlanAbandoned
	}
	return PlanClosed
}

// EndAction is the audit action of a run ending so.
func EndAction(runState string) audit.Action {
	if runState == RunAbandoned {
		return audit.RunAbandoned
	}
	return audit.RunFinished
}
