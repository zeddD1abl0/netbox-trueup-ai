package netbox

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
)

// Fake tokens for a fake NetBox. Low entropy, so that secret scanners don't
// mistake them for real ones, and errors and logs must never repeat them.
const (
	testKey     = "keykeykeykey"
	testSecret  = "secretsecretsecretsecretsecretsecret0000"
	testToken   = "nbt_" + testKey + "." + testSecret
	testV1Token = "v1tokenv1tokenv1tokenv1tokenv1tokenv1tok"
)

// fakeNetBox stands in for NetBox 4.7 in unit tests. It serves /api/status/,
// /api/authentication-check/, cursor-paginated listings of objects, as
// NetBoxPagination does, and OPTIONS on their endpoints, and records every
// request. With writable set, it creates and updates objects too, as
// NetBox's API does; without it, any method but GET and OPTIONS fails the
// test, since only a client made to write may send one.
type fakeNetBox struct {
	t   *testing.T
	srv *httptest.Server

	mu sync.Mutex
	// What it answers with. Tests change these before the client connects,
	// or under mu.
	version       string // netbox-version
	apiVersion    string // the API-Version header
	authorization string // the Authorization header it accepts
	statusOpen    bool   // /api/status/ answers a request without a token, as with LOGIN_REQUIRED off
	maxPageSize   int
	ignoreFilters bool                        // ignores _id and name filters, as NetBox ignores unknown ones
	plugins       any                         // /api/status/'s plugins, or omitted{} to leave them out
	branches      map[string]string           // netbox-branching's branches, by schema ID, to their status
	objects       map[string][]map[string]any // by endpoint, in ID order
	denied        map[string]bool             // endpoints that answer 403
	// writable lets the client write: POST and PATCH on the endpoints the
	// fake holds objects at.
	writable bool
	// cantAdd and cantChange are endpoints whose objects the token may not
	// add or change: OPTIONS leaves POST or PUT out of its actions, and a
	// write answers 403.
	cantAdd, cantChange map[string]bool
	// branchable are the models netbox-branching branches, such as
	// dcim.manufacturer, which its branchable-models endpoint lists unless
	// nil.
	branchable []string
	// clock is the time of the next write, which moves on by half a second
	// with each, and zone the time zone objects' times are given in, as
	// NetBox's TIME_ZONE sets it.
	clock time.Time
	zone  *time.Location
	// handle, if set, answers a request first; it returns false to leave
	// the request to the fake.
	handle func(w http.ResponseWriter, r *http.Request) bool

	requests []request
	// changes are what writes changed, as NetBox's change log records them.
	changes []change
}

// change is one object a write changed, as NetBox's ObjectChange records it.
type change struct {
	action   string // create or update
	endpoint string
	id       int64
	message  string // the request's changelog_message
	branch   string // X-NetBox-Branch, or empty for main
}

// request is what the fake recorded of one request.
type request struct {
	method        string
	path          string
	query         url.Values
	authorization string
	accept        string
	userAgent     string
	// branch is the X-NetBox-Branch header, and hasBranch whether there
	// was one.
	branch    string
	hasBranch bool
	// What a write sent.
	body           []byte
	contentType    string
	ifMatch        string
	acceptEncoding string
}

// omitted, as a fake's plugins, leaves plugins out of /api/status/.
type omitted struct{}

func newFake(t *testing.T) *fakeNetBox {
	t.Helper()
	f := &fakeNetBox{
		t:             t,
		version:       "4.7.2",
		apiVersion:    "4.7",
		authorization: "Bearer " + testToken,
		maxPageSize:   1000,
		objects:       map[string][]map[string]any{},
		denied:        map[string]bool{},
		plugins:       map[string]any{},
		branches:      map[string]string{},
		cantAdd:       map[string]bool{},
		cantChange:    map[string]bool{},
		clock:         time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
		zone:          time.UTC,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeNetBox) serve(w http.ResponseWriter, r *http.Request) {
	// The whole body first, so that a handler that never answers doesn't
	// leave the client blocked sending it.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("fake NetBox: read the request's body: %v", err)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	f.mu.Lock()
	writable := f.writable
	f.mu.Unlock()
	switch r.Method {
	case http.MethodGet, http.MethodOptions:
	case http.MethodPost, http.MethodPatch:
		if !writable {
			f.t.Errorf("the client sent %s %s, but this test doesn't let it write", r.Method, r.URL.Path)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
	default:
		f.t.Errorf("the client sent %s %s, but it never sends %s", r.Method, r.URL.Path, r.Method)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_, hasBranch := r.Header[http.CanonicalHeaderKey(branchHeader)]
	f.mu.Lock()
	f.requests = append(f.requests, request{
		method: r.Method, path: r.URL.Path, query: r.URL.Query(), authorization: r.Header.Get("Authorization"),
		accept: r.Header.Get("Accept"), userAgent: r.Header.Get("User-Agent"),
		branch: r.Header.Get(branchHeader), hasBranch: hasBranch,
		body: body, contentType: r.Header.Get("Content-Type"), ifMatch: r.Header.Get("If-Match"),
		acceptEncoding: r.Header.Get("Accept-Encoding"),
	})
	handle := f.handle
	f.mu.Unlock()
	if handle != nil && handle(w, r) {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	// As netbox-branching's middleware does, before anything else but
	// /api/status/, a branch the request names must exist and be ready.
	// handle may have changed the request's headers, as a proxy can.
	if _, named := r.Header[http.CanonicalHeaderKey(branchHeader)]; named && r.URL.Path != statusPath {
		switch status, ok := f.branches[r.Header.Get(branchHeader)]; {
		case !ok:
			f.writeBadRequest(w, "Invalid branch identifier")
			return
		case status != BranchReady:
			f.writeBadRequest(w, "Selected branch is not ready.")
			return
		}
	}
	// As in NetBox, a token it refuses fails every request, since REST
	// framework authenticates before it checks permissions. Only a request
	// without a token can see /api/status/ unauthenticated.
	auth := r.Header.Get("Authorization")
	authorized := auth == f.authorization
	switch {
	case r.URL.Path == statusPath && (authorized || (auth == "" && f.statusOpen)):
		status := map[string]any{"netbox-version": f.version, "netbox-full-version": f.version, "plugins": f.plugins}
		if _, omit := f.plugins.(omitted); omit {
			delete(status, "plugins")
		}
		f.writeJSON(w, http.StatusOK, status)
	case auth == "":
		f.writeJSON(w, http.StatusForbidden, map[string]any{"detail": "Authentication credentials were not provided."})
	case !authorized:
		f.writeJSON(w, http.StatusForbidden, map[string]any{"detail": "Invalid v2 token"})
	case r.URL.Path == authCheckPath:
		f.writeJSON(w, http.StatusOK, map[string]any{"id": 1, "username": "trueup"})
	case r.Method == http.MethodOptions && f.objects[r.URL.Path] != nil:
		f.options(w, r)
	case r.Method == http.MethodPost && f.objects[r.URL.Path] != nil:
		f.create(w, r, body)
	case r.Method == http.MethodPatch:
		f.update(w, r, body)
	case r.Method != http.MethodGet:
		f.writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not found."})
	case r.URL.Path == branchablePath && f.branchable != nil:
		// Unpaginated, as netbox-branching gives it.
		models := []map[string]any{}
		for _, label := range f.branchable {
			app, model, _ := strings.Cut(label, ".")
			models = append(models, map[string]any{"app_label": app, "model": model, "verbose_name": model, "verbose_name_plural": model + "s"})
		}
		f.writeJSON(w, http.StatusOK, models)
	case f.denied[r.URL.Path]:
		f.writeJSON(w, http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."})
	case f.objects[r.URL.Path] != nil:
		f.list(w, r)
	case f.detail(w, r):
	default:
		f.writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not found."})
	}
}

// detail answers a GET of one object, by its endpoint and ID, as NetBox
// does, with 404 for an ID it hasn't got, and reports whether the path names
// one of the fake's endpoints and an ID.
func (f *fakeNetBox) detail(w http.ResponseWriter, r *http.Request) bool {
	trimmed, ok := strings.CutSuffix(r.URL.Path, "/")
	slash := strings.LastIndex(trimmed, "/")
	endpoint := trimmed[:slash+1]
	id, err := strconv.ParseInt(trimmed[slash+1:], 10, 64)
	if !ok || err != nil || f.objects[endpoint] == nil {
		return false
	}
	if f.denied[endpoint] {
		f.writeJSON(w, http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."})
		return true
	}
	i := slices.IndexFunc(f.objects[endpoint], func(o map[string]any) bool { return o["id"] == id })
	if i < 0 {
		f.writeJSON(w, http.StatusNotFound, map[string]any{"detail": "No Object matches the given query."})
		return true
	}
	f.writeJSON(w, http.StatusOK, f.render(f.objects[endpoint][i]))
	return true
}

// options answers OPTIONS on a list endpoint as NetBox does, needing no
// permission but an authenticated user's: its actions hold POST if the token
// may add the objects, PUT if it may change them, and are left out if it may
// do neither (BulkOperationMetadata.determine_actions in
// netbox/netbox/api/metadata.py, and REST framework's SimpleMetadata).
func (f *fakeNetBox) options(w http.ResponseWriter, r *http.Request) {
	actions := map[string]any{}
	if !f.cantAdd[r.URL.Path] {
		actions[http.MethodPost] = map[string]any{"name": map[string]any{"type": "string", "required": true}}
	}
	if !f.cantChange[r.URL.Path] {
		actions[http.MethodPut] = map[string]any{"name": map[string]any{"type": "string", "required": false}}
	}
	answer := map[string]any{
		"name": "Object List", "description": "",
		"renders": []string{"application/json", "text/html"},
		"parses":  []string{"application/json", "multipart/form-data"},
	}
	if len(actions) > 0 {
		answer["actions"] = actions
	}
	f.writeJSON(w, http.StatusOK, answer)
}

// create answers a POST of one object, or of a list of them, as NetBox does:
// it refuses without the add permission, and creates all or none, requiring
// a name that no other object at the endpoint has. A refused bulk create has
// an error for each object it refused, by index (BulkCreateModelMixin in
// netbox/netbox/api/viewsets/mixins.py).
func (f *fakeNetBox) create(w http.ResponseWriter, r *http.Request, body []byte) {
	endpoint := r.URL.Path
	if f.cantAdd[endpoint] {
		f.writeJSON(w, http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."})
		return
	}
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "JSON parse error - " + err.Error()})
		return
	}
	_, bulk := doc.([]any)
	var items []any
	if bulk {
		items, _ = doc.([]any)
	} else {
		items = []any{doc}
	}
	taken := map[string]bool{}
	for _, o := range f.objects[endpoint] {
		name, _ := o["name"].(string)
		taken[name] = true
	}
	var refused []map[string]any
	var objects []map[string]any
	var messages []string
	for i, item := range items {
		fields, ok := item.(map[string]any)
		errs := map[string]any{}
		switch name, _ := fields["name"].(string); {
		case !ok:
			errs["non_field_errors"] = []string{"Invalid data. Expected a dictionary, but got list."}
		case name == "":
			errs["name"] = []string{"This field is required."}
		case taken[name]:
			errs["name"] = []string{"object with this name already exists."}
		default:
			taken[name] = true
		}
		if len(errs) > 0 {
			refused = append(refused, map[string]any{"index": i, "errors": errs})
			continue
		}
		msg, _ := fields["changelog_message"].(string)
		messages = append(messages, msg)
		obj := maps.Clone(fields)
		delete(obj, "changelog_message")
		objects = append(objects, obj)
	}
	switch {
	case len(refused) > 0 && bulk:
		f.writeJSON(w, http.StatusBadRequest, map[string]any{
			"detail": fmt.Sprintf("%d of %d objects could not be created.", len(refused), len(items)),
			"errors": refused,
		})
		return
	case len(refused) > 0:
		f.writeJSON(w, http.StatusBadRequest, refused[0]["errors"])
		return
	}
	next := int64(1)
	if n := len(f.objects[endpoint]); n > 0 {
		next, _ = f.objects[endpoint][n-1]["id"].(int64)
		next++
	}
	answers := make([]map[string]any, 0, len(objects))
	for i, obj := range objects {
		id := next + int64(i)
		now := f.tick()
		obj["id"], obj["url"], obj["created"], obj["last_updated"] = id, "http://netbox.example.com"+endpoint+strconv.FormatInt(id, 10)+"/", now, now
		if endpoint == branchesPath {
			// As netbox-branching makes a branch: new, owned by the
			// token's user, with a schema ID of its own.
			schemaID := fmt.Sprintf("new%05d", id)
			obj["schema_id"], obj["status"] = schemaID, map[string]any{"value": "new", "label": "New"}
			obj["owner"] = map[string]any{"id": 1, "username": "trueup", "display": "trueup"}
			obj["merged_time"], obj["merged_by"], obj["last_sync"] = nil, nil, nil
			f.branches[schemaID] = "new"
		}
		f.objects[endpoint] = append(f.objects[endpoint], obj)
		f.changes = append(f.changes, change{action: "create", endpoint: endpoint, id: id, message: messages[i], branch: r.Header.Get(branchHeader)})
		answers = append(answers, f.render(obj))
	}
	if bulk {
		f.writeJSON(w, http.StatusCreated, answers)
		return
	}
	w.Header().Set("ETag", f.etag(objects[0]))
	f.writeJSON(w, http.StatusCreated, answers[0])
}

// update answers a PATCH of one object, at its endpoint and ID, as NetBox
// does: it refuses without the change permission, refuses with 412 and the
// object's ETag if If-Match names none of the object's ETags, and requires
// that a name it changes be unique (NetBoxModelViewSet.update in
// netbox/netbox/api/viewsets/__init__.py).
func (f *fakeNetBox) update(w http.ResponseWriter, r *http.Request, body []byte) {
	trimmed := strings.TrimSuffix(r.URL.Path, "/")
	slash := strings.LastIndex(trimmed, "/")
	endpoint := trimmed[:slash+1]
	id, err := strconv.ParseInt(trimmed[slash+1:], 10, 64)
	if err != nil || f.objects[endpoint] == nil || !strings.HasSuffix(r.URL.Path, "/") {
		f.writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not found."})
		return
	}
	if f.cantChange[endpoint] {
		f.writeJSON(w, http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."})
		return
	}
	i := slices.IndexFunc(f.objects[endpoint], func(o map[string]any) bool { return o["id"] == id })
	if i < 0 {
		f.writeJSON(w, http.StatusNotFound, map[string]any{"detail": "No Object matches the given query."})
		return
	}
	obj := f.objects[endpoint][i]
	if ifMatch := r.Header.Get("If-Match"); ifMatch != "" {
		etag := f.etag(obj)
		matched := false
		for _, tag := range strings.Split(ifMatch, ",") {
			if tag = strings.TrimSpace(tag); tag == "*" || tag == etag {
				matched = true
			}
		}
		if !matched {
			w.Header().Set("ETag", etag)
			f.writeJSON(w, http.StatusPreconditionFailed, map[string]any{"detail": "Precondition failed."})
			return
		}
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"non_field_errors": []string{"Invalid data. Expected a dictionary."}})
		return
	}
	if name, ok := fields["name"].(string); ok {
		for _, o := range f.objects[endpoint] {
			if o["name"] == name && o["id"] != id {
				f.writeJSON(w, http.StatusBadRequest, map[string]any{"name": []string{"object with this name already exists."}})
				return
			}
		}
	}
	msg, _ := fields["changelog_message"].(string)
	delete(fields, "changelog_message")
	maps.Copy(obj, fields)
	obj["last_updated"] = f.tick()
	f.changes = append(f.changes, change{action: "update", endpoint: endpoint, id: id, message: msg, branch: r.Header.Get(branchHeader)})
	w.Header().Set("ETag", f.etag(obj))
	f.writeJSON(w, http.StatusOK, f.render(obj))
}

// tick returns the time of a write, and moves the clock on.
func (f *fakeNetBox) tick() time.Time {
	now := f.clock
	f.clock = f.clock.Add(500 * time.Millisecond)
	return now
}

// etag is NetBox's ETag for obj: W/ and its last_updated, or its created, as
// Python's isoformat gives it in UTC, without a fraction of a second if it is
// zero (ETagMixin._get_etag in netbox/netbox/api/viewsets/__init__.py). An
// object without either has none.
func (f *fakeNetBox) etag(obj map[string]any) string {
	t, ok := obj["last_updated"].(time.Time)
	if !ok {
		if t, ok = obj["created"].(time.Time); !ok {
			return ""
		}
	}
	iso := strings.TrimSuffix(t.UTC().Format("2006-01-02T15:04:05.000000"), ".000000")
	return `W/"` + iso + `+00:00"`
}

// render returns obj as NetBox's API gives it: times as REST framework's
// DateTimeField gives them, Python's isoformat in NetBox's time zone, with Z
// for UTC.
func (f *fakeNetBox) render(obj map[string]any) map[string]any {
	out := maps.Clone(obj)
	for k, v := range out {
		if t, ok := v.(time.Time); ok {
			t = t.In(f.zone)
			iso := strings.TrimSuffix(t.Format("2006-01-02T15:04:05.000000"), ".000000") + t.Format("-07:00")
			if strings.HasSuffix(iso, "+00:00") {
				iso = strings.TrimSuffix(iso, "+00:00") + "Z"
			}
			out[k] = iso
		}
	}
	return out
}

// list answers as NetBoxPagination does in cursor mode: objects with IDs from
// start, at most limit of them, capped at MAX_PAGE_SIZE, and a next link if
// the page is full.
func (f *fakeNetBox) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	start, err := strconv.ParseInt(q.Get("start"), 10, 64)
	if err != nil {
		f.t.Errorf("listing %s without a start: %s", r.URL.Path, r.URL.RawQuery)
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"detail": "no start"})
		return
	}
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit == 0 || limit > f.maxPageSize {
		limit = f.maxPageSize
	}
	var results []map[string]any
	for _, obj := range f.objects[r.URL.Path] {
		if id, _ := obj["id"].(int64); id >= start && f.matches(obj, q) && len(results) < limit {
			results = append(results, f.render(obj))
		}
	}
	var next any
	if len(results) == limit {
		last, _ := results[len(results)-1]["id"].(int64)
		q.Set("start", strconv.FormatInt(last+1, 10))
		next = "http://" + r.Host + r.URL.Path + "?" + q.Encode()
	}
	if results == nil {
		results = []map[string]any{}
	}
	f.writeJSON(w, http.StatusOK, map[string]any{"count": nil, "next": next, "previous": nil, "results": results})
}

// matches applies the _id filters, id, and name, in q to obj, unless the
// fake ignores them. id takes any of its values, and name is exact, case
// included, as NetBox's is for netbox-branching's branches (BranchFilterSet
// in netbox_branching/filtersets.py).
func (f *fakeNetBox) matches(obj map[string]any, q url.Values) bool {
	if f.ignoreFilters {
		return true
	}
	for key, values := range q {
		if key == "id" {
			id, _ := obj["id"].(int64)
			if !slices.Contains(values, strconv.FormatInt(id, 10)) {
				return false
			}
			continue
		}
		if key == "name" {
			if name, _ := obj["name"].(string); !slices.Contains(values, name) {
				return false
			}
			continue
		}
		field, isFilter := strings.CutSuffix(key, "_id")
		if !isFilter {
			continue
		}
		ref, _ := obj[field].(map[string]any)
		id, _ := ref["id"].(int64)
		if !slices.Contains(values, strconv.FormatInt(id, 10)) {
			return false
		}
	}
	return true
}

func (f *fakeNetBox) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("API-Version", f.apiVersion)
	w.Header().Set("X-Request-ID", "11111111-2222-3333-4444-555555555555")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		f.t.Errorf("fake NetBox: encode answer: %v", err)
	}
}

// writeBadRequest answers as Django's HttpResponseBadRequest does, which
// netbox-branching's middleware answers with: 400, HTML's content type,
// though the body is plain text, and the headers NetBox's own middleware
// adds.
func (f *fakeNetBox) writeBadRequest(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("API-Version", f.apiVersion)
	w.Header().Set("X-Request-ID", "11111111-2222-3333-4444-555555555555")
	w.WriteHeader(http.StatusBadRequest)
	if _, err := io.WriteString(w, text); err != nil {
		f.t.Errorf("fake NetBox: write answer: %v", err)
	}
}

// addBranch stores a branch of netbox-branching, as its list gives it, which
// the middleware knows by its schema ID.
func (f *fakeNetBox) addBranch(id int64, name, schemaID, status string) {
	f.add(branchesPath, []int64{id}, func(int64) map[string]any {
		return map[string]any{
			"url": "http://netbox.example.com" + branchesPath + strconv.FormatInt(id, 10) + "/", "display": name,
			"name": name, "status": map[string]any{"value": status, "label": status},
			"owner":       map[string]any{"id": 1, "username": "alice", "display": "alice"},
			"description": "branch " + name, "schema_id": schemaID, "last_sync": "2026-11-26T23:21:32.709369Z",
			"merged_time": nil, "merged_by": nil, "comments": "", "tags": []any{}, "custom_fields": map[string]any{},
		}
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branches[schemaID] = status
}

// add stores objects at endpoint with the given IDs, each with a name and
// the fields that fields returns for it.
func (f *fakeNetBox) add(endpoint string, ids []int64, fields func(id int64) map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		obj := map[string]any{"id": id, "name": "object " + strconv.FormatInt(id, 10)}
		if fields != nil {
			for k, v := range fields(id) {
				obj[k] = v
			}
		}
		f.objects[endpoint] = append(f.objects[endpoint], obj)
	}
	slices.SortFunc(f.objects[endpoint], func(a, b map[string]any) int {
		return cmp.Compare(a["id"].(int64), b["id"].(int64)) //nolint:forcetypeassert // the fake stores int64 IDs
	})
}

// written returns the changes writes made so far.
func (f *fakeNetBox) written() []change {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.changes)
}

func (f *fakeNetBox) recorded() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// paths returns the path of each request so far.
func (f *fakeNetBox) paths() []string {
	var out []string
	for _, r := range f.recorded() {
		out = append(out, r.path)
	}
	return out
}

// isStatus reports whether err is an answer with code.
func isStatus(err error, code int) bool {
	se, ok := errors.AsType[*StatusError](err)
	return ok && se.StatusCode == code
}

// ids returns 1 to n.
func ids(n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = int64(i + 1)
	}
	return out
}

// testClient is a client for a fake NetBox, with what it logged and the
// waits it would have made between retries.
type testClient struct {
	*Client
	logs   *bytes.Buffer
	sleeps *[]time.Duration
}

// newTestClient makes a client for f with opts, where URL, Token and Logger
// default to f's, a token f accepts, and a debug logger. tweak, if not nil,
// changes the client before it connects. It doesn't connect: call connect.
func newTestClient(t *testing.T, f *fakeNetBox, opts Options, tweak func(*Client)) testClient {
	t.Helper()
	if opts.URL == "" {
		opts.URL = f.srv.URL
	}
	if !opts.Token.IsSet() {
		opts.Token = config.NewSecret(testToken)
	}
	logs := &bytes.Buffer{}
	var mu sync.Mutex
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewJSONHandler(&lockedWriter{w: logs, mu: &mu}, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	c, err := newClient(opts)
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	sleeps := &[]time.Duration{}
	c.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		*sleeps = append(*sleeps, d)
		mu.Unlock()
		return ctx.Err()
	}
	if tweak != nil {
		tweak(c)
	}
	return testClient{Client: c, logs: logs, sleeps: sleeps}
}

// connected is newTestClient followed by a successful connect.
func connected(t *testing.T, f *fakeNetBox, opts Options, tweak func(*Client)) testClient {
	t.Helper()
	c := newTestClient(t, f, opts, tweak)
	if err := c.connect(t.Context()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	return c
}

// lockedWriter serializes writes from concurrent requests' logs.
type lockedWriter struct {
	w  *bytes.Buffer
	mu *sync.Mutex
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
