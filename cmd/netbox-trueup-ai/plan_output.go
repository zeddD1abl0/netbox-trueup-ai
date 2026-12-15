package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// The JSON plan and run commands give is part of the CLI's public interface
// (ADR 0018). A plan's objects, counts and scope are recorded as plan
// writes them, so that run show prints a plan as plan printed it.

// planResultJSON is what plan gives.
type planResultJSON struct {
	OK bool `json:"ok"`
	// Recorded says the plan was recorded, in Run, which Started says it
	// started; Superseded is the plan it superseded, or null.
	Recorded   bool          `json:"recorded"`
	Run        *runJSON      `json:"run"`
	Started    bool          `json:"started"`
	Plan       planJSON      `json:"plan"`
	Superseded *int64        `json:"superseded"`
	Warnings   []warningJSON `json:"warnings"`
	// problems are why nothing was planned, for the error.
	problems []string
	// built says plan built it just now, rather than run show reading it.
	built bool
}

// planJSON is a plan, as plan built it or run show reads it.
type planJSON struct {
	// ID is null until it is recorded, and State "unrecorded" then.
	ID      *int64            `json:"id"`
	State   string            `json:"state"`
	Change  *string           `json:"change"`
	BuiltAt time.Time         `json:"built_at"`
	Release string            `json:"release"`
	NetBox  compareNetBoxJSON `json:"netbox"`
	Scope   planScopeJSON     `json:"scope"`
	Sources []planSourceJSON  `json:"sources"`
	Counts  planCountsJSON    `json:"counts"`
	Objects []planObjectJSON  `json:"objects"`
	// Operations are null for a plan whose operations were deleted, since
	// it can't be applied any more.
	Operations []planOperationJSON `json:"operations"`
	// Apply is what its apply recorded, or null if it wasn't applied.
	Apply *planApplyJSON `json:"apply"`
}

// planApplyJSON is what a plan's apply recorded: when it started and ended,
// and where and why it stopped, if it did.
type planApplyJSON struct {
	StartedAt time.Time      `json:"started_at"`
	EndedAt   *time.Time     `json:"ended_at"`
	Stopped   *applyStopJSON `json:"stopped"`
}

// applyStopJSON is why an apply stopped: at an operation, or before the
// first if At is null, for a reason, one of store's Stop constants.
type applyStopJSON struct {
	At     *int64 `json:"at"`
	Reason string `json:"reason"`
	Error  string `json:"error"`
}

func planApplyOf(p store.Plan) *planApplyJSON {
	if !store.Applied(p.State) {
		return nil
	}
	j := &planApplyJSON{StartedAt: p.Apply.StartedAt.UTC()}
	if !p.Apply.EndedAt.IsZero() {
		at := p.Apply.EndedAt.UTC()
		j.EndedAt = &at
	}
	if p.Apply.StopReason != "" {
		j.Stopped = &applyStopJSON{At: optionalID(p.Apply.StoppedAt), Reason: p.Apply.StopReason, Error: p.Apply.StopError}
	}
	return j
}

// planScopeJSON is what a plan covers: every link and request ("linked"), or
// what --manufacturer and --model name ("selection"), of the sources named,
// or of every one where none is.
type planScopeJSON struct {
	Scope         string   `json:"scope"`
	Sources       []string `json:"sources"`
	Manufacturers []string `json:"manufacturers"`
	Models        []string `json:"models"`
}

func planScopeOf(sources []config.Source, sel compareSelection) planScopeJSON {
	s := planScopeJSON{Scope: "linked", Sources: []string{}, Manufacturers: []string{}, Models: []string{}}
	if sel.scope() == scopeSelection {
		s.Scope = "selection"
		s.Manufacturers = append(s.Manufacturers, sel.manufacturers...)
		s.Models = append(s.Models, sel.models...)
	}
	if sel.named {
		for _, src := range sources {
			s.Sources = append(s.Sources, src.Name)
		}
	}
	return s
}

// planSourceJSON is a source a plan read: its snapshot's version, its
// load, and its files and their problems, as compare gives them.
type planSourceJSON struct {
	Name    string       `json:"name"`
	Version string       `json:"version"`
	Load    planLoadJSON `json:"load"`
	planSourceFilesJSON
}

// planSourceFilesJSON is what a plan records of a source's files: how many
// it read, how many were invalid, and their problems.
type planSourceFilesJSON struct {
	Files        int           `json:"files"`
	InvalidFiles int           `json:"invalid_files"`
	Problems     []problemJSON `json:"problems"`
}

type planLoadJSON struct {
	Version  string    `json:"version"`
	Reader   string    `json:"reader"`
	Settings string    `json:"settings"`
	LoadedAt time.Time `json:"loaded_at"`
}

func planSourceOf(s store.PlanSource, files planSourceFilesJSON) planSourceJSON {
	if files.Problems == nil {
		files.Problems = []problemJSON{}
	}
	return planSourceJSON{Name: s.Source, Version: s.Version, Load: planLoadJSON{
		Version: s.Loaded.Version, Reader: s.Loaded.Reader, Settings: s.Loaded.Settings, LoadedAt: s.LoadedAt.UTC(),
	}, planSourceFilesJSON: files}
}

// planCountsJSON counts a plan's objects by what it does for them, and its
// operations.
type planCountsJSON struct {
	Create        int `json:"create"`
	Update        int `json:"update"`
	Link          int `json:"link"`
	InStep        int `json:"in_step"`
	Blocked       int `json:"blocked"`
	Orphaned      int `json:"orphaned"`
	Missing       int `json:"missing"`
	Conflict      int `json:"conflict"`
	FollowsNetBox int `json:"follows_netbox"`
	InBranch      int `json:"in_branch"`
	Operations    int `json:"operations"`
}

// problems counts the objects that make plan exit with 5.
func (c planCountsJSON) problems() int { return c.Blocked + c.Orphaned + c.Missing + c.Conflict }

func (c *planCountsJSON) add(action sync.PlanAction) {
	switch action {
	case sync.PlanCreate:
		c.Create++
	case sync.PlanUpdate:
		c.Update++
	case sync.PlanLink:
		c.Link++
	case sync.PlanInStep:
		c.InStep++
	case sync.PlanBlocked:
		c.Blocked++
	case sync.PlanOrphaned:
		c.Orphaned++
	case sync.PlanMissing:
		c.Missing++
	case sync.PlanConflict:
		c.Conflict++
	case sync.PlanFollowsNetBox:
		c.FollowsNetBox++
	case sync.PlanInBranch:
		c.InBranch++
	}
}

// planReportJSON is what a plan records of its objects, of its sources'
// files, by source, and its warnings.
type planReportJSON struct {
	// Branch is the branch as the plan read it, since its run takes the
	// name a later plan reads.
	Branch   *branchRefJSON                 `json:"branch,omitempty"`
	Objects  []planObjectJSON               `json:"objects"`
	Sources  map[string]planSourceFilesJSON `json:"sources"`
	Warnings []warningJSON                  `json:"warnings"`
}

// planObjectJSON is what a plan does for one object.
type planObjectJSON struct {
	Type     string          `json:"type"`
	Identity json.RawMessage `json:"identity"`
	// Name names it for people, as the audit log does.
	Name     string `json:"name"`
	Action   string `json:"action"`
	NetBoxID *int64 `json:"netbox_id"`
	// Link is the link or request that claims it, as links --output json
	// gives it, or null.
	Link       json.RawMessage     `json:"link"`
	Definition *planDefinitionJSON `json:"definition"`
	// Prerequisite says the plan creates it because objects planned need
	// it, and links it when it is applied.
	Prerequisite bool             `json:"prerequisite"`
	Reasons      []planReasonJSON `json:"reasons"`
	// Orphaned is why its link is orphaned, as compare says, or null.
	Orphaned *string `json:"orphaned"`
	// Operations are its operations' numbers.
	Operations []int `json:"operations"`
}

// planDefinitionJSON is the definition an object is planned from: its
// source, and its file, or the files a derived one comes from, and what a
// link following it follows.
type planDefinitionJSON struct {
	Source      string        `json:"source"`
	Path        *string       `json:"path"`
	DerivedFrom []string      `json:"derived_from"`
	Follows     store.Follows `json:"follows"`
}

// planReasonJSON is why an object is blocked.
type planReasonJSON struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Message string `json:"message"`
	// Needs is the object it needs, for kind needs, and NeedsLink the link
	// or request that claims that object, if one does.
	Needs     *planNeedsJSON `json:"needs"`
	NeedsLink *int64         `json:"needs_link"`
}

type planNeedsJSON struct {
	Type     string          `json:"type"`
	Identity json.RawMessage `json:"identity"`
	Name     string          `json:"name"`
}

// planObjectsOf writes what a plan does for each object, and counts them.
func planObjectsOf(planned sync.PlanResult, subjects []sync.Subject) ([]planObjectJSON, planCountsJSON, error) {
	specs := dcim.Specs()
	counts := planCountsJSON{Operations: len(planned.Operations)}
	out := make([]planObjectJSON, len(planned.Objects))
	for k, o := range planned.Objects {
		identity, err := json.Marshal(o.Identity)
		if err != nil {
			return nil, planCountsJSON{}, fmt.Errorf("write the identity of %s: %w", objectName(o.Type, o.Identity), err)
		}
		j := planObjectJSON{
			Type: o.Type, Identity: identity, Name: auditName(o.Type, o.Identity), Action: string(o.Action),
			NetBoxID: optionalID(o.NetBoxID), Link: json.RawMessage("null"), Prerequisite: o.Prerequisite,
			Reasons: []planReasonJSON{}, Operations: []int{},
		}
		if o.Action == sync.PlanOrphaned {
			j.Orphaned = optional(subjects[o.Subject].Object.Orphaned)
		}
		if o.Link != nil {
			linked, err := linkIdentity(specs, *o.Link)
			if err != nil {
				return nil, planCountsJSON{}, err
			}
			if j.Link, err = json.Marshal(linkJSONOf(*o.Link, linked)); err != nil {
				return nil, planCountsJSON{}, fmt.Errorf("write link #%d: %w", o.Link.ID, err)
			}
		}
		if d := o.Definition; d != nil {
			j.Definition = &planDefinitionJSON{Source: d.Source, Path: optional(d.Path), DerivedFrom: append([]string{}, d.DerivedFrom...)}
			if o.Follows != nil {
				j.Definition.Follows = *o.Follows
			}
		}
		for _, r := range o.Reasons {
			rj := planReasonJSON{Kind: string(r.Kind), Message: r.Message, NeedsLink: optionalID(r.NeedsLink)}
			if r.Path != nil {
				rj.Path = r.Path.String()
			}
			if n := r.Needs; n != nil {
				raw, err := json.Marshal(n.Identity)
				if err != nil {
					return nil, planCountsJSON{}, fmt.Errorf("write the identity of %s: %w", objectName(n.Type, n.Identity), err)
				}
				rj.Needs = &planNeedsJSON{Type: n.Type, Identity: raw, Name: auditName(n.Type, n.Identity)}
			}
			j.Reasons = append(j.Reasons, rj)
		}
		for _, i := range o.Operations {
			j.Operations = append(j.Operations, i+1)
		}
		counts.add(o.Action)
		out[k] = j
	}
	return out, counts, nil
}

// planOperationJSON is one of a plan's operations, as the store records it.
type planOperationJSON struct {
	Seq        int64           `json:"seq"`
	Kind       string          `json:"kind"`
	ObjectType string          `json:"object_type"`
	Object     json.RawMessage `json:"object"`
	Path       string          `json:"path"`
	NetBoxID   *int64          `json:"netbox_id"`
	LinkID     *int64          `json:"link_id"`
	NewLink    *store.Follows  `json:"new_link"`
	ETag       *string         `json:"etag"`
	ETagFrom   *int64          `json:"etag_from"`
	// Body is exactly what is sent, placeholders included, or null for a
	// link.
	Body    json.RawMessage `json:"body"`
	Changes json.RawMessage `json:"changes"`
	Source  *string         `json:"source"`
	File    *string         `json:"file"`
	// Result is what became of it when its plan was applied, or null if
	// it wasn't reached (store's Op constants); WrittenID the object a
	// create made, RequestID NetBox's request ID, and Error what went
	// wrong, each null where it doesn't apply.
	Result    *string    `json:"result"`
	WrittenID *int64     `json:"written_id"`
	RequestID *string    `json:"request_id"`
	Error     *string    `json:"error"`
	StartedAt *time.Time `json:"started_at"`
	DoneAt    *time.Time `json:"done_at"`
}

func planOperationOf(op store.PlanOperation) planOperationJSON {
	j := planOperationJSON{
		Seq: op.Seq, Kind: op.Kind, ObjectType: op.ObjectType, Object: json.RawMessage(op.Object), Path: op.Path,
		NetBoxID: optionalID(op.NetBoxID), LinkID: optionalID(op.LinkID), NewLink: op.NewLink, ETag: optional(op.ETag),
		ETagFrom: optionalID(op.ETagFrom), Body: op.Body, Changes: op.Changes, Source: optional(op.Source), File: optional(op.File),
		Result: optional(op.Result), WrittenID: optionalID(op.WrittenID), RequestID: optional(op.RequestID), Error: optional(op.Error),
		StartedAt: optionalTime(op.StartedAt), DoneAt: optionalTime(op.DoneAt),
	}
	if j.Body == nil {
		j.Body = json.RawMessage("null")
	}
	if j.Changes == nil {
		j.Changes = json.RawMessage("[]")
	}
	return j
}

// runJSON is a run.
type runJSON struct {
	ID        int64         `json:"id"`
	State     string        `json:"state"`
	NetBox    runNetBoxJSON `json:"netbox"`
	StartedAt time.Time     `json:"started_at"`
	EndedAt   *time.Time    `json:"ended_at"`
}

// runNetBoxJSON is a run's target: a NetBox, and its main, or a branch as
// the run's latest plan read it.
type runNetBoxJSON struct {
	URL    string         `json:"url"`
	Branch *runBranchJSON `json:"branch"`
}

// runBranchJSON is a run's branch, as the run's latest plan read it, with
// what TrueUp records of it now, as it last found it in NetBox (ADR 0042).
type runBranchJSON struct {
	// ID, Name and SchemaID are as branchRefJSON's: the branch as the run's
	// latest plan read it.
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	SchemaID string `json:"schema_id"`
	// State is open, merged, archived or deleted, or null if TrueUp holds no
	// record of the branch.
	State *string `json:"state"`
	// MergedAt and MergedBy are when NetBox merged it, and who, or when
	// TrueUp found it merged if NetBox didn't say; RevertedAt is when TrueUp
	// found a merge of it reverted, until it is merged again.
	MergedAt   *time.Time `json:"merged_at"`
	MergedBy   *string    `json:"merged_by"`
	RevertedAt *time.Time `json:"reverted_at"`
	// CreatedByTrueUp says TrueUp created it (netbox branches create).
	CreatedByTrueUp bool `json:"created_by_trueup"`
}

// ref is the branch as a command read it, or nil for none.
func (b *runBranchJSON) ref() *branchRefJSON {
	if b == nil {
		return nil
	}
	return &branchRefJSON{ID: b.ID, Name: b.Name, SchemaID: b.SchemaID}
}

// branchStateText says what TrueUp records of a run's branch, for people:
// open, merged when and by whom, archived, deleted, or reverted, and whether
// TrueUp created it.
func branchStateText(b *runBranchJSON) string {
	if b == nil || b.State == nil {
		return "unknown to TrueUp"
	}
	text := *b.State
	switch *b.State {
	case store.BranchMerged, store.BranchArchived:
		if b.MergedAt != nil {
			text += ", merged " + b.MergedAt.Format(time.RFC3339)
		}
		if b.MergedBy != nil {
			text += " by " + cell(*b.MergedBy)
		}
	case store.BranchOpen, store.BranchDeleted:
		if b.MergedAt != nil {
			text += ", after it was merged " + b.MergedAt.Format(time.RFC3339)
		}
		if b.RevertedAt != nil {
			text += ", its merge reverted " + b.RevertedAt.Format(time.RFC3339)
		}
	}
	if b.CreatedByTrueUp {
		text += ", created by TrueUp"
	}
	return text
}

// runBranchOf is a run's branch, with its record if TrueUp holds one.
func runBranchOf(r store.Run) *runBranchJSON {
	if r.BranchSchemaID == "" {
		return nil
	}
	j := &runBranchJSON{ID: r.BranchID, Name: r.BranchName, SchemaID: r.BranchSchemaID}
	if b := r.Branch; b != nil {
		j.State = &b.State
		j.MergedAt, j.MergedBy, j.RevertedAt = optionalTime(b.MergedAt), optional(b.MergedBy), optionalTime(b.RevertedAt)
		j.CreatedByTrueUp = !b.CreatedAt.IsZero()
	}
	return j
}

// optionalTime is t in UTC, or nil if it is zero.
func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

func runJSONOf(r store.Run) runJSON {
	j := runJSON{ID: r.ID, State: r.State, NetBox: runNetBoxJSON{URL: r.NetBoxURL}, StartedAt: r.StartedAt.UTC()}
	j.NetBox.Branch = runBranchOf(r)
	if !r.EndedAt.IsZero() {
		at := r.EndedAt.UTC()
		j.EndedAt = &at
	}
	return j
}

// runTargetText names a target for people: main of a NetBox, or its branch.
func runTargetText(url string, b *branchRefJSON) string {
	if b == nil {
		return "main of " + cell(url)
	}
	return fmt.Sprintf("branch %s (%s) of %s", cell(b.Name), b.SchemaID, cell(url))
}

// writePlanText writes a plan for people: what it does for each object
// that isn't in step, with each change, then what it counts.
func writePlanText(w io.Writer, r planResultJSON) error {
	var b strings.Builder
	p := r.Plan
	change := ""
	if p.Change != nil {
		change = ", change " + cell(*p.Change)
	}
	switch {
	case r.Recorded:
		fmt.Fprintf(&b, "Plan %d in run %d: %s (NetBox %s)%s\n", *p.ID, r.Run.ID, runTargetText(p.NetBox.URL, p.NetBox.Branch), cell(p.NetBox.Version), change)
	case !r.OK:
		b.WriteString("Nothing was planned.\n")
		return writeText(w, b.String())
	default:
		fmt.Fprintf(&b, "Plan of %s (NetBox %s)%s, not recorded: it has no operations, and no run is open\n",
			runTargetText(p.NetBox.URL, p.NetBox.Branch), cell(p.NetBox.Version), change)
	}
	if r.Recorded && r.Started {
		fmt.Fprintf(&b, "It starts run %d.\n", r.Run.ID)
	}
	if r.Superseded != nil {
		fmt.Fprintf(&b, "It supersedes plan %d.\n", *r.Superseded)
	}
	// A branch's state is worth saying when it isn't plainly open.
	if r.Run != nil {
		if br := r.Run.NetBox.Branch; br != nil && (br.State == nil || *br.State != store.BranchOpen || br.RevertedAt != nil || br.MergedAt != nil) {
			fmt.Fprintf(&b, "Its branch is %s.\n", branchStateText(br))
		}
	}
	switch {
	case store.Applied(p.State):
		b.WriteString(appliedText(p) + "\n")
	case p.State != store.PlanReady && p.State != "unrecorded":
		fmt.Fprintf(&b, "It is %s, and can't be applied: its operations were deleted.\n", p.State)
	}
	var sources []string
	for _, s := range p.Sources {
		sources = append(sources, cell(s.Name)+" "+cell(s.Version))
	}
	fmt.Fprintf(&b, "Sources: %s\n", strings.Join(sources, ", "))
	writePlanObjects(&b, p)
	b.WriteString("\n" + planCountsText(p.Counts) + "\n")
	sourced := make([]sourceProblems, len(p.Sources))
	for k, s := range p.Sources {
		sourced[k] = sourceProblems{name: s.Name, problems: s.Problems}
	}
	wrote := writeProblems(&b, r.Warnings, sourced)
	if r.Recorded && p.State == store.PlanReady {
		if wrote {
			b.WriteString("\n")
		}
		if r.built {
			fmt.Fprintf(&b, "Review it again with 'netbox-trueup-ai run show', and apply it with 'netbox-trueup-ai apply %d'.\n", *p.ID)
		} else {
			fmt.Fprintf(&b, "Apply it with 'netbox-trueup-ai apply %d'.\n", *p.ID)
		}
	}
	return writeText(w, b.String())
}

// appliedText says what became of a plan's apply.
func appliedText(p planJSON) string {
	a := p.Apply
	switch {
	case p.State == store.PlanApplying:
		return "It is being applied, or its apply was interrupted: 'netbox-trueup-ai apply --recover' recovers it once no apply of the NetBox runs."
	case a == nil:
		return "It was " + p.State + "."
	case a.Stopped == nil:
		return "It was applied, ending at " + a.EndedAt.Format(time.RFC3339) + "."
	case a.Stopped.At == nil:
		return fmt.Sprintf("It is %s: its apply stopped, %s, before any operation: %s", p.State, stopReasonText(a.Stopped.Reason), cell(a.Stopped.Error))
	}
	return fmt.Sprintf("It is %s: its apply stopped at operation %d, %s: %s", p.State, *a.Stopped.At, stopReasonText(a.Stopped.Reason), cell(a.Stopped.Error))
}

// stopReasonText says why an apply stopped, for people.
func stopReasonText(reason string) string {
	switch reason {
	case store.StopStale:
		return "since NetBox changed since the plan read it"
	case store.StopRefused:
		return "since NetBox refused a write"
	case store.StopNotSent:
		return "since a write couldn't be sent"
	case store.StopUncertain:
		return "since NetBox's answer to a write was lost, and NetBox was read again to tell whether it was made"
	case store.StopInterrupted:
		return "since it was interrupted, and was recovered"
	case store.StopStopped:
		return "as asked"
	}
	return "for a reason this release doesn't know, " + cell(reason)
}

// objectResultText says what became of an object's operations when its plan
// was applied, or "" if it wasn't.
func objectResultText(o planObjectJSON, ops map[int64]planOperationJSON) string {
	var reached, succeeded int
	var first *planOperationJSON
	var written *int64
	for _, seq := range o.Operations {
		op, ok := ops[int64(seq)]
		if !ok || op.Result == nil {
			continue
		}
		reached++
		if *op.Result == store.OpSucceeded {
			succeeded++
			if op.Path == "" && op.WrittenID != nil {
				written = op.WrittenID
			}
		} else if first == nil {
			first = &op
		}
	}
	switch {
	case len(o.Operations) == 0:
		return ""
	case reached == 0:
		return "not reached"
	case first == nil && reached == len(o.Operations):
		if written != nil {
			return fmt.Sprintf("applied: created #%d", *written)
		}
		return "applied"
	case first == nil:
		return fmt.Sprintf("%d of %d operations succeeded; the rest weren't reached", succeeded, len(o.Operations))
	}
	text := fmt.Sprintf("operation %d %s", first.Seq, resultText(*first.Result))
	if first.Error != nil {
		text += ": " + cell(*first.Error)
	}
	return fmt.Sprintf("%s (%d of %d operations succeeded)", text, succeeded, len(o.Operations))
}

// resultText says what became of an operation, for people.
func resultText(result string) string {
	switch result {
	case store.OpStarted:
		return "was started, and may have been made"
	case store.OpNotSent:
		return "wasn't sent"
	case store.OpNotMade:
		return "wasn't made"
	case store.OpUncertain:
		return "may have been made"
	}
	return result
}

// writePlanObjects writes each object that isn't in step, and what the plan
// does for it.
func writePlanObjects(b *strings.Builder, p planJSON) {
	ops := map[int64]planOperationJSON{}
	for _, op := range p.Operations {
		ops[op.Seq] = op
	}
	wrote := false
	for _, o := range p.Objects {
		if o.Action == string(sync.PlanInStep) || o.Action == string(sync.PlanFollowsNetBox) {
			continue
		}
		if !wrote {
			b.WriteString("\n")
			wrote = true
		}
		name := typeName(o.Type) + " " + cell(o.Name)
		if o.NetBoxID != nil && o.Action != string(sync.PlanLink) {
			name += fmt.Sprintf(" #%d", *o.NetBoxID)
		}
		fmt.Fprintf(b, "%-8s %s  %s\n", o.Action, name, objectNote(o))
		for _, r := range o.Reasons[min(1, len(o.Reasons)):] {
			fmt.Fprintf(b, "           %s\n", cell(r.Message))
		}
		writeOperations(b, o, ops)
		if r := objectResultText(o, ops); r != "" && store.Applied(p.State) {
			fmt.Fprintf(b, "           %s\n", r)
		}
	}
}

// objectNote says, after an object's name, where it is planned from, or
// why nothing is planned for it.
func objectNote(o planObjectJSON) string {
	var from string
	if d := o.Definition; d != nil {
		switch {
		case d.Path != nil:
			from = cell(d.Source) + " " + cell(*d.Path)
		case len(d.DerivedFrom) == 1:
			from = cell(d.Source) + ", derived from 1 file"
		default:
			from = fmt.Sprintf("%s, derived from %d files", cell(d.Source), len(d.DerivedFrom))
		}
	}
	switch sync.PlanAction(o.Action) {
	case sync.PlanCreate:
		if o.Prerequisite {
			return from + "; linked when applied"
		}
		return from
	case sync.PlanLink:
		if o.NetBoxID != nil {
			return fmt.Sprintf("→ #%d, which NetBox has now; %s", *o.NetBoxID, from)
		}
		return from
	case sync.PlanBlocked:
		if len(o.Reasons) > 0 {
			return cell(o.Reasons[0].Message)
		}
	case sync.PlanOrphaned:
		if o.Orphaned != nil {
			switch *o.Orphaned {
			case orphanFileInvalid:
				return "its link follows a file that doesn't read: fix it, as Invalid files says"
			case orphanSourceNotConfigured:
				return "its link follows a source that isn't configured now: configure it again, or unlink it"
			}
		}
		return "its link follows a definition that has gone: unlink it, or follow another"
	case sync.PlanMissing:
		return "NetBox hasn't got its linked object any more"
	case sync.PlanConflict:
		return "a conflict: 'netbox-trueup-ai compare' says why"
	case sync.PlanInBranch:
		if o.Link != nil {
			var l linkJSON
			if json.Unmarshal(o.Link, &l) == nil && l.Branch != nil {
				return "created in branch " + *l.Branch + ", which alone holds it"
			}
		}
		return "created in another branch, which alone holds it"
	case sync.PlanUpdate, sync.PlanInStep, sync.PlanFollowsNetBox:
	}
	return from
}

// writeOperations writes, under an object, the templates its operations
// create, and each field its updates change.
func writeOperations(b *strings.Builder, o planObjectJSON, ops map[int64]planOperationJSON) {
	created := map[string]int{}
	var order []string
	// An update whose ETag comes from an earlier update of the object
	// follows it: the earlier one cleared what it sets.
	cleared := map[int64]bool{}
	for _, seq := range o.Operations {
		op, ok := ops[int64(seq)]
		if !ok {
			continue
		}
		switch {
		case op.Kind == string(sync.OpCreate) && op.Path != "":
			name := templateName(op.Path)
			if created[name] == 0 {
				order = append(order, name)
			}
			created[name]++
		case op.Kind == string(sync.OpUpdate) && op.ETagFrom != nil:
			cleared[*op.ETagFrom] = true
		}
	}
	if len(order) > 0 {
		var parts []string
		for _, name := range order {
			parts = append(parts, fmt.Sprintf("%d %s", created[name], name))
		}
		noun := "templates"
		if len(order) == 1 && created[order[0]] == 1 {
			noun = "template"
		}
		fmt.Fprintf(b, "           with %s %s created\n", joinAnd(parts), noun)
	}
	for _, seq := range o.Operations {
		op, ok := ops[int64(seq)]
		if !ok || op.Kind != string(sync.OpUpdate) {
			continue
		}
		var changes []struct {
			Path   string          `json:"path"`
			Before json.RawMessage `json:"before"`
			After  json.RawMessage `json:"after"`
		}
		if err := json.Unmarshal(op.Changes, &changes); err != nil {
			// Written by plan, so it reads; should it not, say so.
			fmt.Fprintf(b, "           (operation %d's changes can't be read: %s)\n", op.Seq, cell(err.Error()))
			continue
		}
		for _, c := range changes {
			note := ""
			if cleared[op.Seq] {
				note = "cleared first, then set again: "
			}
			fmt.Fprintf(b, "           %s  %s%s → %s\n", cell(c.Path), note, cell(string(c.Before)), cell(string(c.After)))
		}
	}
}

// templateName names the templates of a collection, from a path in it such
// as interfaces["eth0"]: interface.
func templateName(path string) string {
	name, _, _ := strings.Cut(path, "[")
	return strings.ReplaceAll(strings.TrimSuffix(name, "s"), "_", " ")
}

// joinAnd joins parts as a list in English: a, b and c.
func joinAnd(parts []string) string {
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// planCountsText summarizes what a plan does.
func planCountsText(c planCountsJSON) string {
	var parts []string
	for _, n := range []struct {
		count int
		verb  string
	}{{c.Create, "create"}, {c.Update, "update"}, {c.Link, "link"}} {
		if n.count == 0 {
			continue
		}
		what := ""
		if len(parts) == 0 {
			what = " objects"
			if n.count == 1 {
				what = " object"
			}
		}
		parts = append(parts, fmt.Sprintf("%d%s to %s", n.count, what, n.verb))
	}
	text := "Nothing to do"
	if len(parts) > 0 {
		ops := "operations"
		if c.Operations == 1 {
			ops = "operation"
		}
		text = strings.Join(parts, ", ") + fmt.Sprintf(" (%d %s)", c.Operations, ops)
	}
	for _, n := range []struct {
		count int
		what  string
	}{{c.Blocked, "blocked"}, {c.Orphaned, "orphaned"}, {c.Missing, "missing"}, {c.Conflict, "in conflict"}, {c.InStep, "in step"}, {c.FollowsNetBox, "following NetBox"}, {c.InBranch, "in another branch"}} {
		if n.count > 0 {
			text += fmt.Sprintf("; %d %s", n.count, n.what)
		}
	}
	return text + "."
}

// writeText writes text for people.
func writeText(w io.Writer, s string) error {
	if _, err := io.WriteString(w, s); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
