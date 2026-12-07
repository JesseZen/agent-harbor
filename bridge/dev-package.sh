# Shared by the developer scripts. bridge_root is the canonical bridge directory.

dev_fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

dev_active_release() {
  install_root=${AGENT_HARBOR_INSTALL_ROOT:-"$HOME/.local/share/agent-harbor"}
  install_root=$(CDPATH='' cd -- "$install_root" 2>/dev/null && pwd -P) || return 1
  [ ! -L "$install_root/.agent-harbor-distribution" ] &&
    [ "$(cat "$install_root/.agent-harbor-distribution" 2>/dev/null)" = agent-harbor-distribution-v1 ] &&
    [ -L "$install_root/current" ] || return 1
  release_dir=$(CDPATH='' cd -- "$install_root/current" 2>/dev/null && pwd -P) || return 1
  [ "${release_dir%/*}" = "$install_root/releases" ] &&
    [ ! -L "$release_dir/.agent-harbor-package" ] &&
    [ "$(cat "$release_dir/.agent-harbor-package" 2>/dev/null)" = agent-harbor-package-v1 ]
}

dev_build_harbor() (
  cd "$bridge_root"
  GOWORK=off CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "-X main.version=dev-local" -o "$1" .
)

dev_seed_executable() (
  source=$1
  destination=$2
  staged=$(mktemp "$companion_dir/.seed.XXXXXX")
  trap 'unlink "$staged"' EXIT
  cp "$source" "$staged"
  chmod 0755 "$staged"
  # Another command may have seeded or rebuilt this executable already.
  ln "$staged" "$destination" 2>/dev/null || [ -e "$destination" ]
)

dev_worktree_root() {
  digest=$(printf '%s' "$bridge_root" | git hash-object --stdin)
  dev_id=$(printf '%.16s' "$digest")
  dev_root=${XDG_STATE_HOME:-"$HOME/.local/state"}/agent-harbor-dev/$dev_id
}

dev_prepare_package() {
  dev_worktree_root
  companion_dir=${AGENT_HARBOR_DEV_COMPANION_DIR:-"$dev_root/package"}

  if [ -z "${AGENT_HARBOR_DEV_COMPANION_DIR:-}" ]; then
    (umask 077 && mkdir -p "$companion_dir")
  fi
  companion_dir=$(CDPATH='' cd -- "$companion_dir" && pwd -P) ||
    dev_fail 'Set AGENT_HARBOR_DEV_COMPANION_DIR to an existing development package directory.'
  if [ -e "$companion_dir/.agent-harbor-package" ] || [ -L "$companion_dir/.agent-harbor-package" ]; then
    dev_fail "Refusing to rebuild an official release package: $companion_dir"
  fi

  if [ -z "${AGENT_HARBOR_DEV_COMPANION_DIR:-}" ]; then
    release_dir=
    for name in agent-harbor herdr magpie; do
      if [ ! -e "$companion_dir/$name" ] && [ ! -L "$companion_dir/$name" ]; then
        if [ -z "$release_dir" ]; then
          dev_active_release ||
            dev_fail "Install Agent Harbor with the official script to seed this worktree, or set AGENT_HARBOR_DEV_COMPANION_DIR."
        fi
        if [ ! -f "$release_dir/$name" ] || [ ! -x "$release_dir/$name" ] || [ -L "$release_dir/$name" ]; then
          dev_fail "Expected a regular executable at $release_dir/$name"
        fi
        dev_seed_executable "$release_dir/$name" "$companion_dir/$name"
      fi
    done
  fi

  for name do
    if [ ! -f "$companion_dir/$name" ] || [ ! -x "$companion_dir/$name" ] || [ -L "$companion_dir/$name" ]; then
      dev_fail "Expected a regular executable at $companion_dir/$name"
    fi
  done
}
