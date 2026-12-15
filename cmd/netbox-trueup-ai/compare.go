package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/compare"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/format"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

func newCompareCommand(a *app) *cobra.Command {
	var (
		out    output
		fetch  bool
		signal bool
		sel    compareSelection
		branch string
	)
	cmd := &cobra.Command{
		Use:   "compare [source...]",
		Short: "Compare the definitions in the configured sources with NetBox",
		Long: `Compare the definitions in every configured source, or in those named,
with what NetBox holds, read from the version of each source that was last
fetched. For devicetype-library, that is its manufacturers and device types,
with their console, power, interface, port and bay templates, and each front
port's mappings to rear ports. Inventory items, which NetBox has deprecated,
aren't compared.

The definitions are read from TrueUp's database, where "source fetch" loads
each version it fetches. A version the database holds nothing of, or what
another release of TrueUp or other settings of the source read, is loaded
first, which takes a few seconds for devicetype-library, after waiting for
another process's fetch of the source, if one is running.

Each definition is matched to NetBox's objects by NetBox's own uniqueness
rules, exactly, case included: a manufacturer's name and slug, and a device
type's manufacturer and model, and manufacturer and slug. Its outcome is:

  candidate  Its identity (a manufacturer's name, a device type's
             manufacturer and model) matches one NetBox object, and nothing
             else collides. Importing it would link it to that object.
  absent     Nothing in NetBox matches. Importing it would create it.
  conflict   It collides with a NetBox object that isn't its match, such as
             a device type whose model matches one device type and whose
             slug another, so NetBox couldn't hold both. A person decides.

Definitions of one object, from any of the sources compared, are compared
as that object, side by side with NetBox's: two device types with the same
manufacturer and model, as NetBox would store them, are one object. Each
definition keeps its own outcome; the object's is a conflict if one of its
definitions is, if a source defines it twice, or if it clashes with another
object, which two objects do when importing both would give NetBox two
objects with the same name or slug that NetBox hasn't got yet; and otherwise
its definitions' outcome. It is in step when NetBox and every definition
agree.

An object that TrueUp manages, which a link from 'netbox-trueup-ai import'
claims, is compared with the NetBox object the link names, by its ID,
whatever NetBox calls it now, so that a model renamed in its file is a
difference, and only the definition the link follows, its primary, manages
its fields, and makes it a conflict, where it collides with another NetBox
object or its source defines the object twice; other sources' definitions
are shown beside it. Its outcome is:

  linked     Compared with the linked object, and nothing else collides. A
             plan updates what differs between the primary and NetBox.
  requested  A request, for an object a plan is to create, or to link in
             place once NetBox has it.
  orphaned   The link follows a definition that isn't there: its file has
             gone, or doesn't read, its source isn't configured, or the
             format no longer derives it. Unlink it, or follow another.
  missing    NetBox hasn't got the linked object any more.
  conflict   As above, or a new name collides with another NetBox object,
             or two links claim it.

What is compared:

  By default, what NetBox has: the objects some of whose definitions are
  candidates or conflicts, with all of their definitions; and every object
  links and requests of this NetBox claim, with links whose definition has
  gone, or that follow NetBox, shown alone. The definitions of other
  objects NetBox hasn't got are only counted.
  --manufacturer and --model compare what they name, absent included: a
  manufacturer and its device types, and the device types with a model,
  with their manufacturers. Together, a manufacturer's device types with
  that model. They choose links and requests by the object each recorded
  too, and compare what each one's definition defines now.
  --all compares every definition, and every link and request.

Naming sources leaves out the links and requests that follow none of them,
but for those that claim an object compared, which shows as theirs, with
nothing in it managed, since the definition each follows isn't compared.

A name is matched as NetBox would store it, without white space at either
end, and otherwise exactly, case included.

A candidate is compared field by field, as NetBox stores each value. Only
the fields a definition sets count: NetBox's other fields are shown, but
aren't differences. A value the format derived rather than read, such as a
manufacturer's slug, is used only to create the object, so it never differs
from one NetBox has.

A device type's component templates are matched with NetBox's by name, within
the device type, exactly, and compared field by field in the same way. A
template the definition has and NetBox hasn't is one difference. A template
only NetBox has is listed, but isn't a difference: TrueUp never removes one.

It compares with NetBox's main, or with --branch, reads NetBox through that
branch, from netbox-branching, which must be ready, and needs
netbox.branching on. Main is read even while netbox.protect_main is on,
which keeps runs out of main, since comparing only reads.

The comparison of each definition compared with NetBox, alone, is recorded
in TrueUp's database, as the latest in main or in the branch read, against
the version of the source compared. By default, and with --all, the
source's other comparisons in the same main or branch are removed; with
--manufacturer or --model, they are kept. Comparisons in main and in each
branch are kept apart. NetBox is only read. The token sees what its
permissions let it see: where they have constraints, the objects they hide
show as absent.

The source isn't fetched unless --fetch is given: then each source is
fetched first, as "source fetch" fetches it.

Exit codes:
  0  Every source was read and its comparisons recorded, and every file in
     it is valid, whatever the outcomes.
  1  The command couldn't run, such as when NetBox can't be reached, runs a
     release TrueUp doesn't support, refuses the token, or the token can't
     read manufacturers, device types or the component templates compared
     ('netbox-trueup-ai netbox check' says which), when NetBox changes while
     it is read, such as a device type deleted, or when the database can't
     be opened or written. Also when netbox.branching is on and NetBox
     hasn't netbox-branching ` + netbox.SupportedBranching + `.x, or the branch --branch names doesn't
     exist, isn't ready, stops being ready while it is read, or can't be
     found, since the token can't view NetBox's branches.
  2  A name given isn't a configured source, --all is given with
     --manufacturer or --model, or either of them, or --branch, is given
     white space alone, or --branch is given with netbox.branching off.
  3  The configuration is invalid, no sources are configured, netbox.url
     or netbox.token isn't set, or database.url names a database this
     release can't use.
  4  Some sources couldn't be read, such as one never fetched, or their
     comparisons couldn't be recorded, because the source was fetched or
     loaded again while it was compared, or some files are invalid, or no
     source read defines a manufacturer --manufacturer names, or a model
     --model names. The rest is compared, and the result printed as usual.
  5  Only with --exit-code: everything was read, and some objects compared
     aren't in step with NetBox: they are absent, requested, orphaned,
     missing or in conflict, or differ, from NetBox or between sources, or
     for a linked object, between its primary and NetBox.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if sel.all && (len(sel.manufacturers) > 0 || len(sel.models) > 0) {
				return usageError{errors.New("--all compares every definition, so it can't be given with --manufacturer or --model")}
			}
			if err := sel.check(dcim.Specs()); err != nil {
				return usageError{err}
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			sources, err := chooseSources(cfg.Settings.Sources, args)
			if err != nil {
				return err
			}
			sel.named = len(args) > 0
			if err := requireNetBox(cfg.Settings.NetBox); err != nil {
				return err
			}
			name, err := branchName(cmd, branch, cfg.Settings.NetBox)
			if err != nil {
				return err
			}
			result, err := a.runCompare(cmd.Context(), cfg, sources, fetch, sel, name, out != outputJSON)
			if err != nil {
				return withBranchHint(err)
			}
			if out == outputJSON {
				err = writeCompareJSON(cmd.OutOrStdout(), result)
			} else {
				err = writeCompareText(cmd.OutOrStdout(), result)
			}
			if err != nil {
				return err
			}
			if !result.OK {
				return outcomeError{code: exitCompareProblems, err: errors.New(result.summary())}
			}
			if c := result.Counts; signal && c.Compared > c.InStep {
				return outcomeError{code: exitNotInStep, err: fmt.Errorf("%d of the %d objects compared aren't in step with NetBox", c.Compared-c.InStep, c.Compared)}
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	cmd.Flags().BoolVar(&fetch, "fetch", false, "fetch each source first, as source fetch does, audited as it is")
	cmd.Flags().BoolVar(&signal, "exit-code", false, "exit with 5 when some objects compared aren't in step with NetBox")
	cmd.Flags().StringArrayVar(&sel.manufacturers, "manufacturer", nil,
		"compare only this manufacturer, by its name as NetBox would store it, and its device types; repeat it for more")
	cmd.Flags().StringArrayVar(&sel.models, "model", nil,
		"compare only the device types with this model, as NetBox would store it, and their manufacturers; repeat it for more")
	cmd.Flags().BoolVar(&sel.all, "all", false, "compare every definition, not only those NetBox has")
	addBranchFlag(cmd, &branch)
	return cmd
}

// compareScope is what a run of compare compares
// (docs/adr/0030-compare-what-netbox-has-by-default.md). Its values are
// part of the CLI's JSON output.
type compareScope string

const (
	// scopeNetBox compares the definitions that match a NetBox object, or
	// collide with one: candidates and conflicts.
	scopeNetBox compareScope = "netbox"
	// scopeSelection compares what --manufacturer and --model name, absent
	// included.
	scopeSelection compareScope = "selection"
	// scopeAll compares every definition.
	scopeAll compareScope = "all"
)

// compareSelection is what the command line chose to compare. named says
// that it named sources, which leaves out, from compare, the links and
// requests that follow none of them.
type compareSelection struct {
	manufacturers, models []string
	all, named            bool
}

// check refuses a name that NetBox would store as nothing, such as white
// space alone, which no definition has.
func (sel compareSelection) check(specs []*model.Spec) error {
	for _, flag := range []struct {
		name, typ, field string
		values           []string
	}{
		{"--manufacturer", "dcim.manufacturer", "name", sel.manufacturers},
		{"--model", "dcim.devicetype", "model", sel.models},
	} {
		normalize, err := normalizer(specs, flag.typ, flag.field)
		if err != nil {
			return err
		}
		for _, v := range flag.values {
			if normalize(v) == "" {
				return fmt.Errorf("%s needs a name, not %s", flag.name, strconv.Quote(v))
			}
		}
	}
	return nil
}

func (sel compareSelection) scope() compareScope {
	switch {
	case sel.all:
		return scopeAll
	case len(sel.manufacturers) > 0 || len(sel.models) > 0:
		return scopeSelection
	}
	return scopeNetBox
}

// compareJSON is the result of `compare`, printed as text or JSON. Its JSON
// fields are part of the CLI's public interface (ADR 0018), and so are the
// objects', which the database records too.
type compareJSON struct {
	// OK says every source was read and its comparisons recorded, and
	// every file is valid.
	OK bool `json:"ok"`
	// Scope says what was compared.
	Scope      compareScope        `json:"scope"`
	NetBox     compareNetBoxJSON   `json:"netbox"`
	ComparedAt time.Time           `json:"compared_at"`
	Sources    []compareSourceJSON `json:"sources"`
	// Counts counts the objects compared by their outcome.
	Counts compareCountsJSON `json:"counts"`
	// Objects are the objects compared, each with every definition of it
	// compared, in the order of their first definitions: sources in the
	// configuration's order, each in its format's.
	Objects  []objectOut   `json:"objects"`
	Warnings []warningJSON `json:"warnings"`

	// objects are the Objects, kept for text output only, with only the
	// rows that differ, since they take more memory than their JSON, and
	// links the links and requests that claim each; Objects are kept for
	// JSON output only. unknown says which names given to --manufacturer
	// and --model no source read defines. branching is netbox.branching,
	// which says whether text output names main.
	objects   []compare.Object
	links     [][]store.Link
	orphaned  map[int64]string
	unknown   []string
	branching bool
}

// compareCountsJSON counts objects, or a source's definitions, by outcome.
type compareCountsJSON struct {
	Compared int `json:"compared"`
	InStep   int `json:"in_step"`
	// Differing counts candidates and linked objects that differ.
	Differing int `json:"differing"`
	Absent    int `json:"absent"`
	Conflicts int `json:"conflicts"`
	// Requested, Orphaned and Missing count objects that links and requests
	// claim, by those outcomes, and Managed every object one or more claim
	// (docs/adr/0038-compare-linked-objects-by-id.md).
	Requested int `json:"requested"`
	Orphaned  int `json:"orphaned"`
	Missing   int `json:"missing"`
	Managed   int `json:"managed"`
}

// add counts one more object or definition.
func (c *compareCountsJSON) add(outcome compare.Outcome, inStep bool) {
	c.Compared++
	switch {
	case inStep:
		c.InStep++
	case outcome == compare.Candidate, outcome == compare.Linked:
		c.Differing++
	case outcome == compare.Absent:
		c.Absent++
	case outcome == compare.Conflict:
		c.Conflicts++
	case outcome == compare.Requested:
		c.Requested++
	case outcome == compare.Orphaned:
		c.Orphaned++
	case outcome == compare.Missing:
		c.Missing++
	}
}

// objectOut is an object's JSON, as `compare --output json` gives it: head,
// every field but its rows, ending with "rows":, then rows, the rows' JSON,
// and a closing brace. An object of one definition takes its rows' JSON
// from the comparison the database records, so that the rows, most of what
// either holds, are written once.
type objectOut struct {
	head, rows json.RawMessage
}

var _ json.Marshaler = objectOut{}

// MarshalJSON writes the object whole.
func (o objectOut) MarshalJSON() ([]byte, error) {
	out := make([]byte, 0, len(o.head)+len(o.rows)+1)
	out = append(append(append(out, o.head...), o.rows...), '}')
	return out, nil
}

type compareNetBoxJSON struct {
	URL     string `json:"url"`
	Version string `json:"version"`
	// Branch is the branch read through, or null for main.
	Branch *branchRefJSON `json:"branch"`
}

type compareSourceJSON struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	// Ref and Version are those of the version read, or null when the
	// source couldn't be read.
	Ref     *string `json:"ref"`
	Version *string `json:"version"`
	// OK says the source was read and its comparisons recorded, and every
	// file in it is valid.
	OK bool `json:"ok"`
	// Error says why the source couldn't be read, or its comparisons
	// recorded, or is null.
	Error        *string `json:"error"`
	Files        int     `json:"files"`
	InvalidFiles int     `json:"invalid_files"`
	// Definitions is how many definitions the source holds, and Compared
	// how many of them were compared, which the scope chooses: by default,
	// the rest are those NetBox hasn't got. The others count the outcomes
	// of those compared.
	Definitions int `json:"definitions"`
	Compared    int `json:"compared"`
	InStep      int `json:"in_step"`
	Differing   int `json:"differing"`
	Absent      int `json:"absent"`
	Conflicts   int `json:"conflicts"`
	// Missing counts the definitions compared with a linked object that
	// NetBox hasn't got.
	Missing  int           `json:"missing"`
	Problems []problemJSON `json:"problems"`
}

// summary says what went wrong, for the error after the result.
func (r compareJSON) summary() string {
	var failed []string
	invalid, fileless := 0, 0
	for _, s := range r.Sources {
		if s.Error != nil {
			failed = append(failed, s.Name)
		}
		invalid += s.InvalidFiles
		fileless += filelessErrors(s.Problems)
	}
	var parts []string
	if len(failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d of the %d sources couldn't be read or recorded: %s", len(failed), len(r.Sources), strings.Join(failed, ", ")))
	}
	parts = append(parts, problemSummary(invalid, fileless)...)
	parts = append(parts, r.unknown...)
	return strings.Join(parts, "; ")
}

// sourceCompared is one source read for a comparison.
type sourceCompared struct {
	row *compareSourceJSON
	// status is that of the source's loads when its definitions were
	// read, rows the definitions as the database holds them, and unique
	// each of them as it is first matched with NetBox, in the same order:
	// cut down to its unique values, or for --all, whole.
	status store.LoadStatus
	rows   []store.Definition
	unique []compare.Definition
	// chosen are the definitions compared, by their index in rows, and
	// whole each of them, read whole. By default, matched says whether
	// each of them, cut down to its unique values, matches or collides with
	// a NetBox object: those that don't are compared as other definitions of
	// an object that does.
	chosen  []int
	matched []bool
	whole   []compare.Definition
	// flags are what the link claiming each definition's object, by its
	// index in rows, has it compared as, where one does.
	flags map[int]compareFlags
}

// runCompare opens the database, connects to NetBox, through the branch named
// branch unless it is empty, fetches the sources if asked, compares them with
// NetBox, and records the comparisons, keeping the results for text output
// if forText, and their JSON otherwise. It closes the database before it
// returns, so that nothing is printed if closing it fails.
func (a *app) runCompare(ctx context.Context, cfg *config.Config, sources []config.Source, fetch bool, sel compareSelection, branch string, forText bool) (_ compareJSON, err error) {
	db, _, err := a.openStore(ctx, cfg)
	if err != nil {
		return compareJSON{}, err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	// NetBox first, so that a NetBox that can't be reached, or that refuses
	// the token, stops the command before a fetch that may take minutes.
	c, err := connectNetBox(ctx, cfg, a.logger)
	if err != nil {
		return compareJSON{}, err
	}
	// What became of the branches TrueUp follows, before their links and
	// comparisons are read (ADR 0042).
	followed, err := a.followBranches(ctx, cfg, db, c, nil)
	if err != nil {
		return compareJSON{}, err
	}
	if branch != "" {
		if c, err = inBranch(ctx, c, branch, followed); err != nil {
			return compareJSON{}, err
		}
	}
	fetchErrors := map[string]string{}
	if fetch {
		root, err := cacheRoot(cfg)
		if err != nil {
			return compareJSON{}, err
		}
		fetched, err := a.fetchInto(ctx, db, cfg, root, sources)
		if err != nil {
			return compareJSON{}, err
		}
		fetchErrors = fetchProblems(fetched)
	}
	return a.compareSources(ctx, cfg, db, c, sources, fetchErrors, sel, forText)
}

// compareSources reads each source's last fetched version, chooses the
// definitions to compare, compares them with NetBox, groups them into the
// objects they define (compareObjects), and records the comparisons. A
// source that can't be read, or whose comparisons can't be recorded, is
// reported in the result; NetBox and the database failing are errors.
func (a *app) compareSources(ctx context.Context, cfg *config.Config, db store.Store, c *netbox.Client, sources []config.Source,
	fetchErrors map[string]string, sel compareSelection, forText bool,
) (compareJSON, error) {
	found, err := a.compareObjects(ctx, cfg, db, c, sources, fetchErrors, sel, true, nil)
	if err != nil {
		return compareJSON{}, err
	}
	result, compared, results, objects, scope := found.result, found.compared, found.results, found.objects, found.result.Scope

	// Each definition's comparison, and each object, is written as JSON,
	// an object at a time, and then let go, since a result takes more memory
	// than its JSON: kept are what the counts and the database need, and
	// for text output the rows of each object that differ.
	recorded := make([]recordedComparison, len(results))
	for k := range objects {
		o := &objects[k]
		result.Counts.add(o.Outcome, o.InStep())
		if len(o.Links) > 0 {
			result.Counts.Managed++
		}
		for _, i := range o.Results {
			rec, err := writeComparison(results[i])
			if err != nil {
				return compareJSON{}, err
			}
			recorded[i] = rec
		}
		if forText {
			o.Rows = differing(o.Rows)
		} else {
			out, err := writeObject(*o, recorded)
			if err != nil {
				return compareJSON{}, err
			}
			result.Objects = append(result.Objects, out)
		}
		for _, i := range o.Results {
			results[i] = compare.Result{}
		}
		if !forText {
			*o = compare.Object{}
		}
	}
	for j := range compared {
		sc := &compared[j]
		if sc.row.Version == nil {
			result.OK = false
			result.Sources = append(result.Sources, *sc.row)
			continue
		}
		sc.row.Compared = len(sc.chosen)
		if scope == scopeSelection && len(sc.chosen) == 0 {
			// Nothing of it was compared, so it has nothing to record:
			// its comparisons are kept, whatever it holds now.
			result.OK = result.OK && sc.row.OK
			result.Sources = append(result.Sources, *sc.row)
			continue
		}
		mine := recorded[:len(sc.whole)]
		recorded = recorded[len(sc.whole):]
		if err := recordComparisons(ctx, db, *sc, scope, mine, result); err != nil {
			if !errors.Is(err, store.ErrSnapshotChanged) {
				return compareJSON{}, err
			}
			// No quote before the error, which can hold JSON, so that the
			// message can't read as the error quoted (CodeQL's
			// go/unsafe-quoting).
			a.failSource(sc.row, fmt.Sprintf("its comparisons were not recorded: %v; compare again, or if the source was fetched meanwhile, run 'netbox-trueup-ai source fetch', or use --fetch, first", err))
		}
		var counts compareCountsJSON
		for _, rec := range mine {
			counts.add(rec.outcome, rec.inStep)
		}
		sc.row.InStep, sc.row.Differing, sc.row.Absent, sc.row.Conflicts = counts.InStep, counts.Differing, counts.Absent, counts.Conflicts
		sc.row.Missing = counts.Missing
		result.OK = result.OK && sc.row.OK
		result.Sources = append(result.Sources, *sc.row)
	}
	if len(recorded) > 0 {
		return compareJSON{}, fmt.Errorf("compare with NetBox: %d comparisons of no source's definition; please report it", len(recorded))
	}
	if forText {
		result.objects, result.links, result.orphaned = objects, found.links, found.orphaned
	}
	return result, nil
}

// objectsFound is what compareObjects found: the result as far as it goes,
// without its sources, counts and objects; the sources read, each with the
// definitions compared; each definition's comparison, in the sources' order
// and each source's chosen order; and the objects they define, in the order
// of their first definitions, then those of the links shown alone, with the
// links and requests that claim each.
type objectsFound struct {
	result   compareJSON
	compared []sourceCompared
	results  []compare.Result
	objects  []compare.Object
	links    [][]store.Link
	// orphaned says why each link compared that is orphaned is, by its ID.
	orphaned map[int64]string
	// observed are the NetBox objects read, children included, when the
	// caller collects their ETags.
	observed []compare.Observed
	// netboxLinks are the NetBox's links and requests, as they were read,
	// when links were compared, and targetLinks the same as the target
	// sees them (store.LinksIn), as they were compared.
	netboxLinks, targetLinks []store.Link
}

// etagsRead collects, for plan, the ETag of each NetBox object read, as
// netbox.ETagOf takes it from the answer the object was read in. A nil
// etagsRead collects nothing.
type etagsRead struct {
	mu sync.Mutex
	// of gives them by type, then ID; none, those NetBox gives no ETag.
	of   map[string]map[int64]string
	none map[string]map[int64]bool
}

// add takes the ETag of NetBox's object of type typ and ID id from the
// answer it was read in. An object NetBox gives no ETag, having neither
// last_updated nor created, is recorded as such, and the plan blocks a write
// to it or a link of it; any other object whose ETag can't be taken fails
// the reading, as one that can't be decoded does.
func (e *etagsRead) add(typ string, id int64, raw json.RawMessage) error {
	if e == nil {
		return nil
	}
	etag, err := netbox.ETagOf(raw)
	if err != nil && !errors.Is(err, netbox.ErrNoETag) {
		return fmt.Errorf("NetBox's answer can't be read: %s #%d: %w", typ, id, err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		if e.none == nil {
			e.none = map[string]map[int64]bool{}
		}
		if e.none[typ] == nil {
			e.none[typ] = map[int64]bool{}
		}
		e.none[typ][id] = true
		return nil
	}
	if e.of == nil {
		e.of = map[string]map[int64]string{}
	}
	if e.of[typ] == nil {
		e.of[typ] = map[int64]string{}
	}
	e.of[typ][id] = etag
	return nil
}

// compareObjects reads each source's last fetched version, chooses the
// definitions to compare, compares them with NetBox, and groups them into the
// objects they define. It reads each definition cut down to its unique values
// first, and whole only once it is chosen: by default, once its unique
// values, or those of another definition of its object, match a NetBox
// object, or collide with one. A source that can't be read is reported in its
// row; NetBox and the database failing are errors.
//
// With links, as compare has it, it also reads the NetBox's links and
// requests: each object one of them claims is compared as its
// (docs/adr/0038-compare-linked-objects-by-id.md), by default whether NetBox
// has it or not, and the links that claim nothing compared and are orphaned,
// or follow NetBox, are shown alone. import and follow compare without.
func (a *app) compareObjects(ctx context.Context, cfg *config.Config, db store.Store, c *netbox.Client, sources []config.Source,
	fetchErrors map[string]string, sel compareSelection, links bool, etags *etagsRead,
) (objectsFound, error) {
	specs := dcim.Specs()
	scope := sel.scope()
	result := compareJSON{
		OK: true, Scope: scope, Sources: []compareSourceJSON{}, Objects: []objectOut{}, Warnings: []warningJSON{},
		branching: cfg.Settings.NetBox.Branching,
	}
	var compared []sourceCompared
	for _, s := range sources {
		row := &compareSourceJSON{Name: s.Name, Format: s.Format, Problems: []problemJSON{}}
		sc := sourceCompared{row: row}
		if msg, ok := fetchErrors[s.Name]; ok {
			a.failSource(row, msg)
		} else if read, err := a.readSource(ctx, db, cfg, s, scope); err != nil {
			if ctx.Err() != nil {
				return objectsFound{}, fmt.Errorf("interrupted while reading source %s: %w", s.Name, ctx.Err())
			}
			if _, ok := errors.AsType[sourceProblem](err); !ok {
				return objectsFound{}, err
			}
			a.failSource(row, err.Error())
		} else {
			res := read.result
			row.Ref, row.Version = &read.ref, &read.version
			row.Files, row.InvalidFiles, row.Definitions = res.Files, res.Invalid, len(res.Definitions)
			row.OK = readCleanly(res)
			row.Problems = problemsOf(res.Problems)
			sc.status, sc.rows = read.status, read.rows
			// What the rows are kept for is their IDs and keys, and
			// what a selection finds them by.
			for i := range sc.rows {
				sc.rows[i].JSON, sc.rows[i].UniqueValues = nil, nil
			}
			sc.unique = make([]compare.Definition, len(res.Definitions))
			for i, d := range res.Definitions {
				sc.unique[i] = compare.Definition{Source: s.Name, Definition: d}
			}
			if scope == scopeAll {
				sc.whole = sc.unique
			}
		}
		compared = append(compared, sc)
	}

	// The NetBox's links and requests, and where each one's primary
	// definition is among the sources read.
	var lc linksCompared
	var netboxLinks, targetLinks []store.Link
	if links {
		all, others, err := readLinks(ctx, db, c.Info().URL)
		if err != nil {
			return objectsFound{}, err
		}
		if others > 0 {
			// As links counts them: recorded by another netbox.url, such as
			// one named before, which TrueUp leaves alone.
			msg := fmt.Sprintf("%d links and requests are recorded for other NetBox URLs than %s, and aren't compared: 'netbox-trueup-ai links' counts them", others, c.Info().URL)
			if others == 1 {
				msg = fmt.Sprintf("1 link or request is recorded for another NetBox URL than %s, and isn't compared: 'netbox-trueup-ai links' counts it", c.Info().URL)
			}
			a.logger.Warn("links recorded for other NetBox URLs aren't compared", "links", others)
			result.Warnings = append(result.Warnings, warningJSON{Message: msg})
		}
		// As the target sees them: a link only another branch holds is
		// the request it was (store.LinksIn).
		branch := ""
		if b := c.Info().Branch; b != nil {
			branch = b.SchemaID
		}
		view := store.LinksIn(all, branch)
		lc, netboxLinks, targetLinks = locateLinks(view, cfg.Settings.Sources, !sel.named, compared), all, view
		// With no links, nothing is claimed: compare as without.
		links = len(all) > 0
	}

	// A name nothing defines, such as a typing mistake, leaves the
	// comparison short of what was asked for, so the run isn't OK.
	invalid := slices.ContainsFunc(compared, func(sc sourceCompared) bool { return sc.row.InvalidFiles > 0 })
	unknown, err := sel.choose(specs, compared)
	if err != nil {
		return objectsFound{}, err
	}
	if links && scope == scopeSelection {
		// A selection chooses links and requests by the object each
		// recorded too, and compares what each one's definition defines
		// now: a name one of them recorded isn't unknown.
		known, err := lc.chooseByRecorded(specs, sel, compared)
		if err != nil {
			return objectsFound{}, err
		}
		unknown = slices.DeleteFunc(unknown, func(u unknownName) bool { return knownName(u, known) })
	}
	for _, u := range unknown {
		if u.flag == "manufacturer" {
			a.logger.Warn("no source read defines the manufacturer", "manufacturer", u.name)
		} else {
			a.logger.Warn("no source read defines a device type with the model", "model", u.name, "manufacturers", u.of)
		}
		msg := u.message()
		result.unknown = append(result.unknown, msg)
		if invalid {
			msg += "; some files are invalid, and one of them may"
		}
		result.Warnings = append(result.Warnings, warningJSON{Message: msg})
		result.OK = false
	}
	// The objects the definitions define, across the sources read: each is
	// compared with all of its definitions, or not at all
	// (docs/adr/0032-compare-definitions-across-sources-as-objects.md).
	// --all and the default scope have chosen every definition.
	var groups [][]definitionAt
	var keys []string
	if scope != scopeAll || links {
		if groups, keys, err = groupDefinitions(specs, compared); err != nil {
			return objectsFound{}, err
		}
	}
	if scope == scopeSelection {
		chooseWhole(compared, groups)
	}

	// NetBox's objects that stand on their own, which the definitions
	// chosen could match or collide with, read for their unique values.
	var first []compare.Definition
	firstAt := map[definitionAt]int{}
	for j, sc := range compared {
		for _, i := range sc.chosen {
			firstAt[definitionAt{j, i}] = len(first)
			first = append(first, sc.unique[i])
		}
	}
	var observed []compare.Observed
	if len(first) > 0 {
		var err error
		if observed, err = readStandalone(ctx, c, specs, first, etags); err != nil {
			return objectsFound{}, err
		}
	}
	// Each definition chosen, matched with NetBox by its unique values: by
	// default, to choose what NetBox has, and with links, to find which
	// link claims which object.
	var matchedFirst []compare.Result
	if len(first) > 0 && (scope == scopeNetBox || links) {
		if matchedFirst, err = matchUniqueValues(specs, first, observed, scope == scopeAll); err != nil {
			return objectsFound{}, err
		}
	}
	var claims linkClaims
	if links {
		// The objects links may claim: by default, what NetBox has, and
		// those that hold a definition a link follows, or that a link
		// recorded; otherwise, every object chosen.
		of, err := claimable(specs, groups, keys, firstAt, matchedFirst, lc, scope)
		if err != nil {
			return objectsFound{}, err
		}
		claims, err = lc.claim(specs, compared, groups, of, func(d definitionAt) (compare.Result, bool) {
			k, ok := firstAt[d]
			if !ok || k >= len(matchedFirst) {
				return compare.Result{}, false
			}
			return matchedFirst[k], true
		})
		if err != nil {
			return objectsFound{}, err
		}
	}
	// By default, only what NetBox has is compared, and what links claim:
	// the objects any of whose definitions' unique values match or collide
	// with a NetBox object, which their whole definitions do too
	// (compare.UniqueValues), and those that links claim.
	if scope == scopeNetBox && len(first) > 0 {
		chooseWhatNetBoxHas(compared, groups, firstAt, matchedFirst, claims.byGroup)
	}
	// The unique values have chosen what to read whole: let them go first.
	for j := range compared {
		compared[j].unique = nil
	}
	if links {
		// The linked objects that NetBox's listings didn't give, by their
		// IDs: those of other manufacturers than the definitions name, and
		// those of links shown alone.
		listed := map[string]bool{"dcim.manufacturer": len(first) > 0}
		if observed, err = readLinked(ctx, c, specs, claims.linkedIDs(), listed, observed, etags); err != nil {
			return objectsFound{}, err
		}
	}

	// The whole of each definition compared, which --all read already.
	readFailed := false
	for j := range compared {
		sc := &compared[j]
		if sc.row.Version == nil || scope == scopeAll {
			continue
		}
		if err := readChosen(ctx, db, specs, sc); err != nil {
			if ctx.Err() != nil {
				return objectsFound{}, fmt.Errorf("interrupted while reading source %s: %w", sc.row.Name, ctx.Err())
			}
			if _, ok := errors.AsType[sourceProblem](err); !ok {
				return objectsFound{}, err
			}
			// As a source that couldn't be read at all shows.
			*sc.row = compareSourceJSON{Name: sc.row.Name, Format: sc.row.Format, Problems: []problemJSON{}}
			a.failSource(sc.row, err.Error())
			sc.chosen, sc.matched, sc.whole = nil, nil, nil
			readFailed = true
		}
	}
	// A source that couldn't be read whole leaves its definitions out: by
	// default, an object compared for one of them alone isn't compared.
	if scope == scopeNetBox && readFailed {
		dropUnmatched(compared, groups, claims.byGroup)
	}
	// Each definition compared as the link that claims its object has it.
	for j := range compared {
		sc := &compared[j]
		for k, i := range sc.chosen {
			if f, ok := sc.flags[i]; ok {
				sc.whole[k].Claimed, sc.whole[k].Primary, sc.whole[k].Linked = f.claimed, f.primary, f.linked
			}
		}
	}
	var defs []compare.Definition
	for _, sc := range compared {
		defs = append(defs, sc.whole...)
	}
	var results []compare.Result
	if len(defs) > 0 {
		children, childrenRead, err := readChildrenOf(ctx, c, specs, defs, observed, etags)
		if err != nil {
			return objectsFound{}, err
		}
		observed = append(observed, children...)
		if results, err = compare.Compare(specs, defs, observed); err != nil {
			return objectsFound{}, fmt.Errorf("compare with NetBox: %w", err)
		}
		// An object whose children weren't read would show every one of
		// them as missing.
		for _, r := range results {
			if s := model.SpecOf(specs, r.Type); s != nil && len(s.Children) > 0 && r.NetBoxID != 0 && r.Outcome != compare.Missing && !childrenRead[r.Type][r.NetBoxID] {
				return objectsFound{}, fmt.Errorf("compare with NetBox: the children of NetBox's %s #%d weren't read", typeName(r.Type), r.NetBoxID)
			}
		}
	}
	info := c.Info()
	result.NetBox = compareNetBoxJSON{URL: info.URL, Version: info.Version, Branch: branchRef(info)}
	// To the microsecond, as the database records it.
	result.ComparedAt = time.Now().UTC().Truncate(time.Microsecond)

	if err := checkResults(compared, results, scope); err != nil {
		return objectsFound{}, err
	}
	// Every result comes from one reading of NetBox, so Objects failing is
	// TrueUp's own failure.
	objects, err := compare.Objects(specs, results)
	if err != nil {
		return objectsFound{}, fmt.Errorf("compare with NetBox: %w; please report it", err)
	}
	found := objectsFound{result: result, compared: compared, results: results, objects: objects, netboxLinks: netboxLinks, targetLinks: targetLinks}
	if etags != nil {
		// What plan plans from: every object read, and its ETag.
		found.observed = observed
	}
	if links {
		if err := found.addLinks(specs, groups, claims, lc, observed); err != nil {
			return objectsFound{}, err
		}
	}
	return found, nil
}

// addLinks gives each object the links and requests that claim it, and the
// outcome they give it, and adds the links shown alone, each as an object of
// its own.
func (found *objectsFound) addLinks(specs []*model.Spec, groups [][]definitionAt, claims linkClaims, lc linksCompared, observed []compare.Observed) error {
	// Each result's definition, and so its group.
	groupOf := map[definitionAt]int{}
	for g, of := range groups {
		for _, d := range of {
			groupOf[d] = g
		}
	}
	var resultAt []definitionAt
	for j, sc := range found.compared {
		for _, i := range sc.chosen[:len(sc.whole)] {
			resultAt = append(resultAt, definitionAt{j, i})
		}
	}
	if len(resultAt) != len(found.results) {
		return fmt.Errorf("compare with NetBox: %d comparisons of the %d definitions read; please report it", len(found.results), len(resultAt))
	}
	found.links = make([][]store.Link, len(found.objects))
	found.orphaned = lc.orphaned
	for k := range found.objects {
		o := &found.objects[k]
		// Every definition of an object is of one group.
		g, ok := -1, true
		for _, i := range o.Results {
			h, in := groupOf[resultAt[i]]
			ok = ok && in && (g < 0 || h == g)
			g = h
		}
		if !ok || g < 0 {
			return fmt.Errorf("compare with NetBox: %s's definitions aren't of one object as grouped; please report it", objectName(o.Type, o.Identity))
		}
		ls := claims.byGroup[g]
		if len(ls) == 0 {
			continue
		}
		raw, err := linksOf(specs, ls)
		if err != nil {
			return err
		}
		o.Links, found.links[k] = raw, ls
		claimedOutcome(o, ls, lc.orphaned)
	}
	byID := map[string]map[int64]model.Object{}
	for _, o := range observed {
		if byID[o.Object.Type] == nil {
			byID[o.Object.Type] = map[int64]model.Object{}
		}
		byID[o.Object.Type][o.ID] = o.Object
	}
	for _, l := range claims.lone {
		o, err := loneObject(specs, l, byID, lc.orphaned)
		if err != nil {
			return err
		}
		found.objects = append(found.objects, o)
		found.links = append(found.links, []store.Link{l})
	}
	return refreshUnresolved(specs, found.objects)
}

// refreshUnresolved gives each object's references to objects NetBox
// lacks the outcomes those objects have now that their links have given
// them theirs, such as a manufacturer requested, as Objects gave them
// those comparing gave.
func refreshUnresolved(specs []*model.Spec, objects []compare.Object) error {
	key := func(typ string, identity map[string]model.Value) (string, error) {
		normalized, err := compare.Identity(specs, typ, identity)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(normalized)
		return typ + "\x00" + string(raw), err
	}
	outcomes := make(map[string]compare.Outcome, len(objects))
	for _, o := range objects {
		k, err := key(o.Type, o.Identity)
		if err != nil {
			return fmt.Errorf("compare with NetBox: %s: %w", objectName(o.Type, o.Identity), err)
		}
		// Objects compared come first, then links shown alone, whose
		// NetBox object may share a compared object's identity, as when
		// NetBox holds two objects with it: the compared one's counts.
		if _, ok := outcomes[k]; !ok {
			outcomes[k] = o.Outcome
		}
	}
	for i := range objects {
		for j := range objects[i].Unresolved {
			u := &objects[i].Unresolved[j]
			k, err := key(u.Ref.Type, u.Ref.Key)
			if err != nil {
				return fmt.Errorf("compare with NetBox: %s's %s: %w", objectName(objects[i].Type, objects[i].Identity), u.Field, err)
			}
			if outcome, ok := outcomes[k]; ok {
				u.Outcome = outcome
			}
		}
	}
	return nil
}

// claimable returns, by their index, the groups of definitions that links
// may claim: by default, those any of whose definitions' unique values
// match or collide with a NetBox object, and those that hold a definition a
// link follows, or whose identity, by its key, a link compare shows
// recorded; otherwise every group chosen, which is every group for --all.
func claimable(specs []*model.Spec, groups [][]definitionAt, keys []string, firstAt map[definitionAt]int, matched []compare.Result, lc linksCompared, scope compareScope) ([]int, error) {
	primaries := map[definitionAt]bool{}
	for _, at := range lc.primary {
		primaries[at] = true
	}
	// Links compare doesn't show, such as those of sources not named, bring
	// nothing into scope, though they claim what is in it.
	recorded := map[string]bool{}
	for _, l := range lc.all {
		if !lc.shown[l.ID] {
			continue
		}
		identity, err := linkIdentity(specs, l)
		if err != nil {
			return nil, err
		}
		k, err := compare.Key(specs, l.ObjectType, identity)
		if err != nil {
			return nil, fmt.Errorf("link #%d's object: %w", l.ID, err)
		}
		recorded[k] = true
	}
	var of []int
	for g, ds := range groups {
		if _, chosen := firstAt[ds[0]]; !chosen {
			continue
		}
		if scope != scopeNetBox || recorded[keys[g]] || slices.ContainsFunc(ds, func(d definitionAt) bool {
			return primaries[d] || matched[firstAt[d]].Outcome != compare.Absent
		}) {
			of = append(of, g)
		}
	}
	return of, nil
}

// matchUniqueValues matches the definitions chosen with NetBox's objects, by
// their unique values, cutting them down first where they were read whole,
// for --all, and checks that a result came for each.
func matchUniqueValues(specs []*model.Spec, first []compare.Definition, observed []compare.Observed, whole bool) ([]compare.Result, error) {
	defs := first
	if whole {
		defs = make([]compare.Definition, len(first))
		for i, d := range first {
			u, err := compare.UniqueValues(specs, d.Definition)
			if err != nil {
				return nil, fmt.Errorf("compare with NetBox: %w", err)
			}
			defs[i] = compare.Definition{Source: d.Source, Definition: u}
		}
	}
	outcomes, err := compare.Compare(specs, defs, observed)
	if err != nil {
		return nil, fmt.Errorf("compare with NetBox: %w", err)
	}
	// Used by position, so checked as checkResults checks the whole
	// definitions' results.
	if len(outcomes) != len(first) {
		return nil, fmt.Errorf("compare with NetBox: %d results for the %d definitions matched", len(outcomes), len(first))
	}
	for i, r := range outcomes {
		if !resultOf(r, first[i]) {
			return nil, fmt.Errorf("compare with NetBox: result %d of those matched is of another definition", i)
		}
	}
	return outcomes, nil
}

// definitionAt is a definition of one of the sources compared: the source,
// by its index among them, and the definition, by its index in the
// source's rows.
type definitionAt struct {
	source, index int
}

// groupDefinitions groups the definitions of the sources read into the
// objects they define, as compare.Group does, from their unique values, and
// returns each object's key (compare.Key).
func groupDefinitions(specs []*model.Spec, compared []sourceCompared) ([][]definitionAt, []string, error) {
	var all []compare.Definition
	var at []definitionAt
	for j, sc := range compared {
		for i := range sc.unique {
			all = append(all, sc.unique[i])
			at = append(at, definitionAt{j, i})
		}
	}
	grouped, keys, err := compare.GroupKeys(specs, all)
	if err != nil {
		return nil, nil, fmt.Errorf("compare with NetBox: %w", err)
	}
	groups := make([][]definitionAt, len(grouped))
	for g, of := range grouped {
		for _, k := range of {
			groups[g] = append(groups[g], at[k])
		}
	}
	return groups, keys, nil
}

// chooseWhole chooses every definition of each object some of whose
// definitions are chosen, keeping each source's chosen in its order.
func chooseWhole(compared []sourceCompared, groups [][]definitionAt) {
	chosen := make([]map[int]bool, len(compared))
	for j, sc := range compared {
		chosen[j] = make(map[int]bool, len(sc.chosen))
		for _, i := range sc.chosen {
			chosen[j][i] = true
		}
	}
	added := false
	for _, g := range groups {
		if !slices.ContainsFunc(g, func(d definitionAt) bool { return chosen[d.source][d.index] }) {
			continue
		}
		for _, d := range g {
			if !chosen[d.source][d.index] {
				chosen[d.source][d.index], added = true, true
			}
		}
	}
	if !added {
		return
	}
	for j := range compared {
		compared[j].chosen = slices.Sorted(maps.Keys(chosen[j]))
	}
}

// chooseWhatNetBoxHas keeps, of the definitions chosen, whose unique values
// are first, matched with NetBox as outcomes, by their place there in
// firstAt, those of the objects some of whose definitions match a NetBox
// object, or collide with one, recording which of them do, and those of the
// objects links claim, by their group.
func chooseWhatNetBoxHas(compared []sourceCompared, groups [][]definitionAt, firstAt map[definitionAt]int, outcomes []compare.Result, claimed map[int][]store.Link) {
	matched := make([]map[int]bool, len(compared))
	for j := range compared {
		sc := &compared[j]
		matched[j] = make(map[int]bool, len(sc.chosen))
		for _, i := range sc.chosen {
			matched[j][i] = outcomes[firstAt[definitionAt{j, i}]].Outcome != compare.Absent
		}
	}
	keep := keepMatched(len(compared), groups, matched, claimed)
	for j := range compared {
		sc := &compared[j]
		kept := sc.chosen[:0]
		sc.matched = nil
		for _, i := range sc.chosen {
			if keep[j][i] {
				kept = append(kept, i)
				sc.matched = append(sc.matched, matched[j][i])
			}
		}
		sc.chosen = kept
	}
}

// keepMatched returns, of n sources, the definitions of the objects some
// of whose definitions are matched, by source and by index, and of those
// links claim, by their group: the objects compared by default.
func keepMatched(n int, groups [][]definitionAt, matched []map[int]bool, claimed map[int][]store.Link) []map[int]bool {
	keep := make([]map[int]bool, n)
	for j := range keep {
		keep[j] = map[int]bool{}
	}
	for g, of := range groups {
		if len(claimed[g]) > 0 || slices.ContainsFunc(of, func(d definitionAt) bool { return matched[d.source][d.index] }) {
			for _, d := range of {
				keep[d.source][d.index] = true
			}
		}
	}
	return keep
}

// dropUnmatched leaves out, by default, the definitions of the objects none
// of whose definitions still to compare matches or collides with a NetBox
// object, and that no link claims, as when the source of the one that did
// couldn't be read whole.
func dropUnmatched(compared []sourceCompared, groups [][]definitionAt, claimed map[int][]store.Link) {
	matched := make([]map[int]bool, len(compared))
	for j, sc := range compared {
		matched[j] = make(map[int]bool, len(sc.chosen))
		for k, i := range sc.chosen {
			matched[j][i] = sc.matched[k]
		}
	}
	keep := keepMatched(len(compared), groups, matched, claimed)
	for j := range compared {
		sc := &compared[j]
		var chosen []int
		var still []bool
		var whole []compare.Definition
		for k, i := range sc.chosen {
			if keep[j][i] {
				chosen, still, whole = append(chosen, i), append(still, sc.matched[k]), append(whole, sc.whole[k])
			}
		}
		sc.chosen, sc.matched, sc.whole = chosen, still, whole
	}
}

// recordedComparison is a definition's comparison, as the database records
// it, and what the counts need of it.
type recordedComparison struct {
	json        json.RawMessage
	outcome     compare.Outcome
	netboxID    int64
	differences int
	inStep      bool
	// rows is where its rows' JSON starts in json.
	rows int
}

// writeComparison writes a definition's comparison as the database records
// it, noting where its rows' JSON starts, which an object of that
// definition alone shares.
func writeComparison(r compare.Result) (recordedComparison, error) {
	out, err := json.Marshal(r)
	if err != nil {
		return recordedComparison{}, fmt.Errorf("write the comparison of %s: %w", objectName(r.Type, r.Identity), err)
	}
	head := r
	head.Rows = nil
	h, err := json.Marshal(head)
	if err != nil {
		return recordedComparison{}, fmt.Errorf("write the comparison of %s: %w", objectName(r.Type, r.Identity), err)
	}
	at, ok := rowsAt(h, out)
	if !ok {
		return recordedComparison{}, fmt.Errorf("write the comparison of %s: its rows aren't its JSON's last field", objectName(r.Type, r.Identity))
	}
	return recordedComparison{json: out, outcome: r.Outcome, netboxID: r.NetBoxID, differences: r.Differences, inStep: r.InStep(), rows: at}, nil
}

// rowsAt returns where the rows' JSON starts in whole, the JSON of something
// whose last field is its rows, given head, its JSON without rows, which
// must end with "rows":[]}; or false.
func rowsAt(head, whole []byte) (int, bool) {
	const empty = `"rows":[]}`
	if !bytes.HasSuffix(head, []byte(empty)) {
		return 0, false
	}
	at := len(head) - len("[]}")
	if !bytes.HasPrefix(whole, head[:at]) || len(whole) < at+2 || whole[at] != '[' || whole[len(whole)-1] != '}' {
		return 0, false
	}
	return at, true
}

// writeObject writes an object as `compare --output json` gives it: its
// rows' JSON taken from its definition's comparison, as recorded, where it
// has the same rows (compare.Object.OwnRows).
func writeObject(o compare.Object, recorded []recordedComparison) (objectOut, error) {
	head := o
	head.Rows = nil
	h, err := json.Marshal(head)
	if err != nil {
		return objectOut{}, fmt.Errorf("write the comparison of %s: %w", objectName(o.Type, o.Identity), err)
	}
	whole, rows := h, []byte(nil)
	if o.OwnRows() {
		rec := recorded[o.Results[0]]
		rows = rec.json[rec.rows : len(rec.json)-1]
	} else if whole, err = json.Marshal(o); err != nil {
		return objectOut{}, fmt.Errorf("write the comparison of %s: %w", objectName(o.Type, o.Identity), err)
	}
	at, ok := rowsAt(h, whole)
	if !ok {
		return objectOut{}, fmt.Errorf("write the comparison of %s: its rows aren't its JSON's last field", objectName(o.Type, o.Identity))
	}
	if rows == nil {
		rows = whole[at : len(whole)-1]
	}
	return objectOut{head: h[:at], rows: rows}, nil
}

// readSource reads what the database holds of a source's last fetched
// version: every definition whole for --all, which compares them all, or
// else cut down to their unique values, which choose what to read whole.
func (a *app) readSource(ctx context.Context, db store.Store, cfg *config.Config, s config.Source, scope compareScope) (sourceRead, error) {
	if scope == scopeAll {
		return a.readLoaded(ctx, db, cfg, s, "")
	}
	return a.readUniqueValues(ctx, db, cfg, s)
}

// choose chooses the definitions of each source to compare, by their index
// in its rows: every one, by default, for matching with NetBox first, and
// with --all; or what --manufacturer and --model name. It returns
// each name given that no source read defines.
//
// A selection compares the manufacturers that --manufacturer names, the
// device types of those manufacturers, or of any, with the models --model
// names, or with any, and the manufacturers of those device types, from
// every source that defines them, as an import of them needs, and as their
// comparisons say what their manufacturers' are. Names count as NetBox would store them: without
// white space at either end, as the specs normalize them.
func (sel compareSelection) choose(specs []*model.Spec, sources []sourceCompared) ([]unknownName, error) {
	if sel.scope() != scopeSelection {
		for j := range sources {
			sc := &sources[j]
			sc.chosen = make([]int, len(sc.rows))
			for i := range sc.rows {
				sc.chosen[i] = i
			}
		}
		return nil, nil
	}
	name, err := normalizer(specs, "dcim.manufacturer", "name")
	if err != nil {
		return nil, err
	}
	modelName, err := normalizer(specs, "dcim.devicetype", "model")
	if err != nil {
		return nil, err
	}
	manufacturers, models := map[string]bool{}, map[string]bool{}
	for _, m := range sel.manufacturers {
		manufacturers[name(m)] = true
	}
	for _, m := range sel.models {
		models[modelName(m)] = true
	}
	// The device types first, in every source, so that their
	// manufacturers are taken from every source that defines them.
	named, found, makers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	take := make([][]bool, len(sources))
	for j, sc := range sources {
		take[j] = make([]bool, len(sc.rows))
		for i, d := range sc.rows {
			maker := name(d.Manufacturer)
			if d.Manufacturer != "" {
				named[maker] = true
			}
			if d.ObjectType != "dcim.devicetype" || len(manufacturers) > 0 && !manufacturers[maker] {
				continue
			}
			m := modelName(d.Model)
			if len(models) > 0 && !models[m] {
				continue
			}
			take[j][i], makers[maker], found[m] = true, true, true
		}
	}
	for j := range sources {
		sc := &sources[j]
		for i, d := range sc.rows {
			if take[j][i] || d.ObjectType == "dcim.manufacturer" && (manufacturers[name(d.Manufacturer)] || makers[name(d.Manufacturer)]) {
				sc.chosen = append(sc.chosen, i)
			}
		}
	}
	var unknown []unknownName
	of := slices.Sorted(maps.Keys(manufacturers))
	for _, m := range of {
		if !named[m] {
			unknown = append(unknown, unknownName{flag: "manufacturer", name: m})
		}
	}
	for _, m := range slices.Sorted(maps.Keys(models)) {
		if !found[m] {
			unknown = append(unknown, unknownName{flag: "model", name: m, of: of})
		}
	}
	return unknown, nil
}

// unknownName is a name given to --manufacturer or --model, as NetBox would
// store it, that no source read defines.
type unknownName struct {
	// flag is manufacturer or model, and of, for a model, the
	// manufacturers --manufacturer names, sorted.
	flag, name string
	of         []string
}

func (u unknownName) message() string {
	if u.flag == "manufacturer" {
		return "no source read defines the manufacturer " + strconv.Quote(u.name)
	}
	msg := "no source read defines a device type with the model " + strconv.Quote(u.name)
	// Whole, unlike format.Quote, since they may be what was mistyped.
	quoted := make([]string, len(u.of))
	for i, m := range u.of {
		quoted[i] = strconv.Quote(m)
	}
	switch len(quoted) {
	case 0:
	case 1:
		msg += " of the manufacturer " + quoted[0]
	default:
		msg += " of the manufacturer " + strings.Join(quoted[:len(quoted)-1], ", ") + " or " + quoted[len(quoted)-1]
	}
	return msg
}

// normalizer returns a function that gives text as NetBox would store it in
// a field of a type, as its spec normalizes it. It fails if the spec has
// no such text field, rather than match names otherwise than NetBox would.
func normalizer(specs []*model.Spec, typ, field string) (func(string) string, error) {
	s := model.SpecOf(specs, typ)
	if s == nil || s.Field(field) == nil || s.Field(field).Kind != model.KindString {
		return nil, fmt.Errorf("TrueUp has no spec of a %s's %s as text", typeName(typ), field)
	}
	f := s.Field(field)
	return func(text string) string {
		if v, ok := f.Normalize(model.String(text)).(model.String); ok {
			return string(v)
		}
		return text
	}, nil
}

// readChosen reads the definitions chosen of a source whole. They must be
// those of the load whose unique values were read: if the source was
// loaded again meanwhile, such as by a fetch from another process, it
// returns a sourceProblem.
func readChosen(ctx context.Context, db store.Store, specs []*model.Spec, sc *sourceCompared) error {
	if len(sc.chosen) == 0 {
		return nil
	}
	ids := make([]int64, len(sc.chosen))
	for k, i := range sc.chosen {
		ids[k] = sc.rows[i].ID
	}
	read, err := db.DefinitionsByID(ctx, sc.row.Name, ids)
	if errors.Is(err, store.ErrNotFound) {
		return sourceProblem{errors.New("the source was removed while it was compared, by a fetch whose configuration lacks it")}
	}
	if err != nil {
		return err
	}
	if !read.LoadedBy(sc.status.Loaded, sc.status.LoadedAt) {
		return sourceProblem{errors.New("the source was fetched or loaded again while it was compared: compare again")}
	}
	byID := make(map[int64]store.Definition, len(read.Definitions))
	for _, d := range read.Definitions {
		byID[d.ID] = d
	}
	sc.whole = make([]compare.Definition, len(sc.chosen))
	for k, i := range sc.chosen {
		d, ok := byID[sc.rows[i].ID]
		if !ok || d.DefinitionKey != sc.rows[i].DefinitionKey {
			return fmt.Errorf("source %s: the database doesn't give definition #%d, %s, of the load it holds", sc.row.Name, sc.rows[i].ID, sc.rows[i].DefinitionKey)
		}
		def, err := format.UnmarshalDefinition(specs, d.JSON)
		if err != nil {
			return sourceProblem{fmt.Errorf("TrueUp can't read back %s, though it read its unique values; please report it: %w", d.DefinitionKey, err)}
		}
		sc.whole[k] = compare.Definition{Source: sc.row.Name, Definition: def}
	}
	return nil
}

// checkResults checks that Compare gave a result for each definition
// compared of the sources read, in their order, with an outcome it knows,
// compared as the link claiming its object has it, and by default, unless
// it was compared with a linked object, absent exactly where its unique
// values matched nothing in NetBox, as for another definition of an object
// NetBox has; before any source's comparisons are recorded.
func checkResults(compared []sourceCompared, results []compare.Result, scope compareScope) error {
	for _, sc := range compared {
		if sc.row.Version == nil {
			continue
		}
		if len(sc.chosen) != len(sc.whole) || scope == scopeNetBox && len(sc.matched) != len(sc.chosen) {
			return fmt.Errorf("compare with NetBox: source %s has %d definitions chosen, %d read and %d matched; please report it", sc.row.Name, len(sc.chosen), len(sc.whole), len(sc.matched))
		}
		if len(results) < len(sc.whole) {
			return fmt.Errorf("compare with NetBox: %d results for the %d definitions of source %s", len(results), len(sc.whole), sc.row.Name)
		}
		for i, d := range sc.whole {
			r := results[i]
			if !resultOf(r, d) {
				return fmt.Errorf("compare with NetBox: result %d of source %s is of another definition", i, sc.row.Name)
			}
			key := sc.rows[sc.chosen[i]].DefinitionKey
			switch r.Outcome {
			case compare.Candidate, compare.Conflict, compare.Linked, compare.Missing:
			case compare.Absent:
			default:
				return fmt.Errorf("compare with NetBox: the comparison of %s has the outcome %q", key, r.Outcome)
			}
			f := sc.flags[sc.chosen[i]]
			if r.Claimed != f.claimed || r.Primary != f.primary || r.Linked != (f.linked != 0) || f.linked != 0 && r.NetBoxID != f.linked {
				return fmt.Errorf("compare with NetBox: %s wasn't compared as the link claiming its object has it; please report it", key)
			}
			// A definition compared with a linked object, by its ID, matches
			// what its unique values matched only where they agree.
			if scope == scopeNetBox && !r.Linked && sc.matched[i] == (r.Outcome == compare.Absent) {
				return fmt.Errorf("compare with NetBox: %s is %s, though its unique values matched %s; please report it",
					key, r.Outcome, map[bool]string{true: "NetBox", false: "nothing in NetBox"}[sc.matched[i]])
			}
		}
		results = results[len(sc.whole):]
	}
	if len(results) > 0 {
		return fmt.Errorf("compare with NetBox: %d results of no definition", len(results))
	}
	return nil
}

// resultOf reports whether r is the result of comparing d: of its type,
// source, file and identity, which tells a source's derived definitions,
// which have no file, apart.
func resultOf(r compare.Result, d compare.Definition) bool {
	if r.Type != d.Object.Type || len(r.Columns) == 0 || r.Columns[0].Source != d.Source || r.Columns[0].Path != d.Path || len(r.Identity) != len(d.Identity) {
		return false
	}
	for name, v := range d.Identity {
		if w, ok := r.Identity[name]; !ok || v == nil || w == nil || !model.Equal(v, w) {
			return false
		}
	}
	return true
}

func (a *app) failSource(row *compareSourceJSON, msg string) {
	row.OK, row.Error = false, &msg
	a.logger.Warn("can't compare source", "source", row.Name, "error", msg)
}

// differing returns the rows that differ, in a slice of their own, so that
// the others can be let go: all that text output shows.
func differing(rows []compare.Row) []compare.Row {
	var out []compare.Row
	for _, row := range rows {
		if row.Differs {
			out = append(out, row)
		}
	}
	return out
}

// recordComparisons records one source's comparisons, as the latest of
// their definitions, against the load whose definitions were read. Every
// scope but a selection looked at every definition, so its run is whole:
// the source's other comparisons are removed.
func recordComparisons(ctx context.Context, db store.Store, sc sourceCompared, scope compareScope, recorded []recordedComparison, run compareJSON) error {
	rec := store.ComparisonRun{
		Source:        sc.row.Name,
		Loaded:        sc.status.Loaded,
		LoadedAt:      sc.status.LoadedAt,
		ComparedAt:    run.ComparedAt,
		NetBoxURL:     run.NetBox.URL,
		NetBoxVersion: run.NetBox.Version,
		Whole:         scope != scopeSelection,
	}
	if b := run.NetBox.Branch; b != nil {
		rec.Branch = &store.Branch{SchemaID: b.SchemaID, Name: b.Name, NetBoxID: b.ID}
	}
	for i, r := range recorded {
		rec.Comparisons = append(rec.Comparisons, store.Comparison{
			DefinitionID: sc.rows[sc.chosen[i]].ID, Outcome: string(r.outcome), NetBoxID: r.netboxID, Differences: r.differences, Result: r.json,
		})
	}
	return db.RecordComparisons(ctx, rec)
}

// readStandalone reads the NetBox objects that stand on their own, which the
// definitions could match or collide with: every manufacturer, since a
// manufacturer's name and slug are each unique among all of them, and the
// device types of the manufacturers that the definitions name and NetBox
// has, since both of a device type's uniqueness rules include its
// manufacturer. The definitions may be cut down to their unique values.
// Each object is read through its spec, and one that can't be is an error,
// since leaving it out would make what it is show as absent.
func readStandalone(ctx context.Context, c *netbox.Client, specs []*model.Spec, defs []compare.Definition, etags *etagsRead) ([]compare.Observed, error) {
	manufacturer, deviceType := model.SpecOf(specs, "dcim.manufacturer"), model.SpecOf(specs, "dcim.devicetype")
	if manufacturer == nil || deviceType == nil {
		return nil, errors.New("TrueUp has no spec of manufacturers or device types")
	}
	var observed []compare.Observed
	decode := func(s *model.Spec) func(json.RawMessage) error {
		return func(raw json.RawMessage) error {
			id, obj, err := s.DecodeAPI(specs, raw)
			if err != nil {
				return fmt.Errorf("NetBox's answer can't be read: %w", err)
			}
			if err := etags.add(s.Type, id, raw); err != nil {
				return err
			}
			observed = append(observed, compare.Observed{ID: id, Object: obj})
			return nil
		}
	}
	if err := c.List(ctx, manufacturer.Endpoint, fieldsQuery(manufacturer), decode(manufacturer)); err != nil {
		return nil, readError(manufacturer, err)
	}

	// The manufacturers the definitions refer to, as the comparison will
	// resolve them.
	ids, err := compare.Referenced(specs, defs, observed, manufacturer.Type)
	if err != nil {
		return nil, fmt.Errorf("compare with NetBox: %w", err)
	}
	if len(ids) > 0 {
		if err := c.ListByParent(ctx, deviceType.Endpoint, "manufacturer", ids, fieldsQuery(deviceType), decode(deviceType)); err != nil {
			return nil, readListingError(deviceType, manufacturer, err)
		}
	}
	return observed, nil
}

// readChildrenOf reads the component templates of each device type, among
// the objects observed, that the definitions match, as the comparison will
// match them; of no others, which nothing compares. It returns them, and
// which device types' templates were read.
func readChildrenOf(ctx context.Context, c *netbox.Client, specs []*model.Spec, defs []compare.Definition, observed []compare.Observed, etags *etagsRead) ([]compare.Observed, map[string]map[int64]bool, error) {
	deviceType := model.SpecOf(specs, "dcim.devicetype")
	if deviceType == nil {
		return nil, nil, errors.New("TrueUp has no spec of device types")
	}
	matched, err := compare.Matched(specs, defs, observed, deviceType.Type)
	if err != nil {
		return nil, nil, fmt.Errorf("compare with NetBox: %w", err)
	}
	childrenRead := map[string]map[int64]bool{deviceType.Type: {}}
	for _, id := range matched {
		childrenRead[deviceType.Type][id] = true
	}
	if len(matched) == 0 {
		return nil, childrenRead, nil
	}
	children, err := readChildren(ctx, c, specs, deviceType, matched, etags)
	if err != nil {
		return nil, nil, err
	}
	return children, childrenRead, nil
}

// readChildren reads the children of the objects of type parent with IDs
// ids, a collection at a time, all at once, as each listing waits on its own
// requests; the client's cap on requests in flight still holds. The first
// listing that fails stops the others, and is the error returned. The
// children come in the collections' order.
func readChildren(ctx context.Context, c *netbox.Client, specs []*model.Spec, parent *model.Spec, ids []int64, etags *etagsRead) ([]compare.Observed, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Every collection's spec, before any listing starts.
	of := make([]*model.Spec, len(parent.Children))
	for i, col := range parent.Children {
		s := model.SpecOf(specs, col.Type)
		if s == nil || s.Endpoint == "" {
			return nil, fmt.Errorf("TrueUp can't read the %s of %ss from NetBox", col.Name, typeName(parent.Type))
		}
		of[i] = s
	}
	read := make([][]compare.Observed, len(parent.Children))
	var (
		mu     sync.Mutex
		failed error
		wg     sync.WaitGroup
	)
	for i, col := range parent.Children {
		s := of[i]
		wg.Go(func() {
			err := c.ListByParent(ctx, s.Endpoint, col.Parent, ids, fieldsQuery(s), func(raw json.RawMessage) error {
				id, obj, err := s.DecodeAPI(specs, raw)
				if err != nil {
					return fmt.Errorf("NetBox's answer can't be read: %w", err)
				}
				if err := etags.add(s.Type, id, raw); err != nil {
					return err
				}
				read[i] = append(read[i], compare.Observed{ID: id, Object: obj})
				return nil
			})
			if err != nil {
				mu.Lock()
				defer mu.Unlock()
				if failed == nil {
					failed = readListingError(s, parent, err)
					cancel()
				}
			}
		})
	}
	wg.Wait()
	if failed != nil {
		return nil, failed
	}
	return slices.Concat(read...), nil
}

// fieldsQuery asks NetBox for an object's ID, the fields its spec
// describes and its nested collections, such as a front port template's
// mappings, and when it was last updated and created, which its ETag is made
// of (netbox.ETagOf), and nothing else. NetBox leaves out a name it doesn't
// know, which DecodeAPI then reports, and gives a nested collection's
// children whole, which DecodeAPI reads as the children's spec says.
func fieldsQuery(s *model.Spec) url.Values {
	names := []string{"id", "last_updated", "created"}
	for _, f := range s.Fields {
		if f.Ref != nil && f.Ref.Shape == model.ShapeTypeAndID {
			names = append(names, f.Ref.TypeField, f.Ref.IDField)
			continue
		}
		names = append(names, f.Name)
	}
	for _, col := range s.Children {
		if col.Nested {
			names = append(names, col.Name)
		}
	}
	return url.Values{"fields": {strings.Join(names, ",")}}
}

// readListingError is readError for a listing of the objects of type s
// that belong to some objects of type parent. NetBox refuses such a listing
// when one of those parents no longer exists (a ModelMultipleChoiceFilter,
// such as DeviceTypeComponentFilterSet.device_type_id in
// dcim/filtersets.py), as when it is deleted while TrueUp reads NetBox, so
// a refusal says to compare again.
func readListingError(s, parent *model.Spec, err error) error {
	if se, ok := errors.AsType[*netbox.StatusError](err); ok && se.StatusCode == http.StatusBadRequest && se.FromNetBox() {
		return fmt.Errorf("read %s from NetBox: %w; if a %s was deleted while TrueUp read NetBox, compare again", s.Type, err, typeName(parent.Type))
	}
	return readError(s, err)
}

// readError says what reading an object type from NetBox failed on, and
// for a token that can't read it, what to do.
func readError(s *model.Spec, err error) error {
	if se, ok := errors.AsType[*netbox.StatusError](err); ok && se.StatusCode == http.StatusForbidden && se.FromNetBox() {
		return fmt.Errorf("the token can't read %s (%w): grant its user the view permission on it; 'netbox-trueup-ai netbox check' lists what it can read", s.Type, err)
	}
	return fmt.Errorf("read %s from NetBox: %w", s.Type, err)
}

func writeCompareText(w io.Writer, r compareJSON) error {
	var b strings.Builder
	fmt.Fprintf(&b, "NetBox:  %s, release %s%s\n\n", cell(r.NetBox.URL), cell(r.NetBox.Version), targetText(r))
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SOURCE\tREF\tVERSION\tCOMPARED\tIN STEP\tDIFFERING\tABSENT\tCONFLICTS\tMISSING\tINVALID\tWARNINGS")
	for _, s := range r.Sources {
		if s.Version == nil {
			_, _ = fmt.Fprintf(tw, "%s\t-\t-\t-\t-\t-\t-\t-\t-\t-\t-\n", s.Name)
			continue
		}
		warnings := 0
		for _, p := range s.Problems {
			if p.Severity == string(format.Warning) {
				warnings++
			}
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\n", s.Name, cell(*s.Ref), cell(*s.Version),
			s.Compared, s.InStep, s.Differing, s.Absent, s.Conflicts, s.Missing, s.InvalidFiles, warnings)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	if r.Counts.Compared > 0 {
		b.WriteString("\n" + countsText(r.Counts) + "\n")
	}
	if line := notComparedText(r); line != "" {
		b.WriteString("\n" + line + "\n")
	}

	// A line for each object not in step, and one for each of its
	// definitions after the first.
	var notInStep []compare.Object
	for _, o := range r.objects {
		if !o.InStep() {
			notInStep = append(notInStep, o)
		}
	}
	if len(notInStep) > 0 {
		b.WriteString("\n")
		tw = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "OUTCOME\tTYPE\tMANUFACTURER\tMODEL\tNETBOX\tDIFFERENCES\tSOURCE\tFROM")
		for _, o := range notInStep {
			manufacturer, modelName := identityCells(o.Type, o.Identity)
			netboxID, differences := "-", "-"
			if o.NetBoxID != 0 {
				netboxID = "#" + strconv.FormatInt(o.NetBoxID, 10)
			}
			// An orphaned object's definitions manage nothing.
			if o.HasNetBoxColumn() && len(o.Definitions) > 0 && o.Outcome != compare.Orphaned || o.Differences > 0 {
				differences = strconv.Itoa(o.Differences)
			}
			object := []string{string(o.Outcome), typeName(o.Type), cell(manufacturer), cell(modelName), netboxID, differences}
			defs := definitionColumns(o)
			if len(defs) == 0 {
				// A link shown alone, which no definition compared defines.
				_, _ = fmt.Fprintln(tw, strings.Join(append(object, "-", "-"), "\t"))
			}
			for c, d := range defs {
				if c > 0 {
					object = []string{"", "", "", "", "", ""}
				}
				_, _ = fmt.Fprintln(tw, strings.Join(append(object, d.Source, cell(fromText(d))), "\t"))
			}
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}

	var conflicts, orphaned, missing []string
	specs := dcim.Specs()
	for k, o := range r.objects {
		var links []store.Link
		if k < len(r.links) {
			links = r.links[k]
		}
		switch o.Outcome {
		case compare.Conflict:
			reasons := conflictText(o)
			if len(links) > 1 {
				reasons = append([]string{twoLinksText(links, r.orphaned)}, reasons...)
			}
			conflicts = append(conflicts, "  "+cell(objectName(o.Type, o.Identity)+": "+strings.Join(reasons, "; ")))
		case compare.Orphaned:
			orphaned = append(orphaned, "  "+cell(orphanedText(specs, o, links)))
		case compare.Missing:
			missing = append(missing, "  "+cell(missingText(specs, o, links)))
		case compare.Candidate, compare.Absent, compare.Linked, compare.Requested:
		}
	}
	if len(conflicts) > 0 {
		b.WriteString("\nConflicts:\n" + strings.Join(conflicts, "\n") + "\n")
	}
	if len(orphaned) > 0 {
		b.WriteString("\nOrphaned:\n" + strings.Join(orphaned, "\n") + "\n")
	}
	if len(missing) > 0 {
		b.WriteString("\nMissing:\n" + strings.Join(missing, "\n") + "\n")
	}

	first := true
	for k, o := range r.objects {
		if o.Differences == 0 {
			continue
		}
		if first {
			b.WriteString("\nDifferences:\n")
			first = false
		}
		defs := definitionColumns(o)
		where := make([]string, len(defs))
		for c, d := range defs {
			where[c] = definitionText(d)
		}
		heading := objectName(o.Type, o.Identity)
		if o.HasNetBoxColumn() {
			heading += ", NetBox #" + strconv.FormatInt(o.NetBoxID, 10)
		}
		heading += ", in " + format.List(where)
		if k < len(r.links) && len(r.links[k]) == 1 {
			heading += followedText(o, r.links[k][0])
		}
		fmt.Fprintf(&b, "  %s:\n", cell(heading))
		tw = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		header := append([]string{"    FIELD"}, columnNames(defs)...)
		if o.HasNetBoxColumn() {
			header = append(header, "NETBOX")
		}
		_, _ = fmt.Fprintln(tw, strings.Join(header, "\t"))
		for _, row := range o.Rows {
			if !row.Differs || !row.Managed {
				continue
			}
			cells := []string{"    " + cell(row.Path.String())}
			for _, v := range row.Cells {
				text := valueText(v)
				if isChildRow(row) {
					text = presenceText(v)
				}
				cells = append(cells, cell(text))
			}
			_, _ = fmt.Fprintln(tw, strings.Join(cells, "\t"))
		}
		if err := tw.Flush(); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}

	var onlyNetBox []string
	for _, o := range r.objects {
		var children []string
		for _, row := range o.Rows {
			if onlyInNetBox(o, row) {
				c := row.Path.String()
				if row.NetBoxID != 0 {
					c += " (#" + strconv.FormatInt(row.NetBoxID, 10) + ")"
				}
				if p := o.Primary(); p >= 0 && definedBesides(row, p) {
					c += " (not in " + definitionText(o.Columns[p]) + ", which its link follows)"
				}
				children = append(children, c)
			}
		}
		if len(children) > 0 {
			onlyNetBox = append(onlyNetBox, fmt.Sprintf("  %s, NetBox #%d: %s", cell(objectName(o.Type, o.Identity)), o.NetBoxID, cell(strings.Join(children, ", "))))
		}
	}
	if len(onlyNetBox) > 0 {
		b.WriteString("\nOnly in NetBox, which TrueUp leaves as they are:\n" + strings.Join(onlyNetBox, "\n") + "\n")
	}

	sources := make([]sourceProblems, len(r.Sources))
	var errs []string
	for k, s := range r.Sources {
		sources[k] = sourceProblems{name: s.Name, problems: s.Problems}
		if s.Error != nil {
			errs = append(errs, "  "+s.Name+": "+cell(*s.Error))
		}
	}
	writeProblems(&b, r.Warnings, sources)
	if len(errs) > 0 {
		b.WriteString("\nErrors:\n" + strings.Join(errs, "\n") + "\n")
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// targetText names, with netbox.branching on, the target compared: main, or
// the branch read through.
func targetText(r compareJSON) string {
	switch {
	case r.NetBox.Branch != nil:
		return fmt.Sprintf(", branch %s (%s)", strconv.Quote(r.NetBox.Branch.Name), r.NetBox.Branch.SchemaID)
	case r.branching:
		return ", main"
	default:
		return ""
	}
}

// countsText says how many objects were compared, by outcome: with how
// many of them links and requests claim, and the outcomes those alone have,
// where any does.
func countsText(c compareCountsJSON) string {
	objects := "objects"
	if c.Compared == 1 {
		objects = "object"
	}
	if c.Managed == 0 && c.Requested == 0 && c.Orphaned == 0 && c.Missing == 0 {
		return fmt.Sprintf("%d %s compared: %d in step, %d differing, %d absent, %d in conflict.", c.Compared, objects, c.InStep, c.Differing, c.Absent, c.Conflicts)
	}
	return fmt.Sprintf("%d %s compared, %d managed: %d in step, %d differing, %d absent, %d requested, %d in conflict, %d orphaned, %d missing.",
		c.Compared, objects, c.Managed, c.InStep, c.Differing, c.Absent, c.Requested, c.Conflicts, c.Orphaned, c.Missing)
}

// definitionColumns returns an object's definitions' columns.
func definitionColumns(o compare.Object) []compare.Column {
	return slices.DeleteFunc(slices.Clone(o.Columns), func(c compare.Column) bool { return c.Kind != compare.DefinitionColumn })
}

// columnNames heads a column for each definition with its source's name,
// numbered where a source defines the object more than once.
func columnNames(defs []compare.Column) []string {
	count := map[string]int{}
	for _, d := range defs {
		count[d.Source]++
	}
	seen := map[string]int{}
	names := make([]string, len(defs))
	for c, d := range defs {
		names[c] = cell(d.Source)
		if count[d.Source] > 1 {
			seen[d.Source]++
			names[c] += " (" + strconv.Itoa(seen[d.Source]) + ")"
		}
	}
	return names
}

// conflictText says why an object is a conflict: a source defining it more
// than once, each definition's collisions and ambiguous references,
// prefixed by the definition, and its clashes with other objects, prefixed
// by the definitions that clash where the object has several.
func conflictText(o compare.Object) []string {
	var parts []string
	defs := definitionColumns(o)
	for _, src := range o.DuplicatedIn {
		// In an object a link claims, only the source it follows decides.
		if o.Claimed && (o.Primary() < 0 || defs[o.Primary()].Source != src) {
			continue
		}
		var files []string
		for _, d := range defs {
			if d.Source == src {
				files = append(files, fromText(d))
			}
		}
		times := "twice"
		if len(files) > 2 {
			times = strconv.Itoa(len(files)) + " times"
		}
		parts = append(parts, fmt.Sprintf("%s defines it %s, in %s", src, times, format.List(files)))
	}
	// Each reason once, after the definitions that give it, such as
	// NetBox's children sharing a key, which every definition finds.
	var reasons []string
	givenBy := map[string][]string{}
	for c, d := range o.Definitions {
		// In an object a link claims, only its primary's collisions make it
		// a conflict: the others' are in their own columns.
		if o.Claimed && c != o.Primary() {
			continue
		}
		for _, p := range collisionText(o.Type, d) {
			if givenBy[p] == nil {
				reasons = append(reasons, p)
			}
			givenBy[p] = append(givenBy[p], definitionText(d.Columns[0]))
		}
	}
	var by []string
	byDefinitions := map[string][]string{}
	for _, p := range reasons {
		who := format.List(givenBy[p])
		if byDefinitions[who] == nil {
			by = append(by, who)
		}
		byDefinitions[who] = append(byDefinitions[who], p)
	}
	for _, who := range by {
		parts = append(parts, who+": "+strings.Join(byDefinitions[who], "; "))
	}
	for _, clash := range o.Clashes {
		prefix := ""
		if len(o.Definitions) > 1 {
			var mine []string
			for _, c := range clash.Columns {
				mine = append(mine, definitionText(defs[c]))
			}
			prefix = format.List(mine) + ": "
		}
		var with, values []string
		for _, w := range clash.With {
			with = append(with, fmt.Sprintf("%s (%s, %s)", objectName(w.Type, w.Identity), w.Column.Source, fromText(w.Column)))
		}
		for _, f := range clash.Rule {
			values = append(values, "the "+f+" "+clashValueText(clash.Values[f]))
		}
		all := "both"
		if len(with) > 1 {
			all = "all"
		}
		parts = append(parts, fmt.Sprintf("%sit and %s would %s have %s, which NetBox keeps unique", prefix, format.List(with), all, format.List(values)))
	}
	return parts
}

// clashValueText writes a value a clash is over: a reference by its name.
func clashValueText(v model.Value) string {
	if ref, ok := v.(model.Reference); ok && len(ref.Key) > 0 {
		return strconv.Quote(text(ref))
	}
	return valueText(v)
}

// collisionText says what a definition of an object of type typ collides
// with in NetBox: references NetBox has several objects for, NetBox's
// objects that share another unique value, and NetBox's children that share
// a key.
func collisionText(typ string, r compare.Result) []string {
	var parts []string
	for _, u := range r.Unresolved {
		if len(u.Candidates) == 0 {
			continue
		}
		ids := make([]string, len(u.Candidates))
		for i, id := range u.Candidates {
			ids[i] = "#" + strconv.FormatInt(id, 10)
		}
		parts = append(parts, fmt.Sprintf("its %s, %s, could be any of NetBox's %ss %s, which NetBox should keep unique",
			u.Field, strconv.Quote(text(u.Ref)), typeName(u.Ref.Type), strings.Join(ids, ", ")))
	}
	twice := map[string][]string{}
	var where []string
	for _, c := range r.Collisions {
		if len(c.Path) > 0 {
			p := c.Path.String()
			if twice[p] == nil {
				where = append(where, p)
			}
			// A nested child, such as a front port's mapping, has no
			// NetBox ID.
			id := ""
			if c.ID != 0 {
				id = "#" + strconv.FormatInt(c.ID, 10)
			}
			twice[p] = append(twice[p], id)
			continue
		}
		verb := "matches"
		if len(c.Rule) > 1 {
			verb = "match"
		}
		parts = append(parts, fmt.Sprintf("its %s %s NetBox's %s #%d, %s",
			strings.Join(c.Rule, " and "), verb, typeName(typ), c.ID, identityText(typ, c.Identity)))
	}
	for _, p := range where {
		times, none := "twice", "neither"
		if n := len(twice[p]); n > 2 {
			times, none = strconv.Itoa(n)+" times", "none"
		}
		as := ""
		if ids := slices.DeleteFunc(twice[p], func(id string) bool { return id == "" }); len(ids) > 0 {
			as = ", as " + strings.Join(ids, ", ")
		}
		parts = append(parts, fmt.Sprintf("NetBox's #%d has %s %s%s, which NetBox should keep unique, so %s is compared",
			r.NetBoxID, p, times, as, none))
	}
	return parts
}

// notComparedText says how many definitions NetBox hasn't got weren't
// compared, by default, or is "".
func notComparedText(r compareJSON) string {
	if r.Scope != scopeNetBox {
		return ""
	}
	n := 0
	for _, s := range r.Sources {
		if s.Version != nil {
			n += s.Definitions - s.Compared
		}
	}
	switch n {
	case 0:
		return ""
	case 1:
		return "1 definition NetBox hasn't got wasn't compared: --all compares every definition, and --manufacturer or --model those named."
	}
	return fmt.Sprintf("%d definitions NetBox hasn't got weren't compared: --all compares every definition, and --manufacturer or --model those named.", n)
}

func typeName(typ string) string {
	if name := typeNames[typ]; name != "" {
		return name
	}
	return typ
}

// identityCells returns an object's manufacturer and model for a table, or
// "-" where it has none.
func identityCells(typ string, identity map[string]model.Value) (manufacturer, modelName string) {
	if typ == "dcim.manufacturer" {
		return text(identity["name"]), "-"
	}
	return text(identity["manufacturer"]), text(identity["model"])
}

// identityText names an object by its identity, such as Dell "PowerEdge
// R640" for a device type.
func identityText(typ string, identity map[string]model.Value) string {
	manufacturer, modelName := identityCells(typ, identity)
	if typ == "dcim.manufacturer" {
		return strconv.Quote(manufacturer)
	}
	return manufacturer + " " + strconv.Quote(modelName)
}

// objectName names an object by its type and identity, such as device type
// Dell "PowerEdge R640".
func objectName(typ string, identity map[string]model.Value) string {
	return typeName(typ) + " " + identityText(typ, identity)
}

// definitionText names a definition by its source and where it comes from,
// such as devicetype-library (device-types/Dell/PowerEdge-R640.yaml).
func definitionText(c compare.Column) string {
	return c.Source + " (" + fromText(c) + ")"
}

// fromText says where a definition comes from: its file, or how many files
// it is derived from.
func fromText(c compare.Column) string {
	switch {
	case c.Path != "":
		return c.Path
	case len(c.DerivedFrom) == 1:
		return "1 file"
	case len(c.DerivedFrom) > 1:
		return fmt.Sprintf("%d files", len(c.DerivedFrom))
	}
	return "-"
}

// valueText writes a value for the differences' table: text and choices
// quoted, a reference by its name and ID, and "not set" for a field a
// version leaves out.
func valueText(v model.Value) string {
	switch v := v.(type) {
	case nil:
		return "not set"
	case model.Reference:
		if len(v.Key) == 0 {
			// By its ID alone, such as a template's reference to one that
			// isn't another of its device type's.
			return fmt.Sprintf("#%d", v.ID)
		}
		name := strconv.Quote(text(v))
		if v.ID != 0 {
			return fmt.Sprintf("%s (#%d)", name, v.ID)
		}
		return name
	}
	return v.String()
}

// isChildRow reports whether a row says which versions have a child, as its
// path ends at the child's key, rather than holding a field.
func isChildRow(row compare.Row) bool {
	return len(row.Path) > 0 && row.Path[len(row.Path)-1].Key != nil
}

// presenceText writes a child row's cell: whether that version has the
// child, or "-" where it hasn't the child's parent either.
func presenceText(v model.Value) string {
	if v == nil {
		return "-"
	}
	if b, ok := v.(model.Boolean); ok && bool(b) {
		return "present"
	}
	return "missing"
}

// writeCompareJSON writes the result as writeJSON does, a field and an
// object at a time, so that the document, which runs to hundreds of
// megabytes for the whole of devicetype-library, is never held in memory
// whole on top of the objects it is made of. It names compareJSON's fields
// itself: TestCompareJSONIsWrittenAsWriteJSONWould fails when they differ
// from what writeJSON writes, as a new field would.
func writeCompareJSON(w io.Writer, r compareJSON) error {
	bw := bufio.NewWriterSize(w, 1<<16)
	var indented, whole bytes.Buffer
	// value writes v's JSON as writeJSON would, at an indent of prefix.
	value := func(v any, prefix string) error {
		raw, ok := v.(json.RawMessage)
		if o, isObject := v.(objectOut); isObject {
			// Whole, in a buffer used again for each object.
			whole.Reset()
			whole.Write(o.head)
			whole.Write(o.rows)
			whole.WriteByte('}')
			raw, ok = whole.Bytes(), true
		}
		if !ok {
			var b bytes.Buffer
			enc := json.NewEncoder(&b)
			enc.SetEscapeHTML(false)
			if err := enc.Encode(v); err != nil {
				return err
			}
			raw = bytes.TrimSuffix(b.Bytes(), []byte("\n"))
		}
		indented.Reset()
		if err := json.Indent(&indented, raw, prefix, "  "); err != nil {
			return err
		}
		_, err := bw.Write(indented.Bytes())
		return err
	}
	text := func(s string) error {
		_, err := bw.WriteString(s)
		return err
	}
	err := func() error {
		if err := text("{\n"); err != nil {
			return err
		}
		for _, f := range []struct {
			name  string
			value any
		}{{"ok", r.OK}, {"scope", r.Scope}, {"netbox", r.NetBox}, {"compared_at", r.ComparedAt}, {"sources", r.Sources}, {"counts", r.Counts}} {
			if err := text("  " + strconv.Quote(f.name) + ": "); err != nil {
				return err
			}
			if err := value(f.value, "  "); err != nil {
				return err
			}
			if err := text(",\n"); err != nil {
				return err
			}
		}
		switch {
		case r.Objects == nil:
			if err := text("  \"objects\": null,\n"); err != nil {
				return err
			}
		case len(r.Objects) == 0:
			if err := text("  \"objects\": [],\n"); err != nil {
				return err
			}
		default:
			if err := text("  \"objects\": [\n"); err != nil {
				return err
			}
			for i, o := range r.Objects {
				if err := text("    "); err != nil {
					return err
				}
				if err := value(o, "    "); err != nil {
					return err
				}
				sep := ",\n"
				if i == len(r.Objects)-1 {
					sep = "\n"
				}
				if err := text(sep); err != nil {
					return err
				}
			}
			if err := text("  ],\n"); err != nil {
				return err
			}
		}
		if err := text("  \"warnings\": "); err != nil {
			return err
		}
		if err := value(r.Warnings, "  "); err != nil {
			return err
		}
		if err := text("\n}\n"); err != nil {
			return err
		}
		return bw.Flush()
	}()
	if err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// sourceProblems are a source's problems.
type sourceProblems struct {
	name     string
	problems []problemJSON
}

// writeProblems writes the warnings, with the sources', then the sources'
// invalid files, as compare and plan print them, and says whether it wrote
// any.
func writeProblems(b *strings.Builder, warnings []warningJSON, sources []sourceProblems) bool {
	var warned, invalid []string
	for _, w := range warnings {
		warned = append(warned, "  "+cell(w.Message))
	}
	for _, s := range sources {
		for _, p := range s.problems {
			line := "  " + s.name + ": " + cell(problemText(p))
			if p.Severity == string(format.Warning) {
				warned = append(warned, line)
			} else if p.Severity == string(format.Error) {
				invalid = append(invalid, line)
			}
		}
	}
	if len(warned) > 0 {
		b.WriteString("\nWarnings:\n" + strings.Join(warned, "\n") + "\n")
	}
	if len(invalid) > 0 {
		b.WriteString("\nInvalid files:\n" + strings.Join(invalid, "\n") + "\n")
	}
	return len(warned)+len(invalid) > 0
}
