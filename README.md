# Agent Harbor

Agent Harbor manages AI CLI sessions in Herdr and connects them to either a client's native configuration or a selected Magpie model or routing group. Herdr owns terminal sessions and client discovery; Magpie owns provider configuration and routing.

## Development status

This repository contains an **experimental development candidate**, not a supported release. Exact conversation recovery relies on a local Herdr query patch which has not been submitted to, accepted by, or released by Herdr. See [Herdr integration](docs/herdr-integration.md). Earlier native macOS arm64 and Linux amd64 candidate acceptance used isolated real clients, real Magpie and simulated providers. The new Profile runtime has Linux amd64 evidence with Codex 0.169.0; its native macOS, remote and real-account gates remain open. Other architectures have build/package evidence only. Future behavior and client compatibility may change.

The integrated #19/#20 candidate passed maintainer-reported manual acceptance on
macOS on 2026-11-16. See the [acceptance record](docs/issues-19-20-acceptance.md)
for its scope and the separate validation requirements.

## Install and update

Native packages are published on [GitHub Releases](https://github.com/JesseZen/agent-harbor/releases)
for macOS arm64 and Linux arm64/amd64. Selected releases may also include a
macOS Intel package. These development candidates include patched Herdr and
Magpie. Install the Codex CLI separately (native or official npm installation).
Harbor uses [unmodified agent clients and their App Servers](docs/herdr-integration.md#stock-agent-client-boundary).
Linux requires glibc 2.39+ (for example Ubuntu 24.04); Alpine/musl is not supported
by these packages. macOS packages are not Apple notarized.

```sh
curl -fsSL https://raw.githubusercontent.com/JesseZen/agent-harbor/main/distribution/install.sh -o /tmp/install-agent-harbor.sh
sh /tmp/install-agent-harbor.sh
export PATH="$HOME/.local/bin:$PATH"
ah
# agent-harbor is the same command
ah update
# ah uninstall
```

Add the PATH setting to your shell profile for future terminals. The installer
needs curl and tar; it does not need Go, Rust, Node or sudo. It supports
`--prefix ABSOLUTE_PATH` and `--bin-dir ABSOLUTE_PATH`. Installation, updates,
and remote setup use the same verified release from the development channel.
Both command names must be free on first install. The default prefix is
`~/.local/share/agent-harbor`; commands go in `~/.local/bin`.
Updates retain previous executables. Run `ah` after updating to migrate a
recognized workspace's popup commands and plugin registration online. Close and
reopen the popup to use the new version. Restart a workspace explicitly when
you want to replace its running Herdr server. Uninstall keeps accounts,
conversations, configuration, package ownership metadata, licenses and added
files. Reinstall uses the same retained client data.

Run `ah version --check` to see the latest verified version and any notice for
your installed version. The Sessions popup also shows matching release notices.
See [release maintenance](distribution/README.md).

## Submitting changes

Send changes to protected `main` through a pull request. Start new work on a
branch from the latest `origin/main`.

```sh
git fetch origin
git switch -c feat/agy-statusline origin/main
```

If your commits are already on local `main`, run
`git switch -c feat/agy-statusline` from there to carry them onto the new branch.
Review `git log --oneline origin/main..HEAD` before publishing. For a batch of
unrelated changes, you can push the whole batch to `integration/dev-batch` and
open focused PRs from fresh branches based on `origin/main`. One coherent change
can go in a single PR with many commits.

After committing and running the relevant local tests, push the branch and open
a PR targeting `main`.

```sh
git push -u origin HEAD
gh pr create --base main --fill
```

GitHub runs **Development checks** for the PR. When the PR is ready to merge,
choose **Enable auto-merge** on GitHub or run `gh pr merge --auto --squash` from
the PR branch. The repository allows auto-merge on a per-PR basis. You can also
merge manually once the required `Harbor CI` check passes.

If another PR merges first, `main` may advance past your branch even when the
changes touch different files. Use **Update branch** on GitHub or merge the
latest `origin/main` into your PR branch and push it. Resolve any conflicts
before pushing. Auto-merge waits for the updated branch and a passing
`Harbor CI`. For dependent changes, merge the prerequisite PR first, then
update the dependent branch.

After a merge, `git fetch origin` refreshes your local `origin/main`. GitHub
runs **Development checks** on the merged commit. Publishing a release is a
separate manual workflow and requires that commit's own `Harbor CI` to pass.
See [development checks](bridge/tests/README.md#development-checks) and the
[release workflow](distribution/README.md#harbor-releases).

## Code and testing

The active Go module is in `bridge/`. Go 1.26 is required. Run the tests relevant
to your change locally, for example
`sh bridge/test-local.sh 'TestAGYStatusLine'`. The helper uses isolated test homes
and reuses Go's build and module caches. GitHub Actions runs the full Go suite
and the scheduled live upgrade checks. See [development checks](bridge/tests/README.md#development-checks).
Product runtime and packaging require Herdr, Magpie and a supported native client.

Run `./bridge/dev-run.sh` for an empty interactive UI preview. `--demo` loads
sample data, and `--mock FILE` loads synthetic Sessions and Codex accounts from
a JSON file. The preview uses a temporary environment and a test-only service.
See [the walkthrough guide](bridge/tests/README.md#interactive-tui-walkthrough)
for the fixture format.

Run `./bridge/dev-run.sh --workspace` for a real development workspace.
On first use, the developer scripts copy the active official package into a
separate directory for the current Git worktree. Each worktree has its own
package and Harbor state under
`${XDG_STATE_HOME:-$HOME/.local/state}/agent-harbor-dev`.
Use `--workspace-path` to find that state directory. See the
[developer script guide](bridge/tests/README.md#developer-scripts) for
cleanup and testing both scripts.
Opening the development workspace refreshes opted-in Codex session names.
Running pane observers keep their current code. To use a prepared development
package and its workspace, set `AGENT_HARBOR_DEV_COMPANION_DIR` and
`AGENT_HARBOR_BRIDGE_HOME`.

Run `./bridge/dev-herdr.sh` or `./bridge/dev-magpie.sh` to rebuild a companion
with the pinned upstream source and Harbor patches in the same development
package. Build caches are under `${XDG_CACHE_HOME:-$HOME/.cache}/agent-harbor`.
Restart the development client or gateway to load its new executable.

Run `./bridge/dev-run-live.sh` to replace the active official installation's
Harbor binary with a local build. It prints the destination and requires an
interactive `y` before building or changing the installation. New Harbor
processes use that binary with your regular workspace and accounts. Return to
the saved release binary with `./bridge/dev-run-live.sh --restore` before
reinstalling the same release.

Start here when working on the project:

- [Product outline](docs/spec.md) and [glossary](docs/glossary.md): intended behavior and terminology.
- [Codex and Magpie architecture](docs/magpie-codex-architecture.md) and [coordination spec](docs/magpie-codex-coordination-spec.md): login-preserving integration targets and the boundaries for the development candidate. The Magpie caller-only patch and account refresh are experimental and are not upstream releases.
- [Profile service contract](docs/profile-contract.md): workspace identity, scoped client environments, shared Magpie boundaries and current acceptance limits.
- [Herdr integration](docs/herdr-integration.md): the upstream boundary and candidate recovery patch.
- [Sessions workbench](docs/sessions-workbench.md): layout presets, shared filters and organization, read-only preview and reviewed record removal.
- [Remote workspaces](docs/remote-workspaces.md): native Herdr machine connections and server-owned Harbor sessions.
- [Development candidate guide](bridge/PACKAGE-README.md): packaging and usage of the candidate.
- [Acceptance guide](bridge/tests/README.md): tests and isolated runtime acceptance.
- [Agent instructions](AGENTS.md): project guidance for coding agents. An optional, untracked `AGENTS.local.md` and `.agents.local/` directory can hold machine-specific guidance and documents.

This snapshot replaces a previous product direction. The former Core, TUI and launcher are not part of this product.

## License

Agent Harbor is available under the [MIT License](LICENSE). Bundled dependencies and Herdr's separately licensed patch have their own notices in [bridge/licenses](bridge/licenses/).
