#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
  printf '%s\n' 'Usage: ./bridge/dev-herdr.sh' >&2
  exit 2
fi

bridge_root=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
root=$(dirname -- "$bridge_root")
. "$bridge_root/dev-package.sh"
dev_prepare_package agent-harbor herdr
destination="$companion_dir/herdr"

cache_root="${XDG_CACHE_HOME:-$HOME/.cache}/agent-harbor"
source_cache="$cache_root/herdr.git"
herdr_commit=$(python3 "$root/distribution/herdr-release.py" base)
zig_bin="${ZIG:-}"
if [ -z "$zig_bin" ] && [ -x "$cache_root/zig-0.16.0/zig" ]; then
  zig_bin="$cache_root/zig-0.16.0/zig"
fi
if [ -z "$zig_bin" ]; then
  zig_bin=$(command -v zig 2>/dev/null || true)
fi
if [ -z "$zig_bin" ] || [ ! -x "$zig_bin" ]; then
  printf '%s\n' 'Zig 0.16.0 is required; set ZIG or place it at ~/.cache/agent-harbor/zig-0.16.0/zig.' >&2
  exit 1
fi
export ZIG="$zig_bin"
if [ -z "${LIBGHOSTTY_VT_ZIG_SYSTEM_DIR:-}" ] && [ -d "$cache_root/zig-system-deps" ]; then
  export LIBGHOSTTY_VT_ZIG_SYSTEM_DIR="$cache_root/zig-system-deps"
fi
export RUSTUP_TOOLCHAIN="${RUSTUP_TOOLCHAIN:-stable}"

work=$(mktemp -d "${TMPDIR:-/tmp}/harbor-herdr-build.XXXXXX")
staged=
cleanup() {
  if [ -n "$staged" ]; then unlink "$staged"; fi
  rm -rf -- "$work"
}
trap cleanup EXIT
source="$work/herdr"
if git -C "$source_cache" cat-file -e "$herdr_commit^{commit}" 2>/dev/null; then
  git clone --quiet --shared --no-checkout "$source_cache" "$source"
else
  git init --quiet "$source"
  git -C "$source" fetch --depth=1 https://github.com/herdrdev/herdr.git "$herdr_commit"
fi
git -C "$source" checkout --quiet --detach "$herdr_commit"
python3 "$root/distribution/herdr-release.py" apply "$source"

target_dir="${CARGO_TARGET_DIR:-$cache_root/dev/$dev_id/herdr-target}"
mkdir -p "$target_dir"
target_dir=$(CDPATH='' cd -- "$target_dir" && pwd -P)
printf 'Building patched Herdr (%s)\n' "$herdr_commit"
(cd "$source" && CARGO_TARGET_DIR="$target_dir" cargo build --release --locked)

staged=$(mktemp "$companion_dir/.herdr-dev.XXXXXX")
cp "$target_dir/release/herdr" "$staged"
chmod 0755 "$staged"
"$staged" --version
mv -f "$staged" "$destination"
staged=
printf 'Installed %s\n' "$destination"
printf '%s\n' 'Restart the development Herdr client with ./bridge/dev-run.sh --workspace to load the updated client UI.'
