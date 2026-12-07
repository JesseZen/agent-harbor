# Release maintenance

The release workflow builds on native GitHub runners for macOS arm64 and Ubuntu
24.04 arm64/amd64. Its `macos_intel` input adds macOS amd64. It builds Harbor
with Go 1.26.11, downloads and verifies pinned dependencies, packages Harbor, Herdr and
Magpie with their licenses, and tests the native archive and CLI lifecycle in
isolated homes. `build-dependencies.sh` remains
available for local source builds with Rust 1.96.1, Zig 0.16.0 and Go 1.26.8.

## Bundled Herdr

Update `herdr-build.json` when changing the pinned upstream commit, patch list,
or toolchains. Local builds and the release workflow apply the listed patches
in order. A release run reuses matching binaries from `JesseZen/herdr` or
dispatches a build there and waits for the finished release. The release tag
is derived from the source commit, ordered patch checksums, native build script,
toolchain versions, and runner targets. Intel macOS uses a separate build.
Packaging verifies the manifest and SHA-256 for each binary it bundles.

Install `harbor-herdr-build.yml` as `.github/workflows/harbor-herdr-build.yml`
on `JesseZen/herdr`'s default branch. Set the `HERDR_BUILD_TOKEN` Actions
secret on `JesseZen/agent-harbor` with Actions read/write permission limited to
the fork. The fork publishes using its own repository token. A run on
Agent Harbor's `main` can publish a missing Herdr dependency and verify the
Harbor packages without publishing an Agent Harbor release. The fork only builds
from Agent Harbor commits on `main`. A branch can run package acceptance with
an already built Herdr recipe.

## Bundled Magpie

Install `fork-release.yml` at `.github/workflows/harbor-dependency.yml` on
the Magpie fork's Harbor-specific branch. Push a unique `harbor-v*` tag on the
reviewed fork commit to build the native assets. Check the successful build and
record the tag's commit and each binary's SHA-256 in `dependencies.lock`, with
one row per platform.

```text
magpie target tag fork-commit binary-sha256 caller:profiles:responses-lite:agy
```

The final column records the four patch checksums in source-build order. A
missing lock or mismatched Magpie asset fails the release.

## Harbor releases

Use small pull requests with Conventional Commit titles. The `Harbor CI` check
requires Go tests, lint and vulnerability checks. Make `Harbor CI` a required
status check from GitHub Actions on `main`. Keep up-to-date checks enabled.
The installer channel workflow also tests its generated commit before pushing
it to `main`.

When an upgrade needs user action, put a short English message in
`upgrade-notes.txt`. The package README, GitHub Release and Homebrew caveats all
use this file. Clear the file when the next release has no upgrade step.

Preview packages on a pushed branch, or publish the selected `main` commit:

```sh
# Preview only. This uploads workflow artifacts.
gh workflow run release.yml --ref my-branch
# Publish a prerelease after passing checks on this exact main commit.
gh workflow run release.yml --ref main -f publish=true
# Add the Intel macOS package to the same release.
gh workflow run release.yml --ref main -f publish=true -f macos_intel=true
```

The semantic-release commit analyzer checks for releasable changes since the
last promoted version. Its release-notes generator writes the GitHub Release
body from those commits. Harbor advances its existing `v0.1.0-dev.N` sequence
past every reserved tag, including tags from failed releases. Preview runs
can build docs-only changes. Publication requires a releasable commit.

The release job builds and tests every selected platform before tagging the
tested commit. It publishes `SHA256SUMS`, `install.sh`, `agent-harbor.rb` and the
archives as a GitHub prerelease. It verifies public installs by version on the
selected runners before it advances both the Homebrew formula and
`distribution/latest`. The promotion job tests its generated commit on a
temporary branch. It records the passing result as a `Harbor CI` commit status
on that exact SHA, with a link to the test run. GitHub evaluates this status
when the job fast-forwards the protected `main` branch.

If a public install or channel promotion fails, re-run the failed jobs on the
original workflow. To resume with the current workflow, enter the already
published tag in `promote_tag` and leave `publish` unchecked:

```sh
gh workflow run release.yml --ref main -f promote_tag=v0.1.0-dev.33
```

This verifies the existing public packages and promotes the default channel
using the current `main`. Keep published tags attached to their original
commits.

The online installer verifies the selected release's checksum file over HTTPS.
This detects corrupt or mismatched downloads; it is not an independent signature.
It stages in the installation filesystem, serializes installers with a lock,
keeps old release directories and atomically switches `current`. It never edits
shell profiles, client credentials, histories, services or workspace state.
Run `ah` after updating to migrate a recognized older workspace. Harbor checks
the generated configuration against the saved shortcuts, reloads it on the live
server and registers the plugin online. If a step fails, Harbor restores the
previous configuration and registration. Reopen the popup to use the new
version. The workspace launcher follows the script installation's verified
`current` selector. Old versions remain installed until uninstall. Uninstall does
not stop running processes.

Homebrew uses a formula in this repository's `Formula/` directory and downloads
the same archives. The formula shows Intel macOS as available when the selected
release includes an Intel archive. Explicit `--version TAG` can select an older archive. Its package installer
handles any legacy account companion included in that archive. The shared `distribution/latest` advances to
each new release. Its default installer reports when that release lacks the
machine's archive. Homebrew's lifecycle belongs to brew. Homebrew workspaces follow
the same formula's `opt` selector. Migration recognizes its generated
configuration after Homebrew cleans up the old keg. An explicit workspace
restart is still required to replace the running Herdr server. No npm wrapper
is published.
The binaries are not Apple Developer ID signed/notarized. Linux Herdr is a native
glibc build requiring glibc 2.39 or newer. Real client/account/recovery acceptance
is separate from native packaging and install/update/uninstall tests.

Local installer acceptance:

```sh
python3 bridge/tests/distribution_install.py /path/to/native/agent-harbor
python3 bridge/tests/package_install.py /path/to/native/archive.tar.gz
```

The first test serves synthetic release archives on an ephemeral loopback port;
it covers both aliases, CLI delegation, corrupt downloads leaving the current
version intact, lock/contention, foreign command refusal, update, reinstall,
retained old versions and data-preserving uninstall. No real accounts are used.
