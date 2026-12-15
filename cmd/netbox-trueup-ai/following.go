package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// Following branches (ADR 0042): the commands that connect to NetBox and act
// on TrueUp's records catch up, when they start, with what people did in
// NetBox to the branches TrueUp records: merged, reverted, archived or
// deleted. Following can be late without harm, so a branch that can't be
// followed is left for next time, with a warning, and the command goes on.

// branchesFollowed is what following a NetBox's branches did.
type branchesFollowed struct {
	// Changes are what it recorded, one for each branch whose record
	// changed, with the branch's name as NetBox or TrueUp last gave it.
	Changes []branchChange
	// Warnings say what it couldn't follow, and why: empty if it followed
	// every branch it records.
	Warnings []warningJSON
	// List is NetBox's list of branches, if following read it, and Listed
	// says it did, for the command to reuse.
	List   []netbox.Branch
	Listed bool
}

// branchChange is what following recorded of one branch.
type branchChange struct {
	SchemaID string
	Name     string
	// Was is the branch's state before, or "" if it had no record.
	Was      string
	Followed store.BranchFollowed
}

// followBranches follows each branch of the NetBox c reads that TrueUp
// follows (store.BranchRecord.Followed), with netbox.branching on; c reads
// main. It reads NetBox's list of branches only when TrueUp follows one, and
// main, by the IDs of the links only a branch holds, only for a branch
// NetBox says was merged, archived or no longer has. by is who acts, or nil
// to find out when following records something. It returns an error only
// when ctx ends or TrueUp's database can't be read; anything else is a
// warning, logged, leaving that branch for next time.
func (a *app) followBranches(ctx context.Context, cfg *config.Config, db store.Store, c *netbox.Client, by *audit.By) (branchesFollowed, error) {
	out := branchesFollowed{}
	if !cfg.Settings.NetBox.Branching {
		return out, nil
	}
	nbURL := c.Info().URL
	records, err := db.Branches(ctx, nbURL)
	if err != nil {
		return out, fmt.Errorf("read the branches TrueUp follows: %w", err)
	}
	records = slices.DeleteFunc(records, func(r store.BranchRecord) bool { return !r.Followed() })
	if len(records) == 0 {
		return out, nil
	}
	f := follower{a: a, db: db, c: c, url: nbURL, by: by, specs: dcim.Specs(), out: &out}
	list, err := c.Branches(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		f.warn("", fmt.Sprintf("TrueUp's branches weren't followed: list NetBox's branches: %v", err))
		return out, nil
	}
	out.List, out.Listed = list, true
	bySchema := make(map[string]netbox.Branch, len(list))
	for _, b := range list {
		bySchema[b.SchemaID] = b
	}
	for _, r := range records {
		stop, err := f.follow(ctx, r, bySchema)
		if err != nil {
			return out, err
		}
		if stop {
			break
		}
	}
	return out, nil
}

// follower follows one NetBox's branches.
type follower struct {
	a     *app
	db    store.Store
	c     *netbox.Client
	url   string
	by    *audit.By
	specs []*model.Spec
	out   *branchesFollowed
	// links are the NetBox's links, read once a branch needs them.
	links []store.Link
	read  bool
}

// warn records a warning, about the branch with schema ID schemaID if it
// isn't empty, and logs it.
func (f *follower) warn(schemaID, msg string) {
	f.out.Warnings = append(f.out.Warnings, warningJSON{Message: msg})
	if schemaID == "" {
		f.a.logger.Warn(msg)
	} else {
		f.a.logger.Warn(msg, "branch", schemaID)
	}
}

// follow follows one branch, r, given NetBox's branches by schema ID. It
// reports stop when no other branch can be followed now either.
func (f *follower) follow(ctx context.Context, r store.BranchRecord, bySchema map[string]netbox.Branch) (stop bool, err error) {
	name := branchLabel(r.Name, r.SchemaID)
	now, err := f.branchNow(ctx, r, bySchema)
	if err != nil {
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		f.warn(r.SchemaID, fmt.Sprintf("branch %s wasn't followed: %v", name, err))
		return false, nil
	}
	if now.Found {
		name = branchLabel(now.Name, r.SchemaID)
	}
	if !sync.NeedsFollowing(r, now) {
		return false, nil
	}
	main := sync.MainHolds{}
	if sync.FateOf(now).Ended() && r.Links > 0 {
		if err := f.readLinks(ctx); err != nil {
			return true, err
		}
		if main, err = f.readMain(ctx, r.SchemaID); err != nil {
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			f.warn(r.SchemaID, fmt.Sprintf("branch %s wasn't followed: read main for the objects its links name: %v", name, err))
			return false, nil
		}
	}
	by, err := f.actor(ctx)
	if err != nil {
		return true, err
	}
	at := time.Now()
	done, err := f.db.FollowBranch(ctx, by, store.BranchFollow{
		NetBoxURL: f.url, SchemaID: r.SchemaID,
		Decide: func(st store.FollowState) (store.FollowChange, error) { return sync.FollowBranch(st, now, main, at) },
		Name:   linkNamer(f.specs),
	})
	switch {
	case errors.Is(err, store.ErrApplying):
		f.warn(r.SchemaID, fmt.Sprintf("TrueUp's branches weren't followed: %v; wait for it to end, or if it was interrupted, recover it with 'netbox-trueup-ai apply --recover'", err))
		return true, nil
	case err != nil:
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		f.warn(r.SchemaID, fmt.Sprintf("branch %s wasn't followed: %v", name, err))
		return false, nil
	}
	if done.Changed() || done.Branch.State != r.State {
		change := branchChange{SchemaID: r.SchemaID, Name: name, Was: r.State, Followed: done}
		f.out.Changes = append(f.out.Changes, change)
		f.log(change)
	}
	return false, nil
}

// actor returns who acts, finding out once.
func (f *follower) actor(ctx context.Context) (audit.By, error) {
	if f.by != nil {
		return *f.by, nil
	}
	by, err := f.a.by(ctx)
	if err != nil {
		return audit.By{}, fmt.Errorf("follow TrueUp's branches: %w", err)
	}
	f.by = &by
	return by, nil
}

// branchNow returns what NetBox says of branch r now: from its list, or, for
// a branch the list hasn't got, by the branch's ID, since a list can be cut
// short by a branch created or deleted while it was read.
func (f *follower) branchNow(ctx context.Context, r store.BranchRecord, bySchema map[string]netbox.Branch) (sync.BranchNow, error) {
	b, ok := bySchema[r.SchemaID]
	if !ok && r.ID > 0 {
		got, err := f.c.Branch(ctx, r.ID)
		switch {
		case errors.Is(err, netbox.ErrBranchGone):
		case err != nil:
			return sync.BranchNow{}, fmt.Errorf("read it by its ID, %d: %w", r.ID, err)
		case got.SchemaID == r.SchemaID:
			b, ok = got, true
		}
	}
	if !ok {
		return sync.BranchNow{}, nil
	}
	return sync.BranchNow{Found: true, ID: b.ID, Name: b.Name, Status: b.Status, MergedAt: b.MergedTime, MergedBy: b.MergedBy}, nil
}

// readLinks reads the NetBox's links from TrueUp's database, once.
func (f *follower) readLinks(ctx context.Context) error {
	if f.read {
		return nil
	}
	all, err := f.db.Links(ctx)
	if err != nil {
		return fmt.Errorf("follow TrueUp's branches: read its links: %w", err)
	}
	for _, l := range all {
		if l.NetBoxURL == f.url {
			f.links = append(f.links, l)
		}
	}
	f.read = true
	return nil
}

// readMain reads main for the objects that the links only branch schemaID
// holds name, by their IDs, once readLinks has read them.
func (f *follower) readMain(ctx context.Context, schemaID string) (sync.MainHolds, error) {
	reads := sync.MainReads(f.links, schemaID)
	holds := sync.MainHolds{}
	for _, typ := range slices.Sorted(maps.Keys(reads)) {
		s := model.SpecOf(f.specs, typ)
		if s == nil || s.Endpoint == "" {
			return nil, fmt.Errorf("a link is to a %s, which TrueUp can't read from NetBox", typ)
		}
		has := map[int64]bool{}
		for _, id := range reads[typ] {
			has[id] = false
		}
		err := f.c.ListByID(ctx, s.Endpoint, reads[typ], url.Values{"fields": {"id"}}, func(raw json.RawMessage) error {
			var obj struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(raw, &obj); err != nil {
				return fmt.Errorf("NetBox's answer can't be read: %w", err)
			}
			has[obj.ID] = true
			return nil
		})
		if err != nil {
			return nil, readError(s, err)
		}
		holds[typ] = has
	}
	return holds, nil
}

// log logs what following recorded of a branch, on stderr: the commands'
// own results don't change.
func (f *follower) log(c branchChange) {
	text, warn := branchFollowedText(c)
	if warn {
		f.a.logger.Warn(text, "branch", c.SchemaID)
	} else {
		f.a.logger.Info(text, "branch", c.SchemaID)
	}
}

// branchFollowedText says what following recorded of a branch, for people, and
// whether it is a warning: a merge reverted leaves links to objects main no
// longer holds.
func branchFollowedText(c branchChange) (string, bool) {
	d := c.Followed
	var b strings.Builder
	name := "branch " + cell(c.Name)
	switch d.Event {
	case audit.BranchMerged:
		b.WriteString(name + " was merged in NetBox")
		if d.Branch.MergedBy != "" {
			b.WriteString(" by " + cell(d.Branch.MergedBy))
		}
		if d.Branch.State == store.BranchArchived {
			b.WriteString(", and archived")
		}
	case audit.BranchDeleted:
		b.WriteString(name + " was deleted in NetBox")
		// Merged as far as TrueUp can tell: NetBox said so before, or main
		// holds one of its links' objects (sync.FollowBranch).
		switch {
		case !d.Branch.MergedAt.IsZero() || len(d.Promoted) > 0:
			b.WriteString(", after it was merged")
		case len(d.GivenBack) > 0:
			b.WriteString(", unmerged as far as main shows")
		default:
			b.WriteString(", and main can't show whether it was merged first: no link was to an object only the branch held")
		}
	case audit.BranchReverted:
		b.WriteString(name + "'s merge was reverted in NetBox: the objects it brought aren't in main now, " +
			"so compare reports their links missing there, until the branch is merged again")
		return b.String(), true
	default:
		switch d.Branch.State {
		case store.BranchArchived:
			b.WriteString(name + " was archived in NetBox")
		case store.BranchDeleted:
			b.WriteString(name + " was deleted in NetBox")
		default:
			b.WriteString(name + " was followed")
		}
	}
	var parts []string
	if n := len(d.Promoted); n > 0 {
		parts = append(parts, fmt.Sprintf("%s now serve%s every target", plural(n, "link"), verbS(n)))
	}
	if n := len(d.GivenBack); n > 0 {
		parts = append(parts, fmt.Sprintf("%s given back", plural(n, "link")))
	}
	if d.Run != nil {
		parts = append(parts, fmt.Sprintf("run %d %s", d.Run.ID, d.Run.State))
	}
	if d.Comparisons > 0 {
		parts = append(parts, fmt.Sprintf("%s in it removed", plural(int(d.Comparisons), "comparison")))
	}
	if len(parts) > 0 {
		b.WriteString(": " + strings.Join(parts, "; "))
	}
	return b.String(), false
}

// plural counts n of a noun, such as "1 link" or "2 links".
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// verbS is a verb's s in the present, for n things: "serves" for one.
func verbS(n int) string {
	if n == 1 {
		return "s"
	}
	return ""
}

// branchLabel names a branch for people: by its name, or by its schema ID
// if TrueUp has no name for it.
func branchLabel(name, schemaID string) string {
	if name == "" {
		return schemaID
	}
	return name
}

// linkNamer names a link for its audit event, as the audit log names
// objects, such as Dell / PowerEdge R640, or "" if it can't.
func linkNamer(specs []*model.Spec) func(store.Link) string {
	return func(l store.Link) string {
		identity, err := linkIdentity(specs, l)
		if err != nil {
			return ""
		}
		return auditName(l.ObjectType, identity)
	}
}

// findListed finds a branch by its schema ID in a list following read, or
// reads the list again if following read none or its list hasn't got it,
// since a list can be cut short by a branch created or deleted while it was
// read, failing with netbox.ErrNoBranch.
func findListed(ctx context.Context, c *netbox.Client, f branchesFollowed, schemaID string) (netbox.Branch, error) {
	for _, b := range f.List {
		if b.SchemaID == schemaID {
			return b, nil
		}
	}
	return findBranchBySchema(ctx, c, schemaID)
}
