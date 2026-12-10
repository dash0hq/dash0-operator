#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if ! command -v gh &> /dev/null; then
  echo "Error: the gh executable is not available." >&2
  exit 1
fi

branch_name="update-python-distribution"
version_file="images/instrumentation/python/dash0-python-distribution-version"
requirements_file="images/instrumentation/python/dash0-python-distribution-requirements.txt"
changed_files=("$version_file" "$requirements_file")

base_sha=$(git rev-parse HEAD)

images/instrumentation/python/update.sh

if git diff-files --quiet -- "${changed_files[@]}"; then
  echo "There are no changes, everything up to date."
  exit 0
fi

echo "There are changes, creating a pull request."
new_version=$(sed -n 's/^DASH0_PYTHON_DISTRIBUTION_VERSION=//p' "$version_file")
commit_message="chore(deps): update opentelemetry-python-distribution to ${new_version}"

gh api --method DELETE "repos/${GITHUB_REPOSITORY}/git/refs/heads/${branch_name}" >/dev/null 2>&1 || true

gh api --method POST "repos/${GITHUB_REPOSITORY}/git/refs" \
  -f ref="refs/heads/${branch_name}" \
  -f sha="${base_sha}" >/dev/null

# The base64-encoded file contents and the additions are passed to jq via --rawfile and --slurpfile, not via --arg and
# --argjson: the lock file can exceed the maximum length of a single command line argument (MAX_ARG_STRLEN, 128 KiB).
contents_file=$(mktemp)
additions_file=$(mktemp)
trap 'rm -f "$contents_file" "$additions_file"' EXIT
for file in "${changed_files[@]}"; do
  base64 < "$file" | tr -d '\n' > "$contents_file"
  jq -n \
    --arg path "$file" \
    --rawfile contents "$contents_file" \
    '{ path: $path, contents: $contents }' >> "$additions_file"
done

jq -n \
  --arg repo "$GITHUB_REPOSITORY" \
  --arg branch "$branch_name" \
  --arg headline "$commit_message" \
  --arg oid "$base_sha" \
  --slurpfile additions "$additions_file" \
  '{
    query: "mutation($input: CreateCommitOnBranchInput!) { createCommitOnBranch(input: $input) { commit { oid } } }",
    variables: {
      input: {
        branch:          { repositoryNameWithOwner: $repo, branchName: $branch },
        message:         { headline: $headline },
        expectedHeadOid: $oid,
        fileChanges:     { additions: $additions }
      }
    }
  }' | gh api graphql --input - >/dev/null

gh pr create \
  -B main \
  -H "$branch_name" \
  --title "$commit_message" \
  --body "This PR updates the opentelemetry-python-distribution version to ${new_version}."
