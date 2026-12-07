#!/bin/sh
set -eu

bridge_root=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
. "$bridge_root/dev-package.sh"
case "${1:-}" in
  -h|--help)
    cat <<'EOF'
Usage: dev-run.sh [--demo | --mock FILE | --workspace [HARBOR_ARGS...] | --workspace-path]

  No arguments        Open an empty UI preview. Its temporary files are removed on exit.
  --demo              Preview sample Sessions and Accounts. Use Ctrl+C to quit.
  --mock FILE         Preview synthetic data from a JSON fixture.
  --workspace [ARGS]  Run a real development workspace with persistent state.
  --workspace-path    Print the default workspace state path for this worktree.
  -h, --help          Show this help.

To clear the default workspace, run dev-run.sh --workspace stop if it is
running. If you started a managed Magpie there, run
dev-run.sh --workspace magpie stop too. Review the path from --workspace-path,
then remove that state directory. The sibling package can be reused.
For a custom package, use its explicitly configured AGENT_HARBOR_BRIDGE_HOME.

For preview checks and the mock JSON format, see bridge/tests/README.md.
EOF
    exit 0
    ;;
  --workspace-path)
    [ "$#" -eq 1 ] || dev_fail 'Usage: dev-run.sh --workspace-path'
    [ -z "${AGENT_HARBOR_DEV_COMPANION_DIR:-}" ] ||
      dev_fail 'For a custom package, check the AGENT_HARBOR_BRIDGE_HOME used to launch it.'
    dev_worktree_root
    printf '%s\n' "$dev_root/state"
    exit 0
    ;;
  --workspace) shift ;;
  version|--version) ;;
  ""|--demo|--mock)
    mode=empty
    fixture=
    case "${1:-}" in
      "") [ "$#" -eq 0 ] || dev_fail 'Usage: dev-run.sh' ;;
      --demo) [ "$#" -eq 1 ] || dev_fail 'Usage: dev-run.sh --demo'; mode=1 ;;
      --mock)
        [ "$#" -eq 2 ] && [ -f "$2" ] || dev_fail 'Usage: dev-run.sh --mock FILE'
        mode=mock
        fixture=$2
        ;;
    esac

    work=$(mktemp -d "${TMPDIR:-/tmp}/harbor-ui.XXXXXX")
    trap 'rm -rf -- "$work"' EXIT
    work=$(CDPATH='' cd -- "$work" && pwd -P)
    mkdir "$work/home" "$work/tmp" "$work/bin"
    if [ -n "$fixture" ]; then cp -- "$fixture" "$work/mock.json"; fi
    (cd "$bridge_root" && GOWORK=off CGO_ENABLED=0 go test -c -o "$work/preview")
    (cd "$work" && env -i HOME="$work/home" TMPDIR="$work/tmp" PATH="$work/bin" \
      AGENT_HARBOR_BRIDGE_HOME="$work/state" HARBOR_TUI_WALKTHROUGH="$mode" \
      TERM="${TERM:-xterm-256color}" COLORTERM="${COLORTERM:-}" LANG="${LANG:-en_US.UTF-8}" \
      ${NO_COLOR+NO_COLOR=1} "$work/preview" '-test.run=^TestTUIWalkthrough$')
    exit
    ;;
  *) dev_fail 'Use dev-run.sh --workspace to pass commands to the development workspace.' ;;
esac

dev_prepare_package agent-harbor herdr magpie

if [ -z "${AGENT_HARBOR_DEV_COMPANION_DIR:-}" ]; then
  export AGENT_HARBOR_BRIDGE_HOME="$dev_root/state"
  unset AGENT_HARBOR_HERDR_BIN AGENT_HARBOR_MAGPIE_BIN AGENT_HARBOR_BRIDGE_USER_PATHS
  unset HERDR_BIN_PATH HERDR_SOCKET_PATH HERDR_SESSION HERDR_PANE_ID
fi

staged=$(mktemp "$companion_dir/.agent-harbor-dev.XXXXXX")
cleanup() {
  if [ -n "$staged" ]; then
    unlink "$staged"
  fi
}
trap cleanup EXIT
dev_build_harbor "$staged"
chmod 0755 "$staged"
mv -f "$staged" "$companion_dir/agent-harbor"
staged=

export AGENT_HARBOR_DEV_IDENTITY_EXECUTABLE="$companion_dir/agent-harbor"
if [ "$#" -eq 0 ]; then
  if ! "$companion_dir/agent-harbor" _refresh-session-names; then
    printf '%s\n' 'Could not refresh automatic Codex session names.' >&2
  fi
fi
exec "$companion_dir/agent-harbor" "$@"
