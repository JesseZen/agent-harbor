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

Use small pull requests with Conventional Commit titles. `main` requires the
GitHub Actions `Harbor CI` check, which includes Go tests, lint and vulnerability
scans. Release jobs read the tested `main` commit and never write to it.

```sh
# Preview packages on a pushed branch.
gh workflow run release.yml --ref my-branch
# Package and publish the current main commit after its CI passes.
gh workflow run release.yml --ref main -f publish=true
# Include Intel macOS when that native archive is needed.
gh workflow run release.yml --ref main -f publish=true -f macos_intel=true
```

The semantic-release plugins generate notes from the last verified release to
the selected commit. Harbor increments `v0.1.0-dev.N` past reserved tags. The
workflow tests every selected package, tags the tested commit, and uploads the
archives, `SHA256SUMS`, `VERSION`, and `install.sh` to GitHub Releases. After
the public package checks pass, it updates `latest` on the independent
`release-channel` branch. The installer, `ah update`, and remote installs
follow that file. The workflow checks the public default installer again
after promotion.

If publishing succeeds and public verification or promotion fails, re-run the
failed jobs or resume the same public release with the current workflow. Keep
published tags attached to their original commits.

```sh
gh workflow run release.yml --ref main -f promote_tag=v0.1.0-dev.34
```

When a source change requires an extra step after upgrading, put the instruction
in `upgrade-notes.txt` so it travels with the package and release notes.

### Version notices

Edit [notices.json](https://github.com/JesseZen/agent-harbor/blob/release-channel/notices.json)
on `release-channel` to send a message to one or more installed versions. No
new build is required. Use one entry per exact release tag. `required` shows
“Upgrade required” and needs a newer published `upgrade_to` tag. `advisory`
shows a version notice and accepts an optional `upgrade_to`.

```json
{
  "schema": 1,
  "notices": {
    "v0.1.0-dev.34": {
      "level": "required",
      "message": "This build has a remote install bug. Upgrade before installing on a remote machine.",
      "upgrade_to": "v0.1.0-dev.35"
    }
  }
}
```

Sessions checks the feed in the background when the popup opens. `!` opens the
reason and update command. `ah version --check` reads the same notice and shows
the latest verified version. Clearing a notice on the branch clears it for
future checks. Announcements never install packages by themselves.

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

The official script is the development installer. Use `ah update` and
`ah uninstall` to manage its packages. Installation and updates follow the verified
release in the development channel. The installer reports when that release
lacks your architecture.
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
