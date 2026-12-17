# step20-compare-linked-decisions

> Step 20 (compare linked objects): all decisions 0-9 accepted as drafted 2026-12-02; claimAll reused, linked/requested/orphaned/missing, primary-only differences, migration 00008, ADR 0038

Step 20, `feat(compare): compare linked objects`, branch `feat/compare-linked` from main a164409 (PR #42,
step 19, merged). Full draft with findings: `.cache/step20/decisions.md`; state: `.cache/step20/state.md`;
declined review items: `.cache/step20/declined.md`.

**Answers (2026-12-02):** "They all sound correct to me." Accepted as drafted:
0 compare reuses step 19's `claimAll`; 1 definition outcomes + `linked`, `missing` (recorded), object
outcomes + `linked`, `requested`, `orphaned`, `missing`; 2 `ListByID` for linked device types the usual
listings miss, `--branch` reads by ID in the branch; 3 default scope = what NetBox has + every claimed
object + lone orphaned/missing links, selections also by recorded identity; 4 `Definition.Linked`, renames
are managed differences, only the primary manages in a linked object; 5 migration 00008 widens the outcome
CHECK; 6 JSON adds `links`, `primary`, `orphaned`, counts; 7 tests incl. fuzz properties; 8 ADR 0038;
9 import/follow unchanged, compare doesn't refresh links.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]).

**How to apply:** follow these in step 20; flag deviations in the PR and `.cache/step20/state.md`. Related:
[[step19-import-and-links-decisions]], [[step15-across-sources-decisions]], [[step14-scope-decisions]].

**State (2026-12-03):** PR #43 open, signed commits 2a59517..f3e33d2 on `feat/compare-linked` (feature; review rounds
1-7; silent-failure fixes b84af00; perf d4f6ec2; security fix f3e33d2), roadmap ff3bec4. At f3e33d2: make check,
integration 26/26 on both profiles, 83 mutations killed, FuzzCompare 10 + 8 min clean. Beyond the decisions (in the
PR): only a claimed object's primary decides its conflicts and duplicates (decision 1 read through decision 4); a link
chosen by its recorded object brings its device type's manufacturer; with no links compare runs as before;
selectionFor writes a name into a suggested command only if commandSafe (fixes step 19's hints too). Declined, in the
PR: a primary's source failing mid-run (raised 5 times), per-source counts of non-primary definitions (every round),
records lacking linked/claimed/primary, an unreadable link row. Measurements: ~+7% default with 48 links. Step 21
prompt: `.cache/next-session-prompt-step21.md`.
