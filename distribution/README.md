# Release maintenance

The release workflow builds on native GitHub runners for macOS arm64 and Ubuntu
24.04 arm64/amd64. Its `macos_intel` input adds macOS amd64. It builds Harbor
with Go 1.26.8, downloads and verifies pinned dependencies, packages all four
executables and licenses, and tests the native
package and CLI lifecycle in isolated homes. `build-dependencies.sh` remains
available for local source builds with Rust 1.96.1, Zig 0.16.0 and Go 1.26.8.

## Fork-built dependencies

`fork-release.yml` is the workflow for `JesseZen/herdr` and `JesseZen/magpie`.
Install it at `.github/workflows/harbor-dependency.yml` on each fork's
Harbor-specific branch, based on the exact upstream commit in
`build-dependencies.sh`, with the corresponding patches applied in order.
Keep unrelated upstream workflows off the Harbor release branch if they would
also trigger on the new tags. A push to `harbor-candidate` runs the Intel-only
diagnostic on Herdr and all four builds on Magpie, without publishing. To run
a manual diagnostic, the workflow must also exist on the fork's default branch.
Select the patched ref and set
`intel_only=true` for Herdr. Download `intel-zig-samples` from the run to
inspect Zig stacks and compare them with the logged CPU and elapsed times.
The diagnostic does not publish a release.

Push a unique `harbor-v*` tag on each reviewed fork commit to build the four
native assets. Check the successful build and the tag's resolved commit before
recording the SHA256 of each downloaded binary. Add `dependencies.lock` only
when both releases are complete, with one space-separated row per dependency
and target:

```text
dependency target tag fork-commit binary-sha256 first-patch-sha256:second-patch-sha256[:third-patch-sha256]
```

The last column records the patched inputs in source-build order. Magpie
`harbor-v2` uses upstream `v0.1.4786` with caller-only forwarding, Profile
isolation and Responses Lite. Record new fork assets that match all three
patches before running the prebuilt release. On Harbor, first dispatch the release workflow on an
untagged ref containing the lock and verify the selected package/install jobs.
Harbor does not compile dependencies during release builds. A missing lock or
mismatched asset fails the run; it does not trigger a source rebuild.

## Harbor releases

Before tagging, update `release-notes.md` and set `upgrade-notes.txt` to a short
English message with any action users should take after upgrading. If no action
is needed, leave `upgrade-notes.txt` empty. GitHub adds this message to the release
description, Homebrew puts it in the formula caveats, and `ah update` reads it
from the checksum-verified package README after a successful upgrade. Both
terminal paths link to the release. Homebrew highlights the setup and upgrade
headings according to its terminal color settings. These notices do not inspect or restart
processes. An installed updater from before this feature can still install the
new archive; it starts showing notices on subsequent updates.

To publish a development candidate, commit changes, push a new unique `v0.*`
tag on that commit, and dispatch the release workflow on that tag. For example:

```sh
gh workflow run release.yml --ref v0.1.0-dev.19
# Or explicitly include Intel macOS in the same release.
gh workflow run release.yml --ref v0.1.0-dev.19 -f macos_intel=true
```

Choose one dispatch per tag. Never move or reuse a published tag. A dispatch on
a branch builds and tests packages without publishing. The workflow requires
all selected builds/tests, uploads release archives,
`SHA256SUMS`, `install.sh` and `agent-harbor.rb`, publishes a prerelease, then
commits the Homebrew formula and `distribution/latest` pointer to main. The
channel pointer intentionally supports development prereleases, independently
of GitHub's stable-only latest-release API. If a build fails, it does not change
the public channel. If publication succeeds but the channel push fails, fix the
main-branch conflict and commit the generated formula/pointer; do not recreate
the release. A draft release from an interrupted upload must be inspected before
retrying. Workflow write access to main is required for channel updates.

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
release includes an Intel archive. Older GitHub Releases remain available for
explicit `--version TAG` installs. The shared `distribution/latest` advances to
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
