Changes in v0.1.0-dev.20:

- Unify Harbor TUI screens on shared dual-column, scrollable list, multi-select, inline choice bar, and progress components with improved narrow-screen wrapping, contrast, ASCII scrollbars, and mouse hit areas.
- Improve Codex account quota refresh, login recovery, and sign-out handling so signing out clears the active login without removing saved accounts or switching to another account.
- Add native Antigravity JSON account import (`ah accounts import-agy` and `I` in Accounts).
- Add opt-in Codex WebSocket forwarding configuration for managed caller-only Magpie gateways in Connections (takes effect with a WebSocket-patched Magpie build).
- Keep New session drawers open when resizing and protect modified drafts with discard confirmation.

Native development candidate for Apple Silicon macOS and Linux arm64/amd64. For Intel macOS, use the [v0.1.0-dev.18 release](https://github.com/JesseZen/agent-harbor/releases/tag/v0.1.0-dev.18).

Includes Agent Harbor, patched Herdr 0.9.5 (`harbor-v2`), patched Magpie 0.1.4786 (`harbor-v4`) and upstream codex-auth 0.4.0. Install AI CLIs separately or from CLI clients inside Harbor. Local dependency patches are not upstream releases.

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
