#!/bin/sh
# Claude Code PreToolUse adapter: extracts the edited file's path from the
# tool call JSON on stdin and calls the portable scripts/block-generated.
# Exiting with 2 blocks the call and shows the reason to Claude.
# See docs/adapters/claude-code.md.

file=$(sed -nE 's/.*"file_path"[[:space:]]*:[[:space:]]*"(([^"\\]|\\.)*)".*/\1/p' | head -n 1 | sed 's/\\\(.\)/\1/g')
[ -n "$file" ] || exit 0

root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P) || exit 0
exec "$root/scripts/block-generated" "$file"
