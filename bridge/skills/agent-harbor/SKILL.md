---
name: agent-harbor
description: "Launch and coordinate Agent Harbor (`ah`) managed AI sessions inside Herdr across Codex (Native or Magpie with Profile isolation, Responses Lite, and launch options), Antigravity CLI (`agy`, Native-only on shared OS Keychain), Claude Code (Native or Magpie API models with isolated or existing Profiles), and other Herdr-discovered native CLIs (`pi`, `opencode`, etc.). Use when asked to summon, review with, inspect, resume, stop, or coordinate Harbor-managed agent sessions."
---

# Agent Harbor (`ah`)

## Mandatory subagent routing rule

1. **Same-client routine delegation MUST prefer the client's native built-in subagents**: When delegating subtasks to the **same** AI client under the same connection and permissions (e.g. Codex→Codex, AGY→AGY), **always use your client's built-in subagent tool** (structured return values, no terminal capture truncation or extra pane overhead). Do **NOT** launch `ah new --pane` for routine same-client subtasks unless the user explicitly asks.
2. **Use `agent-harbor` (`ah new --pane`) only for**:
   - **Cross-client collaboration or review** (e.g. AGY launching Codex to review, or Codex launching AGY);
   - **Same-client with a different Magpie model/routing group or isolated Profile/sandbox** unavailable to native built-in subagents;
   - **Visible or persistent Herdr panes/tabs** explicitly requested by the user for live observation, takeover, or independent recovery history.

When creating a Harbor-managed session, **always use `ah new --pane ...`** instead of bare `herdr agent start` (which skips Harbor Profiles, isolation checks, launch options, and session tracking).

## Supported clients at a glance

- **Codex (`--client codex`, default)**: `--connection local` (Native, per-Profile `$CODEX_HOME`) or `--connection magpie` (Magpie models, routing groups, optional Responses Lite).
- **Antigravity CLI (`--client agy`)**: **Native-only (`--connection local`)** on shared OS Keychain (`Antigravity environment`). Magpie routing is disabled; use canonical kind `agy` (never `antigravity_cli`).
- **Claude Code (`--client claude`)**: Use `--connection local` for Claude settings and subscription login, or `--connection magpie --model <PROVIDER/MODEL> --yes` for a verified API gateway. Both use a bound isolated or existing Claude Profile.
- **Other Herdr-discovered native CLIs** (`pi`, `opencode`, …): **Native-only (`--connection local`)** on a shared `existing-environment` Profile.

## Quick-start discovery & launch

Inspect live Harbor state first (never assume a hardcoded model or provider):

```bash
ah cli status --json
ah profiles list
ah magpie status --json
ah models --json                         # Codex Magpie catalog
ah models --client agy --dir "$PWD" --json
ah models --client claude --json          # Claude Magpie API models
ah sessions --json
ah context --json                        # current session context usage & compaction headroom
```

Launch a managed pane (automatically linked under the calling Harbor session unless `--standalone` or `--parent <ID>` is passed; add `--role <label>` for `@role` tree tagging):

```bash
ah new --pane --dir "$PWD" \
  --client codex --connection magpie --model "<MODEL_ID>" \
  --name "codex-review" --role review \
  --sandbox read-only --approval never \
  --placement split --direction right --no-focus --wait --yes --json
```

Then check `ready == true` (if `agent_status == "blocked"`, inspect with `agent read` first: you may confirm a workspace-trust prompt for a project/worktree path the user explicitly authorized, but never auto-approve command permissions, logins, or unrelated paths), send prompts via `"${herdr_bin:-herdr}" agent prompt "$pane_id" "..." --wait --timeout 300000`, and read with `agent read "$pane_id" --source recent-unwrapped --lines 200`.

## Reference guides (read on demand)

- [Codex, Magpie & launch flags](references/codex-and-magpie.md) — Codex and Claude Magpie routing, Responses Lite, examples, and all common + Codex flags (`--role`, `--standalone`, `--parent`, `--recovery-setup`, `--context-window`, sandbox/approval/compaction).
- [Antigravity CLI (`agy`), Claude Code & other native CLIs](references/antigravity-cli.md) — AGY effort suffixes and `--permission-mode`, Claude Native Profile selection, `--recovery-setup`, and neutral Herdr-discovered clients.
- [Herdr pane layouts, prompting & `send-keys`](references/herdr-panes-and-messaging.md) — Background tabs, splits, parallel fan-out, `pane zoom`/`move`, `agent prompt`/`read`, `agent send-keys`, `pane send-text`, and TUI reply workarounds.
- [Edit, restart, resume, stop & boundaries](references/edit-resume-and-stop.md) — `ah context`, `ah edit` (`--restart --yes`), `ah resume --pane`, `ah stop-session --yes`, and safety/hygiene boundaries.
