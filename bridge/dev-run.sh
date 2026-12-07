#!/bin/sh
set -eu

bridge_root=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
. "$bridge_root/dev-package.sh"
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
(cd "$bridge_root" && GOWORK=off CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-X main.version=dev-local" -o "$staged" .)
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
