# step17-branching-netbox-decisions

> Maintainer answers for step 17 (test NetBox with netbox-branching), all settled 2026-11-26: merges out, main protection deferred; PR #37 opened 2026-11-26

Step 17, `test: run a disposable NetBox with netbox-branching`, branch `test/netbox-branching` from main
6e3256e. Full draft with sources: `.cache/step17/decisions.md`; state: `.cache/step17/state.md`.

**Answers (2026-11-26):**

- **Merges are out.** "We should not be concerned about merges. That is a human interaction that we don't
  want to automate. We'll sync in the new values, but a human needs to do the merge." No
  `merge_validators` stand-in, merge helper or merge tests. Reword the roadmap's step 17 bullet and ADR
  0033's "Bad" consequence that mention `merge_validators`.
- **Main protection: deferred to future work.** The maintainer said protect_main is applied at the
  netbox-branching level, not NetBox Changes'; public netbox-branching 1.2.4 has no such setting or code.
  They have no system with main protection and suspect the advertised "main branch protection" may be an
  event rule; they will chase it up. (An event rule can't refuse a write: events flush only after the
  request succeeded. `CUSTOM_VALIDATORS` or a plugin's signal receiver can.) No main-write stand-in in step
  17; add a backlog item to the roadmap. Step 23's "main may be protected" error has nothing to test against
  until then. Don't reword docs or [[m2-plan-decisions]] / [[design-against-open-source-netbox]] (which call
  protect_main NetBox Changes') until the maintainer reports back.
- **Accepted as drafted:** 1 one `compose.yaml` with `stock` and `branching` profiles (postgres and valkey
  shared; built services have `build: {context: branching}` and no `image`); `compose.go` learns
  `profiles` and `build`; Dockerfile FROM must equal the stock image; worker lists no ports; environments
  kept identical by a test. 2 image in `internal/netboxtest/branching/` (Dockerfile, hash-pinned
  `requirements.txt` with 1.2.4's wheel, `plugins.py`), built by netboxtest via testcontainers with a
  content-hash tag and KeepImage, `make netbox-up` uses `--build`, no collectstatic, default
  `provision_workers`; no test plugin is needed now. 3 worker in the branching profile only, `ps` health
  check, Start waits for `rq-workers-running` >= 1. 8 CI matrix `Integration tests (stock|branching)` plus
  an aggregate `Integration tests` job, so the ruleset is unchanged.

**Also accepted (round 3, "fine as drafted"):** 6 `Start(ctx)` picks the profile from `NETBOXTEST_PROFILE`
(default `stock`, other values an error); `NetBox` gains `Profile`, `CreateBranch` (waits for ready; fails on
`failed`, a stopped worker with its log tail, or ctx) and `InBranch` (Post/Patch/Delete/Get with
`X-NetBox-Branch`). 7 whole suite per profile; `make test-integration`/`netbox-up NETBOX_PROFILE=branching`,
`netbox-down` removes either, `make schema` on stock. 9 Dependabot `pip` entry ignoring minor/major, no
`docker` entry. 10 tests: status (plugin 1.2.4, workers) per profile, branch ready, branch write isolated,
compose_test cases, dead worker via a stand-in container. 11 docs + roadmap backlog item for main protection,
ADR 0035 (ADR 0033's body is NOT edited: accepted ADRs aren't; the ADR index notes 0035 against it).

**Why:** TrueUp never merges (ADR 0033); a person merges in NetBox. How main protection works isn't known
from public sources.

**How to apply:** keep merges and main protection out of step 17; step 24's tests will still need a branch a
"person" merged, added then. Related: [[m2-plan-decisions]].

**State (2026-11-27):** PR #37 merged 2026-11-27 as 4742456 (squashed from b4f5ad6, 84964a0, e0dfe3f). Six `/code-review high` rounds (5 and 6 nits only), security review clean, 47/47 mutations killed,
both profiles' integration runs pass. Deviation from decision 1, said in the PR: the worker lists a
placeholder `expose: ["8080"]`, since testcontainers publishes an image's EXPOSE ports on every interface
when none are listed. The plugin wheel turns 7 days old 2026-11-27 18:36 UTC (noted in the PR). Next:
step 18, prompt in `.cache/next-session-prompt-step18.md`.
