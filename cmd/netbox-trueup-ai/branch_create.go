package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/apply"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

const (
	// exitCreateRefused: nothing was created: NetBox refused the branch,
	// or has one of the name already.
	exitCreateRefused = 4
	// exitCreateNotReady: the branch was created but isn't ready, or
	// NetBox may have created it.
	exitCreateNotReady = 5
)

// Creating a branch (ADR 0042) is branch management, which
// netbox.manage_branches turns on, apart from branching, which uses
// branches people create. TrueUp never deletes a branch: people do, in
// NetBox.

// defaultCreateWait is how long create waits for a branch to be ready by
// default: provisioning copies every table netbox-branching branches, so it
// takes longer the more NetBox holds.
const defaultCreateWait = 10 * time.Minute

// branchFailed is the status of a branch netbox-branching couldn't
// provision, or migrate (BranchStatusChoices in netbox_branching/choices.py).
const branchFailed = "failed"

// maxBranchDescription is the most characters netbox-branching keeps of a
// branch's description (PrimaryModel.description, 200 characters).
const maxBranchDescription = 200

func newNetBoxBranchesCreateCommand(a *app) *cobra.Command {
	var (
		out    output
		change string
		wait   time.Duration
	)
	cmd := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a branch in NetBox, and wait until it is ready",
		Long: `Create a branch in NetBox with netbox-branching, named NAME, and wait until
it is ready for runs: "netbox-trueup-ai plan --branch NAME" then plans in it.
Creating branches is branch management, which netbox.manage_branches turns
on, with netbox.branching on. With it off, TrueUp uses the branches people
create in NetBox, and creates none.

NAME is the branch's name, exactly, case included, without white space at
either end: at most 100 characters, without control characters, line breaks
or bidirectional controls. A name NetBox has already is refused.

The branch's description, and its changelog message in NetBox, say that
TrueUp created it for the operating system user running the command, with
--change's reference if it is given. The token's user owns it in NetBox.
Creating it is recorded in the audit log, before it is sent and once NetBox
answers, and TrueUp records the branch as one it created. It is sent once,
never retried; if NetBox's answer doesn't say whether it made the branch,
TrueUp waits 10 seconds and looks for a branch of the name that the token's
user owns.

TrueUp never deletes a branch, nor merges one: people do, in NetBox. Branches
TrueUp creates stay until someone deletes them there.

Creating a branch needs the add permission on netbox_branching.branch, and a
token that may write.

Exit codes:
  0  The branch was created, and is ready.
  1  The command failed: NetBox can't be reached, or the branch wasn't sent,
     or wasn't made, or creating it can't be recorded.
  2  NAME isn't a branch's name, --change isn't a change reference, --wait
     is negative, or netbox.manage_branches or netbox.branching is off.
  3  The configuration is invalid, or netbox.url or netbox.token isn't set.
  4  Nothing was created: NetBox refused the branch, as for a limit of
     branches or a permission the token lacks, or has a branch of the name.
  5  The branch was created, but isn't ready: provisioning it failed, or
     was still going when the wait ended, or the wait was interrupted; or
     NetBox may have created it, and TrueUp can't tell.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageError{errors.New("name the branch to create, as in 'netbox-trueup-ai netbox branches create NAME'")}
			}
			name := model.StripSpace(args[0])
			if err := netbox.CheckBranchName(name); err != nil {
				return usageError{fmt.Errorf("%s isn't a branch's name: %w", strconv.Quote(args[0]), err)}
			}
			ref, err := checkChangeRef(cmd.Flags().Changed("change"), change)
			if err != nil {
				return err
			}
			if wait < 0 {
				return usageError{fmt.Errorf("--wait takes a duration of 0 or more, not %s", wait)}
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			if err := requireNetBox(cfg.Settings.NetBox); err != nil {
				return err
			}
			switch nb := cfg.Settings.NetBox; {
			case !nb.Branching:
				return usageError{errors.New("creating a branch needs netbox.branching on, and netbox.manage_branches")}
			case !nb.ManageBranches:
				return usageError{errors.New("creating branches is branch management, which netbox.manage_branches turns on: " +
					"with it off, TrueUp uses the branches people create in NetBox")}
			}
			result, err := a.createBranch(cmd.Context(), cfg, name, ref, wait)
			if err != nil {
				return err
			}
			if out == outputJSON {
				err = writeJSON(cmd.OutOrStdout(), result)
			} else {
				err = writeBranchCreatedText(cmd.OutOrStdout(), result)
			}
			if err != nil {
				return err
			}
			return result.outcome()
		},
	}
	addOutputFlag(cmd, &out)
	cmd.Flags().StringVar(&change, "change", "", "a change reference for the branch's description, such as a ticket's number or URL")
	cmd.Flags().DurationVar(&wait, "wait", defaultCreateWait, "wait at most this long for the branch to be ready; 0 doesn't wait")
	return cmd
}

// branchCreatedJSON is what create gives. Its JSON fields are part of the
// CLI's public interface (ADR 0018).
type branchCreatedJSON struct {
	// OK says the branch was created and is ready.
	OK  bool   `json:"ok"`
	URL string `json:"url"`
	// Created says NetBox made the branch.
	Created bool `json:"created"`
	// Ready says it is ready for runs.
	Ready bool `json:"ready"`
	// Branch is the branch as NetBox last gave it, or null if it wasn't
	// made, or TrueUp can't tell.
	Branch    *branchJSON `json:"branch"`
	RequestID *string     `json:"request_id"`
	Change    *string     `json:"change"`
	// Waited is how long create waited for the branch to be ready, in
	// seconds.
	Waited   float64       `json:"waited"`
	Warnings []warningJSON `json:"warnings"`

	code int
	err  error
}

// outcome is the error giving the exit code, or nil.
func (r branchCreatedJSON) outcome() error {
	if r.code == exitOK {
		return nil
	}
	return outcomeError{code: r.code, err: r.err}
}

// branchDescription is the description of a branch TrueUp creates for by,
// naming them as changelog messages name an approver, with the change
// reference ref if it isn't empty, within NetBox's 200 characters.
func branchDescription(by audit.By, ref string) string {
	text := "Created by NetBox TrueUp AI for " + apply.Approver(by)
	if ref != "" {
		text += ", change " + ref
	}
	if utf8.RuneCountInString(text) <= maxBranchDescription {
		return text
	}
	runes := []rune(text)
	return string(runes[:maxBranchDescription-1]) + "…"
}

// createBranch creates branch name, records it, and waits for it to be
// ready.
func (a *app) createBranch(ctx context.Context, cfg *config.Config, name, ref string, wait time.Duration) (result branchCreatedJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return branchCreatedJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	by, err := a.by(ctx)
	if err != nil {
		return branchCreatedJSON{}, err
	}
	c, err := connectNetBoxTo(ctx, cfg, a.logger, true)
	if err != nil {
		return branchCreatedJSON{}, err
	}
	info := c.Info()
	result = branchCreatedJSON{URL: info.URL, Change: optional(ref), Warnings: netboxWarnings(cfg, info)}
	followed, err := a.followBranches(ctx, cfg, db, c, &by)
	if err != nil {
		return branchCreatedJSON{}, err
	}
	// A name NetBox has is refused before anything is recorded, so that a
	// create whose outcome is uncertain can tell its branch by its name.
	switch b, err := findNamed(ctx, c, name, followed); {
	case err == nil:
		return branchCreatedJSON{}, outcomeError{code: exitCreateRefused, err: fmt.Errorf(
			"nothing was created: NetBox has a branch named %s already, owned by %s, which is %s: plan in it with --branch, or choose another name",
			strconv.Quote(name), cell(orDash(b.Owner)), cell(b.Status))}
	case !errors.Is(err, netbox.ErrNoBranch):
		return branchCreatedJSON{}, fmt.Errorf("find branch %s: %w", strconv.Quote(name), err)
	}

	description := branchDescription(by, ref)
	details, err := json.Marshal(map[string]string{"description": description})
	if err != nil {
		return branchCreatedJSON{}, fmt.Errorf("the details of branch %s's create: %w", strconv.Quote(name), err)
	}
	// From here, an interrupt waits for the write and its record: stopping
	// between them would leave a branch made that TrueUp doesn't record.
	wctx := context.WithoutCancel(ctx)
	start := audit.Event{
		By: by, Action: audit.BranchCreated, Result: audit.Started, Object: name, NetBoxURL: info.URL, ChangeRef: ref, Details: details,
	}
	eventID, err := db.StartBranchCreate(wctx, store.BranchCreate{Event: start})
	if err != nil {
		return branchCreatedJSON{}, fmt.Errorf("nothing was created: record branch %s's create: %w", strconv.Quote(name), err)
	}
	sent := time.Now()
	b, requestID, err := c.CreateBranch(wctx, name, description)
	made, outcome, note := a.createOutcome(wctx, c, name, b, err, sent)
	result.RequestID = optional(requestID)
	if we, ok := errors.AsType[*netbox.WriteError](err); ok && requestID == "" {
		result.RequestID = optional(we.RequestID)
	}
	// recorded is nil, or why TrueUp couldn't record the outcome, which
	// every outcome's error carries.
	recorded := a.recordCreate(wctx, db, start, eventID, made, outcome, note, requestIDOf(result.RequestID))
	if recorded != nil && made != nil {
		return branchCreatedJSON{}, fmt.Errorf("branch %s (%s) was created in NetBox, but TrueUp couldn't record it: %w", cell(made.Name), made.SchemaID, recorded)
	}
	switch outcome {
	case store.OpRefused:
		return branchCreatedJSON{}, outcomeError{code: exitCreateRefused, err: fmt.Errorf("nothing was created: %w", errors.Join(err, recorded))}
	case store.OpNotSent:
		return branchCreatedJSON{}, fmt.Errorf("nothing was created: %w", errors.Join(err, recorded))
	case store.OpNotMade:
		return branchCreatedJSON{}, errors.Join(fmt.Errorf("nothing was created: %s", note), recorded)
	case store.OpUncertain:
		result.code, result.err = exitCreateNotReady, errors.Join(fmt.Errorf(
			"NetBox may have created branch %s, and TrueUp can't tell: %s; look for it in NetBox, where it is owned by %s",
			strconv.Quote(name), note, cell(info.User)), recorded)
		return result, nil
	}

	result.Created = true
	a.logger.Info("created a branch in NetBox", "branch", made.Name, "schema_id", made.SchemaID, "id", made.ID)
	began := time.Now()
	now, werr := a.waitReady(ctx, c, *made, wait)
	result.Waited = time.Since(began).Round(time.Millisecond).Seconds()
	row := branchRowOf(now)
	row.CreatedByTrueUp = true
	result.Branch = &row
	switch {
	case now.Ready():
		result.OK, result.Ready = true, true
	case werr != nil && ctx.Err() != nil:
		result.code, result.err = exitCreateNotReady, fmt.Errorf("branch %s was created, and is %s: the wait was interrupted; plan in it with --branch once it is ready, or delete it in NetBox",
			cell(now.Name), cell(now.Status))
	case werr != nil:
		result.code, result.err = exitCreateNotReady, fmt.Errorf("branch %s was created, but whether it is ready can't be read: %w; plan in it with --branch once it is, or delete it in NetBox",
			cell(now.Name), werr)
	case now.Status == branchFailed:
		result.code, result.err = exitCreateNotReady, fmt.Errorf("branch %s was created, but NetBox couldn't provision it: its status is failed, and NetBox's jobs say why; delete it in NetBox",
			cell(now.Name))
	default:
		result.code, result.err = exitCreateNotReady, fmt.Errorf("branch %s was created, and is %s, not ready, after %s: plan in it with --branch once it is ready, or delete it in NetBox",
			cell(now.Name), cell(now.Status), wait)
	}
	return result, nil
}

// requestIDOf is a request ID, or "".
func requestIDOf(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

// orDash is s, or - if it is empty.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// createOutcome tells what became of a create, from CreateBranch's answer:
// the branch made, or nil; its result, as an operation's (store.Op*); and a
// note saying how an uncertain outcome was settled, or why it wasn't. A
// create whose outcome is uncertain is settled DefaultSettle after it was
// sent, by finding the branch by its name: one the token's user owns is
// TrueUp's, since NetBox had none of the name before it was sent.
func (a *app) createOutcome(ctx context.Context, c *netbox.Client, name string, b netbox.Branch, err error, sent time.Time) (*netbox.Branch, string, string) {
	if err == nil {
		return &b, store.OpSucceeded, ""
	}
	we, ok := errors.AsType[*netbox.WriteError](err)
	switch {
	case !ok:
		// CreateBranch gives only *WriteError: NetBox may have made it.
		return nil, store.OpUncertain, err.Error()
	case we.Outcome == netbox.Refused:
		return nil, store.OpRefused, ""
	case we.Outcome == netbox.NotSent:
		return nil, store.OpNotSent, ""
	}
	a.logger.Warn("NetBox's answer doesn't say whether it created the branch: looking for it shortly", "branch", name, "error", err)
	if serr := a.sleep(ctx, apply.DefaultSettle-time.Since(sent)); serr != nil {
		return nil, store.OpUncertain, fmt.Sprintf("%v, and waiting to look for it failed: %v", err, serr)
	}
	found, ferr := c.FindBranch(ctx, name)
	user := c.Info().User
	switch {
	case errors.Is(ferr, netbox.ErrNoBranch):
		return nil, store.OpNotMade, fmt.Sprintf("%v, and NetBox has no branch %s", err, strconv.Quote(name))
	case ferr != nil:
		return nil, store.OpUncertain, fmt.Sprintf("%v, and looking for it failed: %v", err, ferr)
	case found.Owner != user || user == "":
		return nil, store.OpNotMade, fmt.Sprintf("%v, and NetBox's branch %s is owned by %s, not by the token's user, %s",
			err, strconv.Quote(name), cell(orDash(found.Owner)), cell(orDash(user)))
	}
	return &found, store.OpSucceeded, "found by its name, owned by the token's user"
}

// recordCreate completes a create's event, recording the branch made, if
// any, as TrueUp's.
func (a *app) recordCreate(ctx context.Context, db store.Store, start audit.Event, eventID int64, made *netbox.Branch, outcome, note, requestID string) error {
	details := map[string]any{"result": outcome}
	if requestID != "" {
		details["request_id"] = requestID
	}
	if outcome == store.OpSucceeded && note != "" {
		details["settled"] = note
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("the details of branch %s's create: %w", strconv.Quote(start.Object), err)
	}
	done := start
	done.Result, done.Completes, done.Details = audit.Succeeded, eventID, raw
	created := store.BranchCreated{Event: done}
	if made != nil {
		done.NetBoxBranch, done.NetBoxID = made.SchemaID, made.ID
		created.Branch = &store.RecordedBranch{
			NetBoxURL: start.NetBoxURL, SchemaID: made.SchemaID, ID: made.ID, Name: made.Name, State: store.BranchOpen, CreatedAt: time.Now(),
		}
	} else {
		done.Result = audit.Failed
		done.Error = outcome
		if note != "" {
			done.Error = outcome + ": " + note
		}
	}
	created.Event = done
	if err := db.CompleteBranchCreate(ctx, created); err != nil {
		return fmt.Errorf("record branch %s's create: %w", strconv.Quote(start.Object), err)
	}
	return nil
}

// waitReady reads branch b by its ID until it is ready, or failed, or
// anything but new or provisioning, or wait has passed: every second at
// first, then every 5 seconds. It returns the branch as NetBox last gave it,
// and an error if ctx ended or it couldn't be read.
func (a *app) waitReady(ctx context.Context, c *netbox.Client, b netbox.Branch, wait time.Duration) (netbox.Branch, error) {
	began := time.Now()
	for {
		switch b.Status {
		case netbox.BranchNew, netbox.BranchProvisioning:
		default:
			return b, nil
		}
		left := wait - time.Since(began)
		if left <= 0 {
			return b, nil
		}
		every := time.Second
		if time.Since(began) >= 10*time.Second {
			every = 5 * time.Second
		}
		if err := a.sleep(ctx, min(every, left)); err != nil {
			return b, err
		}
		now, err := c.Branch(ctx, b.ID)
		switch {
		case errors.Is(err, netbox.ErrBranchGone):
			return b, fmt.Errorf("someone deleted it: %w", err)
		case err != nil:
			return b, err
		}
		b = now
	}
}

// sleep waits d, or until ctx ends, returning its error then; tests stand
// a function of their own for it (settleSleep).
func (a *app) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if a.settleSleep != nil {
		return a.settleSleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func writeBranchCreatedText(w io.Writer, r branchCreatedJSON) error {
	var b strings.Builder
	if br := r.Branch; br != nil {
		fmt.Fprintf(&b, "Created branch %s (%s) in %s, owned by %s.\n", cell(br.Name), br.SchemaID, cell(r.URL), cell(orDash(derefString(br.Owner))))
		if r.Ready {
			fmt.Fprintf(&b, "It is ready: 'netbox-trueup-ai plan --branch %s' plans in it.\n", shellQuote(br.Name))
		} else {
			fmt.Fprintf(&b, "It is %s, not ready.\n", cell(br.Status))
		}
	}
	for _, warning := range r.Warnings {
		fmt.Fprintf(&b, "Warning: %s\n", cell(warning.Message))
	}
	return writeText(w, b.String())
}

// derefString is *s, or "" for nil.
func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
