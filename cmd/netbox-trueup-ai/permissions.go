package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zeddD1abl0/netbox-trueup-ai/internal/config"
	"github.com/zeddD1abl0/netbox-trueup-ai/internal/netbox"
)

func newPermissionsCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "permissions",
		Short: "Work with NetBox's permissions",
	}
	cmd.AddCommand(newPermissionsExportCommand(a))
	return cmd
}

func newPermissionsExportCommand(a *app) *cobra.Command {
	var out output
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Write the NetBox permissions TrueUp's token needs, as a file NetBox imports",
		Long: `Write the NetBox ObjectPermissions TrueUp's token needs, from the object
types TrueUp reads and writes and the settings netbox.branching and
netbox.manage_branches:

  view          on every object type TrueUp reads: manufacturers, device
                types and their component templates;
  add, change   on every object type TrueUp writes: the same types;
  branch view   on netbox_branching.branch, with netbox.branching on, to
                find and follow branches;
  branch add    on netbox_branching.branch, with netbox.branching and
                netbox.manage_branches on, to create branches.

It never grants delete, netbox-branching's change, merge, revert, archive,
sync or migrate, NetBox Changes' bypass, or a superuser. The permissions
have no constraints: a constrained view hides objects and branches from
TrueUp, and following treats a hidden branch as deleted and gives back its
links. They name no users or groups: assign them to the service account's
user or group in NetBox after importing them.

With --output json, it prints a JSON array of ObjectPermissions, exactly
what NetBox's REST API takes at POST /api/users/permissions/ (bulk create,
atomic). NetBox 4.7.2 has no UI bulk import for ObjectPermissions, so the
API is the import path:

  netbox-trueup-ai permissions export -o json > trueup-permissions.json
  curl -X POST -H "Authorization: Bearer $NETBOX_TOKEN" \
    -H "Content-Type: application/json" \
    --data @trueup-permissions.json \
    https://netbox.example.com/api/users/permissions/

NetBox doesn't enforce unique permission names, so importing twice creates
duplicates: import once, or delete the old TrueUp permissions first.

The export contains ObjectPermissions only. Create the token with
write_enabled on for a token that applies plans; the export cannot set it.
A read-only token can read, but 'netbox-trueup-ai netbox check' exits 5 for
the missing write rights.

It reads the configuration for netbox.branching and netbox.manage_branches,
but does not need netbox.url or netbox.token, does not connect to NetBox,
does not open the database, and is not audited.

Exit codes:
  0  The permissions were written to stdout.
  1  The command failed, such as when writing output failed.
  2  An argument or flag was given wrongly.
  3  The configuration is invalid.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.loadConfig(cmd)
			if err != nil {
				return err
			}
			nb := cfg.Settings.NetBox
			perms := netbox.Permissions(specTypes(), nb.Branching, nb.ManageBranches)
			if out == outputJSON {
				return writeJSON(cmd.OutOrStdout(), perms)
			}
			return writePermissionsText(cmd.OutOrStdout(), perms, nb)
		},
	}
	addOutputFlag(cmd, &out)
	return cmd
}

// writePermissionsText writes the permissions for people, with how to import
// them and what the export does not do.
func writePermissionsText(w io.Writer, perms []netbox.ObjectPermission, nb config.NetBox) error {
	var b strings.Builder
	b.WriteString("NetBox permissions TrueUp's token needs\n")
	fmt.Fprintf(&b, "Settings: netbox.branching=%t, netbox.manage_branches=%t, netbox.protect_main=%t\n",
		nb.Branching, nb.ManageBranches, nb.ProtectMain)
	b.WriteString("netbox.protect_main doesn't change the permissions: it only changes whether runs target main or a branch.\n\n")
	for _, p := range perms {
		fmt.Fprintf(&b, "%s\n", p.Name)
		fmt.Fprintf(&b, "  Actions:      %s\n", strings.Join(p.Actions, ", "))
		fmt.Fprintf(&b, "  Object types: %s\n", strings.Join(p.ObjectTypes, ", "))
		if p.Description != "" {
			fmt.Fprintf(&b, "  Description:  %s\n", p.Description)
		}
		b.WriteString("\n")
	}
	b.WriteString("Import (NetBox 4.7.2 has no UI bulk import for ObjectPermissions; use the API):\n")
	b.WriteString("  netbox-trueup-ai permissions export -o json > trueup-permissions.json\n")
	url := nb.URL
	if url == "" {
		url = "https://netbox.example.com"
	}
	b.WriteString("  curl -X POST -H \"Authorization: Bearer $NETBOX_TOKEN\" -H \"Content-Type: application/json\" \\\n")
	fmt.Fprintf(&b, "    --data @trueup-permissions.json %s/api/users/permissions/\n\n", strings.TrimRight(url, "/"))
	b.WriteString("The permissions name no users or groups: assign them to the service account's user or group in NetBox.\n")
	b.WriteString("They have no constraints: a constrained view hides objects and branches from TrueUp, and following treats a hidden branch as deleted and gives back its links.\n")
	b.WriteString("Use a write-enabled token for a token that applies plans; the export cannot set the token's write_enabled.\n")
	b.WriteString("NetBox doesn't enforce unique permission names: importing twice creates duplicates.\n")
	b.WriteString("No delete, merge, revert, archive, sync, migrate, NetBox Changes bypass, or superuser is granted.\n")
	return writeText(w, b.String())
}
