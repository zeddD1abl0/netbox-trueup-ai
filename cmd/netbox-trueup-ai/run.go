package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

func newRunCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run",
		Short: "List, show, finish and abandon runs of plans",
		Long: `A run is one person's work to bring one target in step with the definitions:
NetBox's main, or a branch. "netbox-trueup-ai plan" starts one when its
target has none open, and records each plan in it. Each target has at most
one open run, and each run at most one plan ready to apply, its newest.`,
	}
	cmd.AddCommand(newRunListCommand(a), newRunShowCommand(a), newRunEndCommand(a, store.RunFinished), newRunEndCommand(a, store.RunAbandoned))
	return cmd
}

// runArg reads a run's or a plan's ID given on the command line.
func runArg(what, s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, usageError{fmt.Errorf("%s is chosen by its ID, a whole number above 0, not %s", what, strconv.Quote(s))}
	}
	return id, nil
}

// runChoice reads the run a command chooses: by its ID, or by --branch,
// whose name the run's latest plan read, or with neither, main's.
func runChoice(cmd *cobra.Command, args []string, branch string) (id int64, name string, err error) {
	switch {
	case len(args) > 1:
		return 0, "", usageError{fmt.Errorf("%q takes one run's ID at most, but got %d arguments", cmd.CommandPath(), len(args))}
	case len(args) == 1 && cmd.Flags().Changed("branch"):
		return 0, "", usageError{errors.New("a run is chosen by its ID or by --branch, not both")}
	case len(args) == 1:
		id, err = runArg("a run", args[0])
		return id, "", err
	case cmd.Flags().Changed("branch"):
		if name = strings.TrimSpace(branch); name == "" {
			return 0, "", usageError{fmt.Errorf("--branch needs a branch's name, not %s", strconv.Quote(branch))}
		}
	}
	return 0, name, nil
}

func newRunListCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the runs, open first, then the latest",
		Long: `List the runs TrueUp's database records, of every NetBox: the open ones
first, then the rest, each latest first, with its target, state, when it
started and ended, who started it, as the audit log records it, and its
plans. NetBox isn't read.

Exit codes:
  0  The runs were listed.
  1  The database can't be opened or read.
  2  An argument was given.
  3  The configuration is invalid.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			result, err := a.listRuns(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return writeRunListText(cmd.OutOrStdout(), result)
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

// whoActed names the user who acted, or where the system had no name for
// them, as in a container without their entry, gives their ID.
func whoActed(a audit.Actor) string {
	if a.Name != "" {
		return a.Name
	}
	return describeID(a.Kind, a.ID)
}

// runListJSON is what run list gives.
type runListJSON struct {
	Runs []runEntryJSON `json:"runs"`
}

// runEntryJSON is a run, with who started it, by name, or by ID where the
// system had no name for them, or null if the audit log doesn't say, and its
// plans, oldest first.
type runEntryJSON struct {
	runJSON
	StartedBy *string           `json:"started_by"`
	Plans     []planSummaryJSON `json:"plans"`
}

type planSummaryJSON struct {
	ID      int64     `json:"id"`
	State   string    `json:"state"`
	Change  *string   `json:"change"`
	BuiltAt time.Time `json:"built_at"`
}

func (a *app) listRuns(ctx context.Context, cfg *config.Config) (_ runListJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return runListJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	runs, err := db.Runs(ctx)
	if err != nil {
		return runListJSON{}, err
	}
	page, err := db.Events(ctx, audit.Filter{Actions: []audit.Action{audit.RunStarted}})
	if err != nil {
		return runListJSON{}, err
	}
	startedBy := map[int64]string{}
	for _, e := range page.Events {
		startedBy[e.RunID] = whoActed(e.Actor)
	}
	result := runListJSON{Runs: []runEntryJSON{}}
	for _, r := range runs {
		entry := runEntryJSON{runJSON: runJSONOf(r), Plans: []planSummaryJSON{}}
		if by, ok := startedBy[r.ID]; ok {
			entry.StartedBy = &by
		}
		for _, p := range r.Plans {
			entry.Plans = append(entry.Plans, planSummaryJSON{ID: p.ID, State: p.State, Change: optional(p.ChangeRef), BuiltAt: p.BuiltAt.UTC()})
		}
		result.Runs = append(result.Runs, entry)
	}
	return result, nil
}

func writeRunListText(w io.Writer, r runListJSON) error {
	if len(r.Runs) == 0 {
		return writeText(w, "No runs are recorded: 'netbox-trueup-ai plan' starts one.\n")
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "RUN\tSTATE\tTARGET\tBRANCH\tSTARTED\tENDED\tBY\tPLANS")
	for _, run := range r.Runs {
		ended, by := "-", "-"
		if run.EndedAt != nil {
			ended = run.EndedAt.Format(time.RFC3339)
		}
		if run.StartedBy != nil {
			by = cell(*run.StartedBy)
		}
		var plans []string
		for _, p := range run.Plans {
			plans = append(plans, fmt.Sprintf("%d %s", p.ID, p.State))
		}
		branch := "-"
		if run.NetBox.Branch != nil {
			branch = branchStateText(run.NetBox.Branch)
		}
		_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", run.ID, run.State, runTargetText(run.NetBox.URL, run.NetBox.Branch.ref()),
			branch, run.StartedAt.Format(time.RFC3339), ended, by, strings.Join(plans, ", "))
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return writeText(w, b.String())
}

func newRunShowCommand(a *app) *cobra.Command {
	var (
		out    output
		branch string
		plan   string
	)
	cmd := &cobra.Command{
		Use:   "show [RUN | --branch NAME] [--plan N]",
		Short: "Show a run's plan, as plan printed it",
		Long: `Show a plan, as "netbox-trueup-ai plan" printed it, from TrueUp's database:
the plan ready to apply in the run given by its ID, or in the open run of
the branch --branch names, as the run's latest plan read its name, or with
neither, in the open run of NetBox's main, for the NetBox netbox.url names.
A run with no plan ready shows its latest. --plan shows that plan, of the
run chosen if one is. NetBox isn't read.

A plan superseded, or closed or abandoned with its run, can't be applied, and
keeps what it did for each object, but not its operations. A plan applied,
whole or in part, keeps its operations, each with what became of it.

Exit codes:
  0  The plan was shown.
  1  The database can't be opened or read.
  2  A run's or plan's ID isn't a whole number above 0, a run is chosen both
     by its ID and by --branch, or --branch names branches of several open
     runs, which a branch renamed can leave: name the run by its ID.
  3  The configuration is invalid, or netbox.url isn't set.
  4  No run, or no plan, matches.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, name, err := runChoice(cmd, args, branch)
			if err != nil {
				return err
			}
			var planID int64
			if cmd.Flags().Changed("plan") {
				if planID, err = runArg("a plan", plan); err != nil {
					return err
				}
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			url, err := netboxURL(cfg)
			if err != nil {
				return err
			}
			result, err := a.showRun(cmd.Context(), cfg, store.RunEnd{ID: id, NetBoxURL: url, BranchName: name}, planID, len(args) == 1 || name != "")
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return writePlanText(cmd.OutOrStdout(), result)
		},
	}
	addOutputFlag(cmd, &out)
	cmd.Flags().StringVar(&branch, "branch", "", "show the open run of the branch with this name, as the run's latest plan read it")
	cmd.Flags().StringVar(&plan, "plan", "", "show the plan with this ID")
	return cmd
}

// showRun reads the plan run show shows: plan planID, of the run chosen if
// chosen says one is, or the chosen run's plan ready, or its latest.
func (a *app) showRun(ctx context.Context, cfg *config.Config, choice store.RunEnd, planID int64, chosen bool) (_ planResultJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return planResultJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	runs, err := db.Runs(ctx)
	if err != nil {
		return planResultJSON{}, err
	}
	var run *store.Run
	if planID != 0 && !chosen {
		p, err := db.Plan(ctx, planID)
		if errors.Is(err, store.ErrNotFound) {
			return planResultJSON{}, outcomeError{code: exitNoOpenRun, err: fmt.Errorf("plan %d isn't recorded", planID)}
		} else if err != nil {
			return planResultJSON{}, err
		}
		for i := range runs {
			if runs[i].ID == p.RunID {
				run = &runs[i]
			}
		}
	} else if run, err = chooseRun(runs, choice); err != nil {
		return planResultJSON{}, err
	}
	if run == nil {
		return planResultJSON{}, fmt.Errorf("plan %d's run isn't recorded; please report it", planID)
	}
	if planID == 0 {
		// Its plan ready, or else its latest.
		for _, p := range run.Plans {
			if p.State == store.PlanReady {
				planID = p.ID
				break
			}
			planID = max(planID, p.ID)
		}
		if planID == 0 {
			return planResultJSON{}, outcomeError{code: exitNoOpenRun, err: fmt.Errorf("run %d has no plan", run.ID)}
		}
	}
	p, err := db.Plan(ctx, planID)
	if errors.Is(err, store.ErrNotFound) {
		return planResultJSON{}, outcomeError{code: exitNoOpenRun, err: fmt.Errorf("plan %d isn't recorded", planID)}
	} else if err != nil {
		return planResultJSON{}, err
	}
	if p.RunID != run.ID {
		return planResultJSON{}, outcomeError{code: exitNoOpenRun, err: fmt.Errorf("plan %d is of run %d, not run %d", planID, p.RunID, run.ID)}
	}
	return planResultOf(*run, p)
}

// chooseRun finds the run a choice names among runs, as EndRun finds it:
// by its ID, of the NetBox named, or the open run of a NetBox's main, or
// of its branch of a name.
func chooseRun(runs []store.Run, choice store.RunEnd) (*store.Run, error) {
	var found []*store.Run
	for i := range runs {
		r := &runs[i]
		switch {
		case r.NetBoxURL != choice.NetBoxURL:
		case choice.ID != 0:
			if r.ID == choice.ID {
				found = append(found, r)
			}
		case r.State != store.RunOpen:
		case choice.BranchName == "" && r.BranchSchemaID == "", choice.BranchName != "" && r.BranchName == choice.BranchName:
			found = append(found, r)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		return nil, usageError{fmt.Errorf("%d open runs are of branches named %s: name one by its ID", len(found), cell(choice.BranchName))}
	case choice.ID != 0:
		return nil, outcomeError{code: exitNoOpenRun, err: fmt.Errorf("run %d of %s isn't recorded", choice.ID, cell(choice.NetBoxURL))}
	case choice.BranchName != "":
		return nil, outcomeError{code: exitNoOpenRun, err: fmt.Errorf("no run of a branch named %s is open", cell(choice.BranchName))}
	}
	return nil, outcomeError{code: exitNoOpenRun, err: fmt.Errorf("no run of main of %s is open", cell(choice.NetBoxURL))}
}

// planResultOf is a recorded plan as run show gives it: as plan gave it.
func planResultOf(run store.Run, p store.Plan) (planResultJSON, error) {
	r := runJSONOf(run)
	j := planJSON{
		ID: &p.ID, State: p.State, Change: optional(p.ChangeRef), BuiltAt: p.BuiltAt.UTC(), Release: p.Release,
		NetBox:  compareNetBoxJSON{URL: run.NetBoxURL, Version: p.NetBoxVersion, Branch: r.NetBox.Branch.ref()},
		Sources: []planSourceJSON{},
	}
	var report planReportJSON
	for _, part := range []struct {
		name string
		raw  json.RawMessage
		into any
	}{{"scope", p.Scope, &j.Scope}, {"counts", p.Counts, &j.Counts}, {"report", p.Report, &report}} {
		if err := json.Unmarshal(part.raw, part.into); err != nil {
			return planResultJSON{}, fmt.Errorf("read plan %d's %s: %w", p.ID, part.name, err)
		}
	}
	if report.Branch != nil {
		j.NetBox.Branch = report.Branch
	}
	j.Objects = report.Objects
	if j.Objects == nil {
		j.Objects = []planObjectJSON{}
	}
	for _, s := range p.Sources {
		j.Sources = append(j.Sources, planSourceOf(s, report.Sources[s.Source]))
	}
	j.Apply = planApplyOf(p)
	if p.State == store.PlanReady || store.Applied(p.State) {
		j.Operations = []planOperationJSON{}
		for _, op := range p.Operations {
			j.Operations = append(j.Operations, planOperationOf(op))
		}
	}
	if report.Warnings == nil {
		report.Warnings = []warningJSON{}
	}
	return planResultJSON{OK: true, Recorded: true, Run: &r, Plan: j, Warnings: report.Warnings}, nil
}

func newRunEndCommand(a *app, state string) *cobra.Command {
	var (
		out    output
		branch string
	)
	verb, did, plans := "finish", "Finished", "closes"
	if state == store.RunAbandoned {
		verb, did, plans = "abandon", "Abandoned", "abandons"
	}
	cmd := &cobra.Command{
		Use:   verb + " [RUN | --branch NAME]",
		Short: strings.ToUpper(verb[:1]) + verb[1:] + " a run, and its plan",
		Long: strings.ToUpper(verb[:1]) + verb[1:] + ` the run given by its ID, or the open run of the branch --branch
names, as the run's latest plan read its name, or with neither, the open run
of NetBox's main, for the NetBox netbox.url names. It ` + plans + ` the run's plan
ready to apply, if it has one. NetBox isn't read or written, so a run can
be ended when NetBox or its branch has gone; nor are links, requests or
comparisons changed, but abandoning a branch's run gives back the links to
objects that applying its plans created, which only the branch holds: each
is requested again, or removed if nothing requested it. The next plan of
the target starts a new run.

It is recorded in the audit log, as the operating system user running the
command.

Exit codes:
  0  The run was ended.
  1  The database can't be opened or written.
  2  A run's ID isn't a whole number above 0, a run is chosen both by its ID
     and by --branch, or --branch names branches of several open runs, which
     a branch renamed can leave: name the run by its ID.
  3  The configuration is invalid, or netbox.url isn't set.
  4  No open run matches, or a plan of the run's NetBox is being applied,
     or its apply was interrupted.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, name, err := runChoice(cmd, args, branch)
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			url, err := netboxURL(cfg)
			if err != nil {
				return err
			}
			result, err := a.endRun(cmd.Context(), cfg, store.RunEnd{ID: id, NetBoxURL: url, BranchName: name, State: state})
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			text := fmt.Sprintf("%s run %d: %s", did, result.Run.ID, runTargetText(result.Run.NetBox.URL, result.Run.NetBox.Branch.ref()))
			switch {
			case len(result.Plans) == 0:
				text += "; it had no plan ready.\n"
			case state == store.RunAbandoned:
				text += fmt.Sprintf("; plan %d abandoned.\n", result.Plans[0])
			default:
				text += fmt.Sprintf("; plan %d closed, unapplied.\n", result.Plans[0])
			}
			for _, r := range result.Reverted {
				l := r.Link
				name := auditName(l.Type, l.Identity)
				if l.Identity == nil {
					name = "an object of type " + cell(l.Type)
				}
				what := "requested again"
				if r.Result == "removed" {
					what = "removed, since nothing requested it"
					if l.Follows.NetBox() {
						what = "removed, since it followed NetBox"
					}
				}
				text += fmt.Sprintf("Link #%d to %s, which only the branch held, was %s.\n", l.ID, name, what)
			}
			return writeText(cmd.OutOrStdout(), text)
		},
	}
	addOutputFlag(cmd, &out)
	cmd.Flags().StringVar(&branch, "branch", "", verb+" the open run of the branch with this name, as the run's latest plan read it")
	return cmd
}

// runEndedJSON is what run finish and run abandon give: the run, and the
// plan they closed or abandoned with it, if it had one ready.
type runEndedJSON struct {
	OK    bool    `json:"ok"`
	Run   runJSON `json:"run"`
	Plans []int64 `json:"plans"`
	// Reverted are the links to objects only the run's branch held, which
	// abandoning it gave back.
	Reverted []revertedJSON `json:"reverted"`
}

// revertedJSON is a link abandoning a branch's run gave back: as it was,
// and whether it is requested again or was removed.
type revertedJSON struct {
	Link   linkJSON `json:"link"`
	Result string   `json:"result"`
}

func (a *app) endRun(ctx context.Context, cfg *config.Config, end store.RunEnd) (_ runEndedJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return runEndedJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	by, err := a.by(ctx)
	if err != nil {
		return runEndedJSON{}, err
	}
	specs := dcim.Specs()
	end.Name = func(l store.Link) string {
		identity, err := linkIdentity(specs, l)
		if err != nil {
			return ""
		}
		return auditName(l.ObjectType, identity)
	}
	ended, err := db.EndRun(ctx, by, end)
	if errors.Is(err, store.ErrNoOpenRun) {
		return runEndedJSON{}, outcomeError{code: exitNoOpenRun, err: err}
	}
	if errors.Is(err, store.ErrApplying) {
		return runEndedJSON{}, applyingError("the run wasn't ended", err)
	}
	if errors.Is(err, store.ErrSeveralOpenRuns) {
		return runEndedJSON{}, usageError{err}
	}
	if err != nil {
		return runEndedJSON{}, err
	}
	plans := ended.Plans
	if plans == nil {
		plans = []int64{}
	}
	reverted := make([]revertedJSON, 0, len(ended.Reverted))
	for _, c := range ended.Reverted {
		if c.Was == nil {
			return runEndedJSON{}, fmt.Errorf("run %d: link #%d was given back without what it was; please report it", ended.Run.ID, c.Link.ID)
		}
		identity, err := linkIdentity(specs, *c.Was)
		if err != nil {
			// The run has ended, and the link was given back: say what
			// can't be read, rather than fail what was done.
			a.logger.Warn("a link given back can't be named", "run", ended.Run.ID, "link", c.Link.ID, "error", err)
		}
		r := revertedJSON{Link: linkJSONOf(*c.Was, identity), Result: "requested"}
		if c.Remove {
			r.Result = "removed"
		}
		reverted = append(reverted, r)
	}
	return runEndedJSON{OK: true, Run: runJSONOf(ended.Run), Plans: plans, Reverted: reverted}, nil
}
