Changes in v0.1.0-dev.29:

- Upgrade Harbor's Codex status line for Codex CLI `0.174.0+` (`UiTree` `justify: "start"` and single-line `maxLines: 1` thread titles) with strict fail-fast validation across CLI, TUI, Hooks, and MCP (`resources/read`) instead of silent fallback to native status lines or cached text.
- Move Codex status line rollout reads, account checks, Magpie billing lookups, and snapshot writes off the `resources/read` hot path (with shared in-memory account-switch invalidation), eliminating `Status line timed out · /statusline` stalls under Codex's 1s poll limit.
- Display active output throughput (`<N> TPS`, calculated from `output_tokens` during active `working`/`thinking` turns and preserved across idle periods) in Harbor's Codex status line.
- Fix direct packaged `ah` invocations (`ah new --pane`, etc.) from pre-upgrade panes after Homebrew or release upgrades by normalizing stale same-package `HERDR_BIN_PATH` values to the active release's bundled `herdr` while rejecting invalid or relative external paths explicitly without `PATH` fallback.

Native development candidate for Apple Silicon macOS and Linux arm64/amd64. For Intel macOS, use the [v0.1.0-dev.18 release](https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.18).

Includes Agent Harbor, patched Herdr 0.9.5 and patched Magpie 0.1.4786 (`harbor-v4`). Install AI CLIs separately or from CLI clients inside Harbor. Local dependency patches are not upstream releases.

Install (no sudo):

```sh
curl -fsSL https://raw.githubusercontent.com/JesseZen/agent-harbor/main/distribution/install.sh -o /tmp/install-agent-harbor.sh
sh /tmp/install-agent-harbor.sh
```

Put `$HOME/.local/bin` on PATH, then run `ah` or `agent-harbor`.
Update with `ah update`; uninstall with `ah uninstall`. Uninstall preserves accounts, settings and conversations. Updates retain old executables and do not restart running workspaces. Restart your workspace explicitly when ready.

Homebrew:

```sh
brew tap jessezen/agent-harbor https://github.com/JesseZen/agent-harbor
brew install jessezen/agent-harbor/agent-harbor
```

Use `brew upgrade agent-harbor` and `brew uninstall agent-harbor` for Homebrew installations.

The release workflow runs native package and install tests on each packaged platform. Linux binaries require glibc 2.39 or later (for example Ubuntu 24.04). macOS packages are unsigned and lack Apple notarization.

## Upgrading an older script installation

Codex saved logins now use Harbor’s native account pool. The existing
`$CODEX_HOME/accounts/` directory stays in place. An older script-installed
`ah update` can reject the new archive because its installed manager still
requires the former `codex-auth` executable.

Run your normal pre-update backup with the old Harbor before updating if you
use that backup. Download the new release’s `install.sh` asset and run it
against the existing installation prefix. Substitute the installed prefix
and new release tag.

```sh
sh /path/to/new/install.sh update --prefix /absolute/installation/prefix --version TAG
```

Run the new `ah` once, then close and reopen the popup to use the updated launcher.
Homebrew installations use `brew upgrade agent-harbor`.
