#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if ! command -v gh &> /dev/null; then
  echo "Error: the gh executable is not available." >&2
  exit 1
fi

branch_name="update-dash0-collector-components"
config_file="images/collector/src/builder/config.yaml"
telemetry_go_mod="images/collector/src/telemetry/go.mod"
telemetry_module_files=("$telemetry_go_mod" "images/collector/src/telemetry/go.sum")
file_provider_go_mod="images/collector/src/fileprovider/go.mod"
file_provider_module_files=("$file_provider_go_mod" "images/collector/src/fileprovider/go.sum")
watch_stall_test_go_mod="images/collector/src/watchstalltest/go.mod"
watch_stall_test_module_files=("$watch_stall_test_go_mod" "images/collector/src/watchstalltest/go.sum")
# All files that update-collector-components-check-and-bump-versions.sh can modify.
changed_files=(
  "$config_file"
  "${telemetry_module_files[@]}"
  "${file_provider_module_files[@]}"
  "${watch_stall_test_module_files[@]}"
)

# Base commit that the new branch will be based on.
base_sha=$(git rev-parse HEAD)

COLLECTOR_VERSIONS_OUTPUT=$(mktemp)
export COLLECTOR_VERSIONS_OUTPUT
trap 'rm -f "$COLLECTOR_VERSIONS_OUTPUT"' EXIT
.github/workflows/scripts/update-collector-components-check-and-bump-versions.sh
# shellcheck source=/dev/null
source "$COLLECTOR_VERSIONS_OUTPUT"

# git diff-files --quiet exits with 1 if there were differences, exit code 0 means no differences.
if git diff-files --quiet -- "${changed_files[@]}"; then
  echo "There are no changes, everything up to date."
  exit 0
fi

echo "There are changes, creating a pull request."

# Note: components_updated, new_core_stable_version etc. are sourced from $COLLECTOR_VERSIONS_OUTPUT, which is populated
# by .github/workflows/scripts/update-collector-components-check-and-bump-versions.sh.
# shellcheck disable=SC2154
if [[ "${components_updated:-false}" == "true" ]]; then
  commit_message="chore(deps): bump Dash0 collector components (${new_core_stable_version}/${new_core_beta_version}/${new_contrib_stable_version}/${new_contrib_beta_version})"
  pr_body=$(printf 'Update to:\n- core stable version: %s\n- core beta version: v%s\n- contrib stable version: v%s\n- contrib beta version: v%s' \
    "$new_core_stable_version" "$new_core_beta_version" "$new_contrib_stable_version" "$new_contrib_beta_version")
  for go_mod in "$telemetry_go_mod" "$file_provider_go_mod" "$watch_stall_test_go_mod"; do
    if ! git diff-files --quiet -- "$go_mod" "$(dirname "$go_mod")/go.sum"; then
      pr_body="${pr_body}"$'\n\n'$(printf 'Also aligns the collector modules required by %s with these versions.' "$go_mod")
    fi
  done
else
  commit_message="chore(deps): align the collector telemetry, file provider and test modules with the builder config"
  pr_body=$(printf \
    'The collector modules required by %s, %s or %s had drifted from the component versions in %s. No component was updated.' \
    "$telemetry_go_mod" "$file_provider_go_mod" "$watch_stall_test_go_mod" "$config_file")
fi

# shellcheck disable=SC2154
if [[ "${patch_conflict:-false}" == "true" ]]; then
  pr_body="${pr_body}"$'\n\n'$(printf \
    '%s\n\n%s' \
    '**The patch for internal/k8sinventory does not apply to the new contrib version, or the new contrib version already contains it. CI will fail on this PR.**' \
    'Either the new contrib version contains a fix for the watch stall and the patch can be removed, or the patch has to be updated. See images/collector/src/k8sinventory-patch/README.md.')
fi

# Remove any branch lingering from a previous failed run (no-op if it does not exist). Note: We abort early if an open
# PR still exists, see .github/workflows/scripts/update-collector-components-check-if-pr-exists.sh.
gh api --method DELETE "repos/${GITHUB_REPOSITORY}/git/refs/heads/${branch_name}" >/dev/null 2>&1 || true

# createCommitOnBranch can only commit onto a branch that already exists. Create the PR branch at the base commit.
gh api --method POST "repos/${GITHUB_REPOSITORY}/git/refs" \
  -f ref="refs/heads/${branch_name}" \
  -f sha="${base_sha}" >/dev/null

# The base64-encoded file contents and the additions are passed to jq via --rawfile and --slurpfile, not via --arg and
# --argjson: they can exceed the maximum length of a single command line argument (MAX_ARG_STRLEN, 128 KiB).
contents_file=$(mktemp)
additions_file=$(mktemp)
trap 'rm -f "$COLLECTOR_VERSIONS_OUTPUT" "$contents_file" "$additions_file"' EXIT
for file in "${changed_files[@]}"; do
  base64 < "$file" | tr -d '\n' > "$contents_file"
  jq -n \
    --arg path "$file" \
    --rawfile contents "$contents_file" \
    '{ path: $path, contents: $contents }' >> "$additions_file"
done

# Let "gh api graphql"/createCommitOnBranch create the commit via the GitHub API rather than "git commit"/"git push", so
# commits are automatically signed.
# Note: expectedHeadOid is an optimistic lock: the branch tip must still be at base_sha (it is, we just created it).
payload=$(jq -n \
  --arg repo "$GITHUB_REPOSITORY" \
  --arg branch "$branch_name" \
  --arg headline "$commit_message" \
  --arg body "$pr_body" \
  --arg oid "$base_sha" \
  --slurpfile additions "$additions_file" \
  '{
    query: "mutation($input: CreateCommitOnBranchInput!) { createCommitOnBranch(input: $input) { commit { oid } } }",
    variables: {
      input: {
        branch:          { repositoryNameWithOwner: $repo, branchName: $branch },
        message:         { headline: $headline, body: $body },
        expectedHeadOid: $oid,
        fileChanges:     { additions: $additions }
      }
    }
  }')
echo "$payload" | gh api graphql --input - >/dev/null

gh pr create \
  -B main \
  -H "$branch_name" \
  --title "$commit_message" \
  --body "$(printf '%s\n\n%s\n' "$pr_body" '**Before merging, consider running the skill /dependency-update-impact-check**')"
