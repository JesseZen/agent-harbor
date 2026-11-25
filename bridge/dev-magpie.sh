#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
  printf '%s\n' 'Usage: ./bridge/dev-magpie.sh' >&2
  exit 2
fi

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
companion_dir=${AGENT_HARBOR_DEV_COMPANION_DIR:-}
if [ -z "$companion_dir" ] && command -v brew >/dev/null 2>&1; then
  package_prefix=$(brew --prefix agent-harbor 2>/dev/null || true)
  if [ -n "$package_prefix" ]; then
    companion_dir="$package_prefix/libexec"
  fi
fi
if [ -z "$companion_dir" ] || [ ! -x "$companion_dir/agent-harbor" ] || [ ! -x "$companion_dir/magpie" ]; then
  printf '%s\n' 'Install Agent Harbor with Homebrew or set AGENT_HARBOR_DEV_COMPANION_DIR to its libexec directory.' >&2
  exit 1
fi
companion_dir=$(CDPATH='' cd -- "$companion_dir" && pwd -P)
destination="$companion_dir/magpie"
if [ -L "$destination" ] || [ ! -f "$destination" ]; then
  printf 'Expected a regular executable at %s\n' "$destination" >&2
  exit 1
fi

. "$root/distribution/magpie-build.sh"
source_cache="${XDG_CACHE_HOME:-$HOME/.cache}/agent-harbor/magpie.git"
staged=$(mktemp "$companion_dir/.magpie-dev.XXXXXX")
trap 'if [ -n "$staged" ]; then rm -f "$staged"; fi' EXIT
GOOS=$(go env GOHOSTOS)
GOARCH=$(go env GOHOSTARCH)
export GOOS GOARCH
printf 'Building Magpie %s (%s/%s)\n' "$magpie_version" "$GOOS" "$GOARCH"
build_magpie "$root" "$source_cache" "$staged"
chmod 0755 "$staged"
"$staged" --version
mv -f "$staged" "$destination"
staged=
printf 'Installed %s\n' "$destination"
