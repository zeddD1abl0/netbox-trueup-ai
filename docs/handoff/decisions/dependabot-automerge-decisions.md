# dependabot-automerge-decisions

> Maintainer approved auto-merging Dependabot's routine updates (PR #32, ADR 0031); repo settings done, follow-ups after merge

On 2026-11-20 the maintainer asked for Dependabot PRs to auto-merge and accepted the proposed scope: patch and minor updates of Go modules and the test databases' images (postgres, valkey) merge themselves; majors, prereleases, GitHub Actions, go-git/go-billy betas, the NetBox image and any change to go.mod's go/toolchain line wait for the maintainer. Implemented in PR #32 (`ci/dependabot-auto-merge`): `.github/workflows/dependabot-auto-merge.yml`, a go-git Dependabot group, ADR 0031 (an exception to ADR 0004/0005, numbered 0031 because PR #27 holds 0030).

The maintainer applied the settings themselves: "Allow auto-merge" on, and "Integration tests" added to the `main` ruleset's required checks (the first ruleset save silently failed on a passkey problem; check with `gh api repos/<owner>/<repo>/rules/branches/main`).

**Why:** routine updates waited 1–5 days for a click; the maintainer reviews the rule instead of each update.

PR #32 merged 2026-11-20. First runs worked: #31 (Go group, four minors) and #28 (postgres 18.4 → 18.6, classed minor) were turned on and merged by `app/github-actions`; #29 got no run (not rebased onto the workflow) and #30 (Actions) were merged by hand. Confirmed: no push CI runs on `main` for auto-merge commits (805e0a4, 4c8f9b9); the next human merge's CI covers them. A Dependabot rebase fires synchronize and edited together, so each PR shows one cancelled duplicate run; that's expected.

**How to apply:**

- To see why a Dependabot PR did or didn't auto-merge, read the "Turn auto-merge on if the pull request qualifies" step log of its "Dependabot auto-merge" run.
- Open option for the maintainer: make the workflow's "Auto-merge" job a required check, so a run that fails before its steps start blocks the merge.
- Agents must not push to Dependabot branches expecting a merge; a foreign push hands the PR to the maintainer.
- Related: [[project-ground-rules]], [[agent-environment-gotchas]].
