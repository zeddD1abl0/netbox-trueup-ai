# step18-netbox-branches-decisions

> Step 18 (find and read NetBox's branches): all 9 decisions accepted as drafted 2026-11-27; PR #41 opened 2026-11-27, with a header probe added after the silent-failure review

Step 18, `feat(netbox): find and read NetBox's branches`, branch `feat/netbox-branches` from main 4742456
(PR #37 merged 2026-11-27 as 4742456). Full draft with findings and sources: `.cache/step18/decisions.md`;
state: `.cache/step18/state.md`; declined review items: `.cache/step18/declined.md`.

**Answers (2026-11-27):** "They are all agreed. There might be future changes, but this works currently."
Accepted as drafted:

- 1 `netbox.branching` (false) and `netbox.protect_main` (true), env + flag, new `kindBool` (true/false any
  case, YAML booleans; `--netbox-branching` alone is true); explicit `protect_main` with branching off warns.
- 2 plugins read in `checkVersion`'s status read; 1.2.`<patch>` with any suffix; branching on + missing, null
  or other version is an error (exit 1); installed + off a warning; `plugins` not an object always an error,
  absent an error only with branching on. `Info` gains Branching, BranchingVersion, Branch.
- 3 `--branch` by name only, trimmed, resolved via `?name=` plus an exact local check, without the header;
  schema ID checked `^[a-z0-9]{8}$`; missing/not ready exit 1; `c.InBranch(b)` binds; branch reads never
  send the header; the plugin's non-JSON 400s from NetBox to a header request are a typed error wrapping
  `ErrBranchRefused`, quoted, never retried, no re-read.
- 4 `netbox branches`: ready only, `--all` for the rest; main listed with protect_main off or branching off;
  branching off lists main alone without reading branches, exit 0; 403 on the list is exit 1.
- 5 `compare` reads main while protected; `--branch` with branching off is exit 2; `netbox check` adds a
  `netbox_branching.branch` row with branching on, counted in ok/exit 4; `check --branch` reads through it.
- 6 comparisons keyed `(source, definition_id, branch)`, branch = schema ID or '' for main, plus
  branch_name and branch_netbox_id; whole runs remove only their target's; migration 00006.
- 7 tests as drafted; 8 docs as drafted, ADR 0036.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]); they expect the
design may change later, so don't over-build for cases beyond step 18.

**How to apply:** follow these in step 18; flag deviations in the PR and `.cache/step18/state.md`.
Related: [[step17-branching-netbox-decisions]], [[design-against-open-source-netbox]].

**State (2026-11-27):** merged as 51df4db, all 13 checks green. Before merging: PR #41 open (ee44b04, 2b57d88, daf581b, 81e90e1, c98e5f9, be16f9e on
`feat/netbox-branches`). Three `/code-review high` rounds (round 3 nits only), security review clean,
13/13 mutations killed, both profiles' integration runs pass (25/25). Additions beyond the decisions, said in
the PR: InBranch takes a ctx and probes the header with a schema ID that can't exist (a proxy dropping
X-NetBox-Branch would read main silently; ErrBranchHeaderIgnored); InBranch refuses branching off and a
branch not ready; names kept whole (<=100 chars); compare names the target in text only with branching on;
Info.Warnings became []Warning with keys. Declined (in PR): malformed plugins with branching off (decision 2,
raised three times), other plain-text 400s blamed on the branch (decision 3). Next: step 19 prompt in
`.cache/next-session-prompt-step19.md`.
