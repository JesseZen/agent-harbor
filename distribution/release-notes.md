Changes in v0.1.0-dev.24:

- Add an in-TUI `Take over backup writes` confirmation flow in Settings > Snapshots & backup for both connecting to an existing repository with snapshots from another workspace and resuming backup writes after a restore or workspace replacement, without requiring `--allow-new-writer` on the CLI.
- Re-verify the latest completed snapshot before saving write authorization and keep the snapshot summary and takeover warning visible above long repository URIs on narrow popups.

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
