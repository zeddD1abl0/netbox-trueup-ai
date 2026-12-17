#!/bin/sh
# Claude Code PostToolUse adapter: extracts the edited file's path from the
# tool call JSON on stdin and calls the portable scripts/format-go.
# See docs/adapters/claude-code.md.

file=$(sed -nE 's/.*"file_path"[[:space:]]*:[[:space:]]*"(([^"\\]|\\.)*)".*/\1/p' | head -n 1 | sed 's/\\\(.\)/\1/g')
[ -n "$file" ] || exit 0

root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P) || exit 0
exec "$root/scripts/format-go" "$file"
