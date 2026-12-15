package netbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxChangelogMessage is the most characters of a changelog message NetBox
// stores: ObjectChange.message is a CharField of 200 (core/models/
// change_logging.py), counted in characters, not bytes. NetBox's API doesn't
// check it: ChangeLogMessageSerializer (netbox/api/serializers/features.py)
// passes the request's value on as it is, and PostgreSQL refuses a longer one
// when the change is recorded, inside the write's transaction, so NetBox
// answers 500.
const MaxChangelogMessage = 200

// maxWriteBody is the largest request body a write sends: Django's
// DATA_UPLOAD_MAX_MEMORY_SIZE, which NetBox keeps at Django's default unless
// configured (netbox/netbox/settings.py). NetBox answers a larger body with
// 500 (RequestDataTooBig), which can't be told apart from a write that failed
// after it was made.
const maxWriteBody = 2621440

// ErrWritesOff is wrapped by the *WriteError of a write from a client made
// without Options.Writes.
var ErrWritesOff = errors.New("this NetBox client doesn't write: it was made without Options.Writes")

// ErrPreconditionFailed is wrapped by the *WriteError of an update that
// NetBox refused with 412, because the object changed after the ETag the
// update sent: someone changed it since TrueUp read it.
var ErrPreconditionFailed = errors.New("the object changed since TrueUp read it")

// ErrNotBranched is wrapped by the *WriteError of a write, through a client
// bound to a branch, of an object type that netbox-branching doesn't branch.
var ErrNotBranched = errors.New("netbox-branching doesn't branch this object type, so NetBox would write it to main")

// ErrNoETag is ETagOf's error for an object with neither last_updated nor
// created, as an object made without them, such as by a fixture or a
// migration, may be. NetBox gives it no ETag, and checks no If-Match when it
// is written (ETagMixin._validate_etag in netbox/netbox/api/viewsets/
// __init__.py), so a change made to it since it was read can't be told.
var ErrNoETag = errors.New("the object has neither last_updated nor created, which NetBox makes its ETag of")

// Outcome says what became of a write that didn't succeed.
type Outcome uint8

const (
	// NotSent is a write TrueUp didn't send, so NetBox can't have applied it.
	NotSent Outcome = iota + 1
	// Refused is a write NetBox answered with a refusal, before it changed
	// anything: one of its 4xx answers, which it gives before writing or as
	// it rolls the write back.
	Refused
	// Uncertain is a write NetBox may have applied: one sent without a whole
	// answer, or with an answer that NetBox didn't give, that says NetBox
	// failed (5xx), or that says it succeeded but can't be read.
	Uncertain
)

func (o Outcome) String() string {
	switch o {
	case NotSent:
		return "not sent"
	case Refused:
		return "refused"
	case Uncertain:
		return "uncertain"
	default:
		return "outcome " + strconv.Itoa(int(o))
	}
}

// Create is one object to create.
type Create struct {
	// Fields are the object's fields as NetBox's API takes them: a JSON
	// object, without id or changelog_message.
	Fields json.RawMessage
	// Message is the object's changelog message, as CheckChangelogMessage
	// checks it.
	Message string
}

// Written is an object NetBox created or updated, as it answered.
type Written struct {
	// ID is the object's ID in NetBox.
	ID int64
	// ETag is the object's ETag after the write, for a later update's
	// If-Match.
	ETag string
	// Object is NetBox's answer for the object, for its spec to decode. It
	// comes from NetBox, so it is untrusted.
	Object json.RawMessage
	// RequestID is the X-Request-ID NetBox gave its answer, if it gave one
	// of NetBox's shape, which NetBox's changelog records with the change.
	RequestID string
}

// WriteError is a write that didn't succeed: one TrueUp didn't send, one
// NetBox refused, or one whose outcome is uncertain. A write is never retried:
// after a refusal or an uncertain outcome, re-read NetBox rather than write
// again.
type WriteError struct {
	Outcome Outcome
	// Method and Path are the request's, such as POST and
	// /api/dcim/manufacturers/.
	Method, Path string
	// Type is the object type written, such as dcim.manufacturer.
	Type string
	// ID is the object an update changes, or 0 for a create.
	ID int64
	// Count is how many objects the write holds: 1, or for CreateAll, as
	// many as it was given.
	Count int
	// Branch is the branch the write was in, or nil for main.
	Branch *Branch
	// StatusCode is the status of NetBox's answer, or 0 if none arrived.
	StatusCode int
	// FromNetBox says the answer carried NetBox's API-Version header, so
	// NetBox gave it rather than a proxy in front of it.
	FromNetBox bool
	// Message is NetBox's explanation, cut short, with the token removed. It
	// comes from the server, so print it quoted, as Error does.
	Message string
	// ETag is, for an update NetBox refused with 412, the object's current
	// ETag, or empty if NetBox gave none that looks like one.
	ETag string
	// Objects are NetBox's errors for each object it refused, by the index
	// of the object in what was sent.
	Objects []ObjectError
	// Unmatched says NetBox gave errors for each object of a bulk create
	// that can't be matched to the objects sent, as when one names an index
	// out of range. Objects leaves them all out, rather than blame the
	// wrong object.
	Unmatched bool
	// RequestID is the X-Request-ID NetBox gave its answer, if it gave one
	// of NetBox's shape. NetBox records it with each change the request
	// made, so its changelog filtered by it says what an Uncertain write
	// made (ObjectChange.request_id in netbox/core/models/change_logging.py).
	RequestID string
	// Err is what went wrong, such as a *StatusError, a *BranchRefusedError,
	// a timeout, or the reason a write wasn't sent.
	Err error
}

// ObjectError is NetBox's errors for one object of a write.
type ObjectError struct {
	// Index is the object's place in what was sent, from 0.
	Index int
	// Errors are NetBox's messages for its fields, at most 20 of them.
	Errors []FieldError
	// More says NetBox gave more messages than Errors keeps.
	More bool
}

// FieldError is one of NetBox's messages about an object.
type FieldError struct {
	// Field is the field the message is about, such as slug, or
	// rear_ports[0].position for one nested in another, or empty for the
	// object as a whole. It comes from the server: print it quoted.
	Field string
	// Message is NetBox's message, cut short, with the token removed. It
	// comes from the server: print it quoted.
	Message string
}

// Limits on what a WriteError keeps of NetBox's per-object errors, and
// prints.
const (
	maxFieldErrors   = 20 // kept for each object
	maxErrorDepth    = 8  // nesting followed into a field's errors
	printedObjects   = 5
	printedPerObject = 3
)

func (e *WriteError) Error() string {
	var b strings.Builder
	if e.Err != nil {
		b.WriteString(e.Err.Error())
	} else {
		fmt.Fprintf(&b, "%s %s", e.Method, e.Path)
	}
	what := e.what()
	switch e.Outcome {
	case NotSent:
		fmt.Fprintf(&b, "; TrueUp didn't send the write of %s", what)
	case Refused:
		if e.StatusCode == http.StatusPreconditionFailed {
			fmt.Fprintf(&b, "; %s changed since TrueUp read it", what)
			if e.ETag != "" {
				fmt.Fprintf(&b, " (its ETag is now %s)", e.ETag)
			}
			b.WriteString(", and NetBox made no change")
		} else {
			fmt.Fprintf(&b, "; NetBox made no change to %s", what)
		}
	case Uncertain:
		fmt.Fprintf(&b, "; NetBox may have made the change to %s, or may still be making it: re-read it rather than write it again", what)
		if e.RequestID != "" {
			fmt.Fprintf(&b, "; NetBox's changelog holds what it made with request ID %s", e.RequestID)
		}
	}
	e.writeObjects(&b)
	if e.Unmatched {
		b.WriteString("; NetBox's errors for each object can't be matched to the objects sent, so they're left out")
	}
	return b.String()
}

// what names what the write held, such as dcim.manufacturer #3, in its
// branch.
func (e *WriteError) what() string {
	var s string
	switch {
	case e.Method == http.MethodPatch:
		s = fmt.Sprintf("%s #%d", e.Type, e.ID)
	case e.Count == 1:
		s = "a new " + e.Type
	default:
		s = fmt.Sprintf("%d new %s objects", e.Count, e.Type)
	}
	if e.Branch != nil {
		s += fmt.Sprintf(" in branch %q", e.Branch.Name)
	}
	return s
}

func (e *WriteError) writeObjects(b *strings.Builder) {
	for i, obj := range e.Objects {
		if i == printedObjects {
			fmt.Fprintf(b, "; and %d other objects", len(e.Objects)-i)
			return
		}
		b.WriteString("; ")
		if e.Count > 1 {
			fmt.Fprintf(b, "object [%d]: ", obj.Index)
		}
		if len(obj.Errors) == 0 {
			// As when NetBox's entry for it holds no errors it can read.
			b.WriteString("NetBox gave no reason")
		}
		for j, fe := range obj.Errors {
			if j == printedPerObject {
				if obj.More {
					fmt.Fprintf(b, ", and more than %d more", len(obj.Errors)-j)
				} else {
					fmt.Fprintf(b, ", and %d more", len(obj.Errors)-j)
				}
				break
			}
			if j > 0 {
				b.WriteString(", ")
			}
			if fe.Field != "" {
				fmt.Fprintf(b, "%q: ", fe.Field)
			}
			fmt.Fprintf(b, "%q", fe.Message)
		}
	}
}

func (e *WriteError) Unwrap() []error {
	var errs []error
	if e.Err != nil {
		errs = append(errs, e.Err)
	}
	if e.Outcome == Refused && e.StatusCode == http.StatusPreconditionFailed {
		errs = append(errs, ErrPreconditionFailed)
	}
	return errs
}

// CheckChangelogMessage checks a changelog message as every write checks it
// before sending: not empty, since every write says why it was made
// (docs/adr/0007-provenance-and-changelog-messages.md), valid UTF-8, at most
// MaxChangelogMessage characters, as NetBox counts them, and without control
// characters, such as a NUL, which PostgreSQL refuses, line breaks, the
// line and paragraph separators U+2028 and U+2029 included, or bidirectional
// controls, such as U+202E, which would show a file's path, from a source
// repository, reversed in NetBox's changelog. NetBox stores a message as it
// is sent, without trimming it.
func CheckChangelogMessage(msg string) error {
	switch {
	case msg == "":
		return errors.New("a changelog message can't be empty")
	case !utf8.ValidString(msg):
		return errors.New("a changelog message must be valid UTF-8")
	}
	if n := utf8.RuneCountInString(msg); n > MaxChangelogMessage {
		return fmt.Errorf("a changelog message of %d characters is longer than the %d NetBox stores", n, MaxChangelogMessage)
	}
	for _, r := range msg {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control) {
			return fmt.Errorf("a changelog message can't hold a control character, a line break or a bidirectional control, such as %U", r)
		}
	}
	return nil
}

// requestIDPattern is the X-Request-ID NetBox gives, a UUID as Python's str
// writes it (CoreMiddleware.__call__ in netbox/netbox/middleware.py).
var requestIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// etagPattern matches the ETags NetBox gives: weak, of the time an object
// last changed (ETagMixin._get_etag in netbox/netbox/api/viewsets/
// __init__.py). The client checks them before sending one in If-Match, which
// NetBox splits at commas.
var etagPattern = regexp.MustCompile(`^W/"[\x21\x23-\x2b\x2d-\x7e]{1,64}"$`)

// ETagOf returns the ETag NetBox gives the object raw, as a listing or an
// answer gives it: NetBox makes an ETag of when the object last changed,
// last_updated, or if that is null, when it was created
// (ETagMixin._get_etag in netbox/netbox/api/viewsets/__init__.py), written as
// Python's isoformat writes the time in UTC: W/"2026-12-03T00:07:14.779269+00:00",
// without the fraction when it is zero. Listings give no ETag of their own,
// so this is how a plan gets the ETag of every object it read, from the very
// answer it read the object in. If ETagOf were ever wrong, an update would
// fail with 412 rather than overwrite a change, and Create and Update check
// it against the ETag NetBox gives. The object must have last_updated, and
// created too where last_updated is null: a listing narrowed with fields
// must ask for both, since an object without them, as read, may have them in
// NetBox. Its errors don't quote the object's values, which are NetBox's,
// untrusted, and could hold anything.
func ETagOf(raw json.RawMessage) (string, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", fmt.Errorf("the object isn't a JSON object: %w", err)
	}
	if obj == nil {
		return "", errors.New("the object isn't a JSON object, but null")
	}
	field := "last_updated"
	v, ok := obj[field]
	switch {
	case !ok:
		return "", errors.New("the object has no last_updated, which NetBox makes its ETag of: read it with last_updated and created")
	case string(v) == "null":
		field = "created"
		if v, ok = obj[field]; !ok {
			return "", errors.New("the object's last_updated is null, and it has no created, which NetBox then makes its ETag of: read it with created")
		}
		if string(v) == "null" {
			return "", ErrNoETag
		}
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", fmt.Errorf("the object's %s isn't text: %w", field, err)
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return "", fmt.Errorf("the object's %s isn't an RFC 3339 time", field)
	}
	t = t.UTC()
	switch {
	case t.Nanosecond()%1000 != 0:
		return "", fmt.Errorf("the object's %s is more precise than the microseconds NetBox keeps", field)
	case t.Year() < 1 || t.Year() > 9999:
		return "", fmt.Errorf("the object's %s is outside the years NetBox can hold", field)
	}
	iso := t.Format("2006-01-02T15:04:05")
	if us := t.Nanosecond() / 1000; us != 0 {
		iso += fmt.Sprintf(".%06d", us)
	}
	return `W/"` + iso + `+00:00"`, nil
}

// Create creates one object of type t, with POST to its endpoint, and
// returns NetBox's answer for it. It is never retried. Any error is a
// *WriteError, whose Outcome says whether NetBox may have created the object.
func (c *Client) Create(ctx context.Context, t ObjectType, op Create) (Written, error) {
	we := c.newWriteError(http.MethodPost, t.Endpoint, t, 0, 1)
	body, err := writeBody(op.Fields, op.Message, false)
	if err != nil {
		return Written{}, we.notSent(err)
	}
	if err := c.canWrite(ctx, t); err != nil {
		return Written{}, we.notSent(err)
	}
	ans, err := c.write(ctx, we, call{method: http.MethodPost, path: t.Endpoint, body: body})
	if err != nil {
		return Written{}, err
	}
	w, err := c.written(we, ans, http.StatusCreated, 0)
	if err != nil {
		return Written{}, we.uncertain(err)
	}
	return w, nil
}

// CreateAll creates objects of type t in one request, a POST of a JSON array
// to its endpoint, each with its own changelog message, and returns NetBox's
// answer for each, in the order given. NetBox creates them all or none
// (BulkCreateModelMixin in netbox/netbox/api/viewsets/mixins.py), and refuses
// a batch with an error for each object it refused, which the *WriteError's
// Objects give by their index in ops. It is never retried. ops must not be
// empty.
func (c *Client) CreateAll(ctx context.Context, t ObjectType, ops []Create) ([]Written, error) {
	we := c.newWriteError(http.MethodPost, t.Endpoint, t, 0, len(ops))
	if len(ops) == 0 {
		return nil, we.notSent(errors.New("nothing to create"))
	}
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, op := range ops {
		body, err := writeBody(op.Fields, op.Message, false)
		if err != nil {
			return nil, we.notSent(fmt.Errorf("object [%d]: %w", i, err))
		}
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(body)
	}
	buf.WriteByte(']')
	if err := c.canWrite(ctx, t); err != nil {
		return nil, we.notSent(err)
	}
	ans, err := c.write(ctx, we, call{method: http.MethodPost, path: t.Endpoint, body: buf.Bytes()})
	if err != nil {
		return nil, err
	}
	all, err := c.writtenAll(we, ans, len(ops))
	if err != nil {
		return nil, we.uncertain(err)
	}
	return all, nil
}

// Update changes the object id of type t, with a PATCH of the fields in
// patch, if NetBox's ETag for the object is still etag: NetBox checks
// If-Match only for one object at a time, against exactly that object
// (NetBoxModelViewSet.update and perform_update in netbox/netbox/api/
// viewsets/__init__.py). If the object changed, NetBox refuses with 412: the
// *WriteError then wraps ErrPreconditionFailed, with the object's current
// ETag. patch holds only the fields to change. It is never retried.
func (c *Client) Update(ctx context.Context, t ObjectType, id int64, etag string, patch json.RawMessage, message string) (Written, error) {
	path := t.Endpoint + strconv.FormatInt(id, 10) + "/"
	we := c.newWriteError(http.MethodPatch, path, t, id, 1)
	switch {
	case id <= 0:
		return Written{}, we.notSent(fmt.Errorf("an object's ID must be positive, not %d", id))
	case !etagPattern.MatchString(etag):
		return Written{}, we.notSent(fmt.Errorf("%q isn't an ETag NetBox gives: an update must say which version of the object it changes", cut(etag)))
	}
	body, err := writeBody(patch, message, true)
	if err != nil {
		return Written{}, we.notSent(err)
	}
	if err := c.canWrite(ctx, t); err != nil {
		return Written{}, we.notSent(err)
	}
	ans, err := c.write(ctx, we, call{method: http.MethodPatch, path: path, body: body, ifMatch: etag})
	if err != nil {
		return Written{}, err
	}
	w, err := c.written(we, ans, http.StatusOK, id)
	if err != nil {
		return Written{}, we.uncertain(err)
	}
	return w, nil
}

// newWriteError starts the error of a write, for its outcome to fill in.
func (c *Client) newWriteError(method, path string, t ObjectType, id int64, count int) *WriteError {
	e := &WriteError{Method: method, Path: path, Type: t.Name, ID: id, Count: count}
	if c.branch != nil {
		b := *c.branch
		e.Branch = &b
	}
	return e
}

func (e *WriteError) notSent(err error) *WriteError {
	e.Outcome, e.Err = NotSent, fmt.Errorf("%s %s: %w", e.Method, e.Path, err)
	return e
}

func (e *WriteError) uncertain(err error) *WriteError {
	e.Outcome, e.Err = Uncertain, err
	return e
}

// canWrite checks that the client may write objects of type t: it was made
// with Options.Writes, t has an endpoint, and if the client is bound to a
// branch, netbox-branching branches t and its Nested models.
func (c *Client) canWrite(ctx context.Context, t ObjectType) error {
	switch {
	case !c.writes:
		return ErrWritesOff
	case t.Name == "":
		return errors.New("an object type to write needs a name")
	}
	if err := checkEndpoint(t.Endpoint); err != nil {
		return err
	}
	return c.CheckBranched(ctx, []ObjectType{t})
}

// CheckBranched checks, for a client bound to a branch, that netbox-branching
// branches each of types and their Nested models, as each write checks before
// it is sent, reading which models it branches unless a write or an earlier
// check has. On main it reads nothing. A caller that records a write as
// started before sending it calls this first, so that the write sends no
// other request before its own; it returns ErrNotBranched, wrapped, for a type
// the branch doesn't hold.
func (c *Client) CheckBranched(ctx context.Context, types []ObjectType) error {
	if c.branch == nil {
		return nil
	}
	branched, err := c.branched(ctx)
	if err != nil {
		return err
	}
	for _, t := range types {
		if err := c.notBranched(t, branched); err != nil {
			return err
		}
	}
	return nil
}

// notBranched returns ErrNotBranched, wrapped, if branched, the models
// netbox-branching branches, lacks t or one of its Nested models.
func (c *Client) notBranched(t ObjectType, branched map[string]bool) error {
	missing := unbranched(t, branched)
	switch {
	case len(missing) == 0:
		return nil
	case missing[0] == t.Name:
		return fmt.Errorf("%w: branch %q doesn't hold %s, since netbox-branching's exempt_models leaves it in main", ErrNotBranched, c.branch.Name, t.Name)
	default:
		return fmt.Errorf("%w: branch %q doesn't hold %s, which NetBox writes with %s, since netbox-branching's exempt_models leaves it in main",
			ErrNotBranched, c.branch.Name, missing[0], t.Name)
	}
}

// unbranched returns those of t and its Nested models that branched, the
// models netbox-branching branches, lacks: t first, if it lacks t.
func unbranched(t ObjectType, branched map[string]bool) []string {
	var missing []string
	for _, name := range append([]string{t.Name}, t.Nested...) {
		if !branched[name] {
			missing = append(missing, name)
		}
	}
	return missing
}

// writeBody checks fields, the JSON object to write, and returns it with msg
// as its changelog_message. An update must change something.
func writeBody(fields json.RawMessage, msg string, update bool) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(fields, &obj); err != nil {
		return nil, fmt.Errorf("the fields to write aren't a JSON object: %w", err)
	}
	if obj == nil {
		return nil, errors.New("the fields to write aren't a JSON object, but null")
	}
	switch {
	case obj["id"] != nil:
		return nil, errors.New("the fields to write hold an id: a create gets its ID from NetBox, and an update names it in its path")
	case obj["changelog_message"] != nil:
		return nil, errors.New("the fields to write hold a changelog_message: give it as the write's message")
	case update && len(obj) == 0:
		return nil, errors.New("an update must change at least one field")
	}
	if err := CheckChangelogMessage(msg); err != nil {
		return nil, err
	}
	m, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("encode the changelog message: %w", err)
	}
	obj["changelog_message"] = m
	body, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("encode the fields to write: %w", err)
	}
	return body, nil
}

// write sends one write, once, and returns NetBox's successful answer, or the
// *WriteError we, filled in. A 4xx that NetBox gave is a refusal: NetBox
// answers so before it changes anything, or as it rolls a change back. Any
// other failure after the request may have left is uncertain.
func (c *Client) write(ctx context.Context, we *WriteError, r call) (answer, error) {
	if len(r.body) > maxWriteBody {
		return answer{}, we.notSent(fmt.Errorf("the write's body is %d bytes, more than the %d bytes NetBox takes by default (Django's DATA_UPLOAD_MAX_MEMORY_SIZE): write fewer objects at a time", len(r.body), maxWriteBody))
	}
	r.query = nil // never ?background=true, nor fields, which would narrow what NetBox reads of the body
	ans, sent, err := c.send(ctx, r, 1)
	if ans.status != 0 {
		we.StatusCode = ans.status
		we.FromNetBox = ans.header.Get("API-Version") != ""
		if id := ans.header.Get("X-Request-ID"); requestIDPattern.MatchString(id) {
			we.RequestID = id
		}
	}
	switch {
	case err != nil && !sent:
		we.Outcome, we.Err = NotSent, err
		return answer{}, we
	case ans.status >= 400 && ans.status <= 499 && we.FromNetBox:
		c.refusal(we, r, ans, err)
		return answer{}, we
	case err != nil && ans.status != 0:
		return answer{}, we.uncertain(unreadAnswer(ans, err))
	case err != nil:
		return answer{}, we.uncertain(err)
	case ans.status < 200 || ans.status > 299:
		return answer{}, we.uncertain(c.statusError(r.method, r.path, ans))
	}
	return ans, nil
}

// refusal fills in we for NetBox's 4xx answer to a write: netbox-branching
// refusing the branch, NetBox refusing with 412 and the object's current
// ETag, or NetBox's errors for the objects it refused. bodyErr is why the
// answer's body couldn't be read, if it couldn't.
func (c *Client) refusal(we *WriteError, r call, ans answer, bodyErr error) {
	we.Outcome = Refused
	if ans.status == http.StatusPreconditionFailed {
		if etag := ans.header.Get("ETag"); etagPattern.MatchString(etag) {
			we.ETag = etag
		}
	}
	if bodyErr != nil {
		we.Err = unreadAnswer(ans, bodyErr)
		return
	}
	if err := c.branchRefusal(r.method, r.path, ans); err != nil {
		we.Err = err
		return
	}
	se := c.statusError(r.method, r.path, ans)
	we.Err = se
	we.Message, we.Objects, we.Unmatched = c.objectErrors(ans, r.body[0] == '[', we.Count)
	if we.Objects == nil {
		we.Message = se.Message
	} else {
		se.Message = we.Message // NetBox's detail, if any, without the errors Objects give
	}
}

// objectErrors reads NetBox's errors for the objects of a write it refused:
// a bulk create's, by their index, or one object's. It returns NetBox's
// detail too, and nil objects if the answer holds none it can read, saying
// whether a bulk create's errors were left out since they can't be matched
// to the objects sent.
func (c *Client) objectErrors(ans answer, bulk bool, n int) (string, []ObjectError, bool) {
	if !isJSON(ans.header.Get("Content-Type")) {
		return "", nil, false
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(ans.body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return "", nil, false
	}
	if bulk {
		return c.bulkErrors(doc, n)
	}
	switch d := doc.(type) {
	case map[string]any:
		if detail, ok := d["detail"].(string); ok && len(d) == 1 {
			return cut(c.redact(detail)), nil, false
		}
	case []any:
	default:
		return "", nil, false
	}
	if obj := c.objectError(0, doc); len(obj.Errors) > 0 {
		return "", []ObjectError{obj}, false
	}
	return "", nil, false
}

// unreadAnswer is err, why the body of an answer couldn't be read, with the
// answer's status, which says most of what is known.
func unreadAnswer(ans answer, err error) error {
	if ans.header.Get("API-Version") == "" {
		return fmt.Errorf("got %d %s, without NetBox's API-Version, but the answer can't be read: %w", ans.status, http.StatusText(ans.status), err)
	}
	return fmt.Errorf("NetBox answered %d %s, but its answer can't be read: %w", ans.status, http.StatusText(ans.status), err)
}

// bulkErrors reads NetBox's answer refusing a bulk create of n objects:
// {"detail": "...", "errors": [{"index": i, "errors": {...}}, ...]}
// (BulkCreateModelMixin.bulk_create in netbox/netbox/api/viewsets/
// mixins.py). It returns NetBox's detail, and the errors of each object it
// names, unless an entry doesn't name exactly one of the objects sent, once:
// then it returns none, rather than blame the wrong one, and says so.
func (c *Client) bulkErrors(doc any, n int) (string, []ObjectError, bool) {
	d, ok := doc.(map[string]any)
	if !ok {
		return "", nil, false
	}
	var detail string
	if s, ok := d["detail"].(string); ok {
		detail = cut(c.redact(s))
	}
	if d["errors"] == nil {
		return detail, nil, false
	}
	entries, ok := d["errors"].([]any)
	if !ok {
		return detail, nil, true
	}
	if len(entries) == 0 {
		return detail, nil, false
	}
	seen := make(map[int]bool, len(entries))
	objects := make([]ObjectError, 0, len(entries))
	for _, entry := range entries {
		e, ok := entry.(map[string]any)
		if !ok {
			return detail, nil, true
		}
		num, ok := e["index"].(json.Number)
		if !ok {
			return detail, nil, true
		}
		i, err := strconv.Atoi(num.String())
		if err != nil || i < 0 || i >= n || seen[i] {
			return detail, nil, true
		}
		seen[i] = true
		objects = append(objects, c.objectError(i, e["errors"]))
	}
	slices.SortFunc(objects, func(a, b ObjectError) int { return a.Index - b.Index })
	return detail, objects, false
}

// objectError flattens NetBox's errors for the object at index i, REST
// framework's serializer errors: each field's list of messages, or for a
// nested serializer, its own errors, by field or by position. __all__ and
// non_field_errors are about the object as a whole. It keeps at most
// maxFieldErrors, saying if there were more, and follows nesting
// maxErrorDepth deep.
func (c *Client) objectError(i int, doc any) ObjectError {
	obj := ObjectError{Index: i}
	c.flattenErrors(&obj, "", doc, 0)
	return obj
}

func (c *Client) flattenErrors(obj *ObjectError, field string, v any, depth int) {
	if obj.More {
		return
	}
	add := func(msg string) {
		if len(obj.Errors) >= maxFieldErrors {
			obj.More = true
			return
		}
		obj.Errors = append(obj.Errors, FieldError{Field: cut(c.redact(field)), Message: cut(c.redact(msg))})
	}
	if depth > maxErrorDepth {
		add("NetBox's errors are nested too deeply to read")
		return
	}
	switch x := v.(type) {
	case string:
		add(x)
	case []any:
		for i, el := range x {
			if s, ok := el.(string); ok {
				c.flattenErrors(obj, field, s, depth+1)
			} else {
				c.flattenErrors(obj, field+"["+strconv.Itoa(i)+"]", el, depth+1)
			}
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			name := field
			switch {
			case k == "__all__" || k == "non_field_errors":
			case name == "":
				name = k
			default:
				name += "." + k
			}
			c.flattenErrors(obj, name, x[k], depth+1)
		}
	case nil:
	default:
		add(fmt.Sprint(x))
	}
}

// written reads NetBox's answer to a write of one object: status want, JSON
// of the API version Connect saw, with a positive id, which must be id if it
// isn't 0, and an ETag header that ETagOf of the answer agrees with.
func (c *Client) written(we *WriteError, ans answer, want int, id int64) (Written, error) {
	prefix := we.Method + " " + we.Path
	if ans.status != want {
		return Written{}, fmt.Errorf("%s: NetBox answered %d %s, not %d %s", prefix, ans.status, http.StatusText(ans.status), want, http.StatusText(want))
	}
	if err := c.checkSuccess(we.Method, we.Path, ans); err != nil {
		return Written{}, err
	}
	w, err := c.readWritten(ans.body)
	if err != nil {
		return Written{}, fmt.Errorf("%s: NetBox answered %d %s, but %w", prefix, ans.status, http.StatusText(ans.status), err)
	}
	if id != 0 && w.ID != id {
		return Written{}, fmt.Errorf("%s: NetBox answered for #%d, not #%d", prefix, w.ID, id)
	}
	header := ans.header.Get("ETag")
	switch {
	case header == "":
		// Removed on the way, as Apache's "Header unset ETag" does: no sign
		// that ETagOf is wrong, and NetBox still refuses an update whose
		// ETag is.
		c.noETag.Do(func() {
			c.log.Warn("NetBox's answers to writes have no ETag header, which something in front of NetBox may remove: " +
				"TrueUp can't check the ETags it makes for updates against NetBox's, though NetBox still refuses an update whose ETag is wrong")
		})
	case header != w.ETag:
		return Written{}, fmt.Errorf("%s: NetBox's ETag %q isn't %s, which TrueUp makes of the object's last_updated: TrueUp can't check later updates of objects it reads in listings", prefix, cut(c.redact(header)), w.ETag)
	}
	w.RequestID = we.RequestID
	return w, nil
}

// writtenAll reads NetBox's answer to a bulk create of n objects: 201 with a
// JSON array of each object, in the order sent, which is the order of their
// IDs ("PK order is request order", BulkCreateModelMixin.bulk_create).
func (c *Client) writtenAll(we *WriteError, ans answer, n int) ([]Written, error) {
	prefix := we.Method + " " + we.Path
	if ans.status != http.StatusCreated {
		return nil, fmt.Errorf("%s: NetBox answered %d %s, not 201 Created", prefix, ans.status, http.StatusText(ans.status))
	}
	if err := c.checkSuccess(we.Method, we.Path, ans); err != nil {
		return nil, err
	}
	var objects []json.RawMessage
	if err := json.Unmarshal(ans.body, &objects); err != nil {
		return nil, fmt.Errorf("%s: NetBox answered 201 Created, but not with a JSON list of the objects: %w", prefix, err)
	}
	if objects == nil {
		return nil, fmt.Errorf("%s: NetBox answered 201 Created, but with null, not a JSON list of the objects", prefix)
	}
	if len(objects) != n {
		return nil, fmt.Errorf("%s: NetBox answered 201 Created with %d objects, not the %d sent, so TrueUp can't tell which is which", prefix, len(objects), n)
	}
	out := make([]Written, n)
	for i, raw := range objects {
		w, err := c.readWritten(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: NetBox answered 201 Created, but for object [%d], %w", prefix, i, err)
		}
		if i > 0 && w.ID <= out[i-1].ID {
			return nil, fmt.Errorf("%s: NetBox answered 201 Created with #%d after #%d, out of the order the objects were sent in", prefix, w.ID, out[i-1].ID)
		}
		w.RequestID = we.RequestID
		out[i] = w
	}
	return out, nil
}

// readWritten reads NetBox's answer for one object it wrote.
func (c *Client) readWritten(raw json.RawMessage) (Written, error) {
	id, err := objectID(raw)
	if err != nil {
		return Written{}, fmt.Errorf("its answer has no positive id: %w", err)
	}
	etag, err := ETagOf(raw)
	if err != nil {
		return Written{}, fmt.Errorf("its answer gives no ETag: %w", err)
	}
	return Written{ID: id, ETag: etag, Object: raw}, nil
}

// branchablePath lists the models netbox-branching branches, including
// those of other plugins, and leaving out those its exempt_models setting
// leaves in main (BranchableModelViewSet in netbox_branching/api/views.py,
// there since 1.1.0, before the 1.2 line TrueUp supports). Any authenticated
// user may read it.
const branchablePath = "/api/plugins/branching/branchable-models/"

// branchable holds what a client bound to a branch learns of the models
// netbox-branching branches, which it reads before its first write.
type branchable struct {
	// lock is held, by filling its one slot, while the models are read, so
	// they are read once; a caller waiting for it gives up when its context
	// ends.
	lock  chan struct{}
	types map[string]bool // by app_label.model, such as dcim.manufacturer; nil until read
}

// modelLabel reports whether s can be an app label or a model name, as
// ContentType holds them: not empty, at most 100 characters, and without the
// dot that joins them. Django requires a Python identifier, which a plugin's
// label can be in upper case or another script; TrueUp looks its own types
// up by exact name, so any other label can't be mistaken for one.
func modelLabel(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 100 && !strings.Contains(s, ".")
}

// branched returns the object types netbox-branching branches, reading them
// once for each binding to a branch. It reads them without the branch
// header, as it reads branches themselves.
func (c *Client) branched(ctx context.Context) (map[string]bool, error) {
	if c.branchable == nil {
		return nil, errors.New("the client isn't bound to a branch")
	}
	select {
	case c.branchable.lock <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("read the models netbox-branching branches: %w", ctx.Err())
	}
	defer func() { <-c.branchable.lock }()
	if c.branchable.types != nil {
		return c.branchable.types, nil
	}
	var models *[]struct {
		AppLabel *string `json:"app_label"`
		Model    *string `json:"model"`
	}
	if _, err := c.onMain().getJSON(ctx, branchablePath, nil, &models); err != nil {
		return nil, fmt.Errorf("read the models netbox-branching branches: %w", err)
	}
	if models == nil {
		return nil, fmt.Errorf("GET %s: the answer isn't a list of models", branchablePath)
	}
	types := make(map[string]bool, len(*models))
	for _, m := range *models {
		if m.AppLabel == nil || m.Model == nil || !modelLabel(*m.AppLabel) || !modelLabel(*m.Model) {
			return nil, fmt.Errorf("GET %s: the answer holds a model without an app_label and model name", branchablePath)
		}
		types[*m.AppLabel+"."+*m.Model] = true
	}
	c.branchable.types = types
	return types, nil
}
