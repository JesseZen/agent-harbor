# Remote workspaces

Harbor uses Herdr's native multi-machine UI. Run the Herdr client on your laptop;
the selected server owns Harbor's management popup, project files, terminals and
agent clients. Closing the client or losing SSH does not deliberately stop the
server or its tasks. Commands that need approval still wait for your answer.

This branch requires the local Herdr remote-executable patch described in
[Herdr integration](herdr-integration.md). This is an experimental integration,
not an accepted or released Herdr capability. The query candidate alone is not
enough to add an isolated remote workspace.

## Prepare once

Install the matching Linux or macOS Harbor candidate into a dedicated prefix on
the server, using the candidate's installer. Install a native client executable
there (or inspect/install into the workspace's `--state` directory via
`agent-harbor cli probe codex --state /srv/harbor-state --json` and
`agent-harbor cli install codex --state /srv/harbor-state`, or offline via
`--from-archive PATH --sha256 HEX`) and deliberately configure its login or
providers. Harbor does not copy your laptop's credentials, conversation history,
plugins or project files.

Confirm ordinary SSH access and save the server's verified host key in
`~/.ssh/known_hosts`. Both Harbor and Herdr enforce non-interactive strict
host-key verification (`BatchMode=yes`, `StrictHostKeyChecking=yes`), so do not
set `UserKnownHostsFile /dev/null` or rely on `StrictHostKeyChecking no` to
skip recording the host key. Then, from your laptop:

```sh
agent-harbor remote probe --ssh workbox [--port 2222] [--state /srv/harbor-state] [--json]
agent-harbor remote add Build \
  --ssh workbox \
  --binary /srv/harbor/agent-harbor \
  --state /srv/harbor-state \
  --native
# Or install Harbor automatically (server download or local download + SSH upload):
agent-harbor remote add Build \
  --ssh workbox \
  --install auto \
  --native
agent-harbor
```

You can also manage remote machines directly inside the Harbor popup under
**Connections → Remote machines**. Press `2` to select Remote machines directly,
`1` for Magpie gateways, or `Tab` / `Shift+Tab` to cycle between them. Here you can inspect status, reconnect, remove local profiles, or press `a`
to run the 3-step OpenSSH setup wizard (`~/.ssh/config` picker, preflight check
with `cli status`, optional multi-CLI selection with Official / China mirror /
local upload, and server download or local-download + SSH upload).

Replace the SSH alias and absolute server paths. `--native` explicitly chooses
the server's native client configuration at first setup; it does not modify an
already completed onboarding choice. Without it, an existing remote onboarding
must already be complete. The state directory must be empty or Harbor-owned and
private. Setup is idempotent for the same owned workspace.

Select **Build** in Herdr's machine sidebar. Open the Harbor popup as usual;
the list, directory picker and connection settings belong to that server. A
server's native connection uses that server's client configuration. Its
`127.0.0.1` Magpie address refers to that server, not your laptop.

The initial remote package installation is separate from adding a connection.
`remote add` does not replace a server's Herdr installation or deploy executables.

## Daily operation

```sh
agent-harbor remote list --json
agent-harbor remote status Build --json
agent-harbor remote reconnect Build
agent-harbor remote remove PROFILE_ID
```

Use the opaque profile ID from `remote list` for removal. Removing or disabling
a machine disconnects it and leaves its server and tasks running. SSH
authentication and host-key recovery follow Herdr/OpenSSH; unavailable remote
machines do not fall back to Local. Herdr's cached disconnected display is not
proof that a task is currently running.

Use the saved label or profile ID with the leading `--machine` flag to run
Harbor CLI commands on one server. Paths and session IDs belong to that server.
Supply explicit confirmation flags when required. New and resumed sessions
require `--pane`. If a new session needs a recovery hook choice, pass
`--recovery-setup prepare|skip`. Most commands receive EOF on stdin. The
`restore`, `backup init` and `backup snapshots` commands can read a repository
password through SSH using `--password-stdin`. Their repository password
files and S3 credentials come from the selected server when configured there.

```sh
ah --machine Build sessions --running --json
ah --machine Build show --json "$session_id"
ah --machine Build context --json "$session_id"
ah --machine Build new --pane --dir /srv/project --placement tab --no-focus --wait --json
ah --machine Build stop-session --yes "$session_id"
ah --machine Build update
ah --machine Build backup snapshots --workspace-history
ah --machine Build backup now --detach --json
ah --machine Build workspace backup-status
ah --machine Build restore --dry-run --snapshot SNAPSHOT_ID
ah --machine Build workspace restore-status
```

A confirmed isolated S3 restore and detached backup use the selected server's
durable workspace service. Use the operation ID to query the same task after
disconnecting. The same backup CLI also supports `backup init`,
`backup status` and `backup replace-rollback` over SSH.

The remote `update` command applies to script installations. Run the official
installer on the server to set one up.

The JSON launch response provides `machine` (the immutable machine ID),
`pane_id` and the local `herdr_bin`.
Use `"$herdr_bin" --machine "$machine" agent read "$pane_id" --source visible`
or the corresponding `agent prompt`, `agent wait` and `agent send-keys` commands.
If `herdr_bin` is empty, open the updated Harbor locally to refresh the wrapper.

For unattended work, the server needs independent provider access, source files,
MCP services and any Git credentials required by the task. A forwarded laptop
SSH agent or a laptop-hosted gateway cannot perform new operations while that
laptop is offline.

## Restart and temporary environments

An SSH reconnection reattaches to existing remote processes. A server restart or
recycled container ends those processes. Harbor disables Herdr automatic agent
restoration and retains the existing explicit conversation/connection review.

Persist Harbor's state directory, the project's files, the client's history and
the necessary configuration using the host's supported storage mechanisms. Code
backup alone does not establish that client history is retained. If the state
directory is missing, the saved identity-specific executable fails closed. A
new environment requires explicit preparation and a new saved connection; it
does not silently inherit the old workspace's identity.

For an intentionally temporary platform, reopen it through that platform's
normal controls. Harbor does not prevent provider-enforced recycling or schedule
environment restarts.

## Implementation and validation

The server stores a private workspace context and generates an identity-specific
Herdr wrapper. The local Herdr saved profile pins that exact executable. Wrapper
invocations validate the context and session before forwarding native Herdr
probes and bridges. Process, file and socket ownership checks stay on the server
that owns them. Terminal transport, rendering, navigation and reconnects remain
Herdr's responsibility; Harbor does not implement a second terminal protocol.

The remote CLI uses the saved `remote_executable` over strict, non-interactive
SSH. The wrapper checks the same workspace identity for `_harbor-cli`, then
runs the requested Harbor command in the saved server environment. Older
servers require a Harbor upgrade on the server before they can handle
`ah --machine`. The existing `herdr --machine Build ...` commands remain available.

For packaged workspaces, the remote wrapper follows the workspace's verified
package launcher for Harbor and the bundled Herdr across updates. If a workspace
was prepared before that launcher was available, run
`ah remote prepare --state /srv/harbor-state` once on the server to migrate the
wrapper and preserve the saved workspace ID and executable path.

`bridge/tests/remote_workspace.py` exercises real SSH between two isolated Linux
environments, native Herdr UI, a remote Harbor popup and native Codex against a
synthetic provider. It checks completion after client termination, matching
process/conversation after reconnect, local state isolation and replacement
rejection. Physical laptop sleep and platform-specific data retention need
separate host acceptance.

See [candidate validation](remote-workspaces-validation.md) for tested versions,
package checksums and the limits of the disconnect tests.
