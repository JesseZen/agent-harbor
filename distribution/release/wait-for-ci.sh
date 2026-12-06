#!/bin/sh
set -eu
branch=$1
commit=$2
event=$3

for delay in $(seq 1 24); do
    run=$(gh run list --repo "$GITHUB_REPOSITORY" --workflow checks.yml \
        --branch "$branch" --commit "$commit" --event "$event" --limit 1 \
        --json databaseId --jq '.[0].databaseId // empty')
    if [ -n "$run" ]; then
        gh run watch "$run" --repo "$GITHUB_REPOSITORY" --compact --exit-status
        result=$(gh run view "$run" --repo "$GITHUB_REPOSITORY" --json jobs \
            --jq '.jobs[] | select(.name == "Harbor CI") | .conclusion')
        if [ "$result" != success ]; then
            printf 'Harbor CI did not pass for %s in run %s.\n' "$commit" "$run" >&2
            exit 1
        fi
        exit 0
    fi
    sleep 5
done
printf 'No Development checks run found for %s on %s.\n' "$commit" "$branch" >&2
exit 1
