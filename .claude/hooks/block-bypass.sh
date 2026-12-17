#!/bin/sh
# Claude Code PreToolUse adapter: refuses Bash commands that bypass the
# project's checks: --no-verify, --no-gpg-sign, or disabling commit signing.
# A git hook cannot catch --no-verify, since the hook doesn't run; this
# adapter and CI are where it is caught. See docs/adapters/claude-code.md.

input=$(cat)
case $input in
  *--no-verify*|*--no-gpg-sign*|*commit.gpgsign=false*)
    echo "Don't bypass the project's checks: no --no-verify, no --no-gpg-sign, and no commit.gpgsign=false. Fix the problem instead, or ask the maintainer." >&2
    exit 2 ;;
esac
exit 0
