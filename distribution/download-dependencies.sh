#!/bin/sh
set -eu
target=$1
case "$target" in
  linux-amd64|linux-arm64|darwin-amd64|darwin-arm64) ;;
  *) exit 1 ;;
esac
root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
work=$(mktemp -d "${RUNNER_TEMP:?}/harbor-prebuilt.XXXXXX")
digest() { shasum -a 256 "$@" | cut -d ' ' -f 1; }
download() { curl -fsSL --retry 3 --connect-timeout 15 --max-time 180 "$1" -o "$2"; }

mkdir -p "$work/herdr" "$work/magpie"
python3 "$root/distribution/herdr-release.py" stage "$target" "$work/herdr"

entry=$(awk -v target="$target" '$1 == "magpie" && $2 == target { print; count++ } END { if (count != 1) exit 1 }' "$root/distribution/dependencies.lock") || {
  printf 'Expected one Magpie lock entry for %s\n' "$target" >&2
  exit 1
}
IFS=' ' read -r name platform tag commit checksum patches extra <<EOF
$entry
EOF
case "$tag" in *[!a-zA-Z0-9._-]*) exit 1 ;; harbor-v?*) ;; *) exit 1 ;; esac
case "$commit$checksum" in *[!0-9a-f]*) exit 1 ;; esac
test "${#commit}" = 40 && test "${#checksum}" = 64 && test -z "$extra" || exit 1
candidate="$work/magpie/magpie-caller-candidate-$target"
caller_patch_sha=$(digest "$root/docs/magpie-caller-only.patch")
profiles_patch_sha=$(digest "$root/docs/magpie-profile-isolation.patch")
lite_patch_sha=$(digest "$root/docs/magpie-responses-lite.patch")
agy_patch_sha=$(digest "$root/docs/magpie-antigravity-isolation.patch")
test "$patches" = "$caller_patch_sha:$profiles_patch_sha:$lite_patch_sha:$agy_patch_sha" || {
  printf '%s\n' 'Magpie patch lock mismatch' >&2
  exit 1
}
base="https://github.com/JesseZen/magpie/releases/download/$tag/magpie-$target"
download "$base.commit" "$candidate.commit"
test "$(cat "$candidate.commit")" = "$commit" || { printf '%s\n' 'Magpie fork commit mismatch' >&2; exit 1; }
download "$base" "$candidate"
test "$(digest "$candidate")" = "$checksum" || { printf '%s\n' 'Magpie checksum mismatch' >&2; exit 1; }
printf '%s\n' 58cf2ad413d0175810629dd20127361e5277582c > "$candidate.source"
printf '%s\n' "$checksum" > "$candidate.sha256"
printf '%s\n' "$profiles_patch_sha" > "$candidate.profiles-patch.sha256"
printf '%s\n' "$lite_patch_sha" > "$candidate.responses-lite-patch.sha256"
printf '%s\n' "$agy_patch_sha" > "$candidate.antigravity-isolation-patch.sha256"

mkdir -p "$work/codex-auth"
auth=$(awk -v target="$target" '$1 == target {print $2}' "$root/bridge/codex-auth-assets.txt")
download "https://github.com/Loongphy/codex-auth/releases/download/v0.4.0/$auth" "$work/codex-auth/$auth"
AGENT_HARBOR_DEVELOPMENT_CANDIDATE=1 AGENT_HARBOR_DEPENDENCIES_DIR="$work" AGENT_HARBOR_CANDIDATE_TARGETS="$target" sh "$root/bridge/package.sh" "$root/dist"
