# commits-are-standard

> Committing (signed, on a feature branch) needs no permission; merging, approving and pushing to main do

Committing on a step's feature branch is standard operation: no need to ask before the first
commit, or later ones. What needs the maintainer is merging, approving a PR, pushing to `main`,
and similar actions outside the branch's own history. Said 2026-11-20, at the start of step 15,
after earlier step prompts asked "tell me before the first commit".

**Why:** the maintainer reviews through the PR; commits on a branch are cheap to change, merges
aren't.

**How to apply:** commit freely (signed, Conventional Commits, messages kept in
`.cache/commit-*.txt` for the GPG timeout); still never merge, approve or push to main. Don't
put "tell me before the first commit" in handoff prompts. Related: [[project-ground-rules]],
[[gpg-signing-unlock]], [[session-handoff-prompt]].
