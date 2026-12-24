#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Checks whether a release has arrived in the community catalogs that clusters install the operator from, and fails if
# a catalog has neither this release nor a newer one:
# * the OpenShift community catalog, in each OpenShift version that fbc.catalog_mapping of
#   operators/dash0-operator/ci.yaml in redhat-openshift-ecosystem/community-operators-prod lists. Its index images
#   require credentials, so the script reads the public API of the Red Hat Ecosystem Catalog, which collects the bundles
#   from the index images and lists a new release a few hours after the index images have been published.
# * the catalog of operatorhub.io, rendered from its catalog image with opm.
#
# - The release is VERSION (x.y.z) if set. Otherwise it is the highest release (x.y.z) that has been published on GitHub
#   more than GRACE_HOURS (default 48) hours ago, which leaves time for opening the pull requests and for the pipelines
#   that publish the catalogs.
# - If a catalog cannot be checked, e.g. because one of its sources is unavailable, the script reports that catalog as
#   not checked and still checks the other one.
# - OPM is the opm binary (default bin/opm, see "make opm"). gh (authenticated, e.g. via GH_TOKEN), curl, jq, mikefarah
#   yq and GNU timeout are required.
# - If GITHUB_OUTPUT is set, the output "version" is the release that has been checked, and the output "findings" has
#   one line per catalog that is behind or could not be checked, for the Slack notifications.

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"/../../..

package=dash0-operator
release_pattern='^[0-9]+\.[0-9]+\.[0-9]+$'
grace_hours="${GRACE_HOURS:-48}"
opm="${OPM:-bin/opm}"
openshift_repository=redhat-openshift-ecosystem/community-operators-prod
operatorhub_repository=k8s-operatorhub/community-operators
operatorhub_catalog_image=quay.io/operatorhubio/catalog:latest
red_hat_catalog_api=https://catalog.redhat.com/api/containers/v1/operators/bundles

# Succeeds if the version $1 is lower than the version $2.
version_lower() {
  [[ "$1" != "$2" && "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" == "$1" ]]
}

# Prints the lines of stdin as a comma-separated list.
comma_separated() {
  paste -sd , - | sed 's/,/, /g'
}

# Prints a Slack link to the pull requests of the package in the repository $1.
pull_requests_link() {
  echo "<https://github.com/$1/pulls?q=is%3Apr+$package|pull requests>"
}

# Appends the line $1 to the findings, which are reported at the end.
add_finding() {
  echo "$1" >> "$findings_file"
}

# Adds a finding if the OpenShift community catalog does not have the release $version or a newer one in each OpenShift
# version that ci.yaml lists. Fails if the catalog cannot be checked.
check_openshift_catalog() {
  ci_yaml=$(timeout --verbose 1m gh api "repos/$openshift_repository/contents/operators/$package/ci.yaml" \
    -H "Accept: application/vnd.github.raw")
  openshift_catalogs=$(yq -r '.fbc.catalog_mapping[].catalog_names[]' <<< "$ci_yaml")
  if [[ -z "$openshift_catalogs" ]]; then
    echo "error: operators/$package/ci.yaml in $openshift_repository lists no catalogs in fbc.catalog_mapping" >&2
    return 1
  fi
  api_query="filter=package==$package;organization==community-operators;latest_in_channel==true"
  api_query+="&page_size=100&include=total,data.ocp_version,data.version"
  # curl discards the partial response of a failed attempt before a retry only when it writes to a file.
  timeout --verbose 5m curl --silent --show-error --fail --location --retry 3 --max-time 60 \
    --output "$work_dir/red-hat-catalog-api-response.json" "$red_hat_catalog_api?$api_query"
  api_response=$(cat "$work_dir/red-hat-catalog-api-response.json")
  # Only releases (x.y.z) are submitted, any other version means that the response does not have the expected format.
  if ! jq -e --arg pattern "$release_pattern" '(.data | type == "array") and .total == (.data | length)
      and all(.data[]; (.ocp_version | type == "string") and (.version | type == "string" and test($pattern)))' \
    <<< "$api_response" > /dev/null; then
    echo "error: unexpected response from $red_hat_catalog_api: $api_response" >&2
    return 1
  fi
  openshift_behind=()
  openshift_heads=()
  while IFS= read -r catalog; do
    # The API has one record per channel and OpenShift version for the newest bundle of the channel.
    head=$(jq -r --arg ocp_version "${catalog#v}" '.data[] | select(.ocp_version == $ocp_version) | .version' \
      <<< "$api_response" | sort -V | tail -n 1)
    echo "OpenShift community catalog $catalog: ${head:-no release}"
    if [[ -z "$head" ]] || version_lower "$head" "$version"; then
      openshift_behind+=("$catalog")
      openshift_heads+=("${head:-none}")
    fi
  done <<< "$openshift_catalogs"
  if ((${#openshift_behind[@]} > 0)); then
    behind_list=$(printf '%s\n' "${openshift_behind[@]}" | comma_separated)
    head_list=$(printf '%s\n' "${openshift_heads[@]}" | sort -uV | comma_separated)
    link=$(pull_requests_link "$openshift_repository")
    add_finding "OpenShift community catalog: $version is missing in $behind_list (newest there: $head_list), $link"
  fi
}

# Adds a finding if the operatorhub.io catalog does not have the release $version or a newer one. Fails if the catalog
# cannot be checked.
check_operatorhub_catalog() {
  if [[ ! -x "$opm" ]]; then
    echo "error: $opm is not an executable, run \"make opm\" or set OPM" >&2
    return 1
  fi
  echo "rendering $operatorhub_catalog_image"
  operatorhub_head=$(timeout --verbose 5m "$opm" render "$operatorhub_catalog_image" -o json \
    | jq -r --arg package "$package" \
      'select(.schema == "olm.bundle" and .package == $package) | .properties[] | select(.type == "olm.package")
        | .value.version' \
    | sort -V | tail -n 1)
  # sort -V puts strings that start with a letter (e.g. null) after all versions, a malformed version becomes the head.
  if [[ -n "$operatorhub_head" && ! "$operatorhub_head" =~ $release_pattern ]]; then
    echo "error: the newest version of $package in $operatorhub_catalog_image, \"$operatorhub_head\", is not a" \
      "release version (x.y.z)" >&2
    return 1
  fi
  echo "operatorhub.io catalog: ${operatorhub_head:-no release}"
  if [[ -z "$operatorhub_head" ]] || version_lower "$operatorhub_head" "$version"; then
    link=$(pull_requests_link "$operatorhub_repository")
    add_finding "operatorhub.io catalog: $version is missing (newest there: ${operatorhub_head:-none}), $link"
  fi
}

# Adds a finding for the catalog $2 if its check has failed with the exit code $1.
report_not_checked() {
  if (($1 != 0)); then
    echo "error: the $2 could not be checked" >&2
    add_finding "$2: could not be checked, see the error in the workflow run"
  fi
}

if [[ -n "${VERSION:-}" ]]; then
  if [[ ! "$VERSION" =~ $release_pattern ]]; then
    echo "error: the version \"$VERSION\" is not a release version (x.y.z)" >&2
    exit 1
  fi
  version="$VERSION"
  echo "checking the release $version"
else
  if [[ ! "$grace_hours" =~ ^[0-9]+$ ]]; then
    echo "error: GRACE_HOURS \"$grace_hours\" is not a number of hours" >&2
    exit 1
  fi
  published_before=$(($(date +%s) - grace_hours * 3600))
  release=$(timeout --verbose 1m gh release list --exclude-drafts --exclude-pre-releases --limit 100 \
    --json tagName,publishedAt \
    | jq -r --arg pattern "$release_pattern" --argjson before "$published_before" \
      '.[] | select((.tagName | test($pattern)) and (.publishedAt | fromdateiso8601) <= $before)
        | "\(.tagName) \(.publishedAt)"' \
    | sort -V | tail -n 1)
  if [[ -z "$release" ]]; then
    echo "error: no release (x.y.z) has been published more than $grace_hours hours ago" >&2
    exit 1
  fi
  read -r version published_at <<< "$release"
  echo "checking the release $version, the highest release that has been published more than $grace_hours hours ago" \
    "($published_at)"
fi
if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  echo "version=$version" >> "$GITHUB_OUTPUT"
fi

work_dir=$(mktemp -d)
trap 'rm -rf "$work_dir"' EXIT
findings_file="$work_dir/findings"

# Each check runs in a subshell that stops at its first failing command, without stopping the script, so that a failure
# does not keep the other catalog from being checked. errexit would not apply within a subshell that runs as a condition
# (if, ||), hence set +e and $?.
set +e
(
  set -e
  check_openshift_catalog
)
openshift_status=$?
(
  set -e
  check_operatorhub_catalog
)
operatorhub_status=$?
set -e
report_not_checked "$openshift_status" "OpenShift community catalog"
report_not_checked "$operatorhub_status" "operatorhub.io catalog"

if [[ ! -s "$findings_file" ]]; then
  echo "success: all community catalogs have the release $version or a newer one"
  exit 0
fi

sed 's/^/error: /' "$findings_file" >&2
if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
  {
    echo "findings<<FINDINGS"
    cat "$findings_file"
    echo "FINDINGS"
  } >> "$GITHUB_OUTPUT"
fi
exit 1
