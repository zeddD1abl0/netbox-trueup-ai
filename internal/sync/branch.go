package sync

import (
	"errors"
	"fmt"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// Following branches (docs/adr/0042-follow-a-runs-branch-and-create-branches.md):
// what TrueUp records of a branch catches up with what people did to it in
// NetBox. One rule decides every link only the branch holds, whether NetBox
// says it was merged, archived or no longer has it: main, read by the link's
// NetBox ID, either holds the object, and the link serves every target from
// then on, or hasn't got it, and the link is given back. A branch's tables
// take their IDs from main's sequences, so main holding an object of a type
// with the ID a branch created it with means a merge brought it.

// NetBox's branch statuses that following tells apart (BranchStatusChoices
// in netbox_branching/choices.py, 1.2.4).
const (
	statusReady     = "ready"
	statusMerged    = "merged"
	statusArchived  = "archived"
	statusReverting = "reverting"
)

// BranchNow is what NetBox says of a branch now.
type BranchNow struct {
	// Found says NetBox has the branch, and ID, Name and Status are then
	// what it says, with MergedAt and MergedBy, which it gives a merged or
	// archived branch, if it does.
	Found    bool
	ID       int64
	Name     string
	Status   string
	MergedAt time.Time
	MergedBy string
}

// Fate is what became of a branch, as following tells.
type Fate int

const (
	// FateOpen is a branch NetBox has and hasn't merged: it may be ready,
	// syncing, merging, or anything else but merged, archived or reverting.
	// A merged branch is reverted only once it is ready again, which is what
	// a revert leaves it.
	FateOpen Fate = iota
	// FateReverting is a merged branch whose merge NetBox is undoing, which
	// can fail and leave it merged: following waits for it to end.
	FateReverting
	// FateMerged is a branch NetBox says was merged.
	FateMerged
	// FateArchived is a branch NetBox archived, which it does only to a
	// merged branch, dropping its schema.
	FateArchived
	// FateGone is a branch NetBox no longer has.
	FateGone
)

// FateOf returns what became of a branch, from what NetBox says of it now.
func FateOf(nb BranchNow) Fate {
	switch {
	case !nb.Found:
		return FateGone
	case nb.Status == statusMerged:
		return FateMerged
	case nb.Status == statusArchived:
		return FateArchived
	case nb.Status == statusReverting:
		return FateReverting
	}
	return FateOpen
}

// Ended reports whether a fate leaves the branch without a schema to work
// in, so that its links are decided by main.
func (f Fate) Ended() bool { return f == FateMerged || f == FateArchived || f == FateGone }

// MainHolds is what main holds of a branch's links' objects, read by their
// NetBox IDs: for each object type, each ID read, true if main has it. An ID
// not read is unknown, and its link is left for the next time.
type MainHolds map[string]map[int64]bool

// holds reports whether main was read for a link's object, and whether it
// has it.
func (m MainHolds) holds(l store.Link) (read, has bool) {
	has, read = m[l.ObjectType][l.NetBoxID]
	return read, has
}

// MainReads returns the NetBox IDs to read in main to follow a branch, by
// object type: those of the links only it holds.
func MainReads(links []store.Link, schemaID string) map[string][]int64 {
	out := map[string][]int64{}
	for _, l := range links {
		if l.BranchSchemaID == schemaID && schemaID != "" && l.NetBoxID > 0 {
			out[l.ObjectType] = append(out[l.ObjectType], l.NetBoxID)
		}
	}
	return out
}

// NeedsFollowing reports whether following a branch, given what TrueUp
// records of it and what NetBox says, could change anything, so that a
// command reads main and records a change only then. A branch with a run is
// recorded, since RecordPlan records the branch of every run it starts.
func NeedsFollowing(r store.BranchRecord, nb BranchNow) bool {
	fate := FateOf(nb)
	switch {
	case fate == FateOpen:
		return r.State == store.BranchMerged && nb.Status == statusReady
	case fate == FateReverting:
		return false
	case r.Links > 0 || r.Compared:
		return true
	case r.State == "":
		return false
	case r.State != endedState(fate, r.State):
		return true
	}
	// Recorded ended as NetBox says: only what NetBox says of it now, its ID
	// and name, and when and by whom it was merged, is recorded.
	if !nb.Found {
		return false
	}
	if nb.ID != r.ID || nb.Name != r.Name {
		return true
	}
	merged := r.State == store.BranchMerged || r.State == store.BranchArchived
	return merged && !nb.MergedAt.IsZero() && (!nb.MergedAt.Equal(r.MergedAt) || nb.MergedBy != r.MergedBy)
}

// endedState is the state a branch recorded so is recorded in once NetBox
// says it merged, archived or gone: archived and deleted stay as they are,
// since an archived branch was merged, and a deleted one is gone for good.
func endedState(fate Fate, was string) string {
	switch {
	case was == store.BranchArchived || was == store.BranchDeleted:
		return was
	case fate == FateMerged:
		return store.BranchMerged
	case fate == FateArchived:
		return store.BranchArchived
	}
	return store.BranchDeleted
}

// FollowBranch decides what following a branch changes, from what TrueUp
// records of it, what NetBox says of it now, and what main holds of its
// links' objects, at now:
//
//   - a branch NetBox has ready, unmerged, that TrueUp recorded merged, was
//     reverted: it is recorded open again, with branch.reverted, and its
//     links stay as they are; in any other unmerged status it is left as it
//     is, since netbox-branching takes a merged branch only to reverting,
//     ready or archived, and a status it can't reach that way is no revert;
//   - a branch merged, archived or gone has each link only it holds whose
//     object main holds promoted, and each whose object main hasn't got
//     given back; links whose objects weren't read stay for the next time.
//     Its open run is finished if it was merged as far as TrueUp can tell
//     (NetBox says so, or said so before, or main holds one of its links'
//     objects), and abandoned otherwise. Its comparisons are removed, and it
//     is recorded merged, archived or deleted, with branch.merged or
//     branch.deleted; archived after it was recorded merged records no
//     event. A branch TrueUp holds only comparisons of gets no record.
//
// Following the same state again decides nothing.
func FollowBranch(st store.FollowState, nb BranchNow, main MainHolds, now time.Time) (store.FollowChange, error) {
	rec := st.Record.RecordedBranch
	if rec.SchemaID == "" {
		return store.FollowChange{}, errors.New("following a branch needs its schema ID")
	}
	if nb.Found && (nb.ID <= 0 || nb.Name == "") {
		return store.FollowChange{}, fmt.Errorf("branch %s: NetBox's answer needs its ID and name", rec.SchemaID)
	}
	fate := FateOf(nb)
	switch fate {
	case FateReverting:
		return store.FollowChange{}, nil
	case FateOpen:
		if rec.State != store.BranchMerged || nb.Status != statusReady {
			return store.FollowChange{}, nil
		}
		b := rec
		b.ID, b.Name, b.State = nb.ID, nb.Name, store.BranchOpen
		b.MergedAt, b.MergedBy, b.RevertedAt = time.Time{}, "", now
		return store.FollowChange{Branch: &b, Event: audit.BranchReverted}, nil
	case FateMerged, FateArchived, FateGone:
		// Followed below.
	}

	var c store.FollowChange
	for _, l := range st.Links {
		read, has := main.holds(l.Link)
		switch {
		case !read:
		case has:
			c.Promote = append(c.Promote, l.Link.ID)
		default:
			c.GiveBack = append(c.GiveBack, l.Link.ID)
		}
	}
	merged := fate == FateMerged || fate == FateArchived || rec.State == store.BranchMerged || rec.State == store.BranchArchived ||
		!rec.MergedAt.IsZero() || len(c.Promote) > 0
	if st.Run != nil {
		c.EndRun, c.Reason = store.RunAbandoned, store.ReasonBranchDeleted
		if merged {
			c.EndRun = store.RunFinished
		}
		if fate != FateGone {
			c.Reason = store.ReasonBranchMerged
		}
	}
	c.RemoveComparisons = st.Record.Compared
	c.Merged = merged

	if rec.State == "" && st.Run == nil && len(st.Links) == 0 {
		// Only compared in: nothing to record of it.
		return c, nil
	}
	b := rec
	if nb.Found {
		b.ID, b.Name = nb.ID, nb.Name
	}
	if b.ID <= 0 || b.Name == "" {
		// Neither NetBox nor TrueUp says which branch it was: the links and
		// run are followed, and no record made.
		return c, nil
	}
	b.State = endedState(fate, rec.State)
	switch b.State {
	case store.BranchMerged, store.BranchArchived:
		if b.MergedAt.IsZero() || (nb.Found && !nb.MergedAt.IsZero()) {
			b.MergedAt, b.MergedBy = nb.MergedAt, nb.MergedBy
		}
		if b.MergedAt.IsZero() {
			// NetBox didn't say when: now is when TrueUp found it merged.
			b.MergedAt = now
		}
		b.RevertedAt = time.Time{}
	}
	if b.State == store.BranchArchived || b.State == store.BranchDeleted {
		if b.EndedAt.IsZero() {
			b.EndedAt = now
		}
	} else {
		b.EndedAt = time.Time{}
	}
	if rec.State == "" || !b.Same(rec) {
		c.Branch = &b
	}
	switch {
	case b.State == rec.State:
	case b.State == store.BranchMerged:
		c.Event = audit.BranchMerged
	case b.State == store.BranchArchived && rec.State != store.BranchMerged:
		// Archived before TrueUp saw it merged: it was merged.
		c.Event = audit.BranchMerged
	case b.State == store.BranchDeleted:
		c.Event = audit.BranchDeleted
	}
	return c, nil
}
