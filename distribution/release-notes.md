Changes in v0.1.0-dev.16:

- Add Antigravity CLI (`agy`) support across session launch, options, status line telemetry, Accounts status/switch, recovery, and Magpie Antigravity isolation.
- Rebuild Linux Herdr candidate binaries on Ubuntu 22.04 so Linux packages work on glibc 2.35+ distributions (such as Ubuntu 22.04 and Debian 12).
- Add Connections Remote machines TUI with a 3-step SSH setup wizard, SSH in-band resize, and a generic CLI client manager with onboarding/mirror install and background updates.
- Refactor New session into a dual-pane workbench with inline steppers and reasoning pickers, add Sessions parent-child hierarchy, stopped-session previews, confirmed stop-and-remove, popup Back/Close header controls, and a Herdr shortcuts Settings subpage.
- Add scriptable Herdr pane launch/resume/stop CLI flags, built-in agent skill (`ah --skill`), and Harbor status line providers for Codex and AGY.

Native development candidate for macOS and Linux, arm64 and amd64.

Includes Agent Harbor, patched Herdr 0.9.5 (`harbor-v2`), patched Magpie 0.1.4786 (`harbor-v3`) and upstream codex-auth 0.4.0. Install the Codex or Antigravity CLI separately; native and official npm installations are supported. Local dependency patches are not upstream releases.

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
