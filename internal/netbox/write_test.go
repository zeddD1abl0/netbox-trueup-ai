package netbox

import (
	"bytes"
	"cmp"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
)

var (
	manufacturerType = ObjectType{Name: "dcim.manufacturer", Endpoint: "/api/dcim/manufacturers/"}
	deviceTypeType   = ObjectType{Name: "dcim.devicetype", Endpoint: "/api/dcim/device-types/"}
	// frontPortsType carries its mappings to rear ports, as rear_ports.
	frontPortsType = ObjectType{Name: "dcim.frontporttemplate", Endpoint: "/api/dcim/front-port-templates/", Nested: []string{"dcim.porttemplatemapping"}}
)

// testMessage is a changelog message as step 23 will make them.
const testMessage = "trueup: plan 7, approved by alice, commit 0123456789ab"

// writingFake is a fake that lets the client write, holding no
// manufacturers, and two device types last changed at its clock.
func writingFake(t *testing.T) *fakeNetBox {
	t.Helper()
	f := newFake(t)
	f.writable = true
	f.objects[manufacturerType.Endpoint] = []map[string]any{}
	f.add(deviceTypeType.Endpoint, ids(2), func(int64) map[string]any {
		now := f.tick()
		return map[string]any{"created": now.Add(-time.Hour), "last_updated": now}
	})
	return f
}

// writer is a connected client of f that may write, and tries a failed read
// three more times, so that a test can see that a write is never retried.
func writer(t *testing.T, f *fakeNetBox, tweak func(*Client)) testClient {
	t.Helper()
	return connected(t, f, Options{Writes: true, Retries: 3}, tweak)
}

func jsonOf(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// writesSent returns the requests that weren't GET or OPTIONS.
func writesSent(f *fakeNetBox) []request {
	var out []request
	for _, r := range f.recorded() {
		if r.method != http.MethodGet && r.method != http.MethodOptions {
			out = append(out, r)
		}
	}
	return out
}

// wantOutcome fails the test unless err is a *WriteError with outcome want.
func wantOutcome(t *testing.T, err error, want Outcome) {
	t.Helper()
	_ = asWriteError(t, err, want)
}

// asWriteError returns err as a *WriteError, failing the test if it isn't
// one, or its outcome isn't want.
func asWriteError(t *testing.T, err error, want Outcome) *WriteError {
	t.Helper()
	we, ok := errors.AsType[*WriteError](err)
	if !ok {
		t.Fatalf("error %v (%T) isn't a *WriteError", err, err)
	}
	if we.Outcome != want {
		t.Errorf("outcome = %v, want %v; error: %v", we.Outcome, want, err)
	}
	return we
}

// listedETag lists the device type id at f, as compare would, and returns the
// ETag that ETagOf makes of it.
func listedETag(t *testing.T, c *Client, id int64) string {
	t.Helper()
	var etag string
	err := c.ListByID(t.Context(), deviceTypeType.Endpoint, []int64{id}, nil, func(raw json.RawMessage) error {
		var err error
		etag, err = ETagOf(raw)
		return err
	})
	if err != nil {
		t.Fatalf("list device type %d: %v", id, err)
	}
	return etag
}

func TestETagOf(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, raw, want, wantErr string
		// noETag is whether the error is ErrNoETag.
		noETag bool
	}{
		{name: "microseconds", raw: `{"last_updated": "2026-12-03T00:07:14.779269Z"}`, want: `W/"2026-12-03T00:07:14.779269+00:00"`},
		{name: "no fraction", raw: `{"last_updated": "2026-12-03T00:07:14Z"}`, want: `W/"2026-12-03T00:07:14+00:00"`},
		{name: "a zero fraction", raw: `{"last_updated": "2026-12-03T00:07:14.000000Z"}`, want: `W/"2026-12-03T00:07:14+00:00"`},
		{name: "a short fraction", raw: `{"last_updated": "2026-12-03T00:07:14.5Z"}`, want: `W/"2026-12-03T00:07:14.500000+00:00"`},
		{name: "leading zeros", raw: `{"last_updated": "2026-12-03T00:07:14.000042Z"}`, want: `W/"2026-12-03T00:07:14.000042+00:00"`},
		{name: "another offset", raw: `{"last_updated": "2026-12-03T10:07:14.779269+10:00"}`, want: `W/"2026-12-03T00:07:14.779269+00:00"`},
		{name: "across a day", raw: `{"last_updated": "2026-12-03T01:00:00+02:00"}`, want: `W/"2026-12-02T23:00:00+00:00"`},
		{name: "UTC as an offset", raw: `{"last_updated": "2026-12-03T00:07:14+00:00"}`, want: `W/"2026-12-03T00:07:14+00:00"`},
		{
			name: "created, with last_updated null", raw: `{"created": "2026-12-01T08:00:00.25Z", "last_updated": null}`,
			want: `W/"2026-12-01T08:00:00.250000+00:00"`,
		},
		// A listing narrowed with fields may leave out what NetBox has.
		{name: "created, without last_updated", raw: `{"id": 3, "created": "2026-12-01T08:00:00.25Z"}`, wantErr: "the object has no last_updated"},
		{name: "last_updated null, without created", raw: `{"last_updated": null}`, wantErr: "last_updated is null, and it has no created"},
		{
			name: "last_updated before created", raw: `{"created": "2026-12-01T08:00:00Z", "last_updated": "2026-12-02T08:00:00Z"}`,
			want: `W/"2026-12-02T08:00:00+00:00"`,
		},
		{name: "neither", raw: `{"id": 3}`, wantErr: "the object has no last_updated"},
		// NetBox gives it no ETag, as it can't.
		{name: "both null", raw: `{"created": null, "last_updated": null}`, wantErr: "neither last_updated nor created", noETag: true},
		{name: "not text", raw: `{"last_updated": 1764720434}`, wantErr: "last_updated isn't text"},
		{name: "not a time", raw: `{"last_updated": "yesterday"}`, wantErr: "last_updated isn't an RFC 3339 time"},
		{name: "no zone", raw: `{"last_updated": "2026-12-03T00:07:14"}`, wantErr: "isn't an RFC 3339 time"},
		{name: "nanoseconds", raw: `{"last_updated": "2026-12-03T00:07:14.779269001Z"}`, wantErr: "more precise than the microseconds"},
		{name: "year 0", raw: `{"last_updated": "0000-12-31T23:00:00Z"}`, wantErr: "outside the years"},
		{name: "a year past 9999 in UTC", raw: `{"last_updated": "9999-12-31T23:00:00-02:00"}`, wantErr: "outside the years"},
		{name: "a list", raw: `[{"last_updated": "2026-12-03T00:07:14Z"}]`, wantErr: "isn't a JSON object"},
		{name: "null", raw: `null`, wantErr: "isn't a JSON object"},
		{name: "not JSON", raw: `{"last_updated": `, wantErr: "isn't a JSON object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ETagOf(json.RawMessage(tt.raw))
			if errors.Is(err, ErrNoETag) != tt.noETag {
				t.Errorf("ETagOf(%s) error = %v; is ErrNoETag: %v, want %v", tt.raw, err, !tt.noETag, tt.noETag)
			}
			switch {
			case tt.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("ETagOf(%s) = %q, %v; want an error with %q", tt.raw, got, err, tt.wantErr)
				}
			case err != nil || got != tt.want:
				t.Errorf("ETagOf(%s) = %q, %v; want %q", tt.raw, got, err, tt.want)
			case !etagPattern.MatchString(got):
				t.Errorf("ETagOf(%s) = %q, which Update wouldn't send", tt.raw, got)
			}
		})
	}
	// Its errors don't quote NetBox's values, which could hold anything.
	for _, raw := range []string{
		`{"last_updated": "nbt_quoted.value"}`,
		`{"last_updated": "2026-12-03T00:07:14.779269001Z", "x": "nbt_quoted.value"}`,
		`{"last_updated": "0000-12-31T23:00:00Z"}`,
	} {
		if _, err := ETagOf(json.RawMessage(raw)); err == nil || strings.Contains(err.Error(), "nbt_quoted") ||
			strings.Contains(err.Error(), "779269001") || strings.Contains(err.Error(), "T23:00") {
			t.Errorf("ETagOf(%s) error = %v, which quotes the object", raw, err)
		}
	}
}

func TestCheckChangelogMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, msg, wantErr string
	}{
		{name: "a message", msg: testMessage},
		{name: "200 characters, each of two bytes", msg: strings.Repeat("é", 200)},
		{name: "a line separator", msg: "a\u2028b", wantErr: "U+2028"},
		{name: "a paragraph separator", msg: "a\u2029b", wantErr: "U+2029"},
		// Bidirectional controls would show a path reversed or disguised.
		{name: "a right-to-left override", msg: "trueup: device-types/a\u202egpj.yaml", wantErr: "U+202E"},
		{name: "a left-to-right isolate", msg: "a\u2066b", wantErr: "U+2066"},
		{name: "a left-to-right mark", msg: "a\u200eb", wantErr: "U+200E"},
		{name: "an Arabic letter mark", msg: "a\u061cb", wantErr: "U+061C"},
		// Joiners belong to some scripts and emoji, and stay.
		{name: "a zero-width non-joiner", msg: "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"},
		{name: "a zero-width joiner", msg: "a\u200db"},
		{name: "a no-break space", msg: "a\u00a0b"},
		{name: "white space around, kept", msg: " trueup "},
		{name: "empty", msg: "", wantErr: "can't be empty"},
		{name: "201 characters", msg: strings.Repeat("é", 201), wantErr: "a changelog message of 201 characters is longer than the 200 NetBox stores"},
		{name: "not UTF-8", msg: "trueup \xff", wantErr: "valid UTF-8"},
		{name: "NUL", msg: "trueup\x00", wantErr: "can't hold a control character, a line break or a bidirectional control, such as U+0000"},
		{name: "a line break", msg: "trueup\napproved", wantErr: "U+000A"},
		{name: "a tab", msg: "trueup\tplan", wantErr: "U+0009"},
		{name: "DEL", msg: "trueup\x7f", wantErr: "U+007F"},
		{name: "a C1 control", msg: "trueup\u0085", wantErr: "U+0085"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := CheckChangelogMessage(tt.msg)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("CheckChangelogMessage(%q) = %v, want nil", tt.msg, err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("CheckChangelogMessage(%q) = %v, want an error with %q", tt.msg, err, tt.wantErr)
			}
		})
	}
}

func TestCreate(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	w, err := c.Create(t.Context(), manufacturerType, Create{
		Fields: jsonOf(t, map[string]any{"name": "Netgear", "slug": "netgear"}), Message: testMessage,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if w.ID != 1 || w.ETag != `W/"2026-12-03T10:00:01+00:00"` || w.RequestID != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("Create = #%d with ETag %s and request ID %q, want #1, the fake's third tick and its request ID", w.ID, w.ETag, w.RequestID)
	}
	var obj map[string]any
	if err := json.Unmarshal(w.Object, &obj); err != nil || obj["name"] != "Netgear" || obj["last_updated"] != "2026-12-03T10:00:01Z" {
		t.Errorf("Create's object = %s (%v)", w.Object, err)
	}

	sent := writesSent(f)
	if len(sent) != 1 {
		t.Fatalf("sent %d writes, want 1", len(sent))
	}
	r := sent[0]
	var body map[string]any
	if err := json.Unmarshal(r.body, &body); err != nil {
		t.Fatalf("the body isn't JSON: %s", r.body)
	}
	want := map[string]any{"name": "Netgear", "slug": "netgear", "changelog_message": testMessage}
	if r.method != http.MethodPost || r.path != manufacturerType.Endpoint || len(r.query) != 0 ||
		r.contentType != "application/json" || r.ifMatch != "" || r.hasBranch || !gocmp.Equal(body, want) ||
		r.acceptEncoding != "identity" {
		t.Errorf("sent %s %s?%s, Content-Type %q, If-Match %q, Accept-Encoding %q, branch %v, body %v",
			r.method, r.path, r.query.Encode(), r.contentType, r.ifMatch, r.acceptEncoding, r.hasBranch, body)
	}
	if got := f.written(); !gocmp.Equal(got, []change{{action: "create", endpoint: manufacturerType.Endpoint, id: 1, message: testMessage}}, gocmp.AllowUnexported(change{})) {
		t.Errorf("NetBox recorded %+v", got)
	}
}

func TestCreateAll(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	var ops []Create
	for i, name := range []string{"Netgear", "Cisco", "Juniper"} {
		ops = append(ops, Create{Fields: jsonOf(t, map[string]any{"name": name}), Message: fmt.Sprintf("%s, object %d", testMessage, i)})
	}
	all, err := c.CreateAll(t.Context(), manufacturerType, ops)
	if err != nil {
		t.Fatalf("CreateAll: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("CreateAll gave %d objects, want 3", len(all))
	}
	for i, w := range all {
		var obj struct{ Name string }
		_ = json.Unmarshal(w.Object, &obj)
		wantName := []string{"Netgear", "Cisco", "Juniper"}[i]
		if w.ID != int64(i+1) || obj.Name != wantName || !etagPattern.MatchString(w.ETag) || w.RequestID != "11111111-2222-3333-4444-555555555555" {
			t.Errorf("object %d = #%d %q with ETag %s and request ID %q, want #%d %q", i, w.ID, obj.Name, w.ETag, w.RequestID, i+1, wantName)
		}
	}
	sent := writesSent(f)
	if len(sent) != 1 || sent[0].body[0] != '[' || len(sent[0].query) != 0 {
		t.Fatalf("sent %d writes, want one bulk create: %+v", len(sent), sent)
	}
	for i, ch := range f.written() {
		if want := fmt.Sprintf("%s, object %d", testMessage, i); ch.message != want || ch.id != int64(i+1) {
			t.Errorf("change %d: #%d with message %q, want #%d with %q", i, ch.id, ch.message, i+1, want)
		}
	}
}

// NetBox refuses a whole batch with an error for each object it refused, by
// its index, and creates none.
func TestCreateAllRefused(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	if _, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Cisco"}), Message: testMessage}); err != nil {
		t.Fatal(err)
	}
	ops := []Create{
		{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage},
		{Fields: jsonOf(t, map[string]any{"name": "Cisco"}), Message: testMessage},
		{Fields: jsonOf(t, map[string]any{"name": "Juniper"}), Message: testMessage},
		{Fields: jsonOf(t, map[string]any{"slug": "arista"}), Message: testMessage},
	}
	_, err := c.CreateAll(t.Context(), manufacturerType, ops)
	we := asWriteError(t, err, Refused)
	want := []ObjectError{
		{Index: 1, Errors: []FieldError{{Field: "name", Message: "object with this name already exists."}}},
		{Index: 3, Errors: []FieldError{{Field: "name", Message: "This field is required."}}},
	}
	if diff := gocmp.Diff(want, we.Objects); diff != "" {
		t.Errorf("Objects (-want +got):\n%s", diff)
	}
	if we.Message != "2 of 4 objects could not be created." || we.StatusCode != http.StatusBadRequest || !we.FromNetBox || we.Count != 4 {
		t.Errorf("error = %+v", we)
	}
	wantText := `POST /api/dcim/manufacturers/: NetBox answered 400 Bad Request: "2 of 4 objects could not be created."` +
		`; NetBox made no change to 4 new dcim.manufacturer objects` +
		`; object [1]: "name": "object with this name already exists."` +
		`; object [3]: "name": "This field is required."`
	if err.Error() != wantText {
		t.Errorf("error =\n%s\nwant\n%s", err, wantText)
	}
	if n := len(f.written()); n != 1 {
		t.Errorf("NetBox made %d changes, want only the first create's", n)
	}
	if !isStatus(err, http.StatusBadRequest) {
		t.Errorf("the error doesn't wrap NetBox's 400")
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	etag := listedETag(t, c.Client, 2)
	if etag != `W/"2026-12-03T10:00:00.500000+00:00"` {
		t.Errorf("device type 2's ETag = %s", etag)
	}
	w, err := c.Update(t.Context(), deviceTypeType, 2, etag, jsonOf(t, map[string]any{"part_number": "GS105"}), testMessage)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if w.ID != 2 || w.ETag == etag || w.ETag != listedETag(t, c.Client, 2) {
		t.Errorf("Update = #%d with ETag %s; it was %s, and a listing gives %s", w.ID, w.ETag, etag, listedETag(t, c.Client, 2))
	}
	sent := writesSent(f)
	if len(sent) != 1 {
		t.Fatalf("sent %d writes, want 1", len(sent))
	}
	r := sent[0]
	if r.method != http.MethodPatch || r.path != "/api/dcim/device-types/2/" || r.ifMatch != etag || len(r.query) != 0 || r.contentType != "application/json" ||
		r.acceptEncoding != "identity" {
		t.Errorf("sent %s %s?%s with If-Match %q, Content-Type %q, Accept-Encoding %q", r.method, r.path, r.query.Encode(), r.ifMatch, r.contentType, r.acceptEncoding)
	}
	if got := f.written(); len(got) != 1 || got[0] != (change{action: "update", endpoint: deviceTypeType.Endpoint, id: 2, message: testMessage}) {
		t.Errorf("NetBox recorded %+v", got)
	}

	// The ETag from before the update is stale now.
	_, err = c.Update(t.Context(), deviceTypeType, 2, etag, jsonOf(t, map[string]any{"part_number": "GS108"}), testMessage)
	we := asWriteError(t, err, Refused)
	if !errors.Is(err, ErrPreconditionFailed) || we.ETag != w.ETag || we.StatusCode != http.StatusPreconditionFailed {
		t.Errorf("a stale update: %v, with ETag %q; want ErrPreconditionFailed and %s", err, we.ETag, w.ETag)
	}
	wantText := `PATCH /api/dcim/device-types/2/: NetBox answered 412 Precondition Failed: "Precondition failed."` +
		`; dcim.devicetype #2 changed since TrueUp read it (its ETag is now ` + w.ETag + `), and NetBox made no change`
	if err.Error() != wantText {
		t.Errorf("error =\n%s\nwant\n%s", err, wantText)
	}
	if n := len(f.written()); n != 1 {
		t.Errorf("NetBox made %d changes, want 1", n)
	}

	// An object NetBox hasn't got.
	_, err = c.Update(t.Context(), deviceTypeType, 9, etag, jsonOf(t, map[string]any{"part_number": "GS108"}), testMessage)
	if we := asWriteError(t, err, Refused); we.StatusCode != http.StatusNotFound || errors.Is(err, ErrPreconditionFailed) || we.ID != 9 {
		t.Errorf("updating an object NetBox hasn't got: %v", err)
	}

	// Field errors of one object are its own, at index 0.
	_, err = c.Update(t.Context(), deviceTypeType, 1, listedETag(t, c.Client, 1), jsonOf(t, map[string]any{"name": "object 2"}), testMessage)
	we = asWriteError(t, err, Refused)
	if diff := gocmp.Diff([]ObjectError{{Index: 0, Errors: []FieldError{{Field: "name", Message: "object with this name already exists."}}}}, we.Objects); diff != "" || we.Message != "" {
		t.Errorf("Objects (-want +got):\n%s\nmessage %q", diff, we.Message)
	}
	// NetBox's errors are given once, read, not as the answer's text too.
	if want := `PATCH /api/dcim/device-types/1/: NetBox answered 400 Bad Request` +
		`; NetBox made no change to dcim.devicetype #1; "name": "object with this name already exists."`; err.Error() != want {
		t.Errorf("error =\n%s\nwant\n%s", err, want)
	}
}

// What a write is given is checked before anything is sent.
func TestWritesCheckWhatTheyAreGiven(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	ctx := t.Context()
	const etag = `W/"2026-12-03T10:00:00+00:00"`
	name := jsonOf(t, map[string]any{"name": "Netgear"})
	tests := []struct {
		name    string
		write   func() error
		wantErr string
	}{
		{"fields that are a list", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Fields: json.RawMessage(`[{"name": "x"}]`), Message: testMessage})
			return err
		}, "aren't a JSON object"},
		{"fields that are null", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Fields: json.RawMessage(`null`), Message: testMessage})
			return err
		}, "aren't a JSON object"},
		{"no fields", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Message: testMessage})
			return err
		}, "aren't a JSON object"},
		{"fields with an id", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Fields: json.RawMessage(`{"name": "x", "id": 4}`), Message: testMessage})
			return err
		}, "hold an id"},
		{"fields with an id of null", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Fields: json.RawMessage(`{"name": "x", "id": null}`), Message: testMessage})
			return err
		}, "hold an id"},
		{"fields with a changelog message", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Fields: json.RawMessage(`{"name": "x", "changelog_message": "hi"}`), Message: testMessage})
			return err
		}, "hold a changelog_message"},
		{"no message", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Fields: name})
			return err
		}, "can't be empty"},
		{"a message too long", func() error {
			_, err := c.Create(ctx, manufacturerType, Create{Fields: name, Message: strings.Repeat("x", 201)})
			return err
		}, "201 characters"},
		{"a type without a name", func() error {
			_, err := c.Create(ctx, ObjectType{Endpoint: manufacturerType.Endpoint}, Create{Fields: name, Message: testMessage})
			return err
		}, "needs a name"},
		{"a type without an endpoint", func() error {
			_, err := c.Create(ctx, ObjectType{Name: "dcim.manufacturer"}, Create{Fields: name, Message: testMessage})
			return err
		}, "POST : an endpoint is an API path such as /api/dcim/manufacturers/"},
		{"an endpoint with a query", func() error {
			_, err := c.Create(ctx, ObjectType{Name: "dcim.manufacturer", Endpoint: "/api/dcim/manufacturers/?background=true"}, Create{Fields: name, Message: testMessage})
			return err
		}, "POST /api/dcim/manufacturers/?background=true: an endpoint is an API path"},
		{"nothing to create", func() error {
			_, err := c.CreateAll(ctx, manufacturerType, nil)
			return err
		}, "nothing to create"},
		{"a bad object in a batch", func() error {
			_, err := c.CreateAll(ctx, manufacturerType, []Create{{Fields: name, Message: testMessage}, {Fields: name, Message: testMessage}, {Fields: name}})
			return err
		}, "object [2]: a changelog message can't be empty"},
		{"an update of nothing", func() error {
			_, err := c.Update(ctx, deviceTypeType, 1, etag, json.RawMessage(`{}`), testMessage)
			return err
		}, "must change at least one field"},
		{"an update with an id", func() error {
			_, err := c.Update(ctx, deviceTypeType, 1, etag, json.RawMessage(`{"id": 2}`), testMessage)
			return err
		}, "hold an id"},
		{"an update of ID 0", func() error {
			_, err := c.Update(ctx, deviceTypeType, 0, etag, name, testMessage)
			return err
		}, "must be positive, not 0"},
		{"an update without an ETag", func() error {
			_, err := c.Update(ctx, deviceTypeType, 1, "", name, testMessage)
			return err
		}, `"" isn't an ETag NetBox gives`},
		{"an update with a strong ETag", func() error {
			_, err := c.Update(ctx, deviceTypeType, 1, `"2026-12-03T10:00:00+00:00"`, name, testMessage)
			return err
		}, "isn't an ETag NetBox gives"},
		{"an update with two ETags", func() error {
			_, err := c.Update(ctx, deviceTypeType, 1, etag+", "+etag, name, testMessage)
			return err
		}, "isn't an ETag NetBox gives"},
		{"an update with any ETag", func() error {
			_, err := c.Update(ctx, deviceTypeType, 1, "*", name, testMessage)
			return err
		}, "isn't an ETag NetBox gives"},
		{"an update with a line break in its ETag", func() error {
			_, err := c.Update(ctx, deviceTypeType, 1, "W/\"a\r\nX-Evil: 1\"", name, testMessage)
			return err
		}, "isn't an ETag NetBox gives"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.write()
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want one with %q", err, tt.wantErr)
			}
			wantOutcome(t, err, NotSent)
			if !strings.Contains(err.Error(), "TrueUp didn't send the write of") {
				t.Errorf("error = %v, which doesn't say it wasn't sent", err)
			}
		})
	}
	if sent := writesSent(f); len(sent) != 0 {
		t.Errorf("sent %d writes, want none", len(sent))
	}
}

// A client made without Options.Writes never writes.
func TestWritesOff(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := connected(t, f, Options{}, nil)
	ctx := t.Context()
	fields := jsonOf(t, map[string]any{"name": "Netgear"})
	_, err1 := c.Create(ctx, manufacturerType, Create{Fields: fields, Message: testMessage})
	_, err2 := c.CreateAll(ctx, manufacturerType, []Create{{Fields: fields, Message: testMessage}})
	_, err3 := c.Update(ctx, deviceTypeType, 1, `W/"2026-12-03T10:00:00+00:00"`, fields, testMessage)
	for _, err := range []error{err1, err2, err3} {
		wantOutcome(t, err, NotSent)
		if !errors.Is(err, ErrWritesOff) {
			t.Errorf("error = %v, want ErrWritesOff", err)
		}
	}
	if sent := writesSent(f); len(sent) != 0 {
		t.Errorf("sent %d writes, want none", len(sent))
	}
}

// A body larger than NetBox takes by default isn't sent.
func TestWriteBodyLimit(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	big := jsonOf(t, map[string]any{"name": "Netgear", "description": strings.Repeat("x", maxWriteBody/2)})
	_, err := c.CreateAll(t.Context(), manufacturerType, []Create{{Fields: big, Message: testMessage}, {Fields: big, Message: testMessage}})
	wantOutcome(t, err, NotSent)
	if err == nil || !strings.Contains(err.Error(), "more than the 2621440 bytes NetBox takes by default") {
		t.Errorf("error = %v", err)
	}
	if sent := writesSent(f); len(sent) != 0 {
		t.Errorf("sent %d writes, want none", len(sent))
	}

	// One just within it is sent.
	fit := jsonOf(t, map[string]any{"name": "Cisco", "description": strings.Repeat("x", maxWriteBody-200)})
	if _, err := c.Create(t.Context(), manufacturerType, Create{Fields: fit, Message: testMessage}); err != nil {
		t.Errorf("Create of %d bytes: %v", len(fit), err)
	}
}

// A write whose answer has no ETag header, which something in front of NetBox
// removed, is made all the same, with the ETag TrueUp makes, and the client
// warns once that it can't check them.
func TestWriteWithoutAnETagHeader(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("API-Version", "4.7")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id": 4, "name": "Netgear", "created": "2026-12-03T10:00:00Z", "last_updated": "2026-12-03T10:00:00Z"}`))
		return true
	}
	var logged bytes.Buffer
	c := connected(t, f, Options{Writes: true, Logger: slog.New(slog.NewTextHandler(&logged, nil))}, nil)
	for range 2 {
		w, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
		if err != nil || w.ID != 4 || w.ETag != `W/"2026-12-03T10:00:00+00:00"` {
			t.Errorf("Create = %+v, %v", w, err)
		}
	}
	if n := strings.Count(logged.String(), "NetBox's answers to writes have no ETag header"); n != 1 {
		t.Errorf("warned %d times, want once:\n%s", n, logged.String())
	}
}

// Whatever becomes of a write, it is sent once, never retried, and the error
// says whether NetBox may have made the change.
func TestWriteOutcomes(t *testing.T) {
	t.Parallel()
	answer := func(status int, header map[string]string, body string) func(*fakeNetBox, http.ResponseWriter) {
		return func(f *fakeNetBox, w http.ResponseWriter) {
			for k, v := range header {
				w.Header().Set(k, v)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	netbox := map[string]string{"Content-Type": "application/json", "API-Version": "4.7"}
	created := `{"id": 4, "name": "Netgear", "created": "2026-12-03T10:00:00Z", "last_updated": "2026-12-03T10:00:00Z"}`
	createdETag := `W/"2026-12-03T10:00:00+00:00"`
	withETag := func(h map[string]string, etag string) map[string]string {
		out := map[string]string{"ETag": etag}
		for k, v := range h {
			out[k] = v
		}
		return out
	}
	tests := []struct {
		name        string
		answer      func(*fakeNetBox, http.ResponseWriter)
		maxResponse int64
		want        Outcome
		wantStatus  int
		fromNetBox  bool
		wantErr     string
	}{
		{
			name:   "NetBox's 500",
			answer: answer(http.StatusInternalServerError, netbox, `{"error": "value too long for type character varying(200)", "exception": "DataError", "netbox_version": "4.7.2", "python_version": "3.14"}`),
			want:   Uncertain, wantStatus: 500, fromNetBox: true, wantErr: `NetBox answered 500 Internal Server Error: "value too long`,
		},
		{
			name:   "NetBox's 503",
			answer: answer(http.StatusServiceUnavailable, netbox, `{"detail": "busy"}`),
			want:   Uncertain, wantStatus: 503, fromNetBox: true,
		},
		{
			name:   "a proxy's 502",
			answer: answer(http.StatusBadGateway, map[string]string{"Content-Type": "text/html"}, "<html>Bad Gateway</html>"),
			want:   Uncertain, wantStatus: 502,
		},
		{
			name:   "a proxy's 403",
			answer: answer(http.StatusForbidden, map[string]string{"Content-Type": "text/html"}, "<html>Forbidden</html>"),
			want:   Uncertain, wantStatus: 403,
		},
		{
			name:   "a proxy's 413",
			answer: answer(http.StatusRequestEntityTooLarge, map[string]string{"Content-Type": "text/html"}, "<html>Too Large</html>"),
			want:   Uncertain, wantStatus: 413,
		},
		{
			name:   "NetBox's 403",
			answer: answer(http.StatusForbidden, netbox, `{"detail": "You do not have permission to perform this action."}`),
			want:   Refused, wantStatus: 403, fromNetBox: true, wantErr: `"You do not have permission to perform this action."; NetBox made no change to a new dcim.manufacturer`,
		},
		{
			name:   "NetBox's 409",
			answer: answer(http.StatusConflict, netbox, `{"detail": "Conflict"}`),
			want:   Refused, wantStatus: 409, fromNetBox: true,
		},
		{
			name:   "NetBox's 400 in another shape",
			answer: answer(http.StatusBadRequest, netbox, `"just text"`),
			want:   Refused, wantStatus: 400, fromNetBox: true, wantErr: `NetBox answered 400 Bad Request: "\"just text\""`,
		},
		{
			name:   "NetBox's 400 as plain text",
			answer: answer(http.StatusBadRequest, map[string]string{"Content-Type": "text/plain", "API-Version": "4.7"}, "no"),
			want:   Refused, wantStatus: 400, fromNetBox: true,
		},
		{
			name:   "a redirect",
			answer: answer(http.StatusFound, map[string]string{"Location": "https://netbox.example.com/login/", "API-Version": "4.7"}, ""),
			want:   Uncertain, wantStatus: 302, fromNetBox: true, wantErr: `302 Found, a redirect to "https://netbox.example.com/login/", which TrueUp doesn't follow`,
		},
		{
			name:   "a job instead",
			answer: answer(http.StatusAccepted, netbox, `{"job": {"id": 1}}`),
			want:   Uncertain, wantStatus: 202, fromNetBox: true, wantErr: "NetBox answered 202 Accepted, not 201 Created",
		},
		{
			name:   "200 instead of 201",
			answer: answer(http.StatusOK, withETag(netbox, createdETag), created),
			want:   Uncertain, wantStatus: 200, fromNetBox: true, wantErr: "not 201 Created",
		},
		{
			name:   "201 not JSON",
			answer: answer(http.StatusCreated, map[string]string{"Content-Type": "text/html", "API-Version": "4.7", "ETag": createdETag}, created),
			want:   Uncertain, wantStatus: 201, fromNetBox: true, wantErr: "not JSON",
		},
		{
			name:   "201 of another API version",
			answer: answer(http.StatusCreated, withETag(map[string]string{"Content-Type": "application/json", "API-Version": "4.8"}, createdETag), created),
			want:   Uncertain, wantStatus: 201, fromNetBox: true, wantErr: `API-Version "4.8"`,
		},
		{
			name:   "201 without an id",
			answer: answer(http.StatusCreated, withETag(netbox, createdETag), `{"name": "Netgear", "last_updated": "2026-12-03T10:00:00Z"}`),
			want:   Uncertain, wantStatus: 201, fromNetBox: true, wantErr: "no positive id",
		},
		{
			name:   "201 with id 0",
			answer: answer(http.StatusCreated, withETag(netbox, createdETag), `{"id": 0, "last_updated": "2026-12-03T10:00:00Z"}`),
			want:   Uncertain, wantStatus: 201, fromNetBox: true, wantErr: "no positive id",
		},
		{
			name:   "201 without times",
			answer: answer(http.StatusCreated, withETag(netbox, createdETag), `{"id": 4}`),
			want:   Uncertain, wantStatus: 201, fromNetBox: true, wantErr: "gives no ETag",
		},
		{
			name:   "201 with another ETag",
			answer: answer(http.StatusCreated, withETag(netbox, `W/"2026-12-03T10:00:00.000000+00:00"`), created),
			want:   Uncertain, wantStatus: 201, fromNetBox: true, wantErr: "which TrueUp makes of the object's last_updated",
		},
		{
			name:   "201 not an object",
			answer: answer(http.StatusCreated, withETag(netbox, createdETag), `[`+created+`]`),
			want:   Uncertain, wantStatus: 201, fromNetBox: true,
		},
		{
			name:        "201 too large",
			answer:      answer(http.StatusCreated, withETag(netbox, createdETag), created),
			maxResponse: 50,
			want:        Uncertain, wantStatus: 201, fromNetBox: true, wantErr: "over the size limit of 50 bytes",
		},
		{
			name: "an answer cut short",
			answer: func(f *fakeNetBox, w http.ResponseWriter) {
				hijackAndClose(f.t, w, "HTTP/1.1 201 Created\r\nContent-Type: application/json\r\nAPI-Version: 4.7\r\nContent-Length: 500\r\n\r\n{\"id\": 4")
			},
			want: Uncertain, wantStatus: 201, fromNetBox: true,
			wantErr: "NetBox answered 201 Created, but its answer can't be read: POST /api/dcim/manufacturers/: read the answer: unexpected EOF",
		},
		{
			name: "a gateway's answer cut short",
			answer: func(f *fakeNetBox, w http.ResponseWriter) {
				hijackAndClose(f.t, w, "HTTP/1.1 502 Bad Gateway\r\nContent-Type: text/html\r\nContent-Length: 500\r\n\r\n<html>")
			},
			want: Uncertain, wantStatus: 502,
			wantErr: "got 502 Bad Gateway, without NetBox's API-Version, but the answer can't be read: POST /api/dcim/manufacturers/: read the answer: unexpected EOF",
		},
		{
			name: "a refusal cut short",
			answer: func(f *fakeNetBox, w http.ResponseWriter) {
				hijackAndClose(f.t, w, "HTTP/1.1 400 Bad Request\r\nContent-Type: application/json\r\nAPI-Version: 4.7\r\nContent-Length: 500\r\n\r\n{\"name\"")
			},
			want: Refused, wantStatus: 400, fromNetBox: true, wantErr: "NetBox answered 400 Bad Request, but its answer can't be read",
		},
		{
			name: "a connection dropped before any answer",
			answer: func(f *fakeNetBox, w http.ResponseWriter) {
				hijackAndClose(f.t, w, "")
			},
			want: Uncertain, wantErr: "EOF",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := writingFake(t)
			f.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPost {
					return false
				}
				tt.answer(f, w)
				return true
			}
			c := writer(t, f, nil)
			if tt.maxResponse != 0 {
				c.maxResponse = tt.maxResponse
			}
			_, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
			if err == nil {
				t.Fatal("Create succeeded")
			}
			we := asWriteError(t, err, tt.want)
			if we.StatusCode != tt.wantStatus || we.FromNetBox != tt.fromNetBox {
				t.Errorf("status %d, from NetBox %v; want %d, %v", we.StatusCode, we.FromNetBox, tt.wantStatus, tt.fromNetBox)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want one with %q", err, tt.wantErr)
			}
			phrase := map[Outcome]string{
				Refused:   "; NetBox made no change to a new dcim.manufacturer",
				Uncertain: "; NetBox may have made the change to a new dcim.manufacturer, or may still be making it: re-read it rather than write it again",
			}[tt.want]
			if !strings.Contains(err.Error(), phrase) {
				t.Errorf("error = %v, want one with %q", err, phrase)
			}
			if sent := writesSent(f); len(sent) != 1 || len(*c.sleeps) != 0 {
				t.Errorf("sent %d writes and waited %d times, want one write, never retried", len(sent), len(*c.sleeps))
			}
		})
	}
}

// hijackAndClose writes raw to the connection that w answers on, then closes
// it.
func hijackAndClose(t *testing.T, w http.ResponseWriter, raw string) {
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Errorf("hijack: %v", err)
		return
	}
	defer func() { _ = conn.Close() }()
	if raw != "" {
		_, _ = buf.WriteString(raw)
		_ = buf.Flush()
	}
}

// Over HTTP/2, which a proxy in front of NetBox may speak, a write that
// NetBox doesn't answer in time may have been made too: Go's HTTP/2
// transport gets its connection before it sends anything, as HTTP/1's does.
func TestWriteTimeoutOverHTTP2(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.handle = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.ProtoMajor != 2 {
			t.Errorf("%s %s came over %s, want HTTP/2", r.Method, r.URL.Path, r.Proto)
		}
		if r.Method != http.MethodPost {
			return false
		}
		<-r.Context().Done()
		return true
	}
	srv := httptest.NewUnstartedServer(f.srv.Config.Handler)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c := connected(t, f, Options{URL: srv.URL, Writes: true, CACerts: []*x509.Certificate{srv.Certificate()}},
		func(c *Client) { c.timeout = 100 * time.Millisecond })
	_, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
	we := asWriteError(t, err, Uncertain)
	if we.StatusCode != 0 || !strings.Contains(err.Error(), "NetBox didn't answer within 100ms (netbox.timeout)") {
		t.Errorf("error = %v", err)
	}
	if sent := writesSent(f); len(sent) != 1 {
		t.Errorf("sent %d writes, want one", len(sent))
	}
}

// An answer that leaves a write uncertain gives NetBox's request ID, by which
// NetBox's changelog says what the request made. One not of NetBox's shape,
// which could hold anything, is left out.
func TestWriteKeepsNetBoxsRequestID(t *testing.T) {
	t.Parallel()
	const id = "11111111-2222-3333-4444-555555555555"
	for _, tt := range []struct{ header, want string }{
		{header: id, want: id},
		{header: "", want: ""},
		{header: "11111111-2222-3333-4444-55555555555Z", want: ""},
		{header: id + " " + testToken, want: ""},
	} {
		f := writingFake(t)
		f.handle = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPost {
				return false
			}
			w.Header().Set("API-Version", "4.7")
			if tt.header != "" {
				w.Header().Set("X-Request-ID", tt.header)
			}
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}
		c := writer(t, f, nil)
		_, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
		we := asWriteError(t, err, Uncertain)
		printed := strings.HasSuffix(err.Error(), "; NetBox's changelog holds what it made with request ID "+id)
		if we.RequestID != tt.want || printed != (tt.want != "") {
			t.Errorf("X-Request-ID %q: RequestID %q, error %v", tt.header, we.RequestID, err)
		}
	}
}

// A write that NetBox doesn't answer in time may have been made.
func TestWriteTimeout(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.handle = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPatch {
			return false
		}
		<-r.Context().Done()
		return true
	}
	c := writer(t, f, func(c *Client) { c.timeout = 100 * time.Millisecond })
	_, err := c.Update(t.Context(), deviceTypeType, 1, listedETag(t, c.Client, 1), jsonOf(t, map[string]any{"part_number": "x"}), testMessage)
	we := asWriteError(t, err, Uncertain)
	if we.StatusCode != 0 || !strings.Contains(err.Error(), "NetBox didn't answer within 100ms (netbox.timeout)") ||
		!strings.Contains(err.Error(), "NetBox may have made the change to dcim.devicetype #1") {
		t.Errorf("error = %v", err)
	}
	if sent := writesSent(f); len(sent) != 1 || len(*c.sleeps) != 0 {
		t.Errorf("sent %d writes and waited %d times, want one write, never retried", len(sent), len(*c.sleeps))
	}
}

// A write to a NetBox that can't be reached, or whose certificate doesn't
// verify, isn't sent.
func TestWriteNotSentWithoutAConnection(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	f.srv.Close()
	// Without the connection connecting left idle, which the client could
	// write to before it saw it closed: that write would be uncertain.
	c.http.CloseIdleConnections()
	_, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
	wantOutcome(t, err, NotSent)
	if err == nil || !strings.Contains(err.Error(), "connect") || !strings.Contains(err.Error(), "TrueUp didn't send the write of a new dcim.manufacturer") {
		t.Errorf("error = %v", err)
	}

	tf := writingFake(t)
	tf.srv.Close()
	tlsServer := httptest.NewTLSServer(tf.srv.Config.Handler)
	t.Cleanup(tlsServer.Close)
	tc := newTestClient(t, tf, Options{URL: tlsServer.URL, Writes: true}, nil)
	_, err = tc.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
	wantOutcome(t, err, NotSent)
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("error = %v", err)
	}
	if sent := writesSent(tf); len(sent) != 0 {
		t.Errorf("sent %d writes, want none", len(sent))
	}
}

// A write that times out or is cancelled while it connects, here in a TLS
// handshake NetBox never answers, isn't sent.
func TestWriteNotSentWhileConnecting(t *testing.T) {
	t.Parallel()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	var conns []net.Conn
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn) // held open, never answered
			mu.Unlock()
		}
	}()
	f := writingFake(t)
	create := func(ctx context.Context, timeout time.Duration) error {
		c := newTestClient(t, f, Options{URL: "https://" + ln.Addr().String(), Writes: true}, func(c *Client) { c.timeout = timeout })
		_, err := c.Create(ctx, manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
		return err
	}

	err = create(t.Context(), 100*time.Millisecond)
	wantOutcome(t, err, NotSent)
	if !strings.Contains(err.Error(), "within 100ms") {
		t.Errorf("timed out: error = %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	err = create(ctx, time.Minute)
	wantOutcome(t, err, NotSent)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: error = %v", err)
	}
}

// A write whose context ends before it is sent isn't sent; one whose context
// ends while NetBox works on it may have been made.
func TestWriteCancelled(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	c := writer(t, f, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := c.Create(ctx, manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
	wantOutcome(t, err, NotSent)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	f.handle = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost {
			return false
		}
		cancel()
		<-r.Context().Done()
		return true
	}
	_, err = c.Create(ctx, manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
	wantOutcome(t, err, Uncertain)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if sent := writesSent(f); len(sent) != 1 {
		t.Errorf("sent %d writes, want 1", len(sent))
	}
}

// A bulk create's answer must give each object sent, in the order sent.
func TestCreateAllChecksTheAnswer(t *testing.T) {
	t.Parallel()
	obj := func(id int) string {
		return fmt.Sprintf(`{"id": %d, "last_updated": "2026-12-03T10:00:00Z"}`, id)
	}
	tests := []struct {
		name, body, wantErr string
		status              int // 201 if 0
	}{
		{name: "200", body: "[" + obj(1) + "," + obj(2) + "]", wantErr: "NetBox answered 200 OK, not 201 Created", status: http.StatusOK},
		{"too few", "[" + obj(1) + "]", "with 1 objects, not the 2 sent", 0},
		{"too many", "[" + obj(1) + "," + obj(2) + "," + obj(3) + "]", "with 3 objects, not the 2 sent", 0},
		{"out of order", "[" + obj(2) + "," + obj(1) + "]", "#1 after #2", 0},
		{"the same twice", "[" + obj(2) + "," + obj(2) + "]", "#2 after #2", 0},
		{"an object without an id", "[" + obj(1) + `,{"last_updated": "2026-12-03T10:00:00Z"}]`, "for object [1], its answer has no positive id", 0},
		{"an object without times", "[" + obj(1) + `,{"id": 2}]`, "for object [1], its answer gives no ETag", 0},
		{"an object", obj(1), "not with a JSON list", 0},
		{"null", "null", "but with null, not a JSON list", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := writingFake(t)
			f.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPost {
					return false
				}
				f.writeJSON(w, cmp.Or(tt.status, http.StatusCreated), json.RawMessage(tt.body))
				return true
			}
			c := writer(t, f, nil)
			ops := []Create{
				{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage},
				{Fields: jsonOf(t, map[string]any{"name": "Cisco"}), Message: testMessage},
			}
			_, err := c.CreateAll(t.Context(), manufacturerType, ops)
			wantOutcome(t, err, Uncertain)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "NetBox may have made the change to 2 new dcim.manufacturer objects") {
				t.Errorf("error = %v, want one with %q", err, tt.wantErr)
			}
		})
	}
}

// The ID NetBox answers an update for must be the object's.
func TestUpdateChecksTheID(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPatch {
			return false
		}
		w.Header().Set("ETag", `W/"2026-12-03T10:00:00+00:00"`)
		f.writeJSON(w, http.StatusOK, map[string]any{"id": 2, "last_updated": "2026-12-03T10:00:00Z"})
		return true
	}
	c := writer(t, f, nil)
	_, err := c.Update(t.Context(), deviceTypeType, 1, listedETag(t, c.Client, 1), jsonOf(t, map[string]any{"part_number": "x"}), testMessage)
	wantOutcome(t, err, Uncertain)
	if err == nil || !strings.Contains(err.Error(), "NetBox answered for #2, not #1") {
		t.Errorf("error = %v", err)
	}
}

// NetBox's errors for each object are read whatever shape they come in, and
// an index that doesn't name exactly one of the objects sent, once, drops
// them all rather than blame the wrong one.
func TestRefusalsOfAnyShape(t *testing.T) {
	t.Parallel()
	deep := `["deep"]`
	for range 30 {
		deep = `{"a": ` + deep + `}`
	}
	fields := func(n int) string {
		var b strings.Builder
		b.WriteString("{")
		for i := range n {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `"field%03d": ["bad"]`, i)
		}
		b.WriteString("}")
		return b.String()
	}
	bulk := func(entries string) string {
		return `{"detail": "1 of 3 objects could not be created.", "errors": ` + entries + `}`
	}
	tests := []struct {
		name        string
		body        string
		contentType string
		bulk        bool
		wantMessage string
		want        []ObjectError
		// wantUnmatched says the errors are left out, since they can't be
		// matched to the objects sent.
		wantUnmatched bool
	}{
		{
			name: "a bulk create's", bulk: true,
			body:        bulk(`[{"index": 2, "errors": {"slug": ["taken"], "name": ["taken"]}}, {"index": 0, "errors": {"__all__": ["no"]}}]`),
			wantMessage: "1 of 3 objects could not be created.",
			want: []ObjectError{
				{Index: 0, Errors: []FieldError{{Message: "no"}}},
				{Index: 2, Errors: []FieldError{{Field: "name", Message: "taken"}, {Field: "slug", Message: "taken"}}},
			},
		},
		{name: "an index out of range", bulk: true, body: bulk(`[{"index": 3, "errors": {"name": ["x"]}}]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "a negative index", bulk: true, body: bulk(`[{"index": -1, "errors": {"name": ["x"]}}]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "an index twice", bulk: true, body: bulk(`[{"index": 1, "errors": {}}, {"index": 1, "errors": {}}]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "an index as text", bulk: true, body: bulk(`[{"index": "1", "errors": {}}]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "an index with a fraction", bulk: true, body: bulk(`[{"index": 1.5, "errors": {}}]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "a huge index", bulk: true, body: bulk(`[{"index": 1e300, "errors": {}}]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "no index", bulk: true, body: bulk(`[{"errors": {"name": ["x"]}}]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "an entry that isn't an object", bulk: true, body: bulk(`["name"]`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "errors that aren't a list", bulk: true, body: bulk(`{"0": {"name": ["x"]}}`), wantMessage: "1 of 3 objects could not be created.", wantUnmatched: true},
		{name: "no errors", bulk: true, body: bulk(`[]`), wantMessage: "1 of 3 objects could not be created."},
		{name: "errors null", bulk: true, body: bulk(`null`), wantMessage: "1 of 3 objects could not be created."},
		{name: "a bulk create's errors as one object's", bulk: true, body: `{"name": ["x"]}`, wantMessage: `{"name": ["x"]}`},
		{name: "a list for a bulk create", bulk: true, body: `[{"name": ["x"]}, {}]`, wantMessage: `[{"name": ["x"]}, {}]`},
		{
			name: "an index with errors of no shape", bulk: true, body: bulk(`[{"index": 1, "errors": null}]`),
			wantMessage: "1 of 3 objects could not be created.", want: []ObjectError{{Index: 1}},
		},
		{
			name: "nested errors", body: `{"rear_ports": [{}, {"position": ["Ensure this value is less than or equal to 1024."]}], "non_field_errors": ["clash"]}`,
			want: []ObjectError{{Index: 0, Errors: []FieldError{
				{Message: "clash"}, {Field: "rear_ports[1].position", Message: "Ensure this value is less than or equal to 1024."},
			}}},
		},
		{
			name: "errors of a nested object", body: `{"manufacturer": {"name": ["x"]}}`,
			want: []ObjectError{{Index: 0, Errors: []FieldError{{Field: "manufacturer.name", Message: "x"}}}},
		},
		{
			name: "a list of messages", body: `["Invalid data. Expected a dictionary, but got list."]`,
			want: []ObjectError{{Index: 0, Errors: []FieldError{{Message: "Invalid data. Expected a dictionary, but got list."}}}},
		},
		{
			name: "numbers and booleans", body: `{"weight": [12.5, true]}`,
			want: []ObjectError{{Index: 0, Errors: []FieldError{{Field: "weight[0]", Message: "12.5"}, {Field: "weight[1]", Message: "true"}}}},
		},
		{
			name: "too deep", body: deep,
			want: []ObjectError{{Index: 0, Errors: []FieldError{{Field: "a.a.a.a.a.a.a.a.a", Message: "NetBox's errors are nested too deeply to read"}}}},
		},
		{name: "a detail alone", body: `{"detail": "No."}`, wantMessage: "No."},
		{
			name: "a detail and fields", body: `{"detail": "No.", "name": ["x"]}`,
			want: []ObjectError{{Index: 0, Errors: []FieldError{{Field: "detail", Message: "No."}, {Field: "name", Message: "x"}}}},
		},
		{name: "text", body: `"no"`, wantMessage: `"no"`},
		{name: "not JSON", body: `{"name": [`, wantMessage: `{"name": [`},
		{name: "plain text", body: `Nope`, contentType: "text/plain", wantMessage: "Nope"},
		{name: "HTML", body: `<p>Nope</p>`, contentType: "text/html"},
		{name: "an empty object", body: `{}`, wantMessage: "{}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := writingFake(t)
			f.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPost {
					return false
				}
				ct := tt.contentType
				if ct == "" {
					ct = "application/json"
				}
				w.Header().Set("Content-Type", ct)
				w.Header().Set("API-Version", "4.7")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(tt.body))
				return true
			}
			c := writer(t, f, nil)
			op := Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage}
			var err error
			if tt.bulk {
				_, err = c.CreateAll(t.Context(), manufacturerType, []Create{op, op, op})
			} else {
				_, err = c.Create(t.Context(), manufacturerType, op)
			}
			we := asWriteError(t, err, Refused)
			if we.Message != tt.wantMessage {
				t.Errorf("message = %q, want %q", we.Message, tt.wantMessage)
			}
			const note = "; NetBox's errors for each object can't be matched to the objects sent, so they're left out"
			if we.Unmatched != tt.wantUnmatched || strings.HasSuffix(err.Error(), note) != tt.wantUnmatched {
				t.Errorf("unmatched = %t, error %v; want unmatched %t", we.Unmatched, err, tt.wantUnmatched)
			}
			if diff := gocmp.Diff(tt.want, we.Objects); diff != "" {
				t.Errorf("objects (-want +got):\n%s", diff)
			}
		})
	}

	// At most maxFieldErrors are kept of one object, with More saying
	// NetBox gave more, and Error prints a few.
	for _, tt := range []struct {
		n        int
		wantMore bool
		wantEnd  string
	}{
		{n: maxFieldErrors, wantEnd: `; "field000": "bad", "field001": "bad", "field002": "bad", and 17 more`},
		{n: maxFieldErrors + 1, wantMore: true, wantEnd: `; "field000": "bad", "field001": "bad", "field002": "bad", and more than 17 more`},
		{n: 100, wantMore: true, wantEnd: `; "field000": "bad", "field001": "bad", "field002": "bad", and more than 17 more`},
	} {
		f := writingFake(t)
		f.handle = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPost {
				return false
			}
			f.writeJSON(w, http.StatusBadRequest, json.RawMessage(fields(tt.n)))
			return true
		}
		c := writer(t, f, nil)
		_, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
		we := asWriteError(t, err, Refused)
		if len(we.Objects) != 1 || len(we.Objects[0].Errors) != maxFieldErrors || we.Objects[0].More != tt.wantMore {
			t.Errorf("%d errors: kept %+v, want %d errors of one object, More %t", tt.n, we.Objects, maxFieldErrors, tt.wantMore)
		}
		if !strings.HasSuffix(err.Error(), tt.wantEnd) {
			t.Errorf("%d errors: error = %v, want it to end %s", tt.n, err, tt.wantEnd)
		}
	}
}

// A refusal of a large batch is read whole, though it is larger than the
// part of an error page a read keeps.
func TestLargeRefusalsAreRead(t *testing.T) {
	t.Parallel()
	const n = 600
	f := writingFake(t)
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost {
			return false
		}
		var entries []any
		for i := range n {
			entries = append(entries, map[string]any{"index": i, "errors": map[string]any{"name": []string{strings.Repeat("x", 200)}}})
		}
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"detail": fmt.Sprintf("%d of %d objects could not be created.", n, n), "errors": entries})
		return true
	}
	c := writer(t, f, nil)
	ops := make([]Create, n)
	for i := range ops {
		ops[i] = Create{Fields: jsonOf(t, map[string]any{"name": fmt.Sprintf("m%d", i)}), Message: testMessage}
	}
	_, err := c.CreateAll(t.Context(), manufacturerType, ops)
	we := asWriteError(t, err, Refused)
	if len(we.Objects) != n || we.Objects[n-1].Index != n-1 {
		t.Errorf("read errors of %d objects, want %d", len(we.Objects), n)
	}
}

// A refusal over the size limit is a refusal that can't be read, not errors
// cut short.
func TestRefusalsOverTheSizeLimit(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost {
			return false
		}
		f.writeJSON(w, http.StatusBadRequest, map[string]any{"name": []string{strings.Repeat("x", 2048)}})
		return true
	}
	c := connected(t, f, Options{Writes: true, MaxResponseSize: 1024}, nil)
	_, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
	we := asWriteError(t, err, Refused)
	if !errors.Is(err, errTooLarge) || we.Objects != nil || !strings.Contains(err.Error(), "NetBox answered 400 Bad Request, but its answer can't be read") {
		t.Errorf("error = %v, objects %v", err, we.Objects)
	}
}

// Error prints a few objects' errors of a large batch.
func TestWriteErrorPrintsAFewObjects(t *testing.T) {
	t.Parallel()
	we := &WriteError{Outcome: Refused, Method: http.MethodPost, Path: "/api/dcim/manufacturers/", Type: "dcim.manufacturer", Count: 10}
	for i := range 7 {
		we.Objects = append(we.Objects, ObjectError{Index: i, Errors: []FieldError{{Field: "name", Message: "taken"}}})
	}
	// NetBox's entry for an object may hold no errors the client can read.
	we.Objects[2].Errors = nil
	want := `POST /api/dcim/manufacturers/; NetBox made no change to 10 new dcim.manufacturer objects` +
		`; object [0]: "name": "taken"; object [1]: "name": "taken"; object [2]: NetBox gave no reason` +
		`; object [3]: "name": "taken"; object [4]: "name": "taken"; and 2 other objects`
	if we.Error() != want {
		t.Errorf("error =\n%s\nwant\n%s", we, want)
	}
	if errs := we.Unwrap(); len(errs) != 0 {
		t.Errorf("Unwrap = %v, want nothing", errs)
	}
	if got := Outcome(9).String(); got != "outcome 9" {
		t.Errorf("Outcome(9) = %q", got)
	}
}

// What NetBox sends back is redacted of the token, in errors and in logs, and
// a write's body is never logged.
func TestWriteErrorsAreRedacted(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost {
			return false
		}
		w.Header().Set("ETag", `W/"`+testSecret+`"`)
		w.Header().Set("X-Request-ID", testToken)
		f.writeJSON(w, http.StatusBadRequest, map[string]any{
			"detail": "token " + testToken,
			"errors": []any{map[string]any{"index": 0, "errors": map[string]any{testSecret: []string{"bad " + testToken}}}},
		})
		return true
	}
	c := writer(t, f, nil)
	_, err := c.CreateAll(t.Context(), manufacturerType, []Create{{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage}})
	we := asWriteError(t, err, Refused)
	got := fmt.Sprintf("%v %+v %q", err, *we, c.logs.String())
	for _, secret := range []string{testToken, testSecret} {
		if strings.Contains(got, secret) {
			t.Errorf("the token's %q is in the error or logs: %s", secret, got)
		}
	}
	if !strings.Contains(err.Error(), `"[redacted]": "bad [redacted]"`) {
		t.Errorf("error = %v", err)
	}
	for _, private := range []string{"alice", "Netgear"} {
		if strings.Contains(c.logs.String(), private) {
			t.Errorf("the logs hold the body's %q:\n%s", private, c.logs)
		}
	}
	if !strings.Contains(c.logs.String(), `"body_bytes":`) {
		t.Errorf("the logs don't give the body's size:\n%s", c.logs)
	}
}

func TestWriteInABranch(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.plugins = map[string]any{"netbox_branching": "1.2.4"}
	testBranches(f)
	// Plugins' labels need only be Python identifiers, at most 100
	// characters.
	f.branchable = []string{
		"dcim.manufacturer", "dcim.devicetype",
		"MyPlugin.widget", "_private.thing", "plügin.ding", "dcim." + strings.Repeat("é", 100),
	}
	c := connected(t, f, Options{Branching: true, Writes: true}, nil)
	b, err := c.FindBranch(t.Context(), "lab")
	if err != nil {
		t.Fatal(err)
	}
	bc, err := c.InBranch(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Netgear", "Cisco"} {
		if _, err := bc.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": name}), Message: testMessage}); err != nil {
			t.Fatalf("Create in the branch: %v", err)
		}
	}
	if _, err := bc.Update(t.Context(), deviceTypeType, 1, listedETag(t, bc, 1), jsonOf(t, map[string]any{"part_number": "x"}), testMessage); err != nil {
		t.Fatalf("Update in the branch: %v", err)
	}
	for _, ch := range f.written() {
		if ch.branch != "abcd1234" {
			t.Errorf("%s of #%d was in %q, want the branch", ch.action, ch.id, ch.branch)
		}
	}
	// What the branch holds is read once, in main.
	var branchable []request
	for _, r := range f.recorded() {
		if r.path == branchablePath {
			branchable = append(branchable, r)
		}
	}
	if len(branchable) != 1 || branchable[0].hasBranch {
		t.Errorf("read %s %d times, %+v; want once, without the branch", branchablePath, len(branchable), branchable)
	}

	// A type that netbox-branching leaves in main isn't written.
	_, err = bc.Create(t.Context(), ObjectType{Name: "dcim.interfacetemplate", Endpoint: "/api/dcim/interface-templates/"},
		Create{Fields: jsonOf(t, map[string]any{"name": "eth0"}), Message: testMessage})
	we := asWriteError(t, err, NotSent)
	if !errors.Is(err, ErrNotBranched) || we.Branch == nil || we.Branch.SchemaID != "abcd1234" ||
		!strings.Contains(err.Error(), `branch "lab" doesn't hold dcim.interfacetemplate, since netbox-branching's exempt_models leaves it in main`) ||
		!strings.Contains(err.Error(), `TrueUp didn't send the write of a new dcim.interfacetemplate in branch "lab"`) {
		t.Errorf("error = %v", err)
	}
	// The error has a copy of the branch, not the client's own.
	if we.Branch == bc.branch {
		t.Errorf("the error shares the client's branch")
	}
	// Nor is a type whose nested models netbox-branching leaves in main,
	// although it branches the type itself.
	f.mu.Lock()
	f.branchable = append(f.branchable, "dcim.frontporttemplate")
	f.mu.Unlock()
	bc, err = c.InBranch(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	_, err = bc.Create(t.Context(), frontPortsType, Create{Fields: jsonOf(t, map[string]any{"name": "1"}), Message: testMessage})
	wantOutcome(t, err, NotSent)
	if !errors.Is(err, ErrNotBranched) ||
		!strings.Contains(err.Error(), `branch "lab" doesn't hold dcim.porttemplatemapping, which NetBox writes with dcim.frontporttemplate, since netbox-branching's exempt_models leaves it in main`) {
		t.Errorf("error = %v", err)
	}

	// netbox-branching refuses a branch that is gone, before anything is
	// written.
	f.mu.Lock()
	delete(f.branches, "abcd1234")
	f.mu.Unlock()
	_, err = bc.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Juniper"}), Message: testMessage})
	we = asWriteError(t, err, Refused)
	if !errors.Is(err, ErrBranchRefused) || we.StatusCode != http.StatusBadRequest || !strings.Contains(err.Error(), `NetBox made no change to a new dcim.manufacturer in branch "lab"`) {
		t.Errorf("error = %v", err)
	}
	if n := len(f.written()); n != 3 {
		t.Errorf("NetBox made %d changes, want 3", n)
	}
}

// A write waiting for another to read what the branch holds gives up when
// its context ends, and isn't sent.
func TestWriteInABranchWaitsWithItsContext(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.plugins = map[string]any{"netbox_branching": "1.2.4"}
	testBranches(f)
	f.branchable = []string{"dcim.manufacturer"}
	c := connected(t, f, Options{Branching: true, Writes: true}, nil)
	bc, err := c.InBranch(t.Context(), Branch{ID: 1, Name: "lab", SchemaID: "abcd1234", Status: BranchReady})
	if err != nil {
		t.Fatal(err)
	}
	bc.branchable.lock <- struct{}{} // as another write, reading them
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = bc.Create(ctx, manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
	wantOutcome(t, err, NotSent)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	// Once the other is done, the next write reads them itself.
	<-bc.branchable.lock
	if _, err := bc.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage}); err != nil {
		t.Errorf("Create after the read: %v", err)
	}
}

// CheckBranched reads what a branch holds before any write, which then
// sends nothing but itself, and refuses a type, or a nested model, the branch
// doesn't hold. In main it reads nothing.
func TestCheckBranched(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.plugins = map[string]any{"netbox_branching": "1.2.4"}
	testBranches(f)
	f.branchable = []string{"dcim.manufacturer", "dcim.devicetype", "dcim.frontporttemplate"}
	c := connected(t, f, Options{Branching: true, Writes: true}, nil)
	if err := c.CheckBranched(t.Context(), []ObjectType{manufacturerType}); err != nil {
		t.Errorf("CheckBranched in main: %v", err)
	}
	if slices.Contains(f.paths(), branchablePath) {
		t.Errorf("CheckBranched in main read %s", branchablePath)
	}
	bc, err := c.InBranch(t.Context(), Branch{ID: 1, Name: "lab", SchemaID: "abcd1234", Status: BranchReady})
	if err != nil {
		t.Fatal(err)
	}
	if err := bc.CheckBranched(t.Context(), []ObjectType{manufacturerType, deviceTypeType}); err != nil {
		t.Fatalf("CheckBranched: %v", err)
	}
	before := len(f.recorded())
	if _, err := bc.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sent := f.recorded()[before:]; len(sent) != 1 || sent[0].path != "/api/dcim/manufacturers/" {
		t.Errorf("the write after CheckBranched sent %+v, want only itself", sent)
	}
	for _, tt := range []struct {
		t    ObjectType
		want string
	}{
		{ObjectType{Name: "dcim.interfacetemplate", Endpoint: "/api/dcim/interface-templates/"}, `branch "lab" doesn't hold dcim.interfacetemplate, since`},
		{
			ObjectType{Name: "dcim.frontporttemplate", Endpoint: "/api/dcim/front-port-templates/", Nested: []string{"dcim.porttemplatemapping"}},
			`branch "lab" doesn't hold dcim.porttemplatemapping, which NetBox writes with dcim.frontporttemplate`,
		},
	} {
		err := bc.CheckBranched(t.Context(), []ObjectType{manufacturerType, tt.t})
		if !errors.Is(err, ErrNotBranched) || err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("CheckBranched of %s: error = %v, want ErrNotBranched with %q", tt.t.Name, err, tt.want)
		}
	}
	var reads int
	for _, r := range f.recorded() {
		if r.path == branchablePath {
			reads++
		}
	}
	if reads != 1 {
		t.Errorf("read %s %d times, want once", branchablePath, reads)
	}
	// A read that fails is returned.
	f.mu.Lock()
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != branchablePath {
			return false
		}
		f.writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not found."})
		return true
	}
	f.mu.Unlock()
	bc, err = c.InBranch(t.Context(), Branch{ID: 1, Name: "lab", SchemaID: "abcd1234", Status: BranchReady})
	if err != nil {
		t.Fatal(err)
	}
	if err := bc.CheckBranched(t.Context(), []ObjectType{manufacturerType}); err == nil || !strings.Contains(err.Error(), "404 Not Found") {
		t.Errorf("CheckBranched, the read failing: error = %v", err)
	}
}

// A write in a branch checks what it is given before it reads what the
// branch holds, so a bad write sends nothing at all.
func TestWriteInABranchChecksItsArgumentsFirst(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.plugins = map[string]any{"netbox_branching": "1.2.4"}
	testBranches(f)
	f.branchable = []string{"dcim.manufacturer", "dcim.devicetype"}
	c := connected(t, f, Options{Branching: true, Writes: true}, nil)
	bc, err := c.InBranch(t.Context(), Branch{ID: 1, Name: "lab", SchemaID: "abcd1234", Status: BranchReady})
	if err != nil {
		t.Fatal(err)
	}
	notAnObject := json.RawMessage(`[]`)
	for name, write := range map[string]func() error{
		"Create": func() error {
			_, err := bc.Create(t.Context(), manufacturerType, Create{Fields: notAnObject, Message: testMessage})
			return err
		},
		"CreateAll": func() error {
			_, err := bc.CreateAll(t.Context(), manufacturerType, []Create{{Fields: notAnObject, Message: testMessage}})
			return err
		},
		"Update": func() error {
			_, err := bc.Update(t.Context(), deviceTypeType, 1, `W/"2026-12-03T10:00:00+00:00"`, notAnObject, testMessage)
			return err
		},
	} {
		if err := write(); err == nil || !strings.Contains(err.Error(), "the fields to write aren't a JSON object") {
			t.Errorf("%s: error = %v, want one saying the fields aren't a JSON object", name, err)
		}
	}
	for _, r := range f.recorded() {
		if r.path == branchablePath {
			t.Errorf("read %s for writes that were never going to be sent", branchablePath)
		}
	}
}

// What the branch holds must be read, and read right, before a write in it.
func TestWriteInABranchChecksWhatItHolds(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		answer  func(f *fakeNetBox, w http.ResponseWriter)
		wantErr string
	}{
		{"not found", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not found."})
		}, "404 Not Found"},
		{"not a list", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		}, "decode the answer"},
		{"null", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, nil)
		}, "the answer isn't a list of models"},
		{"a model without a name", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, []any{map[string]any{"app_label": "dcim"}})
		}, "without an app_label and model name"},
		{"a model with a dot", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, []any{map[string]any{"app_label": "dcim", "model": "manufacturer.x"}})
		}, "without an app_label and model name"},
		{"an empty label", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, []any{map[string]any{"app_label": "", "model": "manufacturer"}})
		}, "without an app_label and model name"},
		{"labels too long", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, []any{map[string]any{"app_label": "dcim", "model": strings.Repeat("m", 101)}})
		}, "without an app_label and model name"},
		// Names are exact: a plugin's label may be in another case, and isn't
		// TrueUp's.
		{"labels of another case", func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, []any{map[string]any{"app_label": "DCIM", "model": "Manufacturer"}})
		}, `branch "lab" doesn't hold dcim.manufacturer`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := writingFake(t)
			f.plugins = map[string]any{"netbox_branching": "1.2.4"}
			testBranches(f)
			f.handle = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != branchablePath {
					return false
				}
				tt.answer(f, w)
				return true
			}
			c := connected(t, f, Options{Branching: true, Writes: true}, nil)
			bc, err := c.InBranch(t.Context(), Branch{ID: 1, Name: "lab", SchemaID: "abcd1234", Status: BranchReady})
			if err != nil {
				t.Fatal(err)
			}
			_, err = bc.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage})
			wantOutcome(t, err, NotSent)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want one with %q", err, tt.wantErr)
			}
			if sent := writesSent(f); len(sent) != 0 {
				t.Errorf("sent %d writes, want none", len(sent))
			}
		})
	}
}

func TestCanWrite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		answer          func(f *fakeNetBox, w http.ResponseWriter) // nil for the fake's own
		cantAdd         bool
		cantChange      bool
		wantAdd, wantCh bool
		wantErr         string
	}{
		{name: "both", wantAdd: true, wantCh: true},
		{name: "add alone", cantChange: true, wantAdd: true},
		{name: "change alone", cantAdd: true, wantCh: true},
		{name: "neither, as a read-only token", cantAdd: true, cantChange: true},
		{name: "actions null", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, map[string]any{"actions": nil})
		}},
		{name: "PATCH alone", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, map[string]any{"actions": map[string]any{"PATCH": map[string]any{}}})
		}},
		{name: "actions not an object", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusOK, map[string]any{"actions": []string{"POST", "PUT"}})
		}, wantErr: "actions aren't a JSON object"},
		{name: "not JSON", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("API-Version", "4.7")
			_, _ = w.Write([]byte(`{"actions": {"POST": {}}}`))
		}, wantErr: "not JSON"},
		{name: "refused", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			f.writeJSON(w, http.StatusForbidden, map[string]any{"detail": "Authentication credentials were not provided."})
		}, wantErr: "403 Forbidden"},
		// Only an answer that isn't NetBox's says to pass OPTIONS on.
		{name: "a proxy's refusal", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}, wantErr: "405 Method Not Allowed; the answer has no API-Version header, so a proxy or firewall in front of NetBox may have given it; anything in front of NetBox must pass OPTIONS on to it"},
		{name: "a gateway's error, as NetBox restarts", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			w.WriteHeader(http.StatusBadGateway)
		}, wantErr: "502 Bad Gateway"},
		{name: "a proxy's answer", answer: func(f *fakeNetBox, w http.ResponseWriter) {
			w.WriteHeader(http.StatusNoContent)
		}, wantErr: "not JSON: is netbox.url the address of NetBox itself?; anything in front of NetBox must pass OPTIONS on to it"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := writingFake(t)
			f.writable = false // asking writes nothing
			f.cantAdd[manufacturerType.Endpoint] = tt.cantAdd
			f.cantChange[manufacturerType.Endpoint] = tt.cantChange
			if tt.answer != nil {
				f.handle = func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodOptions {
						return false
					}
					tt.answer(f, w)
					return true
				}
			}
			c := connected(t, f, Options{}, nil)
			add, change, err := c.CanWrite(t.Context(), manufacturerType.Endpoint)
			switch {
			case tt.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("CanWrite = %v, %v, %v; want an error with %q", add, change, err, tt.wantErr)
				}
				if err != nil && !strings.Contains(tt.wantErr, "OPTIONS on") && strings.Contains(err.Error(), "OPTIONS on") {
					t.Errorf("CanWrite error = %v, which blames what is in front of NetBox for NetBox's answer", err)
				}
			case err != nil || add != tt.wantAdd || change != tt.wantCh:
				t.Errorf("CanWrite = %v, %v, %v; want %v, %v", add, change, err, tt.wantAdd, tt.wantCh)
			}
			for _, r := range f.recorded() {
				if r.path == manufacturerType.Endpoint && r.method != http.MethodOptions {
					t.Errorf("CanWrite sent %s %s", r.method, r.path)
				}
			}
		})
	}

	// An endpoint is checked as a listing's is, before anything is sent.
	f := newFake(t)
	c := connected(t, f, Options{}, nil)
	before := len(f.recorded())
	if _, _, err := c.CanWrite(t.Context(), "/api/dcim/manufacturers/?x=1"); err == nil ||
		err.Error() != `OPTIONS "/api/dcim/manufacturers/?x=1": an endpoint is an API path such as /api/dcim/manufacturers/` {
		t.Errorf("CanWrite of an endpoint with a query: error = %v", err)
	}
	if sent := len(f.recorded()) - before; sent != 0 {
		t.Errorf("CanWrite of an endpoint with a query sent %d requests", sent)
	}
}

// OPTIONS is a read: it is retried as one.
func TestCanWriteIsRetried(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.writable = false
	var failed bool
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodOptions || failed {
			return false
		}
		failed = true
		f.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"detail": "busy"})
		return true
	}
	c := connected(t, f, Options{Retries: 1}, nil)
	if add, change, err := c.CanWrite(t.Context(), manufacturerType.Endpoint); err != nil || !add || !change {
		t.Errorf("CanWrite = %v, %v, %v", add, change, err)
	}
}

func TestCheckWrite(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	f.writable = false
	f.plugins = map[string]any{"netbox_branching": "1.2.4"}
	testBranches(f)
	f.objects["/api/dcim/interface-templates/"] = []map[string]any{}
	f.objects[frontPortsType.Endpoint] = []map[string]any{}
	f.cantAdd[deviceTypeType.Endpoint] = true
	f.branchable = []string{"dcim.manufacturer", "dcim.devicetype", "dcim.frontporttemplate"}
	interfaces := ObjectType{Name: "dcim.interfacetemplate", Endpoint: "/api/dcim/interface-templates/"}
	types := []ObjectType{manufacturerType, deviceTypeType, interfaces, frontPortsType}
	c := connected(t, f, Options{Branching: true}, nil)

	got, err := c.CheckWrite(t.Context(), types)
	if err != nil {
		t.Fatal(err)
	}
	want := []WriteCheck{
		{Type: manufacturerType, CanAdd: true, CanChange: true},
		{Type: deviceTypeType, CanChange: true},
		{Type: interfaces, CanAdd: true, CanChange: true},
		{Type: frontPortsType, CanAdd: true, CanChange: true},
	}
	if diff := gocmp.Diff(want, got); diff != "" {
		t.Errorf("CheckWrite in main (-want +got):\n%s", diff)
	}
	if slices.Contains(f.paths(), branchablePath) {
		t.Errorf("CheckWrite in main read %s", branchablePath)
	}

	bc, err := c.InBranch(t.Context(), Branch{ID: 1, Name: "lab", SchemaID: "abcd1234", Status: BranchReady})
	if err != nil {
		t.Fatal(err)
	}
	got, err = bc.CheckWrite(t.Context(), types)
	if err != nil {
		t.Fatal(err)
	}
	// The branch holds front port templates, but not their mappings, which
	// NetBox writes with them.
	want[2].Unbranched = []string{"dcim.interfacetemplate"}
	want[3].Unbranched = []string{"dcim.porttemplatemapping"}
	if diff := gocmp.Diff(want, got); diff != "" {
		t.Errorf("CheckWrite in the branch (-want +got):\n%s", diff)
	}
	// Each type is asked about in the branch, and what it holds read once,
	// in main.
	inBranch, branchable := 0, 0
	for _, r := range f.recorded() {
		switch {
		case r.method == http.MethodOptions && r.branch == "abcd1234":
			inBranch++
		case r.path == branchablePath && !r.hasBranch:
			branchable++
		}
	}
	if inBranch != len(types) || branchable != 1 {
		t.Errorf("sent OPTIONS %d times in the branch, and read %s %d times; want %d and 1", inBranch, branchablePath, branchable, len(types))
	}

	// A failure to ask about one type fails the check.
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodOptions || r.URL.Path != interfaces.Endpoint {
			return false
		}
		f.writeJSON(w, http.StatusOK, map[string]any{"actions": "all"})
		return true
	}
	if _, err := c.CheckWrite(t.Context(), types); err == nil || !strings.Contains(err.Error(), interfaces.Endpoint) {
		t.Errorf("CheckWrite with a bad answer = %v", err)
	}
}

// An ETag NetBox gave in a 412 is kept only if it looks like one.
func TestPreconditionFailedETag(t *testing.T) {
	t.Parallel()
	for _, etag := range []string{"", "nonsense", `W/"a,b"`, `W/"` + strings.Repeat("a", 65) + `"`} {
		f := writingFake(t)
		f.handle = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPatch {
				return false
			}
			w.Header().Set("ETag", etag)
			f.writeJSON(w, http.StatusPreconditionFailed, map[string]any{"detail": "Precondition failed."})
			return true
		}
		c := writer(t, f, nil)
		_, err := c.Update(t.Context(), deviceTypeType, 1, listedETag(t, c.Client, 1), jsonOf(t, map[string]any{"part_number": "x"}), testMessage)
		we := asWriteError(t, err, Refused)
		if we.ETag != "" || !errors.Is(err, ErrPreconditionFailed) || strings.Contains(err.Error(), "its ETag is now") {
			t.Errorf("with ETag %q: %v, ETag %q", etag, err, we.ETag)
		}
	}

	// NetBox's 412 whose body breaks off still gives the object's ETag,
	// which came whole, in the headers.
	cutShort := writingFake(t)
	cutShort.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPatch {
			return false
		}
		hijackAndClose(cutShort.t, w, "HTTP/1.1 412 Precondition Failed\r\nContent-Type: application/json\r\nAPI-Version: 4.7\r\n"+
			"ETag: W/\"2026-12-03T11:00:00+00:00\"\r\nContent-Length: 500\r\n\r\n{\"detail\"")
		return true
	}
	cc := writer(t, cutShort, nil)
	_, err := cc.Update(t.Context(), deviceTypeType, 1, listedETag(t, cc.Client, 1), jsonOf(t, map[string]any{"part_number": "x"}), testMessage)
	we := asWriteError(t, err, Refused)
	if !errors.Is(err, ErrPreconditionFailed) || we.ETag != `W/"2026-12-03T11:00:00+00:00"` || !strings.Contains(err.Error(), "its answer can't be read") {
		t.Errorf("a 412 cut short: %v, ETag %q", err, we.ETag)
	}

	// A proxy's 412 isn't NetBox's: the object may or may not have changed.
	f := writingFake(t)
	f.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPatch {
			return false
		}
		w.Header().Set("ETag", `W/"2026-12-03T10:00:00+00:00"`)
		w.WriteHeader(http.StatusPreconditionFailed)
		return true
	}
	c := writer(t, f, nil)
	_, err = c.Update(t.Context(), deviceTypeType, 1, listedETag(t, c.Client, 1), jsonOf(t, map[string]any{"part_number": "x"}), testMessage)
	we = asWriteError(t, err, Uncertain)
	if errors.Is(err, ErrPreconditionFailed) || we.ETag != "" {
		t.Errorf("a proxy's 412: %v, ETag %q; want neither ErrPreconditionFailed nor an ETag", err, we.ETag)
	}
}

// The fake's times, in another zone than UTC, still give ETags that NetBox's
// match, since NetBox makes them in UTC.
func TestETagsInAnotherTimeZone(t *testing.T) {
	t.Parallel()
	f := writingFake(t)
	zone, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skipf("no time zone database: %v", err)
	}
	f.zone = zone
	c := writer(t, f, nil)
	etag := listedETag(t, c.Client, 1)
	if _, err := c.Update(t.Context(), deviceTypeType, 1, etag, jsonOf(t, map[string]any{"part_number": "x"}), testMessage); err != nil {
		t.Errorf("Update with %s: %v", etag, err)
	}
	if _, err := c.Create(t.Context(), manufacturerType, Create{Fields: jsonOf(t, map[string]any{"name": "Netgear"}), Message: testMessage}); err != nil {
		t.Errorf("Create: %v", err)
	}
}

func FuzzRefusal(f *testing.F) {
	f.Add([]byte(`{"detail": "2 of 3 objects could not be created.", "errors": [{"index": 1, "errors": {"name": ["x"]}}]}`), true)
	f.Add([]byte(`{"rear_ports": [{}, {"position": ["x"]}], "__all__": ["y"]}`), false)
	f.Add([]byte(`{"detail": "`+testToken+`"}`), false)
	f.Add([]byte(`[[[[[[[[[[[[["x"]]]]]]]]]]]]]`), false)
	f.Add([]byte(`{"errors": [{"index": 2}, {"index": 0, "errors": [1, null, {"a": "b"}]}]}`), true)
	c, err := newClient(Options{URL: "http://netbox.example.com", Token: testSecretToken()})
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, body []byte, bulk bool) {
		const n = 3
		ans := answer{status: http.StatusBadRequest, header: http.Header{"Content-Type": {"application/json"}}, body: body}
		msg, objects, unmatched := c.objectErrors(ans, bulk, n)
		if unmatched && (!bulk || objects != nil) {
			t.Fatalf("unmatched with bulk %t and objects %+v", bulk, objects)
		}
		texts := []string{msg}
		seen := map[int]bool{}
		for i, o := range objects {
			if o.Index < 0 || o.Index >= n || seen[o.Index] || (i > 0 && o.Index < objects[i-1].Index) {
				t.Fatalf("objects %+v: index %d out of range, repeated or out of order", objects, o.Index)
			}
			if !bulk && o.Index != 0 {
				t.Fatalf("one object's errors at index %d", o.Index)
			}
			seen[o.Index] = true
			if len(o.Errors) > maxFieldErrors {
				t.Fatalf("%d errors kept for one object", len(o.Errors))
			}
			for _, fe := range o.Errors {
				texts = append(texts, fe.Field, fe.Message)
			}
		}
		for _, s := range texts {
			if len(s) > 300+len("…") {
				t.Fatalf("%d bytes kept: %q", len(s), s)
			}
			if strings.Contains(s, testToken) || strings.Contains(s, testSecret) {
				t.Fatalf("the token is in %q", s)
			}
		}
		// Error prints it all without fault.
		we := &WriteError{Outcome: Refused, Method: http.MethodPost, Path: "/", Type: "x", Count: n, Message: msg, Objects: objects}
		_ = we.Error()
	})
}

// testSecretToken is the fake's token, as a secret.
func testSecretToken() config.Secret { return config.NewSecret(testToken) }
