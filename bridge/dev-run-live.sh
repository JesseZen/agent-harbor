#!/bin/sh
set -eu

bridge_root=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
. "$bridge_root/dev-package.sh"

case "${1:-}" in
  -h|--help)
    cat <<'EOF'
Usage: dev-run-live.sh [--restore]

  No arguments    Build and replace the active official installation's ah.
  --restore       Restore the saved release binary for the active package.
  -h, --help      Show this help.

Both operations show the target and require a lowercase y in a terminal.
New Harbor processes use that binary with the installation's normal data.
Reopen the popup to see the change.

To test replacements and restore, point AGENT_HARBOR_INSTALL_ROOT at a
disposable script installation. See bridge/tests/README.md for the checks.
EOF
    exit 0
    ;;
  ""|--restore) [ "$#" -le 1 ] || dev_fail 'Usage: dev-run-live.sh [--restore]' ;;
  *) dev_fail 'Usage: dev-run-live.sh [--restore]' ;;
esac

dev_active_release || dev_fail 'The official script installation is required.'
prefix=$install_root
target="$release_dir/agent-harbor"
backup="$release_dir/.agent-harbor-before-dev"
[ -f "$target" ] && [ -x "$target" ] && [ ! -L "$target" ] ||
  dev_fail "Expected a regular executable at $target"
if [ -e "$backup" ] || [ -L "$backup" ]; then
  [ -f "$backup" ] && [ -x "$backup" ] && [ ! -L "$backup" ] ||
    dev_fail "Invalid original binary at $backup"
fi

if [ "${1:-}" = --restore ]; then
  [ -f "$backup" ] || dev_fail "No saved original binary for this release."
  action='Restore the saved release binary'
else
  action='Replace your installed ah with a local development build'
fi

[ -t 0 ] && [ -t 2 ] || dev_fail 'Use an interactive terminal to confirm this change.'
printf '%s at %s.\n' "$action" "$target" >&2
printf '%s\n' 'New Harbor processes will use this binary with your daily workspace and accounts. Open popups keep their current process.' >&2
printf '%s' 'Type y to continue: ' >&2
IFS= read -r answer && [ "$answer" = y ] || dev_fail 'Cancelled.'

staged=
locked=false
cleanup() {
  if [ -n "$staged" ]; then unlink "$staged"; fi
  if "$locked"; then rmdir "$prefix/.install-lock"; fi
}
trap cleanup EXIT
if [ "${1:-}" != --restore ]; then
  staged=$(mktemp "${target%/*}/.harbor-live.XXXXXX")
  dev_build_harbor "$staged"
  chmod 0755 "$staged"
fi

mkdir "$prefix/.install-lock" 2>/dev/null || dev_fail 'Another Harbor installation change is running.'
locked=true
dev_active_release && [ "$release_dir/agent-harbor" = "$target" ] ||
  dev_fail 'The installed release changed. Run the script again for the current installation.'
if [ "${1:-}" = --restore ]; then
  mv -f "$backup" "$target"
  printf '%s\n' 'Restored the release binary.'
else
  if [ ! -e "$backup" ]; then ln "$target" "$backup"; fi
  mv -f "$staged" "$target"
  staged=
  printf '%s\n' 'Installed the development binary. Use ./bridge/dev-run-live.sh --restore to return to the release.'
fi
printf '%s\n' 'Reopen the Harbor popup to load this binary.'
