#!/bin/sh
set -eu

previous=$(cat distribution/latest)
case "$previous" in
    v0.1.0-dev.*) ;;
    *) printf 'Unexpected default release tag: %s\n' "$previous" >&2; exit 1 ;;
esac
if [ "$previous" = "$RELEASE_TAG" ]; then
    exit 0
fi
if [ "${previous##*.}" -gt "${RELEASE_TAG##*.}" ]; then
    printf 'The default channel already points to newer release %s.\n' "$previous" >&2
    exit 1
fi

gh release download "$RELEASE_TAG" --repo "$GITHUB_REPOSITORY" --pattern agent-harbor.rb --dir Formula --clobber
printf '%s\n' "$RELEASE_TAG" > distribution/latest
git -c 'user.name=github-actions[bot]' -c 'user.email=41898282+github-actions[bot]@users.noreply.github.com' \
    commit -m "chore(release): promote $RELEASE_TAG" -- Formula/agent-harbor.rb distribution/latest
commit=$(git rev-parse HEAD)
branch="release-channel/$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT"
git push origin "$commit:refs/heads/$branch"
trap 'git push origin --delete "$branch"' 0

gh workflow run checks.yml --repo "$GITHUB_REPOSITORY" --ref "$branch" -f suite=go
sh distribution/release/wait-for-ci.sh "$branch" "$commit" workflow_dispatch
git push origin "$commit:refs/heads/main"
