package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// The planner: what a plan writes to NetBox to bring the objects that links
// and requests claim in step with their primary definitions, decided from
// their comparisons alone, with no I/O
// (docs/adr/0040-plan-in-runs-against-main-or-a-branch.md).

// Subject is an object a plan may act for: compared with NetBox, with the
// links and requests that claim it.
type Subject struct {
	// Object is the object as compare.Objects grouped it, with the outcome
	// its links give it (requested, orphaned, or a conflict where two
	// claim it).
	Object compare.Object
	// Results are the comparisons of each of Object's definitions, in the
	// order of Object.Definitions, with their rows; and Follows what a link
	// following each of them follows.
	Results []compare.Result
	Follows []store.Follows
	// Links are the links and requests that claim it.
	Links []store.Link
}

// claimed reports whether links claim the subject: one, or several, which
// make it a conflict, and leave its definitions unmarked (compare.Object's
// Claimed).
func (s *Subject) claimed() bool {
	return s.Object.Claimed || len(s.Links) > 0
}

// NetBoxObject names an object NetBox holds.
type NetBoxObject struct {
	Type string
	ID   int64
}

// PlanInput is what Plan plans from: one reading of NetBox, and the links as
// they were then.
type PlanInput struct {
	Specs []*model.Spec
	// Subjects are the objects compared: those links and requests claim,
	// and those that may be needed, such as a manufacturer NetBox hasn't
	// got, which a device type planned refers to.
	Subjects []Subject
	// Links are every link and request of the NetBox, which say whether an
	// object needed that isn't among Subjects is claimed.
	Links []store.Link
	// Observed are the NetBox objects compared, children included, and
	// ETags the ETag of each, as ETagOf took it from the answer it was read
	// in.
	Observed []compare.Observed
	ETags    map[NetBoxObject]string
	// NoETags are the objects read that NetBox gives no ETag, having
	// neither last_updated nor created (netbox.ErrNoETag); NetBox checks no
	// If-Match when one is written.
	NoETags map[NetBoxObject]bool
}

// OperationKind is what an operation does.
type OperationKind string

const (
	// OpCreate creates an object with a POST of its body.
	OpCreate OperationKind = "create"
	// OpUpdate changes an object with a PATCH of its body, given its ETag.
	OpUpdate OperationKind = "update"
	// OpLink links a request to the NetBox object that has appeared for
	// it, when the plan is applied, writing nothing to NetBox.
	OpLink OperationKind = "link"
)

// PlaceholderKey is the one key of a placeholder: a JSON object that
// stands, in a body, for the ID of the object an earlier operation of the
// plan creates, such as {"$operation": 3}. The executor replaces it with the
// ID that operation's create returned.
const PlaceholderKey = "$operation"

// Placeholder is the placeholder for the object operation seq creates.
func Placeholder(seq int) json.RawMessage {
	return json.RawMessage(`{"` + PlaceholderKey + `":` + strconv.Itoa(seq) + `}`)
}

// Operation is one write, or one link, in a plan.
type Operation struct {
	Kind OperationKind
	// Type is the type of the object written, such as
	// dcim.interfacetemplate.
	Type string
	// Object is the object it acts for, by its index in Plan.Objects; and
	// Path the template's path in it, or nil for the object itself.
	Object int
	Path   compare.Path
	// NetBoxID is the object updated or linked, or 0 for a create.
	NetBoxID int64
	// LinkID is the link or request the operation acts for, that of the
	// object it writes, its templates' writes included, or 0 for a
	// prerequisite no link or request claims, whose create carries the
	// link NewLink to record when it is applied.
	LinkID  int64
	NewLink *store.Follows
	// ETag is the object's ETag, as it was read, for an update or a link;
	// or for an update that follows an earlier update of the same object,
	// ETagFrom is that operation's number, whose answer gives the ETag.
	ETag     string
	ETagFrom int
	// Body is what is sent, with placeholders: nil for a link.
	Body json.RawMessage
	// Changes are the fields an update changes, as compare's rows had
	// them; a create's body is its change.
	Changes []Change
}

// Change is one field an update changes: NetBox's value before, and the
// definition's after.
type Change struct {
	Path          compare.Path
	Before, After model.Value
}

// PlanAction is what a plan does for an object, or why it does nothing.
type PlanAction string

const (
	// PlanCreate creates it: a request's object, or a prerequisite.
	PlanCreate PlanAction = "create"
	// PlanUpdate changes it, or its templates.
	PlanUpdate PlanAction = "update"
	// PlanLink links a request to the object NetBox has now, then updates
	// what differs.
	PlanLink PlanAction = "link"
	// PlanInStep says NetBox holds what its primary defines.
	PlanInStep PlanAction = "in_step"
	// PlanBlocked leaves it out, for Reasons.
	PlanBlocked PlanAction = "blocked"
	// PlanOrphaned, PlanMissing and PlanConflict report it, as compare
	// does: its link's definition has gone, its link's NetBox object has
	// gone, or it is a conflict.
	PlanOrphaned PlanAction = "orphaned"
	PlanMissing  PlanAction = "missing"
	PlanConflict PlanAction = "conflict"
	// PlanFollowsNetBox says its link follows NetBox, so nothing manages it.
	PlanFollowsNetBox PlanAction = "follows_netbox"
	// PlanInBranch leaves it out: its request was linked in another branch,
	// which alone holds its object, and its definition can have one link or
	// request at a time (store.LinksIn).
	PlanInBranch PlanAction = "in_branch"
)

// Planned is what a plan does for one object.
type Planned struct {
	Type     string
	Identity map[string]model.Value
	Action   PlanAction
	// NetBoxID is its NetBox object, or 0 for one to create.
	NetBoxID int64
	// Link is the link or request that claims it, if one does.
	Link *store.Link
	// Definition is the definition it is planned from, and Follows what a
	// link following that definition follows: its primary, or for a
	// prerequisite no link claims, the one chosen.
	Definition *compare.Column
	Follows    *store.Follows
	// Prerequisite says it is created because objects planned need it.
	Prerequisite bool
	// Reasons say why it is blocked.
	Reasons []Reason
	// Operations are its operations' indexes in Plan.Operations.
	Operations []int
	// Subject is its index among PlanInput.Subjects.
	Subject int
}

// ReasonKind is why an object is blocked.
type ReasonKind string

const (
	// ReasonNeeds: it refers to an object NetBox hasn't got, which the plan
	// can't create.
	ReasonNeeds ReasonKind = "needs"
	// ReasonInvalid: NetBox would refuse one of its values.
	ReasonInvalid ReasonKind = "invalid"
	// ReasonRequired: it or a template leaves out a field NetBox
	// requires.
	ReasonRequired ReasonKind = "required"
	// ReasonCreateOnly: it differs in a field NetBox can't change once the
	// object is created.
	ReasonCreateOnly ReasonKind = "create_only"
	// ReasonMappings: NetBox would refuse the front port mappings it would
	// leave.
	ReasonMappings ReasonKind = "mappings"
	// ReasonCycle: its templates refer to each other in a cycle, so none of
	// them can be created first.
	ReasonCycle ReasonKind = "cycle"
	// ReasonNoETag: NetBox gives no ETag for an object it would update or
	// link, so a change made to it meanwhile couldn't be told.
	ReasonNoETag ReasonKind = "no_etag"
)

// Reason is why an object is blocked.
type Reason struct {
	Kind ReasonKind
	// Path is the field or template concerned, or nil.
	Path    compare.Path
	Message string
	// Needs is the object it needs, for ReasonNeeds, by its type and
	// identity, and NeedsLink the link or request that claims that object,
	// if one does.
	Needs     *Needed
	NeedsLink int64
}

// Needed is an object another needs.
type Needed struct {
	Type     string
	Identity map[string]model.Value
}

// PlanResult is a plan: its operations, in the order to apply them, and what
// it does for each object.
type PlanResult struct {
	Operations []Operation
	Objects    []Planned
}

// Plan plans what to write to NetBox for the objects that links and requests
// claim, from their primary definitions' comparisons:
//
//   - a request's object, which NetBox hasn't got, is created, with every
//     field its definition sets, the fields NetBox's import defaults
//     differently from its API's (Field.ImportDefault), and its templates;
//   - a linked object that differs is updated: a PATCH of the managed
//     fields that differ, and of each template's, and the templates only the
//     definition has created;
//   - a request whose object NetBox has now is linked when the plan is
//     applied, and updated as a linked object is;
//   - an object these need that NetBox hasn't got, such as a device type's
//     manufacturer, is created in the same plan, from a definition in the
//     needing object's source, or else the only source that defines it, and
//     linked when it is applied, unless a request claims it already.
//
// Objects come in the order of their types' dependencies (Spec.DependsOn),
// then of the subjects. An object's operations come in the order NetBox
// takes them (findings 1 to 6 of ADR 0040): its own; then the first PATCH of
// each front port whose mappings change, which clears them; then the
// updates of its rear ports, so that a front port created next can map a
// position one adds, unless one refers to a template the plan creates; then
// its templates' creates, each after the templates it refers to; then its
// other templates' updates: such rear ports, then the front ports' mappings,
// then the rest.
//
// An object the plan can't write as NetBox would take it is blocked, with
// its reasons, and so is each object that needs it. Orphaned, missing and
// conflicting objects, and those whose links follow NetBox, are reported.
// It fails, rather than guess, on comparisons that don't hang together.
func Plan(in PlanInput) (PlanResult, error) {
	p, err := newPlanner(in)
	if err != nil {
		return PlanResult{}, err
	}
	return p.plan()
}

// planner holds what Plan works from, and what it has planned so far.
type planner struct {
	in       PlanInput
	specs    map[string]*model.Spec
	observed map[NetBoxObject]model.Object
	// byKey finds a subject by its type and key (compare.Key).
	byKey map[string]int
	// decisions are each subject's, in the subjects' order.
	decisions []decision
	out       PlanResult
	// created gives, by an object's type and key, the operation that
	// creates it.
	created map[string]int
	// dropped are the prerequisites left out, by subject, since every
	// object that needs them is blocked for other reasons.
	dropped map[int]bool
}

// decision is what the plan does for one subject.
type decision struct {
	action  PlanAction
	primary int // index of the result planned from, or -1
	link    *store.Link
	reasons []Reason
	// prerequisite says no link claims it, but objects planned need it,
	// and newLink is the link it gets.
	prerequisite bool
	newLink      *store.Follows
	key          string
	planned      int // index in out.Objects, or -1
	// needs are the subjects it needs that NetBox hasn't got, which the
	// plan creates, with the field that refers to each; neededBy, of a
	// prerequisite, the subjects that need it.
	needs    []need
	neededBy []int
	// built are the reasons its operations were blocked for, in a round
	// that planned a prerequisite it needs, which the next round dropped.
	built []Reason
}

// need is a subject another needs, and the field that refers to it.
type need struct {
	subject int
	field   string
}

func newPlanner(in PlanInput) (*planner, error) {
	p := &planner{
		in: in, specs: map[string]*model.Spec{}, observed: map[NetBoxObject]model.Object{},
		byKey: map[string]int{}, created: map[string]int{}, dropped: map[int]bool{},
	}
	for _, s := range in.Specs {
		p.specs[s.Type] = s
	}
	for _, o := range in.Observed {
		k := NetBoxObject{o.Object.Type, o.ID}
		if _, dup := p.observed[k]; dup {
			return nil, fmt.Errorf("NetBox's %s #%d was observed twice", o.Object.Type, o.ID)
		}
		p.observed[k] = o.Object
	}
	p.decisions = make([]decision, len(in.Subjects))
	for i, s := range in.Subjects {
		if len(s.Results) != len(s.Object.Definitions) || len(s.Follows) != len(s.Results) {
			return nil, fmt.Errorf("%s has %d definitions, %d comparisons and %d follows", describe(s.Object), len(s.Object.Definitions), len(s.Results), len(s.Follows))
		}
		if p.specs[s.Object.Type] == nil {
			return nil, fmt.Errorf("%s has no spec", describe(s.Object))
		}
		k, err := compare.Key(in.Specs, s.Object.Type, s.Object.Identity)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", describe(s.Object), err)
		}
		k = s.Object.Type + " " + k
		if _, dup := p.byKey[k]; dup {
			return nil, fmt.Errorf("%s was compared twice", describe(s.Object))
		}
		p.byKey[k] = i
		p.decisions[i] = decision{primary: -1, key: k, planned: -1}
	}
	return p, nil
}

func (p *planner) plan() (PlanResult, error) {
	for i := range p.in.Subjects {
		if err := p.decide(i); err != nil {
			return PlanResult{}, err
		}
	}
	if err := p.prerequisites(); err != nil {
		return PlanResult{}, err
	}
	order, err := p.typeOrder()
	if err != nil {
		return PlanResult{}, err
	}
	// A prerequisite that every object needing it leaves blocked isn't
	// created: plan again without it. Dropping one blocks nothing more, so
	// this ends.
	start := slices.Clone(p.decisions)
	for round := 0; ; round++ {
		p.out, p.created = PlanResult{}, map[string]int{}
		copy(p.decisions, start)
		for _, typ := range order {
			for i, s := range p.in.Subjects {
				if s.Object.Type != typ {
					continue
				}
				if err := p.planSubject(i); err != nil {
					return PlanResult{}, err
				}
			}
		}
		dropped := false
		for j := range p.decisions {
			d := &p.decisions[j]
			if !d.prerequisite || d.action == PlanBlocked {
				continue
			}
			if !slices.ContainsFunc(d.neededBy, func(by int) bool { return p.decisions[by].action != PlanBlocked }) {
				start[j].action, start[j].prerequisite = "", false
				p.dropped[j], dropped = true, true
				// Without it, they would be blocked for referring to an
				// object the plan doesn't create, rather than why they are.
				for _, by := range d.neededBy {
					if built := p.decisions[by].built; len(built) > 0 {
						start[by].built = built
					}
				}
			}
		}
		if !dropped {
			return p.out, p.checkETags()
		}
		if round > len(p.decisions) {
			return PlanResult{}, errors.New("dropping prerequisites no object needs doesn't end; please report it")
		}
	}
}

// checkETags checks that each update and link has the ETag of its object as
// it was read, or the operation whose answer gives it: an object read
// without one can't be written safely.
func (p *planner) checkETags() error {
	for k, op := range p.out.Operations {
		if op.Kind != OpCreate && op.ETag == "" && op.ETagFrom == 0 {
			return fmt.Errorf("operation %d, the %s of NetBox's %s #%d, has no ETag: it was read without one; please report it", k+1, op.Kind, op.Type, op.NetBoxID)
		}
	}
	return nil
}

// decide decides what the plan does for a subject, before its operations
// are planned: from its outcome, its links and its primary's comparison.
func (p *planner) decide(i int) error {
	s := &p.in.Subjects[i]
	d := &p.decisions[i]
	o := &s.Object
	if !s.claimed() {
		// Not the plan's to manage, unless it is needed: prerequisites
		// decides that.
		return nil
	}
	if len(s.Links) > 0 {
		d.link = &s.Links[0]
	}
	switch o.Outcome {
	case compare.Orphaned:
		d.action = PlanOrphaned
		return nil
	case compare.Missing:
		d.action = PlanMissing
		return nil
	case compare.Conflict:
		d.action = PlanConflict
		return nil
	default:
		// Requested, linked, or a candidate: planned from its primary.
	}
	if len(s.Links) != 1 {
		return fmt.Errorf("%s is claimed by %d links, but isn't a conflict", describe(*o), len(s.Links))
	}
	if s.Links[0].InOtherBranch() {
		d.action = PlanInBranch
		return nil
	}
	d.primary = o.Primary()
	if d.primary < 0 {
		// Its link follows NetBox, or a definition that isn't among those
		// compared, which would be orphaned.
		if !s.Links[0].Follows.NetBox() {
			return fmt.Errorf("%s is claimed by link #%d, which follows none of its definitions, but isn't orphaned", describe(*o), s.Links[0].ID)
		}
		d.action = PlanFollowsNetBox
		return nil
	}
	r := &s.Results[d.primary]
	if !r.Primary || !r.Claimed {
		return fmt.Errorf("%s's primary comparison isn't marked primary", describe(*o))
	}
	l := s.Links[0]
	switch r.Outcome {
	case compare.Absent:
		if !l.Requested() {
			return fmt.Errorf("%s is linked to #%d, but its primary matches nothing", describe(*o), l.NetBoxID)
		}
		d.action = PlanCreate
	case compare.Candidate:
		if !l.Requested() {
			return fmt.Errorf("%s is linked to #%d, but its primary was matched rather than compared with it", describe(*o), l.NetBoxID)
		}
		d.action = PlanLink
	case compare.Linked:
		if l.NetBoxID != r.NetBoxID {
			return fmt.Errorf("%s is linked to #%d, but its primary was compared with #%d", describe(*o), l.NetBoxID, r.NetBoxID)
		}
		d.action = PlanUpdate
		if r.Differences == 0 {
			d.action = PlanInStep
		}
	default:
		return fmt.Errorf("%s's primary is %s, but the object isn't", describe(*o), r.Outcome)
	}
	return nil
}

// prerequisites finds the objects that those planned refer to and NetBox
// hasn't got, and decides, for each, whether the plan creates it or blocks
// the objects that need it.
func (p *planner) prerequisites() error {
	// What each needed object would be created from, by its key, and the
	// subjects that need it.
	type wanted struct {
		subject int      // the needed object's subject, or -1
		chose   int      // the definition chosen, or -1
		by      []int    // the subjects that need it
		path    []string // the field of each that refers to it
		blocked *Reason  // why it can't be created
		needed  Needed
	}
	needs := map[string]*wanted{}
	var order []string
	for i, s := range p.in.Subjects {
		d := &p.decisions[i]
		if d.action != PlanCreate && d.action != PlanUpdate && d.action != PlanLink {
			continue
		}
		r := &s.Results[d.primary]
		for _, u := range r.Unresolved {
			if len(u.Candidates) > 0 {
				// compare makes such a comparison a conflict, which isn't
				// planned.
				return fmt.Errorf("%s's %s refers to %s, which NetBox holds %d of, but it isn't a conflict", describe(s.Object), u.Field, refText(u.Ref), len(u.Candidates))
			}
			k, err := compare.Key(p.in.Specs, u.Ref.Type, u.Ref.Key)
			if err != nil {
				return fmt.Errorf("%s's %s: %w", describe(s.Object), u.Field, err)
			}
			k = u.Ref.Type + " " + k
			n, ok := needs[k]
			if !ok {
				n = &wanted{subject: -1, chose: -1, needed: Needed{Type: u.Ref.Type, Identity: u.Ref.Key}}
				if j, found := p.byKey[k]; found {
					n.subject = j
					n.needed.Identity = p.in.Subjects[j].Object.Identity
				}
				needs[k] = n
				order = append(order, k)
			}
			n.by = append(n.by, i)
			n.path = append(n.path, u.Field)
		}
	}
	for _, k := range order {
		n := needs[k]
		what := objectText(n.needed.Type, n.needed.Identity)
		// No link the plan covers claims it, but one it doesn't may, such
		// as a request following a source not read: creating it would link
		// it twice.
		if n.subject < 0 || !p.in.Subjects[n.subject].claimed() {
			if l, ok := p.claimedOutside(n.needed); ok {
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which %s claims, but this plan doesn't cover: plan it too", what, linkText(l)), NeedsLink: l.ID}
				continue
			}
		}
		if n.subject < 0 {
			n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which NetBox hasn't got and no source read defines", what)}
			continue
		}
		s := &p.in.Subjects[n.subject]
		nd := &p.decisions[n.subject]
		if s.claimed() {
			switch nd.action {
			case PlanCreate:
				// A request: created as any request is.
			case PlanMissing:
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, whose %s names an object NetBox no longer has", what, linkText(*nd.link)), NeedsLink: nd.link.ID}
			case PlanConflict:
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which is a conflict", what)}
			case PlanOrphaned:
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, whose %s follows a definition that has gone", what, linkText(*nd.link)), NeedsLink: nd.link.ID}
			case PlanInBranch:
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which only branch %s holds", what, nd.link.BranchSchemaID), NeedsLink: nd.link.ID}
			default:
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which NetBox hasn't got", what)}
			}
			if nd.link != nil && n.blocked != nil {
				n.blocked.NeedsLink = nd.link.ID
			}
			continue
		}
		// No link claims it: create it from a definition, chosen for each
		// needing object, which must all agree.
		var chose []int
		for _, by := range n.by {
			c, reason := chooseDefinition(s, p.in.Subjects[by].Results[p.decisions[by].primary].Columns[0].Source)
			if reason != "" {
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, %s", what, reason)}
				break
			}
			chose = append(chose, c)
		}
		if n.blocked != nil {
			continue
		}
		n.chose = chose[0]
		for _, c := range chose[1:] {
			if c != n.chose && !sameCreate(s.Results[c], s.Results[n.chose]) {
				n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which the needing objects' sources define differently (%s and %s): import it from one", what,
					columnText(s.Results[n.chose].Columns[0]), columnText(s.Results[c].Columns[0]))}
				break
			}
		}
		if n.blocked != nil {
			continue
		}
		r := &s.Results[n.chose]
		switch r.Outcome {
		case compare.Absent:
		case compare.Conflict:
			n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which is a conflict", what)}
			continue
		default:
			n.blocked = &Reason{Message: fmt.Sprintf("needs %s, which compare finds %s, not absent", what, r.Outcome)}
			continue
		}
		nd.action, nd.primary, nd.prerequisite = PlanCreate, n.chose, true
		f := s.Follows[n.chose]
		nd.newLink = &f
	}
	for _, k := range order {
		n := needs[k]
		if n.blocked == nil {
			for j, by := range n.by {
				p.decisions[by].needs = append(p.decisions[by].needs, need{subject: n.subject, field: n.path[j]})
				p.decisions[n.subject].neededBy = append(p.decisions[n.subject].neededBy, by)
			}
			continue
		}
		for j, by := range n.by {
			reason := *n.blocked
			reason.Kind = ReasonNeeds
			reason.Path = compare.Path{{Field: n.path[j]}}
			reason.Needs = &Needed{Type: n.needed.Type, Identity: n.needed.Identity}
			p.decisions[by].reasons = append(p.decisions[by].reasons, reason)
		}
	}
	return nil
}

// chooseDefinition chooses, of a needed object's definitions, the one to
// create it from: the needing object's source's, or else the only source's.
// It returns why there is none.
func chooseDefinition(s *Subject, source string) (int, string) {
	var in, all []int
	sources := map[string]bool{}
	for c, r := range s.Results {
		all = append(all, c)
		sources[r.Columns[0].Source] = true
		if r.Columns[0].Source == source {
			in = append(in, c)
		}
	}
	switch {
	case len(in) == 1:
		return in[0], ""
	case len(in) > 1:
		return -1, fmt.Sprintf("which %s defines more than once", source)
	case len(all) == 1:
		return all[0], ""
	case len(sources) == 1:
		return -1, fmt.Sprintf("which %s defines more than once", s.Results[0].Columns[0].Source)
	}
	return -1, "which several sources define, but not the needing object's: import it from one"
}

// sameCreate reports whether two definitions of an object would create
// the same: they set the same fields to the same values.
func sameCreate(a, b compare.Result) bool {
	cells := func(r compare.Result) map[string]model.Value {
		out := map[string]model.Value{}
		for _, row := range r.Rows {
			if len(row.Cells) > 0 && row.Cells[0] != nil {
				out[row.Path.String()] = row.Cells[0]
			}
		}
		return out
	}
	ca, cb := cells(a), cells(b)
	if len(ca) != len(cb) {
		return false
	}
	for k, v := range ca {
		if w, ok := cb[k]; !ok || !model.Equal(v, w) {
			return false
		}
	}
	return true
}

// claimedOutside finds a link or request, of those not among the subjects,
// that recorded the identity of an object needed.
func (p *planner) claimedOutside(n Needed) (store.Link, bool) {
	identity, err := compare.Identity(p.in.Specs, n.Type, n.Identity)
	if err != nil {
		return store.Link{}, false
	}
	raw, err := json.Marshal(identity)
	if err != nil {
		return store.Link{}, false
	}
	for _, l := range p.in.Links {
		if l.ObjectType == n.Type && l.Object == string(raw) {
			return l, true
		}
	}
	return store.Link{}, false
}

// typeOrder orders the subjects' types so that each comes after those it
// depends on.
func (p *planner) typeOrder() ([]string, error) {
	var types []string
	for _, s := range p.in.Subjects {
		if !slices.Contains(types, s.Object.Type) {
			types = append(types, s.Object.Type)
		}
	}
	var order []string
	state := map[string]int{} // 1 visiting, 2 done
	var visit func(typ string) error
	visit = func(typ string) error {
		switch state[typ] {
		case 1:
			return fmt.Errorf("the specs' dependencies run in a cycle through %s", typ)
		case 2:
			return nil
		}
		state[typ] = 1
		if s := p.specs[typ]; s != nil {
			for _, dep := range s.DependsOn {
				if err := visit(dep); err != nil {
					return err
				}
			}
		}
		state[typ] = 2
		if slices.Contains(types, typ) {
			order = append(order, typ)
		}
		return nil
	}
	for _, typ := range types {
		if err := visit(typ); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// planSubject adds what the plan does for a subject, and its operations.
func (p *planner) planSubject(i int) error {
	s := &p.in.Subjects[i]
	d := &p.decisions[i]
	if d.action == "" {
		return nil
	}
	planned := Planned{
		Type: s.Object.Type, Identity: s.Object.Identity, Action: d.action, NetBoxID: s.Object.NetBoxID,
		Link: d.link, Prerequisite: d.prerequisite, Subject: i,
	}
	if d.primary >= 0 {
		c := s.Results[d.primary].Columns[0]
		f := s.Follows[d.primary]
		planned.Definition, planned.Follows = &c, &f
	}
	if d.action == PlanCreate {
		planned.NetBoxID = 0
	}
	idx := len(p.out.Objects)
	d.planned = idx
	switch d.action {
	case PlanCreate, PlanUpdate, PlanLink:
	default:
		p.out.Objects = append(p.out.Objects, planned)
		return nil
	}
	reasons := slices.Clone(d.reasons)
	for _, n := range d.needs {
		nd := &p.decisions[n.subject]
		if nd.action == PlanCreate || p.dropped[n.subject] {
			continue
		}
		ns := &p.in.Subjects[n.subject]
		r := Reason{
			Kind: ReasonNeeds, Path: compare.Path{{Field: n.field}},
			Message: fmt.Sprintf("needs %s, which is blocked", objectText(ns.Object.Type, ns.Object.Identity)),
			Needs:   &Needed{Type: ns.Object.Type, Identity: ns.Object.Identity},
		}
		if nd.link != nil {
			r.NeedsLink = nd.link.ID
		}
		reasons = append(reasons, r)
	}
	var ops []Operation
	switch {
	case len(reasons) > 0:
	case len(d.built) > 0:
		reasons = slices.Clone(d.built)
	default:
		op := &objectPlan{p: p, s: s, d: d, index: idx, base: len(p.out.Operations)}
		var err error
		ops, reasons, err = op.build()
		if err != nil {
			return fmt.Errorf("plan %s: %w", describe(s.Object), err)
		}
		d.built = reasons
	}
	if len(reasons) > 0 {
		planned.Action, planned.Reasons = PlanBlocked, reasons
		d.action = PlanBlocked
		p.out.Objects = append(p.out.Objects, planned)
		return nil
	}
	for k := range ops {
		planned.Operations = append(planned.Operations, len(p.out.Operations)+k)
	}
	if d.action == PlanCreate {
		p.created[d.key] = len(p.out.Operations) + 1
	}
	p.out.Operations = append(p.out.Operations, ops...)
	p.out.Objects = append(p.out.Objects, planned)
	return nil
}

// objectPlan plans one object's operations.
type objectPlan struct {
	p     *planner
	s     *Subject
	d     *decision
	index int // the object's index in Plan.Objects
	base  int // the operations planned before its own
	spec  *model.Spec
	r     *compare.Result
	root  *node
	// netboxID is the object's NetBox ID, or 0 if the plan creates it.
	netboxID int64
	ops      []Operation
	reasons  []Reason
	// createdAt gives, by a template node, its create's operation number.
	createdAt map[*node]int
	// pending are the templates to create, and the template updates.
	pending []*node
}

// node is a part of an object's comparison: the object itself, or one of
// its children, with its presence row and its fields' rows, and its own
// children.
type node struct {
	path   compare.Path
	spec   *model.Spec
	col    *model.Collection
	parent *node
	// presence is the child's row: whether each version has it.
	presence compare.Row
	fields   []compare.Row
	children []*node
	// key is the child's key, as its path has it.
	key map[string]model.Value
}

// defined says the definition has the child; netbox that NetBox does.
func (n *node) defined() bool { return isTrue(n.presence.Cells, 0) }

func (n *node) netbox() bool {
	return len(n.presence.Cells) > 1 && isTrue(n.presence.Cells, len(n.presence.Cells)-1)
}

func isTrue(cells []model.Value, i int) bool {
	b, ok := cells[i].(model.Boolean)
	return ok && bool(b)
}

// tree builds the nodes of a comparison from its rows.
func tree(specs map[string]*model.Spec, s *model.Spec, rows []compare.Row) (*node, error) {
	root := &node{spec: s}
	byPath := map[string]*node{"": root}
	for _, row := range rows {
		n := len(row.Path)
		if n == 0 {
			return nil, errors.New("a row has no path")
		}
		if row.Path[n-1].Key == nil {
			// A field's row: of the object, or of the child its path
			// names before the field.
			parent, ok := byPath[row.Path[:n-1].String()]
			if !ok || n > 1 && parent == root {
				return nil, fmt.Errorf("the row of %s comes before its child's", row.Path)
			}
			parent.fields = append(parent.fields, row)
			continue
		}
		if n < 2 || row.Path[n-2].Key != nil {
			return nil, fmt.Errorf("the row of %s names no collection", row.Path)
		}
		parent, ok := byPath[row.Path[:n-2].String()]
		if !ok {
			return nil, fmt.Errorf("the row of %s comes before its parent's", row.Path)
		}
		col := parent.spec.Collection(row.Path[n-2].Field)
		if col == nil || specs[col.Type] == nil {
			return nil, fmt.Errorf("the row of %s is of a collection %s hasn't got", row.Path, parent.spec.Type)
		}
		child := &node{path: row.Path, spec: specs[col.Type], col: col, parent: parent, presence: row, key: row.Path[n-1].Key}
		// A child defined twice has two rows, which duplicateChildren
		// finds: its fields' rows go to the first.
		k := row.Path.String()
		if _, dup := byPath[k]; !dup {
			byPath[k] = child
		}
		parent.children = append(parent.children, child)
	}
	return root, nil
}

// build plans the object's operations, or says why it is blocked.
func (o *objectPlan) build() ([]Operation, []Reason, error) {
	o.spec = o.p.specs[o.s.Object.Type]
	o.r = &o.s.Results[o.d.primary]
	root, err := tree(o.p.specs, o.spec, o.r.Rows)
	if err != nil {
		return nil, nil, err
	}
	o.root = root
	o.createdAt = map[*node]int{}
	if o.d.action != PlanCreate {
		o.netboxID = o.r.NetBoxID
		if o.netboxID <= 0 {
			return nil, nil, errors.New("its primary matches no NetBox object")
		}
	}

	// 1. Its own operation.
	if err := o.own(); err != nil {
		return nil, nil, err
	}
	// Which templates are created, which updated, and which front ports'
	// mappings are set.
	var creates, updates []*node
	sets := map[*node]bool{}
	for _, c := range o.root.children {
		if c.col.Nested {
			continue
		}
		switch {
		case !c.defined():
		case !c.netbox():
			creates = append(creates, c)
		case c.presence.NetBoxID <= 0:
			// compare makes an object whose template NetBox holds twice a
			// conflict, which isn't planned.
			return nil, nil, fmt.Errorf("NetBox's %s has no ID", c.path)
		default:
			sets[c] = nestedDiffers(c)
			if sets[c] || differs(c) {
				updates = append(updates, c)
			}
		}
	}
	for _, n := range slices.Concat([]*node{o.root}, creates, updates) {
		if err := duplicateChildren(n); err != nil {
			return nil, nil, err
		}
	}

	// 2. The clears of front ports whose mappings change and that NetBox
	// holds some of.
	clears := map[*node]int{}
	for _, c := range updates {
		if !sets[c] || len(o.netboxNested(c)) == 0 {
			continue
		}
		body, err := o.clearBody(c)
		if err != nil {
			return nil, nil, err
		}
		clears[c] = o.add(Operation{
			Kind: OpUpdate, Type: c.spec.Type, Path: c.path, NetBoxID: c.presence.NetBoxID, ETag: o.etag(c.spec.Type, c.presence.NetBoxID, c.path),
			Body: body, Changes: o.clearChanges(c),
		})
	}

	// The updates of the templates mappings refer to, such as rear ports,
	// come before the creates, whose mappings may need the positions they
	// add, unless they refer to a template created; then the sets of
	// mappings, then the rest.
	targets := o.mappingTargets()
	creating := map[*node]bool{}
	for _, c := range creates {
		creating[c] = true
	}
	var early, late, setting, rest []*node
	for _, c := range updates {
		switch {
		case sets[c]:
			setting = append(setting, c)
		case targets[c.spec.Type] && !slices.ContainsFunc(o.refersTo(c), func(r *node) bool { return creating[r] }):
			early = append(early, c)
		case targets[c.spec.Type]:
			late = append(late, c)
		default:
			rest = append(rest, c)
		}
	}
	addUpdates := func(nodes []*node) {
		for _, c := range nodes {
			op := Operation{Kind: OpUpdate, Type: c.spec.Type, Path: c.path, NetBoxID: c.presence.NetBoxID}
			if at, ok := clears[c]; ok {
				op.ETagFrom = at
			} else {
				op.ETag = o.etag(c.spec.Type, c.presence.NetBoxID, c.path)
			}
			o.ops = append(o.ops, op)
		}
	}

	// 3. The updates of templates mappings refer to, as far as they can
	// come first.
	addUpdates(early)

	// 4. The creates, each after what it refers to.
	ordered, cycle := o.createOrder(creates)
	if cycle != nil {
		o.block(ReasonCycle, cycle.path, fmt.Sprintf("%s refers to templates that refer back to it, in a cycle, so none of them can be created first", named(cycle.path)))
		return nil, o.reasons, nil
	}
	for _, c := range ordered {
		o.createdAt[c] = len(o.ops) + o.base + 1
		o.ops = append(o.ops, Operation{Kind: OpCreate, Type: c.spec.Type, Path: c.path})
		o.pending = append(o.pending, c)
	}

	// 5. The other updates.
	addUpdates(slices.Concat(late, setting, rest))

	// What NetBox would refuse of the mappings left.
	o.checkMappings(creates, sets)
	if len(o.reasons) > 0 {
		return nil, o.reasons, nil
	}

	// The bodies, now that every create has its number.
	for k := range o.ops {
		op := &o.ops[k]
		if op.Body != nil || op.Kind == OpLink {
			continue
		}
		n := o.nodeAt(op.Path)
		if n == nil {
			return nil, nil, fmt.Errorf("no template at %s", op.Path)
		}
		var err error
		switch op.Kind {
		case OpCreate:
			op.Body, err = o.createBody(n)
		case OpUpdate:
			op.Body, op.Changes, err = o.updateBody(n, sets[n])
		default:
			// A link has no body.
		}
		if err != nil {
			return nil, nil, err
		}
	}
	if len(o.reasons) > 0 {
		return nil, o.reasons, nil
	}
	for k := range o.ops {
		o.ops[k].Object = o.index
		if o.d.link != nil {
			o.ops[k].LinkID = o.d.link.ID
		}
	}
	return o.ops, nil, nil
}

// own plans the object's own create, link or update.
func (o *objectPlan) own() error {
	switch o.d.action {
	case PlanCreate:
		body, err := o.createBody(o.root)
		if err != nil {
			return err
		}
		o.add(Operation{Kind: OpCreate, Type: o.spec.Type, Body: body, NewLink: o.d.newLink})
	case PlanLink:
		o.add(Operation{
			Kind: OpLink, Type: o.spec.Type, NetBoxID: o.netboxID, ETag: o.etag(o.spec.Type, o.netboxID, nil),
		})
		fallthrough
	case PlanUpdate:
		if !differs(o.root) {
			return nil
		}
		body, changes, err := o.updateBody(o.root, false)
		if err != nil {
			return err
		}
		if body == nil {
			return nil
		}
		o.add(Operation{
			Kind: OpUpdate, Type: o.spec.Type, NetBoxID: o.netboxID, ETag: o.etag(o.spec.Type, o.netboxID, nil),
			Body: body, Changes: changes,
		})
	default:
		// Only creates, links and updates have operations.
	}
	return nil
}

// add adds an operation for the object, and returns its number.
func (o *objectPlan) add(op Operation) int {
	o.ops = append(o.ops, op)
	return o.base + len(o.ops)
}

// block blocks the object, for a reason.
func (o *objectPlan) block(kind ReasonKind, path compare.Path, msg string) {
	o.reasons = append(o.reasons, Reason{Kind: kind, Path: path, Message: msg})
}

// named is how a reason names what it is about, since a plan's text gives
// its message alone, beside the object's name: "it", for the object, or a
// template's path.
func named(path compare.Path) string {
	if len(path) == 0 {
		return "it"
	}
	return path.String()
}

// etag is the ETag of NetBox's object, which the operation at path writes,
// or blocks the object if NetBox gives the object none.
func (o *objectPlan) etag(typ string, id int64, path compare.Path) string {
	k := NetBoxObject{typ, id}
	if o.p.in.NoETags[k] {
		what := named(path)
		if len(path) > 0 {
			what = fmt.Sprintf("%s (#%d)", path, id)
		}
		o.block(ReasonNoETag, path, fmt.Sprintf("NetBox gives %s no ETag, since it has neither last_updated nor created, so a change made to it since it was read couldn't be told; editing it in NetBox gives it one", what))
		return ""
	}
	return o.p.in.ETags[k]
}

// differs reports whether a node has a managed field that differs; its
// children aren't counted.
func differs(n *node) bool {
	return slices.ContainsFunc(n.fields, func(r compare.Row) bool { return r.Managed && r.Differs })
}

// nestedDiffers reports whether a template's nested children, such as a
// front port's mappings, differ where the definition manages them.
func nestedDiffers(n *node) bool {
	for _, c := range n.children {
		if !c.col.Nested {
			continue
		}
		if c.presence.Managed && c.presence.Differs || differs(c) || nestedDiffers(c) {
			return true
		}
	}
	return false
}

// duplicateChildren fails if the object or a template the plan writes has
// two children of one key, such as a front port's mappings of one position,
// which compare refuses in a definition and makes a conflict in NetBox.
func duplicateChildren(n *node) error {
	seen := map[string]bool{}
	for _, c := range n.children {
		k := c.path.String()
		if seen[k] {
			return fmt.Errorf("%s has two rows", c.path)
		}
		seen[k] = true
	}
	return nil
}

// nodeAt finds the node at a path.
func (o *objectPlan) nodeAt(path compare.Path) *node {
	if len(path) == 0 {
		return o.root
	}
	want := path.String()
	var find func(n *node) *node
	find = func(n *node) *node {
		for _, c := range n.children {
			if c.path.String() == want {
				return c
			}
			if f := find(c); f != nil {
				return f
			}
		}
		return nil
	}
	return find(o.root)
}

// netboxNested is NetBox's nested children of a template, such as a front
// port's mappings, by collection, as NetBox gave them.
func (o *objectPlan) netboxNested(n *node) map[string]model.Children {
	obj, ok := o.p.observed[NetBoxObject{n.spec.Type, n.presence.NetBoxID}]
	if !ok {
		return nil
	}
	out := map[string]model.Children{}
	for _, col := range n.spec.Children {
		if !col.Nested {
			continue
		}
		if c, ok := obj.Fields[col.Name].(model.Children); ok && len(c) > 0 {
			out[col.Name] = c
		}
	}
	return out
}

// clearBody is the PATCH that clears a template's nested children.
func (o *objectPlan) clearBody(n *node) (json.RawMessage, error) {
	fields := map[string]model.Value{}
	for _, col := range n.spec.Children {
		if col.Nested {
			fields[col.Name] = model.Children{}
		}
	}
	body, err := n.spec.EncodeAPI(o.p.in.Specs, fields, nil)
	if err != nil {
		// Empty children encode for every spec tree accepts.
		return nil, fmt.Errorf("clear %s: %w; please report it", n.path, err)
	}
	return body, nil
}

// clearChanges records what a clear removes: NetBox's nested children, as
// they were read, which the executor checks again before it clears them.
func (o *objectPlan) clearChanges(n *node) []Change {
	var out []Change
	for _, col := range n.spec.Children {
		if !col.Nested {
			continue
		}
		before := o.netboxNested(n)[col.Name]
		out = append(out, Change{Path: append(slices.Clone(n.path), compare.Step{Field: col.Name}), Before: before, After: model.Children{}})
	}
	return out
}

// mappingTargets are the types that a nested collection's children refer
// to within the object, such as rear port templates: updated before the
// sets that refer to them.
func (o *objectPlan) mappingTargets() map[string]bool {
	out := map[string]bool{}
	for _, col := range o.spec.Children {
		cs := o.p.specs[col.Type]
		if cs == nil {
			continue
		}
		for _, nested := range cs.Children {
			ns := o.p.specs[nested.Type]
			if !nested.Nested || ns == nil {
				continue
			}
			for _, f := range ns.Fields {
				if f.Ref != nil && f.Ref.Within != "" {
					for _, t := range f.Ref.Types {
						out[t] = true
					}
				}
			}
		}
	}
	return out
}

// createOrder orders the templates to create so that each comes after
// those it refers to, ties in the order given; or returns a template whose
// references run in a cycle.
func (o *objectPlan) createOrder(creates []*node) ([]*node, *node) {
	creating := map[*node]bool{}
	for _, c := range creates {
		creating[c] = true
	}
	var order []*node
	state := map[*node]int{}
	var visit func(c *node) *node
	visit = func(c *node) *node {
		switch state[c] {
		case 1:
			return c
		case 2:
			return nil
		}
		state[c] = 1
		for _, dep := range o.refersTo(c) {
			if creating[dep] {
				if cyc := visit(dep); cyc != nil {
					return cyc
				}
			}
		}
		state[c] = 2
		order = append(order, c)
		return nil
	}
	for _, c := range creates {
		if cyc := visit(c); cyc != nil {
			return nil, cyc
		}
	}
	return order, nil
}

// refersTo are the templates a template's definition refers to within the
// object, its nested children's references included.
func (o *objectPlan) refersTo(n *node) []*node {
	var out []*node
	var walk func(m *node)
	walk = func(m *node) {
		for _, row := range m.fields {
			if ref, ok := row.Cells[0].(model.Reference); ok && row.Cells[0] != nil {
				if t := o.within(ref); t != nil {
					out = append(out, t)
				}
			}
		}
		for _, c := range m.children {
			if c.col.Nested && c.defined() {
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// within finds the template a reference within the object refers to, by
// its key, among those the definition has, then those only NetBox has.
func (o *objectPlan) within(ref model.Reference) *node {
	for _, c := range o.root.children {
		if c.spec.Type != ref.Type || c.col.Nested || ref.Key == nil {
			continue
		}
		if sameKey(c.key, ref.Key) {
			return c
		}
	}
	return nil
}

func sameKey(a, b map[string]model.Value) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !model.Equal(v, w) {
			return false
		}
	}
	return true
}

// resolve gives the ID, or the placeholder, of what a reference without an
// ID refers to: the object itself, a template of it, or an object the plan
// creates before it.
func (o *objectPlan) resolve(ref model.Reference) (json.RawMessage, error) {
	if ref.Type == o.spec.Type {
		if at, ok := o.createdSelf(); ok {
			return Placeholder(at), nil
		}
		if o.netboxID != 0 {
			return json.RawMessage(strconv.FormatInt(o.netboxID, 10)), nil
		}
	}
	if t := o.within(ref); t != nil {
		if at, ok := o.createdAt[t]; ok {
			return Placeholder(at), nil
		}
		if t.netbox() && t.presence.NetBoxID != 0 {
			return json.RawMessage(strconv.FormatInt(t.presence.NetBoxID, 10)), nil
		}
		return nil, fmt.Errorf("refers to %s, which neither NetBox nor the plan holds once", refText(ref))
	}
	k, err := compare.Key(o.p.in.Specs, ref.Type, ref.Key)
	if err == nil {
		if at, ok := o.p.created[ref.Type+" "+k]; ok {
			return Placeholder(at), nil
		}
	}
	return nil, fmt.Errorf("refers to %s, which NetBox hasn't got, and the plan doesn't create", refText(ref))
}

// createdSelf is the number of the operation that creates the object
// itself, if the plan creates it.
func (o *objectPlan) createdSelf() (int, bool) {
	if o.d.action == PlanCreate && len(o.ops) > 0 && o.ops[0].Kind == OpCreate && o.ops[0].Path == nil {
		return o.base + 1, true
	}
	return 0, false
}

// createBody is the body that creates the object or a template: every
// field its definition sets, the import's defaults of those it leaves out,
// its parent, and its nested children.
func (o *objectPlan) createBody(n *node) (json.RawMessage, error) {
	fields := o.definedFields(n)
	if n.col != nil && n.col.Parent != "" {
		parent := model.Reference{Type: o.spec.Type, ID: o.netboxID}
		if o.netboxID == 0 {
			parent.Key = o.s.Object.Identity
		}
		fields[n.col.Parent] = parent
	}
	importDefaults(n.spec, fields)
	for _, f := range n.spec.Fields {
		if _, set := fields[f.Name]; !set && f.Required && !f.ReadOnly {
			o.block(ReasonRequired, n.path, fmt.Sprintf("%s leaves out %s, which NetBox requires", named(n.path), f.Name))
		}
	}
	return o.encode(n, fields)
}

// definedFields are the fields a node's definition sets, as its rows have
// them, with its key, and its nested children the definition has.
func (o *objectPlan) definedFields(n *node) map[string]model.Value {
	fields := map[string]model.Value{}
	for _, name := range sortedKeys(n.key) {
		v := n.key[name]
		if err := o.validate(n.spec.Field(name), v); err != nil {
			o.block(ReasonInvalid, n.path, err.Error())
		}
		// Kept when it is refused, so that it isn't reported left out
		// too: nothing blocked is encoded.
		fields[name] = v
	}
	for _, row := range n.fields {
		if row.Cells[0] == nil {
			continue
		}
		name := row.Path[len(row.Path)-1].Field
		if err := o.validate(n.spec.Field(name), row.Cells[0]); err != nil {
			o.block(ReasonInvalid, row.Path, err.Error())
		}
		fields[name] = row.Cells[0]
	}
	for _, c := range n.children {
		if !c.col.Nested || !c.defined() {
			continue
		}
		child := o.definedFields(c)
		importDefaults(c.spec, child)
		set, _ := fields[c.col.Name].(model.Children)
		fields[c.col.Name] = append(set, model.Object{Type: c.spec.Type, Fields: child})
	}
	return fields
}

// sortedKeys are a map's keys, in order.
func sortedKeys(m map[string]model.Value) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// importDefaults adds the defaults NetBox's import gives where they differ
// from its API's, for the writable fields a definition leaves out.
func importDefaults(s *model.Spec, fields map[string]model.Value) {
	for _, f := range s.Fields {
		if _, set := fields[f.Name]; set || f.ReadOnly || f.ImportDefault == nil {
			continue
		}
		fields[f.Name] = f.ImportDefault
	}
}

// validate checks a definition's value as NetBox would, but for choices
// an administrator may have added.
func (o *objectPlan) validate(f *model.Field, v model.Value) error {
	if f == nil {
		return nil
	}
	if f.ReadOnly {
		return fmt.Errorf("%s is read-only", f.Name)
	}
	err := f.Validate(v)
	if errors.Is(err, model.ErrConfigurableChoice) {
		return nil
	}
	return err
}

// updateBody is the PATCH of a node's managed fields that differ, and for a
// template whose nested children change, the whole set: the definition's,
// with NetBox's values of fields it leaves out, and those only NetBox has,
// as NetBox gave them.
func (o *objectPlan) updateBody(n *node, set bool) (json.RawMessage, []Change, error) {
	fields := map[string]model.Value{}
	var changes []Change
	for _, row := range n.fields {
		if !row.Managed || !row.Differs {
			continue
		}
		name := row.Path[len(row.Path)-1].Field
		f := n.spec.Field(name)
		if f == nil {
			return nil, nil, fmt.Errorf("%s has no field %s", n.spec.Type, name)
		}
		if f.CreateOnly {
			o.block(ReasonCreateOnly, row.Path, fmt.Sprintf("%s differs, which NetBox can't change once it is created", name))
			continue
		}
		if err := o.validate(f, row.Cells[0]); err != nil {
			o.block(ReasonInvalid, row.Path, err.Error())
			continue
		}
		fields[name] = row.Cells[0]
		changes = append(changes, Change{Path: row.Path, Before: last(row.Cells), After: row.Cells[0]})
	}
	if set {
		theirs := o.netboxNested(n)
		for _, col := range n.spec.Children {
			if !col.Nested {
				continue
			}
			whole, ch, err := o.wholeSet(n, &col, theirs[col.Name])
			if err != nil {
				return nil, nil, err
			}
			fields[col.Name] = whole
			if len(theirs[col.Name]) == 0 {
				// No clear comes first, as NetBox has none: the set
				// records that, as a clear would.
				path := append(slices.Clone(n.path), compare.Step{Field: col.Name})
				changes = append(changes, Change{Path: path, Before: model.Children{}, After: whole})
			}
			changes = append(changes, ch...)
		}
	}
	if len(fields) == 0 {
		return nil, nil, nil
	}
	body, err := o.encode(n, fields)
	return body, changes, err
}

// wholeSet is the set of a nested collection to send: the definition's
// children, with NetBox's values of the fields each leaves out, then those
// only NetBox has.
func (o *objectPlan) wholeSet(n *node, col *model.Collection, theirs model.Children) (model.Children, []Change, error) {
	cs := o.p.specs[col.Type]
	if cs == nil {
		return nil, nil, fmt.Errorf("%s has no spec", col.Type)
	}
	var set model.Children
	var changes []Change
	used := make([]bool, len(theirs))
	for _, c := range n.children {
		if c.col.Name != col.Name {
			continue
		}
		match := -1
		for k, t := range theirs {
			if !used[k] && sameKey(keyFields(col, t.Fields), c.key) {
				match = k
				break
			}
		}
		if !c.defined() {
			if match >= 0 {
				used[match] = true
				set = append(set, theirs[match])
			}
			continue
		}
		fields := o.definedFields(c)
		if match >= 0 {
			used[match] = true
			for name, v := range theirs[match].Fields {
				if _, set := fields[name]; !set && cs.Field(name) != nil && !cs.Field(name).ReadOnly {
					fields[name] = v
				}
			}
		} else {
			importDefaults(cs, fields)
		}
		set = append(set, model.Object{Type: cs.Type, Fields: fields})
		if c.presence.Managed && c.presence.Differs {
			changes = append(changes, Change{Path: c.path, Before: last(c.presence.Cells), After: c.presence.Cells[0]})
		}
		for _, row := range c.fields {
			if row.Managed && row.Differs {
				changes = append(changes, Change{Path: row.Path, Before: last(row.Cells), After: row.Cells[0]})
			}
		}
	}
	// Every child NetBox has has a row: one held twice, which NetBox's
	// unique constraints don't allow, makes the object a conflict in
	// compare. A set that dropped it would delete it.
	for k, t := range theirs {
		if !used[k] {
			path := append(slices.Clone(n.path), compare.Step{Field: col.Name}, compare.Step{Key: keyFields(col, t.Fields)})
			return nil, nil, fmt.Errorf("NetBox's %s has no row", path)
		}
	}
	return set, changes, nil
}

// keyFields are a child's key fields.
func keyFields(col *model.Collection, fields map[string]model.Value) map[string]model.Value {
	out := make(map[string]model.Value, len(col.Key))
	for _, name := range col.Key {
		out[name] = fields[name]
	}
	return out
}

// encode writes a node's fields as NetBox's API takes them, or blocks the
// object if it can't.
func (o *objectPlan) encode(n *node, fields map[string]model.Value) (json.RawMessage, error) {
	if len(o.reasons) > 0 {
		return nil, nil
	}
	body, err := n.spec.EncodeAPI(o.p.in.Specs, fields, o.resolve)
	if err != nil {
		o.block(ReasonInvalid, n.path, err.Error())
		return nil, nil
	}
	return body, nil
}

// last is a row's last cell: NetBox's, where it has a NetBox column.
func last(cells []model.Value) model.Value {
	if len(cells) < 2 {
		return nil
	}
	return cells[len(cells)-1]
}

// pair is a mapping's rear port and rear position, as NetBox holds it
// unique: the rear port by its NetBox ID, or by the operation that creates
// it.
type pair struct {
	port     string
	position int64
}

// checkMappings blocks the object if NetBox would refuse the mappings the
// plan leaves: a (rear port, rear position) pair held twice, which NetBox
// refuses (PortMappingBase.Meta), or a port's positions fewer than the
// mappings stored when it is changed (FrontPortTemplate.clean,
// RearPortTemplate.clean).
func (o *objectPlan) checkMappings(creates []*node, sets map[*node]bool) {
	creating := map[*node]bool{}
	for _, c := range creates {
		creating[c] = true
	}
	held := map[pair]compare.Path{}
	// The mappings each rear port holds once the plan is applied: those of
	// ports neither cleared nor set, and of those created. A rear port's
	// update may come before the creates, when NetBox checks its positions
	// against fewer (RearPortTemplate.clean), but since no two mappings
	// share a rear position, these outnumber its positions only if one maps
	// a position beyond them, which NetBox's UI and import refuse anyway
	// (PortMappingBase.clean): counting them is stricter, never looser.
	stored := map[string]int{}
	var ports []*node
	for _, written := range []bool{false, true} {
		for _, c := range o.root.children {
			if !c.col.Nested && (creating[c] || sets[c]) == written {
				ports = append(ports, c)
			}
		}
	}
	for _, c := range ports {
		for _, col := range c.spec.Children {
			if !col.Nested {
				continue
			}
			kept := !creating[c] && !sets[c]
			var mappings []map[string]model.Value
			var paths []compare.Path
			switch {
			case kept && c.netbox():
				for _, m := range o.netboxNested(c)[col.Name] {
					mappings = append(mappings, m.Fields)
					paths = append(paths, c.path)
				}
			case kept:
				continue
			default:
				theirs := o.netboxNested(c)[col.Name]
				for _, m := range c.children {
					if m.col.Name != col.Name || !m.defined() {
						continue
					}
					fields := map[string]model.Value{}
					for _, row := range m.fields {
						if row.Cells[0] != nil {
							fields[row.Path[len(row.Path)-1].Field] = row.Cells[0]
						}
					}
					if sets[c] {
						// The fields it leaves out, as NetBox has them, which
						// the set sends (wholeSet).
						if k := slices.IndexFunc(theirs, func(t model.Object) bool { return sameKey(keyFields(&col, t.Fields), m.key) }); k >= 0 {
							for name, v := range theirs[k].Fields {
								if _, set := fields[name]; !set {
									fields[name] = v
								}
							}
						}
					}
					mappings = append(mappings, fields)
					paths = append(paths, m.path)
				}
				if sets[c] {
					// Those only NetBox has, sent back.
					for _, t := range theirs {
						if !slices.ContainsFunc(c.children, func(m *node) bool {
							return m.col.Name == col.Name && m.defined() && sameKey(keyFields(&col, t.Fields), m.key)
						}) {
							mappings = append(mappings, t.Fields)
							paths = append(paths, c.path)
						}
					}
				}
			}
			for k, m := range mappings {
				pr, ok := o.pairOf(m)
				if !ok {
					continue
				}
				if at, dup := held[pr]; dup {
					o.block(ReasonMappings, paths[k], fmt.Sprintf("%s maps a rear port position that %s maps too, which NetBox refuses", named(paths[k]), at))
					continue
				}
				held[pr] = paths[k]
				if kept || creating[c] {
					stored[pr.port]++
				}
			}
			// A front port whose positions drop, but whose mappings stay.
			if kept && c.netbox() {
				if positions, ok := o.newPositions(c); ok && int64(len(mappings)) > positions {
					o.block(ReasonMappings, c.path, fmt.Sprintf("the positions of %s would drop to %d, below the %d mappings it keeps", named(c.path), positions, len(mappings)))
				}
			}
		}
	}
	targets := o.mappingTargets()
	for _, c := range o.root.children {
		if c.col.Nested || !c.netbox() || c.presence.NetBoxID == 0 || !targets[c.spec.Type] {
			continue
		}
		positions, ok := o.newPositions(c)
		if !ok {
			continue
		}
		if n := stored[idPort(c.presence.NetBoxID)]; int64(n) > positions {
			o.block(ReasonMappings, c.path, fmt.Sprintf("the positions of %s would drop to %d, below the %d mappings of it that stay", named(c.path), positions, n))
		}
	}
}

// newPositions is a template's positions after the plan, where the plan
// changes them.
func (o *objectPlan) newPositions(n *node) (int64, bool) {
	for _, row := range n.fields {
		if row.Path[len(row.Path)-1].Field == "positions" && row.Managed && row.Differs {
			if v, ok := row.Cells[0].(model.Integer); ok {
				return int64(v), true
			}
		}
	}
	return 0, false
}

// pairOf is a mapping's rear port and rear position.
func (o *objectPlan) pairOf(m map[string]model.Value) (pair, bool) {
	ref, ok := m["rear_port"].(model.Reference)
	if !ok {
		return pair{}, false
	}
	position := int64(1)
	if v, ok := m["rear_port_position"].(model.Integer); ok {
		position = int64(v)
	}
	if ref.ID != 0 {
		return pair{idPort(ref.ID), position}, true
	}
	t := o.within(ref)
	if t == nil {
		return pair{}, false
	}
	if t.netbox() && t.presence.NetBoxID != 0 {
		return pair{idPort(t.presence.NetBoxID), position}, true
	}
	return pair{"new " + t.path.String(), position}, true
}

func idPort(id int64) string { return "#" + strconv.FormatInt(id, 10) }

// describe names an object in an error.
func describe(o compare.Object) string {
	return objectText(o.Type, o.Identity)
}

// objectText names an object by its type and identity.
func objectText(typ string, identity map[string]model.Value) string {
	return compare.Path{{Field: typ}, {Key: identity}}.String()
}

// refText names what a reference refers to.
func refText(r model.Reference) string {
	if r.ID != 0 {
		return fmt.Sprintf("%s #%d", r.Type, r.ID)
	}
	return objectText(r.Type, r.Key)
}

// columnText names a definition.
func columnText(c compare.Column) string {
	if c.Path != "" {
		return c.Source + " (" + c.Path + ")"
	}
	return c.Source
}

// linkText names a link or request.
func linkText(l store.Link) string {
	if l.Requested() {
		return fmt.Sprintf("request #%d", l.ID)
	}
	return fmt.Sprintf("link #%d", l.ID)
}
