#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
  printf '%s\n' 'Usage: ./bridge/dev-magpie.sh' >&2
  exit 2
fi

bridge_root=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
root=$(dirname -- "$bridge_root")
. "$bridge_root/dev-package.sh"
dev_prepare_package agent-harbor magpie
destination="$companion_dir/magpie"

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
