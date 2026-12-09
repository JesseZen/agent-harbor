# Product acceptance gates

## Development checks

Use `sh bridge/test-local.sh TEST_PATTERN` for focused local Go tests. The helper
selects tests with `go test -run`, isolates HOME, XDG and client state, and
reuses Go's build and module caches. An example for the AGY status line is
`sh bridge/test-local.sh 'TestAGYStatusLine'`.

The [Development checks workflow](../../.github/workflows/checks.yml) runs the
full Go suite and `go vet` on Ubuntu for pull requests to `main` and pushes to
`main`. It also checks Go formatting and workflow syntax, tests release
planning, and scans Go dependencies for reachable vulnerabilities on supported
targets. The `Harbor CI` result requires all of those checks.
See [submitting changes](../../README.md#submitting-changes) for the PR and
auto-merge workflow.

For on-demand acceptance, run **Development checks** on the ref to test and
select `all`, `go` or `upgrade`. The nightly run on `main` runs the live upgrade
suite at 18:37 UTC. The release workflow requires `Harbor CI` on the selected
`main` commit and verifies each packaged platform before publication.

To queue an upgrade acceptance run for a pushed ref and return immediately:

```sh
gh workflow run checks.yml --ref main -f suite=upgrade
gh run list --workflow checks.yml --branch main --limit 5
```

Match the run's commit SHA to the change under review before using its result.
Scheduled and manual upgrade runs default to ARM64 for macOS. To include an
Intel macOS run, pass `-f macos_intel=true` when dispatching `suite=upgrade` or
`suite=all`.

The live upgrade jobs run the official script installer on Linux and macOS.
Both drive real Herdr, tmux and native Codex. The macOS job also runs the package
cleanup regressions for AGY and Codex callbacks and the remote wrapper. The
workflow pins the previous Harbor and native Codex fixture hashes. Download the
run's log artifacts for elapsed times, versions and any upgrade failure screen.
Signed-in AGY and the two-host SSH fixture have separate acceptance below.

## Snapshots, cloud backup & cross-host restore

Run the 4-size Herdr popup gate with a native Harbor build, native Herdr 0.9.5,
and native Codex in a short canonical `--work-root`:

```sh
python3 -B bridge/tests/backup_popup.py --binary HARBOR --herdr HERDR \
  --codex NATIVE_CODEX --work-root WORK_ROOT --output ANSI_DIR
```

Run the Linux end-to-end backup, WebDAV cloud sync, rollback, and cross-host
restore gate with real `restic`, `rclone`, `sqlite3`, Herdr 0.9.5, and native
`codex` / `claude` companions:

```sh
python3 -B bridge/tests/backup_e2e_linux.py --binary HARBOR --herdr HERDR \
  --restic RESTIC --rclone RCLONE --sqlite3 SQLITE3 \
  --codex CODEX --claude CLAUDE --magpie MAGPIE --work-root WORK_ROOT
```

The popup fixture verifies unconfigured and configured `Settings › Snapshots & backup`
across outer `160×45`, `100×30`, `80×24`, and `60×24`, inline `Schedule` steppers,
snapshot dry-run inspection (`[1]`/`[2]` rollback choices), busy-close protection,
pending-preview resizes, foreign repository takeover and write authorization
after workspace replacement. The takeover cases verify cancellation, a fresh
review when another snapshot appears, and the first backup after replacement.
The Linux E2E runner starts a loopback `rclone serve webdav`
cloud target and uses the `sqlite3` CLI to verify the live WAL snapshot
captured by Harbor's built-in SQLite. It also verifies `include_credentials`
and `$CODEX_HOME/accounts/` + AGY `$HOME` boundaries, `harbor-pending` rejection,
unmounted removable-drive skipping (`skipped_unmounted`), same-host Time Machine
rollback (`pre-rollback`), foreign workspace refusal, cross-host cloud restore with
rebound `WorkspaceID`/identities/Codex SQLite `rollout_path` and real isolated
`codex`/`claude` second-turn UUID continuation, plus `remote prepare --native`
`WorkspaceID` alignment.

For the same Linux gate over native S3, add `--s3-endpoint http://127.0.0.1:PORT`
with a disposable MinIO instance and an empty `harbor-e2e` bucket. Use the
fixture login and password below. The gate interrupts the actual source Harbor
process after restic uploads and before Harbor publishes. It then resumes the
same Codex and Claude UUIDs from the previous checkpoint, verifies the restored
project bytes, and checks that the new instance publishes to a separate prefix.

The native S3 checkpoint gate uses a disposable MinIO server and native restic.
Run this command from `bridge/` with an endpoint dedicated to the test. Start
MinIO with the fixture login `harbor-fixture` and password `harbor-fixture-secret`.
The test creates a fresh bucket in that server.

```sh
AGENT_HARBOR_TEST_S3_ENDPOINT=http://127.0.0.1:9000 \
AGENT_HARBOR_TEST_RESTIC_BIN=/absolute/path/to/restic \
go test -count=1 -run '^TestWorkspaceS3NativeCheckpointHandoff$' .
```

The gate verifies conditional publication replay and conflict rejection,
selection of published checkpoints after an unpublished upload, restoration of
project bytes to a new instance, first backup in that instance, and history
before and after retention. The WebDAV gate above covers real client resume.

## Claude Code Stage 1

Run with the Harbor build and a verified native Herdr 0.9.5 companion, using a
canonical isolated `--work-root`. The popup fixture uses synthetic Claude
output and the real Herdr installer. The real-client fixture copies native
Claude Code 2.1.332 and uses a loopback Anthropic Messages endpoint with a
synthetic key. It keeps the folder trust prompt enabled. Use the optional
`--codex` argument to include a native Codex companion.

```sh
python3 -B bridge/tests/claude_smoke.py --binary HARBOR --herdr HERDR \
  --work-root WORK_ROOT --evidence ANSI_DIR
python3 -B bridge/tests/second_client_real.py --binary HARBOR --herdr HERDR \
  --claude CLAUDE --work-root WORK_ROOT
```

The popup fixture covers the Claude-only default, recovery setup choices,
recovery confirmation, Details, and conflict targets at 160×45, 100×30, 80×24,
and 60×24. The real fixture checks folder trust, official UUID capture,
Messages history across normal exit and workspace restart, in-run
`/resume` and `/clear`, and recovery blockers. Both stop their recorded
fixture-owned workspace socket before deleting temporary state.
Render the sanitized ANSI captures with
`render_terminal.cjs --check-divider` and Unicode 15. Render the 60-column
captures with `--rows 24` since the renderer's historical default is 20 rows.

## Claude Code Stage 2 isolated Profiles

On macOS arm64, build Harbor from `bridge/` and run the gate with native Claude
Code 2.1.332, the bundled Herdr 0.9.5 candidate, and tmux. Use a fresh, short
canonical directory under `/private/tmp` for `WORK_ROOT`.

```sh
python3 -B bridge/tests/claude_profiles_real.py --binary HARBOR --herdr HERDR \
  --claude CLAUDE --work-root WORK_ROOT
```

The Claude-only workspace creates `Claude-A` and `Claude-B` through the CLI.
It seeds project trust and two synthetic keys for separate loopback Anthropic
Messages endpoints. The gate checks the native auth and projects directories,
stripping of ambient Anthropic overrides, automatic hook installation, and
concurrent runs with distinct SessionStart UUIDs and transcripts.

After both clients exit and the workspace restarts, it verifies that Harbor
recovers each exact UUID and first-turn context while the other Profile is
selected. It compares Profile B's directory entries, metadata and file contents
before and after A's recovery and checks that B's endpoint receives no requests
during that recovery. A wrong-Profile claim, missing transcript and mode
`0755` configuration root must each block recovery before a new pane opens.
Restoring mode `0700` allows A to resume.

The runner sandboxes its subprocesses on macOS to block Keychain access and
non-loopback network connections. It stops only its owned workspace and removes
its temporary state. Official login, platform credential storage, Linux amd64
and cross-machine SSH recovery have separate acceptance criteria in the
[Stage 2 spec](../../docs/claude-code-spec.md#4-阶段-2独立-claude-profile-与官方登录增量规格).

## Claude Code Stage 3 popup

```sh
python3 -B bridge/tests/claude_smoke.py --stage3 --binary HARBOR --herdr HERDR \
  --work-root WORK_ROOT --evidence ANSI_DIR
```

The fixture uses a synthetic Claude CLI and an isolated loopback Magpie HTTP
server. It exercises the four outer geometries used by the Native smoke test,
including the Claude connection stepper, isolation check before catalog access,
API-model filtering, auxiliary disclosure, per-session settings, stopped model
edit, and recovery blocked by a missing model. Restoring the model and pressing
Recheck resumes the exact seeded UUID on the recorded gateway. Use Unicode 15
and `--check-divider` to render the sanitized captures. Render 60-column
captures with `--rows 24`. This gate records synthetic client behavior inside
real Herdr and tmux.

## Claude Code Stage 3 concurrent Native and Magpie

Run with native Claude Code 2.1.332, the Herdr 0.9.5 candidate, tmux,
and a fresh build of Magpie 0.1.4786-harbor-dev from
`distribution/magpie-build.sh`. Build Harbor from `bridge/`. Use absolute paths
for the four binaries and a short existing `WORK_ROOT` under `/private/tmp`
on macOS or `/tmp` on Linux.

```sh
python3 -B bridge/tests/claude_magpie_real.py --binary HARBOR --herdr HERDR \
  --claude CLAUDE --magpie MAGPIE --work-root WORK_ROOT
```

The runner starts two independently configured Magpie gateways and three
loopback Anthropic Messages endpoints. In one Claude Profile, it holds four
first-turn streams open until all four requests reach their expected upstreams.
The first session on Magpie A invokes Claude's built-in `Read` tool and sends
the fixture contents back on the same Sonnet route. The gate also checks the
filtered Claude catalog, per-run settings permissions and cleanup on `/exit`,
and both shared Profile files against their baselines after hook setup.

After restarting Harbor, the gate runs the resume CLI from an external shell
without `HERDR_BIN_PATH` or `HERDR_SOCKET_PATH`. It verifies that offline
Magpie B blocks recovery without opening a pane or changing the saved record.
It restarts B, switches A1 from Sonnet to Opus within Magpie A, and checks that
all four sessions recover their original UUIDs and send first-turn history with
their second turns. Both Magpie upstream captures are checked for the synthetic
Native key, subscription canary, custom header and model override. The Native
upstream verifies that the Profile's custom header and model override reach it.

On macOS, subprocesses run under `sandbox-exec` with Keychain access and
non-loopback egress blocked. On Linux, the same runner launches subprocesses
directly with isolated homes and loopback endpoints. The gate stops its
owned workspace and gateways and removes its scratch directory. Record
macOS arm64 and CNB Linux amd64 results separately for
[Stage 3 acceptance](../../docs/claude-code-spec.md#53-阶段-3-验收条件).

## Connections › Models › Model Race (Web)

`python3 -B bridge/tests/model_race_popup.py --binary HARBOR --herdr HERDR --codex NATIVE_CODEX [--output ANSI_DIR]`
runs an isolated Herdr `0.9.5` / tmux workspace across outer `160×45`, `100×30`, `80×24`, and `60×24` popups against a loopback mock Magpie server and the offline lmfpd fixture in `bridge/testdata/lmfpd` (no real model requests) with an isolated stub browser opener. It verifies `Connections → Models` (`o`) while retaining existing Magpie management actions, searchable read-only model browsing and effort metadata, `Enter` (`Race (Web)`) launching the background local Race Web daemon via a `0600` redirect file, closing the popup while the background daemon stays alive, authenticating via `/auth` cookie + CSRF header, running a free-mixed 4-slot Race (Candy + Pelican SVG with inline `data:image/svg+xml;base64,...` + Fingerprint + Custom prompt), `ah race stop` cleanup, and sanitized ANSI captures for `render_terminal.cjs`.

## Sessions parent-child hierarchy tree and collapsed roll-up

`python3 -B bridge/tests/sessions_hierarchy_popup.py --binary HARBOR --herdr HERDR --codex NATIVE_CODEX [--output ANSI_DIR]`
runs an isolated Herdr `0.9.5` / tmux workspace across outer `160×45`, `100×30`, `80×24`, and `60×24` popups with seeded pinned solo sessions, 2-level parent-child clusters, `@role` labels, and a `needs_review` subagent. It verifies vertical status-glyph alignment between solo and parent rows, default collapsed `Stopped` clusters with roll-up badges (`⚠1 +3`, `+2`), `Space` expand/collapse, `i` Details lineage, `t` Tree/Flat toggle, and SGR mouse click on a selected parent's `▾` fold glyph without activating Enter.

## New session workbench, Options steppers and CLI clients jump

`python3 -B bridge/tests/new_session_workbench_popup.py --binary HARBOR --herdr HERDR --codex NATIVE_CODEX`
runs an isolated Herdr 0.9.5/tmux workspace across outer `160×45`, `100×30`, `80×24`, and `60×24` popups with a loopback Magpie gateway and isolated native `agy` stub. It verifies the wide dual-pane `New session` workbench (`Tab` pane switching, inline `Client` and `Connection` steppers, readonly skip on `Connection`/`Model`, right-pane `Antigravity` and `Magpie` model drawers with inline `Effort`/`Reasoning` bars, `Options` `◀ … ▶` steppers and `Tab` pane switching, single-row inline `Name` editing, and `c` jump to `CLI clients` returning with draft intact) plus narrow single-column fallbacks across `100×30`, `80×24`, and `60×24`.

## Popup top-right Back and Close controls

`python3 -B bridge/tests/header_controls_popup.py --binary HARBOR --herdr HERDR --codex NATIVE_CODEX [--output ANSI_DIR]`
runs an isolated Herdr `0.9.5` / tmux workspace across outer `160×45`, `100×30`, `80×24`,
and `60×24` popups using SGR mouse clicks on row 0. It verifies root tabs render only `✕`
while subpages (including `New session` workbench and draft `Options`) render `←` and `✕`,
scrolled `Session details` keeps row 0 pinned above the scroll rail and returns on `←`,
`Archived` with an active search query exits in a single `←` click, `Remove record`
confirmation closes the entire popup on `✕` without deleting the record, and embedded
`Settings` warns on the first `✕` click when unsaved edits exist (even from a subpage) before
closing the entire popup on the second `✕` click.

## Antigravity CLI M1 (native-only & Magpie isolation)

`python3 -B bridge/tests/antigravity_smoke.py --binary HARBOR --herdr HERDR --agy AGY`
runs an isolated AGY-only Herdr/tmux workspace across outer `160×45`, `100×30`, `80×24`,
and `60×24` popups. It verifies AGY-only startup, `New session` defaulting to `Antigravity CLI`
and its shared `Antigravity environment` Profile, `Conversation recovery` `Cancel` (no hook or
record written), `Prepare` (installs Herdr `PreInvocation` hook), `Skip`, native launch without
inferred identity, `herdr agent resume-command` returning exact `["agy", "--conversation", ID]`,
and full E2E `Resume conversation` (`Enter`) recovery across all three post-recovery branches
via a compiled native Go `agy` fixture that records exact `os.Args` and runs the real installed
`$HOME/.gemini/config/hooks.json` `PreInvocation` hook (`herdr-agent-state.sh`): no report stays
unconfirmed (`needs_review`) while preserving the saved ID, same-ID report confirms `ready`
(`observed`), and different-ID report preserves the saved ID and enters `conflict` (`Choose
recovery target`). On macOS hosts with an active user Keychain, pass `--fixture-launch` alongside
the real native `--agy` binary (or pass a native fixture executable and `--expect-screen`) to
verify the real binary check and full E2E recovery flow without touching the host Keychain; real
signed-in macOS recovery verification requires an isolated OS user account or equivalent isolated
Keychain.

## Sessions Pin, Archive and group folding

`python3 -B bridge/tests/sessions_organize_popup.py --binary HARBOR --herdr HERDR`
runs an isolated Herdr/tmux popup with 110+ sessions (9 verified live Active runs,
100 Stopped records, and an External agent) under a disposable Profile and synthetic
client history file. It verifies pure-keyboard `j`/`k` crossing across collapsed groups,
initial focus on a folded live session at all four popup sizes, focus from the
External agent, first-row fallback from an ordinary shell, and selection after refresh,
live resurfacing when a folded `Idle` session transitions to `working` (with Herdr
process group unchanged), in-place `▸ Show N more` / `▾ Show less` expand and column
alignment across outer `160×45`, `100×30`, `80×24`, and `60×24`, deep collapse via `z`
returning focus to the action row, search matching folded records, Pin persistence,
Archive refusal on `Idle` sessions, Archive/Unarchive preserving Conversation/Profile/Magpie
connection and Pin, and Remove record from Archived without modifying client history.

## Sessions preview prerequisite

Run `python3 -B bridge/tests/pane_read_probe.py --herdr BUNDLED_HERDR --codex NATIVE_CODEX`
with tmux and Vim installed. The probe uses disposable homes, Unix sockets, a project,
an unserved loopback provider address and synthetic text. It prints measurements and
deletes its temporary files on exit. The final line is `PASS` for the current product
meaning: `pane.read` returns the selected pane's current screen, even if another
foreground briefly ran in that same pane. An assertion or timeout means the probe
itself needs investigation.

Tested on 2026-11-23 with Harbor base `a80e1d2`, macOS 27.0.1 arm64, the packaged
Herdr 0.9.5, native Codex 0.169.0 and tmux 3.6b. Outer size was 160×45 and the
source Codex PTY was 65×42. This run measured the Herdr panes directly. Harbor popup
dimensions, responsive behavior, motion, and Linux/remote preview acceptance are covered
by the popup fixture below; Linux and remote real-client evidence remain pending.

| Check | Observed |
| --- | --- |
| Targeted read | `pane.read` with explicit `pane_id`, `source: visible`, `format: ansi`, `strip_ansi: false`. `result.read` contained `workspace_id`, `tab_id`, `pane_id`, `source`, `format`, `text`, `truncated` and `revision` (0). |
| Correct pane | The focused shell returned red `SHELL-PRIMARY`. The background Codex returned `UNSENT-PREVIEW-DRAFT` and six distinct SGR sequences. Full-screen Vim returned its styled fixture line. |
| Read side effects | The focused pane, selected target's terminal, PTY size, foreground process group and Codex PID matched before and after. The composer still contained its draft on returning. A public synthetic working→idle report on the background tab produced `done` in `agent.list` both before and after the read. |
| Scrolled shell | At offset 50, tmux showed rows `ROW-090` through `ROW-131`. The RPC returned those same rows in order and the offset stayed at 50. |
| Boundary cases | A cleared screen was empty. The dense color fixture returned 102,962 ANSI bytes with `truncated: false`, exceeding Harbor's 64 KiB envelope budget. Closing that pane produced `pane_not_found`. |

The following three samples show the foreground change that blocks a strict run-specific
preview. The probe keeps the **same pane selected**. A fixture actor suspends Codex,
runs another job in its shell, then returns to Codex with `fg`. These are synthetic
content markers from the source screens. The only snapshot under test is the middle one.

| Sample | Foreground | Screen marker |
| --- | --- | --- |
| Before | Codex A | `UNSENT-PREVIEW-DRAFT` |
| `pane.read` | Shell job B | `OTHER-FOREGROUND` |
| After | Original Codex A | `UNSENT-PREVIEW-DRAFT` |

In one run the interval took 269 ms. Both outer observations agreed on socket inode,
workspace, tab, pane, terminal, client, Codex PID, foreground group, activity, focus,
scroll, PTY size and pane revision. The conversation reference was absent throughout.
The middle `result.read` carried only the pane coordinates and `revision: 0` for
attribution. A selection generation can drop late UI results but stays the same
through this foreground change. Herdr deliberately retains a suspended agent during
an intervening shell command. [Herdr suspend/resume test](https://github.com/herdrdev/herdr/blob/ee5bfb5041bb3e4a49d591c72308aae3c81ecdde/src/pane.rs#L5722)

The foreground switch is an accepted boundary case: the preview shows the selected pane
at read time, not a guaranteed frame from one process. Harbor still verifies the pane,
socket, terminal, run/profile binding and discovery before publishing a result; it does
not add a content-revision gate or infer recovery identity from the captured text.

## Sessions live preview

`python3 -B bridge/tests/sessions_live_preview.py` runs an isolated Herdr 0.9.5/tmux
popup with synthetic ANSI panes, an external real Codex composer, and a transparent RPC
proxy. It checks rapid A→B→A selection, pane reuse/lifecycle errors, stopped and
disconnected placeholders, Working animation versus RPC count, five outer sizes and
zero preview RPCs in narrow layouts. `app_acceptance.py --sessions-preview` additionally
checks a real Native and real Magpie Codex turn through loopback providers. Both fixtures
save sanitized ANSI frames for `render_terminal.cjs`; the current macOS run produced
Unicode 15 evidence and measured popup interiors as `160×45→104×33`, `100×30→56×21`,
`80×24→40×16`, `60×24→45×15`, and a short `160×20→104×13`.
The popup fixture also checks `o` against a disposable Git project: the collapsed
summary keeps the project, branch, CLI, connection and final model segment; the full
path and route appear when expanded, with Profile on the same row when it fits and
the diagnosis last. The same pane remains in the preview.

## Sessions stopped preview

`python3 -B bridge/tests/sessions_stopped_preview.py --binary HARBOR --herdr HERDR --output OUT_DIR`
runs an isolated Herdr 0.9.5/tmux workspace with two synthetic colored sessions, a
no-snapshot stopped record and an unmanaged External agent. It checks single-session
`Stop process` capture before `SIGTERM`, whole-workspace `ah stop` capture and
reopen against a restarted Herdr server process with an empty `agent.list`, `sessions --json` non-leakage, rapid
selection switching, new-run and pane-reuse attribution rejection, snapshot cleanup
on `Remove record`, and outer-to-inner popup dimensions across `160×45`, `100×30`,
`80×24` and `60×24`, retaining sanitized ANSI frames for `render_terminal.cjs`.
It also exercises `Stop and remove` at all four sizes, including cancel, the
pending stop state, verified exit, record and snapshot cleanup, and preserved
synthetic conversation history. It opens the popup from the target pane and holds
the launch lock briefly after exit to verify both the popup and record handoff.
A fixture that ignores SIGTERM exercises the timeout and the return to the
retained, still-running record.

`python3 -B bridge/tests/stop_remove_clients.py --binary HARBOR --herdr HERDR --codex NATIVE_CODEX`
launches the production pane runner in isolated Herdr with native Codex and an
account-free native AGY fixture. Each client is stopped from its own popup and
from another pane. The gate checks record removal, target-pane and popup closure,
and continued use of the surviving pane.
It also exercises ordinary `Stop process` from another pane and checks that the
popup returns to Sessions with the exited record available.

## Live popup upgrade

Build the candidate in an isolated Go environment and extract the checksum-verified
dev.8 archive into a temporary directory for the previous package executables.

```sh
python3 bridge/tests/popup_upgrade.py --old-package PREVIOUS_PACKAGE_DIR \
  --binary CANDIDATE_HARBOR --codex NATIVE_CODEX
```

The gate serves checksum-verified archives on a temporary port and installs
and updates through the production scripts. It injects a partial reload
acknowledgment and blocks the plugin registry write, verifying rollback after
each fault. The gate also checks the old and new popups,
custom shortcuts, unchanged Herdr/Codex PIDs, pane and unsent draft, and a new
managed Codex launch. The runner reserves `127.0.0.1:3425` exclusively and exits
77 if it cannot bind. Run it apart from other fixtures using port 3425. It uses
fixture-owned tmux, HOME, XDG and client state, and stops only its own workspace.

The primary acceptance baseline is the current upstream Codex client release.
Results from older clients are historical evidence, not a pass for a newer
release. The joined connection additionally requires the local Magpie
caller-only candidate described in [the integration guide](../../docs/magpie-caller-integration.md).
Report the exact client and dependency versions tested, and distinguish these
gates from upstream acceptance or release.

## Immediate Codex primary selection

Build the [Codex and Herdr candidates](../../docs/herdr-integration.md#immediate-codex-primary-selection-candidate)
and point the fixture at the three native binaries.

```sh
python3 bridge/tests/primary_selection_real.py --binary HARBOR --herdr HERDR_CANDIDATE --codex CODEX_CANDIDATE
```

The fixture runs real interactive clients in isolated homes and processes with
a loopback Responses provider. It saves A, seeds B under the same Profile,
then reopens A through the Harbor popup. It cancels one `/resume`, selects B
with the popup closed and checks the durable reference before restarting the
workspace. It recovers B through Harbor and checks A's history, the original
Profile and Connection Intent, and that neither switch nor recovery sent a
model request. `--quick-exit` submits `/exit` as soon as B is visible and
checks that exit reports leave B in place. `--consecutive` selects C after B in
the same run, recovers C and selects B in a new run while retaining evidence
from the previous run. `--subagent` creates a child through the fixture
provider after recovery and opens its actual thread through `/subagents`.
Use `--stock` with stock Codex and Herdr to check that the visible selection of
B leaves the saved reference A. Receiver tests cover duplicated, out-of-order
and mismatched events, pending startup identity, and passive observations. The
real gate also verifies Herdr rejects a report sent from a process outside the
pane's foreground group.

## Developer scripts

Both `./bridge/dev-run.sh --help` and `./bridge/dev-run-live.sh --help` work
without an installed package or a build. Verify that they and
`./bridge/dev-run.sh --workspace-path` work with an empty temporary HOME and
create no state. Check shell syntax before trying the runtime paths.

```sh
sh -n bridge/dev-run.sh &&
sh -n bridge/dev-run-live.sh &&
sh -n bridge/dev-package.sh
```

`./bridge/dev-run.sh --workspace` keeps state between runs. To clear the
default development workspace, use the same worktree and shell environment
as when it was opened. Stop the development workspace if it is running, then
review the path before deleting it.

```sh
./bridge/dev-run.sh --workspace-path
./bridge/dev-run.sh --workspace stop
```

If you started a managed Magpie from that workspace, stop it with
`./bridge/dev-run.sh --workspace magpie stop` before deleting the state.
Remove only the printed `state` directory after the workspace stops. The
sibling `package` directory can be reused. If you supply a development
package with `AGENT_HARBOR_DEV_COMPANION_DIR`, use the separate
`AGENT_HARBOR_BRIDGE_HOME` configured for that package.

For live-script testing, use a disposable official installation in a
canonical temporary directory. Pass its prefix and bin directory to
`distribution/install.sh` independently of your regular installation.
Save a copy of its active `agent-harbor` binary and export
`AGENT_HARBOR_INSTALL_ROOT` with that disposable prefix. Verify that piped
input, Enter, and `n` leave the binary byte-for-byte identical. In a terminal,
enter `y` and verify the disposable binary reports `dev-local`. Run
`./bridge/dev-run-live.sh --restore`, enter `y`, and compare the file with the
original copy using `cmp`. Use the same fixture prefix for every step.

## Interactive TUI walkthrough

From the repository root, run `./bridge/dev-run.sh` for an empty UI preview,
`./bridge/dev-run.sh --demo` for the synthetic walkthrough, or
`./bridge/dev-run.sh --mock /path/to/mock.json` for a custom preview. The script
uses temporary HOME and Harbor state and runs the test binary with its fake
application service. Example fixture:

```json
{
  "sessions": [
    {"name": "Review a patch", "client": "codex", "status": "Not started"}
  ],
  "codex_accounts": [
    {"email": "preview@example.test", "plan": "Plus", "http_status": 401}
  ]
}
```

The opt-in walkthrough runs the production Harbor TUI with synthetic accounts,
sessions, Profiles and gateways. Build it from `bridge/` using
`GOWORK=off go test -c -o /path/to/isolated/walkthrough.test`. Run the compiled
binary in a terminal with the isolated environment described below and
`HARBOR_TUI_WALKTHROUGH=1`, passing `-test.run='^TestTUIWalkthrough$'`.

1. In an empty preview, use Right to reach Accounts and check that it asks
   for a Profile. For the custom fixture above, check that the sample Session
   appears and Accounts displays the synthetic `HTTP 401`. Press Ctrl+C to
   exit each preview.
2. In the demo, use Right to reach Accounts through Extensions and Connections.
   Use Left to go back. Try Tab and Shift+Tab on each page.
3. Accounts starts with cached quota. Wait four seconds for the refreshed
   numbers. Leave Accounts, return, or press `r` to repeat the refresh. Click
   the backup account once to move `>`, then again to open Details.
4. From Sessions, press `n`. Connection starts at Magpie. Open Connection,
   choose Native, cancel the form, and open another form to see Native recalled.
   To switch back, choose Magpie, then select an instance and model before
   cancelling and reopening.
5. Hover a session row and compare its tint to the current cursor row. Click
   twice on the unfocused row to see the two steps. Esc cancels the review.
   Try the same focus-then-edit gesture on a Settings field.
6. Press `?` for the page shortcuts. In Sessions search or a text editor,
   type `hjkl` to verify the text stays in the field.

## Accounts popup

Build the loopback fixture executable separately from the release package.

```sh
(cd bridge && GOWORK=off go build -ldflags '-X main.codexUsageLoopbackFixture=enabled' -o /absolute/fixture/agent-harbor .)
python3 -B bridge/tests/accounts_popup.py --binary /absolute/fixture/agent-harbor \
  --herdr HERDR --codex NATIVE_CODEX
```

The fixture seeds schema 4 and private synthetic snapshots in an isolated Profile,
then uses Harbor commands and real Herdr/tmux popups. It tests A → Not signed in → B,
cancellation, and Details at 160×45, 100×30, 80×24, and 60×24 with sanitized ANSI captures.

Add `--saved-only` for the local logout and removal flow. A and B share an email
and user ID with distinct workspace IDs, and C has a separate identity. The
native logout control makes one loopback OAuth revocation request. Harbor local
logout makes zero. The fixture checks quota and snapshots survive local logout,
including a preexisting 401 on B. It exercises keyboard and mouse confirmation
and cancellation, removal while signed out, and removal of a rejected saved login
while A remains current. The scoped CLI check asserts the structured removal state.

Add `--renewal` for native Codex renewal through a loopback OAuth endpoint.
The popup verifies a per-account 401, a transport failure, a 5-second quota
timeout, and retained quota during a delayed lookup. Manual refresh renews only
the current login when necessary. Activation can renew an expired saved login.
With `--renewal --magpie MAGPIE`, the fixture also checks that an expired login
renews before joined Magpie session creation and retains the same caller.

Add `--live-switch native` for a real Codex window and a loopback Responses
provider, or `--live-switch magpie --magpie MAGPIE` for a signed-in Magpie
window and a loopback Chat Completions provider. These runs require Python
3.14+ for compressed Codex requests. Both use synthetic accounts, Herdr and
the default owned App Server. The fixture pauses a turn, checks that the
Profile still uses A, and cancels a queued switch and a queued local logout.
It then finishes the turn and verifies B without changing the pane, processes,
Conversation, or model. Native verifies the next model request uses B. Joined
Magpie verifies its provider credential stays the same and the official quota
request uses B. An idle local logout verifies the stored sign-out and the
running window's `Live sign-out was not verified` result. These checks use
loopback endpoints and synthetic credentials.

## Terminal visual evidence

For new or refactored Python Herdr/tmux popup smoke scripts, import `bridge/tests/popup_harness.py` (`PopupWorkspace`, `OUTER_SIZES`, `verify_native_binary`, `sanitize_ansi`, `setup_simulated_remote_herdr`) instead of duplicating startup waits, `herdr.sock` ownership verification, SGR header click math, or ANSI path/hostname scrubbing.

Remote workspace fixtures default to `NO_COLOR` on both hosts for text-based
assertions. Use `remote_workspace.py --color` for visual acceptance; its server
helper accepts `setup --color` when preparing a manual environment. Unsetting
`NO_COLOR` only in a later SSH shell does not change an already running Herdr
server's environment. Prepare visual fixtures with colors before starting it.

Use `render_terminal.cjs` for synthetic ANSI previews. It enables xterm's Unicode
15 grapheme provider before writing any text. The default xterm Unicode 6 provider
counts several Harbor emoji as one cell and makes correctly padded dividers look
crooked; old previews using that default are not reliable alignment evidence.

Install development-only dependencies in an isolated temporary prefix:
`@xterm/xterm@6.0.0`, `@xterm/addon-unicode-graphemes@0.4.0`, and
`playwright@1.60.0`. Pass that prefix's `node_modules` as `--modules`; Chrome must
be available; `--executable PATH` can select an existing Chromium executable. These packages are not bundled with Agent Harbor.

```
node bridge/tests/render_terminal.cjs --input ANSI_DIR --output OUTPUT_DIR --modules NODE_MODULES --check-divider
```

Fixture names end in `-60.ansi`, `-80.ansi`, `-100.ansi`, or `-160.ansi`.
Default render sizes are 60×20, 80×24, 100×30 and 160×45. Use `--rows 24`
for a directory of actual 60×24 captures; preserve the captured row count so
rendering does not silently crop the footer. The renderer waits for terminal
writes, saves PNGs and `geometry.json`, and
checks single-divider rows by their actual terminal cell coordinates. For the
reported emoji/CJK session fixture, `--legacy-unicode` reproduces the failure;
normal rendering must pass. The Unicode addon is experimental: preview checks
supplement actual isolated Herdr interaction, not replace it. Use only synthetic
or explicitly sanitized data for shareable screenshots.

Before accepting a rebuilt UI binary, verify that the fixture's executable matches
the intended build. Herdr may retain an existing `_app` process when a popup is
hidden and reopened; reentry alone does not prove that the new binary is running.
Replace a fixture-owned executable atomically if it is still in use, restart only
the fixture-owned popup process, and verify the running build before capturing
results. Keep user-managed services and sessions untouched.

Run `GOWORK=off go test ./...` in `bridge/` under a fresh isolated HOME/XDG/TMPDIR/Codex environment. This covers the process/application-service seams and UI model.

For a native platform archive, use:

```
python3 bridge/tests/run_acceptance.py --package ARCHIVE --codex NATIVE_CODEX --mcp HERDR_MCP_DIST_INDEX_JS --onboarding managed
```

Startup now opens the workspace directly after dependency checks. The runner retains `--onboarding` for fixture compatibility; it prepares required gateways explicitly after workspace entry. The runner creates fresh isolated environments, uses copied native Codex binaries, runs install, Magpie identity/lifecycle, routing-group rotation, Codex capability, real query recovery, manual fixture lifecycle/marker checks, Herdr shortcut smoke, and full state/UI/MCP/recovery/negative acceptance sequentially. It retains `results.json` and per-gate logs. Exit 77 from a fixture that cannot exclusively own the standard discovery port is a failed gate, not a pass: choose an isolated machine, never stop an existing service.

`app_acceptance.py` is the successor of the historical `e2e_package.py`, `e2e_local.py`, and `sessions_real.py` runners. Their mock server classes remain shared fixture implementations; those historical main entry points predate the current Herdr identity and reviewed recovery flow and are not gates. Their native-session, existing-notify, package, routing and MCP behaviors are covered by the maintained gates above. `e2e_magpie_group.py` remains a gate because it independently verifies actual group rotation.

`manual_acceptance.py start --binary B --herdr H --magpie M --codex NATIVE_C` provides the separate one-command manual environment. Follow its printed open/restart/status/stop commands. Stop preserves diagnostics and only stops fixture-owned resources. A prebuilt package does not require Go or Node for this fixture.

## Workspace shortcuts

```sh
python3 bridge/tests/settings_popup.py --binary HARBOR --herdr HERDR --codex NATIVE_CODEX
```

This gate uses isolated Herdr 0.9.5, copied native Codex with updates disabled
and an owned tmux server. It checks scalar preferences, mouse and keyboard
editing, conflicts, two active prefixes, alternate and direct popup bindings,
live reload, restart and restore defaults. The direct creation binding opens
the form and cancellation leaves the workspace without a new session.
The runner keeps ANSI captures at outer 160×45, 100×30, 80×24 and 60×24.
Render the 60-column captures separately with `--rows 24`.
Settings transaction failure and recovery tests live in `settings_test.go`.

For authoritative runtime state acceptance, run the isolated application gate:

```
python3 bridge/tests/app_acceptance.py --full-state --replacement --renamed-codex --binary HARBOR --herdr HERDR --magpie MAGPIE --codex NATIVE_CODEX --mcp HERDR_MCP_DIST_INDEX_JS
```

This adds a manually started external Codex, compares public Herdr observations
with CLI list/show, checks live activity and socket disconnect/reconnect while the
popup stays open, and reviews restored shells before exact recovery. It also
reviews a saved identity through the popup, then resumes the same synthetic
conversation through both native and managed connections and verifies their
original histories and routes. Use the locally patched development candidate
described in `docs/herdr-integration.md`; this is not evidence of official
upstream acceptance or release.

Native sessions exercise the owned App Server in this fixture by default.
`TestAccountRefreshVerifiesIdentityAndReadsOfficialQuota` checks the RPC
sequence, including failed refresh and identity mismatch. Live account
evidence must be reported separately.

The owned App Server recovered both native and caller-only Magpie
conversations in isolated macOS testing. Immediately after stopping a
background pane, Herdr may briefly retain its old agent observation. Harbor
retries that specific stale observation for up to three seconds before refusing
recovery; the fixture still waits for the observation to disappear before
asserting the final state. The bounded retry is covered by bridge unit tests;
real-client timing evidence remains fixture-specific.

`query_recovery_real.py` now starts with no preinstalled Herdr integration. It
approves Harbor's scoped setup prompt, handles Codex's native hook trust review,
finishes a turn, exits with `/exit`, and recovers the exact Conversation and
context without `bind` or `reassociate`. `--preinstalled` retains the prepared
fixture path; `--skip-identity` checks that explicitly skipped setup leaves the
reference missing and stops UI recovery before confirmation. The Profile A/B gate likewise leaves scoped integration installation
to Harbor at first launch. The native gate also cancels preparation before creating a record, verifies no
terminal was opened, then re-enters the draft and exercises Prepare or Skip.
Setup tests cover approval, skip, cancellation, explicit
hooks disablement, installation failure, repeated launches and an unrelated
ambient Codex home. Missing-reference UI tests stop before confirmation; normal
identity reminders must not be rendered as list warnings.

### Enter recovery (#21, decision 1)

Build the candidate and run the popup gate with the native Codex executable and
the Herdr query candidate. The fixture uses dynamic discovery and provider ports,
an owned tmux server, and a separate Profile home and history.

```sh
python3 bridge/tests/query_recovery_real.py --enter-recovery --width 60 --height 24 \
  --binary HARBOR --herdr HERDR --magpie MAGPIE --codex NATIVE_CODEX --work-root ISOLATED_DIR
```

Repeat with `--color` at 80×24, 100×30 and 160×45 for rendered comparison.
The keyboard path checks one live row and focus from another tab, cancellation
from the existing Stop process confirmation, the blocked
reason and View old terminal action when the restored shell has foreground work,
Esc before persistence, configuration changes before Enter, exact Native history
and Profile, and the original terminal ID after recovery. It replays legacy
conflict evidence with the last reported ID from a real Codex history. The
fixture verifies an unselected Enter writes nothing and choosing Last reported
recovers that history. The 160×45 run shrinks to 60×24 and back with a target
selected. Go tests cover either choice, two-click confirmation, incomplete
evidence, same-target retry, and occupancy across evidence sources.

For real Magpie failure and retry run the Profile gate with `--recovery-review
--dynamic-discovery`. It temporarily stops the fixture-owned gateway, then
retries from the same confirmation and checks the original Profile, instance,
conversation history and restored terminal ID.

Confirmation compares the bound Profile, scoped Codex configuration and
file-backed login, plus the recorded connection and available Herdr runtime.
Recovery checks the existing Codex hook setup in the bound Profile. If it needs
preparation, the popup shows what to repair and offers Recheck.
Codex's effective provider and keyring state, Magpie group membership, and
writers outside the discoverable workspace remain client or gateway concerns.
The popup can retry failures detected before terminal handoff. Recovery readiness
inside Codex is checked by exercising the resumed history in the fixture. A
client-side error after handoff appears in the new terminal.

Add `--model-picker` to exercise the real Magpie catalog in Codex, save a model
and reasoning effort for one Harbor session, make a temporary choice in a second
session, and check the saved choice and actual request after recovery. The
fixture uses synthetic providers and separate Codex and Magpie homes.

## Responses Lite

Use Codex 0.172.0, the local Herdr query candidate and the patched Magpie
source build for the pinned version:

```sh
python3 bridge/tests/app_acceptance.py --replacement --responses-lite \
  --binary HARBOR --herdr HERDR --magpie MAGPIE --codex NATIVE_CODEX
```

This uses a loopback Responses provider with the default transport. It checks
the Options editor on four popup sizes, all three format choices, a disabled
Lite choice on a routing group, the request header, the Lite tools layout,
persisted reasoning usage and same-Conversation recovery.
Add `--responses-lite-provider-config /path/to/providers.json`
to use an explicitly authorized aihub provider. The fixture copies only that
route to its private Magpie home and checks a real shell call and retained
encrypted reasoning across recovery. Its temporary data includes test
credentials and conversation history. Remove the fixture directory after
reviewing sanitized results.

Magpie's `TestHarborResponsesLiteCatalogs` checks both catalog endpoints,
caller OAuth isolation and the Responses provider requirement.
`TestHarborResponsesLitePerRequest` checks the forwarded format and stored
provider settings for Lite and regular requests. `TestHarborResponsesLiteNativeJoined`
verifies the live catalog and Lite forwarding with real Codex and synthetic OAuth.

## Profile gates

### Codex status line

Run the protocol, token and background I/O tests, then the launch and save
regressions:

```sh
sh bridge/test-local.sh 'TestCodexStatusLine|TestEnsureIsolatedCodexStatusLineMCPStub|TestCodexStatusSnapshot|TestCodexTurnCacheTracker|TestCodexMagpieCachedQuota'
sh bridge/test-local.sh 'TestInspectHookSystemBridges|TestRepairHookBridgeCodexAndAGY|TestNewCommandClientFlagValidationAndCodexExtendedOptions|TestEditSessionCommandCLIStoppedCodexAndAGY|TestSaveSessionCodexUpdate|TestWaitForOpenedPaneReady|TestNewPaneLaunch|TestResumePane|TestRemoteCLI|TestEnterRecovery'
```

Build the current Harbor checkout and supply the native Codex executables for
both versions. The test requires Python 3 and tmux on `PATH`.

```sh
python3 -B bridge/tests/codex_statusline_real.py --binary /path/to/ah \
  --codex /path/to/0.174.0/codex --old-codex /path/to/0.172.0/codex \
  --work-root /tmp
```

Each case uses fresh home, XDG and Codex directories, an isolated tmux socket,
and a loopback model. The native 0.174.0 TUI checks `--no-daemon` and `--remote`,
footer timing through replacement of a nonregular auth path, `<N> TPS` after
two synthetic turns, the same rate across idle polls, and CJK title rendering
at four sizes plus widening from 60 to 120 columns. A separate `ah new` case
checks the isolated Profile stub, automatic title and snapshot. The 0.172.0
case verifies the Harbor selection error, rendering with a custom provider
under `inherit`, and the old renderer's
`-32602` response. The script checks socket path lengths and verifies fixture
processes exit before cleanup. The 2026-11-28 positive 0.172.0 acceptance used the
previous provider.
[Historical results](../../docs/ui-flow-audit.md#harbor-codex-会话底栏2026-11-28)

### Codex options and defaults

`TestCodexOption*` and `TestCodexWindow*` cover binding-scoped memory, Apply and
Cancel, inherited values versus `0`, argument construction and scoped usage
evidence. `TestProfileNativeCodexDefaults*` additionally uses the native client
named by `HARBOR_TEST_CODEX_BIN` to verify Codex's actual config RPC, project
precedence, stale-write refusal, a separate Profile, and comment preservation.
`TestProfileNativeCodexOptionsTriggerPostTurnCompaction` verifies that a synthetic
6,000-token turn triggers compaction at 40%, but not at 70% or 0%.

Run `app_acceptance.py --replacement --codex-options` with the executable
arguments below. It allocates its own loopback discovery address, drives the
real Herdr popup and checks saved configuration, same-Conversation Native and
Magpie routing-group recovery, two different catalog capacities, and Codex's
reported permissions, reasoning and window. It also edits the stopped Native
session and verifies the changed window on the next launch. It checks that
`/new` in a newly launched Native window keeps the options while starting a
fresh Conversation. Native uses an owned App Server and API-only Magpie uses
the ordinary CLI. No real accounts or upstream providers are used.

`TestSessionClientForegroundHandoff` uses a Python 3 PTY to check that a
managed client starts in the foreground and that Harbor regains terminal
ownership after client exit or an exec failure. The pipe-backed launch is
covered by `TestManagedCreateAcceptsPipeInput`.

The integrated candidate received maintainer-reported macOS manual acceptance on
2026-11-16. See the [acceptance record](../../docs/issues-19-20-acceptance.md).
The gates below retain their specific evidence requirements; the report does
not supply per-scenario results for the entire matrix.

For Session names and the Herdr sidebar, run `app_acceptance.py --replacement
--session-names` with the same binary arguments as above. It creates an unnamed
Session through the UI with hooks disabled, supplies a structured synthetic
response to real Codex's automatic title-generation request,
checks initial and later Codex title synchronization, starts `/new` and verifies
its generated title reaches Harbor and Unicode pane/tab labels, then exercises
explicit Harbor rename.
It asserts display naming did not create a Conversation reference. The original
`/rename`-first fixture missed the no-hook failure found during user testing.
The fixture retains an ANSI sidebar capture and checks native style settings.
This gate passed
on Linux amd64 on 2026-11-16 with Codex 0.169.0 and Herdr 0.9.5.

`TestProfileContract*`, `TestProfileDefault*`, `TestProfileUpgrade*`,
`TestProfilePage*` and `TestProfileMagpie*` cover persisted identity, default
initialization, explicit legacy review, A/B scope, cancellation/coordination,
stale results, UI selection/editing, invalid roots and Magpie capability/env guards.
The UI fake uses in-memory Profile metadata; it never resolves live paths.

Set `HARBOR_TEST_CODEX_BIN` to copied native Codex 0.169.0 to run
`TestProfileNativeCodex*` under the isolated test environment. These tests use
local synthetic upstreams and synthetic independently authored API keys. They
check actual A/B requests, history/SQLite, exact recovery, B remaining unchanged
and separately owned App Servers. They do not pass the real-account gate.

Use the maintained runner for the real UI/runtime Profile journey:

```
python3 bridge/tests/app_acceptance.py --replacement --profiles --onboarding managed --binary HARBOR --herdr HERDR --magpie MAGPIE_PROFILE_CANDIDATE --codex NATIVE_CODEX
```

This creates Profiles through the UI, explicitly authors fixture-only settings
with signed-out API connections, runs simultaneous A/B and same-Profile Conversations, and resumes
A's fixed Conversation/instance while B is selected. It then restarts the workspace and gateway and recovers both A and B while the other Profile is selected. The runner preserves all
pre-existing services. Discovery port 3425 must be exclusively available; exit 77
is a blocked gate. The fixture's credentials/settings are synthetic setup, not
product import behavior. Run the existing full-state/model-picker gates separately
and repeat the combined #19/#20 account journeys on integration. Real official
login, independently authorized saved grants and native macOS evidence remain
separate mandatory acceptance records.

## Profile account integration candidate

`TestProfileAccountsScopeAndSignedOut` uses the real Profile resolver and lock
with controlled native tool subprocesses. It checks scoped selection,
local logout without invoking native logout, non-file backend refusal,
abnormal auth files, sign-out readback, stale active-key removal, active
login refusal, lock ordering and partially applied failure.
The Existing Profile uses the Codex default file store. The removal cases
assert that no Codex process is called, the current credential file is
untouched, and partial removal exposes the real disk error and verified state.
The Accounts CLI and TUI tests cover explicit scope and confirmation,
one complete key, JSON, cancellation, retained quota and stale responses.
Other Go tests verify Herdr run ownership despite Conversation conflicts,
omission of API-only sessions and status line masking.

Package installation acceptance covers the Herdr and Magpie companions, archive
allowlisting, and saved-account-data retention on uninstall. Native Linux package checks do not establish macOS/keychain behavior.

The remaining detailed #20 validation matrix includes normal UI signed-out
managed/external Magpie turns and exact recovery, real Codex login/select/cancel, A/B real request identities, remote execution and native macOS
package journeys. Use the maintained application/package runner after integrating
#19; controlled-tool tests are not substitutes for these gates. Real disposable
account authorization and later model requests must be tested separately.

For the saved-reference recovery dead end and focus regression, run
`app_acceptance.py --replacement --profiles --recovery-review --onboarding managed`
with the same executable arguments as the Profile gate. It captures a real first
Codex turn, directly restarts Harbor, and replays only the final observation status
as unavailable in fixture-owned state. It verifies one Resume action records the
exact saved reference, a real gateway failure preserves Resume focus, and same-page
retry restores the original Magpie conversation and first-turn context. No user
state is modified; this remains synthetic-provider evidence.


`terminal_lifecycle.py --test-binary TEST_BINARY` is the isolated Linux PTY gate.
Build its opt-in production-model probe with `go test -c -o TEST_BINARY` in the
same isolated test environment. It uses a fake service, checks real shell job
control and retained search input, and compares termios before/after normal exit,
Ctrl+C, an injected model panic, and Ctrl+Z/fg. It also checks alternate-screen,
cursor, mouse and bracketed-paste cleanup sequences. This gate exercises the
production model and Bubble Tea options, not real client recovery.

`remote_workspace.py --identity-file KEY` can use a disposable SSH key for an
isolated transport fixture. Authentication remains native OpenSSH; the key is not
copied into Harbor state. Record whether the server was loopback or a separate
machine; loopback disconnect evidence does not establish physical sleep or a
cross-machine network failure.


### Codex pooled account switching (Linux, experimental)

From the bridge module, run `go test -race -count=2 -run 'TestP3|FuzzP3'`
and `python3 tests/formal/p3_model.py`. The properties include OS-level lease
races and kernel-identified synthetic peers; the [bounded model](formal/README.md)
states what it does and does not prove. Use a dedicated Profile for real-client
testing. A native gate must also check separate UUIDs/history, complete
membership, shared versus distinct generations and the account on each
member's *next request*, rather than relying only on a successful switch return.
The [feature guide](../../docs/codex-daemon-pool.md) explains opt-in, fault
containment and the private path for reviewed waits and status-line callbacks.
