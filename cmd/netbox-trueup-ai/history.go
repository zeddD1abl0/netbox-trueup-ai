package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/apply"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// defaultHistoryLimit is how many writes history lists without --limit.
const defaultHistoryLimit = 100

func newHistoryCommand(a *app) *cobra.Command {
	var (
		out          output
		sel          compareSelection
		since, until string
		limit        int
		run, plan    int64
		change       string
	)
	cmd := &cobra.Command{
		Use:   "history [SOURCE...]",
		Short: "List the writes to NetBox that applying plans made or tried",
		Long: `List the writes to NetBox that applying plans made or tried, from the plans'
operations: when, which plan and run, which target, who approved it by
applying it, the object, and the template's path in it, what the write
did, the object's ID in NetBox, what became of it, NetBox's request ID,
and for an update, each field before and after. It answers "what did TrueUp
do to this object"; audit answers "who did what".

Sources named, --manufacturer and --model choose the writes of definitions
from those sources, and of those manufacturers and device types, as links
does; --run, --plan and --change those of a run, a plan, or the plans
recorded with a change reference. --since and --until take an RFC 3339
time, or a duration back from now, as audit does, and choose by when each
write was sent.

The latest that match are listed, oldest first: by default the latest 100,
or as many as --limit says, or all with --limit 0. NetBox isn't read.
Reading the history isn't audited.

Exit codes:
  0  The writes were listed, if there were any.
  1  The database can't be opened or read.
  2  A flag is invalid, such as a time that isn't one, or a negative limit.
  3  The configuration is invalid.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, flag := range []struct{ name, needs string }{
				{"since", "a time: RFC 3339, or a duration back from now, such as 24h"},
				{"until", "a time: RFC 3339, or a duration back from now, such as 24h"},
				{"change", "a change reference"},
			} {
				if cmd.Flags().Changed(flag.name) && cmd.Flags().Lookup(flag.name).Value.String() == "" {
					return usageError{fmt.Errorf("--%s needs %s", flag.name, flag.needs)}
				}
			}
			if err := checkSourceNames(args); err != nil {
				return err
			}
			if err := sel.check(dcim.Specs()); err != nil {
				return usageError{err}
			}
			times, err := auditFilter(time.Now(), since, until, "", "", nil, limit)
			if err != nil {
				return usageError{err}
			}
			for _, id := range []struct {
				flag, what string
				id         int64
			}{{"run", "a run", run}, {"plan", "a plan", plan}} {
				if cmd.Flags().Changed(id.flag) && id.id <= 0 {
					return usageError{fmt.Errorf("--%s takes %s's ID, a whole number above 0, not %d", id.flag, id.what, id.id)}
				}
			}
			if times, err = runFilter(times, run, plan, change); err != nil {
				return usageError{err}
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			f := store.WriteFilter{RunID: times.RunID, PlanID: times.PlanID, ChangeRef: times.ChangeRef, Since: times.Since, Until: times.Until}
			result, err := a.history(cmd.Context(), cfg, f, args, sel, limit)
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return writeHistoryText(cmd.OutOrStdout(), result, limit)
		},
	}
	addOutputFlag(cmd, &out)
	addSelectionFlags(cmd, &sel, "list the writes of")
	cmd.Flags().StringVar(&since, "since", "", "list writes sent at this `time` or later: RFC 3339, or a duration back from now")
	cmd.Flags().StringVar(&until, "until", "", "list writes sent before this `time`: RFC 3339, or a duration back from now")
	cmd.Flags().IntVar(&limit, "limit", defaultHistoryLimit, "list at most this `many` of the latest writes; 0 for all")
	cmd.Flags().Int64Var(&run, "run", 0, "list the writes of the run with this `ID`")
	cmd.Flags().Int64Var(&plan, "plan", 0, "list the writes of the plan with this `ID`")
	cmd.Flags().StringVar(&change, "change", "", "list the writes of the plans recorded with this change `reference`, exactly")
	return cmd
}

// historyJSON is what history gives. Its JSON fields are part of the CLI's
// public interface (ADR 0018).
type historyJSON struct {
	Writes []historyWriteJSON `json:"writes"`
	// More says that more writes match than --limit allowed: those before
	// the first listed.
	More bool `json:"more"`
}

// historyWriteJSON is one write to NetBox that applying a plan made or tried. A
// field that doesn't apply is null.
type historyWriteJSON struct {
	// At is when it was sent, or for one never sent, when its result was
	// recorded.
	At       time.Time     `json:"at"`
	Plan     int64         `json:"plan"`
	Run      int64         `json:"run"`
	Target   runNetBoxJSON `json:"target"`
	Change   *string       `json:"change"`
	Approver *string       `json:"approver"`
	Seq      int64         `json:"seq"`
	Kind     string        `json:"kind"`
	// ObjectType is the type written; Object the identity of the object it
	// is for, Name its name, and Path the template's path in it, or "".
	ObjectType string          `json:"object_type"`
	Object     json.RawMessage `json:"object"`
	Name       string          `json:"name"`
	Path       string          `json:"path"`
	// NetBoxID is the object updated or linked, or the one a create made.
	NetBoxID  *int64          `json:"netbox_id"`
	Result    string          `json:"result"`
	Error     *string         `json:"error"`
	RequestID *string         `json:"request_id"`
	Changes   json.RawMessage `json:"changes"`
	Source    *string         `json:"source"`
	File      *string         `json:"file"`
}

// history reads the writes a filter, sources and a selection choose, the
// latest limit of them, or all with 0, oldest first.
func (a *app) history(ctx context.Context, cfg *config.Config, f store.WriteFilter, sources []string, sel compareSelection, limit int) (_ historyJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return historyJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	specs := dcim.Specs()
	choose, err := writeChooser(specs, sources, sel)
	if err != nil {
		return historyJSON{}, err
	}
	// The store limits what it returns; chosen here, it must return all.
	if choose == nil && limit > 0 {
		f.Max = limit + 1
	}
	writes, err := db.Writes(ctx, f)
	if err != nil {
		return historyJSON{}, err
	}
	result := historyJSON{Writes: []historyWriteJSON{}}
	approvers := map[int64]*string{}
	// The latest first, as the store returns them.
	for _, w := range writes {
		op := w.Operation
		name := operationName(specs, op)
		if choose != nil && !choose(op) {
			continue
		}
		if limit > 0 && len(result.Writes) == limit {
			result.More = true
			break
		}
		approver, ok := approvers[w.PlanID]
		if !ok {
			if approver, err = planApprover(ctx, db, w.PlanID); err != nil {
				return historyJSON{}, err
			}
			approvers[w.PlanID] = approver
		}
		at := op.StartedAt
		if at.IsZero() {
			at = op.DoneAt
		}
		j := historyWriteJSON{
			At: at.UTC(), Plan: w.PlanID, Run: w.Run.ID, Target: runJSONOf(w.Run).NetBox, Change: optional(w.ChangeRef), Approver: approver,
			Seq: op.Seq, Kind: op.Kind, ObjectType: op.ObjectType, Object: json.RawMessage(op.Object), Name: name, Path: op.Path,
			NetBoxID: optionalID(op.NetBoxID), Result: op.Result, Error: optional(op.Error), RequestID: optional(op.RequestID),
			Changes: op.Changes, Source: optional(op.Source), File: optional(op.File),
		}
		if op.WrittenID != 0 {
			j.NetBoxID = &op.WrittenID
		}
		if j.Changes == nil {
			j.Changes = json.RawMessage("[]")
		}
		result.Writes = append(result.Writes, j)
	}
	slices.Reverse(result.Writes)
	return result, nil
}

// planApprover names who applied a plan, and so approved it, as its
// changelog messages do, from its plan.applied event recorded as started,
// or nil if the audit log has none.
func planApprover(ctx context.Context, db store.Store, planID int64) (*string, error) {
	page, err := db.Events(ctx, audit.Filter{PlanID: planID, Actions: []audit.Action{audit.PlanApplied}})
	if err != nil {
		return nil, fmt.Errorf("read plan %d's apply from the audit log: %w", planID, err)
	}
	for _, e := range page.Events {
		if e.Result == audit.Started {
			name := apply.Approver(e.By)
			return &name, nil
		}
	}
	return nil, nil
}

// writeChooser returns whether a write is of a definition from the sources
// named, and of the manufacturers and models named, or nil if nothing is
// named.
func writeChooser(specs []*model.Spec, sources []string, sel compareSelection) (func(store.PlanOperation) bool, error) {
	if len(sources) == 0 && len(sel.manufacturers) == 0 && len(sel.models) == 0 {
		return nil, nil
	}
	name, err := normalizer(specs, "dcim.manufacturer", "name")
	if err != nil {
		return nil, err
	}
	modelName, err := normalizer(specs, "dcim.devicetype", "model")
	if err != nil {
		return nil, err
	}
	manufacturers, models := map[string]bool{}, map[string]bool{}
	for _, m := range sel.manufacturers {
		manufacturers[name(m)] = true
	}
	for _, m := range sel.models {
		models[modelName(m)] = true
	}
	return func(op store.PlanOperation) bool {
		if len(sources) > 0 && !slices.Contains(sources, op.Source) {
			return false
		}
		if len(manufacturers) == 0 && len(models) == 0 {
			return true
		}
		typ := op.ObjectType
		if op.Path != "" {
			typ = parentType(specs, typ)
		}
		s := model.SpecOf(specs, typ)
		if s == nil {
			return false
		}
		identity, err := s.UnmarshalFields(specs, []byte(op.Object))
		if err != nil {
			return false
		}
		manufacturer, m := identityCells(typ, identity)
		switch typ {
		// With --model, --manufacturer narrows the device types alone.
		case "dcim.manufacturer":
			return manufacturers[manufacturer] && len(models) == 0
		case "dcim.devicetype":
			return (len(manufacturers) == 0 || manufacturers[manufacturer]) && (len(models) == 0 || models[m])
		}
		return false
	}, nil
}

// writeHistoryText writes the writes for people: each plan's under a line
// naming it, its target and who approved it, each with what became of it,
// and an update's changes under it.
func writeHistoryText(w io.Writer, r historyJSON, limit int) error {
	var b strings.Builder
	if len(r.Writes) == 0 {
		b.WriteString("No write to NetBox matches.\n")
		return writeText(w, b.String())
	}
	if r.More {
		fmt.Fprintf(&b, "The latest %d writes that match, oldest first; --limit 0 lists them all.\n\n", limit)
	}
	last := int64(0)
	for _, wr := range r.Writes {
		if wr.Plan != last {
			if last != 0 {
				b.WriteString("\n")
			}
			last = wr.Plan
			head := fmt.Sprintf("Plan %d of run %d, %s", wr.Plan, wr.Run, runTargetText(wr.Target.URL, wr.Target.Branch.ref()))
			if wr.Approver != nil {
				head += ", approved by " + cell(*wr.Approver)
			}
			if wr.Change != nil {
				head += ", change " + cell(*wr.Change)
			}
			b.WriteString(head + "\n")
		}
		what := operationTypeName(wr.ObjectType, wr.Path)
		if wr.Path != "" {
			what += " " + cell(wr.Path) + " of"
		}
		what += " " + cell(wr.Name)
		if wr.NetBoxID != nil {
			what += fmt.Sprintf(" #%d", *wr.NetBoxID)
		}
		result := resultText(wr.Result)
		if wr.Error != nil {
			result += ": " + cell(*wr.Error)
		}
		fmt.Fprintf(&b, "  %s  %4d  %-6s %s  %s\n", wr.At.Format(time.RFC3339), wr.Seq, wr.Kind, what, result)
		if wr.RequestID != nil {
			fmt.Fprintf(&b, "        request %s\n", cell(*wr.RequestID))
		}
		var changes []struct {
			Path   string          `json:"path"`
			Before json.RawMessage `json:"before"`
			After  json.RawMessage `json:"after"`
		}
		if wr.Kind == "update" && json.Unmarshal(wr.Changes, &changes) == nil {
			for _, c := range changes {
				fmt.Fprintf(&b, "        %s  %s → %s\n", cell(c.Path), cell(string(c.Before)), cell(string(c.After)))
			}
		}
	}
	return writeText(w, b.String())
}
