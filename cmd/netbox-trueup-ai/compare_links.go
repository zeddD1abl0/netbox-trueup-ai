package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/format"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// compare compares the objects that links and requests claim as theirs
// (docs/adr/0038-compare-linked-objects-by-id.md): an object one link
// claims, by the rule import and follow claim by (sync.Claims), is compared
// with the NetBox object the link names, by its ID, and only the definition
// the link follows, its primary, manages its fields. import and follow
// compare by identity alone, as step 19 settled, and don't read links here.

// The reasons a link or request is orphaned: the definition it follows isn't
// among its source's. Their values are part of the CLI's JSON output.
const (
	// orphanSourceNotConfigured is a source that the configuration no longer
	// has.
	orphanSourceNotConfigured = "source_not_configured"
	// orphanFileGone is a file that the source read no longer has, or that
	// defines no object of the link's type now.
	orphanFileGone = "file_gone"
	// orphanFileInvalid is a file that the source has, but that doesn't
	// read, or a file in a directory the source couldn't read: its problems
	// are listed with the source's.
	orphanFileInvalid = "file_invalid"
	// orphanIdentityGone is a definition the format derives, such as a
	// manufacturer that devicetype-library names, that the source no longer
	// derives, as when it is renamed upstream.
	orphanIdentityGone = "identity_gone"
	// orphanSeveralDefinitions is a file that defines more than one object
	// of the link's type now, so that which one is followed can't be told.
	orphanSeveralDefinitions = "several_definitions"
)

// compareFlags is what a definition is compared as, from the link that
// claims its object, if one does (compare.Definition).
type compareFlags struct {
	claimed, primary bool
	linked           int64
}

// linksCompared is what compare knows of the links and requests of the
// NetBox it compares with.
type linksCompared struct {
	// all are every one of them, which claim objects.
	all []store.Link
	// primary gives, by link ID, where its primary definition is among the
	// sources read, and orphaned why it isn't there. Neither names a link
	// that follows NetBox, nor one whose source is configured but wasn't
	// compared or couldn't be read, which compare can't tell of.
	primary  map[int64]definitionAt
	orphaned map[int64]string
	// shown says, by link ID, which compare shows even when they claim no
	// object compared: those of the sources read, and, when no source is
	// named, those of sources no longer configured and those that follow
	// NetBox. A selection shows only those it chooses
	// by the object each recorded (chooseByRecorded).
	shown map[int64]bool
}

// readLinks returns the links and requests of the NetBox with the URL that
// links are recorded by, as the client gives it, and how many others record
// for other URLs, which compare leaves out, as links does.
func readLinks(ctx context.Context, db store.Store, url string) ([]store.Link, int, error) {
	all, err := db.Links(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("read links: %w", err)
	}
	var mine []store.Link
	for _, l := range all {
		if l.NetBoxURL == url {
			mine = append(mine, l)
		}
	}
	return mine, len(all) - len(mine), nil
}

// locateLinks finds, among the definitions of the sources compared, the
// primary definition of each link that follows one: by its file, or for a
// definition the format derives, by its identity, as the link names it.
// configured are the sources the configuration has, and every says that no
// source was named, so that every one of them is compared.
func locateLinks(links []store.Link, configured []config.Source, every bool, compared []sourceCompared) linksCompared {
	lc := linksCompared{all: links, primary: map[int64]definitionAt{}, orphaned: map[int64]string{}, shown: map[int64]bool{}}
	type fileKey struct{ typ, path string }
	type derivedKey struct{ typ, identity string }
	read := map[string]int{}
	files := make([]map[fileKey][]int, len(compared))
	derived := make([]map[derivedKey][]int, len(compared))
	invalid := make([]map[string]bool, len(compared))
	for j, sc := range compared {
		if sc.row.Version == nil {
			continue
		}
		read[sc.row.Name] = j
		files[j], derived[j], invalid[j] = map[fileKey][]int{}, map[derivedKey][]int{}, map[string]bool{}
		for i, d := range sc.rows {
			if d.Path != "" {
				files[j][fileKey{d.ObjectType, d.Path}] = append(files[j][fileKey{d.ObjectType, d.Path}], i)
			} else {
				derived[j][derivedKey{d.ObjectType, d.Identity}] = append(derived[j][derivedKey{d.ObjectType, d.Identity}], i)
			}
		}
		for _, p := range sc.row.Problems {
			if p.Severity == string(format.Error) && p.Path != nil {
				invalid[j][*p.Path] = true
			}
		}
	}
	isConfigured := map[string]bool{}
	for _, s := range configured {
		isConfigured[s.Name] = true
	}
	for _, l := range links {
		f := l.Follows
		if f.NetBox() {
			lc.shown[l.ID] = every
			continue
		}
		j, ok := read[f.Source]
		switch {
		case !isConfigured[f.Source]:
			lc.orphaned[l.ID], lc.shown[l.ID] = orphanSourceNotConfigured, every
			continue
		case !ok:
			// Not compared, or not read: what it holds isn't known here.
			continue
		}
		lc.shown[l.ID] = true
		var at []int
		if f.Path != "" {
			at = files[j][fileKey{l.ObjectType, f.Path}]
		} else {
			at = derived[j][derivedKey{l.ObjectType, f.Identity}]
		}
		switch {
		case len(at) == 1:
			lc.primary[l.ID] = definitionAt{j, at[0]}
		case len(at) > 1:
			lc.orphaned[l.ID] = orphanSeveralDefinitions
		case f.Path == "":
			lc.orphaned[l.ID] = orphanIdentityGone
		case underInvalid(invalid[j], f.Path):
			lc.orphaned[l.ID] = orphanFileInvalid
		default:
			lc.orphaned[l.ID] = orphanFileGone
		}
	}
	return lc
}

// underInvalid reports whether a file, or a directory above it, is one the
// source's errors name: one that doesn't read, or that the source left out,
// such as a manufacturer's directory devicetype-library couldn't read.
func underInvalid(invalid map[string]bool, file string) bool {
	for p := file; p != "." && p != "/" && p != ""; p = path.Dir(p) {
		if invalid[p] {
			return true
		}
	}
	return false
}

// chooseByRecorded chooses, for a selection, the links and requests it names
// by the object each recorded, as unlink chooses them, of those compare
// shows; adds the primary definition of each, which may define another
// object now, such as a model renamed upstream, to its source's chosen, with
// a device type's manufacturer, as --model compares it; and returns the
// names given that one of them records, which aren't unknown.
func (lc *linksCompared) chooseByRecorded(specs []*model.Spec, sel compareSelection, compared []sourceCompared) (map[string]bool, error) {
	chosen, _, err := chooseLinks(specs, lc.all, nil, sel)
	if err != nil {
		return nil, err
	}
	shown := map[int64]bool{}
	known := map[string]bool{}
	name, err := normalizer(specs, "dcim.manufacturer", "name")
	if err != nil {
		return nil, err
	}
	modelName, err := normalizer(specs, "dcim.devicetype", "model")
	if err != nil {
		return nil, err
	}
	add := map[int]map[int]bool{}
	for _, c := range chosen {
		if !lc.shown[c.Link.ID] {
			continue
		}
		shown[c.Link.ID] = true
		manufacturer, m := identityCells(c.Link.ObjectType, c.identity)
		known["manufacturer\x00"+name(manufacturer)] = true
		if c.Link.ObjectType == "dcim.devicetype" {
			known["model\x00"+modelName(m)] = true
		}
		if at, ok := lc.primary[c.Link.ID]; ok {
			if add[at.source] == nil {
				add[at.source] = map[int]bool{}
			}
			add[at.source][at.index] = true
		}
	}
	lc.shown = shown
	// A device type's manufacturer comes with it, from every source that
	// defines it, as with --model.
	makers := map[string]bool{}
	for j, more := range add {
		for i := range more {
			if d := compared[j].rows[i]; d.ObjectType == "dcim.devicetype" && d.Manufacturer != "" {
				makers[name(d.Manufacturer)] = true
			}
		}
	}
	for j := range compared {
		for i, d := range compared[j].rows {
			if d.ObjectType == "dcim.manufacturer" && makers[name(d.Manufacturer)] {
				if add[j] == nil {
					add[j] = map[int]bool{}
				}
				add[j][i] = true
			}
		}
	}
	for j, more := range add {
		sc := &compared[j]
		for _, i := range sc.chosen {
			more[i] = true
		}
		sc.chosen = sc.chosen[:0]
		for i := range sc.rows {
			if more[i] {
				sc.chosen = append(sc.chosen, i)
			}
		}
	}
	return known, nil
}

// knownName reports whether a name that no source read defines is one that
// a chosen link or request recorded: of its manufacturer, or for a model,
// of a device type of one of the manufacturers --manufacturer names.
func knownName(u unknownName, known map[string]bool) bool {
	if u.flag == "manufacturer" {
		return known["manufacturer\x00"+u.name]
	}
	return known["model\x00"+u.name]
}

// linkClaims is what claims the objects compared, and what compare
// compares them as.
type linkClaims struct {
	// byGroup are the links and requests that claim each group, by its
	// index, of those compared.
	byGroup map[int][]store.Link
	// lone are the links and requests compare shows that claim no object it
	// compares: orphaned, or following NetBox, each shown alone.
	lone []store.Link
}

// groupObject is a group of definitions, as sync claims it, from its
// definitions' unique values and their matching with NetBox.
func groupObject(specs []*model.Spec, compared []sourceCompared, g []definitionAt, matched func(definitionAt) (compare.Result, bool)) (sync.Object, error) {
	first := compared[g[0].source].unique[g[0].index]
	identity, err := compare.Identity(specs, first.Object.Type, first.Identity)
	if err != nil {
		return sync.Object{}, fmt.Errorf("compare with NetBox: %s's definition %s: %w", first.Source, compared[g[0].source].rows[g[0].index].DefinitionKey, err)
	}
	raw, err := json.Marshal(identity)
	if err != nil {
		return sync.Object{}, fmt.Errorf("write the identity of %s: %w", objectName(first.Object.Type, identity), err)
	}
	o := sync.Object{Type: first.Object.Type, Object: string(raw), Name: auditName(first.Object.Type, identity), Outcome: compare.Absent}
	conflict := false
	for _, d := range g {
		r, ok := matched(d)
		if !ok {
			return sync.Object{}, fmt.Errorf("compare with NetBox: %s wasn't matched with NetBox; please report it", compared[d.source].rows[d.index].DefinitionKey)
		}
		conflict = conflict || r.Outcome == compare.Conflict
		if r.NetBoxID != 0 {
			o.NetBoxID = r.NetBoxID
		}
		key := compared[d.source].rows[d.index].DefinitionKey
		f := store.Follows{Source: compared[d.source].row.Name, Path: key.Path}
		if key.Path == "" {
			f.Identity = key.Identity
		}
		o.Definitions = append(o.Definitions, f)
	}
	switch {
	case conflict:
		o.Outcome = compare.Conflict
	case o.NetBoxID != 0:
		o.Outcome = compare.Candidate
	}
	return o, nil
}

// claim finds what claims each group of definitions that may be compared,
// of those groups names, by sync's rule, and gives each definition of a group
// one link or request claims what it is compared as. matched gives each
// definition's unique values' matching with NetBox. It returns, by group,
// the links that claim it, and the links shown that claim none.
func (lc *linksCompared) claim(specs []*model.Spec, compared []sourceCompared, groups [][]definitionAt, of []int, matched func(definitionAt) (compare.Result, bool)) (linkClaims, error) {
	objects := make([]sync.Object, len(of))
	for k, g := range of {
		var err error
		if objects[k], err = groupObject(specs, compared, groups[g], matched); err != nil {
			return linkClaims{}, err
		}
	}
	claims, err := sync.Claims(objects, lc.all)
	if err != nil {
		return linkClaims{}, fmt.Errorf("compare with NetBox: %w; please report it", err)
	}
	out := linkClaims{byGroup: map[int][]store.Link{}}
	claiming := map[int64]bool{}
	for k, g := range of {
		if len(claims[k]) == 0 {
			continue
		}
		out.byGroup[g] = claims[k]
		for _, l := range claims[k] {
			claiming[l.ID] = true
		}
		if len(claims[k]) > 1 {
			// Two links claim it: compared by identity, a conflict.
			continue
		}
		l := claims[k][0]
		primaries := 0
		for c, d := range groups[g] {
			sc := &compared[d.source]
			if sc.flags == nil {
				sc.flags = map[int]compareFlags{}
			}
			f := compareFlags{
				claimed: true,
				// A link whose file defines several objects follows none of
				// them.
				primary: objects[k].Definitions[c] == l.Follows && lc.orphaned[l.ID] == "",
				linked:  l.NetBoxID,
			}
			if f.primary {
				primaries++
			}
			if at, ok := lc.primary[l.ID]; f.primary != (ok && at == d) {
				return linkClaims{}, fmt.Errorf("compare with NetBox: link #%d's primary definition wasn't found as it was located; please report it", l.ID)
			}
			sc.flags[d.index] = f
		}
		if primaries > 1 {
			return linkClaims{}, fmt.Errorf("compare with NetBox: link #%d follows %d definitions of one object; please report it", l.ID, primaries)
		}
	}
	for _, l := range lc.all {
		if lc.shown[l.ID] && !claiming[l.ID] && (lc.orphaned[l.ID] != "" || l.Follows.NetBox()) {
			out.lone = append(out.lone, l)
		}
	}
	return out, nil
}

// linkedIDs returns, by type, the NetBox objects that the links claiming
// groups alone, and the links shown alone, name.
func (lc linkClaims) linkedIDs() map[string][]int64 {
	ids := map[string][]int64{}
	add := func(l store.Link) {
		if !l.Requested() {
			ids[l.ObjectType] = append(ids[l.ObjectType], l.NetBoxID)
		}
	}
	for _, ls := range lc.byGroup {
		if len(ls) == 1 {
			add(ls[0])
		}
	}
	for _, l := range lc.lone {
		add(l)
	}
	return ids
}

// readLinked reads, by their IDs, the linked objects that NetBox's other
// listings didn't give, through the client's ListByID, and adds them to
// observed. A type listed whole already, as manufacturers are once any
// definition is compared, isn't read again: NetBox hasn't got an object of
// it that wasn't listed. An object NetBox doesn't give is missing.
func readLinked(ctx context.Context, c *netbox.Client, specs []*model.Spec, ids map[string][]int64, listed map[string]bool, observed []compare.Observed, etags *etagsRead) ([]compare.Observed, error) {
	have := map[string]map[int64]bool{}
	for _, o := range observed {
		if have[o.Object.Type] == nil {
			have[o.Object.Type] = map[int64]bool{}
		}
		have[o.Object.Type][o.ID] = true
	}
	types := make([]string, 0, len(ids))
	for typ := range ids {
		types = append(types, typ)
	}
	slices.Sort(types)
	for _, typ := range types {
		if listed[typ] {
			continue
		}
		var want []int64
		for _, id := range ids[typ] {
			if !have[typ][id] {
				want = append(want, id)
			}
		}
		if len(want) == 0 {
			continue
		}
		s := model.SpecOf(specs, typ)
		if s == nil || s.Endpoint == "" {
			return nil, fmt.Errorf("a link is to a %s, which TrueUp can't read from NetBox", typ)
		}
		err := c.ListByID(ctx, s.Endpoint, want, fieldsQuery(s), func(raw json.RawMessage) error {
			id, obj, err := s.DecodeAPI(specs, raw)
			if err != nil {
				return fmt.Errorf("NetBox's answer can't be read: %w", err)
			}
			if err := etags.add(s.Type, id, raw); err != nil {
				return err
			}
			observed = append(observed, compare.Observed{ID: id, Object: obj})
			return nil
		})
		if err != nil {
			return nil, readError(s, err)
		}
	}
	return observed, nil
}

// linksOf writes the links and requests that claim an object as an
// object's JSON gives them: as `links --output json` does.
func linksOf(specs []*model.Spec, links []store.Link) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(links))
	for _, l := range links {
		identity, err := linkIdentity(specs, l)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(linkJSONOf(l, identity))
		if err != nil {
			return nil, fmt.Errorf("write link #%d: %w", l.ID, err)
		}
		out = append(out, raw)
	}
	return out, nil
}

// claimedOutcome gives an object the outcome its links give it, beside the
// one comparing it gave: a conflict where two or more claim it; orphaned
// where the one that does follows a definition that isn't there; and
// requested for a request, unless it is a conflict. A missing object stays
// missing, unless it is orphaned too.
func claimedOutcome(o *compare.Object, links []store.Link, orphaned map[int64]string) {
	switch {
	case len(links) == 0:
	case len(links) > 1:
		o.Outcome = compare.Conflict
	case orphaned[links[0].ID] != "":
		o.Outcome, o.Orphaned = compare.Orphaned, orphaned[links[0].ID]
	case o.Outcome == compare.Missing, o.Outcome == compare.Conflict:
	case links[0].Requested():
		o.Outcome = compare.Requested
	}
}

// loneObject is a link or request that claims no object compared, shown
// alone: its NetBox object, as NetBox has it, or as the link recorded it
// where NetBox hasn't got it, with no definitions and so no rows.
func loneObject(specs []*model.Spec, l store.Link, observed map[string]map[int64]model.Object, orphaned map[int64]string) (compare.Object, error) {
	o := compare.Object{Type: l.ObjectType, NetBoxID: l.NetBoxID, Claimed: true, Orphaned: orphaned[l.ID]}
	obj, ok := observed[l.ObjectType][l.NetBoxID]
	ok = ok && !l.Requested()
	var identity map[string]model.Value
	if ok {
		s := model.SpecOf(specs, l.ObjectType)
		if s == nil {
			return compare.Object{}, fmt.Errorf("link #%d is of a %s, which this release of TrueUp doesn't know", l.ID, l.ObjectType)
		}
		of := map[string]model.Value{}
		for _, name := range s.Identity {
			of[name] = obj.Fields[name]
		}
		var err error
		if identity, err = compare.Identity(specs, l.ObjectType, of); err != nil {
			return compare.Object{}, fmt.Errorf("NetBox's %s #%d: %w", typeName(l.ObjectType), l.NetBoxID, err)
		}
		o.Columns = []compare.Column{{Kind: compare.NetBoxColumn, ID: l.NetBoxID}}
	} else {
		var err error
		if identity, err = linkIdentity(specs, l); err != nil {
			return compare.Object{}, err
		}
	}
	o.Identity = identity
	switch {
	case o.Orphaned != "":
		o.Outcome = compare.Orphaned
	case ok:
		// It follows NetBox, which nothing compared defines: in step.
		o.Outcome = compare.Linked
	default:
		o.Outcome = compare.Missing
	}
	links, err := linksOf(specs, []store.Link{l})
	if err != nil {
		return compare.Object{}, err
	}
	o.Links = links
	return o, nil
}

// followedText says, after an object's definitions in its differences'
// heading, which of them the link or request that claims it follows, or
// what it follows instead: ", which link #5 follows" for its one
// definition, ", of which link #5 follows lib (device-types/Dell/R640.yaml)"
// for one of several, and "; link #5 follows NetBox" otherwise.
func followedText(o compare.Object, l store.Link) string {
	who := fmt.Sprintf("link #%d", l.ID)
	switch {
	case l.InOtherBranch():
		who = fmt.Sprintf("request #%d, created in branch %s,", l.ID, l.BranchSchemaID)
	case l.Requested():
		who = fmt.Sprintf("request #%d", l.ID)
	}
	p := o.Primary()
	switch {
	case p >= 0 && len(o.Definitions) == 1:
		return ", which " + who + " follows"
	case p >= 0:
		return ", of which " + who + " follows " + definitionText(o.Columns[p])
	}
	return "; " + who + " follows " + followsText(l.Follows)
}

// claimedText says what claims an object, such as link #5, following
// devicetype-library (device-types/Dell/R640.yaml).
func claimedText(l store.Link) string {
	if l.InOtherBranch() {
		return fmt.Sprintf("request #%d, created in branch %s, following %s", l.ID, l.BranchSchemaID, followsText(l.Follows))
	}
	if l.Requested() {
		return fmt.Sprintf("request #%d, following %s", l.ID, followsText(l.Follows))
	}
	return fmt.Sprintf("link #%d, following %s", l.ID, followsText(l.Follows))
}

// twoLinksText says why an object two or more links claim is a conflict,
// and of each that is orphaned, why, which may say which to unlink.
func twoLinksText(links []store.Link, orphaned map[int64]string) string {
	texts := make([]string, len(links))
	for i, l := range links {
		texts[i] = linkText(l)
		if why := orphaned[l.ID]; why != "" {
			texts[i] += " (orphaned: " + orphanedShort(l, why) + ")"
		}
	}
	return fmt.Sprintf("%s claim it, so it is compared by its identity alone: unlink one, or switch one to another definition with follow",
		format.List(texts))
}

// orphanedWhy says why a link or request is orphaned: what it follows, and
// why that isn't there.
func orphanedWhy(l store.Link, why string) string {
	f := l.Follows
	switch why {
	case orphanSourceNotConfigured:
		return fmt.Sprintf("which follows a definition of source %s, which isn't configured now", f.Source)
	case orphanFileInvalid:
		return fmt.Sprintf("which follows %s's file %s, which doesn't read: its problems are under Invalid files", f.Source, f.Path)
	case orphanIdentityGone:
		return fmt.Sprintf("which follows a %s that %s derived, which it no longer derives", typeName(l.ObjectType), f.Source)
	case orphanSeveralDefinitions:
		return fmt.Sprintf("which follows %s's file %s, which defines more than one %s now", f.Source, f.Path, typeName(l.ObjectType))
	}
	return fmt.Sprintf("which follows %s's file %s, which it no longer has, or which defines no %s now", f.Source, f.Path, typeName(l.ObjectType))
}

// orphanedShort says in a few words why a link or request that names what it
// follows is orphaned.
func orphanedShort(l store.Link, why string) string {
	switch why {
	case orphanSourceNotConfigured:
		return "its source isn't configured now"
	case orphanFileInvalid:
		return "its file doesn't read"
	case orphanIdentityGone:
		return l.Follows.Source + " no longer derives it"
	case orphanSeveralDefinitions:
		return "its file defines more than one " + typeName(l.ObjectType) + " now"
	}
	return l.Follows.Source + " no longer has its file, or it defines no " + typeName(l.ObjectType) + " now"
}

// unlinkText says how to unlink a link or request, by the object it
// recorded, as unlink chooses it.
func unlinkText(specs []*model.Spec, l store.Link) string {
	verb := "to stop managing it"
	if l.Requested() {
		verb = "to withdraw it"
	}
	recorded, err := linkIdentity(specs, l)
	if err != nil {
		// Never so, since compare has read every link's object already.
		return fmt.Sprintf("%s: unlink it, though its object can't be read (%v)", verb, err)
	}
	// By the source it follows too, so that links of other sources that
	// recorded the same object aren't chosen.
	command := "netbox-trueup-ai unlink "
	if !l.Follows.NetBox() {
		command += l.Follows.Source + " "
	}
	return verb + withDeviceTypes(l.ObjectType, l.Follows) + ": " + command + selectionFor(l.ObjectType, recorded)
}

// withDeviceTypes says, for a manufacturer, that a command choosing it by
// --manufacturer chooses its device types too: those that follow the
// source it names, or every one.
func withDeviceTypes(typ string, f store.Follows) string {
	switch {
	case typ != "dcim.manufacturer":
		return ""
	case f.NetBox():
		return ", and its device types'"
	}
	return ", and its device types' that follow " + f.Source
}

// orphanedText says why an object's link or request is orphaned, and what
// to do: unlink it, by the object it recorded, as unlink chooses it, or
// follow a definition beside it.
func orphanedText(specs []*model.Spec, o compare.Object, links []store.Link) string {
	text := objectName(o.Type, o.Identity)
	if len(links) == 0 {
		// Never so: only a link makes an object orphaned.
		return text + ": orphaned, though no link claims it; please report it"
	}
	l := links[0]
	who := fmt.Sprintf("link #%d", l.ID)
	if l.Requested() {
		who = fmt.Sprintf("request #%d", l.ID)
	}
	if o.NetBoxID != 0 {
		text += ", NetBox #" + strconv.FormatInt(o.NetBoxID, 10)
		if !o.HasNetBoxColumn() {
			text += ", which NetBox hasn't got any more"
		}
	}
	text += ": " + who + " " + strings.TrimPrefix(orphanedWhy(l, o.Orphaned), "which ")
	// Orphaned comes first, but what would make it a conflict is said too.
	if reasons := conflictText(o); len(reasons) > 0 {
		text += "; besides, " + strings.Join(reasons, "; ")
	}
	text += "; " + unlinkText(specs, l)
	if defs := definitionColumns(o); len(defs) > 0 {
		source := defs[0].Source
		if slices.ContainsFunc(defs, func(c compare.Column) bool { return c.Source != source }) {
			source = "SOURCE"
		}
		text += "; or to follow a definition beside it" + withDeviceTypes(o.Type, store.Follows{}) + ": netbox-trueup-ai follow " + source + " " + selectionFor(o.Type, o.Identity)
	}
	return text
}

// missingText says that NetBox hasn't got a linked object any more, or the
// token can't see it, what its definitions would collide with were it
// created again, or else make it a conflict, such as a source defining it
// twice, and what to do.
func missingText(specs []*model.Spec, o compare.Object, links []store.Link) string {
	text := objectName(o.Type, o.Identity)
	if len(links) == 0 {
		// Never so: only a link makes an object missing.
		return text + fmt.Sprintf(": NetBox hasn't #%d, though no link claims it; please report it", o.NetBoxID)
	}
	l := links[0]
	text += ", " + claimedText(l)
	text += fmt.Sprintf(": NetBox hasn't #%d any more, or the token can't see it ('netbox-trueup-ai netbox check' says what it can read)", o.NetBoxID)
	if reasons := conflictText(o); len(reasons) > 0 {
		text += "; " + strings.Join(reasons, "; ")
	}
	text += "; " + unlinkText(specs, l)
	// Only a definition can be imported again.
	if !l.Follows.NetBox() && len(o.Definitions) > 0 {
		text += ", then import it again"
	}
	return text
}

// definedBesides reports whether a child's row is of a child that some
// definition has other than the one in column primary.
func definedBesides(row compare.Row, primary int) bool {
	for c, v := range row.Cells[:len(row.Cells)-1] {
		if b, ok := v.(model.Boolean); ok && bool(b) && c != primary {
			return true
		}
	}
	return false
}

// onlyInNetBox reports whether a child's row is of a child that NetBox has
// and that TrueUp leaves as it is: one the primary hasn't got, in an object
// a link claims that follows one of its definitions, or else one none of
// its definitions has.
func onlyInNetBox(o compare.Object, row compare.Row) bool {
	if !o.HasNetBoxColumn() || !isChildRow(row) || len(row.Cells) != len(o.Columns) {
		return false
	}
	has := func(v model.Value) bool { b, ok := v.(model.Boolean); return ok && bool(b) }
	n := len(row.Cells) - 1
	if p := o.Primary(); p >= 0 {
		return has(row.Cells[n]) && !has(row.Cells[p])
	}
	return has(row.Cells[n]) && !slices.ContainsFunc(row.Cells[:n], has)
}
