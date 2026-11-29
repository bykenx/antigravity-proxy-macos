#!/usr/bin/env bash
# Build the CLI and run the installer. All writes are user-level.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if ! command -v go >/dev/null 2>&1; then
    echo "Go 1.23+ is required (https://go.dev/dl/)." >&2
    exit 1
fi

export GOCACHE="${GOCACHE:-$root/.gocache}"
export GOTMPDIR="${GOTMPDIR:-$root/.gotmp}"
mkdir -p "$GOCACHE" "$GOTMPDIR" bin

go build -trimpath -o bin/aqp ./cmd/aqp
exec ./bin/aqp install "$@"
