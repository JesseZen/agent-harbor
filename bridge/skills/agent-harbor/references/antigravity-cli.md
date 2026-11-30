# Antigravity CLI (`agy`) & Other Native CLIs

## Antigravity CLI (`--client agy`) boundaries

- **Native-only (`--connection local`)** on the default shared OS Keychain environment (`Antigravity environment`).
- Magpie routing is disabled for `agy`, and Magpie Antigravity provider routes are blocked.
- Always use canonical client kind `agy` (never `antigravity_cli`).

## Model discovery

```bash
ah models --client agy --dir "$PWD" --json
ah models --client agy --dir "$PWD" --refresh --json   # Bypass 24h local cache
```

Choose `<AGY_MODEL_ID>` from the JSON output, or omit `--model` to inherit the client default. Only pass `--effort` with base model IDs that do not already embed an effort suffix (e.g. omit `--effort` when using `gemini-4-neon-high`, or match the embedded suffix).

## First-time recovery setup & launch example

On first use before Herdr's AGY hooks are installed, pass `--recovery-setup prepare` (modifies shared `~/.gemini/config` and requires `python3`) or `--recovery-setup skip`. Avoid `--dangerously-skip-permissions` unless the user explicitly asks for it, because it persists on the session and reapplies on resume:

```bash
ah new --pane --dir "$PWD" \
  --client agy \
  --name "agy-review" \
  --model "<AGY_MODEL_ID>" \
  --permission-mode plan \
  --sandbox on \
  --placement split --direction right \
  --no-focus --wait --json
```

## Antigravity CLI flags (`--client agy`, Native-only)

- `--model ID`: AGY model ID (from `ah models --client agy --json`; if the ID embeds an effort suffix like `-high`, omit `--effort` or match it).
- `--effort LEVEL` (alias `--reasoning`): `low`, `medium`, `high`, `xhigh`, or `max`.
- `--permission-mode MODE`: `accept-edits`, `auto`, or `plan` (do not use `--mode`, which is a legacy alias for `--connection`).
- `--sandbox inherit|on`: `inherit` (default) or `on` (passes `--sandbox`; explicit `off` is not supported by `agy`).
- `--dangerously-skip-permissions` (alias `--skip-permissions`): bypass AGY permission prompts (**persisted on the session and reapplied on resume**; only use when explicitly requested).
- `--auto-compact LIMIT`: positive token count (`700000`), K/M shorthand (`800K`, `0.5M`), or percentage (`1%`–`100%`, e.g. `80%`).
- `--add-dir PATH`: repeatable clean absolute additional directory (`--add-dir`).
- `--status-line inherit|harbor`: inherit AGY status line or enable Harbor's AGY status line.

## Other Herdr-discovered native CLIs (`claude`, `pi`, `opencode`, …)

Check `ah cli status --json` and Herdr `integration.list` for discovered clients. Neutral clients are **Native-only (`--connection local`)** on a shared `existing-environment` Profile, without Codex/AGY-specific launch flags. Pass `--profile <EXISTING_PROFILE_ID>` from `ah profiles list` if your selected Profile is isolated:

```bash
ah new --pane --dir "$PWD" \
  --client claude \
  --profile "<EXISTING_PROFILE_ID>" \
  --name "claude-task" \
  --placement tab \
  --no-focus --wait --json
```
