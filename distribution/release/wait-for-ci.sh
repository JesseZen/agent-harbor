#!/bin/sh
set -eu
branch=$1
commit=$2
event=$3
check='Harbor CI'
if [ "$event" = workflow_dispatch ]; then
    check='Harbor CI (manual)'
fi

for delay in $(seq 1 24); do
    run=$(gh run list --repo "$GITHUB_REPOSITORY" --workflow checks.yml \
        --branch "$branch" --commit "$commit" --event "$event" --limit 1 \
        --json databaseId --jq '.[0].databaseId // empty')
    if [ -n "$run" ]; then
        gh run watch "$run" --repo "$GITHUB_REPOSITORY" --compact --exit-status >&2
        details=$(gh run view "$run" --repo "$GITHUB_REPOSITORY" --json jobs,url)
        result=$(printf '%s\n' "$details" | jq -r --arg check "$check" '.jobs[] | select(.name == $check) | .conclusion')
        if [ "$result" != success ]; then
            printf '%s did not pass for %s in run %s.\n' "$check" "$commit" "$run" >&2
            exit 1
        fi
        printf '%s\n' "$details" | jq -er '.url | select(length > 0)'
        exit 0
    fi
    sleep 5
done
printf 'No Development checks run found for %s on %s.\n' "$commit" "$branch" >&2
exit 1
