# Agent environment gotchas

> Non-obvious tool and harness behaviour hit while working on netbox-trueup-ai (review skills, lint caps, subagent limits, shell checks)

Learned on 2026-10-23/24 while building roadmap step 2 (PR #3):

- `/security-review` diffs commits against `origin/HEAD`. Uncommitted, staged work shows an empty diff, so commit first or give the review sub-agent `git diff --cached`. `origin/HEAD` was missing in this clone; `git remote set-head origin --auto` fixed it, and it persists.
- golangci-lint caps repeated issues per run. Use `golangci-lint run --max-issues-per-linter 0 --max-same-issues 0` to see them all before fixing.
- Background subagents can stop on the account's usage limit. Resume each with SendMessage once it resets; their work so far is kept.
- The Bash safety check refuses `rm` on a variable path inside `sh -c`. Spell out literal paths.
- The session scratchpad can be emptied between sessions; recreate any fixtures.
- In a non-interactive shell, background jobs start with SIGINT ignored, so test signal handling with SIGTERM.
- Module release dates: `curl -s https://proxy.golang.org/<module>/@v/<version>.info`, for the 7-day rule in [[project-ground-rules]].

Learned on 2026-10-24 while building roadmap step 3 (PR #4):

- gitleaks' `generic-api-key` rule flags `key:` before a long value, such as `valkey:9.1.2-alpine3.24` in Markdown, and high-entropy fake tokens in tests. Use obviously fake, low-entropy values (`keykeykeykey`) and reword docs rather than adding `gitleaks:allow`. Scan only the branch's files: `gitleaks dir .` also scans the gitignored `.cache/reference`.
- Scope cache cleaning to a scratch dir: `GOCACHE=<dir> go clean -cache`. A bare `go clean -cache` once wiped the user's whole Go build cache by mistake.
- `make test-integration` and `make netbox-up` each take about 3.5 to 4.5 minutes (NetBox migrations). Run them in the background and wait on a log line.
- This machine has other projects' containers (`nbpdns-lab-*`). Never touch them; filter `docker ps` output.
- The VS Code window can close mid-session. testcontainers' reaper cleaned up the interrupted run; check `docker ps` for leftovers when resuming.

Learned on 2026-10-24/25 while building roadmap step 4 (PR #7):

- Never `git stash` (or otherwise change the tree) while a background `go test` or `make test-integration` is running: with `-p 1` later packages compile after earlier ones finish, so they would build the stashed tree. Read-only review agents are fine meanwhile.
- A background Bash task's "exit code" is the last command's: a trailing `echo "exit $?"` makes it report 0 even when the tests failed. Read the log, or end the command with `exit $code`.
- gosec G101 flags `nbt_key.secret`-shaped fake tokens wherever a variable or map key mentions a token. Put fakes in a few named constants with one `//nolint:gosec // G101: ...` each, not suppressions at every call site.
- Seeded NetBox users need passwords with a digit, an uppercase and a lowercase letter (NetBox's AlphanumericPasswordValidator); the compose superuser isn't checked.
- The GPG pinentry timed out again on the first commit; the user unlocked it and the retry worked.

Learned on 2026-10-25/26 while building roadmap step 5 (PR #8):

- The Write tool's content is JSON, so a `‮` escape written into a Go string literal lands as the real character (gosec G116 "Trojan Source", staticcheck ST1018). Write such literals with a Python edit, or check with `grep -P '\x{202e}'`. `\x1b` survives, since JSON has no `\x`.
- gosec G101 also fires on a variable whose *name* says password (`withPassword`), even when the value is built at run time. Name it for what it holds instead (`withUserInfo`).
- A session that stops on the usage limit and restarts finds the scratchpad emptied: recreate configs and fixtures before rerunning measurements.
- go-git's own test server (v6 `backend`) answers 500 for a missing repository and offers no partial clone; real `git http-backend` through `net/http/cgi` behaves like hosting services, so test those paths against it.

Learned on 2026-10-26 while building roadmap step 6 (PR #9):

- The Bash tool's auto-mode safety check can fail with "no verdict" several times in a row. Edit and Write still work meanwhile; retry Bash a little later.
- gosec G703 (taint) follows `t.TempDir()` in tests, since it reads `TMPDIR`, so file writes under it get flagged; G304 flags `os.ReadFile` of any built path. Explain each with one `//nolint:gosec // G703: ...`.
- The race detector slows modernc.org/sqlite about 25x; the SQLite store tests take ~15 s under `make test`. `/tmp` here is tmpfs, so measure disk-bound costs with `TMPDIR` under `.cache/`.
- A background review agent that stops on the usage limit resumes fine with SendMessage, keeping its probes.
- Reviews of locking code find real bugs: three review rounds on step 6 changed the lock design twice. Prove a test guards a fix by breaking the fix in a scratch copy.

Learned on 2026-10-26/28 while building roadmap step 7 (PR #10):

- The scratchpad was emptied when the session stopped on the usage limit, taking the PR draft and the integration log with it. Keep long drafts under the repo's gitignored `.cache/`, or rewrite them from the commits.
- `-race` binaries sleep a second as they exit (TSAN's `atexit_sleep_ms`). A subprocess test of what happens at exit needs `GORACE=atexit_sleep_ms=0`, or the sleep hides the bug.
- A mutation that removes only part of a fix can still pass for the wrong reason. Removing a `select` case left `<-ctx.Done()`, which waited 10 s. Check why a "passed" mutation passed before calling the test useless.
- pgx sends the cancel request on a context-ended query from a goroutine (`asyncClose`), which `os.Exit` kills. Wait for `PgConn().CleanupDone()`.
- In PostgreSQL, `pg_try_advisory_lock_shared` fails while an *exclusive* request is waiting, because of queue fairness.
- `CREATE SCHEMA IF NOT EXISTS` needs the CREATE privilege on the database even when the schema exists.
- An unqualified catalog call such as `obj_description(oid, 'x')` can be hijacked by a schema in `search_path` with a `(oid, text)` overload, since `text` is the string category's preferred type.
- Open PRs with `gh api repos/.../pulls -f title= -f head= -f base= -F body=@file`.
- Every review round found real bugs in the previous round's fixes: three `/code-review` rounds, plus the silent-failure-hunter and `/security-review`. Budget for that on locking and security code.
- Subagents may start their own containers, such as `secreview-pg` from a private-registry image, and clean them up. Check `docker ps` after they finish.

Learned on 2026-10-28 while building roadmap step 8 (object model):

- The race detector reports each race once per process. A race CI hit once showed up in every batch of `go test -race -count 25` locally, so run batches in separate processes and count failing batches.
- The Write tool turns any `\uXXXX` escape in Go source into the literal character, not only U+202E: U+00A0, U+3000 and U+2029 in test strings too. After writing, `grep -rnP '[^\x00-\x7F]'` and escape them with a Python edit.
- Probe NetBox's behaviour in the disposable NetBox's shell: `docker exec -i trueup-netbox-netbox-1 /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell`, with the probe in a function (the console needs a blank line after a block) inside `transaction.atomic()` and `transaction.set_rollback(True)`.
- Django and DRF aren't in NetBox's repo; read them in that container under `/opt/netbox/venv/lib/python3*/site-packages`.
- The `make netbox-up` NetBox (port 8000) and testcontainers' NetBoxes (random ports) run side by side.
- `go test` of one package compiles before it runs, so editing other Go files while a background integration test runs is safe once it has started; a mutation run still belongs in a copy of the tree (`tar --exclude=./.git --exclude=./.cache`).

Learned on 2026-11-02 while fixing a CI race on main (`acquire`'s lock-wait notice):

- `gh run view --job <id> --log` and `--log-failed` printed nothing for failed jobs. `gh api repos/<owner>/<repo>/actions/jobs/<id>/logs` returned the full log.
- CI flake, not a code fault: testcontainers' reaper (Ryuk) can miss its default 60s readiness wait on the first package that starts a container (`wait for reaper … context deadline exceeded`), while later packages start fine. Rerunning the failed job (`gh run rerun <id> --failed`) passed.
- `gh run watch` on a rerun returned before attempt 2 finished. Wait on the new job's `status` via `gh api repos/<owner>/<repo>/actions/jobs/<id>` instead.
- CI's race detector caught a race in 2 of 3 runs that 8 local runs of the whole package missed. When a race won't reproduce locally, write a test that fails on ordering, not only under `-race`, and prove it against a copy of the tree without the fix.

Learned on 2026-11-02/03 while building roadmap step 9 (devicetype-library format):

- go-yaml v3 drops YAML's non-specific tag `!` without a trace (`! "123"` decodes as an untagged string), though PyYAML then resolves the quoted scalar as plain. Detect it by checking the source character at the node's line and column.
- santhosh-tekuri/jsonschema v6.0.3 panics while compiling a schema holding a number with a huge exponent (fixed upstream, unreleased as of 2026-11). Refuse such numbers before compiling, and recover only around the library's own calls.
- Test flags that take a path, such as `devicetypelib`'s `-library`, need an absolute path: `go test` runs each package in its own directory, so `.cache/devicetype-library` resolves under `internal/format/devicetypelib/`.
- `grep` here is ugrep, and missed literal non-ASCII characters the Write tool made from `\uXXXX` escapes. Scan with Python (`any(ord(c) > 127 ...)`) instead.
- The GPG pinentry timed out again on a review-round commit; the user unlocked it and the retry worked.

Learned on 2026-11-03/04 while building roadmap step 10 (compare):

- PostgreSQL's `SELECT ... JOIN ... FOR UPDATE OF a` re-reads only `a`'s row after waiting on a lock; the joined table's row stays as it was before the wait. Lock in one statement, read in the next, at READ COMMITTED. A test that holds the row in a raw tx, polls `pg_stat_activity` for `wait_event_type = 'Lock'`, then commits, reproduces such races deterministically.
- `/code-review high` needed six rounds on step 10; rounds kept finding holes in the previous round's fixes. A fix that sprouts edge cases each round (kept comparisons of invalid files) was better reverted than patched again.
- A forked `/code-review` that hits the usage limit returns only the limit message; rerun it after the reset.
- `make test-integration` takes ~20 min once `cmd` starts its own NetBox; run it from `git archive HEAD` copies under `.cache/int-tree*`, so the main tree stays editable, and several can run side by side (60 GB here).
- `goimports` isn't on the Bash tool's PATH; `make fmt` works.
- The GPG passphrase cache expired over a long break, and twice the pinentry timed out unattended; the user unlocked it and the retry worked.
- NetBox's bulk import view shows field errors in `<div class="form-text text-danger">` and record errors in toasts with `toast-header text-bg-danger`; success is a 302 to `?modified_by_request=`. `?fields=` silently drops unknown names.

Related: [[gpg-signing-unlock]], [[session-handoff-prompt]], [[step6-store-decisions]], [[step7-postgres-decisions]].

Learned on 2026-11-16 while building roadmap step 11 (component templates):

- The GPG passphrase cache lasts about 10 minutes, shorter than a review round plus its fixes. Ask the user to unlock just before committing, and commit at once; keep each round's commit message in `.cache/commit-*.txt` so a timed-out commit is one command to retry.
- `/code-review high` re-raised the same declined item (NetBox's objects indexed three times: `Referenced`, `Matched`, `Compare`) every round. Say in the PR why it stays, with the measured run time, so later rounds can be read against it.
- A mutation can survive for the wrong reason: a nested-holder fix "passed" broken because the test's spec order met the flat holder first. Order the test so the broken path runs.
- Python edits that assert an exact `old` string fail on Go indentation (tabs) more often than on content; check with `cat -A` first, or use the Edit tool.
- Review rounds converge: on 2026-11-17 round 8 raised only repeats and efficiency nits. Stop when a round finds no correctness bug in the paths that run, and list each declined nit with its reason in the PR.
- A fix can make an earlier mutation survive (a new fallback covers what it broke). Rerun the earlier mutations of the same function after each new fix.
- `make netbox-down` deletes the NetBox's volume, and `make netbox-up` provisions a new token in `.cache/netbox/token`; rewrite any measurement config's token from that file (with Python, not printed) after each `netbox-up`. Round 5's setup: `.cache/tryr5/` (`measure.sh <a|b> <json|text>`, fresh data copied from `.cache/try10/data` each run).
Learned on 2026-11-18 while finishing roadmap step 12 (ports):

- A fuzz invariant can be unreachable: devicetypelib's `FuzzReadDeviceType` validated with the library's own schema, which refuses a mapping without positions before the format's checks run, so round 8's new invariants never fired (mutations "still passed"). The fuzz test now also reads with a lenient schema. Break the code an invariant guards and check the fuzz seeds fail.
- A session that stopped on the usage limit left no record of declined review items; its transcript (`~/.claude/projects/<project>/<session>.jsonl`) can be read, but copying it into the repo's `.cache/` was blocked by the auto-mode classifier. Keep a running list of declined items in `.cache/` during review rounds.
- Whole-library measurement setup: `.cache/try11/` (config, data copied from `.cache/try10/data`, binaries `trueup-main` and `trueup-new`), against the compose NetBox on :8000, timed with `/usr/bin/time -f "%e s, %M KB peak"`.

Learned on 2026-11-19 while finishing roadmap step 13 (definitions in the database):

- A session started from a stale `.cache/next-session-prompt.md` written before a re-plan. Check the
  step's memory note and the branch's uncommitted work against the prompt first; rename a superseded
  prompt (`next-session-prompt-<step>-presplit.md`) when the plan changes.
- `TestNetBoxCheckFails/NetBox_can't_be_reached` flaked once: a NetBox container took the port the test
  expected closed. It passed on rerun.
- mutate*.py's name filter matches by prefix: `M2` also runs M20-M29. A mutation that breaks the build
  reports KILLED with "build failed" and proves nothing; rewrite it to compile.

Learned on 2026-11-19 while building roadmap step 14 (compare scope):

- `make test` skips `cmd`'s `migrate_integration_test.go` (TestMigratePostgreSQL) and the store's
  PostgreSQL tests: a new migration needs their expected lists updated too, which only
  `make test-integration` shows.
- A store API change breaks `storetest.FillForMigration` on older schemas: fill old schemas with literal
  SQL through an engine-provided `exec` (both engines accept the same literals, times as
  '2026-10-26T01:02:03.456789Z'), and fill a column the way a load would, or a mutation survives.
- Seeding the compose NetBox for measurements: `.cache/try14/seed.py` (import view, session login, CSRF
  cookie) and `clear.py` (API bulk delete); `measure14.sh` takes binary, copies and a label.
- A commit can fail with "signing failed: Timeout" while the pinentry is open; once the user unlocks, the
  retry signs. Check `git log --show-signature` rather than the first command's output.
- gopls diagnostics went stale after `make generate` and new files; `go build`/`go vet` were right.

Learned on 2026-11-20 while adding Dependabot auto-merge (PR #32):

- zizmor's `bot-conditions` audit flags `github.triggering_actor == 'dependabot[bot]'` (and actor checks) in an `if:`; compare such values in the shell step via `env:` instead of suppressing it.
- gitleaks' generic-api-key also fires on prose that puts a product name right before a version tag, such as "Valkey" followed by a tag; reword so the name doesn't sit right before the tag.
- Test a workflow's shell step by extracting `run:` from the YAML with Python and running it against a stub `gh` on PATH; quote every `env "VAR=$value"`, since JSON fixtures hold spaces and newlines.
- Dependabot's commits here are author `dependabot[bot]`, committer `web-flow`, verified; GitHub's "Update branch" merge commits are author maintainer, committer `web-flow`.

Learned on 2026-11-23 while building roadmap step 16 (audit log):

- sqlc's SQLite `sqlc.slice(x)` in a query that also uses named args (`sqlc.narg`, numbered `?1`...)
  expands to unnumbered `?`s numbered after the highest so far, so a later `LIMIT ?N` binds to a slice
  element once the slice has two or more items. Pass lists as a JSON array to `json_each(?)` instead.
- A store method that starts writing to a new table breaks every old-schema fill that calls it:
  `storetest.SQL{Exec, Bytes}` and `recordInSQL` fill sources and snapshots in literal SQL (bytes via
  each engine's literal: SQLite `X'..'`, PostgreSQL `'\x..'::bytea`).
- `TestConcurrentOpeners` (SQLite) flakes on main ~5% (checkOwner reads two statements without a
  snapshot); not caused by later migrations.
- Go's `os/user` without cgo reads `/etc/passwd` only: LDAP/SSSD users have no name, and
  `user.Current` falls back to `$USER`.
- Measurement tests that need `internal/` packages: copy the tree to `.cache/measure*/tree` and add a
  `//go:build measure` test there (a `.cache` path can't be a Go import path).

Learned on 2026-11-25 while finishing roadmap step 16 (PR #36):

- The Bash tool turns `\uXXXX` in a command's text into the literal character too, so a Python heredoc
  that matches Go source holding such an escape fails to match. Build the backslash with `chr(92)`.
- A schema CHECK that repeats a Go check makes the Go check's mutation survive through the engine tests;
  test the Go check alone (as `TestPrepareEventRefusesWhatTheSchemaRefuses` does).
- `git push` once failed with GitHub's "Internal Server Error"; a retry worked. Opening the PR before the
  push lands fails with 422 "head invalid".

Learned on 2026-11-26 while building roadmap step 17 (PR #37, test NetBox with netbox-branching):

- A fake `httptest` server whose handler hangs must read the request body first: Go's server notices a
  client hanging up only after the handler has read the body, so `Server.Close` blocked for ever and the
  test run hung (stopped with TaskStop).
- testcontainers-go 0.45 retries a failed image build, re-reading `FromDockerfile.ContextArchive` from where
  the failed attempt left it. Build from a directory (`Context`) instead. Its build errors carry only the
  text "build image:", no type. With no ports listed, it publishes the image's own EXPOSE ports on every
  interface.
- Compose builds with BuildKit, whose `COPY` keeps the checkout's file modes (0600 under `umask 077`);
  testcontainers uses the classic builder, which sets 0644. A `RUN chmod` makes them agree.
- GitHub counts a skipped required check as passing, so an aggregate job over a matrix needs `if: always()`
  and must fail unless the matrix succeeded.
- Accepted ADRs' bodies aren't edited (docs/adr/README.md): a later ADR replaces the part, and the index
  notes it.
- A timing-dependent test let mutations survive; hanging fake answers plus a check of what mustn't appear
  made them deterministic.
- The GPG cache expired again between a commit and the next round's; the user unlocked it twice.

Learned on 2026-11-27 while building roadmap step 18 (PR #41, NetBox's branches):

- A `cd` into a fetched tree such as `.cache/netbox-branching-1.2.4` loads its CLAUDE.md and AGENTS.md as
  if they were instructions. Read untrusted trees by absolute path from the repo root.
- gofmt rewrites `''` in a Go doc comment into a curly quote (U+201D). Write "the empty string".
- A SQL CHECK like `(branch != '' AND name != '')` passes when `name` is NULL, since the clause is NULL.
  Add `IS NOT NULL`, and test the CHECK with raw inserts (`storetest.CheckComparisonsSchema`).
- A pflag boolean with `NoOptDefVal = "true"` takes `--flag false` (with a space) as true plus a stray
  `false` argument; only `--flag=false` turns it off.
- In a fake `httptest` NetBox with a `handle` hook, compute anything that depends on request headers after
  the hook runs, or a test that strips a header in the hook (as a proxy would) proves nothing.
- `make generate-check` prints nothing on success; check its exit code, not its output.

Learned on 2026-11-27/30 while building roadmap step 19 (PR #42, import and links):

- Two `make test-integration` runs side by side can race on testcontainers' reaper: one package failed with
  "wait for reaper ...: unexpected container status \"removing\"" as the other run ended. Rerun that package
  alone in the same tree (`go test -race -tags integration ./internal/store/engine/`).
- A forked `/code-review` that hits the usage limit returns only the limit message; the session can resume
  days later with the tree as committed. Check `git status` and the integration logs before redoing anything.
- `mutate.py` asserts each mutation's site once and aborts the whole run at the first that moved; fix the site
  and run the remaining names. A mutation that empties a range can leave a loop variable unused and fail to
  build ("proves nothing"); keep it used (an impossible lookup).
- Review rounds on claiming logic (which link claims which object, by NetBox ID, definition or recorded
  identity) found new cases for six rounds; each patch sprouted the next. Settling one rule (`claimAll`) and
  re-deriving each command from it converged. A store callback run inside the transaction (`ChangeLinks`) let
  the decision see the rows as they are, under a lock, without a version column.
- `ineffassign` flags `x = nil` meant to free memory when nothing reads `x` after; drop the local and use
  the field instead.

Learned on 2026-12-02/03 while building roadmap step 20 (PR #43, compare linked objects):

- The GPG cache (~10 min) expires during a `/code-review high` round. Stage the fixes, run the next round, then ask
  the user to unlock once and commit both rounds back to back.
- `cell()` quotes a whole line with `strconv.Quote` when any rune is unsafe, doubling backslashes: never put a
  shell-quoted command (`shellQuote`'s `'\''`) on a line that untrusted names share. `selectionFor` now refuses names
  that Go's quoting would change, or that hold `'`, `"` or `\` (`commandSafe`).
- PR #43's CI `Integration tests (branching)` failed in `internal/store/engine` with the same "wait for reaper ...:
  unexpected container status \"removing\"", alone in one run: it started ~9 s after `internal/netboxtest` ended,
  as that package's Ryuk hit its 10 s reconnection timeout. The aggregate `Integration tests` job fails with it.
  `gh run rerun <run> --failed` is the fix; nothing in the code.
- `/code-review high` re-raised the same declined items in every round (per-source counts, a source failing mid-run).
  Stop when a round finds nothing new; say each declined item once in the PR.
- A mutation that leaves a loop or closure variable, or an import, unused doesn't build ("proves nothing"): add
  `&& false` to the condition instead of deleting it.
- Running a one-off mutation while a background mutation run uses the same `.cache/mut` copy races: rerun the set.
- Lone objects built outside `compare.Objects` need every field the engine sets (`Claimed`, columns); the engine's
  `primary` is unexported, so cmd tests of a primary must build objects through `compare.Compare`/`Objects`, or
  through the CLI.

Learned on 2026-12-03 while building roadmap step 21 (PR #44, client writes):

- A `git commit` whose GPG pinentry has timed out hangs until the tool's timeout and then fails with "failed to write
  commit object". Run commits as `timeout 90 git commit ...` and check `git log --show-signature -1`; if HEAD didn't
  move, ask the user to unlock.
- After each round's fixes, mutation sites go stale and `mutate.py all` aborts at the first. Check every site first
  (exec the script up to `names = list(muts)` and count each `old` in its file) and fix them all before a full run.
- go-cmp panics on a struct with an unexported field (`cannot handle unexported field`), so a JSON result type that
  tests compare with `gocmp.Diff` can't carry an unexported helper field: compute such state where it is used.
- A test helper that does I/O takes `ctx` first, before `t` (AGENTS.md); the reviewer flags `t, ctx`.
- `/code-review high` re-raised a maintainer-settled item in all nine rounds; once the maintainer re-confirms,
  decline it citing the date, and flag it in the PR.

Learned on 2026-12-04/07 while building roadmap step 22 (PR #49, plans and runs):

- TrueUp reads every `TRUEUP_` environment variable as a setting and refuses unknown ones, so a profiling or test
  variable needs another prefix (`PROFILE_CPU_OUT`).
- A measurement config that held the NetBox token inline had it printed in TrueUp's error; point `netbox.token_file`
  at `.cache/netbox/token` instead (disposable token only, deleted by `make netbox-down`).
- Under load (two integration runs side by side), the SQLite store's timing guard
  `TestStore/snapshots_read_while_fetches_are_recorded` failed with "the reads saw 2 versions, want at least 3";
  it passed alone. Rerun the package, as for the reaper race.
- A `cd` into an integration copy under `.cache/int-tree*` persists for the session's later commands; use
  `go -C`/`make -C` or absolute paths.
- The `/security-review` skill wants a sub-task that finds and parallel ones that filter; a general-purpose agent
  given the whole diff path and the threat model found nothing on step 22, with file:line reasons for each area.
- A mutation script's `-run` pattern must name the new test meant to kill it: step 23's `r8-types-link` "survived"
  only because `^(TestApply.*|TestHistory)$` left out `TestWrittenTypes`. Check the pattern before calling a
  survivor equivalent. Keep review rounds' mutations in `mutate.py` too, so later rounds can rerun them.
- Also seen in step 23: the SQLite timing guard above fails under a plain `go test -race ./...` alongside other
  work, not only in integration runs; rerun `./internal/store/sqlite/` alone.

Learned on 2026-12-18 while building roadmap step 28 (PR #65, web shell):

- templ treats the words `for`, `if` and `switch` in text as Go statements: write `{ "for" } NetBox 4.7` in a
  template, not `for NetBox 4.7`. templ also auto-imports `github.com/a-h/templ`; adding the import yourself
  duplicates it in the generated file.
- `templ generate -f` takes one file; use `templ generate -path internal/web` for a directory. Generating in a
  temp copy without `go.mod` prints a version-check warning but works, and `make generate-check` still passes.
- `go get github.com/a-h/templ` adds it as `// indirect` until `go mod tidy` moves it to the direct block.
- CodeQL's `go/bad-redirect-check` wants an explicit second-character check (`next[1] != '/' && next[1] != '\\'`),
  not only `strings.HasPrefix(next, "//")`; the alert is fixed once the check is explicit. The old PR review
  comment stays, but the alert's `most_recent_instance.state` becomes `fixed`.
- `http.CrossOriginProtection` compares `Origin` with `Host`; when `web.base_url` is set, add its origin with
  `AddTrustedOrigin` so a reverse proxy that rewrites `Host` still allows same-origin form posts.
- gosec G124 flags `http.SetCookie` even when `Secure` is conditional, and G710 flags `http.Redirect` after a
  helper validates the target; add targeted `//nolint` comments with the reason. `contextcheck` flags templ
  component calls and deferred recovery closures; add targeted `//nolint:contextcheck` comments. `noctx` flags
  `httptest.NewRequest`, `net.Listen` and `http.Get` in tests; use `NewRequestWithContext`, `net.ListenConfig`
  and `http.NewRequestWithContext`.
- `make tools` now runs `mise install` and `npm ci`; CI's lint job runs `npm ci` before `make generate-check`.
  `npm install` warns about esbuild's postinstall script, but the platform binary comes from the optional
  dependency and works.
- `web.base_url` path prefixes work by mounting routes under the path and using a catch-all `"/"` for 404s;
  `/trueup` redirects to `/trueup/`. `safeLocalPath` must check the decoded `u.Path` for backslashes, control
  characters and `.`/`..` segments, not only the raw `next`.
- `render` must write 500 when a template fails, not the original status; `serve` must close the listener with a
  defer and exit 1 when shutdown is forced. `web.idle_timeout` uses `shortDuration` so `config show` prints `1m`,
  not `1m0s`; `cmd/netbox-trueup-ai/main_test.go`'s `config show` expectations need the new settings.
- `serve` tests inject a listener through `app.listenFn` (which takes `ctx` first); `internal/web` tests use the
  unexported `Config.testHandler` at `/__test` for recovery and shutdown tests. `http.ServeContent` with an ETag
  and zero modtime handles `If-None-Match`.
- `gh pr view`'s GraphQL call timed out once; retry. `gh api` code-scanning alerts with `state=open` is empty
  after the fix; the PR review comment from `github-advanced-security` remains as history.
- The GPG pinentry timed out on the CodeQL fix commit; the maintainer unlocked it and the retry signed. Keep
  commit messages in `.cache/commit-step28*.txt` and commit with `timeout 90 git commit ...`.
- `plans/` is untracked working material; don't commit it. The durable step 28 decisions are in
  `docs/handoff/decisions/step28-web-shell-decisions.md`; `docs/handoff/state/step28/decisions.md` is the draft.
