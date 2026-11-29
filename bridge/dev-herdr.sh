#!/bin/sh
set -eu

if [ "$#" -ne 0 ]; then
  printf '%s\n' 'Usage: ./bridge/dev-herdr.sh' >&2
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
if [ -z "$companion_dir" ] || [ ! -x "$companion_dir/agent-harbor" ] || [ ! -x "$companion_dir/herdr" ]; then
  printf '%s\n' 'Install Agent Harbor with Homebrew or set AGENT_HARBOR_DEV_COMPANION_DIR to its libexec directory.' >&2
  exit 1
fi
companion_dir=$(CDPATH='' cd -- "$companion_dir" && pwd -P)
destination="$companion_dir/herdr"
if [ -L "$destination" ] || [ ! -f "$destination" ]; then
  printf 'Expected a regular executable at %s\n' "$destination" >&2
  exit 1
fi

cache_root="${XDG_CACHE_HOME:-$HOME/.cache}/agent-harbor"
source_cache="$cache_root/herdr.git"
herdr_commit="ee5bfb5041bb3e4a49d591c72308aae3c81ecdde"
if [ ! -d "$source_cache/.git" ]; then
  mkdir -p "$cache_root"
  git clone --filter=blob:none https://github.com/herdrdev/herdr.git "$source_cache"
fi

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

git -C "$source_cache" reset --hard HEAD >/dev/null
git -C "$source_cache" clean -fd >/dev/null
git -C "$source_cache" checkout "$herdr_commit" --detach >/dev/null
git -C "$source_cache" apply \
  "$root/docs/herdr-resume-command.patch" \
  "$root/docs/herdr-remote-executable.patch" \
  "$root/docs/herdr-ui-polish.patch"

printf 'Building patched Herdr (%s)\n' "$herdr_commit"
(cd "$source_cache" && cargo build --release --locked)

target_dir="${CARGO_TARGET_DIR:-$source_cache/target}"
built_herdr="$target_dir/release/herdr"
if [ ! -x "$built_herdr" ]; then
  printf 'Expected built Herdr executable at %s\n' "$built_herdr" >&2
  exit 1
fi

staged=$(mktemp "$companion_dir/.herdr-dev.XXXXXX")
trap 'if [ -n "$staged" ]; then rm -f "$staged"; fi' EXIT
cp "$built_herdr" "$staged"
chmod 0755 "$staged"
"$staged" --version
mv -f "$staged" "$destination"
staged=
printf 'Installed %s\n' "$destination"
printf '%s\n' 'Restart your Harbor Herdr client (Ctrl+B q then ah) to load the updated client UI.'
