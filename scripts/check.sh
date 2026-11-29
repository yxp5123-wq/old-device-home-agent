#!/usr/bin/env bash
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
go_command=${GO_COMMAND:-go}
for module in voice tv terminal archive; do
    printf '\nChecking %s\n' "$module"
    (cd "$repo/runtime/$module" && "$go_command" test -p "${BUILD_JOBS:-2}" ./...)
done
