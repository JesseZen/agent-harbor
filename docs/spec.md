# Product outline

Agent Harbor helps a user create, inspect, resume and manage AI CLI sessions inside an owned Herdr workspace. Herdr manages terminal and client capabilities; Magpie provides optional provider and routing configuration.

A session records a stable Profile binding, project, client, conversation reference and connection intent. A native connection uses the client's own settings and login. A Magpie connection names a verified instance and a model or routing group. Different sessions can use different connections. Auxiliary Magpie requests may route portions of a conversation to other providers and must be explained to users.

On restart or recovery Harbor must preserve the intended conversation and connection. If either cannot be established, show the uncertainty and require explicit review; never silently substitute a client, account, route or conversation. External Herdr agents may be listed and focused without claiming ownership or inferring their connection.

If a verified owned foreground run switches to another valid main Conversation
inside Codex (through `/resume`, `/agents` or `/new`) and reports it through the
official Herdr hook, Harbor updates that Session's current recovery target to
the newly reported Conversation and records the transition in Details history,
preserving the Session's Profile, project, connection and options. Automatic
titles follow the latest Conversation unless the Session was manually renamed.
If another currently active Harbor Session already owns that Conversation, or if
the run association is lost, the baseline is unverified, or an older record
already carries an unresolved conflict, Harbor keeps the saved target unchanged
and requires explicit review. Unverified or ambiguous runs remain separate from
saved records.

The popup and CLI submit a reassociation decision through the Workspace
service. It rechecks the stopped Session and any competing Conversation
claims, then commits the reviewed record, original evidence and operation
result together. Repeating the same operation ID reads the recorded decision.
A manually reviewed reference retains its manual provenance.

Managed pane starts and resumes have a Workspace operation ID. The service
records the reviewed Session and Herdr socket before requesting a pane. The
pane's runner commits its startup receipt with the new run. On restart the
service can finish from that receipt. An unconfirmed pane request requires
review before another launch. `ah workspace launch-status [OPERATION_ID]`
reads the operation locally or via `--machine`. Startup and a verified client
Conversation report remain separate milestones.

When a launch uses the caller's terminal, the workspace service reserves it
for that runner. The client receives the caller's terminal after Harbor
commits the process group and launch receipt together. If the caller exits
before committing, the waiting process exits without executing the client.
`ah workspace launch-status` returns the saved run for an attached launch.

Use [unmodified agent clients and their companion services](herdr-integration.md#stock-agent-client-boundary)
through documented commands, protocols and hooks. If the official integration
does not establish the current conversation, mark it **unverified**; a saved
reference and manual review are not upstream proof. Present unsupported
operations clearly. Keep credentials and conversations out of logs and fixtures.

Before a managed Codex launch, Harbor checks Herdr's identity integration in the
Session's bound Profile environment. An isolated Profile prepares the official
integration automatically unless hooks were explicitly disabled. Existing
environments and explicitly disabled hooks require a choice to prepare recovery,
continue without automatic recovery, or cancel. In Harbor's creation flow this
choice happens in the popup before publishing a Session record or opening its
terminal; cancelling preserves the draft. A first-launch skip remains an explicit
choice in the bound Profile and never supplies Conversation identity.
Codex owns hook trust; Harbor
never approves it on the user's behalf. Installation alone is not Conversation
identity: only an observed reference can make recovery ready. Records without a
captured reference stop before recovery confirmation and require explicit
association with the original Conversation. Normal identity observations do not
produce warning banners; blocking summaries stay brief and details retain evidence.

Resizing the New session popup keeps the active drawer and its search open.
Esc steps back through the search and drawer. Leaving the form with edits
through Esc or Back requires confirmation to discard the draft.

Claude Code supports Native and Magpie connections. A Claude-only installation
can open Harbor. In New session, choose an isolated Profile or a registered existing
Claude environment. When several Profiles are available, use the Profile
stepper or the drawer in the wide layout. On the CLI, use
`ah new --client claude --profile <ID>` to select either kind. An isolated
Profile keeps its own configuration, history, and login. Submitting a Claude
session with a legacy Codex-only isolated Profile initializes its empty Claude
directories. An existing environment binds the canonical `CLAUDE_CONFIG_DIR`
(or `$HOME/.claude`) and uses Claude's shared settings and login. Harbor
validates configuration and project directory identities before launch and
recovery. Existing Claude records with an unbound or borrowed Profile remain
inspectable and require an explicit claim of their original configuration
directory.

Native uses Claude settings and subscription login. Magpie uses a registered
gateway that advertises Antigravity isolation and disabled account discovery.
New session shows Instance and a filtered catalog of deterministic
`<provider>/<model>` API models when Magpie is selected. The model picker
discloses auxiliary routing before the first acknowledgment for an instance.
The CLI exposes the same catalog through `ah models --client claude --json`.
Harbor writes private per-session settings for `claude --settings` on launch
and recovery. Subscription login belongs to Native.

Before launching a new Claude session, Harbor checks Herdr's `SessionStart`
hook, the bound settings, and Python 3. Eligible isolated Profiles prepare
the hook automatically. For shared settings or hooks that need a choice,
Prepare installs the hook with Herdr, Skip starts without automatic identity
capture, and Cancel keeps the draft. Harbor accepts the main conversation UUID
only from a fresh `herdr:claude` report after folder trust.

Accounts inspects the active Profile's existing Claude binding or the first
registered Claude binding and displays the official login status when
available. Refresh repeats the read-only check. Run `/login` or
`claude auth login` in a Claude session bound to the displayed Profile.
Codex account operations require a Codex Profile. **Extensions → 4 Plugins**
accepts a Claude binding. Other extension categories still use Shared when
opening from Claude. In Plugins, choose a registered Profile with `e`; the
scope is that Profile’s user settings, never the current project.

Harbor checks the exact `claude --resume <UUID>` command from Herdr, the bound
directories, hooks, local transcript and available Claude writer evidence.
Harbor identifies changed connection settings for explicit review. The saved
UUID and original Profile survive a wrong first report or a recovery with no
fresh report. The recovery review identifies isolated Profile login and
external writers as unverified. After the original UUID is confirmed in the
current run, a verified `/resume` or `/clear` can update the target and append
its transition to Details. See the
[Claude Code specification](claude-code-spec.md) and the
[acceptance fixtures](../bridge/tests/README.md#claude-code-stage-1).

When the reviewed restore maps a Claude project's directory, Harbor verifies
the original transcript in the restored Profile. It records the directory
mapping for that Conversation UUID. Claude resumes the same transcript from
the new project directory, keeping the history entries that refer to the
previous directory. A missing or mismatched transcript requires review.

Claude Magpie recovery also verifies the recorded gateway identity, isolation
and saved model. The review shows the instance, model, Profile config directory
and exact recovery UUID. A blocked review offers Recheck after the gateway has
been repaired. For Profile-bound Claude Magpie sessions, change the model with
`O` in Sessions or `o` in Details. `ah edit --model <PROVIDER/MODEL>` edits the same
saved model on the recorded instance. For an idle or done session,
`ah edit --model <PROVIDER/MODEL> --restart --yes` applies the model and resumes
the captured UUID. The popup additionally offers explicit interruption
confirmation for Working sessions.

Sessions uses Enter to focus a verified live terminal or review recovery after
the run ends. When the Sessions popup opens from a Herdr pane that matches a
currently observed session, the list initially selects that session and scrolls
it into view, including sessions hidden by folding. Without a match it selects
the first row. Refreshes keep the user's selection while it is listed. The
recovery path checks the previous pane and can proceed with its verified idle
shell still open. A complete saved reference and connection
need one confirmation. A conversation conflict with two complete references
requires an explicit choice between the originally saved and last reported
conversations. Details shows the complete references and their evidence. If
Harbor cannot verify the runtime or target, it explains the blocker and offers
a recheck. A failed launch keeps the selected target for retry. Changes to the
reviewed record, runtime or connection require fresh confirmation. Esc returns
to the selected session without applying an unconfirmed choice.

Sessions also supports Pin/Unpin (`P`), Archive/Unarchive (`A`, `g` Archived view, `u` Unarchive), Remove record (`x`) and per-group folding. Pinned Harbor sessions persist and display `📌` at the top of their own group (`Active` or `Stopped`, following status transitions without a global Pinned group or duplicates; External agents cannot be pinned); normal search/filtering still applies. Archiving re-verifies live state at execution time and accepts only never-started or confirmed-exited Harbor sessions (`Idle`, `Done`, and temporarily unobserved sessions are refused). Archived sessions move to a separate Archived view without stopping processes, invoking client archive, or modifying Conversation, Profile, connection, or Pin; starting or resuming requires explicit Unarchive first.

`x` opens a confirmation for the selected Harbor record. A running session offers `Stop and remove` and shows its activity, with an interruption warning for `Working`. Enter or a click on the footer action authorizes stopping the verified process, closing its pane and removing its record after exit. Once confirmed, removal continues even if the target pane exits with the popup. When initiated from a different pane, success keeps the popup open, returns to the Sessions list focusing a neighbor row, and reports the removal; when initiated from the target pane itself, closing that host pane closes its attached popup while completing removal. Stop errors, unconfirmed exit, a replacement run or other foreground work in the pane block removal. Stopped and Archived sessions use `Remove record` with the existing running-process protection. Both actions preserve saved client history and project files.

When a user actively stops a managed session (`Stop process` / `stop-session`, after stop authorization checks and with ownership re-verified before sending `SIGTERM`) or stops the managed Herdr workspace (`ah stop`, under a shared total time budget), Harbor attempts one visible-screen capture via `pane.read` and stores a sanitized copy per managed session in the workspace server's private Harbor state directory (`stopped-previews/<session_id>.json`, mode `0600`, attributed to the session, run token, socket, pane, tab, terminal, client and Profile). Blank, oversized, unverified, timed-out or unwritable captures never block stopping or alter stop/recovery authorization; live popup upgrades do not capture; External agents are never saved; snapshot text stays out of `sessions.json`, logs and exports. On wide Sessions layouts, selecting a matching stopped session renders that snapshot in the preview pane with a subtle `Last screen · HH:MM` divider label (with date across days) without background polling, falling back to `Terminal stopped` when no matching snapshot exists; narrow layouts perform no preview reads. Record deletion stages and commits snapshot removal together with `sessions.json` so partial failures preserve consistency, and starting a new run clears the prior snapshot and rejects stale run tokens.

The workspace service persists an approved stop before sending the signal.
It can continue waiting for the original run's exit after restart. If it
cannot confirm whether dispatch took place, it checks the saved exit evidence
and reports uncertainty while the run remains active. It sends at most one
signal for each stop operation. `ah workspace stop-status [OPERATION_ID]`
returns the saved state, including after the popup or SSH connection closes.

Within `Active` (observed ordinary `Idle`/`Done`) and `Stopped` (ordinary confirmed-exited or never-started), unpinned non-attention records fold past 5 visible items behind `▸ Show N more` (`Enter` expands in place to `▾ Show less`; `z` collapses from deep inside an expanded group and returns focus to the action row). Pinned, attention-needing, and currently selected records are never auto-folded; External and Archived do not fold; search matches across folded records and refreshes preserve expansion and selection.

Pin, unpin, archive and unarchive in a SQLite workspace are submitted to the
workspace service. The Session edit and its operation receipt commit together.
A retry with the same operation ID returns the existing success, even after
a service restart. Reusing that ID for a different edit is rejected. Archive
still checks the latest Herdr state and the reviewed Session before committing.

Sessions lists and details, `ah sessions`, and `ah show` query the workspace
service on its private socket. The same commands run against the selected
workspace over SSH. The service validates the requested Herdr socket against
the workspace and reads current observations. Terminal and recovery actions
recheck their targets at execution time.

Sessions search matches session metadata and attributable Conversation content, including in Archived. The popup search field accepts up to 256 characters. The list appears before content indexing starts. One background reader warms an in-memory snapshot and refreshes changed sources after the two-second list poll and manual `r` refresh. A query with zero results shows a loading hint while the first content snapshot is pending. Results stay in their existing groups and rank metadata matches before content matches. Tree search shows the ancestors of matching children. Clearing a metadata search keeps the selected child. Clearing a content search restores the original folds and selects the visible ancestor if its child is hidden. If a refresh removes the selected match, actions require an explicit selection.

A direct content match adds ` · content` after the name when it fits, reserving space for status. Selecting such a match shows one sanitized, highlighted excerpt above the terminal divider in the split pane, or in the existing bottom notice line in single-column layout when there is no higher-priority notice. Mixed queries anchor the excerpt on a term that needed Conversation content. `ah sessions --query TEXT` uses the same metadata and content matcher after other list filters, with `--all` to include Archived. The CLI outputs session records. Excerpts stay in memory for the TUI.

The latest primary conversation selected through Codex `/resume` can be a
recovery target when the client and Herdr support immediate selection reports.
Harbor accepts a report from the verified foreground run, persists the selected
reference and preserves the prior evidence, Profile, project and connection.
That capability requires a real candidate test where the user switches and
exits without sending another turn or opening the Harbor popup. With older
clients or without the integration, Harbor identifies the saved reference as
the saved conversation.

An explicit Session name takes precedence over automatic titles. New Codex
Sessions created with an empty name initially show the project and connection,
then follow verified Codex title changes in Harbor and Herdr's tab/pane display
labels for the lifetime of that Harbor Session. Harbor prefers a reported
Conversation's title-index entry when it matches the terminal title. If another
unique title in the verified Profile index matches, Harbor verifies the owned
foreground run before updating only the display. Without a hook report, title
matching also requires a verified owned foreground run. Display naming never
supplies Conversation/recovery identity.
Later manual renaming remains available and disables automatic synchronization.
The popup and `ah rename` save the reviewed name and any pending Herdr label
updates through the workspace service. A label failure reports that the name
was saved and the labels are pending. The service retries while the same
verified terminal still owns the Session and checks pending updates on restart.
Older records retain their names. Other clients keep the project/connection
fallback until their title capability is verified. Display naming never changes
Conversation identity or recovery target. See [Herdr integration](herdr-integration.md).

Settings configures Herdr workspace shortcuts and houses Profiles and CLI clients
under Environment & Profiles (Profiles also remains directly reachable via `p`).
Wide viewports split Settings into a clickable left section sidebar and a right
option list where active-section items are bright, inactive sections are dimmed,
modified unsaved options highlight in yellow, the bottom gray line describes the
focused option, and attempting to leave with unsaved edits surfaces a red
`Unsaved changes` banner above that description; narrow viewports hide the left
sidebar. CLI clients (`agent-harbor cli`) discovers installed AI CLI tools
via a generic filesystem auto-inference engine (built-in specs, Herdr
`integration.list`, and custom entries) plus a thin Codex adapter for native
capability probing and managed offline tarballs, asynchronously checks upstream
latest versions with local TTL caching without silent auto-updates, runs
explicit confirmed updates in a non-focused background Herdr tab with live
progress/log streaming (`Esc` keeps running, auto-closes on success, stays open
on failure) without restarting running sessions, and allows per-CLI custom
executable path overrides as an escape hatch for manual pinning or rollback.
See [Workspace shortcuts](workspace-shortcuts.md),
[CLI Client Manager](cli-client-manager-spec.md), and
[Snapshots & backup](backup-snapshot-spec.md).

Settings → Environment & Profiles → Snapshots & backup (`ah backup` and `ah restore`)
provides encrypted block-level incremental snapshots via `restic` (supporting local
or removable SSD paths, SFTP/S3, `rclone:` cloud drives, and transports via
`oci://...` or `plugin:<name>://...`), optional scheduled
background snapshots (`_backup-daemon`) plus bounded `stop` and script-install
`pre-update` safety snapshots, same-host Time Machine rollback (with automatic
`pre-rollback` safety snapshots and local credential preservation), and explicit
cross-host restore/rebinding onto fresh or `remote prepare`d workspaces (refreshing
`WorkspaceID`, directory/inode identities, `ClaudeEnvironment`/`AGYEnvironment`,
Codex SQLite `rollout_path` prefixes, and isolated Herdr hooks while leaving write
authorization suspended until confirmation in the restore receipt, Settings or
`ah backup now --allow-new-writer`). See the
[Transport Plugin spec](backup-transport-plugin-spec.md).

`ah backup init --isolated-s3` creates a native restic repository scoped to the
current workspace instance. Harbor publishes a completed checkpoint by creating
a conditional S3 completion record after verifying the uploaded manifest.
The first-run snapshot picker and `ah backup snapshots --workspace-history` list
published checkpoints across instances under the same logical workspace and
identify each source repository. A cross-host restore keeps the
source checkpoint as its parent and saves a separate repository for the new
instance. The receipt confirms workspace restore before offering a first backup
to that repository. Its schedule remains Manual until explicitly changed.

`ah backup now` and Settings submit durable manual backups for isolated S3
repositories. Use `--operation-id ID` to supply a stable ID and add `--detach`
to return its task immediately. The workspace
service binds the ID to the original request and repository, and records the
verified upload before publishing it. Reusing the ID with the same request
returns the existing task. If the service restarts after recording the upload,
it verifies or publishes that same snapshot. Settings and the restore receipt
can reopen the existing task. The restored workspace can open while its first
S3 backup is running. Tasks that relied on S3 environment
credentials wait for those credentials to be supplied again after a service
restart. `ah workspace backup-status [ID]` reads the task locally or via
`ah --machine`.

On an isolated S3 repository, the workspace service also runs the schedule.
It records each due operation with the next due time in one transaction.
After service restart it resumes pending work and queues at most one overdue
operation. Scheduled tasks using temporary S3 environment credentials wait
for `ah backup daemon start` to supply them again. `ah backup daemon stop`
stops scheduling and cancels in-progress uploads while retaining the saved
interval. A verified upload that already reached its durable publication
point can still finish publishing the same snapshot. Manual jobs continue
independently.

Stop and pre-update hooks also use the durable workspace queue for isolated
S3. A stop hook skips when the backup executor is busy and carries its
original 30-second deadline across a service restart. An upload that
already reached the publication point can reconcile its receipt after
that deadline. An update with a required pre-update backup waits for its
own published checkpoint before starting the installer. The task stays
bound to the repository selected when the update began.

First-run restore records the operation and selected workspace state in the same
local SQLite transaction. Resubmitting the same operation ID and restore options
returns the existing task. A different request with an already-used ID is
rejected. The recovery journal determines whether an interrupted filesystem
switch must be rolled back or published. The committed receipt and restored
workspace state become visible in one transaction. First-run restore submissions
and status use a workspace-owned Unix socket. Use
`ah workspace restore-status [OPERATION_ID]` to read task status locally or
with `--machine`. Without an ID, the command returns the latest restore
operation across first-run restore, rollback and replacement. With an ID, it
returns that operation even if a newer one exists. A confirmed `ah restore` from an isolated S3 repository
into a fresh workspace submits to the same service. Use `--operation-id ID`
to rejoin the original CLI restore. Harbor records the full snapshot ID and
target workspace ID before starting the worker, even when the caller used
`latest` or the target workspace has just been created. If a worker exits
before committing, Harbor reconciles the filesystem journal and can retry the
same task once. If the restarted service needs temporary credentials, reopen
the task and provide them to continue restoring the reviewed checkpoint.
Repository passwords and caller S3 environment credentials are held in
memory and passed to the worker on stdin.

Same-host rollback saves the affected project files and records which workspace
files are live before changing either. If interrupted before commit, opening
the workspace or restarting its service restores those files and the previous
Session selection. If interrupted after commit, recovery keeps the restored
workspace and finishes cleaning up the staging files. A staging cleanup error
after completing the state switch is a warning when opening the workspace.
With isolated S3, a confirmed same-host rollback from the CLI or Settings runs
as a workspace restore operation. The same operation ID rejoins the reviewed
snapshot, target workspace and project decisions. Its journal retains the
completed result until the service saves the receipt to SQLite. Restarting
the service and resupplying temporary credentials can resume an interrupted
rollback after its previous state has been recovered. Settings exposes the
rollback through `u Rollback status` after reopening the backup page. The task
continues while the page is closed. The status page shows progress or the saved
receipt and prompts for a masked repository password if the task requires it.

Replacing the current workspace and restoring a replacement archive also
use the workspace restore service. The task is bound to the reviewed
repository, workspace, snapshot, project destinations and sessions to stop.
Replacement checks that it can read each Session record version before
stopping the reviewed Sessions.
The current WorkspaceID is preserved and scheduled writes are suspended.
The prior state becomes a local archive, and the service retains its
journal until the receipt is saved in SQLite. Use
`ah workspace restore-status OPERATION_ID` to read either task and
`ah backup replace-rollback --job-id JOB_ID --operation-id ID --yes`
to submit or rejoin restoration of a replacement archive.

New workspaces and cross-host restores store their live Session records in the
same SQLite database as the workspace operations. When restoring a SQLite
checkpoint, Harbor reads its Session rows, reapplies their bindings in memory
and stages them directly in a new set. The filesystem switch selects that set
with its Profile registry, so a failed switch can restore the previous selection without
replacing the operation history. A replacement rollback copies the archived
Session set before making it active again. New Session changes, including Pin
and Archive, commit together. Workspaces using the previous JSON store
continue to support running writers from earlier releases.

The New Session popup and `ah new` use the workspace service to create a
Session. The service commits the new record, project binding and creation
receipt in the same SQLite transaction before the caller launches the client.
Sessions in a registered project reuse its ID, including when they start in a
subdirectory. The filesystem root and directories overlapping Harbor's own
state are outside the project binding scope. If the response is interrupted,
retrying that operation returns the original receipt without creating a second
record. The same operation ID cannot submit a changed draft.

Live Session lookups use the Session ID index. The recent list sorts by last
recorded activity, falls back to creation time when activity is unknown, and
preserves saved order for equal timestamps. For managed Codex runs, Harbor
records the timestamp of a complete user-message event in the confirmed
conversation for the current run. Forked and child rollouts can contain
inherited events and are excluded from this activity observation. Changing
conversations records a transition in its own history. Explicit name, pin, archive and
client option changes record a separate metadata edit time. Repeating an
unchanged edit preserves that timestamp. Backup checkpoints export the selected
Session set, preserving its timestamps and excluding local workspace operations.

Checkpoint staging verifies that the Profile registry stays consistent from
Session capture through Profile data collection. A concurrent registry change
leaves the backup unpublished.

For Codex, Claude and explicitly included Antigravity Profiles, Harbor
compares native history files before and after capture. This covers Codex
rollouts and conversation databases, Claude transcripts and their history
index, and Antigravity conversation databases, artifacts and summary index.
The comparison detects changes to the SQLite write-ahead logs in these
captures. Harbor retries a changed Profile once. If it changes again, the
checkpoint stays unpublished. The checkpoint includes history the client has
already written to disk.

Checkpoints carry project IDs and their source directory bindings even when
project file backup is disabled. A Session keeps its assigned project ID when
another project is registered above or below its directory. A parent project's
file payload can cover both bindings. Restore applies the reviewed path mapping,
preserves nested bindings at the same relative paths, and publishes them with
the restored Session set. The next snapshot uses the same project ID at the new path.
Replacement rollback restores the archived project bindings with its Session
set.

### Codex status line

`Status line: Inherit` retains the Profile's native Codex footer or custom
provider. It can be saved without checking or configuring Harbor's provider.
`Status line: Harbor` (`--status-line harbor`) requires Codex CLI 0.174.0 or
later and `tui_extensions_statusline` on the workspace that owns the Profile.
Harbor reports version, feature, callback, isolated Profile stub and selected
App Server failures when validating or starting the session. A renderer below
0.174.0 or an invalid `resources/read` request receives an MCP error.

The footer follows the configured order of supported identity fields. Codex
wraps the `UiTree` between fields, clamps the title to one line and lays out
quota or balance as a group. The footer adds context, cache, billing and
`<N> TPS` once a positive increase in cumulative `output_tokens` is observed.
The rate divides the turn's output increase by sampled active time in
`working` or `thinking`, with a one-second minimum for turns that fit within a
poll. `waiting` pauses the turn's clock. Idle reads and the start of a new turn
retain the latest valid rate until more output arrives. The first valid sample
sets the baseline. A thread or model change, counter rollback, or unavailable
token totals clears the rate.
Rollout reads, account checks, Magpie requests and snapshot writes run in the
background. The MCP read formats in-memory data and a current unavailable
reading can appear as `—` or `Waiting for route`. When the account worker
detects an auth change, it clears the official quota until the running App
Server confirms the current account and matching quota.

Extensions (`🧩 Extensions`) manages cross-client assets across Shared (`~/.agents`), Codex Profiles, registered Claude Profiles (Plugins only), Antigravity (`agy`), and an optional project directory (`e` switches environment, `w` switches project scope). A five-category secondary bar (`1 Skills · 2 Hooks · 3 MCP Servers · 4 Plugins · 5 Instructions & Agents`, switched via `Tab`/`Shift+Tab` or `1`–`5`) lazily loads and caches each `(scope, category)` snapshot for 30 seconds (`r` refreshes), rendering a 48%/52% list-and-preview split at `>=90` columns and a single column with `Enter` Details below 90 columns.

`1 Skills` scans built-in `agent-harbor` (progressively split into `SKILL.md` + `references/*.md`, synced via `u` or `ah skill sync`), project `.agents/skills`, shared `~/.agents/skills`, `$CODEX_HOME/skills`, and `~/.gemini/config/skills`, merges Codex `skills/list` RPC in the background, toggles Codex `[[skills.config]]` per Profile, shares single-client skills to `~/.agents/skills`, searches `skills.sh` JSON (`d`), and performs pure-Go root-confined Git/tarball installs (`a`) and updates (`u`) without requiring Node. `2 Hooks` surfaces Harbor & Herdr system bridges (Herdr recovery hooks, StatusLine bridge, and Herdr native `[ui.toast]`/`[ui.sound]` stored via `shortcuts.json` for upgrade compatibility), inspects/toggles/dry-runs client `hooks.json` with 3 templates, and manages cross-client outer workspace event hooks (`workspace-hooks.json`, detached on `exited` and anti-spam filtered on `idle`/`blocked`). `3 MCP Servers` inspects Codex `config.toml` (filtering internal `agent_harbor_statusline`) and AGY `mcp_config.json` with redacted secrets, lossless toggles, live 6-second Stdio/Streamable HTTP `initialize`+`tools/list` probes (`t`), and secret-stripping cross-environment copies (`y`). `4 Plugins` lists installed plugins with right-pane bundle breakdowns (`Skills`/`Hooks`/`MCP`/`Rules`), supports AGY enable/disable, separates stdout/stderr for Codex `0.172+` (`Loaded`/`Partial` 401/`Empty`/`Error`) in `d` Discover, manages Marketplaces (`m`), and supports declarative cross-Profile Codex plugin sync (`y`). In a Claude Profile, it lists native enabled state and qualified IDs, supports Discover, registered marketplaces, explicit local marketplace registration, and user-scope install/enable/disable/uninstall (retaining plugin data). Built-in/managed plugins are read-only; project overlays, marketplace upgrades/removal, bundle inspection, and cross-Profile sync are not provided for Claude. CLI: `ah ext list plugins --env 'claude:<Profile ID or name>' --json`. `5 Instructions & Agents` lists shared project `AGENTS.md`, Codex Profile and project rules with same-directory override priority, and Antigravity personal and project rules. Project discovery follows the selected directory's ancestors through the Git root. Codex and Antigravity scopes also list custom agents in their native directories. Use `a` to create a rule or native agent template and `E` to open the selected file in `$VISUAL` or `$EDITOR` and refresh on exit. `ah ext list rules` reports paths, sources, and rule priority in text or JSON. Companion CLI commands `ah skill [sync]` and `ah ext status|list --json` expose redacted automation views. See [Extensions v2 spec](extensions-v2-spec.md).

For a Codex Profile, `3 MCP Servers → a Add` offers Browser via Chrome DevTools,
Computer Use via OpenAI, and Custom MCP. The confirmation shows the target
Profile. Browser defaults to an isolated headless Chrome. Existing Chrome
requires remote debugging and the browser's connection approval.
On macOS, Computer Use uses the installed ChatGPT helper and binds its Codex
environment to the selected Profile. Codex and macOS request permissions.
A duplicate selects the existing MCP server. The MCP probe reports the
connection and tool list, and `v Verify` records user confirmation of an actual
action from a Codex conversation in the selected Profile. Additions preserve
the current Conversation and connection.

New session → Options shows **Responses format** for Codex with a Magpie
connection, in the Execution group after Service tier. The new-session Options
summary includes the effective format. **Automatic** uses the declared format
and **Responses** uses the regular format. **Responses Lite** stays visible
with an explanation when it is unavailable.
The first supported route is the direct `aihub/gpt-6.2-sol` model.
Magpie preserves the Lite request for that route without a provider-wide
transport setting. Regular requests use the configured transport.
Harbor records the choice and the resolved Lite route with the session.
Recovery reuses them and stops if the Lite route is unavailable.
The model ID and Codex's `responses` wire API stay the same.
See [Magpie caller-only integration](magpie-caller-integration.md).

New session → Options sets Codex-only launch overrides: Sandbox, Approval,
Reasoning, Service tier, configured context window, automatic compaction token limit,
post-turn compaction percent, and additional writable directories. Unset means
inherit; `0` explicitly disables post-turn compaction only. Reasoning choices
come from the selected model, not from a shared list of levels. Service tier
offers Inherited, Fast (`fast`), Flex (`flex`) and Ultrafast (`ultrafast`) and
passes `-c service_tier="..."` to Codex for session launches and recoveries
(session Options only; not edited in Profiles → Codex defaults). In Codex, an
in-session `/fast` toggle applies to the active thread while writing the
Profile's `config.toml`, whereas the next Harbor recovery reapplies the saved
session override until changed in stopped-session Options. Whether a Magpie
route forwards `service_tier` remains gateway-dependent. Paths refer to
the server owning the session. `Never` does not remove sandbox restrictions.

Options groups its fields into Execution, Context and Advanced. Up/Down moves
between fields, and Left/Right changes the focused Execution or Context field
through its available choices. On a wide pane the left column shows the current
draft values and the right previews the focused field. Enter focuses the right
editor. Confirming or cancelling an edit returns to the original field. Narrow
or short panes open the same editor in a single column. Writable dirs can be
edited repeatedly before accepting the list with Done. Post-turn compact offers
Inherited, Off or a custom percentage. Field edits stay in the Options draft
until Ctrl+S applies the page.

Apply remembers options for the full Workspace/Profile/client environment
binding, shared by that binding's Native and Magpie drafts. Cancel discards
unapplied changes; applying and cancelling creation still remembers the choices.
Creating records a copy, so later defaults and recent choices do not change what
Harbor passes on recovery. Sessions → Details shows saved overrides separately
from the last verified Codex context window, when available. Both stopped and
running Profile-bound Codex and Antigravity sessions can open Options directly
from Sessions (`O`, also in `More…`) or from Details (`o`). A stopped session
edits options (and, for Magpie Codex sessions, switches model or Responses
format within the same recorded Magpie instance; for Antigravity, switches model
and launch options) for its next launch without changing the Conversation,
Profile, or connection. Editing a running session requires explicit confirmation
to stop the process, save the updated options, and resume the same unambiguous
Conversation via the workspace service (`Stop, apply & resume`), surfacing an amber
interruption warning when `Working` and refusing `Blocked`, conflicted, or
unverified sessions. The `ah edit` CLI provides the same stopped-session edit
and `--restart --yes` idle-session stop/apply/resume flow with `--json` output,
refusing `Working` and `Blocked` sessions non-interactively while keeping
Profile, connection mode, and Magpie instance boundaries fixed. Missing path or
model evidence is not silently replaced.

The server records the reviewed run, target options and launch request under
one operation ID. It commits the options and the next phase together after
the previous run's exit is confirmed. On restart it continues the saved phase
or reconciles the pane acknowledged by the new runner. An interrupted pane
request without confirmation reports the uncertainty and requires review
before another launch. `ah workspace stop-status [OPERATION_ID]` exposes the
operation progress and its saved result locally and through `--machine`.

The popup and `ah edit` save stopped-session options through the workspace
service. It validates the stopped run and commits the edit with its receipt.
When a Codex API-only model edit also updates a session-owned profile file, the
portable Session carries the pending update until the file is durable. A pending
update prevents recovery from reading the previous model. The service retries
after restart and reports a change to the file's model or reasoning effort
before applying an older edit. A fresh explicit model edit can supersede a
pending edit after such a conflict.
Harbor passes explicit Sandbox and Approval overrides to the private Codex App
Server and supplies them to its connected `--remote` TUI through a session-owned
Codex profile (`--profile agent-harbor-<session>`), instead of CLI permission
flags that Codex rejects when resuming a remote task in Command Center or
`/resume`. The App Server owns additional writable directories and the full
server-side overrides. If a higher configuration layer such as project
`.codex/config.toml` or an active unrelated user profile would override the
selected Sandbox or Approval setting, Harbor falls back to in-process
(`--no-daemon`) launch so the session overrides stay effective while keeping
Command Center and `/new` working. Codex applies the session overrides when
starting another Conversation through `/new`. Harbor still uses its own
Conversation evidence and recovery rules. The context
window and the two automatic compaction triggers are independent settings.
Codex can reserve part of the window and cap it to the active model's capacity.
Context window presets are Inherited, 300K and 500K. Auto compact presets are
Inherited, 272K and 450K. The candidate list recommends 272K for 300K and 450K
for 500K, and flags values above the requested window. Each field can be set
independently, including a custom token count such as `272000` or `272K`.

Profiles → Codex defaults edits only the three window/compaction values in the
selected Codex home's user config. The page shows the effective value and its
source for the inspected project. Saving checks the user config version and
leaves unrelated settings, other Profiles and running Conversations alone.
Editing a shared existing environment requires confirmation. Magpie continues
to own model and routing-group capacity; a Codex override does not expand a
model's real capacity.

Remote workspaces use Herdr's native saved-machine client. The local machine
renders the workspace; Harbor management, project files, terminals, agent
clients and optional Magpie run on the selected server. Harbor's session list
is scoped to that server. Disconnecting the client leaves remote work running.
Remote setup explicitly selects an installed Harbor package and an owned state
directory. Each saved connection pins the workspace identity and its isolated
Herdr executable; a missing or changed workspace must not fall back to another
installation, Local, or a new conversation. Transport reconnection and recovery
after server/environment loss are distinct operations. Environment recycling is
controlled by the host platform; surviving processes and retained client history
must not be assumed after recreation. See [remote workspaces](remote-workspaces.md).

On macOS and Linux, `ah accounts import-agy` can apply one Antigravity account
from a user-selected JSON file to the shared native login. It uses the OAuth
client from a recognized local `agy` build and requires explicit confirmation. Harbor
verifies the Google account before writing the system credential and native
fallback files. The next `agy` process uses its normal login and connection.
See the [Antigravity account specification](antigravity-cli-spec.md#手动-json-导入).

Accounts selects the login for the displayed Profile's Codex home; Connections
selects where model requests go. Accounts offers official `codex login`, saved
logins, and “Not signed in” in the same list. **Log out locally** (`o` or Enter on “Not signed in”) identifies the Profile and current
workspace before confirmation. Under the Profile lock, Harbor checks the
same current identity and requires a verified Codex file credential backend.
Harbor saves the current credential in the Profile account pool and unlinks
`auth.json` under `auth.lock` and `auth.json.lock`. Once those locks are released,
Harbor checks `codex login status` and rereads the file state. Saved logins
remain available, and Harbor sends no OAuth revocation request. A non-file backend, ambiguous
identity, abnormal file, or failed readback is an error. The check mark
represents the Profile's current stored login.

**Remove saved login** (`x` in the Codex list or Details) confirms the Profile,
email, and workspace or plan. The target is one complete `account_key`,
including when its quota request returns HTTP 401. The current login must
first be changed or logged out locally. Harbor checks the credential backend
offline. Missing configuration uses the Codex file default. Inspect and removal
start no Codex process and make no network request. Removal atomically writes
and rereads `$CODEX_HOME/accounts/registry.json` before unlinking the exact
snapshot and its identity-matched backups. A signed-out Profile clears stale
registry active markers on removal. Partial failure reports `state_uncertain`,
the underlying error, and the verified roster, active marker and snapshot state.
The pool reads schema 4 and normalizes schema 3 on write, preserving unknown
fields. Account directories are private and credential files require mode 0600.
Removal takes no action against running windows.
The CLI equivalent is
`ah accounts remove (--profile PROFILE_ID | --session SESSION_ID) ACCOUNT_KEY --yes [--json]`.

New Native and signed-in caller-only Magpie Codex runs use a private official
App Server automatically, without a switch or version allowlist. If the server
cannot start, open the original CLI with the same launch settings. Independent
Magpie API sessions do not start a dedicated server or block account changes.

Account changes coordinate with launch. Herdr activity is trusted only for a
verified foreground run in the captured Profile, independently of its saved
Conversation identity. A busy window defers the change. Esc cancels through
the automatic recheck and credential lock wait until the operation starts writing. Unknown activity prevents writing the login and names the window.
Adding a login completes authorization in a private temporary home before this
check. Harbor rechecks before writing the login and before requesting a refresh;
these checks cannot lock out new input to Codex.

Harbor reports the stored login separately from each affected window's result.
`app/list` refresh uses an undocumented Codex side effect. Verify the selected
identity in the owned App Server before reporting a live switch. A verified idle older window without a dedicated server does not block saving.
Older windows, `--no-daemon` fallback windows, failed refreshes and live
sign-out are reported as not confirmed. After local sign-out, Harbor's status
line masks the old official quota in an affected run. Do not restart any window
automatically or change its Conversation, model, or connection.
Magpie keeps its providers and does not rotate the caller's official account.
Opening Accounts loads saved Codex logins for the selected Profile and
automatically refreshes 5-hour and weekly availability and reset cards
through the official ChatGPT HTTPS endpoints using the Profile proxy settings. The Codex band shows when Harbor is checking logins
or refreshing quotas. Previous quota stays visible in a muted style while the
query runs. On a fresh popup, Harbor can also show a saved quota snapshot from the Profile account pool. A row without prior quota or a reported failure shows Checking
while it waits. Details shows when Harbor last checked the quota or when its
cached snapshot was saved. HTTP 401, timeouts, and quota request failures
appear on the affected row and stay visible during a retry until the next
result arrives. Details offers a quota retry for a request failure. A focused 401
row offers Login help. Its details offer the applicable next action for the
saved login, such as using it, retrying renewal, or signing in again with
that account and workspace. A manual refresh asks official Codex to renew
the current login if its access token has expired locally or the usage endpoint
explicitly identifies it as expired. Saved inactive logins keep their own
credentials. Selecting an expired saved login lets Codex try to renew it in
the Profile that owns it. An explicit confirmation in Details redeems one card for
that saved account. Harbor selects the available card with the earliest expiry and
refreshes the account list after the operation.
Profile-bound execution is implemented and received maintainer-reported macOS
manual acceptance on 2026-11-16. The [acceptance record](issues-19-20-acceptance.md)
retains the separate detailed real-account, remote and platform validation scope.

New Magpie connections record either an independent API provider when signed
out or a caller-preserving joined connection with a confirmed usable login.
When the selected login's access token has expired, Harbor gives official
Codex a chance to renew it and checks the same account before allowing a
joined connection.
In the New session form, Model opens the Magpie catalog directly when Harbor
has a selected instance, a verified default, or one verified instance with no
default configured. With an ambiguous or unavailable instance, Harbor asks the
user to choose. The catalog opens with search focused and keeps Change instance
available. Applying a model requires the same routing disclosure and
acknowledgement.
Recovery retains the saved connection form, instance and Conversation regardless
of subsequent login changes. An expired or unconfirmed login requires repair or
explicit sign-out. API-only catalogs do not include cached official choices.
The integrated Profile-bound creation candidate is covered by that maintainer
acceptance report; per-scenario automated evidence remains separately recorded.

Connections has two secondary tabs: **1 Magpie gateways** and **2 Remote machines**. On either list, use `Tab` / `Shift+Tab` to cycle or `1` / `2` to jump directly. Main-tab navigation stays on Left / Right; text fields keep printable keys.

Connections opens **Models** for a selected, verified Magpie instance. **Race
(Web)** (`R`) is also available directly from Connections, including when no
Magpie instance is configured. Opening Race Web from Models (`Enter`) prefills
the focused model when one is available. Closing the Harbor popup keeps the
loopback Race Web server running. The server exits after inactivity and can be
stopped explicitly with `ah race stop`.

`ah race --target ID` prefills a Race target and `ah race --instance ID` accepts
a Magpie instance ID. With `ah race --no-open`, a headless Linux host, or a
browser opener failure, Harbor prints the listening port, an SSH port-forward
command, and a private login URL. Run the SSH tunnel on the local machine and
open the URL there. Connections and Models keep the same details visible until
dismissed. `ah race status` shows the port and tunnel command. Run
`ah race --no-open` to retrieve the login URL.

**Model Race** compares models from verified Magpie instances and official
Codex, Claude Code and Antigravity CLIs. Each native target is bound to a Harbor
Profile's client environment. A valid unregistered shared Claude configuration
can also appear as **Claude · Default (shared)**. Profile renames preserve the
selection. Changing the directory binding requires choosing the target again.
Codex uses a temporary copy of the Profile login and leaves the source directory
alone. Claude disables session persistence, and Harbor cleans up each AGY
conversation by its exact ID. The AGY slot displays a warning if cleanup cannot
be confirmed.

A Race supports up to eight slots and up to four runs can be active at once.
Each slot uses the default target or selects its own, so multiple Native
Profiles and Magpie instances can run side by side. Codex and Claude accept
catalog models or a typed native model ID and optional reasoning effort. AGY
model IDs include any effort suffix. Magpie accepts advertised efforts and an
optional output token cap. Slots choose **Candy**, **Pelican SVG**,
**Fingerprint**, or a **Custom prompt**. Run all starts the filled slots
concurrently and streams status, first visible text latency, duration, output
and errors via SSE. Magpie slots also report observed routing and fallback.
Users can cancel active runs or retry failed slots with their original targets
and settings. A single-instance Magpie run is saved in that instance's history.
Native and mixed-target runs are saved once in workspace history. Both groups
appear in Race Web, with up to five runs per group for 24 hours.

The candy exercise shows the original answer. The pelican exercise (and any
custom prompt returning standalone SVG) validates standalone SVG on the backend
and renders an inline image-mode preview (`data:image/svg+xml;base64,...`) in
the Web UI alongside raw source, copy, and `.svg` download. Neither exercise
supplies a capability score. Fingerprint slots in the same run share three
challenges generated by the built-in lmfpd SDK and sent as separate model
requests. Harbor scores the responses locally. The SDK downloads reference
data from lm.ikale.io or its mirror on first use, keeps a private cache under
the Harbor bridge state directory (`lmfpd/data.bin`), and refreshes stale data
in the background on later loads. Set `AGENT_HARBOR_LMFPD_DATA_DIR` before
starting Race Web to use an offline directory containing `unified_bank.json`
and `shared_detector.bin`. If the reference data cannot load, only Fingerprint
slots fail. Retrying a slot reuses the original challenges. Older runs without
saved challenges require a new Race.

Fingerprint shows the top candidate and calibrated confidence when available,
or an Unknown result with the reason. Reference reports bank coverage and valid
sample counts. For Magpie, observed route changes within a slot produce
`Unknown · mixed routes`. Missing Magpie route evidence allows scoring and adds
`route unverified` to Reference. Native slots report their CLI source and
requested model alongside the same local fingerprint scoring.
Calibrated confidence is the candidate's probability within the reference bank,
whose coverage and samples can differ from the route under test. Magpie
targets use the Responses API and the gateway's existing provider configuration.

Completed Races are stored in private Harbor state. Opening history or saving a
result prunes the instance's history to at most five completed Races from the
last 24 hours. Magpie manages its own request logs and upstream usage.

The proposed [Codex and Magpie architecture](magpie-codex-architecture.md) and
[coordination spec](magpie-codex-coordination-spec.md) describe a
login-preserving connection and client-owned model selection. They are target
behavior, not a claim that the current development candidate provides it.

A Profile groups Sessions that share personal client data and current login within
one owned workspace/server. New installations get isolated Default; other Profiles
can be created, renamed and selected without moving or restarting running Sessions.
Codex has separate home, SQLite and runtime roots, with file credential backends.
Claude has a separate configuration and history directory in isolated Profiles.
Other clients retain native operation through an explicitly identified existing
environment until their isolation capabilities are verified.

Upgrades retain existing data in a visibly shared existing environment. Old
Sessions lacking a binding require explicit review of their original environment;
neither UI selection nor a matching display name supplies that evidence. Missing
or replaced roots stop recovery instead of being recreated. Profile changes do
not isolate project files; separate worktrees remain the way to separate code edits.

In Connections, the managed gateway's Codex WebSocket toggle saves the
transport preference for the next gateway start. The page reports a pending
change while the active gateway is still using the previous setting.
External instances own their own transport configuration.

Magpie can be shared across Profiles. Provider keys, configuration and request logs
belong to that instance. A Profile default applies only to future Sessions;
existing Sessions retain their recorded instance and caller identity. Isolated
use requires the local discovery/write isolation candidate as well as caller-only
forwarding. See [the service contract](profile-contract.md) for implementation and
acceptance boundaries; real-account and platform verification remain separate.

Distribution uses versioned native GitHub release archives for macOS arm64 and
Linux arm64/amd64, with macOS amd64 available on explicit release requests.
Script installations expose `ah` and `agent-harbor`, validate
SHA-256 before switching the active package, and support explicit `update` and
`uninstall`. A reopened popup can follow the workspace's verified package entry
after an upgrade. Opening an existing workspace migrates recognized
Harbor-generated popup configuration and registration under the workspace lock.
The migration preserves shortcuts and rolls back on failure. Already open popups
can finish on their current version. The running workspace, terminals and agent
processes continue through popup migration. Uninstall removes owned commands
and package executables while retaining client data, ownership metadata, licenses
and user-added files. The `release-channel` branch records the default version
only after the public archives pass installation checks. It can also publish
targeted upgrade notices. Sessions fetches those notices without blocking the
popup. `ah version --check` reads them on request. The bundled Herdr and Magpie
remain patched development candidates; distribution does not
change their upstream acceptance or runtime evidence.

Startup opens the workspace directly when Herdr 0.9.5 is available. Native
client installation and management are available inside Harbor under CLI clients.
It does not require a connection choice or start/bind Magpie. Each new Session
chooses its own Native or Magpie connection. The new-session form starts with
the last applied connection type for the same Profile and client. On reopening
Harbor it can use the latest saved Session in that Profile and client. Applying
a Magpie model remembers its exact instance and model or routing group in that
Profile/client, including when creation is later cancelled. The model field
restores that pair after reopening Harbor and positions the catalog on it when
it is still available. A new Magpie session still requires a valid instance
and model or routing group. Optional gateways are set up through
Connections when needed. Codex discovery supports native executables and the
native payload in the official npm package without running unknown wrappers.
