package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/audit"
)

// A link records that TrueUp manages a NetBox object, and what the object
// follows: one of a source's definitions, or NetBox, which means "leave it as
// it is" (docs/adr/0037-link-each-netbox-object-once-for-every-target.md). A
// NetBox object has one ID in main and in every branch, so one link serves
// every target. A request is a link whose object NetBox hasn't got yet, which
// a plan is to create; it becomes a link in place.
//
// A link refers to its definition by the definition's source and file, not by
// its ID: it follows the file, whatever the file defines, so that a model
// renamed upstream is a rename in NetBox, and outlives a load that removes the
// file or a removal of the source, as orphaned, until a person unlinks it. A
// definition the format derives has no file, and is followed by its identity.

// Follows is what a linked object follows.
type Follows struct {
	// Source is the definition's source, or "" for NetBox.
	Source string
	// Path is the definition's file, or "" for a definition the format
	// derives, which Identity then names: its identity as JSON, as
	// DefinitionKey.Identity holds it. A file's definition is followed
	// whatever the file defines, so its Identity is "". Both are "" for
	// NetBox.
	Path, Identity string
}

// NetBox reports whether the object follows NetBox: TrueUp leaves it as it
// is.
func (f Follows) NetBox() bool { return f.Source == "" }

func (f Follows) check() error {
	if f.NetBox() {
		if f.Path != "" || f.Identity != "" {
			return errors.New("a link that follows NetBox names no file or identity")
		}
		return nil
	}
	switch {
	case !isText(f.Source):
		return fmt.Errorf("a link's source %q isn't text", f.Source)
	case (f.Path == "") == (f.Identity == ""):
		return fmt.Errorf("a link to a definition of source %s must name its file, or for one the format derives its identity, not both or neither", f.Source)
	case !isText(f.Path):
		return fmt.Errorf("a link's path %q isn't text", f.Path)
	case f.Identity != "" && !isJSONObject(f.Identity):
		return fmt.Errorf("a link's identity %q isn't a JSON object", f.Identity)
	}
	return nil
}

// followsJSON is Follows as the CLI's JSON and audit events give it: always
// an object, so that scripts never meet two types.
type followsJSON struct {
	// Kind is "definition" or "netbox".
	Kind     string          `json:"kind"`
	Source   *string         `json:"source,omitempty"`
	Path     *string         `json:"path,omitempty"`
	Identity json.RawMessage `json:"identity,omitempty"`
}

// MarshalJSON gives {"kind": "netbox"}, or {"kind": "definition", "source":
// ..., "path": ..., "identity": ...}, with path "" and the identity for a
// definition the format derives, and the identity null for a file's.
//
// It escapes no HTML, so that, written by an encoder that doesn't either, the
// identity's text is as the definition's key holds it, and a name such as
// AT&T reads back the same.
func (f Follows) MarshalJSON() ([]byte, error) {
	j := followsJSON{Kind: "netbox"}
	if !f.NetBox() {
		identity := json.RawMessage("null")
		if f.Identity != "" {
			identity = json.RawMessage(f.Identity)
		}
		j = followsJSON{Kind: "definition", Source: &f.Source, Path: &f.Path, Identity: identity}
	}
	return encodeJSON(j)
}

// encodeJSON writes v as JSON, escaping no HTML.
func encodeJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// FollowsColumn writes what a link follows as a column holds it: as
// MarshalJSON writes it, escaping no HTML.
func FollowsColumn(f Follows) (string, error) {
	raw, err := encodeJSON(f)
	if err != nil {
		return "", fmt.Errorf("write what a link follows: %w", err)
	}
	return string(raw), nil
}

// UnmarshalJSON reads what MarshalJSON writes, and refuses what no link
// could follow.
func (f *Follows) UnmarshalJSON(raw []byte) error {
	var j followsJSON
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return fmt.Errorf("read what a link follows: %w", err)
	}
	var out Follows
	switch j.Kind {
	case "netbox":
		if j.Source != nil || j.Path != nil || j.Identity != nil {
			return errors.New("a link that follows NetBox names no source, file or identity")
		}
	case "definition":
		if j.Source == nil || j.Path == nil {
			return errors.New("a link to a definition names its source and file")
		}
		out = Follows{Source: *j.Source, Path: *j.Path}
		if id := bytes.TrimSpace(j.Identity); len(id) > 0 && !bytes.Equal(id, []byte("null")) {
			var b bytes.Buffer
			if err := json.Compact(&b, id); err != nil {
				return fmt.Errorf("a link's identity: %w", err)
			}
			out.Identity = b.String()
		}
		if out.NetBox() {
			return errors.New("a link to a definition names its source")
		}
	default:
		return fmt.Errorf("a link follows no known kind of thing, %q", j.Kind)
	}
	if err := out.check(); err != nil {
		return err
	}
	*f = out
	return nil
}

// Link is a NetBox object TrueUp manages, or a request for one.
type Link struct {
	// ID is the link's internal ID, which reads give and adding ignores. It
	// is never reused, and a request keeps it when it becomes a link.
	ID int64
	// NetBoxURL is the NetBox the object is in, as the client gives its URL:
	// a link to NetBox's object #3 means nothing in another NetBox.
	NetBoxURL string
	// ObjectType is the object's type, such as dcim.devicetype: one that
	// stands on its own, since templates are managed within their parent.
	ObjectType string
	// NetBoxID is the object's ID in NetBox, or 0 while it is requested.
	NetBoxID int64
	// Follows is what it follows.
	Follows Follows
	// Object is the object's identity as NetBox holds it, or would for a
	// request, normalized, as JSON: what links are chosen and shown by.
	Object string
	// RequestedAt is when it was requested, or zero if it was linked at
	// once, and LinkedAt when it was linked, or zero while requested. The
	// store sets both.
	RequestedAt, LinkedAt time.Time
	// BranchSchemaID is the branch that alone holds the object, by its schema
	// ID, for a link a run made to an object it created in its branch, or ""
	// for a link that serves main and every branch
	// (docs/adr/0041-apply-plans-once-and-recover-by-reading-netbox.md). Other
	// targets see such a link as the request it was (LinksIn).
	BranchSchemaID string
}

// Requested reports whether the link is a request: NetBox hasn't got its
// object yet.
func (l Link) Requested() bool { return l.NetBoxID == 0 }

func (l Link) check() error {
	switch {
	case l.ObjectType == "" || !isText(l.ObjectType):
		return fmt.Errorf("a link's object type %q isn't text", l.ObjectType)
	case l.NetBoxID < 0:
		return fmt.Errorf("a link's NetBox ID %d is negative", l.NetBoxID)
	case !isJSONObject(l.Object):
		return fmt.Errorf("a link's object %q isn't a JSON object", l.Object)
	case l.BranchSchemaID != "" && !schemaID.MatchString(l.BranchSchemaID):
		return fmt.Errorf("a link's branch is named by its schema ID, eight lower-case letters and digits, not %q", l.BranchSchemaID)
	case l.BranchSchemaID != "" && l.Requested():
		return errors.New("a request is of no branch: only a link to an object a branch holds is")
	}
	if err := l.Follows.check(); err != nil {
		return err
	}
	if l.Requested() && l.Follows.NetBox() {
		return errors.New("a request must follow a definition, which a plan creates the object from, not NetBox")
	}
	return nil
}

// isJSONObject reports whether s is a JSON object in text both engines can
// store.
func isJSONObject(s string) bool {
	b := bytes.TrimLeft([]byte(s), " \t\r\n")
	return isText(s) && json.Valid([]byte(s)) && len(b) > 0 && b[0] == '{'
}

// SourceLoad is a source's load whose definitions a command read.
type SourceLoad struct {
	Source string
	// Loaded and LoadedAt are the load, as LoadStatus gives them.
	Loaded   LoadKey
	LoadedAt time.Time
}

// Check returns an error wrapping ErrSnapshotChanged if a source's recorded
// snapshot isn't of the version read, or its latest load that succeeded isn't
// the one read, as ComparisonRun.CheckLoad does.
func (l SourceLoad) Check(status LoadStatus) error {
	return checkLoad(status, l.Loaded, l.LoadedAt)
}

// LinkRun is what a command that changes links read: the NetBox, and the
// load of every source whose definitions it compared.
type LinkRun struct {
	NetBoxURL string
	// Loads are one for each source compared, not only those whose
	// definitions are followed, since which definition an object follows
	// depends on every source that defines it. Each must still be its
	// source's latest when the changes are recorded.
	Loads []SourceLoad
}

// Prepare checks a run and returns it as an engine records it, with its
// times in UTC to the microsecond, as PostgreSQL keeps one.
func (r LinkRun) Prepare() (LinkRun, error) {
	if r.NetBoxURL == "" || !isText(r.NetBoxURL) {
		return LinkRun{}, fmt.Errorf("links must name their NetBox's URL as text, not %q", r.NetBoxURL)
	}
	loads := make([]SourceLoad, len(r.Loads))
	seen := make(map[string]bool, len(r.Loads))
	for i, l := range r.Loads {
		switch {
		case l.Source == "" || !isText(l.Source):
			return LinkRun{}, fmt.Errorf("a load must name its source as text, not %q", l.Source)
		case seen[l.Source]:
			return LinkRun{}, fmt.Errorf("two loads of source %s", l.Source)
		case l.LoadedAt.IsZero():
			return LinkRun{}, fmt.Errorf("source %s: a load must say when it started", l.Source)
		}
		for _, field := range []struct{ name, value string }{
			{"version", l.Loaded.Version}, {"reader", l.Loaded.Reader}, {"settings", l.Loaded.Settings},
		} {
			if field.value == "" || !isText(field.value) {
				return LinkRun{}, fmt.Errorf("source %s: a load's %s must be text, not %q", l.Source, field.name, field.value)
			}
		}
		seen[l.Source] = true
		l.LoadedAt = l.LoadedAt.UTC().Truncate(time.Microsecond)
		loads[i] = l
	}
	r.Loads = loads
	return r, nil
}

// version returns the version of a source read, or "" if none was.
func (r LinkRun) version(source string) string {
	for _, l := range r.Loads {
		if l.Source == source {
			return l.Loaded.Version
		}
	}
	return ""
}

// LinkChange is a change to one link: added, changed or removed.
type LinkChange struct {
	// Link is the link as the change leaves it. A link added has no ID. A
	// link changed has its own, with its object type and NetBox as they are,
	// and either gains a NetBox ID, as a request linked, or follows something
	// else; its object may change with it. A request may also change its
	// object alone, once the file it follows defines another (Audited). A
	// link removed needs only its ID.
	Link Link
	// Remove removes the link: TrueUp no longer manages the object, or no
	// longer means to create it.
	Remove bool
	// Name names the object for its audit event, such as Dell / PowerEdge
	// R640.
	Name string
	// Was is the link before the change, or nil for one added. It and the
	// link's times are filled in by PrepareLinkChanges.
	Was *Link
}

// PrepareLinkChanges checks changes to a NetBox's links, given the links as
// they are, and returns them as an engine records them: each link with its
// NetBox, the times it was requested and linked, set to now where a change
// sets them, and what it was before. A link added or switched to a
// definition must follow a source the run read. It leaves the rest to the
// database: a NetBox object with two links, or a definition followed twice.
func PrepareLinkChanges(run LinkRun, current []Link, changes []LinkChange, now time.Time) ([]LinkChange, error) {
	now = now.UTC().Truncate(time.Microsecond)
	byID := make(map[int64]Link, len(current))
	for _, l := range current {
		byID[l.ID] = l
	}
	changed := make(map[int64]bool, len(changes))
	out := make([]LinkChange, len(changes))
	for i, c := range changes {
		if !isText(c.Name) || c.Name == "" {
			return nil, fmt.Errorf("a change to a link must name its object as text, not %q", c.Name)
		}
		l := c.Link
		l.NetBoxURL = run.NetBoxURL
		if l.ID == 0 {
			if c.Remove {
				return nil, fmt.Errorf("%s: a link removed must be one recorded", c.Name)
			}
			if err := checkFollowed(run, l.Follows, c.Name); err != nil {
				return nil, err
			}
			l.RequestedAt, l.LinkedAt = time.Time{}, time.Time{}
			if l.Requested() {
				l.RequestedAt = now
			} else {
				l.LinkedAt = now
			}
			if err := l.check(); err != nil {
				return nil, fmt.Errorf("%s: %w", c.Name, err)
			}
			out[i] = LinkChange{Link: l, Name: c.Name}
			continue
		}
		was, ok := byID[l.ID]
		switch {
		case !ok:
			return nil, fmt.Errorf("%s: link #%d isn't one of NetBox %s's", c.Name, l.ID, run.NetBoxURL)
		case changed[l.ID]:
			return nil, fmt.Errorf("%s: two changes to link #%d", c.Name, l.ID)
		}
		changed[l.ID] = true
		if c.Remove {
			out[i] = LinkChange{Link: was, Remove: true, Name: c.Name, Was: &was}
			continue
		}
		fulfilled, switched := was.Requested() && !l.Requested(), l.Follows != was.Follows
		switch {
		case l.ObjectType != was.ObjectType:
			return nil, fmt.Errorf("%s: link #%d is of a %s, not a %s", c.Name, l.ID, was.ObjectType, l.ObjectType)
		case l.NetBoxID != was.NetBoxID && !fulfilled:
			return nil, fmt.Errorf("%s: link #%d is to NetBox's object #%d, which a change can't make another", c.Name, l.ID, was.NetBoxID)
		case fulfilled && switched:
			return nil, fmt.Errorf("%s: a request linked keeps the definition it follows", c.Name)
		case !fulfilled && !switched && (!was.Requested() || l.Object == was.Object):
			return nil, fmt.Errorf("%s: the change to link #%d neither links a request, nor changes what it follows, nor the object a request would create", c.Name, l.ID)
		}
		if switched && !l.Follows.NetBox() {
			if err := checkFollowed(run, l.Follows, c.Name); err != nil {
				return nil, err
			}
		}
		l.RequestedAt, l.LinkedAt = was.RequestedAt, was.LinkedAt
		if fulfilled {
			l.LinkedAt = now
		} else {
			// Only linking a request says which branch holds its object.
			l.BranchSchemaID = was.BranchSchemaID
		}
		if err := l.check(); err != nil {
			return nil, fmt.Errorf("%s: %w", c.Name, err)
		}
		out[i] = LinkChange{Link: l, Name: c.Name, Was: &was}
	}
	return out, nil
}

// Audited reports whether a change, as PrepareLinkChanges returns it, records
// an audit event (LinkEvent). Every change does but a request's object
// refreshed alone, which follows its source, whose new version is audited
// already: it changes neither what TrueUp manages nor what it follows.
func (c LinkChange) Audited() bool {
	return c.Remove || c.Was == nil || c.Was.Requested() != c.Link.Requested() || c.Was.Follows != c.Link.Follows
}

// checkFollowed refuses a definition followed from a source the run didn't
// read, whose load it couldn't check.
func checkFollowed(run LinkRun, f Follows, name string) error {
	if !f.NetBox() && run.version(f.Source) == "" {
		return fmt.Errorf("%s: it follows a definition of source %s, which wasn't read", name, f.Source)
	}
	return nil
}

// LinkEvent returns the audit event of a change, as PrepareLinkChanges
// returns it and once the link has its ID, as by's action:
//
//   - a link added, or a request that gains its NetBox object, is
//     link.added, with what it follows, the version of its source read, and
//     when it was requested, if it was;
//   - a request added is request.added, with what it follows and the version;
//   - a link that follows something else is link.primary_changed, with what
//     it followed before and after, and the version of the source followed
//     after, if any;
//   - a link removed is link.removed, with what it followed and when it was
//     linked, and a request removed is request.withdrawn, with what it
//     followed and when it was requested.
//
// Each names the source followed, after the change or, where it follows
// NetBox, before it, the object, the NetBox, the branch that alone holds the
// object or main, and the object's ID there.
func LinkEvent(by audit.By, run LinkRun, c LinkChange) (audit.Event, error) {
	l := c.Link
	if l.ID <= 0 {
		return audit.Event{}, fmt.Errorf("%s: a link's audit event needs its ID", c.Name)
	}
	var action audit.Action
	details := map[string]any{"link": l.ID, "follows": l.Follows}
	source := l.Follows.Source
	version := func() {
		if v := run.version(l.Follows.Source); v != "" {
			details["version"] = v
		}
	}
	switch {
	case c.Remove && l.Requested():
		action = audit.RequestWithdrawn
		details["requested_at"] = l.RequestedAt
	case c.Remove:
		action = audit.LinkRemoved
		details["linked_at"] = l.LinkedAt
	case c.Was == nil && l.Requested():
		action = audit.RequestAdded
		version()
	case c.Was == nil:
		action = audit.LinkAdded
		version()
	case c.Was.Requested() && !l.Requested():
		action = audit.LinkAdded
		version()
		details["requested_at"] = l.RequestedAt
	case c.Was.Follows != l.Follows:
		action = audit.LinkPrimaryChanged
		delete(details, "follows")
		details["before"], details["after"] = c.Was.Follows, l.Follows
		version()
		if source == "" {
			source = c.Was.Follows.Source
		}
	default:
		return audit.Event{}, fmt.Errorf("%s: link #%d's change records no event", c.Name, l.ID)
	}
	b, err := json.Marshal(details)
	if err != nil {
		return audit.Event{}, fmt.Errorf("the details of %s: %w", action, err)
	}
	return audit.Event{
		By: by, Action: action, Result: audit.Succeeded,
		Source: source, ObjectType: l.ObjectType, Object: c.Name,
		NetBoxURL: l.NetBoxURL, NetBoxBranch: l.BranchSchemaID, NetBoxID: l.NetBoxID, Details: b,
	}, nil
}
