package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/version"
)

const (
	// exitPlanNothing: plan recorded nothing, since a source couldn't be
	// read, names matched nothing, nothing is linked or requested, or
	// something changed while the plan was built.
	exitPlanNothing = 4
	// exitPlanProblems: plan built its plan, but some objects are blocked,
	// orphaned, missing or in conflict, or some files are invalid.
	exitPlanProblems = 5
	// exitNoOpenRun: run finish, abandon and show found no run.
	exitNoOpenRun = 4
)

// maxChangeRef is the most characters a change reference may have, leaving
// room in NetBox's changelog message for the rest (ADR 0040).
const maxChangeRef = 100

func newPlanCommand(a *app) *cobra.Command {
	var (
		out    output
		sel    compareSelection
		branch string
		change string
	)
	cmd := &cobra.Command{
		Use:   "plan [source...]",
		Short: "Plan what to write to NetBox to bring the objects TrueUp manages in step",
		Long: `Plan what to write to NetBox, in main or in a branch, to bring every object
that TrueUp manages in step with the definition its link follows, and record
the plan in the target's open run, starting one if none is open. Nothing is
written to NetBox: a plan is for a person to review, and to apply later.

What is planned, from the comparisons "compare" makes of the objects links
and requests claim:

  create  a request's object, which NetBox hasn't got, with every field its
          definition sets and its templates; and an object those need that
          NetBox hasn't got, such as a device type's manufacturer, from the
          needing object's source, or else the only source that defines it,
          linked when the plan is applied.
  update  a linked object that differs: the managed fields that differ, and
          those of its templates, and the templates only its definition
          has. A front port whose mappings change, and has some, is updated
          twice: cleared, then set, since NetBox refuses to keep a mapping
          it has in a new set.
  link    a request whose object NetBox has now: linked when the plan is
          applied, and updated as a linked object is.

Nothing is deleted. An object NetBox would refuse to take as planned is
blocked, with its reasons, and so is each object that needs it. Orphaned,
missing and conflicting objects, and links that follow NetBox, are reported,
as "compare" reports them.

A run is one person's work to bring one target in step: NetBox's main, or a
branch. Each target has at most one open run, which every plan of it goes
in. Its newest plan is the one to apply, and supersedes the plan before it.
"netbox-trueup-ai run" lists, shows, finishes and abandons runs. A plan with
nothing to do starts no run, but goes in an open one.

Sources named, --manufacturer and --model narrow what is planned, as they
narrow "compare". A source that can't be read stops the plan.

--branch plans in that branch of netbox-branching, which must be ready, and
needs netbox.branching on. While netbox.protect_main is on, main can't be
planned in: name a branch.

--change records a change reference with the plan, such as a ticket's number
or URL: at most 100 characters, without control characters, line breaks or
bidirectional controls. Each plan has only its own.

Starting a run and building a plan are recorded in the audit log, as the
operating system user running the command.

Exit codes:
  0  The plan was built, and recorded unless it was empty with no run open.
  1  The command couldn't run, as for "compare".
  2  A name given isn't a configured source, or is white space alone,
     --branch is given with netbox.branching off, main is protected and no
     branch is named, or --change isn't a change reference.
  3  The configuration is invalid, no sources are configured, or netbox.url
     or netbox.token isn't set.
  4  Nothing was recorded: a source couldn't be read, a name given matched
     nothing, nothing chosen is linked or requested, or a source was loaded,
     or the links changed, while the plan was built; or a plan of the
     NetBox is being applied, or its apply was interrupted; or the branch
     was merged, as TrueUp last found it.
  5  The plan was built, but some objects are blocked, orphaned, missing or
     in conflict, or some files are invalid, which leaves out what they
     define.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := sel.check(dcim.Specs()); err != nil {
				return usageError{err}
			}
			ref, err := checkChangeRef(cmd.Flags().Changed("change"), change)
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			sources, err := chooseSources(cfg.Settings.Sources, args)
			if err != nil {
				return err
			}
			sel.named = len(args) > 0
			if err := requireNetBox(cfg.Settings.NetBox); err != nil {
				return err
			}
			name, err := branchName(cmd, branch, cfg.Settings.NetBox)
			if err != nil {
				return err
			}
			if nb := cfg.Settings.NetBox; name == "" && nb.Branching && nb.ProtectMain {
				hint := "'netbox-trueup-ai netbox branches' lists them"
				if nb.ManageBranches {
					hint += ", and 'netbox-trueup-ai netbox branches create NAME' creates one"
				}
				return usageError{fmt.Errorf("main is protected (netbox.protect_main): name a branch with --branch; %s", hint)}
			}
			result, err := a.runPlan(cmd.Context(), cfg, sources, sel, name, ref)
			return finishPlan(cmd, out, result, withBranchHint(err))
		},
	}
	addOutputFlag(cmd, &out)
	addSelectionFlags(cmd, &sel, "plan")
	addBranchFlag(cmd, &branch)
	cmd.Flags().StringVar(&change, "change", "", "a change reference to record with the plan, such as a ticket's number or URL")
	return cmd
}

// checkChangeRef checks a change reference given with --change, trimmed as
// NetBox trims text, by the rules netbox.CheckChangelogMessage applies to
// the changelog message it goes in, and returns it trimmed.
func checkChangeRef(given bool, ref string) (string, error) {
	if !given {
		return "", nil
	}
	trimmed := model.StripSpace(ref)
	switch {
	case !utf8.ValidString(trimmed):
		return "", usageError{errors.New("--change must be valid UTF-8")}
	case trimmed == "":
		return "", usageError{errors.New("--change needs a change reference, not white space alone")}
	case utf8.RuneCountInString(trimmed) > maxChangeRef:
		return "", usageError{fmt.Errorf("--change takes a change reference of at most %d characters, not %d", maxChangeRef, utf8.RuneCountInString(trimmed))}
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control) {
			return "", usageError{fmt.Errorf("--change can't hold a control character, a line break or a bidirectional control, such as %U", r)}
		}
	}
	return trimmed, nil
}

// runPlan compares what links and requests claim, plans, and records the
// plan.
func (a *app) runPlan(ctx context.Context, cfg *config.Config, sources []config.Source, sel compareSelection, branch, change string) (result planResultJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return planResultJSON{}, err
	}
	defer func() {
		closeErr := db.Close()
		switch {
		case closeErr == nil:
		case result.Recorded:
			err = errors.Join(err, fmt.Errorf("the plan was recorded, but closing the database failed: %w", closeErr))
		default:
			err = errors.Join(err, closeErr)
		}
	}()
	// Who acts, before anything is read.
	by, err := a.by(ctx)
	if err != nil {
		return planResultJSON{}, err
	}
	c, err := connectNetBox(ctx, cfg, a.logger)
	if err != nil {
		return planResultJSON{}, err
	}
	// What became of the branches TrueUp follows, before their links are
	// read and a run started (ADR 0042).
	followed, err := a.followBranches(ctx, cfg, db, c, &by)
	if err != nil {
		return planResultJSON{}, err
	}
	if branch != "" {
		if c, err = inBranch(ctx, c, branch, followed); err != nil {
			return planResultJSON{}, err
		}
	}
	etags := &etagsRead{}
	found, err := a.compareObjects(ctx, cfg, db, c, sources, nil, sel, true, etags)
	if err != nil {
		return planResultJSON{}, err
	}
	info := c.Info()
	builtAt := time.Now().UTC().Truncate(time.Microsecond)
	result = planResultJSON{
		OK: true, Warnings: found.result.Warnings, built: true,
		Plan: planJSON{
			State: "unrecorded", BuiltAt: builtAt, Release: version.String(), Change: optional(change),
			NetBox: compareNetBoxJSON{URL: info.URL, Version: info.Version, Branch: branchRef(info)},
			Scope:  planScopeOf(sources, sel), Sources: []planSourceJSON{}, Objects: []planObjectJSON{}, Operations: []planOperationJSON{},
		},
	}
	nothing := func(msg string) planResultJSON {
		result.OK = false
		result.problems = append(result.problems, msg)
		return result
	}
	// stale says nothing was recorded since a source or the links changed
	// while the plan was built.
	stale := func(err error) planResultJSON {
		// No quote before the error, which can hold JSON (CodeQL's
		// go/unsafe-quoting).
		msg := fmt.Sprintf("nothing was recorded: %v; plan again, or if a source was fetched meanwhile, run 'netbox-trueup-ai source fetch' first", err)
		result.Warnings = append(result.Warnings, warningJSON{Message: msg})
		return nothing(msg)
	}
	isStale := func(err error) bool {
		return errors.Is(err, store.ErrSnapshotChanged) || errors.Is(err, store.ErrLinksChanged)
	}
	// Every source chosen read, every name known, or nothing is planned.
	var unread []string
	for _, sc := range found.compared {
		if sc.row.Version == nil {
			unread = append(unread, sc.row.Name)
		}
	}
	if len(unread) > 0 {
		msg := fmt.Sprintf("nothing was planned, since %s couldn't be read: fetch it with 'netbox-trueup-ai source fetch'", sourcesText(unread))
		if len(found.compared) > len(unread) {
			msg += ", or leave it out by naming the sources to plan from"
		}
		return nothing(msg), nil
	}
	if len(found.result.unknown) > 0 {
		for _, u := range found.result.unknown {
			result.problems = append(result.problems, "nothing was planned: "+u)
		}
		result.OK = false
		return result, nil
	}
	// An object two links claim is a conflict, with Claimed unset.
	claimed := false
	for k, o := range found.objects {
		claimed = claimed || o.Claimed || k < len(found.links) && len(found.links[k]) > 0
	}
	if !claimed {
		return nothing("nothing chosen is linked or requested: 'netbox-trueup-ai import' imports it first"), nil
	}

	specs := dcim.Specs()
	follows, err := followsOf(found)
	if err != nil {
		return planResultJSON{}, err
	}
	in := sync.PlanInput{Specs: specs, Links: found.targetLinks, Observed: found.observed, ETags: map[sync.NetBoxObject]string{}}
	for typ, ids := range etags.of {
		for id, etag := range ids {
			in.ETags[sync.NetBoxObject{Type: typ, ID: id}] = etag
		}
	}
	in.NoETags = map[sync.NetBoxObject]bool{}
	for typ, ids := range etags.none {
		for id := range ids {
			in.NoETags[sync.NetBoxObject{Type: typ, ID: id}] = true
		}
	}
	keys := map[string]bool{}
	for k, o := range found.objects {
		s := sync.Subject{Object: o}
		if k < len(found.links) {
			s.Links = found.links[k]
		}
		for _, i := range o.Results {
			s.Results = append(s.Results, found.results[i])
			s.Follows = append(s.Follows, follows[i])
		}
		in.Subjects = append(in.Subjects, s)
		key, err := compare.Key(specs, o.Type, o.Identity)
		if err != nil {
			return planResultJSON{}, fmt.Errorf("plan: %s: %w", objectName(o.Type, o.Identity), err)
		}
		keys[o.Type+" "+key] = true
	}
	// The manufacturers the objects claimed need, that NetBox hasn't got,
	// and that weren't compared, compared now, for the plan to create them
	// if it can.
	needed, err := a.comparePrerequisites(ctx, cfg, db, c, sources, sel, found, keys)
	if isStale(err) {
		return stale(err), nil
	} else if err != nil {
		return planResultJSON{}, err
	}
	in.Subjects = append(in.Subjects, needed...)
	planned, err := sync.Plan(in)
	if err != nil {
		return planResultJSON{}, fmt.Errorf("plan: %w; please report it", err)
	}

	run := store.PlanRun{Target: targetOf(info), Links: found.netboxLinks, Start: len(planned.Operations) > 0}
	p := store.Plan{ChangeRef: change, BuiltAt: builtAt, NetBoxVersion: info.Version, Release: version.String()}
	for _, sc := range found.compared {
		load := store.SourceLoad{Source: sc.row.Name, Loaded: sc.status.Loaded, LoadedAt: sc.status.LoadedAt}
		run.Loads = append(run.Loads, load)
		p.Sources = append(p.Sources, store.PlanSource{SourceLoad: load, Version: *sc.row.Version})
		files := planSourceFilesJSON{Files: sc.row.Files, InvalidFiles: sc.row.InvalidFiles, Problems: sc.row.Problems}
		result.Plan.Sources = append(result.Plan.Sources, planSourceOf(p.Sources[len(p.Sources)-1], files))
	}
	if result.Plan.Objects, result.Plan.Counts, err = planObjectsOf(planned, in.Subjects); err != nil {
		return planResultJSON{}, err
	}
	if p.Operations, err = planOperationsOf(planned); err != nil {
		return planResultJSON{}, err
	}
	if p.Files, err = planFiles(ctx, db, found, planned); isStale(err) {
		return stale(err), nil
	} else if err != nil {
		return planResultJSON{}, err
	}
	for _, op := range p.Operations {
		result.Plan.Operations = append(result.Plan.Operations, planOperationOf(op))
	}
	if p.Scope, err = json.Marshal(result.Plan.Scope); err != nil {
		return planResultJSON{}, fmt.Errorf("write the plan's scope: %w", err)
	}
	if p.Counts, err = json.Marshal(result.Plan.Counts); err != nil {
		return planResultJSON{}, fmt.Errorf("write the plan's counts: %w", err)
	}
	report := planReportJSON{Branch: result.Plan.NetBox.Branch, Objects: result.Plan.Objects, Sources: map[string]planSourceFilesJSON{}, Warnings: result.Warnings}
	for _, s := range result.Plan.Sources {
		report.Sources[s.Name] = s.planSourceFilesJSON
	}
	if p.Report, err = json.Marshal(report); err != nil {
		return planResultJSON{}, fmt.Errorf("write the plan's report: %w", err)
	}

	run.Plan = p
	recorded, err := db.RecordPlan(ctx, by, run)
	if isStale(err) {
		return stale(err), nil
	}
	if errors.Is(err, store.ErrApplying) {
		return planResultJSON{}, applyingError("nothing was recorded", err)
	}
	if errors.Is(err, store.ErrBranchEnded) {
		// Following, which would have recorded a revert, couldn't read
		// what became of the branch.
		return planResultJSON{}, outcomeError{code: exitPlanNothing, err: fmt.Errorf(
			"nothing was recorded: %w, as TrueUp last found it, and no run can start in it; plan in another branch", err)}
	}
	if err != nil {
		return planResultJSON{}, err
	}
	if was := recorded.Restored; was != nil {
		// NetBox answers alike for a branch deleted and one the token can't
		// see: following may have taken a hidden branch for deleted.
		w := fmt.Sprintf("branch %s was recorded deleted in NetBox, as TrueUp found it at %s, but NetBox has it, ready: it is open again, "+
			"and its earlier runs stay as they ended. NetBox hides a branch the token can't view as if it were deleted, so check that "+
			"the token's user can view every branch TrueUp runs in", cell(recorded.Run.BranchName), was.EndedAt.UTC().Format(time.RFC3339))
		a.logger.Warn("a branch recorded deleted is open again: NetBox has it", "branch", recorded.Run.BranchName, "schema_id", was.SchemaID)
		result.Warnings = append(result.Warnings, warningJSON{Message: w})
	}
	if recorded.PlanID != 0 {
		result.Recorded = true
		result.Plan.ID, result.Plan.State = &recorded.PlanID, store.PlanReady
		r := runJSONOf(recorded.Run)
		result.Run = &r
		result.Started = recorded.Started
		if recorded.Superseded != 0 {
			result.Superseded = &recorded.Superseded
		}
	}
	return result, nil
}

// targetOf is the target a client reads: main, or its branch.
func targetOf(info netbox.Info) store.Target {
	t := store.Target{NetBoxURL: info.URL}
	if b := info.Branch; b != nil {
		t.BranchSchemaID, t.BranchID, t.BranchName = b.SchemaID, b.ID, b.Name
	}
	return t
}

// followsOf gives what a link following each definition compared would
// follow, in the results' order.
func followsOf(found objectsFound) ([]store.Follows, error) {
	var follows []store.Follows
	for _, sc := range found.compared {
		for i := range sc.whole {
			key := sc.rows[sc.chosen[i]].DefinitionKey
			f := store.Follows{Source: sc.row.Name, Path: key.Path}
			if key.Path == "" {
				f.Identity = key.Identity
			}
			follows = append(follows, f)
		}
	}
	if len(follows) != len(found.results) {
		return nil, fmt.Errorf("compare with NetBox: %d comparisons of the %d definitions read; please report it", len(found.results), len(follows))
	}
	return follows, nil
}

// comparePrerequisites compares the manufacturers that the objects claimed
// refer to, that NetBox hasn't got, and that weren't compared, as a
// selection of them, and returns them as subjects no link claims. The
// sources must be as the first comparison read them.
func (a *app) comparePrerequisites(ctx context.Context, cfg *config.Config, db store.Store, c *netbox.Client, sources []config.Source,
	sel compareSelection, found objectsFound, compared map[string]bool,
) ([]sync.Subject, error) {
	specs := dcim.Specs()
	var names []string
	for _, o := range found.objects {
		if !o.Claimed {
			continue
		}
		for _, i := range o.Results {
			for _, u := range found.results[i].Unresolved {
				name, ok := u.Ref.Key["name"].(model.String)
				if u.Ref.Type != "dcim.manufacturer" || len(u.Candidates) > 1 || !ok {
					continue
				}
				key, err := compare.Key(specs, u.Ref.Type, u.Ref.Key)
				if err != nil {
					return nil, fmt.Errorf("plan: %s: %w", objectName(o.Type, o.Identity), err)
				}
				if !compared[u.Ref.Type+" "+key] && !slices.Contains(names, string(name)) {
					names = append(names, string(name))
				}
			}
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	slices.Sort(names)
	more, err := a.compareObjects(ctx, cfg, db, c, sources, nil, compareSelection{manufacturers: names, named: sel.named}, false, nil)
	if err != nil {
		return nil, err
	}
	for j, sc := range more.compared {
		first := found.compared[j]
		if sc.row.Name != first.row.Name || sc.row.Version == nil || *sc.row.Version != *first.row.Version ||
			sc.status.Loaded != first.status.Loaded || !sc.status.LoadedAt.Equal(first.status.LoadedAt) {
			return nil, fmt.Errorf("source %s was fetched or loaded again while the plan was built: %w", first.row.Name, store.ErrSnapshotChanged)
		}
	}
	follows, err := followsOf(more)
	if err != nil {
		return nil, err
	}
	var out []sync.Subject
	for _, o := range more.objects {
		if o.Type != "dcim.manufacturer" {
			continue
		}
		key, err := compare.Key(specs, o.Type, o.Identity)
		if err != nil {
			return nil, fmt.Errorf("plan: %s: %w", objectName(o.Type, o.Identity), err)
		}
		if compared[o.Type+" "+key] {
			continue
		}
		s := sync.Subject{Object: o}
		for _, i := range o.Results {
			s.Results = append(s.Results, more.results[i])
			s.Follows = append(s.Follows, follows[i])
		}
		out = append(out, s)
	}
	return out, nil
}

// planOperationsOf writes a plan's operations as the store records them.
func planOperationsOf(planned sync.PlanResult) ([]store.PlanOperation, error) {
	out := make([]store.PlanOperation, len(planned.Operations))
	identities := make([]string, len(planned.Objects))
	for k, o := range planned.Objects {
		raw, err := json.Marshal(o.Identity)
		if err != nil {
			return nil, fmt.Errorf("write the identity of %s: %w", objectName(o.Type, o.Identity), err)
		}
		identities[k] = string(raw)
	}
	for k, op := range planned.Operations {
		if op.Object < 0 || op.Object >= len(planned.Objects) {
			return nil, fmt.Errorf("plan: operation %d is for object %d of %d; please report it", k+1, op.Object, len(planned.Objects))
		}
		o := planned.Objects[op.Object]
		changes, err := changesJSON(op.Changes)
		if err != nil {
			return nil, fmt.Errorf("write operation %d's changes: %w", k+1, err)
		}
		so := store.PlanOperation{
			Seq: int64(k + 1), Kind: string(op.Kind), ObjectType: op.Type, Object: identities[op.Object], NetBoxID: op.NetBoxID,
			LinkID: op.LinkID, NewLink: op.NewLink, ETag: op.ETag, ETagFrom: int64(op.ETagFrom), Body: op.Body, Changes: changes,
		}
		if op.Path != nil {
			so.Path = op.Path.String()
		}
		if o.Definition != nil {
			so.Source, so.File = o.Definition.Source, o.Definition.Path
		}
		out[k] = so
	}
	return out, nil
}

// changeJSON is one field an update changes, as plans record it: its path,
// and NetBox's value and the definition's, as compare's JSON writes cells.
type changeJSON struct {
	Path   string      `json:"path"`
	Before model.Value `json:"before"`
	After  model.Value `json:"after"`
}

func changesJSON(changes []sync.Change) (json.RawMessage, error) {
	out := make([]changeJSON, len(changes))
	for i, c := range changes {
		out[i] = changeJSON{Path: c.Path.String(), Before: c.Before, After: c.After}
	}
	return json.Marshal(out)
}

// planFiles gives the digest of each file the definitions planned from come
// from, as the snapshot each source's comparison read lists it: a
// definition's file, or the files a derived one comes from.
func planFiles(ctx context.Context, db store.Store, found objectsFound, planned sync.PlanResult) ([]store.PlanFile, error) {
	versions := map[string]string{}
	for _, sc := range found.compared {
		versions[sc.row.Name] = *sc.row.Version
	}
	digests := map[string]map[string]string{}
	seen := map[store.PlanFile]bool{}
	var out []store.PlanFile
	for _, o := range planned.Objects {
		if o.Definition == nil || len(o.Operations) == 0 {
			continue
		}
		d := o.Definition
		if digests[d.Source] == nil {
			snap, err := db.Snapshot(ctx, d.Source)
			if err != nil {
				return nil, fmt.Errorf("read source %s's snapshot: %w", d.Source, err)
			}
			if snap.Version != versions[d.Source] {
				return nil, fmt.Errorf("source %s was fetched again while the plan was built: %w", d.Source, store.ErrSnapshotChanged)
			}
			digests[d.Source] = map[string]string{}
			for _, f := range snap.Files {
				digests[d.Source][f.Path] = f.Digest
			}
		}
		paths := d.DerivedFrom
		if d.Path != "" {
			paths = []string{d.Path}
		}
		for _, path := range paths {
			f := store.PlanFile{Source: d.Source, Path: path}
			if seen[f] {
				continue
			}
			digest, ok := digests[d.Source][path]
			if !ok {
				return nil, fmt.Errorf("source %s's snapshot has no file %s, which a definition planned from comes from; please report it", d.Source, cell(path))
			}
			seen[f] = true
			f.Digest = digest
			out = append(out, f)
		}
	}
	slices.SortFunc(out, func(a, b store.PlanFile) int {
		return strings.Compare(a.Source+"\x00"+a.Path, b.Source+"\x00"+b.Path)
	})
	return out, nil
}

// finishPlan prints plan's result, and returns the error or the outcome to
// exit with.
func finishPlan(cmd *cobra.Command, out output, r planResultJSON, err error) error {
	if err != nil && !r.Recorded {
		return err
	}
	if writeErr := writePlanResult(cmd, out, r); writeErr != nil {
		return errors.Join(err, writeErr)
	}
	switch {
	case err != nil:
		return err
	case !r.OK:
		return outcomeError{code: exitPlanNothing, err: errors.New(strings.Join(r.problems, "; "))}
	}
	if summary := r.summary(); summary != "" {
		return outcomeError{code: exitPlanProblems, err: errors.New(summary)}
	}
	return nil
}

// summary says what needs attention in a plan built, for the error after
// it, or is empty.
func (r planResultJSON) summary() string {
	var parts []string
	switch n := r.Plan.Counts.problems(); {
	case n == 1:
		parts = append(parts, "1 object is blocked, orphaned, missing or in conflict")
	case n > 1:
		parts = append(parts, fmt.Sprintf("%d objects are blocked, orphaned, missing or in conflict", n))
	}
	// A file that is invalid leaves out what it defines, as compare says.
	invalid, fileless := 0, 0
	for _, s := range r.Plan.Sources {
		invalid += s.InvalidFiles
		fileless += filelessErrors(s.Problems)
	}
	return strings.Join(append(parts, problemSummary(invalid, fileless)...), "; ")
}

func writePlanResult(cmd *cobra.Command, out output, r planResultJSON) error {
	if out == outputJSON {
		return writeJSON(cmd.OutOrStdout(), r)
	}
	return writePlanText(cmd.OutOrStdout(), r)
}
