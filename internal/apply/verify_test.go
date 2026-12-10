package apply

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store/storetest"
)

// state is what BeginApply gives Verify for the harness's plan.
func (h *harness) state(id int64) store.ApplyState {
	h.t.Helper()
	var st store.ApplyState
	_, err := h.s.BeginApply(h.t.Context(), store.ApplyStart{
		PlanID: id, NetBoxURL: storetest.SeedNetBox,
		Verify: func(s store.ApplyState) error {
			st = s
			return errors.New("only reading")
		},
		Event: startEvent(id),
	})
	if err == nil {
		h.t.Fatal("BeginApply began")
	}
	return st
}

// Verify finds every way what a plan read from TrueUp's records has changed
// since it was built.
func TestVerify(t *testing.T) {
	t.Parallel()
	configured := func(string) bool { return true }
	for _, tt := range []struct {
		name       string
		change     func(h *harness, st *store.ApplyState)
		configured func(string) bool
		want       []string
	}{
		{name: "nothing changed", change: func(*harness, *store.ApplyState) {}},
		{
			name: "a source no longer configured", change: func(*harness, *store.ApplyState) {},
			configured: func(string) bool { return false },
			want:       []string{"source lib is no longer configured"},
		},
		{
			name: "a source removed",
			change: func(_ *harness, st *store.ApplyState) {
				st.Sources["lib"] = store.SourceNow{}
			},
			want: []string{"source lib has no snapshot now"},
		},
		{
			name: "a source loaded again",
			change: func(_ *harness, st *store.ApplyState) {
				now := st.Sources["lib"]
				now.Status.LoadedAt = now.Status.LoadedAt.Add(1)
				st.Sources["lib"] = now
			},
			want: []string{"source lib was fetched or loaded since"},
		},
		{
			name: "a file changed",
			change: func(_ *harness, st *store.ApplyState) {
				st.Sources["lib"].Digests["Dell/B.yaml"] = "sha256:00"
			},
			want: []string{"file Dell/B.yaml of source lib has changed"},
		},
		{
			name: "links gone, linked, moved and switched",
			change: func(h *harness, st *store.ApplyState) {
				var links []store.Link
				for _, l := range st.Links {
					switch l.ID {
					case h.reqA.ID:
						continue
					case h.linkB.ID:
						l.Follows = store.Follows{Source: "lib", Path: "Dell/other.yaml"}
					case h.reqD.ID:
						l.NetBoxID = 9
					}
					links = append(links, l)
				}
				st.Links = links
			},
			want: []string{"link #1, of", "has gone", "link #2, of", "follows something else since", "request #3, of", "was linked since"},
		},
		{
			name: "a link to another object, and a request linked in a branch",
			change: func(h *harness, st *store.ApplyState) {
				for i, l := range st.Links {
					switch l.ID {
					case h.linkB.ID:
						st.Links[i].NetBoxID = 99
					case h.reqD.ID:
						st.Links[i].NetBoxID, st.Links[i].BranchSchemaID = 9, "other123"
					}
				}
			},
			want: []string{"link #2, of", "is to another NetBox object since", "request #3, of", "was linked in branch other123 since"},
		},
		{
			name: "a link to what the plan creates",
			change: func(_ *harness, st *store.ApplyState) {
				st.Links = append(st.Links,
					store.Link{ID: 10, ObjectType: "dcim.manufacturer", NetBoxID: 5, Follows: storetest.SeedFollows("AT&T", ""), Object: `{"name":"AT&T"}`},
					store.Link{ID: 11, ObjectType: "dcim.manufacturer", NetBoxID: 6, Follows: store.Follows{}, Object: `{ "name": "AT&T" }`},
				)
			},
			want: []string{"link #10 follows the definition of", "link #11 claims"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, false)
			id := h.record(h.ops())
			st := h.state(id)
			tt.change(h, &st)
			c := configured
			if tt.configured != nil {
				c = tt.configured
			}
			err := Verify(st, c)
			if tt.want == nil {
				if err != nil {
					t.Errorf("Verify = %v", err)
				}
				return
			}
			var se *StaleError
			if !errors.As(err, &se) || !errors.Is(err, ErrStale) || se.PlanID != id {
				t.Fatalf("Verify = %v, want a StaleError", err)
			}
			text := strings.Join(se.Reasons, "\n")
			for _, w := range tt.want {
				if !strings.Contains(text, w) {
					t.Errorf("Verify's reasons don't say %q:\n%s", w, text)
				}
			}
		})
	}
}

// A plan whose report doesn't record a link it acts for is refused: the
// planner always records it.
func TestVerifyNeedsTheReportsLinks(t *testing.T) {
	t.Parallel()
	h := newHarness(t, false)
	id := h.record(h.ops())
	st := h.state(id)
	st.Plan.Report = []byte(`{"objects":[]}`)
	var se *StaleError
	if err := Verify(st, func(string) bool { return true }); !errors.As(err, &se) || len(se.Reasons) != 3 {
		t.Fatalf("Verify = %v", err)
	}
	for _, r := range se.Reasons {
		if !strings.Contains(r, "the plan's report doesn't record link #") {
			t.Errorf("Verify gives %q", r)
		}
	}
	st.Plan.Report = []byte(`[]`)
	if err := Verify(st, func(string) bool { return true }); err == nil || errors.Is(err, ErrStale) {
		t.Errorf("Verify of a report that isn't one = %v", err)
	}
	if diff := cmp.Diff("plan 1 is stale, so nothing was written: a; b; plan again", (&StaleError{PlanID: 1, Reasons: []string{"a", "b"}}).Error()); diff != "" {
		t.Error(diff)
	}
}
