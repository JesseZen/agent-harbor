# Herdr Pane Layouts, Prompting & `send-keys`

## Layouts, background tabs, multi-agent fan-out, and hiding panes

Choose the layout that fits the task while keeping user focus undisturbed (`--no-focus`):

- **Background tab (silent / out of sight)**: use `--placement tab --no-focus`. Ideal when the user wants background work without shrinking the current terminal, or when launching multiple agents in parallel.
- **Single side split**: use `--placement split --direction right --no-focus` (or `--direction down`).
- **Stacked column on the right**: open the first pane with `--placement split --direction right --no-focus` to get `pane_1`, then stack additional panes underneath it with `--placement split --direction down --target-pane "$pane_1" --no-focus` (and chain `--target-pane "$pane_2"` as needed).
- **Multiple agents in parallel**: invoke `ah new --pane --dir "$PWD" --client <CLIENT> [--connection magpie --model <MODEL_ID> --yes] --placement tab --no-focus --wait --json` once per agent to collect distinct `pane_id` values, submit prompts concurrently with `"$HERDR" agent prompt "$pane_id" ... --wait`, verify `agent_status`, and collect results with `agent read`. Prefer `--placement tab` over repeated splits for 3+ agents.
- **Temporarily hide or reorganize split panes**: Herdr does not fold splits into a strip, but you can hide neighbor splits while keeping them running with `"$herdr_bin" pane zoom` on the primary pane (run again to unzoom), or move a split pane to another tab with `"$herdr_bin" pane move`.

## Send prompts, handle timeouts/`blocked`, and read results safely

Parse `pane_id`, `ready`, `agent_status`, and `herdr_bin` from the JSON returned by `ah new` or `ah resume`. If `herdr_bin` is omitted or empty, fall back to `herdr` on `PATH` (when `HERDR_ENV=1`).

Always check `ready == true` before prompting. If `ready == false` or `agent_status == "blocked"`, inspect the **visible** pane first (`--source visible`): you may confirm a workspace-trust prompt for a project or worktree directory the user explicitly authorized, but never auto-approve command permissions, logins, or trust prompts for unrelated paths:

```bash
HERDR="${herdr_bin:-herdr}"

# 1. Inspect if ready=false, agent_status="blocked", or prompt --wait timed out:
"$HERDR" agent read "$pane_id" --source visible --lines 45

# 2. Submit the task (for a leaf worker in an outer orchestration, prefix with the anti-nesting header; omit if the user wants it to run its own workflow skill) and wait:
"$HERDR" agent prompt "$pane_id" "Work directly in this main session: do NOT invoke nested orchestration or workflow skills and do NOT spawn internal subagents.

Review the uncommitted diff in this repo and report actionable findings." --wait --timeout 300000

# 3. If prompt --wait times out (exit 1) while the agent is still working:
#    - NEVER call --source recent-unwrapped while working (fails with agent_not_idle and can scroll alt-screen off bottom).
#    - NEVER resend the prompt and NEVER send `esc` while working (esc interrupts the active turn!).
#    - Inspect progress with --source visible and continue waiting with agent wait:
"$HERDR" agent read "$pane_id" --source visible --lines 45
"$HERDR" agent wait "$pane_id" --timeout 600000

# 4. After agent_status reports "idle" or "done" (NOT "working" or "blocked"):
#    - For `--client agy`: check `tokens.bg` in the JSON from `agent wait` (or check the
#      visible bottom bar for `N task(s)`). If `tokens.bg` is non-empty (e.g. `"⧗ 1 bg task"`),
#      AGY is waiting for an internal background command to wake its next sub-turn — do NOT
#      treat the turn as finished and do NOT send a new prompt yet; wait until `tokens.bg` clears.
#    - Inspect visible first. If Codex alt-screen shows the scrollback banner
#      (`New activity · ↓ Back to bottom · esc`), snap back to bottom with `esc` first:
"$HERDR" agent read "$pane_id" --source visible --lines 45
# Only if idle/done AND scrolled off bottom:
"$HERDR" agent send-keys "$pane_id" esc
"$HERDR" agent read "$pane_id" --source recent-unwrapped --lines 200
```

To coordinate with an **already running** Harbor session (only when the user asks to reuse or talk to it), discover its `herdr_pane` and live state via `ah sessions --running --json` (or `"$HERDR" agent list`), confirm it is `idle`/`done` (not `working` or `blocked`), and use `"$HERDR" agent prompt <PANE_ID> ... --wait` + `agent read`. Because Herdr exposes pane-to-pane prompting without a built-in shared message bus, multi-turn exchanges between two agents work best as a request/reply loop driven by one coordinator (or by telling the peer your own `$HERDR_PANE_ID` / a shared temporary Markdown file for long replies).

## Saved remote machines

```bash
ah remote list --json
ah remote status "$M" --json
ah --machine "$M" sessions --running --json
ah --machine "$M" show --json "$session_id"
ah --machine "$M" context --json "$session_id"
ah --machine "$M" new --pane --dir "$remote_dir" --placement tab --no-focus --wait --json
ah --machine "$M" resume --pane --placement tab --no-focus --wait --yes --json "$session_id"
ah --machine "$M" stop-session --yes --json "$session_id"
ah --machine "$M" update
```

Use the saved machine label or ID for `M` and an absolute path on that server for `remote_dir`. Pass explicit confirmation flags when required and `--recovery-setup prepare|skip` when a new session needs a recovery hook choice. The remote `update` command applies to script installations. For Homebrew, run `brew upgrade agent-harbor` on the server.

Use the launch response's `machine` (the immutable machine ID), `pane_id` and `herdr_bin` to address the pane. If `herdr_bin` is empty, open the updated Harbor on your local machine to refresh its Herdr wrapper.

```bash
"$herdr_bin" --machine "$machine" agent read "$pane_id" --source visible --lines 45
"$herdr_bin" --machine "$machine" agent prompt "$pane_id" "$prompt" --wait --timeout 300000
"$herdr_bin" --machine "$machine" agent wait "$pane_id" --timeout 600000
"$herdr_bin" --machine "$machine" agent send-keys "$pane_id" esc
```

Apply the same readiness, interruption, and approval rules as for local panes. For an older remote Harbor installation, upgrade it on the server to enable `ah --machine`; existing `herdr --machine "$M" ...` commands work without that Harbor upgrade.

## Sending logical keys and interrupting a peer agent

When you need terminal-level control over another running agent pane (for example, intentionally interrupting an off-track generation or inspecting the live screen), use Herdr's native key and screen commands directly rather than wrapping them:

```bash
# Intentionally interrupt a working agent cleanly (use `esc` or `ctrl+c`), then inspect its viewport:
"$HERDR" agent send-keys "$pane_id" esc
"$HERDR" agent read "$pane_id" --source visible --lines 40

# Send explicit keys (`enter`, `esc`, `ctrl+c`, etc.) or raw text to a pane when genuinely needed:
"$HERDR" agent send-keys "$pane_id" enter
"$HERDR" pane send-text "$pane_id" "literal text"
```

Keep these boundaries when using `send-keys`:
- **Do not drive interactive client menus (such as `/model` or `/permissions`) via simulated keystrokes** to change model, reasoning, or sandbox settings — use `ah edit` instead, which validates options, keeps Harbor metadata in sync, and handles startup-level flags reliably.
- **Never send `enter` or keys to approve login, command-permission, or unrelated trust prompts** when `agent_status` is `blocked`; read the visible pane and ask the user. Exception: if the visible screen is specifically a workspace-trust prompt for the exact project or worktree directory the user explicitly asked you to launch in, you may confirm it after verifying the displayed path.

If the agent is in an alternate-screen TUI and a long reply scrolled beyond `recent-unwrapped`, ask it in a follow-up prompt to write its full reply to a temporary Markdown file and return the path, then read that file directly.
