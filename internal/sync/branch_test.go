package sync_test

import (
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

const labURL = "https://netbox.example.com"

var (
	followedAt = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	mergedTime = time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC)
)

// labRecord is the lab branch recorded in a state.
func labRecord(state string) store.RecordedBranch {
	b := store.RecordedBranch{NetBoxURL: labURL, SchemaID: "lab00001", ID: 7, Name: "lab", State: state}
	switch state {
	case store.BranchMerged:
		b.MergedAt, b.MergedBy = mergedTime, "alice"
	case store.BranchArchived:
		b.MergedAt, b.MergedBy, b.EndedAt = mergedTime, "alice", mergedTime.Add(time.Hour)
	case store.BranchDeleted:
		b.EndedAt = mergedTime.Add(time.Hour)
	}
	return b
}

// branchLink is a link to a device type only the lab branch holds.
func branchLink(id, netboxID int64) store.BranchLink {
	return store.BranchLink{
		Link: store.Link{
			ID: id, NetBoxURL: labURL, ObjectType: "dcim.devicetype", NetBoxID: netboxID, Follows: store.Follows{Source: "lib", Path: "a.yaml"},
			Object: `{"model":"A"}`, LinkedAt: followedAt.Add(-time.Hour), BranchSchemaID: "lab00001",
		},
		PlanID: 3, RunID: 2,
	}
}

// in returns NetBox's answer for the lab branch in a status.
func in(status string) sync.BranchNow {
	nb := sync.BranchNow{Found: true, ID: 7, Name: "lab", Status: status}
	if status == "merged" || status == "archived" {
		nb.MergedAt, nb.MergedBy = mergedTime, "alice"
	}
	return nb
}

func TestFollowBranch(t *testing.T) {
	t.Parallel()
	openRun := &store.Run{ID: 2, Target: store.Target{NetBoxURL: labURL, BranchSchemaID: "lab00001", BranchID: 7, BranchName: "lab"}, State: store.RunOpen}
	state := func(rec store.RecordedBranch, run *store.Run, compared bool, links ...store.BranchLink) store.FollowState {
		return store.FollowState{Record: store.BranchRecord{RecordedBranch: rec, Compared: compared, Links: len(links)}, Run: run, Links: links}
	}
	with := func(b store.RecordedBranch, f func(*store.RecordedBranch)) *store.RecordedBranch {
		f(&b)
		return &b
	}
	// Main holds device type 22, hasn't got 23, and 24 wasn't read.
	main := sync.MainHolds{"dcim.devicetype": {22: true, 23: false}}
	links := []store.BranchLink{branchLink(1, 22), branchLink(2, 23), branchLink(3, 24)}
	for _, tt := range []struct {
		name string
		st   store.FollowState
		nb   sync.BranchNow
		want store.FollowChange
	}{
		{"ready, as recorded", state(labRecord(store.BranchOpen), openRun, true, links...), in("ready"), store.FollowChange{}},
		{"merging, not yet merged", state(labRecord(store.BranchOpen), openRun, true, links...), in("merging"), store.FollowChange{}},
		{"failed", state(labRecord(store.BranchOpen), nil, false), in("failed"), store.FollowChange{}},
		{"only compared in, ready", state(store.RecordedBranch{NetBoxURL: labURL, SchemaID: "lab00001", ID: 7, Name: "lab"}, nil, true), in("ready"), store.FollowChange{}},
		{
			"merged", state(labRecord(store.BranchOpen), openRun, true, links...), in("merged"),
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) {
					b.State, b.MergedAt, b.MergedBy = store.BranchMerged, mergedTime, "alice"
				}),
				Event: audit.BranchMerged, Merged: true, Promote: []int64{1}, GiveBack: []int64{2},
				EndRun: store.RunFinished, Reason: store.ReasonBranchMerged, RemoveComparisons: true,
			},
		},
		{
			"merged, and renamed, without saying when or by whom", state(labRecord(store.BranchOpen), nil, false),
			sync.BranchNow{Found: true, ID: 7, Name: "lab-2", Status: "merged"},
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) {
					b.State, b.Name, b.MergedAt = store.BranchMerged, "lab-2", followedAt
				}),
				Event: audit.BranchMerged, Merged: true,
			},
		},
		{"merged, as recorded", state(labRecord(store.BranchMerged), nil, false), in("merged"), store.FollowChange{Merged: true}},
		{
			// Recorded merged when NetBox didn't say when: what it says now
			// is kept.
			"merged, now saying when and by whom", state(*with(labRecord(store.BranchMerged), func(b *store.RecordedBranch) {
				b.MergedAt, b.MergedBy = followedAt.Add(-time.Minute), ""
			}), nil, false), in("merged"),
			store.FollowChange{Branch: with(labRecord(store.BranchMerged), func(*store.RecordedBranch) {}), Merged: true},
		},
		{
			"merged, as recorded, and renamed", state(labRecord(store.BranchMerged), nil, false),
			sync.BranchNow{Found: true, ID: 7, Name: "lab-2", Status: "merged", MergedAt: mergedTime, MergedBy: "alice"},
			store.FollowChange{Branch: with(labRecord(store.BranchMerged), func(b *store.RecordedBranch) { b.Name = "lab-2" }), Merged: true},
		},
		{
			"merged, now saying when", state(*with(labRecord(store.BranchMerged), func(b *store.RecordedBranch) { b.MergedAt = followedAt.Add(-time.Minute) }), nil, false),
			in("merged"),
			store.FollowChange{Branch: with(labRecord(store.BranchMerged), func(*store.RecordedBranch) {}), Merged: true},
		},
		{
			"merged, now saying by whom", state(*with(labRecord(store.BranchMerged), func(b *store.RecordedBranch) { b.MergedBy = "" }), nil, false), in("merged"),
			store.FollowChange{Branch: with(labRecord(store.BranchMerged), func(*store.RecordedBranch) {}), Merged: true},
		},
		{
			"merged again after a revert", state(*with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) { b.RevertedAt = mergedTime.Add(-time.Hour) }), nil, false), in("merged"),
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) {
					b.State, b.MergedAt, b.MergedBy = store.BranchMerged, mergedTime, "alice"
				}),
				Event: audit.BranchMerged, Merged: true,
			},
		},
		{
			"merged, as recorded, with a link left", state(labRecord(store.BranchMerged), nil, false, branchLink(1, 22)), in("merged"),
			store.FollowChange{Merged: true, Promote: []int64{1}},
		},
		{
			"reverted", state(labRecord(store.BranchMerged), nil, false, links...), in("ready"),
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) { b.RevertedAt = followedAt }),
				Event:  audit.BranchReverted,
			},
		},
		{"reverting", state(labRecord(store.BranchMerged), nil, false, links...), in("reverting"), store.FollowChange{}},
		{"merged, now failed", state(labRecord(store.BranchMerged), nil, false, links...), in("failed"), store.FollowChange{}},
		{"merged, now pending migrations", state(labRecord(store.BranchMerged), nil, false), in("pending-migrations"), store.FollowChange{}},
		{
			"archived after it was recorded merged", state(labRecord(store.BranchMerged), nil, false, branchLink(2, 23)), in("archived"),
			store.FollowChange{
				Branch: with(labRecord(store.BranchMerged), func(b *store.RecordedBranch) { b.State, b.EndedAt = store.BranchArchived, followedAt }),
				Merged: true, GiveBack: []int64{2},
			},
		},
		{
			"archived unseen", state(labRecord(store.BranchOpen), openRun, false, links...), in("archived"),
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) {
					b.State, b.MergedAt, b.MergedBy, b.EndedAt = store.BranchArchived, mergedTime, "alice", followedAt
				}),
				Event: audit.BranchMerged, Merged: true, Promote: []int64{1}, GiveBack: []int64{2},
				EndRun: store.RunFinished, Reason: store.ReasonBranchMerged,
			},
		},
		{
			"deleted after a merge, unseen", state(labRecord(store.BranchOpen), openRun, true, links...),
			sync.BranchNow{},
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) { b.State, b.EndedAt = store.BranchDeleted, followedAt }),
				Event:  audit.BranchDeleted, Merged: true, Promote: []int64{1}, GiveBack: []int64{2},
				EndRun: store.RunFinished, Reason: store.ReasonBranchDeleted, RemoveComparisons: true,
			},
		},
		{
			"deleted unmerged", state(labRecord(store.BranchOpen), openRun, false, branchLink(2, 23)),
			sync.BranchNow{},
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) { b.State, b.EndedAt = store.BranchDeleted, followedAt }),
				Event:  audit.BranchDeleted, GiveBack: []int64{2}, EndRun: store.RunAbandoned, Reason: store.ReasonBranchDeleted,
			},
		},
		{
			"deleted, with only updates made in it", state(labRecord(store.BranchOpen), openRun, false),
			sync.BranchNow{},
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) { b.State, b.EndedAt = store.BranchDeleted, followedAt }),
				Event:  audit.BranchDeleted, EndRun: store.RunAbandoned, Reason: store.ReasonBranchDeleted,
			},
		},
		{
			"deleted after it was recorded merged", state(labRecord(store.BranchMerged), nil, false),
			sync.BranchNow{},
			store.FollowChange{
				Branch: with(labRecord(store.BranchMerged), func(b *store.RecordedBranch) { b.State, b.EndedAt = store.BranchDeleted, followedAt }),
				Event:  audit.BranchDeleted, Merged: true,
			},
		},
		{
			"deleted after a revert", state(*with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) { b.RevertedAt = mergedTime }), nil, false),
			sync.BranchNow{},
			store.FollowChange{
				Branch: with(labRecord(store.BranchOpen), func(b *store.RecordedBranch) {
					b.State, b.RevertedAt, b.EndedAt = store.BranchDeleted, mergedTime, followedAt
				}),
				Event: audit.BranchDeleted,
			},
		},
		{
			"deleted, only compared in", state(store.RecordedBranch{NetBoxURL: labURL, SchemaID: "lab00001", ID: 7, Name: "lab"}, nil, true),
			sync.BranchNow{},
			store.FollowChange{RemoveComparisons: true},
		},
		{
			"gone after it was archived, with a link left", state(labRecord(store.BranchArchived), nil, false, branchLink(1, 22)),
			sync.BranchNow{},
			store.FollowChange{Merged: true, Promote: []int64{1}},
		},
		{"gone, as recorded", state(labRecord(store.BranchDeleted), nil, false), sync.BranchNow{}, store.FollowChange{}},
		{
			"gone, with links but neither a record nor a name", state(store.RecordedBranch{NetBoxURL: labURL, SchemaID: "lab00001"}, nil, false, links...),
			sync.BranchNow{},
			store.FollowChange{Merged: true, Promote: []int64{1}, GiveBack: []int64{2}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := sync.FollowBranch(tt.st, tt.nb, main, followedAt)
			if err != nil {
				t.Fatalf("FollowBranch: %v", err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("FollowBranch (-want +got):\n%s", diff)
			}
			f := store.BranchFollow{NetBoxURL: labURL, SchemaID: "lab00001", Decide: func(store.FollowState) (store.FollowChange, error) { return got, nil }}
			if _, err := store.CheckFollow(f, tt.st, got); err != nil {
				t.Errorf("the store refuses the change: %v", err)
			}
			// NeedsFollowing may say yes to a branch with links main wasn't
			// read for, but never no to a change; a branch that hasn't ended
			// needs nothing of main, so it says yes only to a change.
			needs := sync.NeedsFollowing(tt.st.Record, tt.nb)
			if changes(got) && !needs {
				t.Errorf("NeedsFollowing says no, but the change is %+v", got)
			}
			if !sync.FateOf(tt.nb).Ended() && needs && !changes(got) {
				t.Errorf("NeedsFollowing says yes to a branch that hasn't ended, but nothing changes")
			}
		})
	}
}

func TestFollowBranchRefuses(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		st store.FollowState
		nb sync.BranchNow
	}{
		"a branch without a schema ID":     {store.FollowState{}, sync.BranchNow{}},
		"NetBox's branch without an ID":    {store.FollowState{Record: store.BranchRecord{RecordedBranch: labRecord(store.BranchOpen)}}, sync.BranchNow{Found: true, Name: "lab", Status: "merged"}},
		"NetBox's branch without its name": {store.FollowState{Record: store.BranchRecord{RecordedBranch: labRecord(store.BranchOpen)}}, sync.BranchNow{Found: true, ID: 7, Status: "merged"}},
	} {
		if _, err := sync.FollowBranch(tt.st, tt.nb, nil, followedAt); err == nil {
			t.Errorf("FollowBranch of %s succeeded", name)
		}
	}
}

func TestMainReads(t *testing.T) {
	t.Parallel()
	links := []store.Link{
		branchLink(1, 22).Link, branchLink(2, 23).Link,
		{ID: 3, ObjectType: "dcim.manufacturer", NetBoxID: 21, BranchSchemaID: "lab00001"},
		{ID: 4, ObjectType: "dcim.devicetype", NetBoxID: 3},
		{ID: 5, ObjectType: "dcim.devicetype", NetBoxID: 30, BranchSchemaID: "0ther000"},
	}
	want := map[string][]int64{"dcim.devicetype": {22, 23}, "dcim.manufacturer": {21}}
	if diff := cmp.Diff(want, sync.MainReads(links, "lab00001")); diff != "" {
		t.Errorf("MainReads (-want +got):\n%s", diff)
	}
	if got := sync.MainReads(links, ""); len(got) != 0 {
		t.Errorf("MainReads of main = %v, want nothing", got)
	}
}

func TestFateOf(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]sync.Fate{
		"ready": sync.FateOpen, "new": sync.FateOpen, "provisioning": sync.FateOpen, "syncing": sync.FateOpen, "migrating": sync.FateOpen,
		"merging": sync.FateOpen, "pending-migrations": sync.FateOpen, "failed": sync.FateOpen, "something new": sync.FateOpen,
		"reverting": sync.FateReverting, "merged": sync.FateMerged, "archived": sync.FateArchived,
	} {
		if got := sync.FateOf(sync.BranchNow{Found: true, Status: status}); got != want {
			t.Errorf("FateOf(%s) = %v, want %v", status, got, want)
		}
	}
	if got := sync.FateOf(sync.BranchNow{Status: "ready"}); got != sync.FateGone {
		t.Errorf("FateOf a branch not found = %v, want gone", got)
	}
}

// changes reports whether a change changes anything.
func changes(c store.FollowChange) bool {
	return c.Branch != nil || c.Event != "" || len(c.Promote)+len(c.GiveBack) > 0 || c.EndRun != "" || c.RemoveComparisons
}

// applyFollow returns the state a change leaves, as the store makes it.
func applyFollow(st store.FollowState, c store.FollowChange) store.FollowState {
	if c.Branch != nil {
		st.Record.RecordedBranch = *c.Branch
	}
	changed := slices.Concat(c.Promote, c.GiveBack)
	st.Links = slices.DeleteFunc(slices.Clone(st.Links), func(l store.BranchLink) bool { return slices.Contains(changed, l.Link.ID) })
	st.Record.Links = len(st.Links)
	if c.EndRun != "" {
		st.Run = nil
	}
	if c.RemoveComparisons {
		st.Record.Compared = false
	}
	return st
}

func FuzzFollowBranch(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{1, 2, 1, 1, 3, 1, 0, 1, 2, 1, 1, 0, 2, 1})
	f.Add([]byte{0, 4, 0, 1, 4, 2, 2, 2, 1, 0, 1, 1, 0})
	f.Add([]byte{3, 3, 1, 1, 2, 1, 1, 1, 0, 2, 2, 0, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		g := &gen{data: data}
		states := []string{"", store.BranchOpen, store.BranchMerged, store.BranchArchived, store.BranchDeleted}
		rec := labRecord(states[g.n(len(states))])
		if rec.State == "" && g.bit() {
			rec.ID, rec.Name = 0, ""
		}
		if rec.State == store.BranchOpen && g.bit() {
			rec.RevertedAt = mergedTime
		}
		st := store.FollowState{Record: store.BranchRecord{RecordedBranch: rec, Compared: g.bit()}}
		// RecordPlan records the branch of every run it starts, and refuses
		// one recorded ended, so an open run's branch is recorded open.
		if g.bit() && rec.State == store.BranchOpen {
			st.Run = &store.Run{ID: 2, State: store.RunOpen}
		}
		main := sync.MainHolds{"dcim.devicetype": {}}
		allRead := true
		for i := range g.n(5) {
			id := int64(20 + i)
			st.Links = append(st.Links, branchLink(int64(i+1), id))
			switch g.n(3) {
			case 0:
				allRead = false
			case 1:
				main["dcim.devicetype"][id] = true
			case 2:
				main["dcim.devicetype"][id] = false
			}
		}
		st.Record.Links = len(st.Links)
		statuses := []string{"ready", "merging", "reverting", "merged", "archived", "failed"}
		nb := sync.BranchNow{}
		if g.n(4) != 0 {
			nb = in(statuses[g.n(len(statuses))])
			if g.bit() {
				nb.Name = "renamed"
			}
			if g.bit() {
				nb.MergedAt, nb.MergedBy = time.Time{}, ""
			}
		}

		c, err := sync.FollowBranch(st, nb, main, followedAt)
		if err != nil {
			t.Fatalf("FollowBranch: %v", err)
		}
		follow := store.BranchFollow{NetBoxURL: labURL, SchemaID: "lab00001", Decide: func(store.FollowState) (store.FollowChange, error) { return c, nil }}
		if _, err := store.CheckFollow(follow, st, c); err != nil {
			t.Fatalf("the store refuses %+v of %+v: %v", c, st, err)
		}
		for _, id := range c.Promote {
			l := st.Links[id-1].Link
			if !main[l.ObjectType][l.NetBoxID] {
				t.Errorf("link #%d promoted, but main hasn't got #%d", id, l.NetBoxID)
			}
		}
		for _, id := range c.GiveBack {
			l := st.Links[id-1].Link
			if has, read := main[l.ObjectType][l.NetBoxID]; has || !read {
				t.Errorf("link #%d given back, but main has #%d, or wasn't read", id, l.NetBoxID)
			}
		}
		fate := sync.FateOf(nb)
		if (fate == sync.FateOpen || fate == sync.FateReverting) && (len(c.Promote)+len(c.GiveBack) > 0 || c.EndRun != "" || c.RemoveComparisons) {
			t.Errorf("a branch NetBox has unmerged changed %+v", c)
		}
		if c.EndRun == store.RunFinished && !c.Merged {
			t.Errorf("a run finished for a branch not merged: %+v", c)
		}
		// NeedsFollowing never says no to a change, and, with main read for
		// every link, says yes only to one.
		if needs := sync.NeedsFollowing(st.Record, nb); changes(c) && !needs {
			t.Errorf("NeedsFollowing says no, but the change is %+v", c)
		} else if allRead && needs && !changes(c) {
			t.Errorf("NeedsFollowing says yes to %+v and NetBox's %+v, but nothing changes", st.Record, nb)
		}
		again, err := sync.FollowBranch(applyFollow(st, c), nb, main, followedAt.Add(time.Minute))
		if err != nil {
			t.Fatalf("FollowBranch again: %v", err)
		}
		if changes(again) {
			t.Errorf("following again changes %+v, after %+v", again, c)
		}
	})
}
