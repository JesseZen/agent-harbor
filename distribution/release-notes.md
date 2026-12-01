Changes in v0.1.0-dev.17:

- Upgrade the Remote SSH 3-step setup wizard: probe remote `npm` and multi-CLI status, let users opt in to installing any supported AI CLI (Codex, Claude Code, Gemini CLI, OpenCode, Pi; all unchecked by default) with Official / China mirror (`npmmirror`) / Local upload sources, save the remote machine before optional CLI installs, filter SSH host-key noise, classify real network errors, add `i Full log`, and reuse checkpoints on retry/source-switch (`m China mirror`, `s Local upload`, `d Skip CLI & done`).
- Simplify startup dependency checks (Plan A): open the workspace directly whenever bundled Herdr 0.9.5 is ready without blocking on missing AI CLIs, and add a `c CLI clients` shortcut on empty Sessions.
- Extend `ah cli install` to install npm-backed AI CLIs (Claude Code, Gemini CLI, OpenCode, Pi) on both Official and China mirror sources.
- Add `ah edit` (including `--restart` mid-task reconfiguration and same-instance Codex model switching) and Model Race Web workbench improvements.

Native development candidate for macOS and Linux, arm64 and amd64.

Includes Agent Harbor, patched Herdr 0.9.5 (`harbor-v2`), patched Magpie 0.1.4786 (`harbor-v3`) and upstream codex-auth 0.4.0. Install AI CLIs separately or from CLI clients inside Harbor. Local dependency patches are not upstream releases.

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

The release workflow runs native package/install tests on all four platforms. Real client account and recovery acceptance has a separate scope documented in the repository; a package test is not full client acceptance. Linux binaries require glibc 2.35 or later (for example Ubuntu 22.04 or Debian 12). macOS builds are unsigned developer candidates, without Apple notarization.
