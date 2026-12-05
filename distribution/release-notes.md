Changes in v0.1.0-dev.27:

- Add cross-machine CLI control (`ah --machine <NAME_OR_ID> <subcmd>`) over strict non-interactive SSH reusing saved remote workspace identities, with framed stdout/stderr transport for stderr-stripping SSH gateways, immutable `machine` IDs and local `herdr_bin` rewriting in `--pane --json` output, and `--yes` support for `verify` and `remove`.
- Update the managed `herdr` wrapper so top-level `herdr --machine <NAME_OR_ID> ...` commands skip local `--session agent-harbor` injection while keeping managed Herdr config isolation, and document cross-machine orchestration in the built-in `agent-harbor` skill.
- Add Profile-scoped Browser and Computer Use MCP presets in Extensions.
- Fix a Bubble Tea v2 terminal input race where a timed-out `ESC [` prefix could swallow a following repaired SGR mouse wheel frame.

Native development candidate for Apple Silicon macOS and Linux arm64/amd64. For Intel macOS, use the [v0.1.0-dev.18 release](https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.18).

Includes Agent Harbor, patched Herdr 0.9.5, patched Magpie 0.1.4786 (`harbor-v4`) and upstream codex-auth 0.4.0. Install AI CLIs separately or from CLI clients inside Harbor. Local dependency patches are not upstream releases.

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
