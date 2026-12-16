package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// exitApplying: import, follow, unlink, plan, run finish and run abandon
// changed nothing, since a plan of the NetBox is being applied, or its apply
// was interrupted.
const exitApplying = 4

// applyingError is the outcome of a command that changes links or runs,
// refused while a plan of the NetBox is being applied, or its apply was
// interrupted.
func applyingError(what string, err error) error {
	return outcomeError{code: exitApplying, err: fmt.Errorf("%s: %w; wait for it to end, or if it was interrupted, recover it with 'netbox-trueup-ai apply --recover'", what, err)}
}

// writeApplyText writes what apply did for people: the interrupted applies
// it recovered, then what became of each object of the plan applied, and
// what to do next.
func writeApplyText(w io.Writer, r applyResultJSON) error {
	var b strings.Builder
	for _, rec := range r.Recovered {
		writeRecoveredText(&b, rec)
	}
	p := r.Plan
	if p == nil {
		if len(r.Recovered) == 0 {
			fmt.Fprintf(&b, "No apply of %s was interrupted: there is nothing to recover.\n", cell(r.url))
		}
		return writeText(w, b.String())
	}
	if len(r.Recovered) > 0 {
		b.WriteString("\n")
	}
	head := fmt.Sprintf("plan %d of run %d to %s, approved by %s", p.ID, p.Run, runTargetText(p.Target.URL, p.Target.Branch.ref()), cell(r.Approver))
	if p.Change != nil {
		head += ", change " + cell(*p.Change)
	}
	st := r.Stopped
	switch {
	case st == nil:
		b.WriteString("Applied " + head + "\n")
	case st.At == nil:
		fmt.Fprintf(&b, "Stopped applying %s, before any operation, %s: %s\n", head, stopReasonText(st.Reason), cell(st.Error))
	default:
		fmt.Fprintf(&b, "Stopped applying %s, at operation %d of %d, %s: %s\n", head, *st.At, len(r.Operations), stopReasonText(st.Reason), cell(st.Error))
	}
	counts := writeAppliedObjects(&b, r)
	compare := "compare"
	if br := p.Target.Branch; br != nil {
		compare += " --branch " + shellQuote(br.Name)
	}
	if st == nil {
		fmt.Fprintf(&b, "\n%s, in %d operations, in %.1f s.\n", counts, len(r.Operations), r.elapsed.Seconds())
		fmt.Fprintf(&b, "'netbox-trueup-ai run finish %d' finishes the run; 'netbox-trueup-ai %s' shows the objects in step.\n", p.Run, compare)
	} else {
		ops := "operations"
		if r.Counts[store.OpSucceeded] == 1 {
			ops = "operation"
		}
		fmt.Fprintf(&b, "\nDone: %d %s. Not reached: %d.\n", r.Counts[store.OpSucceeded], ops, r.Counts["not_reached"])
		plan := "plan"
		if br := p.Target.Branch; br != nil {
			plan += " --branch " + shellQuote(br.Name)
		}
		fmt.Fprintf(&b, "What was written is recorded: plan again with 'netbox-trueup-ai %s', and apply the new plan.\n", plan)
	}
	if len(r.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, wn := range r.Warnings {
			fmt.Fprintf(&b, "  %s\n", cell(wn.Message))
		}
	}
	return writeText(w, b.String())
}

// writeRecoveredText writes an interrupted apply recovered: each write it
// left started, as reading NetBox settled it.
func writeRecoveredText(b *strings.Builder, rec recoveredJSON) {
	p := rec.Plan
	fmt.Fprintf(b, "Recovered plan %d of run %d to %s, whose apply was interrupted: it is %s now.\n",
		p.ID, p.Run, runTargetText(p.Target.URL, p.Target.Branch.ref()), p.State)
	for _, op := range rec.Operations {
		what := fmt.Sprintf("  operation %d, %s %s", op.Seq, op.Kind, operationTypeName(op.ObjectType, op.Path))
		if op.Path != "" {
			what += " " + cell(op.Path)
		}
		result := "not settled"
		if op.Result != nil {
			result = resultText(*op.Result)
		}
		if op.Result != nil && *op.Result == store.OpSucceeded && op.Kind == string(sync.OpCreate) && op.NetBoxID != nil {
			result = fmt.Sprintf("was made, as #%d", *op.NetBoxID)
		} else if op.Result != nil && *op.Result == store.OpSucceeded {
			result = "was made"
		}
		if op.Error != nil {
			result += ": " + cell(*op.Error)
		}
		fmt.Fprintf(b, "%s: %s\n", what, result)
	}
}

// writeAppliedObjects writes what became of each object whose operations
// were reached, and returns how many were created, updated and linked, as
// text.
func writeAppliedObjects(b *strings.Builder, r applyResultJSON) string {
	ops := map[int64]applyOperationJSON{}
	for _, op := range r.Operations {
		ops[op.Seq] = op
	}
	byVerb := map[string]int{}
	wrote := false
	for _, o := range r.objects {
		var reached, succeeded, templates int
		var top *applyOperationJSON
		var stopped *applyOperationJSON
		for _, seq := range o.Operations {
			op, ok := ops[int64(seq)]
			if !ok || op.Result == nil {
				continue
			}
			reached++
			switch {
			case *op.Result != store.OpSucceeded:
				if stopped == nil {
					stopped = &op
				}
			default:
				succeeded++
				if op.Path == "" && top == nil {
					top = &op
				} else if op.Path != "" && op.Kind == string(sync.OpCreate) {
					templates++
				}
			}
		}
		if reached == 0 {
			continue
		}
		if !wrote {
			b.WriteString("\n")
			wrote = true
		}
		// stopped is the object the apply stopped at; partly one it
		// stopped before finishing, at another or between writes.
		verb := "stopped"
		if stopped == nil {
			verb = "partly"
		}
		if stopped == nil && succeeded == len(o.Operations) {
			switch sync.PlanAction(o.Action) {
			case sync.PlanCreate:
				verb = "created"
			case sync.PlanUpdate:
				verb = "updated"
			default:
				verb = "linked"
			}
			byVerb[verb]++
		}
		name := typeName(o.Type) + " " + cell(o.Name)
		switch {
		case top != nil && top.NetBoxID != nil:
			name += fmt.Sprintf(" #%d", *top.NetBoxID)
		case o.NetBoxID != nil:
			name += fmt.Sprintf(" #%d", *o.NetBoxID)
		}
		var notes []string
		if templates > 0 {
			noun := "templates"
			if templates == 1 {
				noun = "template"
			}
			notes = append(notes, fmt.Sprintf("with %d %s created", templates, noun))
		}
		if verb == "created" {
			notes = append(notes, "linked")
		}
		if stopped == nil && succeeded < len(o.Operations) {
			notes = append(notes, fmt.Sprintf("%d of %d operations succeeded; the rest weren't reached", succeeded, len(o.Operations)))
		}
		if stopped != nil {
			note := fmt.Sprintf("at operation %d, which %s", stopped.Seq, resultText(*stopped.Result))
			if stopped.Error != nil {
				note += ": " + cell(*stopped.Error)
			}
			notes = append(notes, note)
		}
		line := fmt.Sprintf("%-8s %s", verb, name)
		if len(notes) > 0 {
			line += "  " + strings.Join(notes, "; ")
		}
		b.WriteString(line + "\n")
	}
	var parts []string
	for _, verb := range []string{"created", "updated", "linked"} {
		if n := byVerb[verb]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, verb))
		}
	}
	if len(parts) == 0 {
		return "Nothing written"
	}
	noun := "objects"
	if n := byVerb["created"] + byVerb["updated"] + byVerb["linked"]; n == 1 {
		noun = "object"
	}
	return strings.Replace(strings.Join(parts, ", "), " ", " "+noun+" ", 1)
}

// operationTypeName names the type an operation writes, for people: device
// type, or for a template, from its path, module bay template.
func operationTypeName(typ, path string) string {
	if path == "" {
		return typeName(typ)
	}
	return templateName(path) + " template"
}
