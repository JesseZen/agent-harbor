#!/bin/sh
set -eu

ref="refs/tags/$RELEASE_TAG"
refs=$(git ls-remote --tags origin "$ref" "$ref^{}")
tag_commit=$(printf '%s\n' "$refs" | tail -n 1 | cut -f 1)
if [ -z "$tag_commit" ]; then
    gh api "repos/$GITHUB_REPOSITORY/git/refs" -f ref="$ref" -f sha="$GITHUB_SHA" --silent
elif [ "$tag_commit" != "$GITHUB_SHA" ]; then
    printf 'Tag %s belongs to %s, expected %s.\n' "$RELEASE_TAG" "$tag_commit" "$GITHUB_SHA" >&2
    exit 1
fi

if draft=$(gh release view "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --json isDraft --jq .isDraft); then
    if [ "$draft" = false ]; then
        gh release download "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --pattern SHA256SUMS \
            --output "$RUNNER_TEMP/published-checksums"
        cmp dist/SHA256SUMS "$RUNNER_TEMP/published-checksums"
        exit 0
    fi
    gh release upload "$RELEASE_TAG" dist/* --repo "$GITHUB_REPOSITORY" --clobber
else
    gh release create "$RELEASE_TAG" dist/* --repo "$GITHUB_REPOSITORY" --verify-tag --draft --prerelease \
        --title "Agent Harbor $RELEASE_TAG" --notes-file "$RUNNER_TEMP/release-notes.md"
fi
gh release edit "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --draft=false
