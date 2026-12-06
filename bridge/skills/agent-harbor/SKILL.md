---
name: agent-harbor
description: "Launch and coordinate Agent Harbor (`ah`) managed AI sessions inside Herdr across Codex (Native or Magpie with Profile isolation, Responses Lite, and launch options), Antigravity CLI (`agy`, Native-only on shared OS Keychain), Claude Code (Native or Magpie API models with isolated or existing Profiles), and other Herdr-discovered native CLIs (`pi`, `opencode`, etc.). Use when asked to summon, review with, inspect, resume, stop, or coordinate Harbor-managed agent sessions."
---

# Agent Harbor (`ah`)

## Mandatory subagent routing rule

1. **Same-client routine delegation MUST prefer the client's native built-in subagents**: For routine subtasks on the **same** AI client under the same connection and permissions (e.g. Codex→Codex, AGY→AGY), **use your client's built-in subagent tool** (structured returns, no terminal capture overhead). Do **NOT** launch `ah new --pane` for lightweight same-client subtasks unless the user asks.
2. **Use `agent-harbor` (`ah new --pane`) for**:
   - **Cross-client collaboration or review** (e.g. AGY launching Codex to review, or Codex launching AGY);
   - **Same-client with a different Magpie model/routing group or isolated Profile/sandbox** unavailable to native built-in subagents;
   - **Multi-stage heavy orchestration & Context Hygiene**: splitting large work into short-lived managed sessions on clean commits (monitored via `ah context --json` to prevent auto-compaction), parallel writers in separate `git worktree`s, or user-requested visible/recoverable panes and tabs.

Always use `ah new --pane ...` instead of bare `herdr agent start` (which skips Harbor Profiles, isolation checks, launch options, and session tracking).

## Supported clients at a glance

- **Codex (`--client codex`, default)**: `--connection local` (Native, per-Profile `$CODEX_HOME`) or `--connection magpie` (Magpie models, routing groups, optional Responses Lite).
- **Antigravity CLI (`--client agy`)**: **Native-only (`--connection local`)** on shared OS Keychain (`Antigravity environment`). Magpie routing is disabled; use canonical kind `agy` (never `antigravity_cli`).
- **Claude Code (`--client claude`)**: `--connection local` (Claude settings & subscription login) or `--connection magpie --model <PROVIDER/MODEL> --yes` (verified API gateway), bound to an isolated or existing Claude Profile.
- **Other Herdr-discovered native CLIs** (`pi`, `opencode`, …): **Native-only (`--connection local`)** on a shared `existing-environment` Profile.

## Quick-start discovery & launch

Inspect live Harbor state first (never hardcode a model or provider):

```bash
ah cli status --json
ah profiles list
ah magpie status --json
ah models --json                         # Codex Magpie catalog
ah models --client agy --dir "$PWD" --json
ah models --client claude --json          # Claude Magpie API models
ah sessions --running --json             # compact live summary (--all includes archived, --full for full view)
ah sessions --dir "$PWD" --json          # fast directory filter (also --query TEXT, --client KIND, --parent ID, --limit N)
ah sessions --health needs_review --json # inspect identity/recovery blockers
ah show <SESSION_ID>                     # structured live/saved/conflict summary (--json for full view)
ah context --json [SESSION_ID]           # context usage & compaction headroom
ah accounts list --usage --json          # read-only Codex Profile accounts & live quota
```

Launch a managed pane (auto-linked under the calling Harbor session unless `--standalone` or `--parent <ID>` is passed; add `--role <label>` for `@role` tree tagging):

```bash
ah new --pane --dir "$PWD" \
  --client codex --connection magpie --model "<MODEL_ID>" \
  --name "codex-review" --role review \
  --sandbox read-only --approval never \
  --placement split --direction right --no-focus --wait --yes --json
```

Check `ready == true` before prompting (if `ready == false` or `agent_status == "blocked"`, read `--source visible` first: you may confirm a workspace-trust prompt for an explicitly authorized project/worktree path, never command permissions, logins, or unrelated paths), then send prompts via `"${herdr_bin:-herdr}" agent prompt "$pane_id" "..." --wait --timeout 300000` and read replies with `agent read`.

## Saved remote machines

Discover machines with `ah remote list --json` and check one with `ah remote status <M> --json`. Put `--machine <M>` before the Harbor subcommand to inspect or manage that machine's sessions. The returned `machine` is the immutable machine ID. Use it with `pane_id` and `herdr_bin` to address a remote pane. See [remote pane commands](references/herdr-panes-and-messaging.md#saved-remote-machines).

## Mandatory orchestration guardrails

1. **Leaf-worker anti-nesting header**: When dispatching a **leaf worker** inside an outer Harbor orchestration (omit or relax this when the user explicitly wants the pane to run its own workflow skill or subagents), start the first prompt with:
   `Work directly in this main session: do NOT invoke nested orchestration or workflow skills and do NOT spawn internal subagents.`
2. **Timeout, `blocked`, and alt-screen discipline**: On prompt timeout or `blocked`, read `"$HERDR" agent read "$pane_id" --source visible --lines 45` first. While `working`, **never** call `recent-unwrapped`, **never** resend the prompt, and **never** send `esc` (it interrupts the turn); continue waiting with `agent wait`. Only after confirming `agent_status` is `idle`/`done` **and** the visible screen shows a scrollback banner (`New activity · ↓ Back to bottom · esc`), send `agent send-keys "$pane_id" esc` to snap back to bottom before reading.
3. **`done` does not prove turn completion or success**:
   - **AGY background tasks**: When `agy` runs an async background command (e.g. `go test -race`), `herdr agent wait` may briefly return `agent_status: "done"` while `tokens.bg` is non-empty (e.g. `"⧗ 1 bg task"`) or the visible footer shows `N task(s)`. Treat non-empty `tokens.bg` as still working — keep waiting and **never** send a new prompt mid-task.
   - **Codex silent quota exit**: Codex 5h quota exhaustion silently returns `agent_status: "done"` (exit 0). Always check the visible pane for limit banners, check `quota_exhausted` in `ah sessions --running --json`, and verify real disk outputs (`git status` / `git diff`).
4. **Quota recovery requires explicit authorization**: On quota exhaustion, run read-only `ah accounts list --session <ID> --usage --json` (trust only `usage_available: true`) and ask the user whether to switch accounts or hot-swap models. **Never** run `ah accounts switch --yes` or `ah edit --restart --yes --model ...` without explicit user authorization. After an authorized switch, send `Continue` only to panes whose switch outcome is `state == "switched"`.
5. **Identity & verification boundaries**: **Never** run `ah reassociate --yes` without explicit user confirmation. **Never** blindly trust a worker's self-reported `PASS` — cross-check test script assumptions (env injections, mocks) and the real `git diff`.

## Reference guides (read on demand)

- [Multi-session orchestration playbook](references/orchestration-playbook.md) — Session decomposition, `@role` + git worktree parallelism, `ah context --json` Context Hygiene, anti-nesting templates, and orchestrator verification checklist.
- [Codex, Magpie & launch flags](references/codex-and-magpie.md) — Codex and Claude Magpie routing, Responses Lite, examples, and all common + Codex flags (`--role`, `--standalone`, `--parent`, `--recovery-setup`, `--context-window`, sandbox/approval/compaction).
- [Antigravity CLI (`agy`), Claude Code & other native CLIs](references/antigravity-cli.md) — AGY effort suffixes and `--permission-mode`, Claude Native Profile selection, `--recovery-setup`, and neutral Herdr-discovered clients.
- [Herdr pane layouts, prompting & `send-keys`](references/herdr-panes-and-messaging.md) — Background tabs, splits, parallel fan-out, timeout/`blocked`/alt-screen recovery steps, `pane zoom`/`move`, `agent send-keys`, and `pane send-text`.
- [Edit, restart, resume, accounts, stop & boundaries](references/edit-resume-and-stop.md) — `ah show`, `ah context`, `ah reassociate`, `ah accounts`, `ah edit` (`--restart --yes`), `ah resume --pane`, `ah stop-session --yes`, and safety boundaries.
