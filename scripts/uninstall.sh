#!/usr/bin/env bash
# Remove the launcher app, CLI, LaunchAgent and runtime state.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if [[ -x bin/aqp ]]; then
    exec ./bin/aqp uninstall "$@"
fi
if command -v aqp >/dev/null 2>&1; then
    exec aqp uninstall "$@"
fi
echo "aqp not found; build it first with 'make build'." >&2
exit 1
