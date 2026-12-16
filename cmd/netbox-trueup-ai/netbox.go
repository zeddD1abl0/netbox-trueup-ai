package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/model/dcim"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
)

func newNetBoxCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "netbox",
		Short: "Work with the NetBox that TrueUp keeps true",
	}
	cmd.AddCommand(newNetBoxCheckCommand(a), newNetBoxBranchesCommand(a))
	return cmd
}

func newNetBoxCheckCommand(a *app) *cobra.Command {
	var (
		out    output
		branch string
	)
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check that TrueUp can work with NetBox, and read and write all it needs",
		Long: `Connect to NetBox and check that it runs a release TrueUp supports
(NetBox ` + netbox.SupportedVersion + `) and accepts the token. Then check that the token can read
every object type TrueUp reads: manufacturers, device types and their
component templates, and with netbox.branching on, NetBox's branches. It
reads at most one object of each type. Then check that the token can add
and change every object type TrueUp writes, by asking NetBox with OPTIONS,
which writes nothing: that needs the add and change permissions on them,
and a token whose write_enabled is on. With netbox.manage_branches on, it
checks too that the token can create branches, which needs the add
permission on netbox_branching.branch. Run "netbox-trueup-ai permissions
export" for the permissions TrueUp needs, as a file NetBox imports.

With netbox.branching on, NetBox must have netbox-branching ` + netbox.SupportedBranching + `.x. With it off,
NetBox having netbox-branching is a warning: TrueUp reads and writes main
only. With --branch, every object type is checked through that branch,
which must be ready, and must hold every type TrueUp writes: a type that
netbox-branching's exempt_models leaves in main would be written there.

Exit codes:
  0  NetBox is supported, and the token can read every object type, and
     add and change every one TrueUp writes.
  1  The check couldn't be made: NetBox can't be reached, runs a release
     TrueUp doesn't support, or refuses the token; netbox.branching is on
     and NetBox hasn't netbox-branching ` + netbox.SupportedBranching + `.x; or the branch --branch
     names doesn't exist or isn't ready, or can't be found, since the
     token can't view NetBox's branches.
  2  --branch is given with netbox.branching off, or white space alone.
  3  The configuration is invalid, or netbox.url or netbox.token isn't set.
  4  The token can't read some object types. Grant its user the view
     permission on them. The result is printed as usual.
  5  The token can read every object type, but can't add or change some
     that TrueUp writes, or --branch names a branch that doesn't hold some.
     Grant its user the add and change permissions on them, and use a
     write-enabled token. Or what it can add and change couldn't be found
     out, as when a proxy in front of NetBox answers OPTIONS itself: ADD
     and CHANGE show ?, and the error names the request. The result is
     printed as usual. A token for compare alone needn't write.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			if err := requireNetBox(cfg.Settings.NetBox); err != nil {
				return err
			}
			name, err := branchName(cmd, branch, cfg.Settings.NetBox)
			if err != nil {
				return err
			}
			result, err := checkNetBox(cmd.Context(), cfg, a.logger, name)
			if err != nil {
				return withBranchHint(err)
			}
			if out == outputJSON {
				err = writeJSON(cmd.OutOrStdout(), result)
			} else {
				err = writeCheckText(cmd.OutOrStdout(), result)
			}
			if err != nil {
				return err
			}
			problems := result.writeProblems()
			if denied := result.denied(); len(denied) > 0 {
				// What it can't write too, so that one run says all there
				// is to fix.
				problems = append([]string{fmt.Sprintf(
					"the token can't read %d of the %d object types TrueUp reads: grant its user the view permission on %s",
					len(denied), len(result.ObjectTypes), strings.Join(denied, ", "))}, problems...)
				return outcomeError{code: exitCannotRead, err: errors.New(strings.Join(problems, "; "))}
			}
			if len(problems) > 0 {
				return outcomeError{code: exitCannotWrite, err: errors.New(strings.Join(problems, "; "))}
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	addBranchFlag(cmd, &branch)
	return cmd
}

// requireNetBox reports the NetBox settings a command needs that aren't set.
func requireNetBox(nb config.NetBox) error {
	var missing []error
	if nb.URL == "" {
		missing = append(missing, errors.New("netbox.url isn't set: set --netbox-url, TRUEUP_NETBOX_URL or netbox.url in the config file"))
	}
	if !nb.Token.IsSet() {
		missing = append(missing, errors.New("netbox.token isn't set: set --netbox-token-file, TRUEUP_NETBOX_TOKEN_FILE, or netbox.token_file in the config file"))
	}
	if len(missing) > 0 {
		return configError{errors.Join(missing...)}
	}
	return nil
}

// checkJSON is the result of `netbox check`, printed as text or JSON. Its
// JSON fields are part of the CLI's public interface (ADR 0018).
type checkJSON struct {
	URL           string `json:"url"`
	NetBoxVersion string `json:"netbox_version"`
	APIVersion    string `json:"api_version"`
	User          string `json:"user"`
	TokenVersion  int    `json:"token_version"`
	// Branching is netbox.branching, and BranchingVersion the
	// netbox-branching NetBox has, or null.
	Branching        bool    `json:"branching"`
	BranchingVersion *string `json:"branching_version"`
	// Branch is the branch read through, or null for main.
	Branch *branchRefJSON `json:"branch"`
	// OK says the token can do all TrueUp needs: Readable and Writable.
	OK bool `json:"ok"`
	// Readable says every object type is readable.
	Readable bool `json:"readable"`
	// Writable says the token can add and change every object type TrueUp
	// writes, and that the branch, if any, holds them all.
	Writable bool `json:"writable"`
	// WriteCheckError says why what the token can add and change couldn't
	// be found out, or is null. When it is set, can_add, can_change and
	// branched are null for every type, and Writable is false.
	WriteCheckError *string          `json:"write_check_error"`
	ObjectTypes     []objectTypeJSON `json:"object_types"`
	Warnings        []warningJSON    `json:"warnings"`
}

type objectTypeJSON struct {
	ObjectType string `json:"object_type"`
	Endpoint   string `json:"endpoint"`
	Readable   bool   `json:"readable"`
	// CanAdd and CanChange say whether the token may add and change the
	// type, or are null for a type TrueUp doesn't write: branches, which
	// it only adds, with netbox.manage_branches on, have CanAdd alone.
	CanAdd    *bool `json:"can_add"`
	CanChange *bool `json:"can_change"`
	// Branched says whether the branch checked through holds the type and
	// the models NetBox writes with it, such as a front port template's
	// mappings, or is null on main, and for a type TrueUp doesn't write.
	Branched *bool `json:"branched"`
	// Unbranched names those of them the branch doesn't hold, if any.
	Unbranched []string `json:"unbranched,omitempty"`
}

// denied returns the object types the token can't read.
func (r checkJSON) denied() []string {
	var out []string
	for _, t := range r.ObjectTypes {
		if !t.Readable {
			out = append(out, t.ObjectType)
		}
	}
	return out
}

// writeProblems says what keeps TrueUp from writing every object type it
// writes: types the token can't add or change, and types the branch doesn't
// hold.
func (r checkJSON) writeProblems() []string {
	var cantAdd, cantChange, unbranched []string
	var problems []string
	if r.WriteCheckError != nil {
		problems = append(problems, "couldn't check what the token can write: "+*r.WriteCheckError)
	}
	// written counts the types TrueUp adds, and changed those it changes:
	// it never changes the branches it creates.
	written, changed := 0, 0
	for _, t := range r.ObjectTypes {
		if t.CanAdd == nil {
			continue
		}
		written++
		if !*t.CanAdd {
			cantAdd = append(cantAdd, t.ObjectType)
		}
		if t.CanChange != nil {
			changed++
			if !*t.CanChange {
				cantChange = append(cantChange, t.ObjectType)
			}
		}
		for _, u := range t.Unbranched {
			if u != t.ObjectType {
				u += " (which NetBox writes with " + t.ObjectType + ")"
			}
			unbranched = append(unbranched, u)
		}
	}
	if len(cantAdd) > 0 || len(cantChange) > 0 {
		var grants []string
		if len(cantAdd) > 0 {
			grants = append(grants, "the add permission on "+strings.Join(cantAdd, ", "))
		}
		if len(cantChange) > 0 {
			grants = append(grants, "the change permission on "+strings.Join(cantChange, ", "))
		}
		problem := fmt.Sprintf("the token can't add or change some of the %d object types TrueUp writes: grant its user %s",
			written, strings.Join(grants, ", and "))
		if len(cantAdd) == written && len(cantChange) == changed {
			problem += ". NetBox lets a token whose write_enabled is off add and change nothing, so check that too"
		}
		problems = append(problems, problem)
	}
	if len(unbranched) > 0 {
		problems = append(problems, fmt.Sprintf(
			"branch %q doesn't hold %s: netbox-branching's exempt_models leaves them in main, so TrueUp won't write them in the branch",
			r.Branch.Name, strings.Join(unbranched, ", ")))
	}
	return problems
}

// checkNetBox connects to NetBox and checks what the token can read and
// write, through the branch named branch, or in main if it is empty. Warnings
// about the NetBox settings, which loadConfig has logged, are part of the
// result too.
func checkNetBox(ctx context.Context, cfg *config.Config, logger *slog.Logger, branch string) (checkJSON, error) {
	c, err := connectNetBox(ctx, cfg, logger)
	if err != nil {
		return checkJSON{}, err
	}
	mainClient := c
	if branch != "" {
		if c, err = inBranch(ctx, c, branch, branchesFollowed{}); err != nil {
			return checkJSON{}, err
		}
	}
	checks, err := c.CheckRead(ctx, readTypes(cfg.Settings.NetBox.Branching))
	if err != nil {
		return checkJSON{}, fmt.Errorf("check what the token can read: %w", err)
	}
	writes, err := c.CheckWrite(ctx, writeTypes())
	var writeErr *string
	switch {
	case err == nil:
	case ctx.Err() != nil, errors.Is(err, netbox.ErrBranchRefused):
		// Stopped, or the branch stopped being ready: nothing checked
		// can be trusted.
		return checkJSON{}, fmt.Errorf("check what the token can write: %w", err)
	default:
		// What the token can read still stands. A proxy in front of NetBox
		// that answers OPTIONS itself, as some do for browsers' CORS
		// checks, ends up here.
		msg := err.Error()
		writeErr = &msg
	}
	byType := make(map[string]netbox.WriteCheck, len(writes))
	for _, w := range writes {
		byType[w.Type.Name] = w
	}
	// With branch management on, TrueUp creates branches, in main's list
	// of them, whatever branch it checks through (ADR 0042).
	var addBranches *bool
	if nb := cfg.Settings.NetBox; nb.Branching && nb.ManageBranches && writeErr == nil {
		add, _, err := mainClient.CanWrite(ctx, netbox.BranchType.Endpoint)
		switch {
		case err == nil:
			addBranches = &add
		case ctx.Err() != nil:
			return checkJSON{}, fmt.Errorf("check whether the token can create branches: %w", err)
		default:
			msg := err.Error()
			writeErr = &msg
		}
	}

	info := c.Info()
	result := checkJSON{
		URL:              info.URL,
		NetBoxVersion:    info.Version,
		APIVersion:       info.APIVersion,
		User:             info.User,
		TokenVersion:     info.TokenVersion,
		Branching:        info.Branching,
		BranchingVersion: optional(info.BranchingVersion),
		Branch:           branchRef(info),
		Readable:         true,
		Writable:         writeErr == nil,
		WriteCheckError:  writeErr,
		ObjectTypes:      []objectTypeJSON{},
		Warnings:         netboxWarnings(cfg, info),
	}
	for _, check := range checks {
		t := objectTypeJSON{ObjectType: check.Type.Name, Endpoint: check.Type.Endpoint, Readable: check.Readable}
		if w, ok := byType[check.Type.Name]; ok {
			t.CanAdd, t.CanChange = &w.CanAdd, &w.CanChange
			if info.Branch != nil {
				branched := w.Branched()
				t.Branched, t.Unbranched = &branched, w.Unbranched
			}
			result.Writable = result.Writable && w.CanAdd && w.CanChange && w.Branched()
		}
		if check.Type.Name == netbox.BranchType.Name && addBranches != nil {
			t.CanAdd = addBranches
			result.Writable = result.Writable && *addBranches
		}
		result.ObjectTypes = append(result.ObjectTypes, t)
		result.Readable = result.Readable && check.Readable
	}
	result.OK = result.Readable && result.Writable
	return result, nil
}

// specTypes are the object types TrueUp reads and writes, as the specs say:
// every type with an endpoint, in the order a sync would read them. Port
// mappings have no endpoint and are nested in their front port template, as
// rear_ports (FrontPortTemplateSerializer in
// netbox/dcim/api/serializers_/devicetype_components.py), so they need no
// permission of their own.
func specTypes() []netbox.ObjectType {
	var types []netbox.ObjectType
	for _, s := range dcim.Specs() {
		if s.Endpoint == "" {
			continue
		}
		t := netbox.ObjectType{Name: s.Type, Endpoint: s.Endpoint}
		for _, c := range s.Children {
			if c.Nested {
				t.Nested = append(t.Nested, c.Type)
			}
		}
		types = append(types, t)
	}
	return types
}

// readTypes are the object types compare reads, as the specs say, in the
// order a sync would read them: every type with an endpoint. With branching,
// NetBox's branches come last.
func readTypes(branching bool) []netbox.ObjectType {
	types := specTypes()
	if branching {
		// To find the branch --branch names, and to list them.
		types = append(types, netbox.BranchType)
	}
	return types
}

// writeTypes are the object types TrueUp writes, as the specs say: every type
// with an endpoint. Port mappings are written with their front port
// template, as rear_ports, so need no permission of their own, but a branch
// must hold them too (netbox.ObjectType.Nested).
func writeTypes() []netbox.ObjectType {
	return specTypes()
}

// connectNetBox connects to the NetBox the settings name, which checks its
// release and the token, with a client that doesn't write.
func connectNetBox(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*netbox.Client, error) {
	return connectNetBoxTo(ctx, cfg, logger, false)
}

// connectNetBoxTo connects to the NetBox the settings name, with a client
// that writes if writes says so.
func connectNetBoxTo(ctx context.Context, cfg *config.Config, logger *slog.Logger, writes bool) (*netbox.Client, error) {
	nb := cfg.Settings.NetBox
	c, err := netbox.Connect(ctx, netbox.Options{
		URL:             nb.URL,
		Token:           nb.Token,
		CACerts:         nb.CACerts,
		Timeout:         nb.Timeout,
		MaxRequests:     nb.MaxRequests,
		Retries:         nb.Retries,
		MaxResponseSize: nb.MaxResponseSize,
		Branching:       nb.Branching,
		Writes:          writes,
		Logger:          logger,
	})
	if err != nil {
		return nil, fmt.Errorf("connect to NetBox at %s: %w", nb.URL, err)
	}
	return c, nil
}

func writeCheckText(w io.Writer, r checkJSON) error {
	var b strings.Builder
	fmt.Fprintf(&b, "NetBox:     %s, release %s (API %s)\n", r.URL, r.NetBoxVersion, r.APIVersion)
	fmt.Fprintf(&b, "Token:      v%d, for user %s\n", r.TokenVersion, cell(r.User))
	if r.Branching {
		fmt.Fprintf(&b, "Branching:  %s\n", branchingOn(r.BranchingVersion))
	}
	if r.Branch != nil {
		fmt.Fprintf(&b, "Branch:     %s (%s), ready\n", cell(r.Branch.Name), r.Branch.SchemaID)
	}
	b.WriteString("\n")
	// tabwriter keeps rows until Flush, which reports any error.
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	// Through a branch, IN BRANCH says whether it holds each type TrueUp
	// writes.
	header := "OBJECT TYPE\tENDPOINT\tREAD\tADD\tCHANGE"
	if r.Branch != nil {
		header += "\tIN BRANCH"
	}
	_, _ = fmt.Fprintln(tw, header)
	// When what the token can write couldn't be found out, the types TrueUp
	// writes show ?.
	unchecked := make(map[string]bool)
	if r.WriteCheckError != nil {
		for _, t := range writeTypes() {
			unchecked[t.Name] = true
		}
	}
	for _, t := range r.ObjectTypes {
		add, change, branched := yesNo(t.CanAdd), yesNo(t.CanChange), yesNo(t.Branched)
		if unchecked[t.ObjectType] {
			add, change, branched = "?", "?", "?"
		}
		row := fmt.Sprintf("%s\t%s\t%s\t%s\t%s", t.ObjectType, t.Endpoint, yesNo(&t.Readable), add, change)
		if r.Branch != nil {
			row += "\t" + branched
		}
		_, _ = fmt.Fprintln(tw, row)
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	if r.WriteCheckError != nil {
		b.WriteString("\nWhat the token can add and change couldn't be found out (?): the error says why.\n")
	}
	if r.OK {
		b.WriteString("\nThe token can read every object type TrueUp reads, and add and change every one\n" +
			"it writes. Constraints on its permissions aren't checked: where they apply,\n" +
			"TrueUp sees and writes only the objects they allow.\n")
	} else {
		b.WriteString("\nRun 'netbox-trueup-ai permissions export' for the permissions TrueUp needs.\n")
	}
	if len(r.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, warning := range r.Warnings {
			fmt.Fprintf(&b, "  %s\n", cell(warning.Message))
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}

// yesNo writes a check's result: yes, no, or - for one not made.
func yesNo(ok *bool) string {
	switch {
	case ok == nil:
		return "-"
	case *ok:
		return "yes"
	default:
		return "no"
	}
}
