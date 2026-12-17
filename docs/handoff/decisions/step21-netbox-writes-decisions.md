# step21-netbox-writes-decisions

> Step 21 (client writes): all 8 decisions accepted 2026-12-03, ok kept and failed write check prints reads + exit 5 (review answers); PR #44 open 2026-12-03, roadmap 55e39b6; ADR 0039

Step 21, `feat(netbox): write through the REST client`, branch `feat/netbox-writes` from main bf2cd79 (PR #43,
step 20, merged). Full draft with findings and sources: `.cache/step21/decisions.md`; state:
`.cache/step21/state.md`; declined review items: `.cache/step21/declined.md`.

**Answers (2026-12-03):** "They all sound right, go ahead as drafted." Accepted, the optional one included:
1 raw JSON bodies, `Create`/`CreateAll`/`Update` taking an `ObjectType`, `Written{ID, ETag, Object}`; a write
path apart from `getJSON`, one request, no query; `Options.Writes` off by default; bodies over 2,621,440 bytes
refused. 2 ETags derived from listings (`ETagOf`: `last_updated`, else `created`, Python isoformat in UTC),
checked against the header on single writes; `Update` requires an ETag; one PATCH per object;
`ErrPreconditionFailed` with the current ETag. 3 `*WriteError` outcomes NotSent / Refused (NetBox's 4xx with
API-Version) / Uncertain (everything else after sending), per-object errors by index, protected main not
guessed. 4 client checks messages (`MaxChangelogMessage`, `CheckChangelogMessage`), step 23 builds them.
5 writes through `InBranch` carry the header; a branch refusal is Refused; branchable-models checked before a
bound client's first write. 6 `netbox check` by `OPTIONS`, ADD/CHANGE columns, `can_add`/`can_change`,
`readable`/`writable`, `ok` = both, new exit 5. 7 tests as drafted. 8 ADR 0039 plus docs.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]). Findings that
changed the plan: bulk PATCH does check If-Match in 4.7.2 (against the whole list); messages over 200
characters, NULs and bodies over Django's limit are 500s.

**How to apply:** follow these in step 21; flag deviations in the PR and `.cache/step21/state.md`. Related:
[[step18-netbox-branches-decisions]], [[step20-compare-linked-decisions]], [[design-against-open-source-netbox]].

**Review answers (2026-12-03, round 7):** (a) `ok` meaning readable+writable stays as decision 6; the PR
flags it, and the maintainer decides at merge whether the title carries `!`. (b) When `netbox check` can't
find out write rights (OPTIONS fails, incl. a proxy answering it or a dropped connection), print the reads
with `?` for ADD/CHANGE/IN BRANCH, `write_check_error` in JSON, exit 5; a stopped check or a refused branch
still exits 1. This reversed the round 1 and round 4 declines.

**State (2026-12-04):** PR #44 merged as 9e9b1a3 (all checks green); step 22 is [[step22-plan-runs-decisions]]. Before merging: PR #44 open, <https://github.com/zeddD1abl0/netbox-trueup-ai/pull/44>, signed commits
88cd648..2519223 on `feat/netbox-writes` (feature 88cd648, mutation tests ec04249, review rounds 1-9, silent-
failure fixes a39a796, comment fix 2519223), roadmap 55e39b6. At a39a796: make check, integration stock and
branching 26/26 each; 169 mutations, 167 killed, 2 equivalent (r-ctx-recheck, w-field-more-stop). Nine
review rounds, the ninth with no correctness bug; security review clean. Added in review beyond the
decisions: `ObjectType.Nested` (porttemplatemapping in the branchable check), missing ETag header accepted
with a warning, NotSent by httptrace GotConn, `Accept-Encoding: identity` on writes, bidi controls refused
in messages, `WriteError.RequestID` (X-Request-ID, for reading NetBox's changelog after an Uncertain write),
`Unmatched`, `ObjectError.More`. Step 23 notes: wait before re-reading after a timeout, use RequestID, keep
batches well under 1 MiB (nginx default). Next session: step 22, prompt in `.cache/next-session-prompt-step22.md`.
