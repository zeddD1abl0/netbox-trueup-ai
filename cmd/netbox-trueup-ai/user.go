package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/auth"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/store"
)

// The `user` commands manage the local accounts that sign in to the web
// UI (docs/adr/0047-sessions-and-openid-connect-library.md). Passwords
// never pass through a flag or the environment (ADR 0018): the commands
// prompt at a terminal or read one line from stdin.

func newUserCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Manage the accounts that sign in to the web UI",
		Long: `Manage the accounts that sign in to the web UI: local accounts with a
username and password, and accounts provisioned by OpenID Connect.

Local accounts exist while auth.local.enabled is true, which it is by
default. When it is false, user create and user passwd refuse, and serve
refuses to start until another sign-in method is configured; OpenID
Connect is configured with auth.oidc.*, and SAML and proxy authentication
arrive in later steps. user list, user disable and user delete work on
both kinds: they are how accounts are removed when local sign-in is off.

Passwords are never arguments or environment variables. create and passwd
ask for a new password: at a terminal they prompt twice without echo, and
otherwise they read one line from standard input, so a script can pipe a
password. A password must be at least auth.password.min_length characters
(12 by default), at most 1024 bytes, and hold no control characters.

The last enabled administrator — the only account that isn't disabled and
holds the administrator role — can't be disabled or deleted while
auth.local.enabled is true, so that no one loses their way in. Create
another administrator first.

A username is 1 to 64 characters of lowercase letters, digits, dots,
underscores and hyphens, starting with a letter or digit; it is stored
lowercase, so Alice and alice name the same account.

Every change is recorded in the audit log as the operating system user
running the command.

Exit codes:
  0  The command did what it was asked.
  1  The command couldn't: the account exists already or isn't recorded,
     the password breaks the policy, it's the last enabled administrator,
     or local accounts are disabled.
  2  A username or flag is invalid.
  3  The configuration is invalid, or database.url names a database this
     release can't use.`,
	}
	cmd.AddCommand(newUserCreateCommand(a), newUserPasswdCommand(a), newUserListCommand(a), newUserDisableCommand(a), newUserDeleteCommand(a), newUserGrantCommand(a), newUserRevokeCommand(a))
	return cmd
}

func newUserCreateCommand(a *app) *cobra.Command {
	var (
		out   output
		admin bool
	)
	cmd := &cobra.Command{
		Use:   "create <username>",
		Short: "Create a local account, prompting for its password",
		Long: `Create a local account and prompt for its password. With --admin the
account holds the administrator role, which can do everything; without it
the account holds no roles until a role is granted.

Refused when the username is already recorded or invalid, when the
password breaks the policy, or when auth.local.enabled is false.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			username, err := userUsername(args[0])
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			if !cfg.Settings.Auth.Local.Enabled {
				return errors.New("local accounts are disabled: set auth.local.enabled to true to create one")
			}
			password, err := a.readNewPassword(username, cfg.Settings.Auth.Password.MinLength)
			if err != nil {
				return err
			}
			by, err := a.by(cmd.Context())
			if err != nil {
				return err
			}
			hash, err := auth.HashPassword(password)
			if err != nil {
				return err
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			if _, err := s.CreateUser(cmd.Context(), by, store.UserCreate{Username: username, PasswordHash: hash, Admin: admin}); err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), userCreateJSON{Username: username, Admin: admin})
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "created user %s\n", username); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&admin, "admin", false, "grant the administrator role, which can do everything")
	addOutputFlag(cmd, &out)
	return cmd
}

func newUserPasswdCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "passwd <username>",
		Short: "Change a local account's password, revoking its sessions",
		Long: `Give a local account a new password, prompting for it, and revoke all of
its web sessions, so that anyone signed in with the old password is
signed out. The current password isn't asked for: the command runs as an
operating system user with database access, and the change is audited as
that user.

Refused when the account isn't recorded or signs in with OpenID Connect
rather than a password, when the new password breaks the policy, or when
auth.local.enabled is false.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			username, err := userUsername(args[0])
			if err != nil {
				return err
			}
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			if !cfg.Settings.Auth.Local.Enabled {
				return errors.New("local accounts are disabled: set auth.local.enabled to true to change a password")
			}
			s, _, err := a.openStore(cmd.Context(), cfg)
			if err != nil {
				return err
			}
			defer func() { _ = s.Close() }()
			u, err := s.UserByName(cmd.Context(), username)
			if err != nil {
				return err
			}
			if u.Kind != "local" {
				if u.Kind == "oidc" {
					return fmt.Errorf("user %q signs in with OpenID Connect: its password isn't TrueUp's to change", username)
				}
				return fmt.Errorf("user %q signs in some other way (%s): its password isn't TrueUp's to change", username, u.Kind)
			}
			password, err := a.readNewPassword(username, cfg.Settings.Auth.Password.MinLength)
			if err != nil {
				return err
			}
			by, err := a.by(cmd.Context())
			if err != nil {
				return err
			}
			hash, err := auth.HashPassword(password)
			if err != nil {
				return err
			}
			revoked, err := s.SetPassword(cmd.Context(), by, username, hash)
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), userSessionsJSON{Username: username, SessionsRevoked: revoked})
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "changed password for %s (%d sessions revoked)\n", username, revoked); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

func newUserListCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the accounts that can sign in",
		Long: `List every account that can sign in to the web UI: its username, how it
signs in (local or oidc), whether it is enabled, its roles, when it was
created, and when it last signed in. Reading isn't audited.`,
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
			users, err := s.Users(cmd.Context())
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), newUserListJSON(users))
			}
			return writeUserListText(cmd.OutOrStdout(), users)
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

func newUserDisableCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "disable <username>",
		Short: "Disable an account, revoking its sessions",
		Long: `Disable an account and revoke all of its web sessions, so that its
person can no longer sign in. Disabling an account that is already
disabled changes nothing and records nothing. Refused when the account
isn't recorded or is the last enabled administrator; while
auth.local.enabled is false, even the last enabled administrator can be
disabled.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			username, err := userUsername(args[0])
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
			// With local accounts disabled the guard lifts: that is how
			// the last one is removed once no one can sign in with them.
			revoked, err := s.DisableUser(cmd.Context(), by, username, !cfg.Settings.Auth.Local.Enabled)
			if err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), userSessionsJSON{Username: username, SessionsRevoked: revoked})
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "disabled user %s (%d sessions revoked)\n", username, revoked); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

func newUserDeleteCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "delete <username>",
		Short: "Delete an account, its sessions and its role grants",
		Long: `Delete an account, its web sessions and its role grants. Refused
when the account isn't recorded or is the last enabled administrator;
while auth.local.enabled is false, even the last enabled administrator
can be deleted.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			username, err := userUsername(args[0])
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
			// As with disable: while local accounts are disabled, even
			// the last enabled administrator can go.
			if err := s.DeleteUser(cmd.Context(), by, username, !cfg.Settings.Auth.Local.Enabled); err != nil {
				return err
			}
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), userDeleteJSON{Username: username, Deleted: true})
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "deleted user %s\n", username); err != nil {
				return fmt.Errorf("write output: %w", err)
			}
			return nil
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

// userUsername normalizes a username from the command line: usernames are
// stored lowercase, so anything else is normalized first and then
// checked, and what's left is what the store accepts.
func userUsername(arg string) (string, error) {
	username := strings.ToLower(arg)
	if !store.ValidUsername(username) {
		return "", usageError{fmt.Errorf("%q: %w", arg, store.ErrInvalidUsername)}
	}
	return username, nil
}

// readNewPassword reads the new password for username: at a terminal it
// prompts twice without echo and checks the two agree; otherwise it
// reads one line from stdin, so that a script can pipe a password. The
// password is checked against the policy and never echoed or logged
// either way (ADR 0018).
func (a *app) readNewPassword(username string, minLength int) (string, error) {
	var password string
	if f, ok := a.stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		ask := func(prompt string) (string, error) {
			if _, err := fmt.Fprint(a.stderr, prompt); err != nil {
				return "", fmt.Errorf("write the prompt: %w", err)
			}
			b, err := term.ReadPassword(int(f.Fd()))
			// The prompt had no newline and the reader echoes none.
			_, _ = fmt.Fprintln(a.stderr)
			if err != nil {
				return "", fmt.Errorf("read the password: %w", err)
			}
			return string(b), nil
		}
		first, err := ask(fmt.Sprintf("Password for %s: ", username))
		if err != nil {
			return "", err
		}
		second, err := ask("Repeat password: ")
		if err != nil {
			return "", err
		}
		if first != second {
			return "", errors.New("the passwords don't match")
		}
		password = first
	} else {
		if a.stdin == nil {
			return "", errors.New("there is nothing to read the password from")
		}
		line, err := bufio.NewReader(a.stdin).ReadString('\n')
		if line == "" {
			if errors.Is(err, io.EOF) {
				return "", errors.New("no password on standard input")
			}
			return "", fmt.Errorf("read the password from standard input: %w", err)
		}
		password = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	}
	if err := auth.CheckPasswordPolicy(password, minLength); err != nil {
		return "", err
	}
	return password, nil
}

// The user commands' JSON results. Their fields are part of the CLI's
// public interface (ADR 0018).

type userCreateJSON struct {
	Username string `json:"username"`
	Admin    bool   `json:"admin"`
}

type userSessionsJSON struct {
	Username        string `json:"username"`
	SessionsRevoked int    `json:"sessions_revoked"`
}

type userDeleteJSON struct {
	Username string `json:"username"`
	Deleted  bool   `json:"deleted"`
}

type userJSON struct {
	Username  string    `json:"username"`
	Kind      string    `json:"kind"`
	Disabled  bool      `json:"disabled"`
	Roles     []string  `json:"roles"`
	CreatedAt time.Time `json:"created_at"`
	// LastSignInAt is null for an account that has never signed in.
	LastSignInAt *time.Time `json:"last_sign_in_at"`
}

type userListJSON struct {
	Users []userJSON `json:"users"`
}

func newUserListJSON(users []store.User) userListJSON {
	out := userListJSON{Users: make([]userJSON, len(users))}
	for i, u := range users {
		roles := u.Roles
		if roles == nil {
			roles = []string{}
		}
		out.Users[i] = userJSON{
			Username: u.Username, Kind: u.Kind, Disabled: u.Disabled, Roles: roles,
			CreatedAt: u.CreatedAt,
		}
		if !u.LastSignInAt.IsZero() {
			last := u.LastSignInAt
			out.Users[i].LastSignInAt = &last
		}
	}
	return out
}

func writeUserListText(w io.Writer, users []store.User) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "USERNAME\tKIND\tSTATUS\tROLES\tCREATED\tLAST SIGN-IN"); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	for _, u := range users {
		status := "enabled"
		if u.Disabled {
			status = "disabled"
		}
		roles := strings.Join(u.Roles, ",")
		if roles == "" {
			roles = "-"
		}
		last := "-"
		if !u.LastSignInAt.IsZero() {
			last = u.LastSignInAt.Format(time.RFC3339)
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			u.Username, u.Kind, status, roles, u.CreatedAt.Format(time.RFC3339), last); err != nil {
			return fmt.Errorf("write output: %w", err)
		}
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("write output: %w", err)
	}
	return nil
}
