# Agent Harbor development candidate

This package is an experimental contraction build. Herdr's recovery query and Magpie's caller-only mode are local contribution candidates, not accepted or released upstream. Install only into a new empty dedicated prefix; the installer refuses populated prefixes and existing PATH links. Do not replace a supported installation.

The previous supported workflow is not included in this public snapshot. This snapshot publishes development candidates through GitHub Releases; see the [installation guide](../README.md#install-and-update).

Provide a native executable named for the client on PATH. Harbor does not inspect npm/vendor layouts or execute wrappers to discover versions. Install the supported native client binary explicitly. Identity is observed from Herdr; recovery requires its query plus explicit uncertainty approval. Legacy IDs retain their original provenance and require review/reassociation, never automatic official trust. Harbor does not scan client histories or private writer locks, and does not delete conversation histories.

Build with `AGENT_HARBOR_DEVELOPMENT_CANDIDATE=1`, an explicit release tag as the version, dependency directory, and explicit `AGENT_HARBOR_CANDIDATE_TARGETS` (default linux-amd64). Each target requires `herdr/herdr-candidate-TARGET`, its `.sha256` containing the binary digest and `.source` containing exactly `60a5316204b0c538229defb2628e50660a469b85`. This local patch is based on `ee5bfb5041bb3e4a49d591c72308aae3c81ecdde`. It also requires `magpie/magpie-caller-candidate-TARGET` and matching `.sha256` and `.source` files; the Magpie source value is `58cf2ad413d0175810629dd20127361e5277582c`. The repository's `docs/magpie-caller-integration.md` explains how to build it. Candidate source metadata is an operator-provided attestation, not an upstream signature.

The filename, version and packaged README identify the candidate. No automatic upgrades or process/configuration changes are performed by installation.

Selected candidate flows have been exercised on native Linux amd64 and macOS arm64. Linux arm64 passed native Go tests and public installer verification for `v0.1.0-dev.34`. macOS amd64 has cross-build and package evidence only. These results apply to the revisions and flows that were exercised. Verify changes on the relevant targets, and keep official upstream acceptance and release as separate, open delivery gates.

## Using the candidate

### Switching Claude without restarting the conversation

For an isolated source-built Linux trial only, set `AGENT_HARBOR_EXPERIMENTAL_CLAUDE_LIVE_ROUTE=1` in the pane launcher environment and use the matching strict-capable Magpie. In Claude, open **/model**, highlight a qualified `provider/model`, press **s**, and wait for Harbor's route confirmation. Enter or typing a model name is not a session-only gesture. A missing strict gateway is an error, not permission to use another upstream. For supported providers, enrollment, cold start and reauthorization, see the [native route experiment](../docs/experiments/claude-native-model-picker.md). Without opting in, keep using the existing Harbor Edit workflow.

### Remote workspaces

This branch also requires the Herdr remote-executable patch on top of the query
candidate. Each Herdr asset needs a `.remote-patch.sha256` file containing the
SHA-256 of `docs/herdr-remote-executable.patch`; package creation rejects a missing
or different attestation. The remote patch is a local candidate, not an upstream
release.

Install the matching candidate on a server and configure its native client.
From your laptop, run `agent-harbor remote add Build --ssh workbox --binary
/srv/harbor/agent-harbor --state /srv/harbor-state --native`, using your actual SSH
alias and absolute server paths. Then open `agent-harbor` and select Build in
Herdr's machine sidebar. The Harbor popup, directories, clients and connections
belong to that server; the local client renders them through native Herdr.

`remote list --json`, `remote status Build --json` and `remote reconnect Build`
manage connection visibility and SSH authentication. `remote remove PROFILE_ID`
forgets a connection without stopping its tasks. Closing the local client leaves
remote work running. Provider access, Git authentication and MCP services must
remain available without the laptop. Temporary environment recycling ends its
processes; reopening the host and reviewing conversation recovery are separate
from reconnecting to a live server. Preserve client histories as well as code.

### Local workspace

Run `./agent-harbor` to open the workspace. First-run checks offer Local Codex, a Harbor-managed Magpie, or a detected running Magpie with verified configuration identity. Harbor keeps its Herdr configuration and state separate from your existing workspaces.

Install into an empty dedicated directory with `sh install.sh install --prefix /absolute/path/agent-harbor`. Run `/absolute/path/agent-harbor/agent-harbor` or add that directory to PATH. The installer refuses a populated prefix and does not change services or configuration. Uninstall with `sh /absolute/path/agent-harbor/install.sh uninstall --prefix /absolute/path/agent-harbor`; licenses and any files you added remain. Session and connection state are retained.

Press `Ctrl+B a` for Harbor sessions and `Ctrl+B m` for Magpie management in the current pane's context. Both shortcuts appear in `Ctrl+B ?`. Inside Harbor, `n` creates a session, `/` filters, Enter enters or reviews recovery, `i` inspects connection and conversation evidence, `s` stops, `e` renames, and `x` removes a Harbor record while keeping Codex history. `?` shows the current screen's keys. The single-page creation form shows the directory, Codex CLI, connection, model or routing group, and name. The Project field is initially focused. Tab or arrows move between fields; Enter opens a field, Enter inside accepts only that field, and Esc cancels the local edit. The directory picker and Magpie catalog support inline search. `Ctrl+S` creates the session; first-use Magpie acknowledgement remains explicit.
If recovery hooks need a decision, Harbor offers Prepare, Skip and Cancel before
creating a record or terminal. Cancel is the initial Enter target and returns to
the draft. Codex still asks for hook trust. Actions appear as fixed footer shortcuts;
Settings uses `Ctrl+S` to save and `Ctrl+R` to restore its draft defaults. Lists support click selection, double-click activation and scoped wheel scrolling.

Local uses your own Codex settings and login. Magpie sessions pin an instance and selected model or routing group. A catalog ID is not evidence that the provider or group definition has stayed unchanged. Details distinguish the selection from Magpie's observed main and auxiliary routes; use Magpie Usage / Requests for audit. Magpie may send auxiliary requests containing parts of the conversation to other models or providers. Harbor remembers acknowledgement per instance and retains a brief reminder.

In a new joined Magpie-backed Codex session, `/model` combines official models with the instance's models and routing groups. Codex owns the current model and reasoning selection; recovery does not reapply Harbor's initial selection. A saved session-only `s` choice was preserved in a real-client recovery test. The initial model shown in Harbor is not a claim about the current selection. Official catalog entries may include cached models that are unavailable to the present account.

New Harbor-managed Magpie instances enable caller-only mode. It forwards official requests with the initiating Codex login, without selecting a Magpie account or switching accounts on errors. Third-party providers use their own configured credentials. A group containing a stored Magpie Codex account cannot currently use that member in caller-only mode. Existing managed or external gateways retain their current settings: a joined session requires a gateway that reports caller-only support. Existing legacy sessions keep their original connection and profile behavior; they are not silently migrated.

### Profiles

Press `p` in the session list or open Profiles to create, rename or select a
Profile. New Sessions capture the displayed Profile. Selecting another one does
not move existing Sessions, change their login or restart them. Codex Profiles
keep separate personal settings, credentials, histories, SQLite and runtime roots;
project files remain shared. Use separate worktrees for separate code changes.

A fresh install gets isolated Default. An upgrade preserves the existing client
environment, labeled as shared with clients outside Harbor. An older Session
without a binding must be explicitly reviewed against its original environment
before another launch. In Profiles, select the existing environment and choose
“Bind reviewed original environment” for the selected stopped Session. Do not
choose an isolated Profile to move an old Conversation.

CLI equivalents:

```
agent-harbor profiles list
agent-harbor profiles new Work
agent-harbor profiles rename PROFILE_ID NAME
agent-harbor profiles select PROFILE_ID
agent-harbor new --profile PROFILE_ID --dir /path/to/project --connection local
agent-harbor profiles existing --home /original/codex --sqlite /original/sqlite NAME
agent-harbor profiles review SESSION_ID PROFILE_ID --confirm
agent-harbor profiles default PROFILE_ID INSTANCE_ID
```

Use `shared` as the default instance ID to retain the workspace's shared default.
This never rewrites an existing Session's instance. Provider settings and request
logs of a shared Magpie instance remain shared across its Profiles. Isolated
sessions require the Profile discovery/write isolation candidate; an old or
unverified gateway is refused. Explicitly update your dedicated candidate rather
than replacing or stopping a user-managed service.

For Codex with a Magpie connection, New session → Options offers **Responses
format**. Automatic follows the route's advertised format. Responses forces
regular requests. The Lite choice stays visible with an explanation when the
selected route cannot use it.
The session keeps its choice on restart and recovery. The first supported
route is direct `aihub/gpt-6.2-sol`. The updated Magpie build handles Lite per
request with the existing aihub provider configuration.
See [candidate setup](../docs/magpie-caller-integration.md#responses-lite-candidate).

### Importing an Antigravity account

**Development candidate.** The CLI and terminal entry implement the basic
single-account import workflow. In Accounts, focus Antigravity and press
`I` for **Import JSON**. The terminal prompts for the account file and confirms
the shared login change. The one-file flow has been checked with fixtures and
in the isolated popup on macOS. Live import and renewal with a real account
still need verification. A file picker and a fuller account UI are future work.

Close clients using the shared Antigravity login, then use the popup or run
this on the same macOS or Linux host and system user where Harbor starts native
`agy`.

```sh
ah accounts import-agy --file /path/to/accounts.json --yes
```

The account file is a JSON array with `email` and `refresh_token` for each
account. Select one with `--email EMAIL` if the file has multiple entries.
Harbor reads the matching OAuth client from the installed `agy`. If that build
is not recognized, `--oauth-client FILE` can provide a matching local client
configuration. Linux requires `secret-tool` and an unlocked Secret Service
on a local Unix D-Bus session. macOS may show a Keychain prompt for approval.

The command replaces the shared login after verifying the selected email with
Google. Open a new **Antigravity CLI · Native** session and check the signed-in
account. Success reports that the credentials were written. Model access is
verified in the client. `--json` prints the email and credential-write state.

### Codex accounts

The Accounts page (`a`) automatically refreshes Codex usage and reset-card
availability for the selected Profile. `p` chooses a Profile and `r` reruns the
lookup. Previously loaded quota stays visible until the refreshed values arrive.
For a confirmed expired active token, `r` lets official Codex renew the login.
An inactive account whose saved credential is rejected shows HTTP 401 in its
row. Highlight it and use `s` to select it so Codex can try renewal. If renewal
fails, Accounts shows the selected login and offers reauthorization.
Enter on a saved account opens Details. A ticket marks available
reset cards. In Details, `u` opens a confirmation and `y` redeems one card
for that login. Harbor selects the available card with the earliest expiry and refreshes usage after the result.

`n` adds and selects a login through official Codex. Highlight a saved account
and press `s` to use it. Select **Not signed in** and press Enter, or press
`o`, to review **Log out locally**. The review shows the Profile and its
current workspace. Confirm with `y` or click **Log out locally**. Harbor
saves the current credential in the Profile account pool, clears the file
backend's `auth.json`, and checks Codex reports **Not signed in**. All
saved logins stay available and no OAuth token is revoked. Keychain and
other unverified backends return an error. The check mark shows the Profile's stored
login. Accounts waits for affected Codex windows to finish their turns before
changing it. Esc cancels the activity recheck or lock wait before the write begins. If Herdr cannot verify a window's activity,
Accounts names that window and leaves the login unchanged. Existing environments
may also affect external clients sharing that home.

**Codex 0.174.0 / 0.175.0 display caveat:** After a confirmed account switch,
the current window's `/status` → **Session** can still show the **previous
email**, even when its plan, quotas and next request use the new login. A
`switched` result verifies the window's attached App Server, not the text in
the open TUI. To refresh the displayed email on those versions, finish any
turn, save any unsent draft, then close and reopen the **same conversation**.
You do not need to log in again or choose a different workspace.

Press `x` on a saved Codex login or in Details to review **Remove saved
login**. Inactive logins can be removed even when their quota lookup shows
HTTP 401. To remove the current login, first log out locally or switch.
Confirm with `y` or click **Remove saved login**. Enter or Esc cancels
either confirmation. The CLI accepts one complete key from
`ah accounts list --json`, with an explicit Profile or session scope.

```sh
ah accounts remove --profile PROFILE_ID ACCOUNT_KEY --yes --json
```

Harbor checks the file backend offline, confirms the target is inactive,
writes and rereads the roster, then unlinks the exact snapshot and matching
credential backups. List and removal launch no Codex process. Use `--usage`
to request quotas over HTTPS without refreshing credentials. Missing backend
configuration uses the Codex file default. Other configured backends are refused.

Removal JSON includes `removed`, `account_key`, the Profile and any confirmed
login state. `in_registry` and `snapshot_present` are true, false, or null
when readback could not determine the state. `new_active_account_key` reports
the disk marker and `registry_active_verified` reports whether the marker was
verified. A partial failure exits nonzero with `error_code: state_uncertain`
and the underlying error.

Profile runtime and account integration are implemented together. The maintainer
reported macOS manual acceptance on 2026-11-16; the [acceptance record](../docs/issues-19-20-acceptance.md)
distinguishes that trial from the remaining detailed real-account, remote and
native-platform validation matrix. Unbound records cannot mutate an ambient login.

Existing saved logins remain in `$CODEX_HOME/accounts/`. Harbor reads schema 4
and normalizes schema 3 on write. Unsupported or corrupt rosters produce an
error. Uninstall preserves account and conversation data in the client homes.

### Switching an open Codex window

New Native and signed-in Magpie Codex sessions automatically use a private
official App Server. No configuration or version allowlist is required.
Independent Magpie API sessions keep their provider and do not participate.
If the server does not start, Codex still opens with its original settings.
An [experimental Linux pooling mode](../docs/codex-daemon-pool.md) is opt-in and has stricter admission, failure and recovery rules.

Wait for the Accounts result before sending another prompt. It shows the saved
Profile login and whether each affected window confirmed the switch. An idle
older window does not prevent saving, but it may keep using the old login.
For a window whose switch was not confirmed, reopen the same Conversation
explicitly to use the stored login. Harbor never restarts a window for you.
Local sign-out marks the Profile as **Not signed in** after verification.
An open window reports **Live sign-out was not verified**. Reopen the same
Conversation explicitly to use the stored state.
The refresh relies on an undocumented effect of `app/list`; Harbor checks the
resulting identity instead of assuming all Codex versions reload it.

For native Codex, Harbor shows the model and provider set in Codex's home configuration when creating or reviewing a session, and flags a configured OpenAI base URL override without displaying it. Project settings and profiles may override home defaults. The original route or login may have changed since the conversation started; check both before resuming. If that configuration already points to Magpie, Harbor does not silently change it. Review and restore the intended client settings explicitly.

In isolated tests with Codex 0.167.0, changing the provider ID made it refuse to resume the original conversation. Keeping that ID but changing its endpoint sent the conversation context to the new endpoint. A provider name alone does not establish the original destination.

The Magpie screen binds external instances, chooses the default for new sessions, starts or stops Harbor's managed instance, and opens provider management for the verified configuration. External instances remain user-managed. Closing management leaves the existing gateway process running; if another TUI originally owns that gateway, closing that original TUI stops it. Harbor's managed gateway keeps running until explicitly stopped.

The managed Magpie UI uses Harbor's separate client configuration paths. An external Magpie UI uses that instance's environment; its agent-model controls can change the client settings in that environment, including settings used by native sessions.

Open **Connections → Models** (`o`) on a verified Magpie instance to browse API
models and routing groups, then press `Enter` (**Race (Web)**) — or run
`ah race` directly — to launch Harbor's local loopback **Model Race Web**
workbench in your browser (use `ah race status` / `ah race stop` to inspect or
stop the background server; it also exits automatically after idle inactivity).
Each slot independently picks a model or routing group, reasoning effort,
optional `max_output_tokens`, and test mode (**Candy**, **Pelican SVG**,
**Fingerprint**, or **Custom prompt**), so you can run a single route against
multiple tests or race multiple routes on the same prompt. Standalone SVG
outputs preview inline in image mode right inside each card. Requests use the
selected gateway's regular Responses API. Races keep a local history of at most
five completed batches per instance, expiring after 24 hours.

Fingerprint mode uses the built-in [lmfpd](https://lm.ikale.io/) SDK to generate
three probes shared across Fingerprint slots and score replies locally. The first
run downloads reference data to `lmfpd/data.bin` under the Harbor bridge state
directory. For an offline copy, set `AGENT_HARBOR_LMFPD_DATA_DIR` before starting
Race Web to a directory containing `unified_bank.json` and `shared_detector.bin`.
Candy, Pelican SVG, and Custom prompts can run while the reference data loads.

Magpie Library can share skills and MCP servers with a specific project: open the managed Magpie web page with `Ctrl+B m`, then `w`, and use Library's Projects section to add the project and select the items and Codex target. Review the resulting project files: Magpie may place skills in `.agents/skills`, configure MCP in `.codex/config.toml`, and update `.gitignore`. The managed instance's global Codex target uses its isolated home, so assigning a global skill there does not automatically put it in your normal Codex home. Codex plugins remain managed by Codex; assigning a Library item does not install a Codex plugin.

Manage conversation history with the client’s own tools. Harbor no longer deletes client history. `x` removes only the Harbor record and preserves the conversation; running or starting records must be stopped first.

`./agent-harbor stop` stops the managed Herdr workspace and its panes. It does not stop Magpie. Use the Magpie screen or `magpie stop` for Harbor's owned gateway. State lives under `$XDG_STATE_HOME/agent-harbor-bridge`, falling back to `$HOME/.local/state/agent-harbor-bridge`.

Optional PATH entry: append `--link` to the install command to create `~/.local/bin/agent-harbor`. An existing entry is never overwritten. Uninstall removes that link only while it still points at this installation. Add `~/.local/bin` to PATH yourself if needed.

For first use, run `agent-harbor`; dependency checks open the workspace directly when ready. Native and official npm Codex installations are supported. Choose native configuration or Magpie per Session. When needed, use Connections to start a managed Magpie or bind a verified external gateway. Managed Magpie has its own home, configuration, Codex home and ports; it does not import subscription accounts from your native CLI. Set up providers in `Ctrl+B m`. To stop its background gateway explicitly, run `agent-harbor magpie stop`. Uninstall does not stop services: stop sessions and owned services first.

- Directory missing or moved: restore the original directory and resolved path.
- Gateway offline: start the owned gateway explicitly, or ask the external instance's owner to restore it.
- Instance changed or unknown: inspect its configuration identity before recording an explicit override; an address alone is insufficient.
- Model missing: restore the original model/group in the recorded Magpie instance. Harbor will not choose a substitute.
- Identity missing or ambiguous: inspect the complete Herdr reference and explicitly reassociate legacy records; then approve query recovery.
- Conversation open elsewhere: stop its other writer before resuming.
- Start failed: inspect the reported dependency or launch error, fix it, then retry.

Use `agent-harbor sessions --json`, `agent-harbor show SESSION_ID` and `agent-harbor magpie status --json` for diagnostics. Do not share conversation files or credentials. A routing group's unchanged ID does not prove unchanged membership: review it in Magpie before confirming resume. Optional migration from existing Magpie configuration is not offered because backup/restore has not been verified.

The repository's disposable manual environment can be started with:

```sh
python3 bridge/tests/manual_acceptance.py start \
  --binary /path/to/unpacked/agent-harbor --herdr /path/to/unpacked/herdr \
  --magpie /path/to/unpacked/magpie --codex /path/to/native/codex
```

Use the native Codex executable, not `codex.js`. The fixture copies it, disables update checks, uses simulated providers A/B/C and prints its own open/restart/stop commands. Keep its diagnostics directory when reporting a failure. This developer fixture is run from the repository, not included in the end-user archive.

Press `,` inside Harbor, use the default `Ctrl+B ,` in the workspace,
or run `agent-harbor settings`. Open a row in Workspace shortcuts to edit,
add or remove bindings for the Herdr prefix, Harbor, Magpie, Settings or New
session. For example, keep `prefix+a` and add `ctrl+g` to open Harbor both ways.
Assign `ctrl+n` to open the New session form directly. Direct bindings take
priority over the focused terminal. Changes apply to the owned workspace when
you save with `Ctrl+S`. `Ctrl+R` restores defaults in the draft. Use the current
prefix followed by `s` to open Herdr's native settings.
If interrupted while saving, close clients and explicitly stop the owned
workspace, then run `agent-harbor settings-recover` before reopening.


Herdr MCP clients must explicitly discover and select a target. Use Harbor's recorded pane and tab identifiers to match the managed workspace. MCP relay/read calls target the selected pane; agents do not communicate automatically. Configure MCP against Harbor's isolated Herdr wrapper, rather than another running Herdr instance.

Herdr automatic agent restoration is disabled. Resume explicitly through Harbor with the matching candidate query to preserve the recorded conversation and connection. When a complete saved reference has no conflicting evidence but its latest observation is missing, `v` lets you review that reference and connection in the session list; saving the review never starts a conversation. Conflicting or incomplete identities still require independent inspection and explicit reassociation. Resume shows the unverified login/writer state and requires an explicit
confirmation; Details retains the complete evidence. A complete non-conflicting
saved reference can be reviewed and resumed in one action. A failed gateway open
retains the decision and Resume focus for a same-page retry. After a Herdr restart, previous tabs can be plain shells: `c` inspects a recorded previous pane and offers to close it only after checking its tab, title and foreground shell. It refuses other foreground work.

For terminals without Harbor's Unicode glyphs, set `AGENT_HARBOR_ASCII=1` before
starting the managed workspace. `NO_COLOR` disables color and `TERM=dumb` selects
both fallbacks. The display changes do not rewrite stored names or paths.
