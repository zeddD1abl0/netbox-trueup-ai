// Package sync decides what TrueUp does to bring NetBox in step with its
// sources. For now that is what importing, following and unlinking do to the
// links that say which NetBox objects TrueUp manages
// (docs/adr/0037-link-each-netbox-object-once-for-every-target.md); the
// planner joins it in milestone 2's step 22. It does no I/O: commands read
// NetBox and the database, and record what it decides.
package sync

import (
	"fmt"
	"slices"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// Object is an object compared with NetBox, with every one of its
// definitions compared.
type Object struct {
	// Type is its type, and Object its identity as NetBox would hold it,
	// normalized, as JSON (store.Link.Object). Name names it for audit
	// events, such as Dell / PowerEdge R640.
	Type, Object, Name string
	// Outcome is the object's (compare.Object.Outcome), and NetBoxID the
	// NetBox object it matches, or 0.
	Outcome  compare.Outcome
	NetBoxID int64
	// Definitions are what each of its definitions would be followed by, in
	// their columns' order: its source and file, or identity.
	Definitions []store.Follows
}

// Linked is a link, with the name of its object for audit events.
type Linked struct {
	Link store.Link
	Name string
}

// Action is what a command does with an object, or did. Its values are part
// of the CLI's JSON output.
type Action string

// The actions.
const (
	// ActionLinked is a link added: an object NetBox has managed from now
	// on, or a request whose object NetBox has now linked.
	ActionLinked Action = "linked"
	// ActionRequested is a request added, for a plan to create the object.
	ActionRequested Action = "requested"
	// ActionAlreadyLinked and ActionAlreadyRequested are an object managed
	// already, left as it was.
	ActionAlreadyLinked    Action = "already_linked"
	ActionAlreadyRequested Action = "already_requested"
	// ActionSwitched is a link or request that follows something else now.
	ActionSwitched Action = "switched"
	// ActionAlready is a link or request that follows what was asked
	// already.
	ActionAlready Action = "already"
	// ActionUnlinked is a link removed, and ActionWithdrawn a request.
	ActionUnlinked  Action = "unlinked"
	ActionWithdrawn Action = "withdrawn"
	// ActionNotLinked is an object follow leaves out, since nothing links
	// or requests it: follow switches only what is managed already.
	ActionNotLinked Action = "not_linked"
	// ActionRefused is an object left as it was, for the reason the
	// decision gives.
	ActionRefused Action = "refused"
)

// Why says why an object was refused, or what else is worth knowing of one
// left as it was. Its values are part of the CLI's JSON output.
type Why string

// The reasons.
const (
	// WhyConflict is an object in conflict, for the reasons its comparison
	// gives.
	WhyConflict Why = "conflict"
	// WhySeveralSources is an object that several sources define, so that
	// which one it is to follow needs choosing: Decision.Sources names them.
	WhySeveralSources Why = "several_sources"
	// WhyFollowsOther is an object managed already, following another
	// definition than those compared, or NetBox: Decision.Link says what.
	WhyFollowsOther Why = "follows_other"
	// WhyLinkedElsewhere is an object whose definition is followed by a link
	// to another NetBox object than it matches now, or matches none.
	WhyLinkedElsewhere Why = "linked_elsewhere"
	// WhyTwoLinks is an object that two links claim, its NetBox object's
	// and its definition's: Decision.Others gives them.
	WhyTwoLinks Why = "two_links"
	// WhyNotMatched is a linked object whose definition, in the source to
	// follow, matches another NetBox object, or none.
	WhyNotMatched Why = "not_matched"
	// WhyInNetBox is a request follow switched, or found following the
	// definition already, whose object NetBox has now: importing it from the
	// source it follows links it.
	WhyInNetBox Why = "in_netbox"
	// WhyRequestNotNetBox is a request asked to follow NetBox, which would
	// leave a plan nothing to create it from.
	WhyRequestNotNetBox Why = "request_not_netbox"
	// WhyDefinitionFollowed is a switch to a definition another link or
	// request follows now, which stays as it is: Decision.Others gives it.
	// WhyDefinitionMoving is one whose other link this follow switches
	// away: running follow again takes it.
	WhyDefinitionFollowed Why = "definition_followed"
	WhyDefinitionMoving   Why = "definition_moving"
	// WhyInBranch is a request linked in a branch, which alone holds its
	// object: the target, main, sees the request it was, and leaves it as
	// it is (store.LinksIn).
	WhyInBranch Why = "in_branch"
)

// Decision is what a command does with one object.
type Decision struct {
	Action Action
	// Why is why it was refused, or what else is worth knowing of one left
	// as it was, or "".
	Why Why
	// Link is the object's link or request as the decision leaves it, or
	// the zero Link if it has none.
	Link store.Link
	// Change is the change to make, or nil if there is none.
	Change *store.LinkChange
	// Sources are the sources that define the object, for
	// WhySeveralSources, and Others the links that claim it, for
	// WhyTwoLinks.
	Sources []string
	Others  []store.Link
}

// linkIndex finds a NetBox's links by their NetBox object, by what they
// follow, and by their object's identity.
type linkIndex struct {
	byObject   map[objectID]store.Link
	byFollows  map[followed]store.Link
	byIdentity map[identity][]store.Link
}

type objectID struct {
	typ string
	id  int64
}

type followed struct {
	typ     string
	follows store.Follows
}

type identity struct {
	typ, object string
}

func indexLinks(links []store.Link) linkIndex {
	ix := linkIndex{byObject: map[objectID]store.Link{}, byFollows: map[followed]store.Link{}, byIdentity: map[identity][]store.Link{}}
	for _, l := range links {
		if !l.Requested() {
			ix.byObject[objectID{l.ObjectType, l.NetBoxID}] = l
		}
		if !l.Follows.NetBox() {
			ix.byFollows[followed{l.ObjectType, l.Follows}] = l
		}
		k := identity{l.ObjectType, l.Object}
		ix.byIdentity[k] = append(ix.byIdentity[k], l)
	}
	return ix
}

// claiming returns the links that claim an object: its NetBox object's, and
// those that follow one of its definitions, each once, in that order.
func (ix linkIndex) claiming(o Object) []store.Link {
	var found []store.Link
	add := func(l store.Link) {
		if !slices.ContainsFunc(found, func(f store.Link) bool { return f.ID == l.ID }) {
			found = append(found, l)
		}
	}
	if o.NetBoxID != 0 {
		if l, ok := ix.byObject[objectID{o.Type, o.NetBoxID}]; ok {
			add(l)
		}
	}
	for _, f := range o.Definitions {
		if l, ok := ix.byFollows[followed{o.Type, f}]; ok {
			add(l)
		}
	}
	return found
}

func (o Object) check() error {
	switch {
	case len(o.Definitions) == 0:
		return fmt.Errorf("%s has no definitions", o.Name)
	case o.Outcome == compare.Candidate && o.NetBoxID <= 0:
		return fmt.Errorf("%s is a candidate, but matches no NetBox object", o.Name)
	case o.Outcome == compare.Absent && o.NetBoxID != 0:
		return fmt.Errorf("%s is absent, but matches NetBox's #%d", o.Name, o.NetBoxID)
	case o.Outcome != compare.Candidate && o.Outcome != compare.Absent && o.Outcome != compare.Conflict:
		return fmt.Errorf("%s has the outcome %q", o.Name, o.Outcome)
	}
	for _, f := range o.Definitions {
		if f.NetBox() {
			return fmt.Errorf("%s has a definition of no source", o.Name)
		}
	}
	return nil
}

// Import decides what importing objects does, given a NetBox's links as
// they are, an object at a time, in the objects' order:
//
//   - an object not managed is linked if it is a candidate, requested if it
//     is absent, and refused if it is a conflict, or if several sources
//     define it, since which definition it is to follow is the person's to
//     choose;
//   - a request whose object is a candidate now is linked in place;
//   - any other object managed already is left as it is: a link or request
//     follows what it follows until a person switches it.
//
// An object is managed when a link is to its NetBox object, a link or
// request follows one of its definitions, or one recorded its identity,
// unless another object claims that one by its NetBox object or a
// definition (claimAll): such as one that follows another source's
// definition, not compared, or a file since moved, which must not get a
// second. Found by its identity alone, it is left as it is; two claiming one
// object are refused. It returns an error, deciding nothing, for an object
// that isn't as compare gives one.
func Import(objects []Object, links []store.Link) ([]Decision, error) {
	ix := indexLinks(links)
	claims, _, err := ix.claimAll(objects)
	if err != nil {
		return nil, err
	}
	out := make([]Decision, len(objects))
	for i, o := range objects {
		c := claims[i]
		switch {
		case len(c.links) > 1:
			out[i] = Decision{Action: ActionRefused, Why: WhyTwoLinks, Others: c.links}
		case len(c.links) == 1:
			out[i] = importManaged(o, c.links[0], c.byIdentity)
		default:
			out[i] = importNew(o)
		}
	}
	return out, nil
}

// Claims returns the links and requests that claim each object, by the one
// rule that importing and following use (claimAll): the link to its NetBox
// object, those that follow one of its definitions, and those that recorded
// its identity, unless another of the objects claims that one by its NetBox
// object or a definition. compare compares an object that one link claims
// as that link's (docs/adr/0038-compare-linked-objects-by-id.md); two or
// more claiming one object make it a conflict. One link can claim several
// objects, such as the object its definition defines now and the one its
// NetBox object still is. It returns an error for an object that isn't as
// compare gives one.
func Claims(objects []Object, links []store.Link) ([][]store.Link, error) {
	claims, _, err := indexLinks(links).claimAll(objects)
	if err != nil {
		return nil, err
	}
	out := make([][]store.Link, len(objects))
	for i, c := range claims {
		out[i] = c.links
	}
	return out, nil
}

// claim is what claims an object: links, and whether they were found by
// the identity they recorded alone.
type claim struct {
	links      []store.Link
	byIdentity bool
}

// claimAll returns what claims each object: the link to its NetBox object,
// the links and requests that follow its definitions, and those that
// recorded its identity, but for any of the last that another object claims
// by its NetBox object or a definition, which are that object's, since a
// recorded identity can be stale, as when a file now defines another model.
// More than one is two links claiming one object, which a command refuses.
// It also returns, by link ID, the object that claims each link by its
// NetBox object.
func (ix linkIndex) claimAll(objects []Object) ([]claim, map[int64]int, error) {
	claims := make([]claim, len(objects))
	owner, byNetBoxID := map[int64]int{}, map[int64]int{}
	for i, o := range objects {
		if err := o.check(); err != nil {
			return nil, nil, err
		}
		claims[i].links = ix.claiming(o)
		if l, ok := ix.byObject[objectID{o.Type, o.NetBoxID}]; ok && o.NetBoxID != 0 {
			byNetBoxID[l.ID] = i
		}
		for _, l := range claims[i].links {
			if _, ok := owner[l.ID]; !ok {
				owner[l.ID] = i
			}
		}
	}
	for i, o := range objects {
		primary := len(claims[i].links) > 0
		for _, l := range ix.byIdentity[identity{o.Type, o.Object}] {
			if j, ok := owner[l.ID]; ok && j != i {
				continue
			}
			if !slices.ContainsFunc(claims[i].links, func(c store.Link) bool { return c.ID == l.ID }) {
				claims[i].links = append(claims[i].links, l)
			}
		}
		claims[i].byIdentity = !primary && len(claims[i].links) > 0
	}
	return claims, byNetBoxID, nil
}

// importManaged decides what importing an object that a link or request
// claims does. One found by its identity alone, which follows a definition
// this import didn't compare, such as another source's or a file since
// moved, is left as it is: what that definition defines now isn't known
// here, so its identity may be stale. follow switches it.
func importManaged(o Object, l store.Link, byIdentity bool) Decision {
	if l.InOtherBranch() {
		return Decision{Action: ActionAlreadyRequested, Why: WhyInBranch, Link: l}
	}
	if l.Requested() {
		switch {
		case byIdentity:
			return Decision{Action: ActionAlreadyRequested, Why: WhyFollowsOther, Link: l}
		case o.Outcome == compare.Candidate:
			linked := l
			linked.NetBoxID, linked.Object = o.NetBoxID, o.Object
			return Decision{Action: ActionLinked, Link: linked, Change: &store.LinkChange{Link: linked, Name: o.Name}}
		}
		d := Decision{Action: ActionAlreadyRequested, Link: l}
		if o.Outcome == compare.Conflict {
			d.Why = WhyConflict
		}
		// Its file defines another object than it recorded, such as a model
		// renamed upstream: the request records what it would create now, so
		// that it is chosen, and found, as that.
		if l.Object != o.Object {
			refreshed := l
			refreshed.Object = o.Object
			d.Link, d.Change = refreshed, &store.LinkChange{Link: refreshed, Name: o.Name}
		}
		return d
	}
	d := Decision{Action: ActionAlreadyLinked, Link: l}
	switch {
	case o.Outcome == compare.Conflict:
		d.Why = WhyConflict
	case l.NetBoxID != o.NetBoxID:
		d.Why = WhyLinkedElsewhere
	case !slices.Contains(o.Definitions, l.Follows):
		d.Why = WhyFollowsOther
	}
	return d
}

// importNew decides what importing an object nothing claims does.
func importNew(o Object) Decision {
	if o.Outcome == compare.Conflict {
		return Decision{Action: ActionRefused, Why: WhyConflict}
	}
	var sources []string
	for _, f := range o.Definitions {
		if !slices.Contains(sources, f.Source) {
			sources = append(sources, f.Source)
		}
	}
	if len(sources) > 1 || len(o.Definitions) > 1 {
		return Decision{Action: ActionRefused, Why: WhySeveralSources, Sources: sources}
	}
	l := store.Link{ObjectType: o.Type, NetBoxID: o.NetBoxID, Follows: o.Definitions[0], Object: o.Object}
	action := ActionLinked
	if o.Outcome == compare.Absent {
		action = ActionRequested
	}
	return Decision{Action: action, Link: l, Change: &store.LinkChange{Link: l, Name: o.Name}}
}

// Follow decides what following one source's definitions does, given the
// objects they define, compared from that source alone, and a NetBox's links
// as they are. Each object must be managed already, and its definition
// match what its link names: a candidate for the linked NetBox object, or
// absent for a request. The link then follows the source's definition. A
// request whose object NetBox has now is switched too, and stays a request,
// which importing from the source then links (WhyInNetBox). An object nothing
// claims is left out (ActionNotLinked); a conflict, and a link whose
// definition matches another NetBox object or none, are refused, even one
// that follows it already.
func Follow(objects []Object, links []store.Link) ([]Decision, error) {
	ix := indexLinks(links)
	claims, byNetBoxID, err := ix.claimAll(objects)
	if err != nil {
		return nil, err
	}
	out := make([]Decision, len(objects))
	for i, o := range objects {
		// A link another object claims by its NetBox object is that
		// object's to switch, though this one's definition is what it
		// follows now, as when the file defines another model upstream.
		c := slices.DeleteFunc(slices.Clone(claims[i].links), func(l store.Link) bool {
			j, ok := byNetBoxID[l.ID]
			return ok && j != i
		})
		switch {
		case len(c) == 0:
			out[i] = Decision{Action: ActionNotLinked}
			continue
		case len(c) > 1:
			out[i] = Decision{Action: ActionRefused, Why: WhyTwoLinks, Others: c}
			continue
		}
		l := c[0]
		matches := len(o.Definitions) == 1 && (l.Requested() && o.Outcome != compare.Conflict || o.Outcome == compare.Candidate && o.NetBoxID == l.NetBoxID)
		switch {
		case matches && l.Follows == o.Definitions[0]:
			d := Decision{Action: ActionAlready, Link: l, Why: stillRequested(l, o)}
			// A request whose file defines another object now records it,
			// as import has it record it; a link only another branch
			// holds, which this target sees as a request, keeps the
			// object it made there, as import leaves it.
			if l.Requested() && !l.InOtherBranch() && l.Object != o.Object {
				refreshed := l
				refreshed.Object = o.Object
				d.Link, d.Change = refreshed, &store.LinkChange{Link: refreshed, Name: o.Name}
			}
			out[i] = d
		case o.Outcome == compare.Conflict || len(o.Definitions) != 1:
			out[i] = Decision{Action: ActionRefused, Why: WhyConflict, Link: l}
		case !matches:
			out[i] = Decision{Action: ActionRefused, Why: WhyNotMatched, Link: l}
		default:
			switched := l
			switched.Follows, switched.Object = o.Definitions[0], o.Object
			out[i] = Decision{Action: ActionSwitched, Link: switched, Change: &store.LinkChange{Link: switched, Name: o.Name}, Why: stillRequested(l, o)}
		}
	}
	refuseTaken(out, links)
	return out, nil
}

// stillRequested says why a request follow leaves requested is worth
// knowing of, or "": NetBox has its object now, which importing from the
// source links; or, for a link only another branch holds, which this target
// sees as a request, that the branch holds it, which importing leaves.
func stillRequested(l store.Link, o Object) Why {
	switch {
	case !l.Requested():
		return ""
	case l.InOtherBranch():
		return WhyInBranch
	case o.Outcome == compare.Candidate:
		return WhyInNetBox
	}
	return ""
}

// refuseTaken refuses each switch to a definition that another link or
// request follows now, which one link at a time can follow: as when files
// move upstream and one now defines what another did. Should this follow
// switch the other away, following again takes it.
func refuseTaken(out []Decision, links []store.Link) {
	holders := map[followed]store.Link{}
	for _, l := range links {
		if !l.Follows.NetBox() {
			holders[followed{l.ObjectType, l.Follows}] = l
		}
	}
	byID := make(map[int64]store.Link, len(links))
	for _, l := range links {
		byID[l.ID] = l
	}
	// First what is refused, so that what still leaves is known.
	taken := map[int]store.Link{}
	for i, d := range out {
		if d.Action != ActionSwitched || d.Link.Follows.NetBox() {
			continue
		}
		if h, ok := holders[followed{d.Link.ObjectType, d.Link.Follows}]; ok && h.ID != d.Link.ID {
			taken[i] = h
		}
	}
	leaving := map[int64]bool{}
	for i, d := range out {
		if _, refused := taken[i]; d.Action == ActionSwitched && !refused {
			leaving[d.Link.ID] = true
		}
	}
	for i, h := range taken {
		why := WhyDefinitionFollowed
		if leaving[h.ID] {
			why = WhyDefinitionMoving
		}
		out[i] = Decision{Action: ActionRefused, Why: why, Link: byID[out[i].Link.ID], Others: []store.Link{h}}
	}
}

// FollowNetBox decides what following NetBox does to links: a link follows
// NetBox, and is left as NetBox has it; a request is refused, since a plan
// would have nothing to create its object from.
func FollowNetBox(links []Linked) []Decision {
	out := make([]Decision, len(links))
	for i, ln := range links {
		l := ln.Link
		switch {
		case l.Requested():
			out[i] = Decision{Action: ActionRefused, Why: WhyRequestNotNetBox, Link: l}
		case l.Follows.NetBox():
			out[i] = Decision{Action: ActionAlready, Link: l}
		default:
			switched := l
			switched.Follows = store.Follows{}
			out[i] = Decision{Action: ActionSwitched, Link: switched, Change: &store.LinkChange{Link: switched, Name: ln.Name}}
		}
	}
	return out
}

// Unlink decides what unlinking does: each link is removed, leaving its
// object in NetBox as it is, and each request withdrawn.
func Unlink(links []Linked) []Decision {
	out := make([]Decision, len(links))
	for i, ln := range links {
		action := ActionUnlinked
		if ln.Link.Requested() {
			action = ActionWithdrawn
		}
		out[i] = Decision{Action: action, Link: ln.Link, Change: &store.LinkChange{Link: ln.Link, Remove: true, Name: ln.Name}}
	}
	return out
}

// Changes returns the changes decisions make, in their order.
func Changes(decisions []Decision) []store.LinkChange {
	var out []store.LinkChange
	for _, d := range decisions {
		if d.Change != nil {
			out = append(out, *d.Change)
		}
	}
	return out
}
