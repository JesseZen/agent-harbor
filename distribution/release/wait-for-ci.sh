#!/bin/sh
set -eu
branch=$1
commit=$2
event=$3
check='Harbor CI'
if [ "$event" = workflow_dispatch ]; then
    check='Harbor CI (manual)'
fi

run=
for attempt in $(seq 1 24); do
    if run=$(gh run list --repo "$GITHUB_REPOSITORY" --workflow checks.yml \
        --branch "$branch" --commit "$commit" --event "$event" --limit 1 \
        --json databaseId --jq '.[0].databaseId // empty') && [ -n "$run" ]; then
        break
    fi
    run=
    sleep 5
done
if [ -z "$run" ]; then
    printf 'No Development checks run found for %s on %s.\n' "$commit" "$branch" >&2
    exit 1
fi
printf 'Waiting for Development checks run %s for %s.\n' "$run" "$commit" >&2

# Poll the run rather than listing all jobs while it is still running. Retry
# temporary API errors within the time limit, and require an explicit success.
for attempt in $(seq 1 120); do
    if summary=$(gh run view "$run" --repo "$GITHUB_REPOSITORY" --json status,conclusion,url) &&
        [ "$(printf '%s\n' "$summary" | jq -r '.status')" = completed ]; then
        if [ "$(printf '%s\n' "$summary" | jq -r '.conclusion')" != success ]; then
            printf 'Development checks run %s did not pass for %s.\n' "$run" "$commit" >&2
            exit 1
        fi
        if jobs=$(gh run view "$run" --repo "$GITHUB_REPOSITORY" --json jobs); then
            result=$(printf '%s\n' "$jobs" | jq -r --arg check "$check" '.jobs[] | select(.name == $check) | .conclusion')
            if [ "$result" != success ]; then
                printf '%s did not pass for %s in run %s.\n' "$check" "$commit" "$run" >&2
                exit 1
            fi
            printf '%s\n' "$summary" | jq -er '.url | select(length > 0)'
            exit 0
        fi
    fi
    sleep 10
done
printf 'Timed out waiting for Development checks run %s for %s.\n' "$run" "$commit" >&2
exit 1
