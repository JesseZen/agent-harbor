#!/bin/sh
# Start only an isolated UI fixture next to a build made from this candidate.
set -eu
program_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
case "$program_dir" in /workspace/harbor-sessions-home.*) ;; *) exit 2;; esac
test -x "$program_dir/ah-home" && test -x "$program_dir/sessions-check"
umask 077
fresh=
case $# in
0)
    b=$(mktemp -d /workspace/harbor-sessions-layouts.facet-batch.sessions-home.XXXXXXXX)
    sandbox=$b/sandbox-demo
    mkdir "$sandbox"
    printf '%s\n' "$program_dir" > "$sandbox/.owned-by-sessions-home-demo"
    for v in home config cache state data runtime tmp; do mkdir "$sandbox/$v"; done
    fresh=1
    ;;
2)
    test "$1" = "--reopen"
    b=$2
    case "$b" in /workspace/harbor-sessions-layouts.facet-batch.sessions-home.*) ;; *) exit 2;; esac
    test "$(CDPATH= cd -- "$b" && pwd -P)" = "$b"
    sandbox=$b/sandbox-demo
    test -d "$sandbox" && test ! -L "$sandbox" && test "$(stat -c %u "$sandbox")" = "$(id -u)"
    test -f "$sandbox/.owned-by-sessions-home-demo" && test ! -L "$sandbox/.owned-by-sessions-home-demo"
    test "$(cat "$sandbox/.owned-by-sessions-home-demo")" = "$program_dir"
    ;;
*) printf '%s\n' 'Use without arguments for a fresh demo, or --reopen with an earlier demo directory.' >&2; exit 2 ;;
esac
exec 9>"$sandbox/.demo.lock"
flock -n 9 || { printf '%s\n' 'That isolated Sessions demo is already running.' >&2; exit 2; }
remote_term=${TERM:-xterm-256color}
case "$remote_term" in *[!a-zA-Z0-9_+.-]*|'') remote_term=xterm-256color;; esac
# The launcher holds FD 9; long-lived fixture/app descendants must not inherit it.
setsid /usr/bin/sleep 3600 </dev/null >/dev/null 2>&1 9>&- &
sim=$!
rpc=
socket=
trap 'if [ -n "$rpc" ]; then kill "$rpc" 2>/dev/null || :; wait "$rpc" 2>/dev/null || :; rm -f "$socket"; fi; kill "$sim" 2>/dev/null || :; wait "$sim" 2>/dev/null || :' EXIT
trap 'exit 130' HUP INT TERM
run_clean() {
 env -i PATH=/usr/bin:/bin TERM="$remote_term" COLORTERM="${COLORTERM:-}" LANG=C.UTF-8 HOME="$sandbox/home" \
    XDG_CONFIG_HOME="$sandbox/config" XDG_CACHE_HOME="$sandbox/cache" XDG_STATE_HOME="$sandbox/state" \
    XDG_DATA_HOME="$sandbox/data" XDG_RUNTIME_DIR="$sandbox/runtime" TMPDIR="$sandbox/tmp" \
    AGENT_HARBOR_BRIDGE_HOME="$sandbox/db" CODEX_HOME="$sandbox/home/codex" \
    CLAUDE_CONFIG_DIR="$sandbox/home/claude" AGENT_HARBOR_HERDR_BIN="$sandbox/no-live-herdr" HERDR_BIN_PATH="$sandbox/no-live-herdr" \
    HERDR_SOCKET_PATH="$socket" HTTP_PROXY=http://127.0.0.1:1 HTTPS_PROXY=http://127.0.0.1:1 "$@" 9>&-
}
if [ -n "$fresh" ]; then
 run_clean WORKBENCH_EVIDENCE=seed WORKBENCH_FIXTURE_GROUP="$sim" "$program_dir/sessions-check" -test.run '^TestWorkbenchNativeEvidence$' >/dev/null
fi
socket=$sandbox/db/herdr/herdr.sock
mkdir -p "$(dirname "$socket")"
if [ -S "$socket" ] && [ ! -L "$socket" ]; then rm -f "$socket"; fi
env -i PATH=/usr/bin:/bin HOME="$sandbox/home" /usr/bin/python3 "$program_dir/bridge/tests/facet-finder/fixture_rpc.py" "$socket" </dev/null >/dev/null 2>&1 9>&- &
rpc=$!
for step in 1 2 3 4 5 6 7 8 9 10; do [ -S "$socket" ] && break; sleep .1; done
test -S "$socket"
printf 'Isolated demo state: %s\n' "$b"
run_clean "$program_dir/ah-home" _app
printf 'Isolated demo state: %s\n' "$b"
