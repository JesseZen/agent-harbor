Changes in v0.1.0-dev.18:

- Add encrypted incremental workspace snapshots, scheduled auto-backup daemon, and one-click rollback / cross-host restore (`ah backup`, `ah restore`, and `Settings › Snapshots & backup` in the TUI), preserving Harbor state, isolated Profiles, AI conversation histories, and `.gitignore`-filtered project working trees with automatic Codex SQLite `rollout_path` rebinding.
- Add the zero-knowledge Backup Transport Plugin protocol (`plugin:<name>://...`) and built-in OCI 1.1 registry transport (`oci://...` / `_backup-plugin-oci`), supporting OCI object-storage registries (including CNB `oci.cnb.cool`) alongside local/external drives and `rclone:` remotes.
- Add full Claude Code Native & isolated Profile management plus Magpie gateway routing, Extensions v2 (3-way Skill install targets, Hooks, MCP probes, Plugins), context & quota awareness (`ah context`, `ah accounts`, `_sidebar-observer`), and multi-session CLI orchestration (`ah show`, `ah reassociate`, `ah stop-session`).

Native development candidate for macOS and Linux, arm64 and amd64.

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

The release workflow runs native package/install tests on all four platforms. Real client account and recovery acceptance has a separate scope documented in the repository; a package test is not full client acceptance. Linux binaries require glibc 2.35 or later (for example Ubuntu 22.04 or Debian 12). macOS builds are unsigned developer candidates, without Apple notarization.
