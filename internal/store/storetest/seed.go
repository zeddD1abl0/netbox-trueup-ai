package storetest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// The seed's source, its NetBox and its branch, for tests of what reads a
// store, such as internal/apply's.
const (
	SeedSource   = "lib"
	SeedNetBox   = netboxURL
	SeedBranchID = "lab00001"
)

// SeedBranch is the seed NetBox's branch, which a plan can target.
var SeedBranch = store.Target{NetBoxURL: netboxURL, BranchSchemaID: SeedBranchID, BranchID: 7, BranchName: "lab"}

// SeedLibrary records source lib, fetched at v1 and loaded, with definitions
// of the manufacturers named, derived, and of Dell's device types models,
// each in Dell/<model>.yaml, and returns the load as a plan records it.
func SeedLibrary(t *testing.T, s store.Store, makers, models []string) store.PlanSource {
	t.Helper()
	var defs []store.Definition
	for _, m := range makers {
		d := definition("", m, "v1")
		d.DefinitionKey = SeedManufacturerKey(m)
		defs = append(defs, d)
	}
	for _, m := range models {
		defs = append(defs, definition("Dell/"+m+".yaml", m, "v1"))
	}
	l := loadDefinitions(t, s, SeedSource, "v1", t0, defs...)
	return store.PlanSource{SourceLoad: l.sourceLoad(), Version: l.status.SnapshotVersion}
}

// SeedManufacturerKey is the key of a manufacturer's definition, derived.
func SeedManufacturerKey(name string) store.DefinitionKey {
	raw, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		panic(err)
	}
	return store.DefinitionKey{ObjectType: "dcim.manufacturer", Identity: string(raw)}
}

// SeedFollows is what a link to one of the library's definitions follows:
// Dell device type model's file, or with model "", manufacturer maker,
// derived.
func SeedFollows(maker, model string) store.Follows {
	if model == "" {
		return store.Follows{Source: SeedSource, Identity: SeedManufacturerKey(maker).Identity}
	}
	return store.Follows{Source: SeedSource, Path: "Dell/" + model + ".yaml"}
}

// SeedObject is the identity, as links and plans record it, of Dell device
// type model, or with model "", of manufacturer maker.
func SeedObject(maker, model string) string {
	if model == "" {
		return SeedManufacturerKey(maker).Identity
	}
	return fmt.Sprintf(`{"manufacturer":{"name":"Dell"},"model":%q}`, model)
}

// SeedLinks makes changes to the seed NetBox's links, read with the
// library's load, and returns the changes made.
func SeedLinks(t *testing.T, s store.Store, lib store.PlanSource, changes []store.LinkChange) []store.LinkChange {
	t.Helper()
	run := store.LinkRun{NetBoxURL: netboxURL, Loads: []store.SourceLoad{lib.SourceLoad}}
	made, err := s.ChangeLinks(t.Context(), By, run, func([]store.Link) ([]store.LinkChange, error) { return changes, nil })
	if err != nil {
		t.Fatalf("ChangeLinks: %v", err)
	}
	return made
}

// SeedPlan records a plan of ops, read from the library's load, in
// target's run, with the digest of each file its operations name, and
// returns what was recorded.
func SeedPlan(t *testing.T, s store.Store, target store.Target, lib store.PlanSource, change string, ops []store.PlanOperation) store.PlanRecorded {
	t.Helper()
	p := store.Plan{
		ChangeRef: change, BuiltAt: t0.Add(time.Hour), NetBoxVersion: "4.7.2", Release: "v0.1.0",
		Scope:   json.RawMessage(`{"all":true,"manufacturers":[],"models":[]}`),
		Counts:  json.RawMessage(`{}`),
		Sources: []store.PlanSource{lib}, Operations: ops,
	}
	for _, op := range ops {
		f := store.PlanFile{Source: SeedSource, Path: op.File, Digest: file(op.File, "v1").Digest}
		if op.File != "" && !slices.Contains(p.Files, f) {
			p.Files = append(p.Files, f)
		}
	}
	slices.SortFunc(p.Files, func(a, b store.PlanFile) int { return strings.Compare(a.Path, b.Path) })
	// The report records each link the operations act for, as plan's does.
	type linkJSON struct {
		ID       int64         `json:"id"`
		NetBoxID *int64        `json:"netbox_id"`
		Follows  store.Follows `json:"follows"`
	}
	type objectJSON struct {
		Link linkJSON `json:"link"`
	}
	report := struct {
		Objects []objectJSON `json:"objects"`
	}{Objects: []objectJSON{}}
	all := links(t, s)
	view := store.LinksIn(all, target.BranchSchemaID)
	for _, l := range view {
		if !slices.ContainsFunc(ops, func(op store.PlanOperation) bool { return op.LinkID == l.ID }) {
			continue
		}
		o := objectJSON{Link: linkJSON{ID: l.ID, Follows: l.Follows}}
		if l.NetBoxID != 0 {
			o.Link.NetBoxID = &l.NetBoxID
		}
		report.Objects = append(report.Objects, o)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	p.Report = raw
	return recordPlan(t, s, planRun(target, all, p))
}
