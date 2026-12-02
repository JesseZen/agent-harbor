# Multi-Session Orchestration Playbook

Use this playbook when coordinating multi-stage implementation, verification, and independent review across short-lived Harbor-managed sessions (`ah new --pane`).

## 1. Session decomposition & worktree parallelism

- **Keep tightly coupled edits in one session**: Code that co-evolves shared structs, interfaces, and persistence formats belongs in the same worker session so interfaces do not drift mid-change.
- **Split decoupled stages into clean, short-lived sessions**: Separate distinct concerns with `--role` tags for clear Sessions-tree visibility:
  - `@sync` — branch/baseline alignment and conflict resolution
  - `@core` — backend/CLI service implementation and unit tests
  - `@tui` — UI layout changes and multi-size viewport checks
  - `@e2e` — end-to-end acceptance scripts and isolated runtime checks
  - `@review` — read-only (`--sandbox read-only`) independent specification or implementation review
- **Parallel writers require separate git worktrees**: Never run two writing sessions concurrently in the same working directory. Give each parallel writer its own `git worktree` and branch, and prefer `--placement tab --no-focus` when running 3+ panes.
- **Sandbox & permission choices for worktree writers vs. reviewers**:
  - **Reviewers (`@review`)**: Always lock to read-only (`--sandbox read-only --approval never` on Codex; `--permission-mode plan` on AGY).
  - **Worktree writers (`@core`, `@tui`, `@e2e`)**: Codex `--sandbox workspace-write` keeps `.git/worktrees/<name>` read-only (blocking `git commit` `index.lock`) and blocks loopback port `bind()` (`httptest.NewServer`). When the user authorizes unattended full-access writers (`--sandbox danger-full-access --approval never` on Codex; `--permission-mode auto --dangerously-skip-permissions` on AGY), enforce boundaries in the prompt (edit only the assigned worktree, run Go tests through `sh bridge/test-local.sh` with isolated `HOME`/`XDG`, never run bare `ah stop`) and recycle finished sessions with `ah stop-session --yes`. If running Codex under `workspace-write`, instruct it in the prompt to leave clean formatted edits in the worktree for the orchestrator to review and commit (instead of building temporary git bundles) and prefer shell/stdio stubs over TCP listeners.
- **Concurrent multi-account Codex workers (across isolated Profiles)**: Each isolated Codex Profile has its own `$CODEX_HOME`, file credential store, and idle/switch lock, so separate isolated Profiles can run different Codex accounts in parallel without competing for the same 5h quota or blocking each other's account switches. When the user explicitly authorizes which isolated Profiles to use, inspect each with `ah profiles list` and `ah accounts list --profile <ID> --usage --json` and pass distinct `--profile <ID>` values to parallel `ah new --pane` calls. Never silently pick across unapproved Profiles (they may separate personal and work accounts).

## 2. Context Hygiene & preventing mid-task auto-compaction

Long-lived worker sessions accumulate file reads, build errors, and full test logs until the client triggers mid-task **auto-compaction**, which degrades recall of spec edge cases and exact line numbers.

1. **Monitor headroom at every commit checkpoint**:
   ```bash
   ah context --json <SESSION_ID>
   ```
   Inspect `used_of_limit_percentage` (distance to `effective_limit_tokens`, which accounts for `auto_compact_setting` or `context_window_tokens`).
2. **Apply proactive recycle thresholds**:
   - **Soft threshold (~60%)**: Finish the current logical milestone, make a clean commit, stop the worker (`ah stop-session --yes --json <SESSION_ID>`), and start the next stage in a fresh session pointing at the new commit SHA + spec path.
   - **Hard threshold (~75–80%)**: Do not start another large subtask in the same session; checkpoint/commit immediately and recycle before auto-compaction fires.
3. **Pass pointers, not transcripts**: Brief the new session with the spec path, target commit SHA, file scope, and acceptance criteria so the model reads clean disk state instead of inheriting stale terminal logs.

## 3. Leaf-worker anti-nesting prompt templates

Managed panes load the user's installed global and project skills. When an outer Harbor coordinator is already handling planning, implementation splitting, or independent review, an unconstrained leaf worker may trigger its own orchestration/review workflow skills and spawn internal subagents (duplicating outer review and multiplying quota usage).

For **leaf workers** in a Harbor orchestration, prepend the generic anti-nesting guardrail to the first prompt. **Exception**: if the user explicitly asks the managed pane to run a specific skill or act as an autonomous sub-coordinator, omit this restriction (or name the specific skill(s) you want it to use):

- **Implementer / fixer**:
  > `Work directly in this main session: do NOT invoke nested orchestration or workflow skills and do NOT spawn internal subagents.`
  > Implement `<scope>` in `<worktree>` per `<spec-path>`, run targeted tests in an isolated temp environment, commit cleanly, and report commit SHA + test evidence.
- **Read-only reviewer (`--sandbox read-only`)**:
  > `Work directly in this main session: do NOT invoke nested orchestration or workflow skills and do NOT spawn internal subagents.`
  > Review `<diff-or-spec>` strictly for real bugs, regressions, edge cases, and security/isolation gaps; return prioritized P0/P1/P2 findings with file/line references.
- **E2E verifier**:
  > `Work directly in this main session: do NOT invoke nested orchestration or workflow skills and do NOT spawn internal subagents.`
  > Run isolated verification without injecting non-production environment overrides that hide external-terminal bugs; report exact commands, exit codes, and any assumptions made.

## 4. Orchestrator verification checklist

Never treat a worker's self-reported `PASS` as sufficient proof:

1. **Inspect actual disk state**: Verify commit SHA, `git status --short`, and `git diff --stat` / real diff hunks before advancing stages or merging.
2. **Audit test harness assumptions**: Watch for shortcuts hidden in worker notes or scripts (for example, injecting `HERDR_BIN_PATH` or stubbing paths that real external-terminal runs do not have). Re-run critical paths with clean `env -i` isolation when in doubt.
3. **Verify completion vs. silent quota exit**: Before reading a `done` worker's summary as finished, confirm no usage-limit banner appeared on the visible screen and `quota_exhausted` is not `true` in `ah sessions --running --json`.
4. **Clean up finished leaf sessions**: Once a worker's commit or review is collected and verified, recycle it with `ah stop-session --yes --json <SESSION_ID>` so tabs and panes stay tidy.
