package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
)

// checkToken is a fake token that the fake NetBox below accepts.
const checkToken = "nbt_key.check" //nolint:gosec // G101: a fake token for a fake NetBox

// fakeNetBox answers as NetBox 4.7 does the requests `netbox check` makes,
// reporting version. The token may read, add and change every object type.
// As in NetBox, a token it refuses fails every request.
func fakeNetBox(t *testing.T, version, authorization string) *httptest.Server {
	t.Helper()
	return checkFake{version: version, authorization: authorization}.serve(t)
}

// checkFake is a NetBox 4.7 that answers the requests `netbox check` makes,
// and fails the test on any other method than GET and OPTIONS.
type checkFake struct {
	// version is NetBox's release, and authorization the header of the one
	// token it accepts.
	version, authorization string
	// denied are the endpoints the token can't read, and cantAdd and
	// cantChange those whose objects it can't add or change.
	denied, cantAdd, cantChange []string
	// proxyOptions answers OPTIONS as a proxy in front of NetBox can: 204,
	// without NetBox's headers.
	proxyOptions bool
}

func (f checkFake) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodOptions {
			t.Errorf("netbox check sent %s %s", r.Method, r.URL.Path)
		}
		apiVersion := f.version[:strings.LastIndex(f.version, ".")]
		answer := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("API-Version", apiVersion)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		}
		switch {
		case r.Header.Get("Authorization") != f.authorization:
			answer(http.StatusForbidden, map[string]any{"detail": "Invalid v2 token"})
		case r.Method == http.MethodOptions && f.proxyOptions:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodOptions:
			if !strings.HasPrefix(r.URL.Path, "/api/dcim/") {
				t.Errorf("netbox check sent OPTIONS %s", r.URL.Path)
			}
			answer(http.StatusOK, optionsAnswer(r.URL.Path, f.cantAdd, f.cantChange))
		case r.URL.Path == "/api/status/":
			answer(http.StatusOK, map[string]any{"netbox-version": f.version})
		case r.URL.Path == "/api/authentication-check/":
			answer(http.StatusOK, map[string]any{"username": "trueup"})
		case slices.Contains(f.denied, r.URL.Path):
			answer(http.StatusForbidden, map[string]any{"detail": "You do not have permission to perform this action."})
		default:
			answer(http.StatusOK, map[string]any{"count": nil, "next": nil, "previous": nil, "results": []any{}})
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// optionsAnswer is NetBox's answer to OPTIONS on the list endpoint path,
// which needs no permission but an authenticated user's. As in NetBox, its
// actions hold POST only if the token may add the objects, PUT only if it may
// change them, and are left out if it may do neither
// (BulkOperationMetadata.determine_actions in netbox/netbox/api/metadata.py,
// and DRF's SimpleMetadata.determine_metadata). The fields NetBox describes
// under each action are left out.
func optionsAnswer(path string, cantAdd, cantChange []string) map[string]any {
	actions := map[string]any{}
	if !slices.Contains(cantAdd, path) {
		actions[http.MethodPost] = map[string]any{}
	}
	if !slices.Contains(cantChange, path) {
		actions[http.MethodPut] = map[string]any{}
	}
	out := map[string]any{
		"name": "List", "description": "",
		"renders": []string{"application/json", "text/html"},
		"parses":  []string{"application/json", "multipart/form-data"},
	}
	if len(actions) > 0 {
		out["actions"] = actions
	}
	return out
}

// checkEnv points TrueUp at srv with token, given through a token file, and
// without retries, so that failures are quick.
func checkEnv(t *testing.T, srv *httptest.Server, token string) []string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "token", token+"\n")
	return []string{
		"TRUEUP_NETBOX_URL=" + srv.URL,
		"TRUEUP_NETBOX_TOKEN_FILE=" + filepath.Join(dir, "token"),
		"TRUEUP_NETBOX_RETRIES=0",
	}
}

func TestNetBoxCheckText(t *testing.T) {
	t.Parallel()
	srv := fakeNetBox(t, "4.7.2", "Bearer "+checkToken)
	r := runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check")
	if r.code != exitOK || r.stderr != "" {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	want := `NetBox:     ` + srv.URL + `, release 4.7.2 (API 4.7)
Token:      v2, for user trueup

OBJECT TYPE                     ENDPOINT                                  READ  ADD  CHANGE
dcim.manufacturer               /api/dcim/manufacturers/                  yes   yes  yes
dcim.devicetype                 /api/dcim/device-types/                   yes   yes  yes
dcim.consoleporttemplate        /api/dcim/console-port-templates/         yes   yes  yes
dcim.consoleserverporttemplate  /api/dcim/console-server-port-templates/  yes   yes  yes
dcim.powerporttemplate          /api/dcim/power-port-templates/           yes   yes  yes
dcim.poweroutlettemplate        /api/dcim/power-outlet-templates/         yes   yes  yes
dcim.interfacetemplate          /api/dcim/interface-templates/            yes   yes  yes
dcim.rearporttemplate           /api/dcim/rear-port-templates/            yes   yes  yes
dcim.frontporttemplate          /api/dcim/front-port-templates/           yes   yes  yes
dcim.modulebaytemplate          /api/dcim/module-bay-templates/           yes   yes  yes
dcim.devicebaytemplate          /api/dcim/device-bay-templates/           yes   yes  yes

The token can read every object type TrueUp reads, and add and change every one
it writes. Constraints on its permissions aren't checked: where they apply,
TrueUp sees and writes only the objects they allow.
`
	if diff := cmp.Diff(want, r.stdout); diff != "" {
		t.Errorf("netbox check (-want +got):\n%s", diff)
	}
}

func TestNetBoxCheckJSON(t *testing.T) {
	t.Parallel()
	denied := []string{"/api/dcim/device-types/", "/api/dcim/front-port-templates/"}
	cantAdd := []string{"/api/dcim/manufacturers/"}
	cantChange := []string{"/api/dcim/manufacturers/", "/api/dcim/interface-templates/"}
	srv := checkFake{
		version: "4.7.0", authorization: "Bearer " + checkToken,
		denied: denied, cantAdd: cantAdd, cantChange: cantChange,
	}.serve(t)
	r := runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check", "-o", "json")
	// What the token can't read decides the exit code, and comes first,
	// with what it can't write after it, so that one run says all there is
	// to fix.
	if r.code != exitCannotRead {
		t.Errorf("exit code = %d, want %d\nstderr: %s", r.code, exitCannotRead, r.stderr)
	}
	wantErr := "Error: the token can't read 2 of the 11 object types TrueUp reads: grant its user the view permission on dcim.devicetype, dcim.frontporttemplate; " +
		"the token can't add or change some of the 11 object types TrueUp writes: grant its user the add permission on dcim.manufacturer, " +
		"and the change permission on dcim.manufacturer, dcim.interfacetemplate\n"
	if r.stderr != wantErr {
		t.Errorf("stderr = %q, want %q", r.stderr, wantErr)
	}

	var got checkJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("netbox check -o json printed %q: %v", r.stdout, err)
	}
	want := checkJSON{
		URL: srv.URL, NetBoxVersion: "4.7.0", APIVersion: "4.7", User: "trueup", TokenVersion: 2,
		Warnings: []warningJSON{},
	}
	for _, rt := range readTypes(false) {
		add, change := !slices.Contains(cantAdd, rt.Endpoint), !slices.Contains(cantChange, rt.Endpoint)
		want.ObjectTypes = append(want.ObjectTypes, objectTypeJSON{
			ObjectType: rt.Name, Endpoint: rt.Endpoint, Readable: !slices.Contains(denied, rt.Endpoint),
			CanAdd: &add, CanChange: &change,
		})
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("netbox check -o json (-want +got):\n%s", diff)
	}
	// The field names are public interface.
	for _, field := range []string{
		`"url"`, `"netbox_version"`, `"api_version"`, `"user"`, `"token_version"`, `"ok": false`,
		`"readable": false`, `"writable": false`, `"object_types"`, `"object_type"`, `"endpoint"`, `"readable"`,
		`"can_add": false`, `"can_change": true`, `"branched": null`, `"warnings": []`,
	} {
		if !strings.Contains(r.stdout, field) {
			t.Errorf("netbox check -o json has no %s:\n%s", field, r.stdout)
		}
	}
}

// A token that can read everything but can't write all TrueUp writes exits 5,
// naming the permissions to grant, and the result is printed as usual.
func TestNetBoxCheckCantWrite(t *testing.T) {
	t.Parallel()
	var all []string
	for _, wt := range writeTypes() {
		all = append(all, wt.Endpoint)
	}
	tests := []struct {
		name                string
		cantAdd, cantChange []string
		wantErr             string
		wantRow             string
	}{
		{
			name:       "some permissions",
			cantAdd:    []string{"/api/dcim/device-types/", "/api/dcim/interface-templates/"},
			cantChange: []string{"/api/dcim/interface-templates/"},
			wantErr: "Error: the token can't add or change some of the 11 object types TrueUp writes: grant its user " +
				"the add permission on dcim.devicetype, dcim.interfacetemplate, and the change permission on dcim.interfacetemplate\n",
			wantRow: "\ndcim.interfacetemplate          /api/dcim/interface-templates/            yes   no   no\n",
		},
		{
			name:    "change alone",
			cantAdd: []string{"/api/dcim/manufacturers/"},
			wantErr: "Error: the token can't add or change some of the 11 object types TrueUp writes: grant its user " +
				"the add permission on dcim.manufacturer\n",
			wantRow: "\ndcim.manufacturer               /api/dcim/manufacturers/                  yes   no   yes\n",
		},
		{
			name: "add nothing", cantAdd: all,
			wantErr: "Error: the token can't add or change some of the 11 object types TrueUp writes: grant its user " +
				"the add permission on " + strings.Join(names(writeTypes()), ", ") + "\n",
			wantRow: "\ndcim.devicebaytemplate          /api/dcim/device-bay-templates/           yes   no   yes\n",
		},
		{
			// As a token whose write_enabled is off: NetBox lists no
			// actions at all.
			name: "nothing", cantAdd: all, cantChange: all,
			wantErr: "Error: the token can't add or change some of the 11 object types TrueUp writes: grant its user " +
				"the add permission on " + strings.Join(names(writeTypes()), ", ") +
				", and the change permission on " + strings.Join(names(writeTypes()), ", ") +
				". NetBox lets a token whose write_enabled is off add and change nothing, so check that too\n",
			wantRow: "\ndcim.devicebaytemplate          /api/dcim/device-bay-templates/           yes   no   no\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := checkFake{
				version: "4.7.2", authorization: "Bearer " + checkToken,
				cantAdd: tt.cantAdd, cantChange: tt.cantChange,
			}.serve(t)
			r := runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check")
			if r.code != exitCannotWrite || r.stderr != tt.wantErr {
				t.Errorf("exit code %d, stderr %q; want %d and %q", r.code, r.stderr, exitCannotWrite, tt.wantErr)
			}
			if !strings.Contains(r.stdout, tt.wantRow) || strings.Contains(r.stdout, "The token can read every") {
				t.Errorf("netbox check printed:\n%s\nwant the row %q, and no word that all is well", r.stdout, tt.wantRow)
			}

			r = runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check", "-o", "json")
			var got checkJSON
			if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
				t.Fatalf("netbox check -o json printed %q: %v", r.stdout, err)
			}
			if r.code != exitCannotWrite || got.OK || !got.Readable || got.Writable {
				t.Errorf("netbox check -o json: exit code %d, ok %v, readable %v, writable %v; want %d, false, true, false",
					r.code, got.OK, got.Readable, got.Writable, exitCannotWrite)
			}
		})
	}
}

// A proxy that answers OPTIONS itself keeps netbox check from finding out
// what the token can write, which it says.
// When what the token can write can't be found out, as when a proxy answers
// OPTIONS itself, what it can read is printed as usual, with ADD and CHANGE
// unknown, and the check exits with 5, naming the request.
func TestNetBoxCheckOptionsAnsweredByAProxy(t *testing.T) {
	t.Parallel()
	srv := checkFake{version: "4.7.2", authorization: "Bearer " + checkToken, proxyOptions: true}.serve(t)
	r := runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check")
	if r.code != exitCannotWrite ||
		!strings.HasPrefix(r.stderr, "Error: couldn't check what the token can write: OPTIONS /api/dcim/") ||
		!strings.Contains(r.stderr, "anything in front of NetBox must pass OPTIONS on to it") {
		t.Errorf("exit code %d, stderr %q", r.code, r.stderr)
	}
	for _, want := range []string{
		"\ndcim.manufacturer               /api/dcim/manufacturers/                  yes   ?    ?\n",
		"\ndcim.devicebaytemplate          /api/dcim/device-bay-templates/           yes   ?    ?\n",
		"\nWhat the token can add and change couldn't be found out (?): the error says why.\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout:\n%s\nwant it to hold %q", r.stdout, want)
		}
	}
	if strings.Contains(r.stdout, "The token can read every object type") {
		t.Errorf("stdout says the token can do everything:\n%s", r.stdout)
	}

	r = runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check", "-o", "json")
	var got checkJSON
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("netbox check -o json printed %q: %v", r.stdout, err)
	}
	if r.code != exitCannotWrite || got.OK || !got.Readable || got.Writable ||
		got.WriteCheckError == nil || !strings.HasPrefix(*got.WriteCheckError, "OPTIONS /api/dcim/") {
		t.Errorf("exit code %d, ok %v, readable %v, writable %v, write_check_error %v",
			r.code, got.OK, got.Readable, got.Writable, got.WriteCheckError)
	}
	for _, ot := range got.ObjectTypes {
		if ot.CanAdd != nil || ot.CanChange != nil {
			t.Errorf("%s: can_add %v, can_change %v, want null", ot.ObjectType, ot.CanAdd, ot.CanChange)
		}
	}

	// A token that can't read some types too exits with 4, naming both.
	srv = checkFake{
		version: "4.7.2", authorization: "Bearer " + checkToken, proxyOptions: true,
		denied: []string{"/api/dcim/device-types/"},
	}.serve(t)
	r = runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check")
	if r.code != exitCannotRead ||
		!strings.HasPrefix(r.stderr, "Error: the token can't read 1 of the 11 object types TrueUp reads: grant its user the view permission on dcim.devicetype; couldn't check what the token can write: OPTIONS /api/dcim/") {
		t.Errorf("exit code %d, stderr %q", r.code, r.stderr)
	}
}

// A check made with a token that can write everything says no write check
// failed.
func TestNetBoxCheckWriteCheckErrorIsNull(t *testing.T) {
	t.Parallel()
	srv := checkFake{version: "4.7.2", authorization: "Bearer " + checkToken}.serve(t)
	r := runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check", "-o", "json")
	if r.code != exitOK || !strings.Contains(r.stdout, `"write_check_error": null`) {
		t.Errorf("exit code %d, stdout %s", r.code, r.stdout)
	}
}

// names returns the types' names.
func names(types []netbox.ObjectType) []string {
	out := make([]string, 0, len(types))
	for _, t := range types {
		out = append(out, t.Name)
	}
	return out
}

func TestNetBoxCheckWarnsAboutV1Tokens(t *testing.T) {
	t.Parallel()
	const v1 = "v1tokenv1tokenv1tokenv1tokenv1tokenv1tok"
	srv := fakeNetBox(t, "4.7.2", "Token "+v1)
	r := runCLI(t, nil, checkEnv(t, srv, v1), "netbox", "check")
	if r.code != exitOK {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if !strings.Contains(r.stdout, "Token:      v1, for user trueup") || !strings.Contains(r.stdout, "Warnings:\n  netbox.token is a v1 token, which NetBox deprecated in 4.6") {
		t.Errorf("stdout doesn't show the v1 token and its warning:\n%s", r.stdout)
	}
	if !strings.Contains(r.stderr, "level=WARN msg=\"netbox.token is a v1 token") {
		t.Errorf("the warning wasn't logged: %q", r.stderr)
	}
	if strings.Contains(r.stdout+r.stderr, v1) {
		t.Error("the output holds the token")
	}
}

func TestNetBoxCheckFails(t *testing.T) {
	t.Parallel()

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	tests := []struct {
		name       string
		env        func(t *testing.T) []string
		wantCode   int
		wantStderr string // a substring
	}{
		{
			name: "an unsupported release",
			env: func(t *testing.T) []string {
				return checkEnv(t, fakeNetBox(t, "4.6.3", "Bearer "+checkToken), checkToken)
			},
			wantCode:   exitFailure,
			wantStderr: "NetBox 4.6.3 isn't supported: TrueUp works with NetBox 4.7 only\n",
		},
		{
			name: "a refused token",
			env: func(t *testing.T) []string {
				return checkEnv(t, fakeNetBox(t, "4.7.2", "Bearer nbt_other.token"), checkToken)
			},
			wantCode:   exitFailure,
			wantStderr: `NetBox refused the token: GET /api/status/: NetBox answered 403 Forbidden: "Invalid v2 token"`,
		},
		{
			name:       "NetBox can't be reached",
			env:        func(t *testing.T) []string { return checkEnv(t, closed, checkToken) },
			wantCode:   exitFailure,
			wantStderr: "Error: connect to NetBox at " + closed.URL + ": read NetBox's status: GET /api/status/: dial tcp",
		},
		{
			name:     "no settings",
			env:      func(*testing.T) []string { return nil },
			wantCode: exitConfig,
			wantStderr: "Error: netbox.url isn't set: set --netbox-url, TRUEUP_NETBOX_URL or netbox.url in the config file\n" +
				"netbox.token isn't set: set --netbox-token-file, TRUEUP_NETBOX_TOKEN_FILE, or netbox.token_file in the config file\n",
		},
		{
			name:       "an invalid setting",
			env:        func(*testing.T) []string { return []string{"TRUEUP_NETBOX_TIMEOUT=forever"} },
			wantCode:   exitConfig,
			wantStderr: `netbox.timeout (env TRUEUP_NETBOX_TIMEOUT): "forever" is not a duration`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := runCLI(t, nil, tt.env(t), "netbox", "check", "-o", "json")
			if r.code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", r.code, tt.wantCode)
			}
			if r.stdout != "" {
				t.Errorf("stdout = %q, want it empty", r.stdout)
			}
			if !strings.Contains(r.stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", r.stderr, tt.wantStderr)
			}
		})
	}
}

// Text from NetBox in an error can't drive the terminal.
func TestErrorsEscapeControlCharacters(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"plain":                      "plain",
		"two\n  lines":               "two\n  lines",
		"a \x1b[2Jclear":             `a \x1b[2Jclear`,
		"a\rreturn and a \u0085 too": `a\rreturn and a \u0085 too`,
		"user\u202egnp.exe":          `user\u202egnp.exe`,
		"zero\u200bwidth":            `zero\u200bwidth`,
		"8-bit \x9b2J csi":           `8-bit \x9b2J csi`,
		"é then \xff":                `é then \xff`,
	}
	for in, want := range tests {
		if got := escapeControls(in); got != want {
			t.Errorf("escapeControls(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCellQuotes(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"trueup": "trueup", "a\tb": `"a\tb"`, "user\u202egnp": `"user\u202egnp"`, "csi\x9b2J": `"csi\x9b2J"`,
	} {
		if got := cell(in); got != want {
			t.Errorf("cell(%q) = %q, want %q", in, got, want)
		}
	}
}
