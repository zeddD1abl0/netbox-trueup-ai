package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/apply"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/version"
)

const (
	// exitApplyNothing: apply wrote nothing: no such plan, one that can't
	// be applied, another apply of the NetBox running, or a plan stale
	// before any write.
	exitApplyNothing = 4
	// exitApplyStopped: apply stopped part way, or recovered the plan it
	// was given, whose apply was interrupted.
	exitApplyStopped = 5
)

// branchMerged and branchArchived are the statuses of a branch
// netbox-branching merged, whose changes main holds now: archived is merged
// and deprovisioned (Branch.archive and get_merged_changes in
// netbox_branching/models/branches.py).
const (
	branchMerged   = "merged"
	branchArchived = "archived"
)

func newApplyCommand(a *app) *cobra.Command {
	var (
		out     output
		recover bool
	)
	cmd := &cobra.Command{
		Use:   "apply PLAN | apply --recover",
		Short: "Apply a plan to NetBox, or recover an apply that was interrupted",
		Long: `Apply the plan given by its number, as "netbox-trueup-ai plan" and
"netbox-trueup-ai run show" print it, to its run's target: main, or its
branch, of the NetBox netbox.url names. It must be its run's ready plan, and
its run open. Applying a plan approves it, as the operating system user
running the command, whom every change it writes names in NetBox's
changelog, as "TrueUp plan 42 by alice".

One apply of a NetBox runs at a time. Before writing anything, it checks
that the plan still holds: the release that built it, NetBox's version, the
branch, the sources and files its definitions came from, and the links and
requests it acts for. Then it writes each operation in order, never
retrying, recording each write before it is sent and its result after,
until every one succeeds or one doesn't: NetBox refuses it, it can't be
sent, the object changed since the plan read it, or its outcome is
uncertain, which it settles by reading NetBox. What was written is recorded,
and the next plan picks up from there.

An interrupt stops it before its next write; a second one stops it at once,
leaving a write that may have been sent for recovery. An apply interrupted,
by a crash or a lost connection, is recovered by the next apply of the
NetBox, or by --recover, by reading NetBox, never by writing to it.

It is recorded in the audit log.

Exit codes:
  0  Every operation was applied; with --recover, every interrupted apply
     was recovered, or none was.
  1  The command failed, or was stopped.
  2  No plan was given, or --recover was given with one; the plan's run is
     of a branch while netbox.branching is off, or of main while
     netbox.protect_main is on.
  3  The configuration is invalid, or netbox.url isn't set.
  4  Nothing was written: no such plan, a plan that can't be applied, as one
     superseded or applied, or of another NetBox; another apply of the
     NetBox running; or a plan that no longer holds.
  5  The apply stopped part way, or the plan given had been interrupted and
     was recovered, short of applied: what was written is recorded; plan
     again.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var planID int64
			switch {
			case recover && len(args) > 0:
				return usageError{errors.New("--recover recovers every interrupted apply of the NetBox, and takes no plan")}
			case !recover && len(args) != 1:
				return usageError{errors.New("name the plan to apply by its number, as 'netbox-trueup-ai plan' and 'netbox-trueup-ai run show' print it")}
			case !recover:
				id, err := runArg("a plan", args[0])
				if err != nil {
					return err
				}
				planID = id
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			url, err := netboxURL(cfg)
			if err != nil {
				return err
			}
			ctx, stop, done := a.applySignals(cmd.Context())
			defer done()
			result, err := a.applyPlan(ctx, cfg, url, planID, stop)
			if err != nil {
				return err
			}
			if out == outputJSON {
				err = writeJSON(cmd.OutOrStdout(), result)
			} else {
				err = writeApplyText(cmd.OutOrStdout(), result)
			}
			if err != nil {
				return err
			}
			return result.outcome()
		},
	}
	addOutputFlag(cmd, &out)
	cmd.Flags().BoolVar(&recover, "recover", false, "recover every interrupted apply of the NetBox, by reading NetBox, and apply nothing")
	return cmd
}

// executeError is the error of an apply that ended without recording its
// end, err, with how far it had got, res: the plan is left applying, for
// recovery to end it.
func executeError(planID int64, res apply.Result, err error) error {
	how := ""
	switch {
	case res.State == store.PlanApplied:
		how = ", once every operation was applied"
	case res.State != "":
		how = fmt.Sprintf(", once it stopped at operation %d: %s", res.StoppedAt, res.StopError)
		if hint := protectionHint(res.Err); hint != "" {
			how += ". " + hint
		}
	}
	return fmt.Errorf("apply plan %d%s: %w; the plan is left applying, and 'netbox-trueup-ai apply --recover' ends it, reading NetBox to settle any write sent but not recorded", planID, how, err)
}

// afterApply reports a failure to release what applying held, the apply
// lock or the database, which ending the process releases anyway: as a
// warning with the result, once the apply has one, since what it did is
// recorded and its exit code says how it went; joined to the error
// otherwise.
func afterApply(result *applyResultJSON, err, releaseErr error) error {
	if err != nil {
		return errors.Join(err, releaseErr)
	}
	result.Warnings = append(result.Warnings, warningJSON{Message: releaseErr.Error()})
	return nil
}

// applySignals returns a context that an interrupt doesn't end, and a
// channel the first interrupt closes, which stops the apply before its next
// write; a second interrupt ends the context, stopping it at once. An
// interrupt the command heard before, which ended parent, is the first.
// done stops listening.
func (a *app) applySignals(parent context.Context) (ctx context.Context, stop <-chan struct{}, done func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	if a.stopApply != nil {
		return ctx, a.stopApply, cancel
	}
	stopped := make(chan struct{})
	sig := a.interrupts
	if sig == nil {
		sig = make(chan os.Signal, 2)
	}
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	// mu keeps done from stopping listening while the goroutine listens
	// again, which would leave sig listening.
	var mu sync.Mutex
	listening := true
	quit := make(chan struct{})
	go func() {
		select {
		case <-sig:
		case <-parent.Done():
			// The command's own handler heard the first interrupt,
			// perhaps before this one listened. os/signal hands an
			// interrupt to each handler in turn, so this one may yet be
			// handed the same interrupt, until Stop returns, after which
			// it is handed nothing more: stop listening, drop what it
			// was handed, and listen again for a second interrupt.
			mu.Lock()
			if listening {
				signal.Stop(sig)
				select {
				case <-sig:
				default:
				}
				signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
			}
			mu.Unlock()
		case <-quit:
			return
		}
		close(stopped)
		a.logger.Warn("stopping before the next write; interrupt again to stop at once, leaving a write that may have been sent for 'netbox-trueup-ai apply --recover' to settle")
		select {
		case <-sig:
			cancel()
		case <-quit:
		}
	}()
	return ctx, stopped, func() {
		mu.Lock()
		listening = false
		signal.Stop(sig)
		mu.Unlock()
		close(quit)
		cancel()
	}
}

// applyResultJSON is what apply gives. Its JSON fields are part of the CLI's
// public interface (ADR 0018).
type applyResultJSON struct {
	OK bool `json:"ok"`
	// Plan is the plan applied, as it is now, or null for --recover.
	Plan *applyPlanJSON `json:"plan"`
	// Approver is who applied it, and so approved it, as NetBox's changelog
	// names them.
	Approver string `json:"approver"`
	// Operations are the plan's, each with what became of it.
	Operations []applyOperationJSON `json:"operations"`
	// Stopped is why the apply stopped, or null if every operation was
	// applied.
	Stopped *applyStopJSON `json:"stopped"`
	// Recovered are the interrupted applies of the NetBox recovered first.
	Recovered []recoveredJSON `json:"recovered"`
	// Counts are the plan's operations by result, those not reached as
	// not_reached.
	Counts   map[string]int `json:"counts"`
	Warnings []warningJSON  `json:"warnings"`

	// url is the NetBox's, and objects what the plan's report says of its
	// objects, for text.
	url     string
	objects []planObjectJSON
	elapsed time.Duration
	// code is the exit code, and err what it says.
	code int
	err  error
}

// applyPlanJSON is a plan applied, or recovered: its run, its state now,
// its target and its change reference.
type applyPlanJSON struct {
	ID     int64         `json:"id"`
	Run    int64         `json:"run"`
	State  string        `json:"state"`
	Target runNetBoxJSON `json:"target"`
	Change *string       `json:"change"`
}

// applyOperationJSON is one of a plan's operations, and what became of it.
type applyOperationJSON struct {
	Seq        int64           `json:"seq"`
	Kind       string          `json:"kind"`
	ObjectType string          `json:"object_type"`
	Object     json.RawMessage `json:"object"`
	Path       string          `json:"path"`
	// NetBoxID is the object updated or linked, or the one a create made,
	// or null.
	NetBoxID *int64 `json:"netbox_id"`
	// Result is one of store's Op constants, or null if it wasn't reached.
	Result    *string `json:"result"`
	Error     *string `json:"error"`
	RequestID *string `json:"request_id"`
}

// recoveredJSON is an interrupted apply recovered: its plan, the writes it
// left started, each as reading NetBox settled it, and where it stopped.
type recoveredJSON struct {
	Plan       applyPlanJSON        `json:"plan"`
	Operations []applyOperationJSON `json:"operations"`
	Stopped    *applyStopJSON       `json:"stopped"`
}

// outcome is the error giving the exit code, or nil.
func (r applyResultJSON) outcome() error {
	if r.code == exitOK {
		return nil
	}
	return outcomeError{code: r.code, err: r.err}
}

func applyPlanOf(run store.Run, p store.Plan) applyPlanJSON {
	return applyPlanJSON{ID: p.ID, Run: run.ID, State: p.State, Target: runJSONOf(run).NetBox, Change: optional(p.ChangeRef)}
}

func applyOperationOf(op store.PlanOperation) applyOperationJSON {
	j := applyOperationJSON{
		Seq: op.Seq, Kind: op.Kind, ObjectType: op.ObjectType, Object: json.RawMessage(op.Object), Path: op.Path,
		NetBoxID: optionalID(op.NetBoxID), Result: optional(op.Result), Error: optional(op.Error), RequestID: optional(op.RequestID),
	}
	if op.WrittenID != 0 {
		j.NetBoxID = &op.WrittenID
	}
	return j
}

// nothingWritten is apply's outcome when it wrote nothing.
func nothingWritten(format string, args ...any) error {
	return outcomeError{code: exitApplyNothing, err: fmt.Errorf(format, args...)}
}

// applyPlan applies plan planID, or with planID 0 only recovers the
// NetBox's interrupted applies.
func (a *app) applyPlan(ctx context.Context, cfg *config.Config, url string, planID int64, stop <-chan struct{}) (result applyResultJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return applyResultJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = afterApply(&result, err, closeErr)
		}
	}()
	by, err := a.by(ctx)
	if err != nil {
		return applyResultJSON{}, err
	}
	result = applyResultJSON{
		Approver: apply.Approver(by), Operations: []applyOperationJSON{}, Recovered: []recoveredJSON{},
		Counts: map[string]int{}, Warnings: []warningJSON{}, url: url,
	}
	var run store.Run
	if planID != 0 {
		// What can be told from the database alone, before NetBox is read.
		if run, err = a.applicablePlan(ctx, cfg, db, url, planID); err != nil {
			return applyResultJSON{}, err
		}
	}
	// Recovery alone only reads.
	c, err := connectNetBoxTo(ctx, cfg, a.logger, planID != 0)
	if err != nil {
		return applyResultJSON{}, err
	}
	lock, err := db.LockApply(ctx, url)
	if errors.Is(err, store.ErrApplyLocked) {
		return applyResultJSON{}, nothingWritten("%w: %s", err, whoApplies(ctx, db, url))
	}
	if err != nil {
		return applyResultJSON{}, err
	}
	defer func() {
		if unlockErr := lock.Unlock(); unlockErr != nil {
			err = afterApply(&result, err, fmt.Errorf("release the apply lock: %w", unlockErr))
		}
	}()
	env := applyEnv{
		db: db, nb: c, branching: cfg.Settings.NetBox.Branching, lock: lock, by: by, specs: dcim.Specs(), logger: a.logger,
		timeout: cfg.Settings.NetBox.Timeout, sleep: a.settleSleep,
	}
	recovered, err := env.recoverAll(ctx, url)
	result.Recovered = recovered
	if err != nil {
		return applyResultJSON{}, err
	}
	// What became of the branches TrueUp follows, once no apply of the
	// NetBox is left interrupted, and before the plan begins (ADR 0042).
	followed, err := a.followBranches(ctx, cfg, db, c, &by)
	if err != nil {
		return applyResultJSON{}, err
	}
	if planID == 0 {
		result.OK = true
		return result, nil
	}
	for _, r := range recovered {
		if r.Plan.ID != planID {
			continue
		}
		// The plan given was itself interrupted: recovered, it can't be
		// applied again. It is applied if every write was made and
		// recorded, and only its end wasn't.
		if err := env.fill(ctx, &result, planID); err != nil {
			return applyResultJSON{}, err
		}
		if r.Plan.State == store.PlanApplied {
			result.OK = true
		} else {
			result.code, result.err = exitApplyStopped, fmt.Errorf("plan %d's apply was interrupted, and is recovered: plan again", planID)
		}
		return result, nil
	}
	if err := endedByFollowing(followed, planID, run.ID); err != nil {
		return applyResultJSON{}, err
	}
	started, nb, err := env.begin(ctx, cfg, url, run, planID, stop)
	if err != nil {
		return applyResultJSON{}, err
	}
	applier := env.applier(nb, started.Run, stop)
	began := time.Now()
	res, err := applier.Execute(ctx, started)
	result.elapsed = time.Since(began)
	if err != nil {
		return applyResultJSON{}, executeError(planID, res, err)
	}
	if err := env.fill(ctx, &result, planID); err != nil {
		return applyResultJSON{}, err
	}
	switch {
	case res.State == store.PlanApplied:
		result.OK = true
	case res.StopReason == store.StopStopped:
		result.code, result.err = exitFailure, fmt.Errorf("plan %d was stopped, as asked, before operation %d", planID, res.StoppedAt)
	default:
		result.code, result.err = exitApplyStopped, fmt.Errorf("plan %d stopped at operation %d: %s", planID, res.StoppedAt, res.StopError)
		if hint := protectionHint(res.Err); hint != "" {
			result.Warnings = append(result.Warnings, warningJSON{Message: hint})
			result.err = fmt.Errorf("%w. %s", result.err, hint)
		}
	}
	return result, nil
}

// applicablePlan returns the run of plan planID, if the database says the
// plan can be applied by these settings: of the NetBox url, ready in its
// open run, or applying, for recovery to complete, and built by this
// release.
func (a *app) applicablePlan(ctx context.Context, cfg *config.Config, db store.Store, url string, planID int64) (store.Run, error) {
	p, err := db.Plan(ctx, planID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Run{}, nothingWritten("plan %d isn't recorded", planID)
	}
	if err != nil {
		return store.Run{}, err
	}
	run, err := runOf(ctx, db, p)
	if err != nil {
		return store.Run{}, err
	}
	nb := cfg.Settings.NetBox
	switch {
	case run.NetBoxURL != url:
		return store.Run{}, nothingWritten("plan %d is of NetBox %s, not %s, which netbox.url names", planID, cell(run.NetBoxURL), cell(url))
	case p.State == store.PlanApplying:
		// Recovered first.
		return run, nil
	case p.State != store.PlanReady:
		return store.Run{}, nothingWritten("plan %d is %s, and can't be applied%s", planID, p.State, supersededBy(run, p))
	case run.State != store.RunOpen:
		return store.Run{}, nothingWritten("plan %d's run, %d, is %s", planID, run.ID, run.State)
	case run.BranchSchemaID != "" && !nb.Branching:
		return store.Run{}, usageError{fmt.Errorf("plan %d is of branch %s, and netbox.branching is off: turn it on to apply it", planID, cell(run.BranchName))}
	case run.BranchSchemaID == "" && nb.Branching && nb.ProtectMain:
		return store.Run{}, usageError{fmt.Errorf("plan %d is of main, which netbox.protect_main protects: finish or abandon its run, and plan in a branch", planID)}
	case p.Release != version.String():
		return store.Run{}, nothingWritten("plan %d no longer holds: release %s built it, and this is %s; plan again", planID, cell(p.Release), version.String())
	}
	return run, nil
}

// supersededBy names, for a plan superseded, its run's latest plan.
func supersededBy(run store.Run, p store.Plan) string {
	if p.State != store.PlanSuperseded || len(run.Plans) == 0 {
		return ""
	}
	if last := run.Plans[len(run.Plans)-1]; last.ID > p.ID {
		return fmt.Sprintf(": its run's latest plan is %d", last.ID)
	}
	return ""
}

// runOf returns a plan's run.
func runOf(ctx context.Context, db store.Store, p store.Plan) (store.Run, error) {
	runs, err := db.Runs(ctx)
	if err != nil {
		return store.Run{}, err
	}
	for _, r := range runs {
		if r.ID == p.RunID {
			return r, nil
		}
	}
	return store.Run{}, fmt.Errorf("plan %d's run, %d, isn't recorded; please report it", p.ID, p.RunID)
}

// whoApplies says which plan of a NetBox is being applied, by whom, from
// which host, and since when, as far as the database says.
func whoApplies(ctx context.Context, db store.Store, url string) string {
	runs, err := db.Runs(ctx)
	if err != nil {
		return "who applies what can't be read: " + err.Error()
	}
	for _, r := range runs {
		if r.NetBoxURL != url {
			continue
		}
		for _, s := range r.Plans {
			if s.State != store.PlanApplying {
				continue
			}
			text := fmt.Sprintf("plan %d of run %d (%s)", s.ID, r.ID, runTargetText(r.NetBoxURL, runJSONOf(r).NetBox.Branch.ref()))
			p, err := db.Plan(ctx, s.ID)
			if err != nil || p.Apply.EventID == 0 {
				return text + " is being applied, or its apply is being recovered"
			}
			page, err := db.Events(ctx, audit.Filter{PlanID: s.ID, Actions: []audit.Action{audit.PlanApplied}})
			if err != nil {
				return text + " is being applied, or its apply is being recovered"
			}
			for _, e := range page.Events {
				if e.ID == p.Apply.EventID {
					return fmt.Sprintf("%s is being applied by %s on %s since %s, or its apply is being recovered",
						text, cell(whoActed(e.Actor)), cell(e.Actor.Host), e.OccurredAt.UTC().Format(time.RFC3339))
				}
			}
			return text + " is being applied, or its apply is being recovered"
		}
	}
	return "an interrupted apply is being recovered, or an apply is starting"
}

// applyEnv is what an apply, or a recovery, works with.
type applyEnv struct {
	db store.Store
	nb *netbox.Client
	// branching is netbox.branching.
	branching bool
	lock      store.ApplyLock
	by        audit.By
	specs     []*model.Spec
	logger    *slog.Logger
	// timeout is netbox.timeout, which recovery waits out.
	timeout time.Duration
	// sleep, if set, waits before settling, in place of a timer.
	sleep func(ctx context.Context, d time.Duration) error
}

// recoverAll recovers every interrupted apply of the NetBox url: one at
// most, since an apply begins only while none of the NetBox's is applying.
func (e applyEnv) recoverAll(ctx context.Context, url string) ([]recoveredJSON, error) {
	runs, err := e.db.Runs(ctx)
	if err != nil {
		return nil, err
	}
	out := []recoveredJSON{}
	for _, run := range runs {
		if run.NetBoxURL != url {
			continue
		}
		for _, s := range run.Plans {
			if s.State != store.PlanApplying {
				continue
			}
			r, err := e.recoverPlan(ctx, run, s.ID)
			if err != nil {
				return out, fmt.Errorf("recover plan %d, whose apply was interrupted: %w", s.ID, err)
			}
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b recoveredJSON) int { return int(a.Plan.ID - b.Plan.ID) })
	return out, nil
}

// recoverPlan recovers one interrupted apply.
func (e applyEnv) recoverPlan(ctx context.Context, run store.Run, planID int64) (recoveredJSON, error) {
	p, err := e.db.Plan(ctx, planID)
	if err != nil {
		return recoveredJSON{}, err
	}
	var started []int64
	for _, op := range p.Operations {
		if op.Result == store.OpStarted {
			started = append(started, op.Seq)
		}
	}
	nb, gone := e.nb, false
	if run.BranchSchemaID != "" {
		if !e.branching {
			return recoveredJSON{}, usageError{fmt.Errorf("plan %d is of branch %s, and netbox.branching is off: turn it on to recover it", planID, cell(run.BranchName))}
		}
		b, err := findBranchBySchema(ctx, e.nb, run.BranchSchemaID)
		switch {
		case errors.Is(err, netbox.ErrNoBranch):
			// Main holds what the branch wrote only if it was merged before
			// it was deleted, which reading main can't confirm.
			gone = true
		case err != nil:
			return recoveredJSON{}, err
		case b.Status == branchMerged || b.Status == branchArchived:
			// Main holds what the branch held.
		case !b.Ready():
			return recoveredJSON{}, fmt.Errorf("branch %s is %s: recover it once the branch is ready again, merged or deleted", cell(b.Name), cell(b.Status))
		default:
			if nb, err = e.nb.InBranch(ctx, b); err != nil {
				return recoveredJSON{}, fmt.Errorf("read through branch %s: %w", cell(b.Name), err)
			}
		}
	}
	e.logger.Warn("recovering an apply that was interrupted, by reading NetBox", "plan", planID, "writes", len(started))
	res, err := e.applier(nb, run, nil).Recover(ctx, run, p, gone)
	if err != nil {
		return recoveredJSON{}, err
	}
	if p, err = e.db.Plan(ctx, planID); err != nil {
		return recoveredJSON{}, err
	}
	r := recoveredJSON{Plan: applyPlanOf(run, p), Operations: []applyOperationJSON{}}
	for _, op := range p.Operations {
		if slices.Contains(started, op.Seq) {
			r.Operations = append(r.Operations, applyOperationOf(op))
		}
	}
	if res.StopReason != "" {
		r.Stopped = &applyStopJSON{At: optionalID(res.StoppedAt), Reason: res.StopReason, Error: res.StopError}
	}
	return r, nil
}

// begin starts applying a plan, once NetBox's version and the target are as
// the plan read them, and the database says the plan still holds, and
// returns the client in the plan's target. Everything that reads NetBox
// comes first, so that nothing fails between marking the plan applying and
// writing.
func (e applyEnv) begin(ctx context.Context, cfg *config.Config, url string, run store.Run, planID int64, stop <-chan struct{}) (store.ApplyStarted, *netbox.Client, error) {
	p, err := e.db.Plan(ctx, planID)
	if err != nil {
		return store.ApplyStarted{}, nil, err
	}
	if v := e.nb.Info().Version; p.NetBoxVersion != v {
		return store.ApplyStarted{}, nil, nothingWritten("plan %d no longer holds: it read NetBox %s, which is %s now; plan again", planID, cell(p.NetBoxVersion), cell(v))
	}
	nb := e.nb
	if run.BranchSchemaID != "" {
		// Read now, not from the list following read, which a merge
		// started since could have left behind.
		b, err := runBranchNow(ctx, e.nb, run)
		switch {
		case errors.Is(err, netbox.ErrNoBranch):
			return store.ApplyStarted{}, nil, nothingWritten("plan %d no longer holds: NetBox has no branch %s now", planID, cell(run.BranchName))
		case err != nil:
			return store.ApplyStarted{}, nil, err
		case !b.Ready():
			return store.ApplyStarted{}, nil, nothingWritten("plan %d can't be applied now: branch %s is %s, not ready", planID, cell(b.Name), cell(b.Status))
		}
		if nb, err = e.nb.InBranch(ctx, b); err != nil {
			return store.ApplyStarted{}, nil, fmt.Errorf("write through branch %s: %w", cell(b.Name), err)
		}
		// Read what the branch holds now, not as the first write is sent,
		// once it is recorded as started: recovery waits for the write
		// itself from then.
		err = nb.CheckBranched(ctx, writtenTypes(p, e.specs))
		switch {
		case errors.Is(err, netbox.ErrNotBranched):
			return store.ApplyStarted{}, nil, nothingWritten("plan %d can't be applied in branch %s: %w", planID, cell(b.Name), err)
		case err != nil:
			return store.ApplyStarted{}, nil, fmt.Errorf("write through branch %s: %w", cell(b.Name), err)
		}
	}
	configured := map[string]bool{}
	for _, s := range cfg.Settings.Sources {
		configured[s.Name] = true
	}
	// The target as the plan read it, without what TrueUp records of its
	// branch now.
	target := struct {
		URL    string         `json:"url"`
		Branch *branchRefJSON `json:"branch"`
	}{run.NetBoxURL, runJSONOf(run).NetBox.Branch.ref()}
	details, err := json.Marshal(map[string]any{"target": target, "operations": len(p.Operations)})
	if err != nil {
		return store.ApplyStarted{}, nil, fmt.Errorf("the details of plan %d's apply: %w", planID, err)
	}
	select {
	case <-stop:
		return store.ApplyStarted{}, nil, fmt.Errorf("plan %d wasn't applied: stopped, as asked, before anything was written", planID)
	default:
	}
	started, err := e.db.BeginApply(ctx, store.ApplyStart{
		PlanID: planID, NetBoxURL: url,
		Verify: func(st store.ApplyState) error { return apply.Verify(st, func(s string) bool { return configured[s] }) },
		Event: audit.Event{
			By: e.by, Action: audit.PlanApplied, Result: audit.Started, NetBoxURL: url, NetBoxBranch: run.BranchSchemaID,
			RunID: run.ID, PlanID: planID, ChangeRef: p.ChangeRef, Details: details,
		},
	})
	var stale *apply.StaleError
	switch {
	case errors.As(err, &stale):
		return store.ApplyStarted{}, nil, outcomeError{code: exitApplyNothing, err: err}
	case errors.Is(err, store.ErrNotReady), errors.Is(err, store.ErrApplying):
		return store.ApplyStarted{}, nil, nothingWritten("%w", err)
	case err != nil:
		return store.ApplyStarted{}, nil, err
	}
	return started, nb, nil
}

// endedByFollowing fails, writing nothing, if following ended run runID,
// plan planID's, since its branch was merged, archived or deleted.
func endedByFollowing(followed branchesFollowed, planID, runID int64) error {
	for _, ch := range followed.Changes {
		r := ch.Followed.Run
		if r == nil || r.ID != runID {
			continue
		}
		how := ch.Followed.Branch.State
		switch {
		case ch.Followed.Event == audit.BranchMerged:
			how = store.BranchMerged
		case how == "":
			how = "merged or deleted"
		}
		return nothingWritten("plan %d can't be applied: its run, %d, was %s, since branch %s was %s in NetBox", planID, runID, r.State, cell(ch.Name), how)
	}
	return nil
}

// writtenTypes are the object types p's creates and updates write, each
// once. A type this release doesn't write is left out: the executor refuses
// its operation before sending anything.
func writtenTypes(p store.Plan, specs []*model.Spec) []netbox.ObjectType {
	types := apply.TypesOf(specs)
	seen := map[string]bool{}
	var out []netbox.ObjectType
	for _, op := range p.Operations {
		t, ok := types[op.ObjectType]
		if op.Kind == "link" || !ok || seen[t.Name] {
			continue
		}
		seen[t.Name] = true
		out = append(out, t)
	}
	return out
}

// applier applies to nb, a client in run's target, as e's person.
func (e applyEnv) applier(nb *netbox.Client, run store.Run, stop <-chan struct{}) *apply.Applier {
	a := &apply.Applier{
		Store: e.db, NetBox: nb, Specs: e.specs, Types: apply.TypesOf(e.specs), By: e.by, Lock: e.lock, Stop: stop, Timeout: e.timeout, Sleep: e.sleep,
		Name:     func(op store.PlanOperation) string { return operationName(e.specs, op) },
		Progress: progressLogger(e.logger),
	}
	if run.BranchSchemaID != "" {
		a.Main = e.nb
	}
	return a
}

// fill fills a result with its plan as it is now.
func (e applyEnv) fill(ctx context.Context, result *applyResultJSON, planID int64) error {
	p, err := e.db.Plan(ctx, planID)
	if err != nil {
		return err
	}
	run, err := runOf(ctx, e.db, p)
	if err != nil {
		return err
	}
	pj := applyPlanOf(run, p)
	result.Plan = &pj
	for _, op := range p.Operations {
		result.Operations = append(result.Operations, applyOperationOf(op))
		if op.Result == "" {
			result.Counts["not_reached"]++
		} else {
			result.Counts[op.Result]++
		}
	}
	if a := planApplyOf(p); a != nil {
		result.Stopped = a.Stopped
	}
	var report planReportJSON
	if err := json.Unmarshal(p.Report, &report); err != nil {
		return fmt.Errorf("read plan %d's report: %w", planID, err)
	}
	result.objects = report.Objects
	return nil
}

// progressLogger logs each operation's result, and every few seconds how
// far the apply has reached.
func progressLogger(logger *slog.Logger) func(apply.Progress) {
	last := time.Now()
	return func(p apply.Progress) {
		logger.Debug("operation", "seq", p.Operation.Seq, "kind", p.Operation.Kind, "type", p.Operation.ObjectType,
			"object", p.Name, "path", p.Operation.Path, "result", p.Result, "written_id", p.WrittenID)
		if time.Since(last) >= 5*time.Second {
			last = time.Now()
			logger.Info("applying", "reached", p.Reached, "of", p.Of)
		}
	}
}

// operationName names an operation's object for people, as the audit log
// does, such as Dell / PowerEdge R640: a template's, its parent's.
func operationName(specs []*model.Spec, op store.PlanOperation) string {
	typ := op.ObjectType
	if op.Path != "" {
		typ = parentType(specs, op.ObjectType)
	}
	s := model.SpecOf(specs, typ)
	if s == nil {
		return ""
	}
	identity, err := s.UnmarshalFields(specs, []byte(op.Object))
	if err != nil {
		return ""
	}
	return auditName(typ, identity)
}

// parentType is the type whose objects hold templates of type t, or t if
// none does.
func parentType(specs []*model.Spec, t string) string {
	for _, s := range specs {
		for _, c := range s.Children {
			if c.Type == t {
				return s.Type
			}
		}
	}
	return t
}

// runBranchNow reads a run's branch as NetBox has it now: by its ID, or by
// its schema ID, which never changes, if NetBox hasn't got the ID or it
// names another branch, failing with netbox.ErrNoBranch if NetBox has
// neither.
func runBranchNow(ctx context.Context, c *netbox.Client, run store.Run) (netbox.Branch, error) {
	if run.BranchID > 0 {
		b, err := c.Branch(ctx, run.BranchID)
		switch {
		case err == nil && b.SchemaID == run.BranchSchemaID:
			return b, nil
		case err != nil && !errors.Is(err, netbox.ErrBranchGone):
			return netbox.Branch{}, fmt.Errorf("read branch #%d: %w", run.BranchID, err)
		}
	}
	return findBranchBySchema(ctx, c, run.BranchSchemaID)
}

// findBranchBySchema finds a branch by its schema ID, which never changes,
// or fails with netbox.ErrNoBranch.
func findBranchBySchema(ctx context.Context, c *netbox.Client, schemaID string) (netbox.Branch, error) {
	branches, err := c.Branches(ctx)
	if err != nil {
		return netbox.Branch{}, fmt.Errorf("list NetBox's branches: %w", err)
	}
	for _, b := range branches {
		if b.SchemaID == schemaID {
			return b, nil
		}
	}
	return netbox.Branch{}, fmt.Errorf("%w: none has schema ID %s", netbox.ErrNoBranch, strconv.Quote(schemaID))
}

// protectionHint says, for a write to main that NetBox refused as a request
// rather than for one of the object's values, that main may be protected:
// netbox-changes' protect_main refuses every write to main, with a 400 whose
// detail says so, or a 403. TrueUp doesn't read NetBox's messages, which can
// be translated.
func protectionHint(err error) string {
	we, ok := errors.AsType[*netbox.WriteError](err)
	if !ok || we.Outcome != netbox.Refused || we.Branch != nil {
		return ""
	}
	if we.StatusCode != http.StatusBadRequest && we.StatusCode != http.StatusForbidden {
		return ""
	}
	for _, o := range we.Objects {
		for _, f := range o.Errors {
			if f.Field != "" {
				return ""
			}
		}
	}
	return "Main may be protected, as NetBox Changes' protect_main protects it, so that every change goes through a branch. " +
		"To write through branches, turn on netbox.branching and plan with --branch ('netbox-trueup-ai netbox branches' lists them); " +
		"netbox.protect_main, on by default, then keeps runs off main. " +
		"If main isn't protected, 'netbox-trueup-ai netbox check' shows what the token may write."
}
