Changes in v0.1.0-dev.30:

- Replace the external `codex-auth` binary and packaging dependency with a built-in Go Codex account pool inside Agent Harbor (directly compatible with existing `$CODEX_HOME/accounts/` schema 4 snapshots, direct `/backend-api/wham/usage`, workspace names, and reset-credit queries, while keeping official `codex login` for OAuth sign-in).
- Replace Codex `Log out` with `Log out locally` (synchronizing the current snapshot and removing only the active Profile's `auth.json` under Codex's `auth.lock` -> `auth.json.lock` protocol without calling `codex logout`), preventing cross-workspace `HTTP 401 token_revoked` sign-outs under the same email.
- Add saved-login removal in TUI (`x` on inactive saved rows in Accounts & Details with shared confirmation) and CLI (`ah accounts remove (--profile ID | --session ID) ACCOUNT_KEY --yes [--json]`) with explicit `state_uncertain` / disk verification diagnostics and zero Codex App Server or OAuth side effects.
- Verify Codex file-backed credentials offline across system, managed, Profile, and session project layers (treating unset `cli_auth_credentials_store` as Codex's default `file` backend and failing fast on unsupported stores), and fix `Esc` cancellation during busy-logout auto-retry.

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
