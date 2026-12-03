//go:build integration

package netbox

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netboxtest"
)

// writerClient connects to the test NetBox with the superuser's token, and
// writes on.
func writerClient(t *testing.T) *Client {
	t.Helper()
	c, err := Connect(t.Context(), Options{URL: nb.URL, Token: nb.Token, Writes: true, Branching: nb.Profile == netboxtest.Branching})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	return c
}

func fieldsOf(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// changeMessages returns the changelog messages NetBox recorded for the
// object id of type objectType, such as dcim.manufacturer, oldest first.
func changeMessages(t *testing.T, objectType string, id int64) []string {
	t.Helper()
	type objectChange struct {
		ID      int64  `json:"id"`
		Message string `json:"message"`
	}
	var page struct {
		Results []objectChange `json:"results"`
	}
	q := url.Values{"changed_object_type": {objectType}, "changed_object_id": {strconv.FormatInt(id, 10)}, "limit": {"100"}}
	if err := nb.Get(t.Context(), "/api/core/object-changes/", q, &page); err != nil {
		t.Fatalf("read the change log: %v", err)
	}
	slices.SortFunc(page.Results, func(a, b objectChange) int { return cmp.Compare(a.ID, b.ID) })
	var out []string
	for _, r := range page.Results {
		out = append(out, r.Message)
	}
	return out
}

// listedETagOf lists the object id at endpoint through c, as compare reads
// it, and returns the ETag that ETagOf makes of it.
func listedETagOf(t *testing.T, c *Client, endpoint string, id int64) string {
	t.Helper()
	var etag string
	err := c.ListByID(t.Context(), endpoint, []int64{id}, nil, func(raw json.RawMessage) error {
		var err error
		etag, err = ETagOf(raw)
		return err
	})
	if err != nil || etag == "" {
		t.Fatalf("list %s%d/: %q, %v", endpoint, id, etag, err)
	}
	return etag
}

// countNamed returns how many objects at endpoint in main have one of names.
func countNamed(t *testing.T, endpoint string, names ...string) int {
	t.Helper()
	var page struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := nb.Get(t.Context(), endpoint, url.Values{"name": names}, &page); err != nil {
		t.Fatal(err)
	}
	return len(page.Results)
}

var mfrType = ObjectType{Name: "dcim.manufacturer", Endpoint: "/api/dcim/manufacturers/"}

// A create's changelog message is stored as it was sent, all 200 characters
// of it, and its ETag is what a listing gives.
func TestCreateInNetBox(t *testing.T) {
	t.Parallel()
	c := writerClient(t)
	msg := "trueup: " + strings.Repeat("é", MaxChangelogMessage-len("trueup: "))
	if err := CheckChangelogMessage(msg); err != nil {
		t.Fatal(err)
	}
	w, err := c.Create(t.Context(), mfrType, Create{Fields: fieldsOf(t, map[string]any{"name": "Write Test Create", "slug": "write-test-create"}), Message: msg})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if listed := listedETagOf(t, c, mfrType.Endpoint, w.ID); listed != w.ETag {
		t.Errorf("a listing gives ETag %s, the create %s", listed, w.ETag)
	}
	if got := changeMessages(t, mfrType.Name, w.ID); !slices.Equal(got, []string{msg}) {
		t.Errorf("NetBox recorded %q, want %q", got, msg)
	}
}

// A bulk create records each object's own message, and NetBox refuses a batch
// with an error for each object by its index, creating none.
func TestCreateAllInNetBox(t *testing.T) {
	t.Parallel()
	c := writerClient(t)
	var ops []Create
	for i := range 3 {
		name := fmt.Sprintf("Write Test Bulk %d", i)
		ops = append(ops, Create{
			Fields:  fieldsOf(t, map[string]any{"name": name, "slug": fmt.Sprintf("write-test-bulk-%d", i)}),
			Message: fmt.Sprintf("trueup: bulk create, object %d", i),
		})
	}
	all, err := c.CreateAll(t.Context(), mfrType, ops)
	if err != nil {
		t.Fatalf("CreateAll: %v", err)
	}
	for i, w := range all {
		var obj struct{ Name string }
		if err := json.Unmarshal(w.Object, &obj); err != nil || obj.Name != fmt.Sprintf("Write Test Bulk %d", i) {
			t.Errorf("object %d is %s", i, w.Object)
		}
		if got, want := changeMessages(t, mfrType.Name, w.ID), []string{ops[i].Message}; !slices.Equal(got, want) {
			t.Errorf("object %d: NetBox recorded %q, want %q", i, got, want)
		}
		if listed := listedETagOf(t, c, mfrType.Endpoint, w.ID); listed != w.ETag {
			t.Errorf("object %d: a listing gives ETag %s, the create %s", i, listed, w.ETag)
		}
	}

	refused := []Create{
		{Fields: fieldsOf(t, map[string]any{"name": "Write Test Bulk 3", "slug": "write-test-bulk-3"}), Message: "trueup: refused 0"},
		{Fields: fieldsOf(t, map[string]any{"name": "Write Test Bulk 1", "slug": "write-test-bulk-1"}), Message: "trueup: refused 1"},
		{Fields: fieldsOf(t, map[string]any{"name": "Write Test Bulk 4", "slug": "write-test-bulk-4"}), Message: "trueup: refused 2"},
		{Fields: fieldsOf(t, map[string]any{"name": "Write Test Bulk 5", "slug": "not a slug"}), Message: "trueup: refused 3"},
	}
	_, err = c.CreateAll(t.Context(), mfrType, refused)
	we, ok := errors.AsType[*WriteError](err)
	if !ok || we.Outcome != Refused || we.StatusCode != http.StatusBadRequest || !we.FromNetBox {
		t.Fatalf("CreateAll of a batch NetBox refuses: %v", err)
	}
	var indexes []int
	fields := map[int][]string{}
	for _, o := range we.Objects {
		indexes = append(indexes, o.Index)
		for _, fe := range o.Errors {
			fields[o.Index] = append(fields[o.Index], fe.Field)
		}
	}
	if !slices.Equal(indexes, []int{1, 3}) || !slices.Contains(fields[1], "name") || !slices.Contains(fields[3], "slug") {
		t.Errorf("errors for objects %v, fields %v; want 1 for its name and 3 for its slug: %v", indexes, fields, err)
	}
	if we.Message != "2 of 4 objects could not be created." {
		t.Errorf("message = %q", we.Message)
	}
	if n := countNamed(t, mfrType.Endpoint, "Write Test Bulk 3", "Write Test Bulk 4", "Write Test Bulk 5"); n != 0 {
		t.Errorf("NetBox created %d of the refused batch", n)
	}
}

// An update with the ETag NetBox gave succeeds, and one with an ETag from
// before a change is refused with 412 and the object's current ETag.
func TestUpdateInNetBox(t *testing.T) {
	t.Parallel()
	c := writerClient(t)
	ctx := t.Context()
	w, err := c.Create(ctx, mfrType, Create{Fields: fieldsOf(t, map[string]any{"name": "Write Test Update", "slug": "write-test-update"}), Message: "trueup: create"})
	if err != nil {
		t.Fatal(err)
	}
	w2, err := c.Update(ctx, mfrType, w.ID, w.ETag, fieldsOf(t, map[string]any{"description": "first"}), "trueup: update 1")
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if w2.ETag == w.ETag || w2.ID != w.ID {
		t.Errorf("Update = #%d with ETag %s, after #%d with %s", w2.ID, w2.ETag, w.ID, w.ETag)
	}
	if listed := listedETagOf(t, c, mfrType.Endpoint, w.ID); listed != w2.ETag {
		t.Errorf("a listing gives ETag %s, the update %s", listed, w2.ETag)
	}

	_, err = c.Update(ctx, mfrType, w.ID, w.ETag, fieldsOf(t, map[string]any{"description": "second"}), "trueup: update 2")
	we, ok := errors.AsType[*WriteError](err)
	if !ok || we.Outcome != Refused || !errors.Is(err, ErrPreconditionFailed) || we.ETag != w2.ETag {
		t.Fatalf("Update with a stale ETag: %v, want a refusal with ETag %s", err, w2.ETag)
	}
	var obj struct{ Description string }
	if err := nb.Get(ctx, mfrType.Endpoint+strconv.FormatInt(w.ID, 10)+"/", nil, &obj); err != nil || obj.Description != "first" {
		t.Errorf("the manufacturer's description is %q (%v), want the first update's", obj.Description, err)
	}
	if got, want := changeMessages(t, mfrType.Name, w.ID), []string{"trueup: create", "trueup: update 1"}; !slices.Equal(got, want) {
		t.Errorf("NetBox recorded %q, want %q", got, want)
	}
}

// For every type TrueUp writes, the ETag ETagOf makes of a listing is the one
// NetBox gives and checks: a create's answer agrees with it, and an update
// that sends it succeeds. TestListPagesThroughNetBox lists every interface
// template, so this test updates a seeded one rather than make another.
func TestETagsOfEveryTypeInNetBox(t *testing.T) {
	t.Parallel()
	c := writerClient(t)
	ctx := t.Context()
	create := func(ot ObjectType, fields map[string]any) Written {
		t.Helper()
		w, err := c.Create(ctx, ot, Create{Fields: fieldsOf(t, fields), Message: "trueup: ETag test"})
		if err != nil {
			t.Fatalf("Create %s: %v", ot.Name, err)
		}
		return w
	}
	mfr := create(mfrType, map[string]any{"name": "Write Test ETags", "slug": "write-test-etags"})
	// A parent, so that it can have device bays.
	dt := create(ObjectType{Name: "dcim.devicetype", Endpoint: "/api/dcim/device-types/"},
		map[string]any{"manufacturer": mfr.ID, "model": "Write Test ETags", "slug": "write-test-etags", "subdevice_role": "parent"})
	written := map[string]Written{
		"dcim.manufacturer": mfr, "dcim.devicetype": dt,
		"dcim.interfacetemplate": {ID: seeded[deviceTypes[0]][0]},
	}
	extra := map[string]map[string]any{
		"dcim.rearporttemplate":  {"type": "8p8c"},
		"dcim.frontporttemplate": {"type": "8p8c"},
	}
	for _, ot := range specTypes() {
		if _, ok := written[ot.Name]; ok {
			continue
		}
		fields := map[string]any{"device_type": dt.ID, "name": "etag"}
		for k, v := range extra[ot.Name] {
			fields[k] = v
		}
		written[ot.Name] = create(ot, fields)
	}
	for _, ot := range specTypes() {
		w := written[ot.Name]
		listed := listedETagOf(t, c, ot.Endpoint, w.ID)
		if w.ETag != "" && listed != w.ETag {
			t.Errorf("%s: a listing gives ETag %s, the create %s", ot.Name, listed, w.ETag)
		}
		if _, err := c.Update(ctx, ot, w.ID, listed, fieldsOf(t, map[string]any{"description": "ETag test"}), "trueup: ETag test"); err != nil {
			t.Errorf("%s: Update with the listing's ETag: %v", ot.Name, err)
		}
	}
}

// OPTIONS says what a token may add and change: everything for the
// superuser, nothing for a read-only token, and for a write-enabled one, what
// its user's permissions allow.
func TestCheckWriteInNetBox(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	const writerName, writerPassword = "trueup-writer", "Insecure-test-only-writer-1" // a dummy, for a disposable NetBox
	var user struct{ ID int64 }
	if err := nb.Post(ctx, "/api/users/users/", map[string]any{"username": writerName, "password": writerPassword}, &user); err != nil {
		t.Fatal(err)
	}
	for _, perm := range []map[string]any{
		{"name": "add manufacturers", "object_types": []string{"dcim.manufacturer"}, "actions": []string{"add"}, "users": []int64{user.ID}},
		{"name": "change device types", "object_types": []string{"dcim.devicetype"}, "actions": []string{"change"}, "users": []int64{user.ID}},
		{
			"name": "change some interface templates", "object_types": []string{"dcim.interfacetemplate"}, "actions": []string{"change"},
			"constraints": map[string]any{"name": "eth0"}, "users": []int64{user.ID},
		},
	} {
		if err := nb.Post(ctx, "/api/users/permissions/", perm, nil); err != nil {
			t.Fatal(err)
		}
	}
	writeToken, err := nb.UserWriteToken(ctx, writerName, writerPassword)
	if err != nil {
		t.Fatal(err)
	}
	readToken, err := nb.UserToken(ctx, writerName, writerPassword)
	if err != nil {
		t.Fatal(err)
	}

	type rights struct{ add, change []string }
	tests := []struct {
		name  string
		token config.Secret
		want  rights
	}{
		{name: "the superuser", token: nb.Token, want: rights{add: names(specTypes()), change: names(specTypes())}},
		{name: "a read-only token", token: readerToken},
		{name: "a read-only token of a user who may write", token: readToken},
		{
			name: "a user who may write some", token: writeToken,
			// A constraint counts as the permission.
			want: rights{add: []string{"dcim.manufacturer"}, change: []string{"dcim.devicetype", "dcim.interfacetemplate"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			checks, err := connect(t, tt.token, nil).CheckWrite(t.Context(), specTypes())
			if err != nil {
				t.Fatalf("CheckWrite: %v", err)
			}
			var got rights
			for _, c := range checks {
				if c.CanAdd {
					got.add = append(got.add, c.Type.Name)
				}
				if c.CanChange {
					got.change = append(got.change, c.Type.Name)
				}
				if !c.Branched() {
					t.Errorf("%s isn't branched, in main", c.Type.Name)
				}
			}
			if diff := gocmp.Diff(tt.want, got, gocmp.AllowUnexported(rights{})); diff != "" {
				t.Errorf("rights (-want +got):\n%s", diff)
			}
		})
	}
}

// Writes through a client bound to a branch stay in the branch; a stale ETag
// is refused there too; and netbox-branching refuses a branch it hasn't got
// before anything is written.
func TestWriteInABranchInNetBox(t *testing.T) {
	t.Parallel()
	needsBranching(t)
	ctx := t.Context()
	made, err := nb.CreateBranch(ctx, "write-lab", "TrueUp's write tests")
	if err != nil {
		t.Fatal(err)
	}
	c := writerClient(t)
	b, err := c.FindBranch(ctx, "write-lab")
	if err != nil {
		t.Fatal(err)
	}
	bc, err := c.InBranch(ctx, b)
	if err != nil {
		t.Fatal(err)
	}

	// netbox-branching branches every type TrueUp writes.
	checks, err := bc.CheckWrite(ctx, specTypes())
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range checks {
		if !check.Branched() || !check.CanAdd || !check.CanChange {
			t.Errorf("in the branch: %+v", check)
		}
	}

	w, err := bc.Create(ctx, mfrType, Create{Fields: fieldsOf(t, map[string]any{"name": "Write Branch Only", "slug": "write-branch-only"}), Message: "trueup: in a branch"})
	if err != nil {
		t.Fatalf("Create in the branch: %v", err)
	}
	var page struct{ Results []json.RawMessage }
	if err := nb.InBranch(made).Get(ctx, mfrType.Endpoint, url.Values{"name": {"Write Branch Only"}}, &page); err != nil || len(page.Results) != 1 {
		t.Errorf("the branch holds %d manufacturers named so (%v), want 1", len(page.Results), err)
	}
	if n := countNamed(t, mfrType.Endpoint, "Write Branch Only"); n != 0 {
		t.Errorf("main holds %d manufacturers made in the branch", n)
	}
	if listed := listedETagOf(t, bc, mfrType.Endpoint, w.ID); listed != w.ETag {
		t.Errorf("a listing in the branch gives ETag %s, the create %s", listed, w.ETag)
	}

	w2, err := bc.Update(ctx, mfrType, w.ID, w.ETag, fieldsOf(t, map[string]any{"description": "branch"}), "trueup: update in a branch")
	if err != nil {
		t.Fatalf("Update in the branch: %v", err)
	}
	_, err = bc.Update(ctx, mfrType, w.ID, w.ETag, fieldsOf(t, map[string]any{"description": "stale"}), "trueup: stale")
	if we, ok := errors.AsType[*WriteError](err); !ok || we.Outcome != Refused || !errors.Is(err, ErrPreconditionFailed) || we.ETag != w2.ETag || we.Branch == nil || we.Branch.SchemaID != made.SchemaID {
		t.Errorf("a stale update in the branch: %v", err)
	}

	gone, err := c.InBranch(ctx, Branch{ID: 999, Name: "gone", SchemaID: "zzzzzzzz", Status: BranchReady})
	if err != nil {
		t.Fatal(err)
	}
	_, err = gone.Create(ctx, mfrType, Create{Fields: fieldsOf(t, map[string]any{"name": "Write Gone", "slug": "write-gone"}), Message: "trueup: gone"})
	if we, ok := errors.AsType[*WriteError](err); !ok || we.Outcome != Refused || !errors.Is(err, ErrBranchRefused) {
		t.Errorf("a create in a branch NetBox hasn't got: %v, want a refusal", err)
	}
	if n := countNamed(t, mfrType.Endpoint, "Write Gone"); n != 0 {
		t.Errorf("main holds %d manufacturers made in a branch NetBox hasn't got", n)
	}
}
