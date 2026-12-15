package netboxtest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// branchHeader names the branch a request works in, by its schema ID.
const branchHeader = "X-NetBox-Branch"

// branchesPath is netbox-branching's list of branches.
const branchesPath = "/api/plugins/branching/branches/"

// schemaID is what netbox-branching makes a branch's schema ID of: eight
// lower case letters and digits (Branch._generate_schema_id in
// netbox_branching/models/branches.py, 1.2.4). It goes in a header, so
// netboxtest checks NetBox's answer before sending it.
var schemaID = regexp.MustCompile(`^[a-z0-9]{8}$`)

func isSchemaID(s string) bool { return schemaID.MatchString(s) }

// branchPoll is how often CreateBranch reads a new branch's status. A branch
// of a test NetBox is ready in a second or two.
const branchPoll = 250 * time.Millisecond

// branchWait is how long CreateBranch waits for a branch to be ready, at most,
// so that a provision that never ends fails the test that asked for it, with
// its job's state, rather than every test in the binary at go test's timeout.
const branchWait = 2 * time.Minute

// mainOnlyPaths are API paths that netbox-branching always serves from main,
// whatever branch a request names: /api/status/ (EXEMPT_PATHS in
// netbox_branching/constants.py, 1.2.4); the objects of the models it exempts
// (EXEMPT_MODELS there): core's, its own, and extras' custom fields, custom
// links, event rules, export templates, notification groups, saved filters and
// webhooks; and those of models that aren't change-logged (supports_branching
// in utilities.py): users, tokens and permissions, and extras' bookmarks,
// notifications, subscriptions, scripts and dashboard, in NetBox 4.7.2. BranchClient
// refuses them, rather than write in main what a test meant for a branch.
// /api/plugins/branching/branchable-models/ lists every model a branch holds.
var mainOnlyPaths = []string{
	"/api/status/",
	"/api/users/",
	"/api/core/",
	"/api/plugins/branching/",
	"/api/extras/custom-fields/",
	"/api/extras/custom-field-choice-sets/",
	"/api/extras/custom-links/",
	"/api/extras/event-rules/",
	"/api/extras/export-templates/",
	"/api/extras/notification-groups/",
	"/api/extras/saved-filters/",
	"/api/extras/webhooks/",
	"/api/extras/bookmarks/",
	"/api/extras/notifications/",
	"/api/extras/subscriptions/",
	"/api/extras/scripts/",
	"/api/extras/dashboard/",
}

// Branch is a branch of this NetBox, from netbox-branching.
type Branch struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	// SchemaID identifies the branch in the X-NetBox-Branch header.
	SchemaID string `json:"schema_id"`
}

// branchState is the part of netbox-branching's answer about a branch that
// CreateBranch reads.
type branchState struct {
	Branch
	Status struct {
		Value string `json:"value"`
	} `json:"status"`
}

// CreateBranch creates a branch of this NetBox with netbox-branching, as a
// test needs one to work in, and returns once the branch is ready. NetBox's
// worker provisions it, copying main, in a background job. CreateBranch fails
// if the branch's provisioning fails, with the job's error; if the worker
// stops, with the end of its log; or when ctx ends.
//
// It works only in the Branching profile. TrueUp's own client finds and uses
// branches through internal/netbox.
func (nb *NetBox) CreateBranch(ctx context.Context, name, description string) (Branch, error) {
	return nb.createBranch(ctx, name, description, nb.checkWorker)
}

// createBranch creates a branch, checking with alive that the worker, which
// provisions it, runs: first, so that a stopped worker leaves no branch that
// nothing will provision, and then while it waits.
func (nb *NetBox) createBranch(ctx context.Context, name, description string, alive func(context.Context) error) (Branch, error) {
	if nb.Profile != Branching {
		return Branch{}, fmt.Errorf("create branch %q: this NetBox runs the %s profile, which has no netbox-branching; run the tests with %s=%s", name, nb.Profile, ProfileVariable, Branching)
	}
	if err := alive(ctx); err != nil {
		return Branch{}, fmt.Errorf("create branch %q: %w", name, err)
	}
	var b branchState
	if err := nb.Post(ctx, branchesPath, map[string]string{"name": name, "description": description}, &b); err != nil {
		// Without NetBox's answer, it may have made the branch anyway.
		var ae *answerError
		if !errors.As(err, &ae) {
			return Branch{}, fmt.Errorf("create branch %q: %w; NetBox may have made it anyway", name, err)
		}
		return Branch{}, fmt.Errorf("create branch %q: %w", name, err)
	}
	// From here on the branch exists, and stays in this disposable NetBox if
	// CreateBranch fails: deleting it while its job may still run would race
	// the worker.
	if b.ID <= 0 || !isSchemaID(b.SchemaID) {
		return Branch{}, fmt.Errorf("create branch %q: NetBox made it, but its answer has no usable ID and schema ID", name)
	}
	if err := nb.waitForBranch(ctx, b, alive, branchWait); err != nil {
		return Branch{}, fmt.Errorf("create branch %q (ID %d, left in NetBox): %w", name, b.ID, err)
	}
	return b.Branch, nil
}

// waitForBranch waits until a new branch is ready, for limit at most,
// checking with alive before each look that the worker, which provisions it,
// still runs.
func (nb *NetBox) waitForBranch(ctx context.Context, b branchState, alive func(context.Context) error, limit time.Duration) error {
	waitCtx, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("it wasn't ready within %v", limit))
	defer cancel()
	tick := time.NewTicker(branchPoll)
	defer tick.Stop()
	path := branchesPath + strconv.Itoa(b.ID) + "/"
	status := b.Status.Value
	// A look that gets no answer, or a 5xx one, may be a passing fault, so the
	// wait looks again; the last failure explains a wait that runs out. A 4xx
	// answer won't change, so the wait stops at it.
	var lastErr error
	// still reports a branch the wait ran out on, with what NetBox's job for
	// it says, asked with a context of its own, since waitCtx has ended.
	still := func() error {
		reportCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		why := context.Cause(waitCtx)
		if lastErr != nil {
			why = fmt.Errorf("%w; the last look failed: %w", why, lastErr)
		}
		return fmt.Errorf("the branch is still %s: %w%s", status, why, nb.branchJobReport(reportCtx, b.ID))
	}
	for {
		// Without a worker, the branch would wait for ever.
		if err := alive(waitCtx); err != nil {
			// The check fails too once the wait ends, which isn't the worker's fault.
			if waitCtx.Err() != nil {
				return still()
			}
			return err
		}
		var st branchState
		switch err := nb.Get(waitCtx, path, nil, &st); {
		case err != nil:
			// A look the wait's own end cut short says nothing about NetBox.
			if waitCtx.Err() == nil {
				if !mayPass(err) {
					return err
				}
				lastErr = err
			}
		default:
			lastErr = nil
			switch status = st.Status.Value; status {
			case "ready":
				return nil
			case "new", "provisioning":
			case "":
				return errors.New("NetBox's answer about the branch has no status")
			case "failed":
				return fmt.Errorf("provisioning the branch failed%s", nb.branchJobReport(ctx, b.ID))
			default:
				return fmt.Errorf("the branch is %q, not provisioning or ready", status)
			}
		}
		select {
		case <-waitCtx.Done():
			return still()
		case <-tick.C:
		}
	}
}

// checkWorker fails if NetBox's worker has stopped, with its last health
// checks and the end of its log.
func (nb *NetBox) checkWorker(ctx context.Context) error {
	worker := nb.container(workerService)
	if worker == nil {
		return fmt.Errorf("this NetBox has no %s service to run branch jobs", workerService)
	}
	info, err := worker.Inspect(ctx)
	if err != nil {
		return fmt.Errorf("inspect NetBox's worker: %w", err)
	}
	if info.State == nil || !info.State.Running {
		return fmt.Errorf("NetBox's worker, which provisions branches, has stopped%s", diagnose(ctx, worker))
	}
	return nil
}

// branchJobReport returns what NetBox recorded about a branch's latest job,
// such as the error that made provisioning fail, to append to an error. It
// reports why it can't instead.
func (nb *NetBox) branchJobReport(ctx context.Context, branchID int) string {
	var jobs struct {
		Results []struct {
			Name   string `json:"name"`
			Status struct {
				Value string `json:"value"`
			} `json:"status"`
			Error string `json:"error"`
		} `json:"results"`
	}
	query := url.Values{
		"object_type": {"netbox_branching.branch"},
		"object_id":   {strconv.Itoa(branchID)},
		"ordering":    {"-created"},
		"limit":       {"1"},
	}
	if err := nb.Get(ctx, "/api/core/jobs/", query, &jobs); err != nil {
		return fmt.Sprintf("\n(its job can't be read: %v)", err)
	}
	if len(jobs.Results) == 0 {
		return "\n(NetBox has no job for it)"
	}
	j := jobs.Results[0]
	return fmt.Sprintf("\nIts job %q is %q, with the error %q.", j.Name, j.Status.Value, j.Error)
}

// BranchClient sends requests to one branch of a NetBox. Its methods work as
// NetBox's own Post, Patch, Delete and Get do, with the X-NetBox-Branch header,
// so that what they change and read is the branch's, not main's. netbox-branching
// branches only some models: the client refuses the API paths it always serves
// from main, but some of extras' models, such as custom fields and webhooks,
// are main's even through it.
type BranchClient struct {
	nb     *NetBox
	branch string
}

// InBranch returns a client for branch b of this NetBox, such as one
// CreateBranch made.
func (nb *NetBox) InBranch(b Branch) *BranchClient {
	return &BranchClient{nb: nb, branch: b.SchemaID}
}

// Post creates objects in the branch, as NetBox's Post does in main.
func (c *BranchClient) Post(ctx context.Context, path string, body, out any) error {
	return c.request(ctx, http.MethodPost, path, nil, body, out, http.StatusCreated)
}

// Patch changes an object in the branch, as NetBox's Patch does in main.
func (c *BranchClient) Patch(ctx context.Context, path string, body, out any) error {
	return c.request(ctx, http.MethodPatch, path, nil, body, out, http.StatusOK)
}

// Delete deletes an object from the branch, as NetBox's Delete does in main.
func (c *BranchClient) Delete(ctx context.Context, path string) error {
	return c.request(ctx, http.MethodDelete, path, nil, nil, nil, http.StatusNoContent)
}

// Get reads from the branch, as NetBox's Get does from main.
func (c *BranchClient) Get(ctx context.Context, path string, query url.Values, out any) error {
	return c.request(ctx, http.MethodGet, path, query, nil, out, http.StatusOK)
}

// request sends a request in the client's branch. A client without one,
// such as one made from a zero Branch, refuses, since an empty branch would
// send the request to main.
func (c *BranchClient) request(ctx context.Context, method, path string, query url.Values, body, out any, want int) error {
	if c.branch == "" {
		return fmt.Errorf("%s %s: no branch to send it in; make the client with InBranch, from a Branch that CreateBranch returned", method, path)
	}
	for _, p := range mainOnlyPaths {
		if strings.HasPrefix(path, p) {
			return fmt.Errorf("%s %s: netbox-branching serves %s from main, whatever the branch; use NetBox's own methods", method, path, p)
		}
	}
	return c.nb.request(ctx, c.branch, method, path, query, body, out, want)
}

// jobState is the part of NetBox's answer about a background job that
// MergeBranch and RevertBranch read.
type jobState struct {
	ID     int `json:"id"`
	Status struct {
		Value string `json:"value"`
	} `json:"status"`
	Error string `json:"error"`
}

// MergeBranch merges branch b into main, as a person would in NetBox, with
// the superuser's token, and returns once NetBox's worker has merged it.
// TrueUp never merges a branch (ADR 0033): tests merge one to see what TrueUp
// does about it. MergeBranch fails if the merge's job fails, with its error,
// or if the branch isn't merged once it ends.
func (nb *NetBox) MergeBranch(ctx context.Context, b Branch) error {
	return nb.branchJob(ctx, b, "merge", "merged", nb.checkWorker)
}

// RevertBranch reverts the merge of branch b, as a person would in NetBox,
// and returns once NetBox's worker has reverted it, leaving the branch ready.
func (nb *NetBox) RevertBranch(ctx context.Context, b Branch) error {
	return nb.branchJob(ctx, b, "revert", "ready", nb.checkWorker)
}

// ArchiveBranch archives branch b, which must be merged, as a person would in
// NetBox: NetBox drops its schema and keeps its record.
func (nb *NetBox) ArchiveBranch(ctx context.Context, b Branch) error {
	if err := nb.checkBranch(b); err != nil {
		return fmt.Errorf("archive branch %q: %w", b.Name, err)
	}
	var st branchState
	if err := nb.request(ctx, "", http.MethodPost, branchesPath+strconv.Itoa(b.ID)+"/archive/", nil, nil, &st, http.StatusOK); err != nil {
		return fmt.Errorf("archive branch %q: %w", b.Name, err)
	}
	if st.Status.Value != "archived" {
		return fmt.Errorf("archive branch %q: NetBox answered that it is %q, not archived", b.Name, st.Status.Value)
	}
	return nil
}

// DeleteBranch deletes branch b, as a person would in NetBox: NetBox drops
// its schema and its record, whatever its status.
func (nb *NetBox) DeleteBranch(ctx context.Context, b Branch) error {
	if err := nb.checkBranch(b); err != nil {
		return fmt.Errorf("delete branch %q: %w", b.Name, err)
	}
	if err := nb.Delete(ctx, branchesPath+strconv.Itoa(b.ID)+"/"); err != nil {
		return fmt.Errorf("delete branch %q: %w", b.Name, err)
	}
	return nil
}

// checkBranch fails unless this NetBox has netbox-branching and b is a
// branch that CreateBranch could have returned.
func (nb *NetBox) checkBranch(b Branch) error {
	if nb.Profile != Branching {
		return fmt.Errorf("this NetBox runs the %s profile, which has no netbox-branching; run the tests with %s=%s", nb.Profile, ProfileVariable, Branching)
	}
	if b.ID <= 0 {
		return errors.New("the branch has no ID; use one that CreateBranch returned")
	}
	return nil
}

// branchJob asks NetBox to run action, merge or revert, on branch b, waits
// for its job to end, for branchWait at most, checking with alive that the
// worker runs, and checks that the branch's status is then want.
func (nb *NetBox) branchJob(ctx context.Context, b Branch, action, want string, alive func(context.Context) error) error {
	if err := nb.checkBranch(b); err != nil {
		return fmt.Errorf("%s branch %q: %w", action, b.Name, err)
	}
	if err := alive(ctx); err != nil {
		return fmt.Errorf("%s branch %q: %w", action, b.Name, err)
	}
	path := branchesPath + strconv.Itoa(b.ID) + "/"
	var job jobState
	if err := nb.request(ctx, "", http.MethodPost, path+action+"/", nil, map[string]bool{"commit": true}, &job, http.StatusOK); err != nil {
		return fmt.Errorf("%s branch %q: %w", action, b.Name, err)
	}
	if job.ID <= 0 {
		return fmt.Errorf("%s branch %q: NetBox's answer names no job", action, b.Name)
	}
	if err := nb.waitForJob(ctx, job, alive, branchWait); err != nil {
		return fmt.Errorf("%s branch %q: %w", action, b.Name, err)
	}
	var st branchState
	if err := nb.Get(ctx, path, nil, &st); err != nil {
		return fmt.Errorf("%s branch %q: its job completed, but: %w", action, b.Name, err)
	}
	if st.Status.Value != want {
		return fmt.Errorf("%s branch %q: its job completed, but the branch is %q, not %s", action, b.Name, st.Status.Value, want)
	}
	return nil
}

// waitForJob waits until job has ended, for limit at most, checking with
// alive before each look that the worker, which runs it, still runs. It
// fails unless the job completed, with the job's error.
func (nb *NetBox) waitForJob(ctx context.Context, job jobState, alive func(context.Context) error, limit time.Duration) error {
	waitCtx, cancel := context.WithTimeoutCause(ctx, limit, fmt.Errorf("it didn't end within %v", limit))
	defer cancel()
	tick := time.NewTicker(branchPoll)
	defer tick.Stop()
	path := "/api/core/jobs/" + strconv.Itoa(job.ID) + "/"
	status := job.Status.Value
	var lastErr error
	for {
		if err := alive(waitCtx); err != nil {
			if waitCtx.Err() == nil {
				return err
			}
		} else {
			var st jobState
			switch err := nb.Get(waitCtx, path, nil, &st); {
			case err != nil:
				if waitCtx.Err() == nil {
					if !mayPass(err) {
						return err
					}
					lastErr = err
				}
			default:
				lastErr = nil
				switch status = st.Status.Value; status {
				case "completed":
					return nil
				case "pending", "scheduled", "running":
				case "":
					return fmt.Errorf("NetBox's answer about job %d has no status", job.ID)
				default:
					return fmt.Errorf("its job %d is %q, with the error %q", job.ID, status, st.Error)
				}
			}
		}
		select {
		case <-waitCtx.Done():
			why := context.Cause(waitCtx)
			if lastErr != nil {
				why = fmt.Errorf("%w; the last look failed: %w", why, lastErr)
			}
			return fmt.Errorf("its job %d is still %s: %w", job.ID, cmp.Or(status, "pending"), why)
		case <-tick.C:
		}
	}
}
