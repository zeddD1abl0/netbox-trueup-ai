package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
)

// CheckFollow refuses a decision that would change what following mustn't,
// whatever decided it.
func TestCheckFollow(t *testing.T) {
	t.Parallel()
	const url, schema = "https://netbox.example.com", "lab00001"
	f := BranchFollow{NetBoxURL: url, SchemaID: schema}
	open := RecordedBranch{NetBoxURL: url, SchemaID: schema, ID: 7, Name: "lab", State: BranchOpen}
	deleted := open
	deleted.State, deleted.EndedAt = BranchDeleted, time.Date(2026, 12, 15, 1, 2, 3, 0, time.UTC)
	run := &Run{ID: 3}
	st := FollowState{
		Record: BranchRecord{RecordedBranch: open},
		Run:    run,
		Links:  []BranchLink{{Link: Link{ID: 11}}, {Link: Link{ID: 12}}},
	}
	ended := st
	ended.Record.RecordedBranch = deleted
	deletes := FollowChange{Branch: &deleted, Event: audit.BranchDeleted, GiveBack: []int64{11, 12}, EndRun: RunAbandoned, Reason: ReasonBranchDeleted}
	if b, err := CheckFollow(f, st, deletes); err != nil || b == nil || b.State != BranchDeleted {
		t.Fatalf("CheckFollow of a deletion = %+v, %v", b, err)
	}
	edit := func(st FollowState, change func(*FollowChange)) func() (FollowState, FollowChange) {
		return func() (FollowState, FollowChange) {
			c := deletes
			change(&c)
			return st, c
		}
	}
	for _, tt := range []struct {
		name string
		make func() (FollowState, FollowChange)
		want string
	}{
		{"a link of no branch", edit(st, func(c *FollowChange) { c.Promote = []int64{13} }), "link #13 isn't one to an object only the branch holds"},
		{"a link changed twice", edit(st, func(c *FollowChange) { c.Promote = []int64{11} }), "link #11 is changed twice"},
		{"no run to end", edit(FollowState{Record: st.Record, Links: st.Links}, func(*FollowChange) {}), "has no open run to end"},
		{"a run ended otherwise", edit(st, func(c *FollowChange) { c.EndRun = RunOpen }), "a run ends finished or abandoned"},
		{"a run ended without a reason", edit(st, func(c *FollowChange) { c.Reason = "" }), "says why, and only then"},
		{"an unknown reason", edit(st, func(c *FollowChange) { c.Reason = "bored" }), "no known reason"},
		{"an event without the record", edit(st, func(c *FollowChange) { c.Branch = nil }), "an event goes with the branch's record"},
		{"another event", edit(st, func(c *FollowChange) { c.Event = audit.RunFinished }), "following records no run.finished"},
		{"ended, its run left open", edit(st, func(c *FollowChange) { c.EndRun, c.Reason = "", "" }), "is to be deleted, so its open run must end"},
		{"recorded ended, its run left open", edit(ended, func(c *FollowChange) { c.Branch, c.Event, c.EndRun, c.Reason = nil, "", "", "" }), "is deleted, so its open run must end"},
		{"another branch's record", edit(st, func(c *FollowChange) {
			other := deleted
			other.SchemaID = "lab00002"
			c.Branch = &other
		}), "the record is of branch lab00002"},
		{"created by TrueUp, after the fact", edit(st, func(c *FollowChange) {
			made := deleted
			made.CreatedAt = deleted.EndedAt
			c.Branch = &made
		}), "doesn't change when TrueUp created it"},
	} {
		st, c := tt.make()
		if _, err := CheckFollow(f, st, c); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: CheckFollow = %v, want an error containing %q", tt.name, err, tt.want)
		}
	}
}

// A link given back by following a branch that was merged, or archived,
// which only a merged branch can be, is given back for the merge.
func TestGiveBackReason(t *testing.T) {
	t.Parallel()
	for state, want := range map[string]string{
		BranchMerged:   ReasonBranchMerged,
		BranchArchived: ReasonBranchMerged,
		BranchDeleted:  ReasonBranchDeleted,
	} {
		if got := GiveBackReason(RecordedBranch{State: state}); got != want {
			t.Errorf("GiveBackReason(%s) = %q, want %q", state, got, want)
		}
	}
}

func TestRunTarget(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
	target := Target{NetBoxURL: "https://netbox.example.com", BranchSchemaID: "lab00001", BranchID: 7, BranchName: "lab-2"}
	rec := func(state string, f func(*RecordedBranch)) *RecordedBranch {
		b := RecordedBranch{NetBoxURL: target.NetBoxURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: state}
		f(&b)
		return &b
	}
	none := func(*RecordedBranch) {}
	open := *rec(BranchOpen, func(b *RecordedBranch) { b.Name = "lab-2" })
	for _, tt := range []struct {
		name     string
		was      *RecordedBranch
		want     RecordedBranch
		restored bool
		ended    bool
	}{
		{name: "new", want: open},
		{name: "open", was: rec(BranchOpen, none), want: open},
		{
			name: "open, created by TrueUp, after a revert", was: rec(BranchOpen, func(b *RecordedBranch) { b.CreatedAt, b.RevertedAt = at, at }),
			want: *rec(BranchOpen, func(b *RecordedBranch) { b.Name, b.CreatedAt, b.RevertedAt = "lab-2", at, at }),
		},
		{name: "merged", was: rec(BranchMerged, func(b *RecordedBranch) { b.MergedAt = at }), ended: true},
		{name: "archived", was: rec(BranchArchived, func(b *RecordedBranch) { b.MergedAt, b.EndedAt = at, at }), ended: true},
		{name: "deleted", was: rec(BranchDeleted, func(b *RecordedBranch) { b.EndedAt = at }), want: open, restored: true},
		{
			name: "deleted after it was merged", was: rec(BranchDeleted, func(b *RecordedBranch) { b.MergedAt, b.MergedBy, b.EndedAt = at, "alice", at }),
			want: open, restored: true,
		},
	} {
		got, restored, err := RunTarget(target, tt.was)
		if tt.ended {
			if !errors.Is(err, ErrBranchEnded) {
				t.Errorf("%s: RunTarget = %+v, %v, want ErrBranchEnded", tt.name, got, err)
			}
			continue
		}
		if err != nil || !got.Same(tt.want) || restored != tt.restored {
			t.Errorf("%s: RunTarget = %+v, %v, %v; want %+v, restored %v", tt.name, got, restored, err, tt.want, tt.restored)
		}
		if err := got.Check(); err != nil {
			t.Errorf("%s: RunTarget's branch doesn't check: %v", tt.name, err)
		}
	}
}
