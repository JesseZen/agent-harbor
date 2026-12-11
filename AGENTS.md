# Agent Harbor development

Start with [README.md](README.md) for the repository layout and development status. Read [docs/spec.md](docs/spec.md) before changing product behavior, and inspect the relevant code and tests before editing.

If `AGENTS.local.md` exists at the repository root, read it for machine-specific development constraints and the current work entry point. It is local and must not be committed. The user's current instructions take precedence over repository guidance.

## Product boundaries

- `bridge/` is the active Go module. Herdr provides terminal sessions and client capabilities; Magpie provides optional provider configuration and routing. Check the actual upstream interfaces before relying on a capability.
- **Stock clients.** Use unmodified agent-client releases (including their App Servers) through documented interfaces and hooks. Do not patch, fork, maintain a custom build of, or replace client executables to add Harbor behavior. If these interfaces cannot prove the current conversation, show it as **unverified**. See [client integration boundaries](docs/herdr-integration.md#stock-agent-client-boundary). This does not prohibit approved terminal multiplexer or gateway integrations.
- Preserve the intended conversation and connection on recovery. When identity or connection evidence is insufficient, expose the uncertainty and require an explicit choice.
- For recovery or upstream changes, read [docs/herdr-integration.md](docs/herdr-integration.md). The Herdr recovery query is a development candidate; distinguish a local patch from upstream acceptance and release.
- For Codex account switching or Magpie routing, read [docs/magpie-caller-integration.md](docs/magpie-caller-integration.md) and the experimental account section of [bridge/PACKAGE-README.md](bridge/PACKAGE-README.md). Verify current upstream behavior: caller-only preserves identity, while cross-model history adaptation and HTTP fallback differ from byte-for-byte direct transport. App Server auth refresh currently relies on an undocumented side effect.
- Agent Harbor is in development. Use the current distribution and update contracts. Preserve user-owned data when changing distribution. Add compatibility with older release channels or installers only when the user asks for it.
- Define security and isolation contracts at observable process, host-path, and network egress boundaries rather than internal upstream file parsing or UI mechanics. Keep local upstream patches (Herdr, Magpie) minimal at choke points; do not rewrite upstream internals into local file sandboxes.

## Working and validation

- Inspect Git status and worktrees first. Preserve unrelated user changes and protect credentials, conversations and private material.
- Use the [pull request workflow](README.md#submitting-changes) for protected `main`. Push a topic branch, open a PR and let `Harbor CI` gate the merge. Enable auto-merge per PR when it is ready to merge. If `main` advances, update the PR branch and check the new CI result.
- All commit messages must follow [Conventional Commits](https://www.conventionalcommits.org/). Use `feat:` for features, `fix:` for bug fixes, and `docs:` for documentation-only changes. Add a scope when it clarifies the subject.
- Match tests to the changed behavior. For runtime, packaging or acceptance work, follow [bridge/tests/README.md](bridge/tests/README.md) and use isolated homes, configuration, state, ports and processes. Do not disturb existing user-managed services.
- Run the smallest relevant local test set with `sh bridge/test-local.sh TEST_PATTERN`. Use [GitHub Actions](bridge/tests/README.md#development-checks) for the full Go suite and live upgrade acceptance.
- For changes to startup, recovery or packaging, choose acceptance for the affected path. Keep working on independent tasks while cloud checks run. Report the tested commit, the run link and the current result separately from local checks.
- For test-only runs, use **Development checks**. Publish only from a `main` commit whose own `Harbor CI` passed. If verification fails after publication, check the public install and the default install channel, then [resume the same tag](distribution/README.md#harbor-releases).
- Report what was actually tested and any missing platform, real-client or upstream evidence. Keep secrets, local state, build artifacts and private planning material out of commits.
- When a planned approach fails, report the reproduction, affected user behavior and recommended alternative promptly. Get the user's agreement before changing the workflow, supported scope or acceptance criteria. Ask for specific real-client, endpoint or account access when it is required and isolated fixtures cannot answer the question.
- Avoid spec-amplification loops: when a vague or overbroad spec phrase or review finding pushes toward sprawling upstream edits without reducing real user, credential, or network risk, stop, state the actual threat boundary, and get the user's agreement to narrow the spec instead of expanding the patch.
- Lead user updates with the result or blocker. State directly what works, what failed and what remains to verify.

## TUI changes

Before adding or changing a TUI page, follow the [Harbor TUI Design System](docs/agents/tui.md) tables for semantic color tokens, row states, layout archetypes and shared controls. Review the current [flow audit](docs/ui-flow-audit.md) and [visual review](docs/ui-visual-review.md), then verify affected pages and existing callers with tests and the documented runtime acceptance.

For component refactoring and parallel UI and service work, see the [shared component plan](docs/tui-shared-components-plan.md) and the [TUI development workflow](docs/agents/tui-development.md).

## Agent skills

### Issue tracker

For ticket creation, specification publication and issue updates, read [the GitHub tracker workflow](docs/agents/issue-tracker.md).

### Triage labels

When triaging or publishing agent-ready work, use [the configured label vocabulary](docs/agents/triage-labels.md).

### Domain docs

Before domain research or design, follow [the single-context domain documentation rules](docs/agents/domain.md).
