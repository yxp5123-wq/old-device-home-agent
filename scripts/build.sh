#!/usr/bin/env bash
set -euo pipefail
repo=$(cd "$(dirname "$0")/.." && pwd)
go_command=${GO_COMMAND:-go}
target=${1:-linux-amd64}
out=${BUILD_DIR:-"$repo/build/$target"}
workers=${BUILD_JOBS:-2}
case "$target" in
    linux-amd64)  arch=amd64; unset GOARM ;;
    linux-arm64)  arch=arm64; unset GOARM ;;
    linux-armv7)  arch=arm; export GOARM=7 ;;
    *) printf 'Use linux-amd64, linux-arm64 or linux-armv7.\n' >&2; exit 2 ;;
esac
mkdir -p "$out"
out=$(cd "$out" && pwd)
upstream=$(mktemp -d)
trap 'rm -rf -- "$upstream"' EXIT
commit=2cf030d2fd3b871d7ec17e3be34c24688aac76da
if test -n "${PICOCLAW_SOURCE_ARCHIVE:-}"; then
    test "$(git get-tar-commit-id < "$PICOCLAW_SOURCE_ARCHIVE")" = "$commit"
    tar -xf "$PICOCLAW_SOURCE_ARCHIVE" -C "$upstream"
else
    git -c advice.detachedHead=false -c http.lowSpeedLimit=1024 -c http.lowSpeedTime=20 \
        clone --quiet --depth 1 --branch v0.3.1 https://github.com/sipeed/picoclaw.git "$upstream"
    test "$(git -C "$upstream" rev-parse HEAD)" = "$commit"
fi
git -C "$upstream" apply --check "$repo/patches/picoclaw-0.3.1-sharp.patch"
git -C "$upstream" apply "$repo/patches/picoclaw-0.3.1-sharp.patch"
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
for module in voice tv terminal archive; do
    name="sharp-$module"
    if test "$module" = tv; then name=sharp-tv-mcp; fi
    (cd "$repo/runtime/$module" && "$go_command" build -p "$workers" -trimpath -o "$out/$name" .)
done
(cd "$upstream" && "$go_command" build -p "$workers" -trimpath -tags 'goolm,stdjson' -o "$out/picoclaw" ./cmd/picoclaw)
printf 'Builds are in %s\n' "$out"
