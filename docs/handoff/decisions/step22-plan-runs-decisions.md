# step22-plan-runs-decisions

> Maintainer answers for step 22 (runs and plans) — one open run per target, clear-then-set front port mappings, link ops applied with the plan, change ref never carried over; PR #49 open 2026-12-07

Step 22, `feat(sync): plan runs against main or a branch`, branch `feat/plan-runs` from main 9e9b1a3 (PR #44,
step 21, merged). Full draft with findings and sources: `.cache/step22/decisions.md`; state:
`.cache/step22/state.md`; declined review items: `.cache/step22/declined.md`.

**Answers (2026-12-04):** the maintainer answered the four points put to them; the rest of decisions 1-11 are
taken as drafted (said so in the reply, uncorrected so far):

- 1 one open run per target: "It makes more sense that way."
- 2 clear-then-set for a front port whose mappings change (`rear_ports: []`, then the whole set, `etag_from`):
  accepted. Reason: NetBox 4.7.2 refuses a PATCH of rear_ports that keeps any stored (rear port, position) pair,
  even the port's own (DRF UniqueTogetherValidator on the nested serializer); no upstream report found, reporting
  it is the maintainer's call.
- 4 a request whose object has appeared becomes a `link` operation applied with the plan, not linked at plan
  time: "makes sense with more context. Accepted".
- 6 change references are NOT carried over: "Every run should be a separate changelog value." Each `plan` takes
  only its own `--change`; no inheritance from the run's earlier plan, no `change_from` field.

**Why:** the maintainer settles each step's design before code ([[m2-plan-decisions]]).

**How to apply:** follow these in step 22; flag deviations in the PR and `.cache/step22/state.md`. Related:
[[step21-netbox-writes-decisions]], [[step20-compare-linked-decisions]], [[step19-import-and-links-decisions]].

**State (2026-12-07):** PR #49 opened 2026-12-07 (head 50cbed1: commits 3668636, 74dd038, d66f978, 29c3554, review
rounds 771724b, 506ac44, d76455c, f99203b, roadmap 50cbed1). Four /code-review high rounds (the fourth found only
nits), silent-failure hunter, /security-review clean, 159/159 mutations killed, both integration profiles 26/26.
Deviations listed in the PR: rear ports' updates before creates, blocked reasons no_etag and "plan it too", exit 5
for invalid files, JSON shape. Step 23 prompt: `.cache/next-session-prompt-step23.md`.
