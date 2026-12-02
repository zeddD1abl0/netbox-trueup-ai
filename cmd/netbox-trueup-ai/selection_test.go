package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
)

// TestSuggestedCommandsAreSafeToPaste pastes each command a hint suggests
// into a POSIX shell, as a person would copy it from the line cell prints,
// whether cell quotes the line or not: a name the command holds is one
// argument, as given, and a name that cell's quoting would change, or that
// holds a quote or backslash, isn't written into the command at all, so
// nothing a source names is run.
func TestSuggestedCommandsAreSafeToPaste(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	stub := filepath.Join(dir, "stub")
	//nolint:gosec // G306: the stub must be executable.
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nfor a in \"$@\"; do printf '[%s]' \"$a\"; done\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const zws, nbsp = "\xe2\x80\x8b", "\xc2\xa0"
	for _, tt := range []struct {
		name, model string
		safe        bool
	}{
		{"Dell", "PowerEdge R640", true},
		{"Dell & Co", "R640 $(echo INJECTED) `echo INJECTED`", true},
		{"Dell", "R640'; echo INJECTED; #", false},
		{"Dell", "R" + zws + "640'; echo INJECTED; #", false},
		{"Dell", "R" + zws + "640", false},
		{"Dell", "R" + nbsp + "640", false},
		{"Dell", `R640\'; echo INJECTED; #`, false},
		{"Dell", `R640"; echo INJECTED; #`, false},
		{"De\xffll", "R640", false},
	} {
		identity := map[string]model.Value{
			"manufacturer": model.Reference{Type: "dcim.manufacturer", Key: map[string]model.Value{"name": model.String(tt.name)}},
			"model":        model.String(tt.model),
		}
		sel := selectionFor("dcim.devicetype", identity)
		if !tt.safe {
			if strings.ContainsAny(sel, `'"\`) || strings.Contains(sel, tt.model) {
				t.Errorf("%q: the selection holds the name: %q", tt.model, sel)
			}
			continue
		}
		// As a hint's line prints, alone and beside a name cell must quote.
		for _, before := range []string{"device type", "device type R" + zws + "640"} {
			line := cell(before + "; to stop managing it: netbox-trueup-ai unlink lib " + sel)
			at := strings.Index(line, "netbox-trueup-ai")
			if at < 0 {
				t.Fatalf("no command in %q", line)
			}
			command := strings.TrimSuffix(line[at:], `"`)
			command = strings.Replace(command, "netbox-trueup-ai", stub, 1)
			out, err := exec.CommandContext(t.Context(), sh, "-c", command).CombinedOutput() //nolint:gosec // G204: the test's own command.
			if err != nil {
				t.Fatalf("%q: %v\n%s", command, err, out)
			}
			want := "[unlink][lib][--manufacturer][" + tt.name + "][--model][" + tt.model + "]"
			if diff := cmp.Diff(want, string(out)); diff != "" {
				t.Errorf("pasting %q (-want +got):\n%s", command, diff)
			}
		}
	}
	// A manufacturer alone, likewise.
	if sel := selectionFor("dcim.manufacturer", map[string]model.Value{"name": model.String("O'Brien")}); strings.ContainsAny(sel, `'"\`) {
		t.Errorf("a manufacturer's selection holds its name: %q", sel)
	}
}
