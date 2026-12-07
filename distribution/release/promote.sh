#!/bin/sh
set -eu

channel=release-channel
endpoint="repos/$GITHUB_REPOSITORY/contents/latest"
current=$(gh api "$endpoint?ref=$channel")
previous=$(printf '%s\n' "$current" | jq -er '.content' | base64 -d)
for tag in "$previous" "$RELEASE_TAG"; do
    if ! printf '%s\n' "$tag" | grep -Eq '^v0\.1\.0-dev\.(0|[1-9][0-9]{0,8})$'; then
        printf 'Invalid development release tag: %s\n' "$tag" >&2
        exit 1
    fi
done
if [ "$previous" = "$RELEASE_TAG" ]; then
    exit 0
fi
if [ "${previous##*.}" -gt "${RELEASE_TAG##*.}" ]; then
    printf 'The default channel already points to newer release %s.\n' "$previous" >&2
    exit 1
fi
sha=$(printf '%s\n' "$current" | jq -er '.sha')
content=$(printf '%s\n' "$RELEASE_TAG" | base64 | tr -d '\n')
gh api -X PUT "$endpoint" --silent -f branch="$channel" -f sha="$sha" -f content="$content" \
    -f message="chore(release): promote $RELEASE_TAG"
printf 'Default install channel now points to %s.\n' "$RELEASE_TAG"
