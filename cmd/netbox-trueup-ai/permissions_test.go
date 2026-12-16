package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
)

func TestNetBoxCheckPointsToPermissionsExport(t *testing.T) {
	t.Parallel()
	srv := checkFake{
		version: "4.7.2", authorization: "Bearer " + checkToken,
		cantAdd: []string{"/api/dcim/manufacturers/"}, cantChange: []string{"/api/dcim/manufacturers/"},
	}.serve(t)
	r := runCLI(t, nil, checkEnv(t, srv, checkToken), "netbox", "check")
	if r.code != exitCannotWrite {
		t.Fatalf("exit code = %d, want %d\nstderr: %s", r.code, exitCannotWrite, r.stderr)
	}
	if !strings.Contains(r.stdout, "Run 'netbox-trueup-ai permissions export' for the permissions TrueUp needs.") {
		t.Errorf("netbox check text doesn't point to permissions export:\n%s", r.stdout)
	}
}

func TestPermissionsExportJSON(t *testing.T) {
	t.Parallel()
	r := runCLI(t, nil, nil, "permissions", "export", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if r.stderr != "" {
		t.Errorf("stderr = %q, want empty", r.stderr)
	}
	var got []netbox.ObjectPermission
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("permissions export -o json printed %q: %v", r.stdout, err)
	}
	want := netbox.Permissions(specTypes(), false, false)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("permissions (-want +got):\n%s", diff)
	}
}

func TestPermissionsExportSettings(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		env            []string
		branching      bool
		manageBranches bool
		wantWarning    string
	}{
		{name: "defaults"},
		{name: "branching on", env: []string{"TRUEUP_NETBOX_BRANCHING=true"}, branching: true},
		{
			name:      "branching on, manage branches on",
			env:       []string{"TRUEUP_NETBOX_BRANCHING=true", "TRUEUP_NETBOX_MANAGE_BRANCHES=true"},
			branching: true, manageBranches: true,
		},
		{
			name:      "branching on, protect main off",
			env:       []string{"TRUEUP_NETBOX_BRANCHING=true", "TRUEUP_NETBOX_PROTECT_MAIN=false"},
			branching: true,
		},
		{
			name:        "manage branches on with branching off",
			env:         []string{"TRUEUP_NETBOX_MANAGE_BRANCHES=true"},
			wantWarning: "netbox.manage_branches has no effect while netbox.branching is off",
		},
		{
			name:        "protect main off with branching off",
			env:         []string{"TRUEUP_NETBOX_PROTECT_MAIN=false"},
			wantWarning: "netbox.protect_main has no effect while netbox.branching is off",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := runCLI(t, nil, tt.env, "permissions", "export", "-o", "json")
			if r.code != exitOK {
				t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
			}
			var got []netbox.ObjectPermission
			if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
				t.Fatalf("permissions export -o json printed %q: %v", r.stdout, err)
			}
			want := netbox.Permissions(specTypes(), tt.branching, tt.manageBranches)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("permissions (-want +got):\n%s", diff)
			}
			if tt.wantWarning == "" && r.stderr != "" {
				t.Errorf("stderr = %q, want empty", r.stderr)
			}
			if tt.wantWarning != "" && !strings.Contains(r.stderr, tt.wantWarning) {
				t.Errorf("stderr = %q, want it to contain %q", r.stderr, tt.wantWarning)
			}
		})
	}
}

func TestPermissionsExportText(t *testing.T) {
	t.Parallel()
	env := []string{
		"TRUEUP_NETBOX_BRANCHING=true",
		"TRUEUP_NETBOX_MANAGE_BRANCHES=true",
		"TRUEUP_NETBOX_URL=https://netbox.example.com",
	}
	r := runCLI(t, nil, env, "permissions", "export")
	if r.code != exitOK {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if r.stderr != "" {
		t.Errorf("stderr = %q, want empty", r.stderr)
	}
	for _, want := range []string{
		"NetBox permissions TrueUp's token needs",
		"Settings: netbox.branching=true, netbox.manage_branches=true, netbox.protect_main=true",
		"TrueUp: view", "TrueUp: add", "TrueUp: change", "TrueUp: branch view", "TrueUp: branch add",
		"Actions:      view", "Actions:      add", "Actions:      change",
		"Object types: dcim.manufacturer, dcim.devicetype, dcim.consoleporttemplate",
		"Object types: netbox_branching.branch",
		"Import (NetBox 4.7.2 has no UI bulk import for ObjectPermissions; use the API):",
		"netbox-trueup-ai permissions export -o json > trueup-permissions.json",
		`curl -X POST -H "Authorization: Bearer $NETBOX_TOKEN"`,
		"https://netbox.example.com/api/users/permissions/",
		"The permissions name no users or groups",
		"They have no constraints",
		"Use a write-enabled token",
		"NetBox doesn't enforce unique permission names",
		"No delete, merge, revert, archive, sync, migrate, NetBox Changes bypass, or superuser is granted.",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout doesn't contain %q:\n%s", want, r.stdout)
		}
	}
}

func TestPermissionsExportTextDefaultURL(t *testing.T) {
	t.Parallel()
	r := runCLI(t, nil, nil, "permissions", "export")
	if r.code != exitOK {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	if !strings.Contains(r.stdout, "https://netbox.example.com/api/users/permissions/") {
		t.Errorf("stdout doesn't use the default NetBox URL:\n%s", r.stdout)
	}
}

func TestPermissionsExportUsage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{name: "group prints help", args: []string{"permissions"}, wantCode: exitOK, wantStdout: "netbox-trueup-ai permissions [command]"},
		{
			name: "export takes no arguments", args: []string{"permissions", "export", "extra"}, wantCode: exitUsage,
			wantStderr: `"netbox-trueup-ai permissions export" takes no arguments, but got "extra"`,
		},
		{name: "unknown flag", args: []string{"permissions", "export", "--nope"}, wantCode: exitUsage, wantStderr: "unknown flag: --nope"},
		{
			name: "unknown output format", args: []string{"permissions", "export", "-o", "yaml"}, wantCode: exitUsage,
			wantStderr: `invalid argument "yaml" for "-o, --output" flag: must be text or json`,
		},
		{
			name: "help documents exit codes", args: []string{"help", "permissions", "export"}, wantCode: exitOK,
			wantStdout: "0  The permissions were written to stdout.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := runCLI(t, nil, nil, tt.args...)
			if r.code != tt.wantCode {
				t.Errorf("exit code = %d, want %d\nstderr: %s", r.code, tt.wantCode, r.stderr)
			}
			if !strings.Contains(r.stdout, tt.wantStdout) {
				t.Errorf("stdout = %q, want it to contain %q", r.stdout, tt.wantStdout)
			}
			if !strings.Contains(r.stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", r.stderr, tt.wantStderr)
			}
		})
	}
}

func TestPermissionsExportConfigError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		env        []string
		wantStderr string
	}{
		{name: "invalid setting", env: []string{"TRUEUP_LOG_LEVEL=loud"}, wantStderr: "invalid configuration: log.level"},
		{name: "missing config file", env: []string{"TRUEUP_CONFIG=/nonexistent/config.yaml"}, wantStderr: "read config file"},
		{name: "missing token file", env: []string{"TRUEUP_NETBOX_TOKEN_FILE=/nonexistent/token"}, wantStderr: "read secret file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := runCLI(t, nil, tt.env, "permissions", "export", "-o", "json")
			if r.code != exitConfig {
				t.Errorf("exit code = %d, want %d\nstderr: %s", r.code, exitConfig, r.stderr)
			}
			if !strings.Contains(r.stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", r.stderr, tt.wantStderr)
			}
		})
	}
}

// TestPermissionsExportOffline checks that the command needs neither the
// database nor NetBox: an unreachable database and NetBox, and a data
// directory that doesn't exist, don't stop it.
func TestPermissionsExportOffline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFile(t, dir, "token", checkToken+"\n")
	env := []string{
		"TRUEUP_DATA_DIR=" + dir + "/absent",
		"TRUEUP_DATABASE_URL=postgres://trueup:secret@db.example.com/trueup",
		"TRUEUP_NETBOX_URL=http://127.0.0.1:1",
		"TRUEUP_NETBOX_TOKEN_FILE=" + dir + "/token",
	}
	r := runCLI(t, nil, env, "permissions", "export", "-o", "json")
	if r.code != exitOK {
		t.Fatalf("exit code = %d\nstderr: %s", r.code, r.stderr)
	}
	var got []netbox.ObjectPermission
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("permissions export -o json printed %q: %v", r.stdout, err)
	}
	if len(got) != 3 {
		t.Errorf("permissions = %d, want 3", len(got))
	}
}

// TestPermissionsMatchNetBoxCheckTypes checks that the export grants exactly
// what netbox check checks: view on readTypes, add and change on writeTypes,
// and add on branches when branch management is on.
func TestPermissionsMatchNetBoxCheckTypes(t *testing.T) {
	t.Parallel()
	for _, branching := range []bool{false, true} {
		for _, manage := range []bool{false, true} {
			perms := netbox.Permissions(specTypes(), branching, manage)
			got := map[string]map[string]bool{}
			for _, p := range perms {
				for _, ot := range p.ObjectTypes {
					if got[ot] == nil {
						got[ot] = map[string]bool{}
					}
					for _, a := range p.Actions {
						got[ot][a] = true
					}
				}
			}
			want := map[string]map[string]bool{}
			add := func(ot, action string) {
				if want[ot] == nil {
					want[ot] = map[string]bool{}
				}
				want[ot][action] = true
			}
			for _, ot := range readTypes(branching) {
				add(ot.Name, "view")
			}
			for _, ot := range writeTypes() {
				add(ot.Name, "add")
				add(ot.Name, "change")
			}
			if branching && manage {
				add(netbox.BranchType.Name, "add")
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("branching=%t manage=%t: export (-want +got):\n%s", branching, manage, diff)
			}
		}
	}
}
