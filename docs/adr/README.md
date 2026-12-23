# Architecture decision records

An architecture decision record (ADR) captures one significant decision: the problem, the options we considered, what we chose and what follows from it. They explain *why* the project is the way it is, to future contributors and to AI agents.

## Index

| ADR | Title | Status |
| --- | --- | --- |
| [0001](0001-record-architecture-decisions.md) | Record architecture decisions | Accepted |
| [0002](0002-license.md) | License under Apache 2.0 | Accepted |
| [0003](0003-initial-netbox-target.md) | Target NetBox 4.7 first | Accepted |
| [0004](0004-contribution-workflow.md) | Contribution workflow | Accepted, with an exception for Dependabot's routine updates in [0031](0031-merge-routine-dependabot-updates-automatically.md) |
| [0005](0005-ai-first-development.md) | AI-first development | Accepted, with an exception for Dependabot's routine updates in [0031](0031-merge-routine-dependabot-updates-automatically.md); canonical instructions are harness-neutral with thin adapters in [0044](0044-keep-agent-instructions-harness-neutral.md) |
| [0006](0006-manage-only-linked-objects.md) | Manage only objects a person has imported | Accepted; links are per NetBox object, to their primary's file, since [0037](0037-link-each-netbox-object-once-for-every-target.md) |
| [0007](0007-provenance-and-changelog-messages.md) | Keep provenance in TrueUp, and mark NetBox writes with changelog messages only | Accepted; the message is the plan's number and its approver alone, in [0041](0041-apply-plans-once-and-recover-by-reading-netbox.md) |
| [0008](0008-describe-object-types-with-specs.md) | Describe NetBox object types with declarative specs | Accepted |
| [0009](0009-source-kinds-and-format-adapters.md) | Read sources through source kinds and format adapters | Accepted |
| [0010](0010-write-through-reviewed-plans.md) | Write to NetBox only through reviewed plans | Accepted |
| [0011](0011-store-state-with-sqlc-and-goose.md) | Store state in SQLite or PostgreSQL through sqlc and goose | Accepted |
| [0012](0012-layered-configuration.md) | Layer configuration from flags, environment, file and database | Accepted |
| [0013](0013-compose-objects-across-sources.md) | Compare objects across sources side by side, and compose them field by field | Accepted |
| [0014](0014-audit-every-action.md) | Record every action in an append-only audit log, and stream it out | Accepted |
| [0015](0015-sign-in-and-provisioning.md) | Sign in with OpenID Connect, SAML or local accounts, provision with SCIM, and never trust proxy headers | Accepted; amended by [0046](0046-sign-in-methods-and-proxy-authentication.md) for opt-in proxy authentication from trusted proxies |
| [0016](0016-permissions-and-approval-policies.md) | Scoped permissions, and approval policies and change references that can be turned on | Accepted; NetBox decides merges without a change request integration since [0033](0033-runs-against-main-or-a-chosen-branch.md) |
| [0017](0017-netbox-branches.md) | Write plans through NetBox branches where teams want them | Superseded by [0033](0033-runs-against-main-or-a-chosen-branch.md) |
| [0018](0018-cli-conventions.md) | CLI conventions: command names, exit codes and machine-readable output | Accepted; `follow`, `unlink` and `links` join the top-level verbs in [0037](0037-link-each-netbox-object-once-for-every-target.md), `run` the nouns in [0040](0040-plan-in-runs-against-main-or-a-branch.md), and `apply` and `history` the verbs in [0041](0041-apply-plans-once-and-recover-by-reading-netbox.md) |
| [0019](0019-own-netbox-rest-client.md) | Read and write NetBox through our own REST client on net/http | Accepted; how it writes is in [0039](0039-write-to-netbox-once.md) |
| [0020](0020-git-sources-with-go-git.md) | Fetch Git sources with go-git v6, leaving out files larger than the limit | Accepted |
| [0021](0021-forward-only-migrations-when-opening.md) | Migrate the database forward only, when a command opens it | Accepted |
| [0022](0022-postgresql-schema-and-advisory-locks.md) | Keep TrueUp's PostgreSQL tables in a schema of their own, and order processes with advisory locks | Accepted |
| [0023](0023-check-specs-against-the-schema-with-plain-json.md) | Check specs against a snapshot of NetBox's OpenAPI schema, read with plain JSON decoding | Accepted |
| [0024](0024-read-source-files-as-pyyaml-does.md) | Read source files as PyYAML does, within fixed limits, and validate them with santhosh-tekuri/jsonschema | Accepted |
| [0025](0025-match-by-netbox-uniqueness-rules.md) | Match definitions to NetBox by its uniqueness rules, compare them side by side, and record each comparison as compare prints it | Accepted; compare prints objects merged from the comparisons it records since [0032](0032-compare-definitions-across-sources-as-objects.md) |
| [0026](0026-compare-children-by-their-key.md) | Compare a device type's component templates by their key, with a row for each child, and leave children only NetBox has unmanaged | Accepted |
| [0027](0027-nest-port-mappings-in-their-front-port.md) | Compare port mappings as children of their front port, keyed by position | Accepted; a plan clears a front port's mappings before setting them, since NetBox refuses one it has, in [0040](0040-plan-in-runs-against-main-or-a-branch.md) |
| [0028](0028-no-inventory-item-templates.md) | Don't support inventory item templates | Accepted |
| [0029](0029-keep-a-lookup-table-of-definitions.md) | Keep each source's definitions in the database, and read them from there | Accepted |
| [0030](0030-compare-what-netbox-has-by-default.md) | Compare what NetBox has by default, matching definitions by their unique values first | Accepted; links and requests join the default scope in [0038](0038-compare-linked-objects-by-id.md) |
| [0031](0031-merge-routine-dependabot-updates-automatically.md) | Merge Dependabot's patch and minor updates of Go modules and test databases automatically, once every required check passes | Accepted |
| [0032](0032-compare-definitions-across-sources-as-objects.md) | Compare definitions across sources as objects, merged from each definition's own comparison | Accepted; in an object a link claims, only its primary manages rows since [0038](0038-compare-linked-objects-by-id.md) |
| [0033](0033-runs-against-main-or-a-chosen-branch.md) | Sync against main or a chosen NetBox branch, with branches turned on by settings, and leave merging to people | Accepted; the test NetBox stands in for neither a refused merge nor a protected main since [0035](0035-test-against-netbox-with-and-without-branching.md); TrueUp creates branches but never deletes one, and an archived branch was merged, in [0042](0042-follow-a-runs-branch-and-create-branches.md) |
| [0034](0034-audit-what-changes-what-trueup-manages.md) | Audit what changes what TrueUp manages, as the operating system user at the command line, in the change's own transaction | Accepted |
| [0035](0035-test-against-netbox-with-and-without-branching.md) | Test against NetBox with and without netbox-branching, from one Compose file, with the plugin pinned by hash into an image built locally | Accepted |
| [0036](0036-read-netbox-through-a-branch-named-on-the-command-line.md) | Read NetBox through a branch named on the command line, and keep a comparison for each target | Accepted; comparisons of a branch that has ended are removed when it is followed, in [0042](0042-follow-a-runs-branch-and-create-branches.md) |
| [0037](0037-link-each-netbox-object-once-for-every-target.md) | Link each NetBox object once, for every target, to the file its primary definition is in | Accepted |
| [0038](0038-compare-linked-objects-by-id.md) | Compare linked objects with their NetBox objects by ID, as their links claim them | Accepted |
| [0039](0039-write-to-netbox-once.md) | Write to NetBox once, and say whether NetBox refused the write or may have made it | Accepted |
| [0040](0040-plan-in-runs-against-main-or-a-branch.md) | Plan in runs against main or a branch | Accepted |
| [0041](0041-apply-plans-once-and-recover-by-reading-netbox.md) | Apply plans once, and recover by reading NetBox | Accepted; `run abandon`'s events of links given back name the plan that made each, in [0042](0042-follow-a-runs-branch-and-create-branches.md) |
| [0042](0042-follow-a-runs-branch-and-create-branches.md) | Follow what becomes of a run's branch, and create branches where branch management is on | Accepted |
| [0043](0043-export-the-permissions-trueups-token-needs.md) | Export the permissions TrueUp's token needs | Accepted |
| [0044](0044-keep-agent-instructions-harness-neutral.md) | Keep agent instructions harness-neutral, with thin adapters | Accepted |
| [0045](0045-web-ui-side-navigation-and-themes.md) | Serve a NetBox-native web UI with a side navigation and built-in themes | Accepted |
| [0046](0046-sign-in-methods-and-proxy-authentication.md) | Sign in with local accounts, OpenID Connect, SAML, trusted proxy headers or SCIM | Accepted |
| [0047](0047-sessions-and-openid-connect-library.md) | Store sessions in our own table and sign in with OpenID Connect using go-oidc and oauth2 | Accepted |
| [0049](0049-custom-roles-and-permissions.md) | Keep roles in the store: seeded built-ins, custom action subsets, grants to users and groups | Accepted |
| [0050](0050-https-mtls-and-trusted-proxies.md) | Serve HTTPS directly or behind a trusted proxy, with mTLS and forwarded headers | Accepted |

## When to write one

Write an ADR in the same pull request when a change:

- adds a runtime dependency or replaces a tool;
- changes how data is stored, or the database schema strategy;
- changes a public interface: CLI, configuration, HTTP API or file formats;
- changes the security posture: authentication, permissions, secrets or supply chain;
- adds or drops a supported platform, database or NetBox version.

When in doubt, write one. A short ADR costs little; a forgotten reason costs a lot.

## How to write one

1. Copy [template.md](template.md) to `NNNN-short-title.md`, using the next free number.
2. Fill it in. Keep it short; link to issues and PRs for detail.
3. Add it to the index above.

ADRs are not edited after they are accepted, apart from fixing typos and broken links. To change a decision, write a new ADR that supersedes the old one, and set the old one's status to `superseded by ADR-NNNN`.
