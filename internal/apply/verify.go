package apply

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// ErrStale says a plan can't be applied as it was built: what it read has
// changed since, in TrueUp's records or in NetBox, so it would write what no
// longer holds. Plan again.
var ErrStale = errors.New("the plan is stale")

// StaleError says why a plan is stale, before anything was written.
type StaleError struct {
	PlanID  int64
	Reasons []string
}

func (e *StaleError) Error() string {
	return fmt.Sprintf("plan %d is stale, so nothing was written: %s; plan again", e.PlanID, strings.Join(e.Reasons, "; "))
}

func (e *StaleError) Unwrap() error { return ErrStale }

// Verify checks, in the transaction that starts an apply, that what a plan
// read from TrueUp's records still holds (docs/adr/0041-apply-plans-once-
// and-recover-by-reading-netbox.md):
//
//   - each source it read is still configured, and its latest load is still
//     the one read, of its latest snapshot, by the same reader and settings;
//   - each file its definitions came from has the digest it had;
//   - each link or request it acts for is as the plan's report recorded it:
//     there, linked to the same object or still requested, as the plan's
//     target sees it (store.LinksIn), and following the same thing;
//   - no link or request follows the definition of a prerequisite it creates
//     and links, nor claims its object.
//
// It returns a *StaleError giving every reason, or nil. configured reports
// whether a source is configured.
func Verify(st store.ApplyState, configured func(source string) bool) error {
	p := st.Plan
	var reasons []string
	for _, src := range p.Sources {
		now, ok := st.Sources[src.Source]
		switch {
		case !configured(src.Source):
			reasons = append(reasons, fmt.Sprintf("source %s is no longer configured", src.Source))
		case !ok || !now.Found:
			reasons = append(reasons, fmt.Sprintf("source %s has no snapshot now", src.Source))
		default:
			if err := src.Check(now.Status); err != nil {
				reasons = append(reasons, fmt.Sprintf("source %s was fetched or loaded since: %v", src.Source, err))
			}
		}
	}
	for _, f := range p.Files {
		now, ok := st.Sources[f.Source]
		if !ok || !now.Found {
			continue
		}
		if d := now.Digests[f.Path]; d != f.Digest {
			reasons = append(reasons, fmt.Sprintf("file %s of source %s has changed", printable(f.Path), f.Source))
		}
	}
	recorded, err := reportLinks(p.Report)
	if err != nil {
		return fmt.Errorf("plan %d: read its report: %w", p.ID, err)
	}
	view := store.LinksIn(st.Links, st.Run.BranchSchemaID)
	byID := make(map[int64]store.Link, len(view))
	for _, l := range view {
		byID[l.ID] = l
	}
	seen := map[int64]bool{}
	for _, op := range p.Operations {
		switch {
		case op.LinkID != 0 && !seen[op.LinkID]:
			seen[op.LinkID] = true
			if r := checkLink(op, byID, recorded); r != "" {
				reasons = append(reasons, r)
			}
		case op.NewLink != nil:
			for _, l := range st.Links {
				switch {
				case l.Follows == *op.NewLink:
					reasons = append(reasons, fmt.Sprintf("link #%d follows the definition of %s, which the plan would create and link", l.ID, op.Object))
				case l.ObjectType == op.ObjectType && sameJSON(l.Object, op.Object):
					reasons = append(reasons, fmt.Sprintf("link #%d claims %s, which the plan would create and link", l.ID, op.Object))
				}
			}
		}
	}
	if len(reasons) > 0 {
		return &StaleError{PlanID: p.ID, Reasons: reasons}
	}
	return nil
}

// checkLink says how a link an operation acts for changed since the plan
// read it, or "".
func checkLink(op store.PlanOperation, now map[int64]store.Link, recorded map[int64]recordedLink) string {
	l, ok := now[op.LinkID]
	r, read := recorded[op.LinkID]
	switch {
	case !ok:
		return fmt.Sprintf("link #%d, of %s, has gone", op.LinkID, op.Object)
	case !read:
		return fmt.Sprintf("the plan's report doesn't record link #%d, of %s; please report it", op.LinkID, op.Object)
	case l.InOtherBranch():
		return fmt.Sprintf("request #%d, of %s, was linked in branch %s since", l.ID, op.Object, l.BranchSchemaID)
	case l.NetBoxID != r.NetBoxID && r.NetBoxID == 0:
		return fmt.Sprintf("request #%d, of %s, was linked since", l.ID, op.Object)
	case l.NetBoxID != r.NetBoxID:
		return fmt.Sprintf("link #%d, of %s, is to another NetBox object since", l.ID, op.Object)
	case l.Follows != r.Follows:
		return fmt.Sprintf("link #%d, of %s, follows something else since", l.ID, op.Object)
	}
	return ""
}

// recordedLink is a link as a plan's report recorded it.
type recordedLink struct {
	NetBoxID int64
	Follows  store.Follows
}

// reportLinks reads the links a plan's report recorded, by their IDs: each
// object's, as links --output json gives it.
func reportLinks(report json.RawMessage) (map[int64]recordedLink, error) {
	var r struct {
		Objects []struct {
			Link *struct {
				ID       int64         `json:"id"`
				NetBoxID *int64        `json:"netbox_id"`
				Follows  store.Follows `json:"follows"`
			} `json:"link"`
		} `json:"objects"`
	}
	if err := json.Unmarshal(report, &r); err != nil {
		return nil, err
	}
	out := map[int64]recordedLink{}
	for _, o := range r.Objects {
		if o.Link == nil {
			continue
		}
		rl := recordedLink{Follows: o.Link.Follows}
		if o.Link.NetBoxID != nil {
			rl.NetBoxID = *o.Link.NetBoxID
		}
		out[o.Link.ID] = rl
	}
	return out, nil
}

// sameJSON reports whether two JSON texts hold the same value.
func sameJSON(a, b string) bool {
	x, errA := decode([]byte(a))
	y, errB := decode([]byte(b))
	return errA == nil && errB == nil && canonical(x) == canonical(y)
}

// printable quotes s if it holds anything but printable text.
func printable(s string) string {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		return fmt.Sprintf("%q", s)
	}
	return s
}
