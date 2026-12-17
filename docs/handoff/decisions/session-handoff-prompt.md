# session-handoff-prompt

> User ends long sessions by starting fresh and wants Claude to write the next session's prompt

When a piece of work wraps up, the user starts a new session to shed context, and asks Claude to write the prompt for the next session (they do this across projects).

**Why:** Keeps context small and cheap without losing the thread.

**How to apply:** At a natural stopping point, offer, or when asked write, a self-contained handoff prompt: current repo state, where decisions live, working rules, gotchas, and the next task (or a slot for it). Keep durable facts in the repo or memory, not only in the prompt. Related: [[project-ground-rules]].
