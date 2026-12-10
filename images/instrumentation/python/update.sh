#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")"

package=dash0-opentelemetry
version_file=dash0-python-distribution-version
version_variable=DASH0_PYTHON_DISTRIBUTION_VERSION
requirements_file=dash0-python-distribution-requirements.txt

echo "Checking for new ${package} releases on PyPI..."

# The Dockerfile installs the distribution from PyPI, so the release to pin is the latest one on PyPI. A GitHub release
# tag can exist before its packages are published.
latest_version=$(curl -sSfL "https://pypi.org/pypi/${package}/json" | jq -r '.info.version')

if [[ -z "$latest_version" ]] || [[ "$latest_version" = "null" ]]; then
  echo "Error: Could not fetch the latest release from PyPI" >&2
  exit 1
fi

echo "Latest release: $latest_version"

if [[ ! "$latest_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+.*$ ]]; then
  echo "Error: Invalid version format: $latest_version" >&2
  exit 1
fi

current_version=$(sed -n "s/^${version_variable}=//p" "$version_file")
if [[ -z "$current_version" ]]; then
  echo "Error: Could not read the current version from $version_file" >&2
  exit 1
fi
echo "Current version: $current_version"

if [[ "$current_version" = "$latest_version" ]]; then
  echo "Already up to date"
  exit 0
fi

echo "Updating version from $current_version to $latest_version"

# The Dockerfile installs the distribution with pip --require-hashes from this lock file, which pins every package of
# the injected tree with the hashes of all its published files. --universal covers every platform the image is built
# for (glibc and musl, amd64 and arm64).
echo "${package}[pinned]==${latest_version}" | \
  uv pip compile - \
  --universal \
  --python-version 3.14 \
  --generate-hashes \
  --custom-compile-command "images/instrumentation/python/update.sh" \
  --quiet \
  --output-file "$requirements_file"

cat > "$version_file" <<EOF
${version_variable}=${latest_version}
EOF

echo "Version file and $requirements_file updated successfully"
