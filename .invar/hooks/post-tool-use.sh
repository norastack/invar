#!/usr/bin/env bash
set -euo pipefail
export PATH="$HOME/.local/bin:$HOME/go/bin:$HOME/.g/go/bin:/usr/local/go/bin:$PATH"
INPUT="$(cat || true)"
FILE_PATH="$(printf '%s' "$INPUT" | sed -n 's/.*"file_path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
if [ -z "$FILE_PATH" ]; then
  FILE_PATH="$(printf '%s' "$INPUT" | sed -n 's/.*"path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)"
fi
case "$FILE_PATH" in
  *.go|*.yaml|*.yml)
    invar check --profile edit --file "$FILE_PATH"
    ;;
esac
