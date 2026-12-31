# Using TrueUp from the command line

This guide takes you from a configuration file to a comparison of [devicetype-library](https://github.com/netbox-community/devicetype-library) with your NetBox: which of the library's manufacturers and device types NetBox already has, which it lacks, and how those it has differ, field by field and component by component.

TrueUp fetches the library, reads its device types as NetBox's own YAML import would, and compares them with what NetBox holds; importing chooses which of them TrueUp is to manage, planning works out what to write to bring them in step, for a person to review, and applying writes a plan reviewed to NetBox, in main or a branch. Only `apply` writes to NetBox; every other command reads it. Of a device type's component templates, its console ports, console server ports, power ports, power outlets, interfaces, rear ports, front ports with their mappings to rear ports, module bays and device bays are compared. Inventory items aren't: NetBox has deprecated them in favour of modules, and `list` and `compare` warn about a file that has any, or refuse it if they aren't a list of mappings, as NetBox's import does ([ADR 0028](adr/0028-no-inventory-item-templates.md)).

Every setting mentioned here is described in [configuration.md](configuration.md), and every command's `--help` lists its flags and exit codes.

## Before you start

You need:

- the `netbox-trueup-ai` binary. From a clone of this repository, `make build` puts it in `bin/`;
- a NetBox 4.7, and a v2 API token for a user with the view permission on manufacturers, device types and their component templates. The token needn't be write-enabled until plans are applied; `netbox-trueup-ai permissions export` writes the permissions TrueUp needs, as a file NetBox imports ([Export the permissions TrueUp's token needs](#export-the-permissions-trueups-token-needs));
- a directory TrueUp can keep its data in: a cache of each source, and a SQLite database, unless `database.url` names a PostgreSQL one.

Write a config file, such as `/etc/netbox-trueup-ai/config.yaml`, or anywhere you name with `--config`:

```yaml
data_dir: /var/lib/netbox-trueup-ai
netbox:
  url: https://netbox.example.com
  token_file: /etc/netbox-trueup-ai/netbox-token
sources:
  - name: devicetype-library
    kind: git
    url: https://github.com/netbox-community/devicetype-library.git
    ref: master
    format: devicetype-library
    # Leaves out the library's elevation images: a 64 MB download, not 490 MB.
    max_file_size: 128KiB
```

The token file holds the token alone, and should be readable by you only. To read only some manufacturers, give the source `include` patterns, such as `["device-types/Dell/**"]`; the library's schemas are added for you ([Patterns](configuration.md#patterns)).

## Serve the web UI

```sh
netbox-trueup-ai serve
```

`serve` opens and migrates the database, listens on `web.listen` (by default `127.0.0.1:8080`), and serves the web UI: sign-in and sign-out, the home page, `/healthz`, the theme switcher and the embedded JavaScript and CSS. Every page but the sign-in page, `/healthz` and the static assets requires signing in; an unauthenticated visit is redirected to `/signin`, and sent back where it was going afterwards. When no account exists yet, `/` shows a setup page explaining how to create the first administrator with `netbox-trueup-ai user create --admin`. Accounts holding the `admin` action also get the administration pages — `/admin/users`, `/admin/roles` and `/admin/groups` — which do everything the `user` and `role` commands do (see [Managing users](#managing-users) and [Managing roles](#managing-roles)).

- **Sign in and sign out.** `GET /signin` shows the sign-in form, and a "Sign in with OpenID Connect" link when `auth.oidc.enabled` is true; with local sign-in off, the form is replaced by the link. Signing in sets a session cookie and lands on the page a redirect came from, when that page is a safe local path. Sign-out is a POST from the sidebar. Sign-ins, failed sign-ins and sign-outs are audited, and failed sign-ins are rate limited per address and per address-and-username; OpenID Connect starts and callbacks are rate limited per address too. Sessions expire when idle (`auth.session.idle_timeout`) and absolutely (`auth.session.absolute_timeout`); see [Authentication](configuration.md#authentication).
- **OpenID Connect.** With `auth.oidc.enabled`, the first successful sign-in provisions an account with no roles, and the provider's groups become groups with source `oidc` on the Groups page. Map those groups to roles there; nothing is granted by default. A local account of the same name is never taken over: the OIDC account gets a suffixed username instead. The provider's discovery document is read on the first sign-in attempt, not at startup.
- **Themes.** The sidebar switches between the built-in `netbox` (default), `light` and `dark` themes. A signed-in user's choice is saved to their account; unauthenticated pages keep it in the `trueup_theme` cookie. `web.theme` sets the default.
- **HTTPS and mTLS.** By default `serve` listens with plain HTTP for an upstream reverse proxy. With `web.tls.enabled`, it listens with HTTPS directly, using `web.tls.cert_file` and `web.tls.key_file`; `web.tls.min_version` sets the lowest TLS version (`1.2` by default, or `1.3`). With `web.tls.client_ca_file`, clients must present a certificate signed by one of the CAs in that file (mTLS). Certificates, keys and the client CA are read and checked when settings load, so a bad file is a configuration error (exit 3); rotating them needs a restart. There is no way to turn off certificate verification.
- **Trusted proxies.** `web.trusted_proxies` lists the CIDRs of reverse proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` headers are trusted. Headers from any other address are ignored. `X-Forwarded-For` is walked from right to left, skipping trusted addresses; the first untrusted address is the client, or the leftmost if all are trusted. A malformed header is ignored and the connection's address is used. `X-Forwarded-Proto` is trusted only from a trusted proxy, and only `http` or `https` is accepted. `X-Forwarded-Host`, `Forwarded` and `X-Real-IP` are never trusted; redirects use `web.base_url` or relative paths. The resolved client address is used for logging, rate limiting and, from step 30, audit events.
- **HSTS and cookies.** When `web.base_url` is `https` or the resolved scheme is `https`, responses carry `Strict-Transport-Security: max-age=31536000`, cookies are `Secure`, and the Content Security Policy includes `upgrade-insecure-requests`. HSTS is never sent on plain HTTP with no trusted HTTPS scheme.
- **Security.** The server sends a strict Content Security Policy with no inline scripts or styles, cross-origin protection on state-changing requests, a request body limit (`web.max_request_size`), rate limits and security headers.
- **Health.** `GET /healthz` returns `200` and `ok` without authentication or touching the database.
- **Shutdown.** On SIGINT or SIGTERM, `serve` stops accepting requests, drains active ones for up to 15 seconds, stops the job worker (step 37), closes the database, and logs each step. It exits 0 on a clean shutdown, 1 on a listen, serve or close error, and 3 for a configuration problem.
- **Settings.** `web.listen`, `web.base_url`, `web.read_timeout`, `web.write_timeout`, `web.idle_timeout`, `web.max_request_size`, `web.theme`, `web.tls.*` and `web.trusted_proxies` are described in [configuration.md](configuration.md#web-ui).

### Kubernetes with a proxy and mTLS

A common deployment puts an Ingress or reverse proxy in front of TrueUp. The proxy terminates TLS for users, forwards to TrueUp, and may authenticate to TrueUp with a client certificate:

```yaml
web:
  listen: 0.0.0.0:8080
  base_url: https://trueup.example.com
  trusted_proxies:
    - 10.244.0.0/16        # the proxy's pod CIDR
  tls:
    enabled: true
    cert_file: /etc/trueup/tls/server.crt
    key_file: /etc/trueup/tls/server.key
    client_ca_file: /etc/trueup/tls/proxy-ca.crt
    min_version: "1.2"
```

- Mount `server.crt`, `server.key` and `proxy-ca.crt` from Kubernetes Secrets, readable only by TrueUp's user (for example `defaultMode: 0440` with the pod's `fsGroup`). `server.crt` is the certificate the proxy trusts for TrueUp; `proxy-ca.crt` is the CA that signed the proxy's client certificate.
- The proxy must strip any `X-Forwarded-For`, `X-Forwarded-Proto`, `X-Forwarded-Host` and identity headers a client sends, then set `X-Forwarded-For` and `X-Forwarded-Proto: https` itself. TrueUp trusts them only from `web.trusted_proxies`.
- With `web.tls.enabled` off, the proxy connects over plain HTTP instead; keep `web.listen` on loopback or a private pod network, and still configure `web.trusted_proxies` and `web.base_url`.
- For direct HTTPS without a proxy, set `web.tls.enabled` and the certificate and key, leave `web.trusted_proxies` empty, and point `web.base_url` at the HTTPS URL.
- `web.tls.*` are process settings: restart TrueUp after rotating certificates, keys or the client CA. `web.trusted_proxies` becomes a runtime setting in step 36.

## Managing users

The web UI signs people in with local accounts and, when configured, OpenID Connect. The first account — an administrator — is made at the command line:

```sh
netbox-trueup-ai user create --admin alice
```

`create` prompts for the password twice without echo; with a pipe instead of a terminal it reads one line from standard input, so a script can pipe a password. A password needs at least `auth.password.min_length` characters (12 by default) and no control characters; TrueUp never takes a password as a flag or environment variable. Without `--admin` the account holds no roles until roles are granted. A username is 1 to 64 characters of lowercase letters, digits, dots, underscores and hyphens, starting with a letter or digit, and is stored lowercase, so `Alice` and `alice` name the same account.

```console
$ netbox-trueup-ai user list
USERNAME  KIND   STATUS   ROLES          CREATED              LAST SIGN-IN
alice     local  enabled  administrator  2026-12-21T09:00:00Z  2026-12-21T09:15:00Z
bob       oidc   enabled  -              2026-12-21T09:05:00Z  2026-12-21T09:20:00Z
```

- **`user passwd <username>`** prompts for a new password and revokes the account's web sessions, so every device signs in again. It refuses an OpenID Connect account, whose password isn't TrueUp's to change.
- **`user disable <username>`** stops the account signing in and revokes its sessions; its sign-ins are refused while it stays disabled. It works on both local and OpenID Connect accounts.
- **`user delete <username>`** removes the account, its sessions and its role grants. It works on both kinds.
- **`user grant <username> <role>`** and **`user revoke <username> <role>`** add and remove one role grant. A user's actions are the union of the actions of all their roles and their groups' mappings, so a grant or revoke takes effect on the account's next request; no session is revoked, and the change is audited.
- **OpenID Connect accounts** are provisioned on their first successful sign-in, with no roles; `user list` shows them with kind `oidc`, and `--output json` includes `kind`. Their groups come from the provider's groups claim and are mapped to roles on the Groups page; a group removed from the claim stops granting on the next sign-in. A local account and an OIDC account for the same person are separate rows, so an identity provider can never take over a local administrator.
- **The last enabled administrator** — the only enabled account holding the `admin` action, through any role or group mapping — can't be disabled, deleted, or stripped of it by a revoke, a role update or a group change that would leave no one, while `auth.local.enabled` is true, so no one loses their way in; create another administrator first. While local accounts are off the guard lifts, since sign-in no longer depends on them.
- **`auth.local.enabled` off** makes `user create` and `user passwd` refuse; `user list`, `user disable` and `user delete` still work, which is how local accounts are removed once another method signs people in. `serve` refuses to start while no sign-in method is enabled (exit 3).
- Every change is recorded in the audit log as the operating system user running the command; `--output json` gives the same results as JSON. See [configuration.md](configuration.md#authentication) for the settings and how sessions work.

## Managing roles

A role is a name and a set of the actions TrueUp guards — `view`, `import`, `edit`, `plan`, `approve`, `apply`, `branch` and `admin` ([ADR 0049](adr/0049-custom-roles-and-permissions.md)). Four roles are built in — `viewer`, `operator`, `approver` and `administrator` — seeded with the database and immutable: `role update` and `role delete` refuse them. A user's actions are the union of the actions of every role they hold, so a custom role is how a deployment carves out a narrower or unusual mix.

```console
$ netbox-trueup-ai role create netops --description 'Network operators' --action view --action plan --action apply
created role netops
$ netbox-trueup-ai role list
NAME           BUILT-IN  ACTIONS                        USERS  GROUPS  DESCRIPTION
administrator  yes       view,import,edit,plan,...      1      0       Everything, including administration.
approver       yes       view,approve,apply             0      0       Review plans, approve and apply them.
netops         no        view,plan,apply                1      0       Network operators
operator       yes       view,import,edit,plan,...     0      0       ...
viewer         yes       view                           0      0       Look at TrueUp without changing anything.
```

- **`role list`** shows every role with its actions and how many users and groups it is granted or mapped to.
- **`role create <name> [--action <a>] [--description <d>]`** records a custom role; `--action` may be repeated, and a role created without one grants nothing until updated. Names are 1 to 64 characters of lowercase letters, digits, dots, underscores and hyphens, starting with a letter or digit, and can't reuse a built-in's name.
- **`role update <name> [--action <a>...] [--description <d>]`** replaces the role's whole action set or description, whichever flags are given; at least one is needed.
- **`role delete <name>`** removes a custom role. A role still granted to a user or mapped to a group is refused: revoke those grants first, so no one loses actions silently.
- **`user grant` and `user revoke`** add and remove a role from an account; the change is visible on the account's next request.

```console
$ netbox-trueup-ai user grant alice netops
granted netops to alice
$ netbox-trueup-ai user revoke alice netops
revoked netops from alice
```

Every change is audited as the operating system user running the command; reading isn't. The signed-in web UI shows the same facts, and everything these commands do, on the Users, Roles and Groups pages under **Administration**, visible to accounts holding the `admin` action.

## Check NetBox and fetch the library

```sh
netbox-trueup-ai netbox check
netbox-trueup-ai source fetch
```

`netbox check` connects, checks NetBox's release and the token, and lists what the token can read, add and change; it exits with 5 if it can read everything but can't write something, or can't find out what it can write, which is fine while you only compare ([Connecting to NetBox](configuration.md#connecting-to-netbox)). `source fetch` downloads the library's latest commit into the cache, records the fetch in the database, and loads the definitions the library's files hold into the database, which takes a few seconds ([Fetching sources](configuration.md#fetching-sources)). Fetch again whenever you want the library's latest version: `list` and `compare` read the definitions of the version last fetched from the database, unless you give them `--fetch`.

## Export the permissions TrueUp's token needs

To set up a least-privilege token, write the NetBox permissions TrueUp needs as a JSON file:

```sh
netbox-trueup-ai permissions export -o json > trueup-permissions.json
```

The file is a JSON array of NetBox `ObjectPermission` objects, exactly what `POST /api/users/permissions/` takes. It grants view on the object types TrueUp reads (manufacturers, device types and their component templates), add and change on the object types it writes (the same types), view on `netbox_branching.branch` when `netbox.branching` is on, and add on `netbox_branching.branch` when `netbox.branching` and `netbox.manage_branches` are on. It never grants delete, netbox-branching's change, merge, revert, archive, sync or migrate, NetBox Changes' bypass, or a superuser. The permissions have no constraints: a constrained view hides objects and branches from TrueUp, and following treats a hidden branch as deleted and gives back its links. They name no users or groups.

NetBox 4.7.2 has no UI bulk import for ObjectPermissions, so import the file through the API, with a token that may add permissions (a superuser or an administrator):

```sh
curl -X POST -H "Authorization: Bearer $NETBOX_TOKEN" \
  -H "Content-Type: application/json" \
  --data @trueup-permissions.json \
  https://netbox.example.com/api/users/permissions/
```

Then assign the imported permissions to the service account's user or group in NetBox, and create its token with `write_enabled` on if it applies plans: the export cannot set the token's `write_enabled`. NetBox doesn't enforce unique permission names, so importing twice creates duplicates: import once, or delete the old TrueUp permissions first. `netbox check` checks what TrueUp needs, not what else the token may do, and doesn't check constraints.

`netbox.protect_main` doesn't change the export: it only changes whether runs target main or a branch. `netbox.manage_branches` on with `netbox.branching` off is a warning and adds no branch permissions. The command reads the configuration for `netbox.branching` and `netbox.manage_branches`, but needs neither the database nor NetBox, and is not audited. Without `-o json`, it prints a summary of the permissions and the import command. It exits 0 on success, 1 when writing output fails, 2 for a usage error, and 3 for a configuration error ([ADR 0043](adr/0043-export-the-permissions-trueups-token-needs.md)).

## List what the library defines

```sh
netbox-trueup-ai list
```

`list` prints each source's summary, then each manufacturer followed by its device types, then warnings and invalid files. It reads them from the database, not NetBox, in about a second for the whole library. A manufacturer is derived from each name the library's device types give, since the library has no files for manufacturers, with the slug NetBox's web UI would make from the name, marked `(derived)`. TrueUp uses a derived slug only to create a manufacturer, never to change one NetBox has.

A file that fails is reported with its path, line, column, field and reason, and skipped, such as a value NetBox would refuse. [Listing definitions](configuration.md#listing-definitions) describes what `list` reads, how it validates each file, and its JSON.

To find a device type, search the manufacturer, model and part number, ignoring case:

```sh
netbox-trueup-ai list --search r640
```

```text
SOURCE              REF     VERSION                                   FILES  INVALID  WARNINGS  MANUFACTURERS  DEVICE TYPES
devicetype-library  master  193473cbce8d8ce8171779dc9d76b9fd22ea8e7c  13374  0        4         0              1

SOURCE              TYPE         MANUFACTURER  MODEL           SLUG                 FROM
devicetype-library  device type  Dell          PowerEdge R640  dell-poweredge-r640  device-types/Dell/PowerEdge-R640.yaml

Warnings:
  devicetype-library: manufacturers "GL-iNet" and "GL.iNet" would both get the slug "gl-inet", which NetBox gives to one manufacturer only: ...
  ...
```

The search takes a few hundredths of a second, since it reads only the database, and the warnings and invalid files are the whole source's, as without one. A file's name needn't match its model: `device-types/A10/TH4440.yaml` defines the "Thunder 4440 ADC", which `--search thunder` finds.

## Compare with NetBox

```sh
netbox-trueup-ai compare
```

```text
NetBox:  https://netbox.example.com, release 4.7.2

SOURCE              REF     VERSION                                   COMPARED  IN STEP  DIFFERING  ABSENT  CONFLICTS  MISSING  INVALID  WARNINGS
devicetype-library  master  193473cbce8d8ce8171779dc9d76b9fd22ea8e7c  7         5        1          0       1          0        0        4

7 objects compared: 5 in step, 1 differing, 0 absent, 1 in conflict.

13774 definitions NetBox hasn't got weren't compared: --all compares every definition, and --manufacturer or --model those named.

OUTCOME    TYPE          MANUFACTURER  MODEL           NETBOX  DIFFERENCES  SOURCE              FROM
conflict   manufacturer  NETGEAR       -               -       -            devicetype-library  1 file
candidate  device type   Dell          PowerEdge R640  #3      1            devicetype-library  device-types/Dell/PowerEdge-R640.yaml

Conflicts:
  manufacturer "NETGEAR": devicetype-library (1 file): its slug matches NetBox's manufacturer #3, "Netgear"

Differences:
  device type Dell "PowerEdge R640", NetBox #3, in devicetype-library (device-types/Dell/PowerEdge-R640.yaml):
    FIELD     devicetype-library  NETBOX
    u_height  1                   2

Warnings:
  devicetype-library: manufacturers "NETGEAR" and "Netgear" would both get the slug "netgear", ...
```

By default `compare` compares what NetBox has: the definitions that match one of its objects, or would collide with one. The summary counts each source's definitions by outcome, then the objects they define, and says how many definitions NetBox hasn't got, which aren't compared. The table below it lists every object compared that isn't in step with NetBox, with the source and file of each of its definitions; those in step are only counted. Then come the conflicts, the differences of each object, with a column for each definition, and the warnings and invalid files that `list` would show. With one source, each object has one definition; [Several sources](#several-sources) shows more.

### Outcomes

Each definition is matched with NetBox's objects by NetBox's own uniqueness rules: a manufacturer's name, and its slug; a device type's manufacturer and model, and its manufacturer and slug ([ADR 0025](adr/0025-match-by-netbox-uniqueness-rules.md)). One of those rules is the definition's identity: a manufacturer's name, and a device type's manufacturer and model.

| Outcome | Means | Importing it would |
| --- | --- | --- |
| candidate | Its identity matches one NetBox object, and no other rule matches a different object. | link it to that object |
| absent | Nothing in NetBox matches it. | create it |
| conflict | Another rule matches an object that isn't its match, so NetBox couldn't hold both. | wait for a person to decide |

A candidate with no differences is **in step**. Some conflicts you will meet:

- A device type whose model matches one device type, and whose slug another: two device types of NetBox's are the library's one.
- A device type whose slug alone matches: often a device type renamed in the library, or in NetBox.
- A manufacturer whose name NetBox lacks, but whose derived slug another has: the library's `NETGEAR` beside NetBox's `Netgear`. Settle it in NetBox, by giving one of them another slug, or in the library.

Values are compared exactly, case and white space included, as NetBox's database compares them: `Dell` and `dell` are different manufacturers, to NetBox's import as to TrueUp. A device type whose manufacturer NetBox lacks is absent, and its JSON says what the manufacturer's own definition found. A NetBox that holds two objects with the same name or slug, which its own rules forbid, can't say which one a definition is: the definition is a conflict, and so are the device types of a manufacturer NetBox holds twice.

### Differences

A candidate's fields are compared as NetBox stores them, so that only real differences show: `u_height: 1` equals NetBox's `1.0`, text is compared after trimming white space at both ends, as NetBox trims it, and a blank choice equals NetBox's null.

Only the fields a definition sets are compared. devicetype-library leaves out fields such as `end_of_life` and `exclude_from_utilization`, and many of its files leave out `airflow` or `part_number`: whatever NetBox holds there isn't a difference, since TrueUp won't manage those fields ([ADR 0006](adr/0006-manage-only-linked-objects.md)). A derived value, such as a manufacturer's slug, isn't a difference either: TrueUp uses it only to create the manufacturer. JSON output shows every field side by side, these included.

### Component templates

A device type's component templates are matched with NetBox's by name, within the device type, exactly, and compared field by field as the device type's own fields are ([ADR 0026](adr/0026-compare-children-by-their-key.md)):

- A template the library lists and NetBox hasn't got is one difference, shown as `present` and `missing`, however many fields it sets.
- A template only NetBox has, such as one added by hand, is listed under "Only in NetBox", but isn't a difference: TrueUp never removes one, so the device type can still be in step.
- A field the library leaves out, such as an interface's `enabled`, isn't managed, as for a device type.
- A power outlet's `power_port` compares by the name of the power port it refers to.
- A front port's mappings, which the library lists apart as `port-mappings`, are compared within the front port, each by its position on it, as NetBox keeps them ([ADR 0027](adr/0027-nest-port-mappings-in-their-front-port.md)). A mapping's rear port compares by its name, and its `rear_port_position` as a field. A front port NetBox hasn't got is one difference, its mappings and all; a mapping only NetBox has, on a front port the library lists, is listed under "Only in NetBox", but isn't a difference.

A difference names its template by its list and name, such as `interfaces["eth0"].type`, and a mapping by its front port and position, such as `front_ports["FP1"].rear_ports[1].rear_port`. TrueUp reads the library's lists as NetBox's own import does: an interface's `bridge`, which NetBox's import ignores, isn't compared, and neither is a console or rear port's `_is_power_source`, which is for the library's own tests. A file is invalid, since NetBox's import would refuse it, if it names a template twice, has a power outlet whose power port the device type hasn't got, or a port mapping whose front or rear port it hasn't got, maps to a rear port position beyond the rear port's positions, or maps a front or rear port's position that another mapping maps too. A front port position beyond the front port's positions is no error, to NetBox's import or to TrueUp.

### Several sources

Two sources can define the same device type: devicetype-library, and a repository of your own with the device types you have changed or added. `compare` groups their definitions into objects, by type and identity as NetBox would store them: two device types with the same manufacturer and model, white space at the ends aside, are one object ([ADR 0032](adr/0032-compare-definitions-across-sources-as-objects.md)).

```text
SOURCE              REF     VERSION                                   COMPARED  IN STEP  DIFFERING  ABSENT  CONFLICTS  MISSING  INVALID  WARNINGS
devicetype-library  master  193473cbce8d8ce8171779dc9d76b9fd22ea8e7c  7         5        1          0       1          0        0        4
our-types           main    5d41402abc4b2a76b9719d911017c592ae31a2f1  2         1        1          0       0          0        0        0

7 objects compared: 5 in step, 1 differing, 0 absent, 1 in conflict.

13775 definitions NetBox hasn't got weren't compared: --all compares every definition, and --manufacturer or --model those named.

OUTCOME    TYPE          MANUFACTURER  MODEL           NETBOX  DIFFERENCES  SOURCE              FROM
conflict   manufacturer  NETGEAR       -               -       -            devicetype-library  1 file
candidate  device type   Dell          PowerEdge R640  #3      2            devicetype-library  device-types/Dell/PowerEdge-R640.yaml
                                                                            our-types           device-types/Dell/R640.yaml

Conflicts:
  manufacturer "NETGEAR": devicetype-library (1 file): its slug matches NetBox's manufacturer #3, "Netgear"

Differences:
  device type Dell "PowerEdge R640", NetBox #3, in devicetype-library (device-types/Dell/PowerEdge-R640.yaml) and our-types (device-types/Dell/R640.yaml):
    FIELD                devicetype-library  our-types  NETBOX
    u_height             1                   2          2
    interfaces["iDRAC"]  missing             present    missing
```

- Each definition is compared with NetBox on its own, and keeps its outcome: the sources' counts count definitions. Here the library's R640 differs from NetBox in its height, and our-types' in its iDRAC interface.
- Each object has an outcome too, which the objects' line counts and `--exit-code` uses: a conflict if one of its definitions is, if a source defines it twice, or if it clashes, and otherwise its definitions' outcome. It is in step when NetBox and every definition agree, so a difference between two sources is a difference of the object, even where NetBox agrees with one of them.
- An object's table has a column for each definition, sources in the configuration's order, then NetBox's. A definition that doesn't set a field leaves its cell `not set`; one without a template shows it `missing`, or `-` where it hasn't the template's front port either.
- A source that defines one object twice makes it a conflict, with a column for each file, such as `our-types (1)` and `our-types (2)`.
- Two objects clash when importing both would leave NetBox with two objects with the same name or slug that NetBox hasn't got yet, such as two models one manufacturer defines with one slug: each is a conflict. A manufacturer's derived slug counts only where NetBox hasn't got the manufacturer, since TrueUp would only create it. Clashes are looked for among the objects compared: with `--all` against an empty NetBox, the library's NETGEAR and Netgear, and three other pairs, are conflicts.
- By default, an object NetBox has is compared with every definition of it: a definition whose unique values match nothing in NetBox, since its slug differs from the one another source's definition gives, is compared, recorded and counted as absent.

### Objects TrueUp manages

Once you [import](#import-and-link) an object, `compare` compares it with the NetBox object its link names, by its ID, whatever NetBox calls it now ([ADR 0038](adr/0038-compare-linked-objects-by-id.md)):

```text
5 objects compared, 4 managed: 2 in step, 1 differing, 0 absent, 0 requested, 1 in conflict, 0 orphaned, 1 missing.

OUTCOME   TYPE          MANUFACTURER  MODEL           NETBOX  DIFFERENCES  SOURCE              FROM
conflict  manufacturer  NETGEAR       -               -       -            devicetype-library  1 file
missing   device type   Huawei        NE8000-X8       #11     -            devicetype-library  device-types/Huawei/NE8000-X8.yaml
linked    device type   Dell          PowerEdge R640  #3      1            devicetype-library  device-types/Dell/PowerEdge-R640.yaml

Missing:
  device type Huawei "NE8000-X8", link #3, following devicetype-library (device-types/Huawei/NE8000-X8.yaml): NetBox hasn't #11 any more, or the token can't see it ('netbox-trueup-ai netbox check' says what it can read); devicetype-library (device-types/Huawei/NE8000-X8.yaml): its manufacturer and model match NetBox's device type #12, Huawei "NE8000-X8"; to stop managing it: netbox-trueup-ai unlink devicetype-library --manufacturer 'Huawei' --model 'NE8000-X8', then import it again

Differences:
  device type Dell "PowerEdge R640", NetBox #3, in devicetype-library (device-types/Dell/PowerEdge-R640.yaml), which link #4 follows:
    FIELD  devicetype-library  NETBOX
    model  "PowerEdge R640"    "PowerEdge R640 (old)"
```

Which link an object is compared as is the rule `import` uses to say what is managed already: the link to the NetBox object its identity matches, the links that follow one of its definitions, and those that recorded its identity. An object two links claim is a conflict, and is compared by its identity alone.

| Outcome | Means | What to do |
| --- | --- | --- |
| linked | Compared with the linked object, by its ID, and nothing else collides. A model renamed in its file is a difference, which the next plan makes. | nothing, or let a plan update what differs |
| requested | A request, which a plan is to create; with a NetBox ID, NetBox has it now, and `import` or a plan links it in place. | let a plan create it |
| orphaned | Its link follows a definition that isn't there. JSON's `orphaned` says why: `file_gone`, `file_invalid`, `identity_gone` (a derived manufacturer renamed upstream), `several_definitions`, or `source_not_configured`. | unlink it, or follow another definition, as the output says |
| missing | NetBox hasn't got the linked object any more, in main or the branch compared. The output says what its definition matches now. | unlink it, and import it again |
| conflict | As above; for a linked object, also its new name or slug colliding with another NetBox object, or two links claiming it. | settle it in NetBox or the source |

- **Only what the link follows counts.** A linked object's definition that the link follows, its primary, manages its fields: the object differs only where NetBox and the primary do, as a plan would compare them, and is a conflict only where the primary collides with another NetBox object, or its source defines the object twice. Other sources' definitions are shown beside it, each with its own outcome, but don't make it differ. A link that follows NetBox (`follow --netbox`) manages nothing, so its object is in step.
- **Linked objects NetBox's listings miss**, such as a device type moved in NetBox to a manufacturer no definition names, are read by their IDs.
- **Links alone.** A link whose definition has gone, and that no definition compared claims, is listed alone, with its NetBox object, or the object it recorded where NetBox hasn't got it.
- **A link's source that couldn't be read**, such as one never fetched, can't say whether its definition is there: the source's error is reported, and its links aren't called orphaned.
- **In a branch**, linked objects are read by their IDs there, so one deleted in the branch alone is missing there and linked in main.

### Choosing what to compare

- By default, `compare` compares what NetBox has, candidates and conflicts, and every object a link or request of this NetBox claims, absent included. A definition of another object NetBox hasn't got is counted, but not compared, listed or recorded. It is matched with NetBox by its unique values alone, the fields NetBox keeps unique, which TrueUp keeps beside each definition, and only what is compared is read whole ([ADR 0030](adr/0030-compare-what-netbox-has-by-default.md)).
- `compare devicetype-library` compares only the sources named, and leaves out the links and requests that follow other sources, those of sources no longer configured, and those that follow NetBox; but a link of another source that claims an object compared, such as one to the NetBox object a definition of the sources named matches, still claims it, and nothing in it is managed, since the definition the link follows isn't compared.
- `--manufacturer NAME` compares that manufacturer and its device types, absent included. Repeat it for more. TrueUp then reads only those manufacturers' device types from NetBox.
- `--model MODEL` compares the device types with that model, in every manufacturer, absent included, and their manufacturers, from every source that defines them, which importing them needs. Repeat it for more. With `--manufacturer`, it compares only those manufacturers' device types with that model, and the manufacturers.
- `--manufacturer` and `--model` choose links and requests by the object each recorded too, as `unlink` does, and compare what each one's file defines now: `--model "PowerEdge R640"` finds the link to an R640 whose file the library has renamed, and compares the new model with it.
- A name matches as NetBox would store it: without white space at either end, and otherwise exactly, case included. A name no source defines gets a warning, and the exit code 4, so that a mistyped name doesn't pass for a comparison in step.
- `--all` compares every definition, as `compare` did before step 14 of the roadmap, and every link and request. It can't be given with `--manufacturer` or `--model`.
- `--fetch` fetches each source first, as `source fetch` does.

### Exit codes

| Code | Means |
| --- | --- |
| 0 | Every source was read and its comparisons recorded, and every file is valid, whatever the outcomes. |
| 1 | The command couldn't run: NetBox can't be reached, runs another release, refuses the token, or the token can't read manufacturers, device types or the component templates compared, or the database can't be opened or written. Also when `netbox.branching` is on and NetBox hasn't netbox-branching 1.2.x, or the branch `--branch` names doesn't exist, isn't ready, or stops being ready while it is read. |
| 2 | A name given isn't a configured source, `--all` is given with `--manufacturer` or `--model`, either of them or `--branch` is given white space alone, or `--branch` is given with `netbox.branching` off. |
| 3 | The configuration is invalid, or `netbox.url` or the token isn't set. |
| 4 | Some sources couldn't be read, or their comparisons recorded, or some files are invalid, or no source defines a manufacturer `--manufacturer` names or a model `--model` names. The rest is compared and printed as usual. |
| 5 | Only with `--exit-code`: everything was read, and some objects compared are absent, requested, orphaned, missing or in conflict, or differ, from NetBox or between sources, or for a linked object, between its primary and NetBox. |

`--exit-code` counts only what was compared, so by default it suits a scheduled job that should fail when what NetBox has falls behind the library; with `--all`, it fails while NetBox lacks anything the library defines.

### Permissions

TrueUp sees what the token's permissions let it see. A token that can't read manufacturers, device types or one of the kinds of component template at all fails the command, naming what it can't read; `netbox check` lists them all. A permission with constraints, such as one limited to some manufacturers, can't be detected: what it hides shows as absent, or for a template as missing.

### Recorded comparisons

Each run records the comparison of each definition it compared with NetBox, alone, in the database, as the latest of that definition in main, or in the branch compared ([Compare in a branch](#compare-in-a-branch)), replacing the one before there, by its link's NetBox ID where a link claims its object, with the outcome `linked` or `missing`: when it was made, against which version of the source and which NetBox, and the result, as `--output json` prints it. By default, and with `--all`, a run's comparisons replace all of the source's in main or that branch, so the comparisons of definitions NetBox no longer has go; with `--manufacturer` or `--model`, the other definitions keep the comparisons recorded before. Comparisons in main and in each branch are kept apart: comparing in a branch leaves main's as they were. Loading a version of the source removes the comparisons of the definitions it no longer holds, and of files that no longer read, which define nothing: the invalid file is reported instead, and its comparison returns when it reads again. A comparison is recorded only against the version of the source that the database holds, as the database loaded it: if the source was fetched or loaded again while it was compared, nothing is recorded for it, and `compare` says so and exits with 4. A definition compared because another source's definition of its object matches NetBox is recorded too, so whether a definition has a record after a default run can depend on the sources compared with it, though what the record says doesn't. An object's comparison isn't recorded: it is built again by merging its definitions' records, as `compare` merges them, with the links that claim it, which say which definition is its primary. The web UI will read these records; for now they are in the `comparisons` table.

## Compare in a branch

Where NetBox has [netbox-branching](https://github.com/netboxlabs/netbox-branching) 1.2.x, TrueUp can read NetBox through one of its branches, once `netbox.branching` is on ([Branches](configuration.md#branches)):

```sh
export TRUEUP_NETBOX_BRANCHING=true
netbox-trueup-ai netbox branches
```

```text
NetBox:     https://netbox.example.com, release 4.7.2
Branching:  on, netbox-branching 1.2.4; main is protected (netbox.protect_main), so runs use branches only

TARGET  NAME              SCHEMA ID  OWNER   LAST SYNC             TRUEUP      DESCRIPTION
branch  lab-device-types  f3ih5j6p   alice   2026-11-26T23:21:32Z  run 3 open  New Juniper types
branch  chg0012345        k2mf8qzt   trueup  -                     created     Created by NetBox TrueUp AI for carol, change CHG0012345

2 other branches aren't ready: 1 merged, 1 merging. --all lists them.
```

`netbox branches` lists what a run can target: the branches that are ready, and main where `netbox.protect_main` is off, or `netbox.branching` is. `--all` lists every branch with its status, those that aren't ready marked `-` in TARGET. TRUEUP says which branches TrueUp created, and the state of each one's latest run. `netbox branches` also follows TrueUp's branches first, as every command that connects does ([When a branch is merged or deleted](#when-a-branch-is-merged-or-deleted)), and lists what it recorded under `Followed in NetBox:`. `--output json` prints `url`, `netbox_version`, `branching`, `branching_version`, `protect_main`, `main` (whether main is a target), `branches`, each with `id`, `name`, `schema_id`, `status`, `target`, `owner`, `description`, `last_sync`, `created_by_trueup` and `run`, its latest run's `id` and `state`, or null, `not_ready`, the count of the others by status, `followed`, each branch following recorded, with its `schema_id`, `name`, `state`, `event`, `links_promoted`, `links_given_back`, the `run` it ended and `comparisons_removed`, and `warnings`. With `netbox.branching` on, it opens TrueUp's database, as every command that follows does, migrating it if it is older. It exits with 1 when the token can't view NetBox's branches, which needs the view permission on `netbox_branching.branch`, or TrueUp's database can't be opened or read, and with 5 when it listed them but couldn't follow every branch, which `warnings` explain.

Then read through a branch by its name:

```sh
netbox-trueup-ai netbox check --branch lab-device-types
netbox-trueup-ai compare --branch lab-device-types
```

`netbox check --branch` checks that every object type can be read, added and changed through the branch, and that the branch holds every type TrueUp writes, in an IN BRANCH column. `compare --branch` compares with what the branch holds, and says so: `NetBox:  https://netbox.example.com, release 4.7.2, branch "lab-device-types" (f3ih5j6p)`. Without `--branch`, and with branching on, it compares with main, even while main is protected, and says `main`. The branch must exist and be ready, or the command exits with 1; if it stops being ready while it is read, such as when someone starts merging it, the command stops with an error that says so. `--branch` with branching off exits with 2.

### Create a branch

With branch management on too, `netbox.manage_branches`, TrueUp creates branches for runs to plan in ([Branches](configuration.md#branches)). Without it, people create branches in NetBox, and TrueUp uses them.

```sh
export TRUEUP_NETBOX_MANAGE_BRANCHES=true
netbox-trueup-ai netbox branches create chg0012345 --change CHG0012345
```

```text
Created branch chg0012345 (k2mf8qzt) in https://netbox.example.com, owned by trueup.
It is ready: 'netbox-trueup-ai plan --branch chg0012345' plans in it.
```

`netbox branches create NAME` creates the branch, with the description `Created by NetBox TrueUp AI for carol`, and the change reference `--change` gives, and waits until NetBox's worker has provisioned it, which copies main and takes seconds or minutes as NetBox grows: `--wait` at most, 10 minutes by default, and `--wait 0` not at all. A name NetBox has already is refused before anything is sent. The create is a write to NetBox: recorded as started before it is sent, sent once, never retried, and audited as `branch.created`. If its outcome is unknown, such as when it timed out, TrueUp looks the name up ten seconds after it was sent: a branch of that name owned by the token's user is the one it created. Plan in the branch as in any other; TrueUp never deletes a branch, so people delete the branches it created in NetBox once their runs are done. It exits with 0 when the branch is ready; 1 when the command failed; 2 for usage, such as a bad name, or `netbox.branching` or `netbox.manage_branches` off; 3 for configuration; 4 when NetBox refused it, or has a branch of that name, and nothing was created; and 5 when it was created but isn't ready, because its provisioning failed, is still running, or the wait was stopped, or when whether it was created is unknown. `--output json` prints `ok`, `url`, `created`, `ready`, `branch`, as `netbox branches` lists one, `request_id`, `change`, `waited`, in seconds, and `warnings`.

## Import and link

TrueUp manages only the NetBox objects you import ([ADR 0006](adr/0006-manage-only-linked-objects.md)). Importing an object NetBox has links it: TrueUp manages that NetBox object from then on, following its definition. Importing one NetBox hasn't got requests it, for a plan to create. Nothing is written to NetBox yet: plans, which a person reviews, will do that ([Plan](#plan)).

```sh
netbox-trueup-ai import --manufacturer Netgear
```

```text
NetBox:  https://netbox.example.com, release 4.7.2, main

ACTION     TYPE          MANUFACTURER  MODEL     NETBOX  FOLLOWS             FILE
linked     manufacturer  Netgear       -         #1      devicetype-library  derived
linked     device type   Netgear       GS105     #10     devicetype-library  device-types/Netgear/GS105.yaml
requested  device type   Netgear       GS108     -       devicetype-library  device-types/Netgear/GS108.yaml

Refused:
  device type Netgear "GS110TP": devicetype-library (device-types/Netgear/GS110TP.yaml): its manufacturer and slug match NetBox's device type #12, Netgear "GS110TPv3"

4 objects: 2 linked, 1 requested, 1 refused.
```

`import` compares the definitions it is given with NetBox, as `compare` does, and acts on each object's outcome:

| Outcome | Importing it |
| --- | --- |
| candidate | links it to the NetBox object it matches |
| absent | requests it: the next plan creates it, and links it |
| conflict | refuses it, saying why: settle the clash in NetBox or the source first |

- **Say what to import.** `--manufacturer` imports a manufacturer and its device types, and `--model` device types by model, as `compare` chooses them; repeat either for more. `--model` compares the device types' manufacturers but doesn't import them: a manufacturer NetBox has is left as it is, and a plan creates one it hasn't got. With `--model`, `--manufacturer` narrows the device types to those manufacturers', and doesn't choose the manufacturers themselves. `--existing` imports every object NetBox has that a source defines, what `compare` compares by default: the first import into a NetBox that already holds the library's device types. `--all` imports every definition, requesting everything NetBox hasn't got. `import` alone is refused, since importing changes what TrueUp manages.
- **Several sources.** An object that two sources define is refused until you choose: `import our-types --model "PowerEdge R640"` imports it from `our-types` alone. Source names narrow what is compared, as for `compare`. A source that can't be read, such as one never fetched, stops the whole import, since it might define any of the objects.
- **Already managed.** An object linked or requested already is left as it is, following what it follows, and the output says so, with the command that switches it; `follow` does. That includes one linked or requested from a source or file not compared now, found by the object it recorded, so an object never gets a second link or request; two that claim one object are refused, naming both. A request whose object NetBox has now, because someone created it, is linked in place when its own definition is compared. One found by the object it recorded is left as it is, since its file may define another model now: `follow` switches it, and importing from that source then links it. A request whose own file defines another model now, renamed upstream, records that model, so that `links`, `unlink` and `follow` choose it by its new name. Commands that notes suggest quote names for the shell, as `--manufacturer 'Dell' --model 'PowerEdge R640'`.
- **Main, and branches.** A link serves NetBox's main and every branch, since netbox-branching keeps an object's ID in all of them. So `import` compares with main, also with `netbox.branching` on and main protected: importing changes what TrueUp manages, not what NetBox holds ([ADR 0037](adr/0037-link-each-netbox-object-once-for-every-target.md)).
- **What a link follows.** A link follows its definition's file, whatever the file defines: a model renamed in the library is a rename the next plan makes. A link whose file goes, or whose source is no longer configured, stays until you unlink it.
- **Exit codes.** 0 when every object chosen was linked or requested, or already was; 4 when nothing was imported, because a source couldn't be read or was fetched or loaded again meanwhile, or when some files are invalid or a name matches nothing (the rest is imported); 5 when some objects were refused. `--output json` prints `objects`, each with `type`, `identity`, its comparison's `outcome`, `netbox_id`, `collisions`, `unresolved`, `duplicated_in`, `clashes` and `columns`, without rows, then `action` (`linked`, `requested`, `already_linked`, `already_requested` or `refused`), `why`, `link`, `follows` and `reasons`, with `counts` by action, `sources` as `compare` gives them, and `recorded`.

Once imported, objects are compared with their NetBox objects by their IDs: see [Objects TrueUp manages](#objects-trueup-manages).

### Follow another definition, or NetBox

```sh
netbox-trueup-ai follow our-types --model "PowerEdge R640"
netbox-trueup-ai follow --netbox --model "PowerEdge R640"
```

`follow SOURCE` switches the linked objects chosen, and requests, to that source's definition of them, which must be the same object: a candidate for the NetBox object the link names, or absent, for a request. `follow --netbox` leaves the objects as NetBox has them: plans change none of their fields, but they stay managed, and `import` won't link them again. A request can't follow NetBox, since a plan would have nothing to create it from. Objects the source defines that nothing links or requests are left out and counted, and listed when named with `--manufacturer` or `--model`, so `follow our-types --all` switches whatever our-types defines that is linked. Links of objects the source doesn't define are left as they are. A switch to a file another link follows now, as when files move upstream, is refused, naming that link: if this `follow` switches that one away, follow again. A request whose object NetBox has now is switched and stays a request, and `import` from that source then links it. Exit codes are those of `import`, with 4 too when nothing chosen is linked, and 5 for objects refused, such as one whose definition in that source matches another NetBox object.

### Unlink, and list what is linked

```sh
netbox-trueup-ai unlink --model "PowerEdge R640"
netbox-trueup-ai unlink old-source --all
netbox-trueup-ai links
```

`unlink` stops managing the objects chosen, leaving each in NetBox as it is, and withdraws requests. It chooses by the object each link recorded and, with source names, by the source it follows, configured or not, without reading NetBox, so links whose file or source has gone can be unlinked too. It exits with 4 when a name or source matches nothing. `links` lists the links and requests of the NetBox `netbox.url` names, and counts those of any other NetBox, such as one `netbox.url` named before, which TrueUp leaves alone. Links are recorded by `netbox.url` with its scheme and host in lower case, and without a default port or trailing slash, so `https://NetBox.example.com:443/` and `https://netbox.example.com` share them. `--output json` prints `links`, each with `id`, `type`, `identity`, `state`, `netbox_id`, `follows`, `requested_at` and `linked_at`, `counts`, and `other_netboxes`.

## Plan

A plan says what to write to NetBox, in main or in a branch, to bring every object TrueUp manages in step with the definition its link follows. Nothing is written: a plan is for a person to review, and to apply later ([ADR 0040](adr/0040-plan-in-runs-against-main-or-a-branch.md)).

```sh
netbox-trueup-ai plan --change CHG0012345
```

```text
Plan 12 in run 3: main of https://netbox.example.com (NetBox 4.7.2), change CHG0012345
It starts run 3.
Sources: devicetype-library 9c41e07a52bd1f0e8d7c6b5a4f3e2d1c0b9a8f7e

create   manufacturer Huawei  devicetype-library, derived from 1 file; linked when applied
create   device type Huawei / NE8000-X8  devicetype-library device-types/Huawei/NE8000-X8.yaml
           with 18 module bay templates created
update   device type Generic / Wall box, 1 UTP plug #12  devicetype-library device-types/Generic/wall-box-1-utp-plug.yaml
           u_height  1 → 0
           front_ports["Port 1"].rear_ports  cleared first, then set again: [{"position":1,"rear_port":{"id":300},"rear_port_position":2}] → []
           rear_ports["Port 1"].positions  2 → 1
           front_ports["Port 1"].rear_ports[1].rear_port_position  2 → 1
blocked  device type NETGEAR / GS510TLP  needs dcim.manufacturer["NETGEAR"], which is a conflict

2 objects to create, 1 to update (24 operations); 1 blocked; 30 in step.
Review it again with 'netbox-trueup-ai run show'.
```

`plan` compares what links and requests claim, as `compare` does, in main or in the branch `--branch` names, and plans for each object, then prints the sources' warnings and invalid files, as `compare` does:

| Action | What the plan does |
| --- | --- |
| `create` | creates a request's object, with every field its definition sets and its templates; and an object those need that NetBox hasn't got, such as a device type's manufacturer, from the needing object's source, or else the only source that defines it, linked when the plan is applied |
| `update` | changes the managed fields of a linked object that differ, and those of its templates, and creates the templates only its definition has |
| `link` | links a request whose object NetBox has now when the plan is applied, and updates it as a linked object |
| `blocked` | leaves out an object NetBox would refuse to take as planned, or one it would write or link that NetBox gives no ETag, with the reasons, and each object that needs it |

- **ETags.** Each update is planned with the ETag of the object as `plan` read it, so that applying it fails if someone has changed the object since. NetBox makes an object's ETag of its `last_updated`, or else its `created`, and gives none to an object with neither, such as one loaded from a fixture: a plan that would write one, or link one, is blocked, until someone edits it in NetBox, which gives it one. A link has an ETag too, so that applying it can tell that the object is still as it was reviewed.
- **Nothing is deleted.** Orphaned, missing and conflicting objects, and links that follow NetBox, are reported as `compare` reports them. Templates only NetBox has are left as they are.
- **Front port mappings.** NetBox refuses a front port's set of mappings if it holds one the port already has, so a front port whose mappings change, and has some, is updated twice: cleared, then set, with its rear ports' changes between.
- **Runs.** A plan goes in its target's open run, which `plan` starts if there is none: each target, main or a branch, has one open run at a time. The run's newest plan is the one to apply, and supersedes the one before. A plan with no operations, its objects all in step or blocked, starts no run, and is printed but not recorded, unless a run is open.
- **Change references.** `--change` records a ticket's number or URL with the plan, and in its audit events: at most 100 characters, without control characters, line breaks or bidirectional controls. Each plan has only its own: a plan without `--change` has none, whatever the plan before it had.
- **Choosing what to plan.** Source names, `--manufacturer` and `--model` narrow what is planned, as they narrow `compare`. A source that can't be read stops the plan.
- **Branches.** With `netbox.branching` on, `--branch NAME` plans in that branch, which must be ready. While `netbox.protect_main` is on, main can't be planned in: name a branch. Links serve main and every branch alike.
- **Exit codes.** 0 when the plan was built, and recorded unless it was empty with no run open; 2 for `--branch` with `netbox.branching` off, main protected with no branch named, which with `netbox.manage_branches` on suggests `netbox branches create`, or a `--change` that isn't a change reference; 4 when nothing was recorded: a source couldn't be read, a name matched nothing, nothing chosen is linked or requested, or a source was loaded, or the links changed, while the plan was built, or the branch named was merged, as TrueUp last followed it; 5 when the plan was built but some objects are blocked, orphaned, missing or in conflict, or some files are invalid, which leaves out what they define.
- **JSON.** `--output json` prints `ok`, `recorded`, `run`, `started`, `superseded`, `warnings` and `plan`: its `id`, `state`, `change`, `built_at`, `release`, `netbox`, `scope`, which is `linked` or `selection`, with the `sources`, `manufacturers` and `models` named, each empty where none is, `sources` with their loads, and their `files`, `invalid_files` and `problems` as `compare` gives them, `counts` by action and of operations, `objects`, each with `type`, `identity`, `name`, `action`, `netbox_id`, `link`, `definition`, `prerequisite`, `reasons`, `orphaned`, which says why as `compare` does, and the numbers of its `operations`, and `operations`, in the order to apply, each with `seq`, `kind`, `object_type`, `object`, `path`, `netbox_id`, `link_id`, `new_link`, `etag` or `etag_from`, `body`, exactly as it will be sent, and `changes`, each with `path`, `before` and `after`. A body refers to an object the plan creates as `{"$operation": N}`, which applying replaces with the ID that create gives.

### Review, finish and abandon runs

```sh
netbox-trueup-ai run list
netbox-trueup-ai run show
netbox-trueup-ai run show --branch lab --plan 11
netbox-trueup-ai run finish
netbox-trueup-ai run abandon 3
```

`run list` lists the runs, open ones first, each with its target, its branch's state as TrueUp last found it (open, merged, archived or deleted, when and by whom it was merged, and whether TrueUp created it), its state, times, who started it and its plans. `run show` prints a plan again from the database, as `plan` printed it, without reading NetBox: the plan ready to apply in main's open run, or in the run given by its ID, or in the open run of the branch `--branch` names; `--plan N` chooses another of its plans. A plan applied gives what became of each object and each operation; one superseded, or closed or abandoned with its run before it was applied, keeps what it did for each object, but not its operations. A run takes its branch's name from its latest plan, while each plan keeps the name it read. `run finish` ends a run and closes its plan unapplied; `run abandon` abandons both, and gives back the links its applies made to objects only the run's branch holds: each request linked there is a request again, and any other such link is removed. Links an earlier run of the branch made stay. Neither reads or writes NetBox, so either works when NetBox or the branch has gone, and the next plan of the target starts a new run. Nor do they follow the branch first: a run abandoned after its branch was merged, before a command followed the merge, gives back links to objects main now holds, which the next plan in main links again; run `compare` first to follow it. Each exits with 4 when no run, or no plan, matches, or a plan of the run is being applied, and with 2 when `--branch` names branches of several open runs, which a branch renamed can leave: name the run by its ID.

## Apply

`apply` writes a plan to NetBox: the plan with the number given, which must be its run's ready plan, of the NetBox `netbox.url` names, so that what is written is what was reviewed ([ADR 0041](adr/0041-apply-plans-once-and-recover-by-reading-netbox.md)). Whoever runs it approves the plan: there is no prompt, since the number is the confirmation.

```sh
netbox-trueup-ai apply 12
```

```text
Applied plan 12 of run 3 to main of https://netbox.example.com, approved by carol, change CHG0012345

created  manufacturer Huawei #41  linked
created  device type Huawei / NE8000-X8 #208  with 18 templates created; linked
updated  device type Generic / Wall box, 1 UTP plug #12

2 objects created, 1 updated, in 24 operations, in 3.1 s.
'netbox-trueup-ai run finish 3' finishes the run; 'netbox-trueup-ai compare' shows the objects in step.
```

- **Target.** The plan is written where it was planned: main, or its run's branch, which must still exist and be ready, with `netbox.branching` on. A plan of main can't be applied while `netbox.branching` and `netbox.protect_main` are on, as it can't be planned.
- **Before writing,** `apply` checks that the plan is still current: the release that built it is this one, NetBox's version is the one it read, a branch holds every type it writes, every source it read has the load it read, every file it used is as it was, and every link it acts for is as it was. If not, nothing is written, the plan stays ready, and `apply` says why: plan again, and apply the new plan.
- **Writing.** The operations are written in order, each placeholder replaced with the ID its create gave, and templates of one type for one device type created together, at most 100 at a time, which NetBox makes all or none of. Every write's changelog message is `TrueUp plan 12 by carol`, so NetBox's history leads to the plan, and to who approved it, though NetBox records TrueUp's token as the user who made the change. Updates send the ETag the plan read: if someone has changed the object since, NetBox refuses it, and the apply stops, the plan stale. NetBox records a front port's mapping changes without the message, and a change of its mappings alone without an entry for the front port, but with the request ID it gives every change of a request, which `apply --output json` and `history` show.
- **A write that fails is never sent again.** NetBox refusing a write, a write that couldn't be sent, or one whose outcome is unknown, such as one that timed out, stops the apply. TrueUp reads NetBox to tell whether a write whose outcome is unknown was made, ten seconds after it failed. What was written is recorded, so planning again picks up from there: objects made are in step, or linked if their link wasn't recorded.
- **Main protected.** A deployment can refuse writes to main, so that every change goes through a branch, which TrueUp can't tell in advance. A write to main that NetBox refuses as a request, rather than for one of its fields, says that main may be protected, and how to plan in branches instead.
- **One at a time.** Only one plan of a NetBox is applied at a time, to main or any branch. A second `apply` doesn't wait: it exits with 4, saying which plan is being applied, by whom, from which host and since when. While a plan is applied, or its apply was interrupted and not yet recovered, `import`, `follow` and `unlink`, and `plan`, `run finish` and `run abandon` of its run, change nothing, and exit with 4.
- **Stopping.** Ctrl-C stops the apply before its next write, and records it stopped; a second Ctrl-C stops it at once, which may leave the write being sent unrecorded, for recovery. An apply that stops lists the object it stopped at as `stopped`, and any it reached but didn't finish as `partly`.
- **Recovery.** An apply that was killed, or lost its database, leaves its plan applying. The next `apply` recovers it first: it reads NetBox, in the plan's target, or in main if the plan's branch was merged, archived or deleted, to tell whether each write left unrecorded was made, records it, marks the plan failed, as interrupted, or, if every write it sent was recorded, as they say, and goes on to apply the plan given. A write main holds of a branch deleted since is uncertain, since whether the branch was merged can't be told. If that was the plan interrupted, it stops there, with 5: plan again. `apply --recover` recovers and applies nothing.
- **Exit codes.** 0 when every operation was applied, or with `--recover` every apply interrupted was recovered; 1 when the command failed, or was stopped; 2 for usage, such as a plan of a branch with `netbox.branching` off; 3 for configuration; 4 when nothing was written: the plan isn't ready, isn't its run's latest, is of another NetBox, release or NetBox version, is no longer current, or another plan is being applied; 5 when the apply stopped part way, or the plan given was interrupted and is recovered.
- **JSON.** `--output json` prints `ok`, `plan`, with its `id`, `run`, `state`, `target` and `change`, `approver`, `operations`, each with `seq`, `kind`, `object_type`, `object`, `path`, `netbox_id`, the ID it made or wrote, `result`, `error` and NetBox's `request_id`, `stopped`, with the operation it stopped `at`, its `reason` and `error`, `recovered`, each plan recovered first, with its operations and why it stopped, `counts`, by result, and `warnings`.

An operation's result is `succeeded`; `stale`, when NetBox refused it as changed since the plan read it, or reading it showed it had changed; `refused`, with NetBox's errors; `not_sent`; `not_made` or `uncertain`, for a write whose outcome was unknown, when NetBox, read again, hadn't got it or couldn't tell; or `started`, for a write whose apply was interrupted and not yet recovered. An operation not reached has none. `run show` gives each operation's result, and `history` lists them.

### What TrueUp wrote

`history` lists the writes plans made or tried, oldest first, with who approved each plan:

```sh
netbox-trueup-ai history --model NE8000-X8
```

```text
Plan 12 of run 3, main of https://netbox.example.com, approved by carol, change CHG0012345
  2026-12-10T09:30:02Z     2  create device type Huawei / NE8000-X8 #208  succeeded
  2026-12-10T09:30:02Z     3  create module bay template module_bays["LPU 1"] of Huawei / NE8000-X8 #5310  succeeded

Plan 15 of run 4, main of https://netbox.example.com, approved by dave
  2026-12-14T16:02:40Z     1  update device type Huawei / NE8000-X8 #208  succeeded
        u_height  15 → 16
```

Source names, `--manufacturer` and `--model` choose writes by the definition each was planned from; `--run N`, `--plan N` and `--change REF` by plan; and `--since` and `--until` by when each was sent, as `audit` takes them. It lists the latest 100 that match; `--limit N` lists more or fewer, and `--limit 0` all of them. `--output json` prints `{"writes": [...], "more": ...}`, each write with its `at`, `plan`, `run`, `target`, `change`, `approver`, `seq`, `kind`, `object_type`, `object`, `name`, `path`, `netbox_id`, `result`, `error`, `request_id`, `changes`, `source` and `file`. `audit` says who did what, and `history` what TrueUp did to NetBox's objects.

## When a branch is merged or deleted

People merge, revert, archive and delete branches in NetBox; TrueUp never does. With `netbox.branching` on, `compare`, `import`, `follow`, `plan`, `apply`, `netbox branches` and `netbox branches create` first follow the branches TrueUp ran in or created, and log what they record on stderr:

```text
time=2026-12-15T09:40:12.123Z level=INFO msg="branch lab-device-types was merged in NetBox by alice: 2 links now serve every target; run 3 finished; 4 comparisons in it removed" branch=f3ih5j6p
```

- **Merged.** The objects the branch's plans created are main's now, with the IDs they had in the branch, so their links serve every target: `compare` in main finds them linked. The branch's open run is finished, with its ready plan, and its comparisons are removed. A branch NetBox archived, which it does only to a merged branch, is followed alike.
- **Deleted.** Main is read by the IDs of the links only the branch held: those whose objects main holds serve every target, since the branch was merged before it was deleted; the rest are given back, as abandoning the run gives them back, so each request is planned again. The run is finished if the branch was merged, as far as main shows, and abandoned otherwise; a branch whose runs only updated objects main has leaves main nothing to show, so its run is abandoned, and the log says main can't tell.
- **Reverted.** The revert is recorded, with a warning, and no links move: the objects the merge brought aren't in main now, so `compare` in main reports their links missing, until the branch is merged again.

Following happens once: the next command finds nothing to do. While a plan of the NetBox is being applied, or its apply was interrupted, nothing is followed, and the warning names `apply --recover`. A branch being reverted is left until the revert ends, and a branch recorded merged counts as reverted only once NetBox has it ready again. If NetBox's branches, or main, can't be read, the command warns and goes on: until a branch is followed, other targets see the links only it holds as the requests they were, and plans leave them out. If TrueUp's database fails as it follows, the command stops, with 1. A plan of a run that following finished or abandoned can't be applied, and a branch recorded merged takes no more plans. NetBox hides a branch the token can't view as if it were deleted, so give the token's user the view permission on every branch TrueUp runs in: a branch recorded deleted that a plan finds in NetBox again, ready, is open again, with a warning and `branch.restored`, its earlier runs staying as they ended. `run list` shows each run's branch as TrueUp last found it, and `audit --action branch.merged` lists the merges followed, with `link.promoted`, `link.reverted` and `link.removed` for the links each changed, each naming the plan that made the link.

## See who changed what

Every action that changes what TrueUp manages, what NetBox holds, or what sources TrueUp reads is recorded in an audit log in the database, never changed or deleted ([ADR 0034](adr/0034-audit-what-changes-what-trueup-manages.md)). So far that is what fetching changes, with `source fetch`, or with `list` or `compare` and `--fetch`: a source added, its kind, URL or ref changed, a new version fetched, and a source no longer configured removed; and what importing, following and unlinking change: an object linked (`link.added`) or requested (`request.added`), what one follows switched (`link.primary_changed`), and one unlinked (`link.removed`) or a request withdrawn (`request.withdrawn`). Fetching a version TrueUp holds, loading, listing and comparing change nothing that is audited, and nor does importing an object already managed, or one refused. A command that can't tell who runs it fetches and imports nothing. Planning is recorded too: a run started (`run.started`), a plan built (`plan.built`), and a run finished (`run.finished`) or abandoned (`run.abandoned`), with each link its applies made that only its branch held given back (`link.reverted`, `link.removed`). So is applying: a plan applied (`plan.applied`), started as its apply starts and completed as it ends; each write, an object created (`object.created`) or updated (`object.updated`), started before it is sent and completed with its outcome and NetBox's request ID; each link the apply makes (`link.added`); and an interrupted apply recovered (`plan.recovered`).

```sh
netbox-trueup-ai audit
```

lists the latest 100 events, oldest first, each with who acted, when, and what changed:

```text
#12  2026-11-23T09:30:01Z  source.new_version  succeeded
    by carol (uid 1000), on ops1, at the command line
    about source devicetype-library
    before: 3f2a1b9c0d4e
    after: 9c41e07a52bd
    ref: master
```

At the command line, who acted is the operating system user running the command, found by its user ID, never from `$USER`; a user ID the system's user database lacks, as in some containers or for users from a directory such as LDAP, is shown alone. A command that can't read the user database, or the host's name, stops before it changes anything, saying why. A command run through sudo records the user who ran sudo too, by name and user ID, from the variables sudo sets; whoever runs a command could set those themselves, so the actor, found by user ID, is the one to trust. Narrow the list with `--since` and `--until`, each an RFC 3339 time or a duration back from now (`90m`, `24h`, `7d`), with `--since` before `--until`, `--actor NAME`, which matches a user ID too, and the name or ID of the user who ran sudo (so it also finds commands whose sudo variables name that user), `--action ACTION`, repeatable, `--source NAME`, `--run N` and `--plan N`, and `--change REF`, the events of every plan recorded with that change reference, exactly, once trimmed of white space as `plan` trims it; `--limit N` lists more or fewer of the latest, and `--limit 0` all of them. `--output json` prints `{"events": [...], "more": ...}`, each event with its `actor` as an object, and `more` true when `--limit` left older ones out.

## Reading the JSON

With `--output json`, `compare` prints one document whose fields scripts can rely on ([ADR 0018](adr/0018-cli-conventions.md)):

- `ok`: whether every source was read and recorded, and every file is valid;
- `scope`: what was compared: `netbox`, what NetBox has, by default; `selection`, what `--manufacturer` and `--model` name; or `all`;
- `netbox`: its `url`, `version` and `branch`, the branch compared in, with its `id`, `name` and `schema_id`, or null for main; and `compared_at`, in UTC;
- `sources`: for each, `name`, `format`, `ref`, `version`, `ok`, `error`, `files`, `invalid_files`, `definitions` and `compared`, of which, by default, `definitions` − `compared` is how many NetBox hasn't got, the counts of the definitions compared by their own outcome, `in_step`, `differing`, `absent`, `conflicts` and `missing`, and `problems`, as `list` gives them;
- `counts`: the objects compared, `compared`, and by their outcome, `in_step`, `differing`, `absent`, `conflicts`, `requested`, `orphaned` and `missing`, and `managed`, those a link or request claims;
- `objects`: each object compared, with every definition of it, in the order of their first definitions, sources in the configuration's order;
- `warnings`, each with a `message`.

Each object has:

- `type` and `identity`, as NetBox would store it, such as `{"manufacturer": {"name": "Dell"}, "model": "PowerEdge R640"}`;
- `outcome`, `in_step`, `netbox_id` (null unless the identity matches, or for a linked object, its link's, whether NetBox has it or not) and `differences`, the count of rows that differ and are managed, between definitions as well as with NetBox, or for an object a link claims, between its primary and NetBox;
- `collisions`, every definition's, each once, each with its `rule`, such as `["manufacturer", "slug"]`, and the NetBox object's `netbox_id` and `identity`, and its `path`: empty for an object such as a device type, and the template's path, such as `["interfaces", {"name": "eth0"}]`, for one of two templates NetBox holds under one name. A port mapping's collision has a null `netbox_id`, since NetBox gives mappings no ID;
- `unresolved`: references to objects NetBox lacks, each once, each with its `field`, `type`, `key`, `netbox_ids`, the objects that all have the key when NetBox holds more than one, and the `outcome` of the object it refers to, which is compared with it, or null;
- `duplicated_in`: the sources that define the object more than once;
- `links`: the links and requests that claim it, each as `links --output json` gives one, empty where nothing does; `primary`, the index in `columns` of the definition its link follows, or null; and `orphaned`, why its link is orphaned, or null;
- `clashes`: each with its `rule`, the `values` the object's definitions in `columns`, by their index, and the definitions in `with`, each with the other object's `type` and `identity` and the definition's `source`, `path` and `derived_from`, would all leave NetBox holding;
- `columns`: the versions compared, each definition first, with its `source`, `path` (null for a derived manufacturer), `derived_from` and `unmapped`, the lists of children the file holds that TrueUp is to read but doesn't yet, which for devicetype-library is always empty (inventory items, which TrueUp doesn't support, get a warning instead), and its own comparison with NetBox's `outcome`, `in_step`, `differences` and `collisions`; then NetBox's object, with its `netbox_id`, when there is one;
- `rows`: each field any version sets, with its `path`, a list of steps, one `cell` per column, `{"value": ...}` or `{}` where that version doesn't set the field, `differs`, `managed`, where some definition manages the field, or in an object a link claims, where its primary does, and then `differs` where its primary and NetBox do, and `derived`, where some definition's value was derived, and `netbox_id`, which is null but on a template's row. A port mapping's row has none, since NetBox gives mappings no ID.

The database records each definition's comparison as an object of that definition alone prints, but without `duplicated_in`, `clashes`, `links`, `primary` and `orphaned`, and without its column's own comparison, which the record holds at its top; its `identity` is as the definition gives it, and an unresolved reference's `outcome` is that of the same source's definition of what it refers to.

A path is a list of steps: a field's or a list's name, as a string, and a template's key, as an object. So a device type's own field is `["u_height"]`, an interface is `["interfaces", {"name": "eth0"}]`, and its type `["interfaces", {"name": "eth0"}, "type"]`. A front port's mapping at position 1 is `["front_ports", {"name": "FP1"}, "rear_ports", {"position": 1}]`, and its rear port `["front_ports", {"name": "FP1"}, "rear_ports", {"position": 1}, "rear_port"]`. A template's own row, whose path ends at its key, says whether each version has it, as `true` or `false`, with NetBox's template's `netbox_id`; it is managed when the library lists the template. Rows for a template's fields follow it, for each field the library sets or NetBox holds something other than its default, and then its mappings' rows, if it is a front port. Where NetBox hasn't got the front port, its mappings' rows leave NetBox's cell `{}`.

With more than one definition, NetBox's cell isn't the second: find NetBox's column by its `kind`, as the questions below do.

Some questions it answers, with [jq](https://jqlang.org):

```sh
# The device types NetBox lacks, as manufacturer and model: only --all, or
# a selection, compares those.
netbox-trueup-ai compare --all -o json | jq -r '.objects[]
  | select(.type == "dcim.devicetype" and .outcome == "absent")
  | "\(.identity.manufacturer.name)\t\(.identity.model)"'

# Every field and template that differs, with each source's value and
# NetBox's, a template's path written as interfaces[eth0].type.
netbox-trueup-ai compare -o json | jq -c 'def text: map(if type == "object" then "[\([.[] | tostring] | join(","))]" else . end) | join(".") | gsub("\\.\\["; "[");
  .objects[] | select(.differences > 0) | .columns as $columns
  | ($columns | map(.kind) | index("netbox")) as $netbox
  | {model: .identity.model, netbox_id, fields: [.rows[] | select(.differs and .managed) | . as $row
  | {field: (.path | text),
     sources: [range($columns | length) | select($columns[.].kind == "definition") | {source: $columns[.].source, value: $row.cells[.].value}],
     netbox: (if $netbox then .cells[$netbox].value else null end)}]}'

# The templates and port mappings NetBox lacks, by device type.
netbox-trueup-ai compare -o json | jq -c 'def text: map(if type == "object" then "[\([.[] | tostring] | join(","))]" else . end) | join(".") | gsub("\\.\\["; "[");
  .objects[] | (.columns | map(.kind) | index("netbox")) as $netbox | select($netbox != null)
  | {model: .identity.model, missing: [.rows[] | select((.path[-1] | type == "object") and .managed and .cells[$netbox].value == false)
  | .path | text]} | select(.missing != [])'

# The templates and port mappings only NetBox has, or for a linked object,
# that the definition it follows hasn't got, which TrueUp leaves alone, with
# templates' IDs.
netbox-trueup-ai compare -o json | jq -c 'def text: map(if type == "object" then "[\([.[] | tostring] | join(","))]" else . end) | join(".") | gsub("\\.\\["; "[");
  .objects[] | .identity.model as $model | .primary as $primary | (.columns | map(.kind) | index("netbox")) as $netbox | select($netbox != null)
  | .rows[] | select((.path[-1] | type == "object") and .cells[$netbox].value == true
    and ((if $primary != null then [.cells[$primary]] else .cells[:$netbox] end) | map(.value == true) | any | not))
  | {model: $model, path: (.path | text), netbox_id}'

# The conflicts, with what each collides with in NetBox, the sources that
# define it twice, the objects it clashes with, and the links that claim it.
netbox-trueup-ai compare -o json | jq -c '.objects[] | select(.outcome == "conflict")
  | {identity, collisions, duplicated_in, clashes, links: [.links[].id]}'

# The objects TrueUp manages that need a person: orphaned, with why, and
# missing, with what each one's link follows.
netbox-trueup-ai compare -o json | jq -c '.objects[] | select(.outcome == "orphaned" or .outcome == "missing")
  | {outcome, orphaned, identity, netbox_id, links: [.links[] | {id, follows}]}'
```

## Try it against a disposable NetBox

To see a comparison without a NetBox of your own, start the disposable one this repository uses for its tests (Docker needed, [internal/netboxtest](../internal/netboxtest/README.md)):

```sh
make netbox-up
export TRUEUP_NETBOX_URL=http://127.0.0.1:8000
export TRUEUP_NETBOX_TOKEN_FILE=$PWD/.cache/netbox/token
```

Never point these commands, or the token in that file, at another NetBox.

Then import a few of the library's device types through NetBox's own YAML import, in its web UI, signed in as `admin` with the password `insecure-test-only`:

1. Under Devices, Manufacturers, Import, paste the manufacturers, with the slugs `list` shows:

   ```yaml
   - name: Dell
     slug: dell
   ```

2. Under Devices, Device Types, Import, paste a file from the library, such as `device-types/Dell/PowerEdge-R640.yaml`, as it is.

Run `netbox-trueup-ai compare`: the manufacturer and the device type you imported are compared, and in step, and the rest of the library is counted. `netbox-trueup-ai compare --manufacturer Dell` adds Dell's other device types, absent. Edit the device type in NetBox, such as its height, and compare again to see the difference. `make netbox-down` removes it all.
