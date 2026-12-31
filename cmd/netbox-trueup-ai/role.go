package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/policy"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// The `role` commands manage roles: the named action sets that say what a
// signed-in user may do (docs/adr/0049-custom-roles-and-permissions.md).
// The four built-in roles are seeded by the migration and immutable; the
// commands create, change and delete custom ones, and grant and revoke
// any role to and from local accounts with `user grant` and `user revoke`.
//
// Like the `user` commands, these run as the operating system user with
// database access and record every change in the audit log as that user.

func newRoleCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "role",
		Short: "Manage the roles that say what a signed-in user may do",
		Long: `Manage roles: named sets of the actions TrueUp guards, granted to the
accounts that sign in to the web UI.

Four roles are built in — viewer, operator, approver and administrator —
and are seeded by the migration. They can't be updated or deleted; role
update and role delete refuse them. A custom role is a name and any
subset of the actions view, import, edit, plan, approve, apply, branch
and admin; it can grant nothing, and an action repeated twice counts
once.

A role name is 1 to 64 characters of lowercase letters, digits, dots,
underscores and hyphens, starting with a letter or digit, and can't
reuse a built-in's name. A custom role still granted to a user or mapped
to a group can't be deleted: revoke those grants first.

'user grant' and 'user revoke' add and remove a role from an account.
The last enabled administrator — the only enabled account whose actions
include admin, through any role or group mapping — can't lose it: create
another administrator first. While auth.local.enabled is false the guard
lifts, so the last one can be removed when no one signs in locally.

Every change is recorded in the audit log as the operating system user
running the command. Reading isn't audited.

Exit codes:
  0  The command did what it was asked.
  1  The command couldn't: the role exists already or isn't recorded,
     it's a built-in, it's still granted, or the grant would leave no
     enabled administrator.
  2  A name, an action or a flag is invalid.
  3  The configuration is invalid, or database.url names a database this
     release can't use.`,
	}
	cmd.AddCommand(
		newRoleListCommand(a), newRoleCreateCommand(a),
		newRoleUpdateCommand(a), newRoleDeleteCommand(a),
	)
	return cmd
}

func newRoleListCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the roles with their actions and grants",
		Long: `List every role: built-in and custom, each with its actions and how
many users and groups it is granted or mapped to.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			roles, err := s.ListRoles(cmd.Context())
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), newRoleListJSON(roles))
			}
			return writeRoleListText(cmd.OutOrStdout(), roles)
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

func newRoleCreateCommand(a *app) *cobra.Command {
	var (
		out         output
		description string
		actions     []string
	)
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Record a custom role with its actions",
		Long: `Record a custom role granting the actions named by --action, which
may be repeated; a role with no --action grants nothing until it's
updated. --description says what the role is for, up to 500 characters.

Refused when a role of that name is recorded, when the name or an action
isn't one TrueUp accepts.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := roleName(args[0])
			if err != nil {
				return err
			}
			if err := roleActionsArg(actions); err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			by, err := a.by(cmd.Context())
			if err != nil {
				return err
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			role, err := s.CreateRole(cmd.Context(), by, store.RoleCreate{
				Name: name, Description: description, Actions: actions,
			})
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), newRoleJSON(role))
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "created role %s\n", name); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "what the role is for, up to 500 characters")
	cmd.Flags().StringArrayVar(&actions, "action", nil, "an action the role grants; repeat for more (view, import, edit, plan, approve, apply, branch, admin)")
	addOutputFlag(cmd, &out)
	return cmd
}

func newRoleUpdateCommand(a *app) *cobra.Command {
	var (
		out         output
		description string
		actions     []string
	)
	cmd := &cobra.Command{
		Use:   "update <name>",
		Short: "Change a custom role's description and actions",
		Long: `Change a custom role. --action replaces the whole action set, so
update with --action once leaves the role granting just that action;
without --action the actions stay as they are. Likewise --description
replaces the description, and without it the description stays. At
least one of the two is needed.

Refused when the role isn't recorded or is a built-in, which is
immutable, or when removing the admin action would leave no enabled
administrator while auth.local.enabled is true.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := roleName(args[0])
			if err != nil {
				return err
			}
			if err := roleActionsArg(actions); err != nil {
				return err
			}
			if !cmd.Flags().Changed("action") && !cmd.Flags().Changed("description") {
				return usageError{errors.New("nothing to update: pass --action or --description")}
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			by, err := a.by(cmd.Context())
			if err != nil {
				return err
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			// The update replaces both fields, so what the flags
			// don't give keeps what the role has.
			existing, err := findRole(cmd.Context(), s, name)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("description") {
				existing.Description = description
			}
			if cmd.Flags().Changed("action") {
				existing.Actions = actions
			}
			role, err := s.UpdateRole(cmd.Context(), by, name, existing.Description, existing.Actions, !cfg.Settings.Auth.Local.Enabled)
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), newRoleJSON(role))
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "updated role %s\n", name); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "what the role is for, up to 500 characters; replaces the current one")
	cmd.Flags().StringArrayVar(&actions, "action", nil, "replaces the action set with these; repeat for more")
	addOutputFlag(cmd, &out)
	return cmd
}

func newRoleDeleteCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Delete a custom role",
		Long: `Delete a custom role and its action set. Refused when the role
isn't recorded, is a built-in, or is still granted to a user or mapped
to a group: revoke those first, with 'user revoke' or by deleting the
grants' other side.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name, err := roleName(args[0])
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			by, err := a.by(cmd.Context())
			if err != nil {
				return err
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			if err := s.DeleteRole(cmd.Context(), by, name); err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), roleDeleteJSON{Name: name, Deleted: true})
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "deleted role %s\n", name); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

// newUserGrantCommand and newUserRevokeCommand are `user grant` and
// `user revoke`, added to the `user` command: they move roles between
// local accounts, so they live beside the rest of the role CLI.
func newUserGrantCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "grant <username> <role>",
		Short: "Grant a role to a local account",
		Long: `Grant a recorded role to a local account, added to whatever roles
it already holds. Refused when the account or the role isn't recorded,
or when the account already holds the role.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			username, err := userUsername(args[0])
			if err != nil {
				return err
			}
			role, err := roleName(args[1])
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			by, err := a.by(cmd.Context())
			if err != nil {
				return err
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			if err := s.GrantUserRole(cmd.Context(), by, username, role); err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), userGrantJSON{Username: username, Role: role})
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "granted %s to %s\n", role, username); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

func newUserRevokeCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "revoke <username> <role>",
		Short: "Take a role from a local account",
		Long: `Take a role from a local account. Refused when the account or the
role isn't recorded, when the account doesn't hold the role, or when it
is the last enabled administrator taking the role that makes it one:
create another administrator first. While auth.local.enabled is false
the guard lifts, so the last one can be demoted.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			username, err := userUsername(args[0])
			if err != nil {
				return err
			}
			role, err := roleName(args[1])
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			by, err := a.by(cmd.Context())
			if err != nil {
				return err
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			// As with disable and delete: with local accounts off,
			// even the last enabled administrator can be demoted.
			if err := s.RevokeUserRole(cmd.Context(), by, username, role, !cfg.Settings.Auth.Local.Enabled); err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), userGrantJSON{Username: username, Role: role})
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "revoked %s from %s\n", role, username); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

// roleName normalizes a role name from the command line: names are
// stored lowercase, so anything else is normalized first and then
// checked, and what's left is what the store accepts.
func roleName(arg string) (string, error) {
	name := strings.ToLower(arg)
	if !store.ValidRoleName(name) {
		return "", usageError{fmt.Errorf("%q: %w", arg, store.ErrInvalidRoleName)}
	}
	return name, nil
}

// roleActionsArg checks the --action names before any store is opened,
// so an action that isn't one TrueUp knows is a usage error rather than
// a database round trip.
func roleActionsArg(actions []string) error {
	for _, name := range actions {
		if !policy.ValidAction(policy.Action(name)) {
			return usageError{fmt.Errorf("%q: %w", name, store.ErrInvalidAction)}
		}
	}
	return nil
}

// findRole returns the recorded role of that name, with its current
// description and actions, so that `role update` can keep what its
// flags don't give.
func findRole(ctx context.Context, s store.Store, name string) (store.Role, error) {
	roles, err := s.ListRoles(ctx)
	if err != nil {
		return store.Role{}, err
	}
	for _, role := range roles {
		if role.Name == name {
			return role, nil
		}
	}
	return store.Role{}, fmt.Errorf("role %q: %w", name, store.ErrNotFound)
}

// The role commands' JSON results. Their fields are part of the CLI's
// public interface (ADR 0018).

type roleJSON struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	System      bool      `json:"system"`
	Actions     []string  `json:"actions"`
	UserGrants  int       `json:"user_grants"`
	GroupGrants int       `json:"group_grants"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type roleListJSON struct {
	Roles []roleJSON `json:"roles"`
}

type roleDeleteJSON struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}

type userGrantJSON struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}

func newRoleJSON(role store.Role) roleJSON {
	actions := role.Actions
	if actions == nil {
		actions = []string{}
	}
	return roleJSON{
		Name:        role.Name,
		Description: role.Description,
		System:      role.IsSystem,
		Actions:     actions,
		UserGrants:  role.UserGrantCount,
		GroupGrants: role.GroupGrantCount,
		CreatedAt:   role.CreatedAt,
		UpdatedAt:   role.UpdatedAt,
	}
}

func newRoleListJSON(roles []store.Role) roleListJSON {
	out := roleListJSON{Roles: make([]roleJSON, len(roles))}
	for i, role := range roles {
		out.Roles[i] = newRoleJSON(role)
	}
	return out
}

func writeRoleListText(w io.Writer, roles []store.Role) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "NAME\tBUILT-IN\tACTIONS\tUSERS\tGROUPS\tDESCRIPTION"); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	for _, role := range roles {
		system := "no"
		if role.IsSystem {
			system = "yes"
		}
		actions := strings.Join(role.Actions, ",")
		if actions == "" {
			actions = "-"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\n",
			role.Name, system, actions, role.UserGrantCount, role.GroupGrantCount, role.Description); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
