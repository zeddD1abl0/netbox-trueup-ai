package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/format"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/sync"
)

// Importing, following and unlinking change which NetBox objects TrueUp
// manages, and what each follows
// (docs/adr/0037-link-each-netbox-object-once-for-every-target.md). A link
// serves main and every branch, since an object has one ID in all of them, so
// these commands match against main, and read no branch. Nothing here writes
// to NetBox.

const (
	exitLinksProblems = 4 // import, follow, unlink: nothing recorded, or some names match nothing, or files are invalid
	exitLinksRefused  = 5 // import, follow: some objects were refused
)

func newImportCommand(a *app) *cobra.Command {
	var (
		out      output
		sel      compareSelection
		existing bool
	)
	cmd := &cobra.Command{
		Use:   "import [source...] (--manufacturer NAME | --model MODEL | --existing | --all)",
		Short: "Bring objects under TrueUp's management, linking those NetBox has and requesting the rest",
		Long: `Bring the objects chosen under TrueUp's management. Their definitions, in
every configured source or in those named, are compared with NetBox's main,
as "compare" compares them, and each object is:

  linked     if it is a candidate: TrueUp manages that NetBox object from
             now on, following its definition, and the next plan updates it.
  requested  if it is absent: the next plan creates it, and links it.
  refused    if it is a conflict, with its reasons, or if several sources
             define it: name one source to import it from.

Nothing is written to NetBox: plans do that, once a person approves them.
An object already linked or requested is left as it is, following what it
follows: "netbox-trueup-ai follow" switches it. A request whose object NetBox
has now is linked, when the definition it follows is among those compared.

A link serves NetBox's main and every branch, since an object keeps its ID
in all of them, so import compares with main, also while
netbox.protect_main is on: importing changes what TrueUp manages, not what
NetBox holds.

What to import must be said:

  --manufacturer  that manufacturer, as NetBox would store its name, and its
                  device types; repeat it for more.
  --model         the device types with that model, in every manufacturer,
                  or in those --manufacturer names, which then narrows the
                  device types alone; repeat it for more. Their manufacturers
                  are compared, but not imported: one NetBox has is referred
                  to and left alone, and a plan creates one it hasn't got.
  --existing      every object NetBox has that a source defines: what
                  "compare" compares by default.
  --all           every definition: everything NetBox hasn't got is
                  requested.

Every import, link and request is recorded in the audit log, as the
operating system user running the command.

Exit codes:
  0  Every object chosen was linked or requested, or was already.
  1  The command couldn't run, as for "compare": NetBox can't be reached or
     refuses the token, or the database can't be opened or written.
  2  Nothing to import was given, --all or --existing is given with another
     choice, a name given is white space alone, or isn't a configured source.
  3  The configuration is invalid, no sources are configured, or netbox.url
     or netbox.token isn't set.
  4  Nothing was imported, since a source couldn't be read, or was fetched
     or loaded again while it was compared, or a plan of the NetBox is
     being applied, or its apply was interrupted; or the rest was imported,
     but some files are invalid, or no source defines a name given.
  5  Some objects were refused: conflicts, or defined by several sources.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkImportScope(sel, existing); err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			sources, err := chooseSources(cfg.Settings.Sources, args)
			if err != nil {
				return err
			}
			if err := requireNetBox(cfg.Settings.NetBox); err != nil {
				return err
			}
			result, err := a.runImport(cmd.Context(), cfg, sources, sel)
			return finishLinks(cmd, out, result, withBranchHint(err))
		},
	}
	addOutputFlag(cmd, &out)
	addSelectionFlags(cmd, &sel, "import")
	cmd.Flags().BoolVar(&existing, "existing", false, "import every object NetBox has that a source defines")
	cmd.Flags().BoolVar(&sel.all, "all", false, "import every definition, requesting everything NetBox hasn't got")
	return cmd
}

func newFollowCommand(a *app) *cobra.Command {
	var (
		out  output
		sel  compareSelection
		toNB bool
	)
	cmd := &cobra.Command{
		Use:   "follow (SOURCE | --netbox) (--manufacturer NAME | --model MODEL | --all)",
		Short: "Switch what linked objects follow: another source's definition, or NetBox",
		Long: `Switch what the linked objects, and requests, chosen follow.

With a source, each object chosen follows that source's definition of it
from now on, which must be the same object: its definition is compared with
NetBox's main, as "compare" compares it, and must be a candidate for the
NetBox object the link names, or absent for a request. A file of the same
source works too, as when a file moves upstream. Objects the source defines
that nothing links or requests are left out, and counted, and listed when
named; links of objects the source doesn't define are left as they are. A
conflict, and a link whose definition matches another NetBox object or none,
are refused. A request whose object NetBox has now is switched, and stays a
request, which 'netbox-trueup-ai import SOURCE' then links.

With --netbox, each link chosen follows NetBox from now on, which means
"leave it as it is": plans change none of its fields, and the object stays
managed. A request can't follow NetBox, since a plan would have nothing to
create it from: 'netbox-trueup-ai unlink' withdraws it. Links are chosen by
the object they recorded, without reading NetBox.

  --manufacturer  that manufacturer, as NetBox would store its name, and its
                  device types; repeat it for more.
  --model         the device types with that model, in every manufacturer,
                  or in those --manufacturer names, which then narrows the
                  device types alone; repeat it for more.
  --all           every one.

Nothing is written to NetBox. Each switch is recorded in the audit log.

Exit codes:
  0  Every object chosen follows what was asked, now or already.
  1  The command couldn't run, such as when NetBox can't be reached, or the
     database can't be opened or written.
  2  Neither a source nor --netbox is given, or both, nothing to switch is
     chosen, --all is given with another choice, a name given is white
     space alone, or the source isn't a configured source.
  3  The configuration is invalid, or netbox.url, or with a source
     netbox.token, isn't set, or with a source no sources are configured.
  4  Nothing was switched, since the source couldn't be read, or was fetched
     or loaded again while it was compared, or nothing chosen is linked or
     requested, or a plan of the NetBox is being applied, or its apply was
     interrupted; or the rest was switched, but some names match nothing,
     or some files are invalid.
  5  Some objects were refused.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case toNB && len(args) > 0:
				return usageError{errors.New("follow takes a source or --netbox, not both")}
			case !toNB && len(args) == 0:
				return usageError{errors.New("follow needs a source to follow, or --netbox")}
			}
			if err := checkLinkScope(sel, "follow"); err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			var result linksResult
			if toNB {
				result, err = a.runLinkChange(cmd.Context(), cfg, nil, sel, sync.FollowNetBox)
				return finishLinks(cmd, out, result, err)
			}
			if len(cfg.Settings.Sources) == 0 {
				return configError{errors.New("no sources are configured: add them to the sources list in the config file, or set TRUEUP_SOURCES")}
			}
			sources, err := chooseSources(cfg.Settings.Sources, args)
			if err != nil {
				return err
			}
			if err := requireNetBox(cfg.Settings.NetBox); err != nil {
				return err
			}
			result, err = a.runFollow(cmd.Context(), cfg, sources[0], sel)
			return finishLinks(cmd, out, result, withBranchHint(err))
		},
	}
	addOutputFlag(cmd, &out)
	addSelectionFlags(cmd, &sel, "switch")
	cmd.Flags().BoolVar(&toNB, "netbox", false, `follow NetBox: leave the objects as NetBox has them`)
	cmd.Flags().BoolVar(&sel.all, "all", false, "switch every linked object and request")
	return cmd
}

func newUnlinkCommand(a *app) *cobra.Command {
	var (
		out output
		sel compareSelection
	)
	cmd := &cobra.Command{
		Use:   "unlink [source...] (--manufacturer NAME | --model MODEL | --all)",
		Short: "Stop managing linked objects, and withdraw requests",
		Long: `Stop managing the linked objects chosen, leaving each in NetBox as it is,
and withdraw the requests chosen, so that no plan creates their objects.

Links and requests are chosen by the object they recorded, and, with sources
named, by the source of the definition they follow, configured or not, so
that links whose definition has gone can be unlinked too. NetBox isn't read.

  --manufacturer  that manufacturer, as NetBox would store its name, and its
                  device types; repeat it for more.
  --model         the device types with that model, in every manufacturer,
                  or in those --manufacturer names, which then narrows the
                  device types alone; repeat it for more.
  --all           every one.

Nothing is written to NetBox. Each unlink is recorded in the audit log.

Exit codes:
  0  Everything chosen was unlinked or withdrawn.
  1  The database can't be opened or written.
  2  Nothing to unlink is chosen, --all is given with another choice, or a
     name or source given is white space alone.
  3  The configuration is invalid, or netbox.url isn't set.
  4  Some names given, or sources named, match no link or request; or
     nothing was unlinked, since a plan of the NetBox is being applied, or
     its apply was interrupted.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkLinkScope(sel, "unlink"); err != nil {
				return err
			}
			if err := checkSourceNames(args); err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			result, err := a.runLinkChange(cmd.Context(), cfg, args, sel, sync.Unlink)
			return finishLinks(cmd, out, result, err)
		},
	}
	addOutputFlag(cmd, &out)
	addSelectionFlags(cmd, &sel, "unlink")
	cmd.Flags().BoolVar(&sel.all, "all", false, "unlink every linked object, and withdraw every request")
	return cmd
}

func newLinksCommand(a *app) *cobra.Command {
	var (
		out output
		sel compareSelection
	)
	cmd := &cobra.Command{
		Use:   "links [source...] [--manufacturer NAME] [--model MODEL]",
		Short: "List the NetBox objects TrueUp manages, and the requests to create more",
		Long: `List the NetBox objects TrueUp manages, each with what it follows, and the
requests to create objects NetBox hasn't got, as TrueUp's database records
them, for the NetBox netbox.url names. NetBox isn't read: 'netbox-trueup-ai
compare' says how they stand.

With sources named, it lists those that follow their definitions;
--manufacturer and --model choose as for unlink. Links to another NetBox,
such as one netbox.url named before, are counted.

Exit codes:
  0  The links were listed.
  1  The database can't be opened or read.
  2  A name or source given is white space alone.
  3  The configuration is invalid, or netbox.url isn't set.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := sel.check(dcim.Specs()); err != nil {
				return usageError{err}
			}
			if err := checkSourceNames(args); err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			result, err := a.listLinks(cmd.Context(), cfg, args, sel)
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), result)
			}
			return writeLinksListText(cmd.OutOrStdout(), result)
		},
	}
	addOutputFlag(cmd, &out)
	addSelectionFlags(cmd, &sel, "list")
	return cmd
}

// addSelectionFlags adds --manufacturer and --model, for a command that
// does verb to what they choose.
func addSelectionFlags(cmd *cobra.Command, sel *compareSelection, verb string) {
	cmd.Flags().StringArrayVar(&sel.manufacturers, "manufacturer", nil,
		verb+" this manufacturer, by its name as NetBox would store it, and its device types; repeat it for more")
	cmd.Flags().StringArrayVar(&sel.models, "model", nil,
		verb+" the device types with this model, as NetBox would store it; repeat it for more")
}

// checkImportScope refuses an import that doesn't say what to import, or
// says it twice.
func checkImportScope(sel compareSelection, existing bool) error {
	named := len(sel.manufacturers) > 0 || len(sel.models) > 0
	switch {
	case !named && !sel.all && !existing:
		return usageError{errors.New("import changes what TrueUp manages, so say what to import: --manufacturer, --model, --existing (every object NetBox has), or --all")}
	case existing && (named || sel.all):
		return usageError{errors.New("--existing imports every object NetBox has, so it can't be given with --manufacturer, --model or --all")}
	case sel.all && named:
		return usageError{errors.New("--all imports every definition, so it can't be given with --manufacturer or --model")}
	}
	if err := sel.check(dcim.Specs()); err != nil {
		return usageError{err}
	}
	return nil
}

// checkSourceNames refuses a source named as nothing, which would choose the
// links that follow NetBox, whose source is "".
func checkSourceNames(names []string) error {
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			return usageError{fmt.Errorf("a source needs a name, not %s", strconv.Quote(name))}
		}
	}
	return nil
}

// checkLinkScope refuses a command that doesn't say which links to change.
func checkLinkScope(sel compareSelection, name string) error {
	named := len(sel.manufacturers) > 0 || len(sel.models) > 0
	switch {
	case !named && !sel.all:
		return usageError{fmt.Errorf("say what to %s: --manufacturer, --model, or --all", name)}
	case sel.all && named:
		return usageError{fmt.Errorf("--all chooses every one, so it can't be given with --manufacturer or --model")}
	}
	if err := sel.check(dcim.Specs()); err != nil {
		return usageError{err}
	}
	return nil
}

// linksResult is what import, follow and unlink did, printed as text or
// JSON. Its JSON fields are part of the CLI's public interface (ADR 0018).
type linksResult struct {
	// OK says every source compared was read, and every file in it is valid,
	// and every name given matched something; Recorded that the changes were
	// recorded.
	OK       bool `json:"ok"`
	Recorded bool `json:"recorded"`
	// Scope is what import or follow compared, or null for a command that
	// compared nothing.
	Scope  *compareScope   `json:"scope"`
	NetBox linksNetBoxJSON `json:"netbox"`
	// Sources are those compared, as compare gives them, or empty.
	Sources  []compareSourceJSON `json:"sources"`
	Counts   map[string]int      `json:"counts"`
	Objects  []linkedObjectJSON  `json:"objects"`
	Warnings []warningJSON       `json:"warnings"`

	// refused counts the objects refused, for the exit code, and notLinked
	// those follow left out, since nothing links or requests them; problems
	// says why the result isn't OK.
	refused, notLinked int
	problems           []string
}

type linksNetBoxJSON struct {
	URL string `json:"url"`
	// Version is NetBox's release, or null when it wasn't read.
	Version *string `json:"version"`
}

// linkedObjectJSON is one object a command chose, and what it did with it.
type linkedObjectJSON struct {
	Type     string                 `json:"type"`
	Identity map[string]model.Value `json:"identity"`
	// Outcome, NetBoxID and the fields after them up to DuplicatedIn are
	// the object's comparison's, as compare gives them, or null where the
	// command compared nothing; NetBoxID is then the link's.
	Outcome      *compare.Outcome `json:"outcome"`
	NetBoxID     *int64           `json:"netbox_id"`
	Collisions   json.RawMessage  `json:"collisions"`
	Unresolved   json.RawMessage  `json:"unresolved"`
	DuplicatedIn json.RawMessage  `json:"duplicated_in"`
	Clashes      json.RawMessage  `json:"clashes"`
	// Columns are the object's columns, as compare gives them, without its
	// rows: each definition's, then NetBox's object's, which clashes count
	// by; or empty where the command compared nothing.
	Columns json.RawMessage `json:"columns"`
	Action  sync.Action     `json:"action"`
	// Why is why it was refused, or what else is worth knowing, or null.
	Why *sync.Why `json:"why"`
	// Link is the link's or request's ID, and Follows what it follows,
	// each as the command left it, or null where it has none.
	Link    *int64         `json:"link"`
	Follows *store.Follows `json:"follows"`
	// Reasons say in words why it was refused, or what else is worth
	// knowing.
	Reasons []string `json:"reasons"`

	// name names it in text, and linkNetBoxID is its link's NetBox object,
	// or 0 for a request or none, which text shows rather than the object
	// the comparison matched.
	name         string
	linkNetBoxID int64
}

// runImport compares the sources chosen with NetBox's main, and links or
// requests the objects chosen, as sync.Import decides, against the links as
// they are when the changes are recorded.
func (a *app) runImport(ctx context.Context, cfg *config.Config, sources []config.Source, sel compareSelection) (linksResult, error) {
	return a.compareAndChange(ctx, cfg, sources, sel, "import", sync.Import)
}

// runFollow compares one source's definitions with NetBox's main, and
// switches the links of the objects chosen to follow them, as sync.Follow
// decides.
func (a *app) runFollow(ctx context.Context, cfg *config.Config, source config.Source, sel compareSelection) (linksResult, error) {
	return a.compareAndChange(ctx, cfg, []config.Source{source}, sel, "follow", sync.Follow)
}

// compareAndChange opens the database, finds who acts, connects to NetBox's
// main, compares the sources, and records what decide makes of the objects
// chosen and the links as they are, in one transaction that checks that
// every source compared still has the load read. A source that can't be read
// records nothing, since which definition an object follows depends on every
// source that defines it.
func (a *app) compareAndChange(ctx context.Context, cfg *config.Config, sources []config.Source, sel compareSelection, verb string,
	decide func([]sync.Object, []store.Link) ([]sync.Decision, error),
) (result linksResult, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return linksResult{}, err
	}
	defer func() { err = closeAfterChanges(db, result, err) }()
	// Who acts, before anything is read.
	by, err := a.by(ctx)
	if err != nil {
		return linksResult{}, err
	}
	c, err := connectNetBox(ctx, cfg, a.logger)
	if err != nil {
		return linksResult{}, err
	}
	// What became of the branches TrueUp follows, before links are read
	// (ADR 0042).
	if _, err := a.followBranches(ctx, cfg, db, c, &by); err != nil {
		return linksResult{}, err
	}
	// By identity, as import and follow decide (ADR 0037), not as links
	// claim objects.
	found, err := a.compareObjects(ctx, cfg, db, c, sources, nil, sel, false, nil)
	if err != nil {
		return linksResult{}, err
	}
	scope := found.result.Scope
	info := c.Info()
	result = linksResult{
		OK: found.result.OK, Scope: &scope,
		NetBox:   linksNetBoxJSON{URL: info.URL, Version: &info.Version},
		Sources:  []compareSourceJSON{},
		Counts:   map[string]int{},
		Objects:  []linkedObjectJSON{},
		Warnings: found.result.Warnings,
		problems: found.result.unknown,
	}
	run := store.LinkRun{NetBoxURL: info.URL}
	var unread []string
	follows := make([]store.Follows, len(found.results))
	k := 0
	for _, sc := range found.compared {
		row := *sc.row
		if row.Version == nil {
			unread = append(unread, row.Name)
			result.Sources = append(result.Sources, row)
			continue
		}
		row.Compared = len(sc.whole)
		var counts compareCountsJSON
		for i := range sc.whole {
			r := found.results[k]
			counts.add(r.Outcome, r.InStep())
			key := sc.rows[sc.chosen[i]].DefinitionKey
			follows[k] = store.Follows{Source: row.Name, Path: key.Path}
			if key.Path == "" {
				follows[k].Identity = key.Identity
			}
			k++
		}
		row.InStep, row.Differing, row.Absent, row.Conflicts = counts.InStep, counts.Differing, counts.Absent, counts.Conflicts
		if !row.OK {
			result.OK = false
			for _, p := range problemSummary(row.InvalidFiles, filelessErrors(row.Problems)) {
				result.problems = append(result.problems, "source "+row.Name+": "+p)
			}
		}
		result.Sources = append(result.Sources, row)
		run.Loads = append(run.Loads, store.SourceLoad{Source: row.Name, Loaded: sc.status.Loaded, LoadedAt: sc.status.LoadedAt})
	}
	if k != len(found.results) {
		return linksResult{}, fmt.Errorf("compare with NetBox: %d comparisons of the %d definitions read; please report it", len(found.results), k)
	}
	if len(unread) > 0 {
		result.OK = false
		msg := fmt.Sprintf("nothing was %s, since %s couldn't be read: fetch it with 'netbox-trueup-ai source fetch'", pastTense(verb), sourcesText(unread))
		if len(found.compared) > len(unread) {
			msg += ", or leave it out by naming the sources to " + verb + " from"
		}
		result.problems = append(result.problems, msg)
		return result, nil
	}

	specs := dcim.Specs()
	objects, chosen, err := linkObjects(specs, found.objects, follows, sel)
	if err != nil {
		return linksResult{}, err
	}
	// Each object's comparison is written before anything is recorded, so
	// that nothing fails once it is.
	written := make([]linkedObjectJSON, len(chosen))
	for i, o := range chosen {
		if written[i], err = objectBase(o); err != nil {
			return linksResult{}, err
		}
		// Its rows, most of what it holds, aren't needed after.
		chosen[i].Rows = nil
	}
	found.results, found.objects = nil, nil
	var decisions []sync.Decision
	made, err := db.ChangeLinks(ctx, by, run, func(links []store.Link) ([]store.LinkChange, error) {
		var err error
		// As main, which import and follow compare with, sees them.
		if decisions, err = decide(objects, store.LinksIn(links, "")); err != nil {
			return nil, fmt.Errorf("%s: %w; please report it", verb, err)
		}
		return asRecorded(sync.Changes(decisions), links), nil
	})
	if errors.Is(err, store.ErrApplying) {
		return linksResult{}, applyingError("nothing was "+pastTense(verb), err)
	}
	if errors.Is(err, store.ErrSnapshotChanged) {
		result.OK = false
		// No quote before the error, which can hold JSON (CodeQL's
		// go/unsafe-quoting).
		msg := fmt.Sprintf("nothing was %s: %v; %s again, or if a source was fetched meanwhile, run 'netbox-trueup-ai source fetch' first", pastTense(verb), err, verb)
		result.problems = append(result.problems, msg)
		result.Warnings = append(result.Warnings, warningJSON{Message: msg})
		return result, nil
	}
	if err != nil {
		return linksResult{}, err
	}
	result.Recorded = true
	// Should what was made not match what was decided, the changes are
	// recorded all the same: they are listed, as decided, with the error.
	madeErr := fillMade(decisions, made)
	for i, d := range decisions {
		// follow leaves out what nothing links or requests, which can be
		// most of a source: they are counted, and listed only when they
		// were named.
		if d.Action == sync.ActionNotLinked {
			result.notLinked++
			if scope != scopeSelection {
				continue
			}
		}
		out := written[i]
		out.Reasons = reasonsText(out.Type, out.Identity, d, &chosen[i])
		fillDecision(&out, d)
		result.add(out, d)
	}
	if result.notLinked > 0 {
		result.Counts[string(sync.ActionNotLinked)] = result.notLinked
	}
	if madeErr != nil {
		return result, madeErr
	}
	if result.notLinked > 0 && result.notLinked == len(decisions) {
		msg := "nothing chosen is linked or requested: 'netbox-trueup-ai import' imports it first"
		a.logger.Warn("nothing chosen is linked or requested", "warning", msg)
		result.OK = false
		result.problems = append(result.problems, msg)
		result.Warnings = append(result.Warnings, warningJSON{Message: msg})
	}
	return result, nil
}

// fillMade gives each decision's link the ID and times its change made,
// which ChangeLinks returns in the changes' order.
func fillMade(decisions []sync.Decision, made []store.LinkChange) error {
	k := 0
	for i := range decisions {
		c := decisions[i].Change
		if c == nil {
			continue
		}
		if k >= len(made) || made[k].Name != c.Name || made[k].Remove != c.Remove {
			return fmt.Errorf("the changes were recorded, but %d were made for the %d decided; please report it", len(made), len(sync.Changes(decisions)))
		}
		decisions[i].Link = made[k].Link
		k++
	}
	if k != len(made) {
		return fmt.Errorf("the changes were recorded, but %d were made for the %d decided; please report it", len(made), k)
	}
	return nil
}

// closeAfterChanges closes the database, and says, if that fails once
// changes are recorded, that they were.
func closeAfterChanges(db store.Store, result linksResult, err error) error {
	closeErr := db.Close()
	switch {
	case closeErr == nil:
		return err
	case result.Recorded:
		return errors.Join(err, fmt.Errorf("the changes were recorded, but closing the database failed: %w", closeErr))
	}
	return errors.Join(err, closeErr)
}

// linkObjects returns the objects compared that a command chooses, as
// sync's objects, with each compared object, in the same order: every one,
// but for manufacturers that a selection pulled in only for its device
// types, which aren't imported. follows gives what each definition
// compared, in the results' order, would be followed by.
func linkObjects(specs []*model.Spec, objects []compare.Object, follows []store.Follows, sel compareSelection) ([]sync.Object, []compare.Object, error) {
	name, err := normalizer(specs, "dcim.manufacturer", "name")
	if err != nil {
		return nil, nil, err
	}
	named := map[string]bool{}
	for _, m := range sel.manufacturers {
		named[name(m)] = true
	}
	var out []sync.Object
	var chosen []compare.Object
	for _, o := range objects {
		// With --model, --manufacturer narrows the device types alone.
		if sel.scope() == scopeSelection && o.Type == "dcim.manufacturer" && (len(sel.models) > 0 || !named[text(o.Identity["name"])]) {
			continue
		}
		identity, err := json.Marshal(o.Identity)
		if err != nil {
			return nil, nil, fmt.Errorf("write the identity of %s: %w", objectName(o.Type, o.Identity), err)
		}
		so := sync.Object{
			Type: o.Type, Object: string(identity), Name: auditName(o.Type, o.Identity),
			Outcome: o.Outcome, NetBoxID: o.NetBoxID,
		}
		for _, i := range o.Results {
			if i < 0 || i >= len(follows) {
				return nil, nil, fmt.Errorf("compare with NetBox: %s refers to comparison %d of %d; please report it", objectName(o.Type, o.Identity), i, len(follows))
			}
			so.Definitions = append(so.Definitions, follows[i])
		}
		out = append(out, so)
		chosen = append(chosen, o)
	}
	return out, chosen, nil
}

// auditName names an object for the audit log, such as Dell / PowerEdge
// R640 for a device type, or Dell for a manufacturer.
func auditName(typ string, identity map[string]model.Value) string {
	manufacturer, modelName := identityCells(typ, identity)
	if typ == "dcim.manufacturer" {
		return manufacturer
	}
	return manufacturer + " / " + modelName
}

// objectBase is an object compared, as a command's result gives it before
// what the command did with it.
func objectBase(o compare.Object) (linkedObjectJSON, error) {
	head := o
	// Its rows are left out; its columns stay, which its clashes count by.
	head.Rows = nil
	raw, err := json.Marshal(head)
	if err != nil {
		return linkedObjectJSON{}, fmt.Errorf("write the comparison of %s: %w", objectName(o.Type, o.Identity), err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return linkedObjectJSON{}, fmt.Errorf("read the comparison of %s back: %w", objectName(o.Type, o.Identity), err)
	}
	outcome := o.Outcome
	out := linkedObjectJSON{
		Type: o.Type, Identity: o.Identity, Outcome: &outcome, NetBoxID: optionalID(o.NetBoxID),
		Collisions: fields["collisions"], Unresolved: fields["unresolved"], DuplicatedIn: fields["duplicated_in"], Clashes: fields["clashes"],
		Columns: fields["columns"],
		name:    objectName(o.Type, o.Identity),
	}
	return out, nil
}

// linkResult is a link a command chose without comparing anything, and what
// it did with it.
func linkResult(l sync.Linked, identity map[string]model.Value, d sync.Decision) linkedObjectJSON {
	empty := json.RawMessage("[]")
	out := linkedObjectJSON{
		Type: l.Link.ObjectType, Identity: identity, NetBoxID: optionalID(l.Link.NetBoxID),
		Collisions: empty, Unresolved: empty, DuplicatedIn: empty, Clashes: empty, Columns: empty,
		name: objectName(l.Link.ObjectType, identity),
	}
	out.Reasons = reasonsText(l.Link.ObjectType, identity, d, nil)
	fillDecision(&out, d)
	return out
}

func fillDecision(out *linkedObjectJSON, d sync.Decision) {
	out.Action = d.Action
	out.linkNetBoxID = d.Link.NetBoxID
	if d.Why != "" {
		why := d.Why
		out.Why = &why
	}
	if d.Link.ID != 0 || d.Change != nil {
		follows := d.Link.Follows
		out.Follows = &follows
		if d.Link.ID != 0 {
			id := d.Link.ID
			out.Link = &id
		}
	}
	if out.Reasons == nil {
		out.Reasons = []string{}
	}
}

func optionalID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

// chosen counts the objects chosen: those listed, and those follow left out
// without listing them.
func (r linksResult) chosen() int {
	n := len(r.Objects) + r.notLinked
	for _, o := range r.Objects {
		if o.Action == sync.ActionNotLinked {
			n--
		}
	}
	return n
}

// add adds an object to the result, counting its action.
func (r *linksResult) add(o linkedObjectJSON, d sync.Decision) {
	if r.Counts == nil {
		r.Counts = map[string]int{}
	}
	// What follow leaves out is counted whether it is listed or not.
	if d.Action != sync.ActionNotLinked {
		r.Counts[string(d.Action)]++
	}
	if d.Action == sync.ActionRefused {
		r.refused++
	}
	r.Objects = append(r.Objects, o)
}

// reasonsText says in words why an object was refused, or what else is
// worth knowing of one left as it was. o is its comparison, or nil.
func reasonsText(typ string, identity map[string]model.Value, d sync.Decision, o *compare.Object) []string {
	if d.Action == sync.ActionNotLinked {
		return []string{"nothing links or requests it, so follow left it out; to import it: netbox-trueup-ai import " + selectionFor(typ, identity)}
	}
	switch d.Why {
	case sync.WhyConflict:
		if o != nil && o.Outcome == compare.Conflict {
			return conflictText(*o)
		}
		return []string{"its definition isn't the only one of it in the source"}
	case sync.WhySeveralSources:
		if len(d.Sources) < 2 {
			return []string{fmt.Sprintf("%s defines it more than once", sourcesText(d.Sources))}
		}
		return []string{fmt.Sprintf("defined by %s; to import it from one: netbox-trueup-ai import %s %s",
			format.List(d.Sources), d.Sources[0], selectionFor(typ, identity))}
	case sync.WhyFollowsOther:
		already := "linked already, following"
		if d.Link.Requested() {
			already = "requested already, following"
		}
		return []string{fmt.Sprintf("%s %s; to switch it: netbox-trueup-ai follow SOURCE %s",
			already, followsText(d.Link.Follows), selectionFor(typ, identity))}
	case sync.WhyLinkedElsewhere:
		now := "nothing in NetBox"
		if o != nil && o.NetBoxID != 0 {
			now = fmt.Sprintf("NetBox's #%d", o.NetBoxID)
		}
		return []string{fmt.Sprintf("linked already, to NetBox's #%d, following %s, though this definition matches %s now", d.Link.NetBoxID, followsText(d.Link.Follows), now)}
	case sync.WhyTwoLinks:
		var links []string
		for _, l := range d.Others {
			links = append(links, linkText(l))
		}
		return []string{fmt.Sprintf("%d links claim it, %s: unlink all but one", len(links), format.List(links))}
	case sync.WhyNotMatched:
		now := "matches nothing in NetBox"
		if o != nil && o.NetBoxID != 0 {
			now = fmt.Sprintf("matches NetBox's #%d", o.NetBoxID)
		}
		return []string{fmt.Sprintf("it is linked to NetBox's #%d, but this definition %s", d.Link.NetBoxID, now)}
	case sync.WhyInBranch:
		return []string{fmt.Sprintf("linked in branch %s, which alone holds its object, so main sees it requested: once the branch is merged, the link serves main too, and if it is deleted unmerged, or its run abandoned, the request comes back", d.Link.BranchSchemaID)}
	case sync.WhyInNetBox:
		id := int64(0)
		if o != nil {
			id = o.NetBoxID
		}
		return []string{fmt.Sprintf("it is still requested, and NetBox has it now, as #%d; to link it: netbox-trueup-ai import %s %s", id, d.Link.Follows.Source, selectionFor(typ, identity))}
	case sync.WhyDefinitionFollowed, sync.WhyDefinitionMoving:
		other := "another link"
		if len(d.Others) > 0 {
			other = linkText(d.Others[0])
		}
		if d.Why == sync.WhyDefinitionMoving {
			return []string{fmt.Sprintf("its definition is followed by %s, which this follow switches away: follow again to switch this one", other)}
		}
		return []string{fmt.Sprintf("its definition is followed by %s, which stays: switch or unlink that one first", other)}
	case sync.WhyRequestNotNetBox:
		return []string{"a request can't follow NetBox, which has nothing to create it from; to withdraw it: netbox-trueup-ai unlink " + selectionFor(typ, identity)}
	}
	return nil
}

// selectionFor writes the flags that choose an object, such as
// --manufacturer 'Dell' --model 'PowerEdge R640', each name quoted for a
// shell, since a source can give it any text. The line it goes into is
// printed through cell, which quotes a whole line holding a control
// character, as Go does, doubling each backslash: so it writes a name only
// where that quoting would leave it as it is, holding no quote or backslash
// and nothing Go escapes, and otherwise the flags alone, saying why, so that
// a command a person pastes never runs what a name holds.
func selectionFor(typ string, identity map[string]model.Value) string {
	manufacturer, modelName := identityCells(typ, identity)
	if typ == "dcim.manufacturer" {
		if !commandSafe(manufacturer) {
			return "--manufacturer NAME, with its name, which TrueUp does not write into a command, since it holds a quote, a backslash or a character a terminal cannot show"
		}
		return "--manufacturer " + shellQuote(manufacturer)
	}
	if !commandSafe(manufacturer) || !commandSafe(modelName) {
		return "--manufacturer NAME --model MODEL, with its names, which TrueUp does not write into a command, since they hold a quote, a backslash or a character a terminal cannot show"
	}
	return "--manufacturer " + shellQuote(manufacturer) + " --model " + shellQuote(modelName)
}

// commandSafe reports whether a name can go into a command printed for a
// person to paste: text that Go's quoting, which cell applies to a line,
// leaves as it is, and that holds no quote or backslash, which a shell
// would read otherwise once that quoting doubled a backslash before it.
func commandSafe(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !strconv.IsPrint(r) || r == '\'' || r == '"' || r == '\\' {
			return false
		}
	}
	return true
}

// shellQuote quotes s for a POSIX shell, in which nothing between single
// quotes is special: a single quote in s ends the quoting, is written
// escaped with a backslash, and starts it again.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// followsText says what a link follows, such as devicetype-library
// (device-types/Dell/PowerEdge-R640.yaml), or NetBox.
func followsText(f store.Follows) string {
	switch {
	case f.NetBox():
		return "NetBox"
	case f.Path == "":
		return f.Source + " (derived)"
	}
	return f.Source + " (" + f.Path + ")"
}

// linkText names a link, such as link #4, to NetBox's #3, following
// devicetype-library (device-types/Dell/PowerEdge-R640.yaml).
func linkText(l store.Link) string {
	to := "a request"
	if !l.Requested() {
		to = fmt.Sprintf("to NetBox's #%d", l.NetBoxID)
	}
	return fmt.Sprintf("link #%d, %s, following %s", l.ID, to, followsText(l.Follows))
}

func sourcesText(names []string) string {
	if len(names) == 1 {
		return "source " + names[0]
	}
	return "sources " + format.List(names)
}

func pastTense(verb string) string {
	switch verb {
	case "import":
		return "imported"
	case "follow":
		return "switched"
	}
	return verb + "ed"
}

// runLinkChange opens the database, finds who acts, and records what decide
// makes of the links chosen, as they are when the changes are recorded,
// without reading NetBox: unlink, and follow --netbox.
func (a *app) runLinkChange(ctx context.Context, cfg *config.Config, sources []string, sel compareSelection,
	decide func([]sync.Linked) []sync.Decision,
) (result linksResult, err error) {
	url, err := netboxURL(cfg)
	if err != nil {
		return linksResult{}, err
	}
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return linksResult{}, err
	}
	defer func() { err = closeAfterChanges(db, result, err) }()
	by, err := a.by(ctx)
	if err != nil {
		return linksResult{}, err
	}
	specs := dcim.Specs()
	var (
		decisions []sync.Decision
		chosen    []chosenLink
		unknown   []string
	)
	made, err := db.ChangeLinks(ctx, by, store.LinkRun{NetBoxURL: url}, func(links []store.Link) ([]store.LinkChange, error) {
		var err error
		if chosen, unknown, err = chooseLinks(specs, links, sources, sel); err != nil {
			return nil, err
		}
		linked := make([]sync.Linked, len(chosen))
		for i, c := range chosen {
			linked[i] = c.Linked
		}
		decisions = decide(linked)
		return sync.Changes(decisions), nil
	})
	if errors.Is(err, store.ErrApplying) {
		return linksResult{}, applyingError("nothing was recorded", err)
	}
	if err != nil {
		return linksResult{}, err
	}
	result = linksResult{
		OK: len(unknown) == 0, Recorded: true, NetBox: linksNetBoxJSON{URL: url}, Counts: map[string]int{},
		Sources: []compareSourceJSON{}, Objects: []linkedObjectJSON{}, Warnings: []warningJSON{}, problems: unknown,
	}
	for _, u := range unknown {
		a.logger.Warn("a name or source given chooses no link or request", "warning", u)
		result.Warnings = append(result.Warnings, warningJSON{Message: u})
	}
	madeErr := fillMade(decisions, made)
	for i, d := range decisions {
		result.add(linkResult(chosen[i].Linked, chosen[i].identity, d), d)
	}
	return result, madeErr
}

// netboxURL returns the URL links are recorded by for the NetBox netbox.url
// names, as a client gives it.
func netboxURL(cfg *config.Config) (string, error) {
	if cfg.Settings.NetBox.URL == "" {
		return "", configError{errors.New("netbox.url isn't set: set it in the config file, TRUEUP_NETBOX_URL or --netbox-url")}
	}
	url, err := netbox.URLOf(cfg.Settings.NetBox.URL)
	if err != nil {
		return "", configError{err}
	}
	return url, nil
}

// chosenLink is a link chosen, with its object's identity.
type chosenLink struct {
	sync.Linked
	identity map[string]model.Value
}

// chooseLinks returns the links that sources and a selection choose, by the
// object each recorded and the source of the definition it follows, in
// their order: every one for --all, or with no selection; and says which
// names given, and sources named, choose none.
func chooseLinks(specs []*model.Spec, links []store.Link, sources []string, sel compareSelection) ([]chosenLink, []string, error) {
	name, err := normalizer(specs, "dcim.manufacturer", "name")
	if err != nil {
		return nil, nil, err
	}
	modelName, err := normalizer(specs, "dcim.devicetype", "model")
	if err != nil {
		return nil, nil, err
	}
	manufacturers, models := map[string]bool{}, map[string]bool{}
	for _, m := range sel.manufacturers {
		manufacturers[name(m)] = true
	}
	for _, m := range sel.models {
		models[modelName(m)] = true
	}
	named := len(manufacturers) > 0 || len(models) > 0
	usedManufacturers, usedModels, usedSources := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var out []chosenLink
	for _, l := range links {
		identity, err := linkIdentity(specs, l)
		if err != nil {
			return nil, nil, err
		}
		if len(sources) > 0 {
			if !slices.Contains(sources, l.Follows.Source) {
				continue
			}
			usedSources[l.Follows.Source] = true
		}
		if named {
			manufacturer, m := identityCells(l.ObjectType, identity)
			// A manufacturer is known if anything linked is of it, as
			// compare knows one any definition is of.
			if manufacturers[manufacturer] {
				usedManufacturers[manufacturer] = true
			}
			switch {
			// With --model, --manufacturer narrows the device types alone.
			case l.ObjectType == "dcim.manufacturer" && manufacturers[manufacturer] && len(models) == 0:
			case l.ObjectType == "dcim.devicetype" && (len(manufacturers) == 0 || manufacturers[manufacturer]) && (len(models) == 0 || models[m]):
				usedModels[m] = true
			default:
				continue
			}
		}
		out = append(out, chosenLink{Linked: sync.Linked{Link: l, Name: auditName(l.ObjectType, identity)}, identity: identity})
	}
	var unknown []string
	for _, s := range sources {
		if !usedSources[s] {
			unknown = append(unknown, fmt.Sprintf("no link or request chosen follows a definition of source %s", s))
		}
	}
	for _, m := range slices.Sorted(maps.Keys(manufacturers)) {
		if !usedManufacturers[m] {
			unknown = append(unknown, "no link or request chosen is of the manufacturer "+strconv.Quote(m))
		}
	}
	var of []string
	for _, m := range slices.Sorted(maps.Keys(manufacturers)) {
		of = append(of, strconv.Quote(m))
	}
	for _, m := range slices.Sorted(maps.Keys(models)) {
		if !usedModels[m] {
			msg := "no link or request chosen is of a device type with the model " + strconv.Quote(m)
			switch len(of) {
			case 0:
			case 1:
				msg += " of the manufacturer " + of[0]
			default:
				msg += " of the manufacturer " + strings.Join(of[:len(of)-1], ", ") + " or " + of[len(of)-1]
			}
			unknown = append(unknown, msg)
		}
	}
	return out, unknown, nil
}

// linkIdentity reads the identity a link recorded of its object.
func linkIdentity(specs []*model.Spec, l store.Link) (map[string]model.Value, error) {
	s := model.SpecOf(specs, l.ObjectType)
	if s == nil {
		return nil, fmt.Errorf("link #%d is of a %s, which this release of TrueUp doesn't know", l.ID, strconv.Quote(l.ObjectType))
	}
	identity, err := s.UnmarshalFields(specs, []byte(l.Object))
	if err != nil {
		return nil, fmt.Errorf("link #%d's object can't be read: %w", l.ID, err)
	}
	return identity, nil
}

// writeLinksResult prints what import, follow or unlink did, and returns the
// error its exit code needs.
func writeLinksResult(cmd *cobra.Command, out output, r linksResult) error {
	var err error
	if out == outputJSON {
		err = writeJSON(cmd.OutOrStdout(), r)
	} else {
		err = writeLinksText(cmd.OutOrStdout(), r)
	}
	if err != nil {
		return err
	}
	if !r.OK {
		problems := r.problems
		if r.refused > 0 {
			problems = append(slices.Clone(problems), fmt.Sprintf("%d of the %d objects chosen were refused", r.refused, r.chosen()))
		}
		return outcomeError{code: exitLinksProblems, err: errors.New(strings.Join(problems, "; "))}
	}
	if r.refused > 0 {
		return outcomeError{code: exitLinksRefused, err: fmt.Errorf("%d of the %d objects chosen were refused", r.refused, r.chosen())}
	}
	return nil
}

// finishLinks prints what a command did and returns the error its exit code
// needs; or, if the command failed, the error, printing what it did first if
// it recorded changes, such as when closing the database failed afterwards.
func finishLinks(cmd *cobra.Command, out output, r linksResult, err error) error {
	if err == nil {
		return writeLinksResult(cmd, out, r)
	}
	if r.Recorded {
		if werr := writeLinksResult(cmd, out, r); werr != nil {
			if _, ok := errors.AsType[outcomeError](werr); !ok {
				return errors.Join(err, werr)
			}
		}
	}
	return err
}

// actionOrder is the order counts are written in.
var actionOrder = []sync.Action{
	sync.ActionLinked, sync.ActionRequested, sync.ActionSwitched, sync.ActionUnlinked, sync.ActionWithdrawn,
	sync.ActionAlreadyLinked, sync.ActionAlreadyRequested, sync.ActionAlready, sync.ActionNotLinked, sync.ActionRefused,
}

var actionWords = map[sync.Action]string{
	sync.ActionLinked: "linked", sync.ActionRequested: "requested", sync.ActionSwitched: "switched",
	sync.ActionUnlinked: "unlinked", sync.ActionWithdrawn: "withdrawn", sync.ActionAlreadyLinked: "linked already",
	sync.ActionAlreadyRequested: "requested already", sync.ActionAlready: "following it already", sync.ActionRefused: "refused",
	sync.ActionNotLinked: "not linked",
}

// actionCells are the words the table gives each action.
var actionCells = map[sync.Action]string{
	sync.ActionLinked: "linked", sync.ActionRequested: "requested", sync.ActionSwitched: "switched",
	sync.ActionUnlinked: "unlinked", sync.ActionWithdrawn: "withdrawn", sync.ActionAlreadyLinked: "managed",
	sync.ActionAlreadyRequested: "managed", sync.ActionAlready: "already", sync.ActionRefused: "refused",
	sync.ActionNotLinked: "not linked",
}

func writeLinksText(w io.Writer, r linksResult) error {
	var b strings.Builder
	netboxLine := cell(r.NetBox.URL)
	if r.NetBox.Version != nil {
		netboxLine += ", release " + cell(*r.NetBox.Version) + ", main"
	}
	fmt.Fprintf(&b, "NetBox:  %s\n", netboxLine)
	for _, s := range r.Sources {
		if s.Error != nil {
			fmt.Fprintf(&b, "\nSource %s couldn't be read: %s\n", s.Name, cell(*s.Error))
		}
	}
	var listed, refused, notes []linkedObjectJSON
	for _, o := range r.Objects {
		if o.Action == sync.ActionRefused {
			refused = append(refused, o)
			continue
		}
		listed = append(listed, o)
		if len(o.Reasons) > 0 {
			notes = append(notes, o)
		}
	}
	if len(listed) > 0 {
		b.WriteString("\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ACTION\tTYPE\tMANUFACTURER\tMODEL\tNETBOX\tFOLLOWS\tFILE")
		for _, o := range listed {
			manufacturer, modelName := identityCells(o.Type, o.Identity)
			netboxID := "-"
			if o.linkNetBoxID != 0 {
				netboxID = "#" + strconv.FormatInt(o.linkNetBoxID, 10)
			}
			follows, file := "-", "-"
			if f := o.Follows; f != nil {
				follows, file = followsCells(*f)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", actionCells[o.Action], typeName(o.Type), cell(manufacturer), cell(modelName), netboxID, follows, cell(file))
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	for _, part := range []struct {
		title   string
		objects []linkedObjectJSON
	}{{"Refused", refused}, {"Notes", notes}} {
		if len(part.objects) == 0 {
			continue
		}
		b.WriteString("\n" + part.title + ":\n")
		for _, o := range part.objects {
			b.WriteString("  " + cell(o.name+": "+strings.Join(o.Reasons, "; ")) + "\n")
		}
	}
	// What follow left out and didn't list.
	unlisted := r.notLinked
	for _, o := range r.Objects {
		if o.Action == sync.ActionNotLinked {
			unlisted--
		}
	}
	if unlisted == 1 {
		b.WriteString("\n1 object the source defines among those chosen isn't linked or requested, so follow left it out.\n")
	} else if unlisted > 1 {
		fmt.Fprintf(&b, "\n%d objects the source defines among those chosen aren't linked or requested, so follow left them out.\n", unlisted)
	}
	if len(r.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, warn := range r.Warnings {
			b.WriteString("  " + cell(warn.Message) + "\n")
		}
	}
	switch {
	case len(r.Objects) > 0:
		var counts []string
		for _, action := range actionOrder {
			n := r.Counts[string(action)]
			if action == sync.ActionNotLinked {
				// Those listed: the rest are said above.
				n -= unlisted
			}
			if n > 0 {
				counts = append(counts, fmt.Sprintf("%d %s", n, actionWords[action]))
			}
		}
		objects := "objects"
		if len(r.Objects) == 1 {
			objects = "object"
		}
		fmt.Fprintf(&b, "\n%d %s: %s.\n", len(r.Objects), objects, strings.Join(counts, ", "))
	case !r.Recorded:
		b.WriteString("\nNothing was recorded.\n")
	case r.notLinked == 0:
		b.WriteString("\nNothing was chosen.\n")
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// followsCells gives what a link follows for a table: its source and file,
// or "derived", or NetBox.
func followsCells(f store.Follows) (follows, file string) {
	switch {
	case f.NetBox():
		return "netbox", "-"
	case f.Path == "":
		return f.Source, "derived"
	}
	return f.Source, f.Path
}

// linksListJSON is what links lists. Its JSON fields are part of the CLI's
// public interface (ADR 0018).
type linksListJSON struct {
	NetBox linksNetBoxJSON `json:"netbox"`
	Links  []linkJSON      `json:"links"`
	// Counts counts the links listed and the requests.
	Counts struct {
		Linked    int `json:"linked"`
		Requested int `json:"requested"`
	} `json:"counts"`
	// OtherNetBoxes counts the links and requests recorded for other NetBox
	// URLs, which TrueUp leaves alone.
	OtherNetBoxes []otherNetBoxJSON `json:"other_netboxes"`
	Warnings      []warningJSON     `json:"warnings"`
}

type linkJSON struct {
	ID       int64                  `json:"id"`
	Type     string                 `json:"type"`
	Identity map[string]model.Value `json:"identity"`
	State    string                 `json:"state"`
	NetBoxID *int64                 `json:"netbox_id"`
	Follows  store.Follows          `json:"follows"`
	// RequestedAt is when it was requested, or null if it was linked at
	// once, and LinkedAt when it was linked, or null while requested.
	RequestedAt *time.Time `json:"requested_at"`
	LinkedAt    *time.Time `json:"linked_at"`
	// Branch is the schema ID of the branch that alone holds its object,
	// or null for a link that serves every target. A request, as a target
	// sees one linked in another branch, names that branch.
	Branch *string `json:"branch"`
}

type otherNetBoxJSON struct {
	URL   string `json:"url"`
	Links int    `json:"links"`
}

// listLinks reads the links of the NetBox netbox.url names that sources and
// a selection choose.
func (a *app) listLinks(ctx context.Context, cfg *config.Config, sources []string, sel compareSelection) (_ linksListJSON, err error) {
	url, err := netboxURL(cfg)
	if err != nil {
		return linksListJSON{}, err
	}
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return linksListJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	all, err := db.Links(ctx)
	if err != nil {
		return linksListJSON{}, err
	}
	out := linksListJSON{NetBox: linksNetBoxJSON{URL: url}, Links: []linkJSON{}, OtherNetBoxes: []otherNetBoxJSON{}, Warnings: []warningJSON{}}
	var mine []store.Link
	for _, l := range all {
		if l.NetBoxURL == url {
			mine = append(mine, l)
			continue
		}
		if n := len(out.OtherNetBoxes); n > 0 && out.OtherNetBoxes[n-1].URL == l.NetBoxURL {
			out.OtherNetBoxes[n-1].Links++
		} else {
			out.OtherNetBoxes = append(out.OtherNetBoxes, otherNetBoxJSON{URL: l.NetBoxURL, Links: 1})
		}
	}
	chosen, unknown, err := chooseLinks(dcim.Specs(), mine, sources, sel)
	if err != nil {
		return linksListJSON{}, err
	}
	for _, u := range unknown {
		a.logger.Warn("a name or source given chooses no link or request", "warning", u)
		out.Warnings = append(out.Warnings, warningJSON{Message: u})
	}
	for _, c := range chosen {
		if c.Link.Requested() {
			out.Counts.Requested++
		} else {
			out.Counts.Linked++
		}
		out.Links = append(out.Links, linkJSONOf(c.Link, c.identity))
	}
	return out, nil
}

// asRecorded gives changes to links decided on a target's view of them
// (store.LinksIn) the NetBox object each link has as recorded: one that only
// another branch holds is a request in the view, which a change, such as
// follow's, mustn't make it.
func asRecorded(changes []store.LinkChange, recorded []store.Link) []store.LinkChange {
	byID := make(map[int64]store.Link, len(recorded))
	for _, l := range recorded {
		byID[l.ID] = l
	}
	for i, c := range changes {
		if was, ok := byID[c.Link.ID]; ok && c.Link.ID != 0 && c.Link.InOtherBranch() {
			changes[i].Link.NetBoxID, changes[i].Link.LinkedAt = was.NetBoxID, was.LinkedAt
		}
	}
	return changes
}

// linkJSONOf is a link as `links --output json` gives it, with the identity
// it recorded of its object.
func linkJSONOf(l store.Link, identity map[string]model.Value) linkJSON {
	j := linkJSON{ID: l.ID, Type: l.ObjectType, Identity: identity, State: "linked", NetBoxID: optionalID(l.NetBoxID), Follows: l.Follows}
	if l.Requested() {
		j.State = "requested"
	}
	if !l.RequestedAt.IsZero() {
		at := l.RequestedAt.UTC()
		j.RequestedAt = &at
	}
	if !l.LinkedAt.IsZero() {
		at := l.LinkedAt.UTC()
		j.LinkedAt = &at
	}
	if l.BranchSchemaID != "" {
		j.Branch = &l.BranchSchemaID
	}
	return j
}

func writeLinksListText(w io.Writer, r linksListJSON) error {
	var b strings.Builder
	fmt.Fprintf(&b, "NetBox:  %s\n", cell(r.NetBox.URL))
	if len(r.Links) > 0 {
		b.WriteString("\n")
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "LINK\tSTATE\tTYPE\tMANUFACTURER\tMODEL\tNETBOX\tFOLLOWS\tFILE")
		for _, l := range r.Links {
			manufacturer, modelName := identityCells(l.Type, l.Identity)
			netboxID := "-"
			if l.NetBoxID != nil {
				netboxID = "#" + strconv.FormatInt(*l.NetBoxID, 10)
			}
			if l.Branch != nil {
				// Only that branch holds it.
				netboxID += " in branch " + *l.Branch
			}
			follows, file := followsCells(l.Follows)
			_, _ = fmt.Fprintf(tw, "#%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", l.ID, l.State, typeName(l.Type), cell(manufacturer), cell(modelName), netboxID, follows, cell(file))
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	fmt.Fprintf(&b, "\n%d linked, %d requested.\n", r.Counts.Linked, r.Counts.Requested)
	for _, o := range r.OtherNetBoxes {
		fmt.Fprintf(&b, "%d more for another NetBox, %s, which TrueUp leaves alone.\n", o.Links, cell(o.URL))
	}
	if len(r.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, warn := range r.Warnings {
			b.WriteString("  " + cell(warn.Message) + "\n")
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
