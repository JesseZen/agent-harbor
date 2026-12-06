#!/bin/sh
set -eu

if [ "$#" -ne 1 ] || [ -z "$1" ]; then
    printf 'Usage: sh bridge/test-local.sh TEST_PATTERN\n' >&2
    exit 2
fi

module=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
go_bin=$(command -v go)
# Keep Go's caches warm across edits. Test homes and runtime caches are disposable.
go_cache=$("$go_bin" env GOCACHE)
go_mod_cache=$("$go_bin" env GOMODCACHE)
fixture=$(mktemp -d /tmp/ah-test.XXXXXX)
trap 'rm -rf -- "$fixture"' 0
trap 'exit 130' INT
trap 'exit 143' TERM
fixture=$(CDPATH= cd -- "$fixture" && pwd -P)
for dir in home tmp config data state cache runtime codex sqlite; do
    mkdir -m 0700 "$fixture/$dir"
done
# Match GitHub Actions default umask so tests cannot rely on 0700 t.TempDir().
umask 022

cd "$module"
env -i PATH="$PATH" HOME="$fixture/home" TMPDIR="$fixture/tmp" \
    XDG_CONFIG_HOME="$fixture/config" XDG_DATA_HOME="$fixture/data" \
    XDG_STATE_HOME="$fixture/state" XDG_CACHE_HOME="$fixture/cache" \
    XDG_RUNTIME_DIR="$fixture/runtime" CODEX_HOME="$fixture/codex" \
    CODEX_SQLITE_HOME="$fixture/sqlite" GOCACHE="$go_cache" GOMODCACHE="$go_mod_cache" \
    CGO_ENABLED="${CGO_ENABLED:-}" GOENV=off GOWORK=off \
    "$go_bin" test ./... -trimpath -count=1 -timeout=3m -run "$1"
