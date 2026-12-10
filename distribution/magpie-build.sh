# Shared source build used by the development installer and the package builder.
magpie_source=58cf2ad413d0175810629dd20127361e5277582c
magpie_version=0.1.4786-harbor-dev

build_magpie() (
  repository=$1
  source_cache=$2
  output=$3

  work=$(mktemp -d "${TMPDIR:-/tmp}/harbor-magpie-build.XXXXXX")
  trap 'rm -rf "$work"' EXIT
  mkdir -p "$work/source" "$source_cache"
  source_cache=$(CDPATH='' cd -- "$source_cache" && pwd -P)
  if [ ! -d "$source_cache/objects" ]; then
    git init --quiet --bare "$source_cache"
  fi
  if ! git --git-dir="$source_cache" cat-file -e "$magpie_source^{commit}" 2>/dev/null; then
    git --git-dir="$source_cache" fetch --no-tags --depth=1 https://github.com/yetone/magpie.git "$magpie_source"
  fi

  cd "$work/source"
  export GIT_INDEX_FILE="$work/index"
  git --git-dir="$source_cache" --work-tree="$work/source" checkout --quiet "$magpie_source" -- .
  for patch in magpie-caller-only magpie-profile-isolation magpie-responses-lite magpie-antigravity-isolation magpie-caller-websocket magpie-strict-messages magpie-strict-count; do
    git --git-dir="$source_cache" --work-tree="$work/source" apply "$repository/docs/$patch.patch"
  done
  GOWORK=off CGO_ENABLED=0 go build -tags nogui -trimpath -buildvcs=false \
    -ldflags "-s -w -X main.version=$magpie_version" -o "$output" .
)
