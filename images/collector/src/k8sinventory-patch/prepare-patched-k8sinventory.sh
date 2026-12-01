#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Creates a copy of the contrib module internal/k8sinventory with the patch from 53011.diff applied, see README.md.
# The module version is the contrib version of the k8s_events receiver in the given builder config.
#
# Usage: prepare-patched-k8sinventory.sh <builder config> <output directory>
#
# The output directory is deleted and created again. When the patch cannot be applied, because it is already part of the
# module or because it conflicts with it, the script exits with status 2 and leaves the unpatched module in the output
# directory.

set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "Usage: $(basename "${BASH_SOURCE[0]}") <builder config> <output directory>" >&2
  exit 1
fi
builder_config="$1"
out_dir="$2"

for executable in git go yq; do
  if ! command -v "$executable" &> /dev/null; then
    echo "Error: the $executable executable is not available." >&2
    exit 1
  fi
done

patch_file="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/53011.diff"
module=github.com/open-telemetry/opentelemetry-collector-contrib/internal/k8sinventory
upstream_pr=https://github.com/open-telemetry/opentelemetry-collector-contrib/pull/53011

version=$(
  yq \
    '.receivers[].gomod | select(test("/receiver/k8seventsreceiver ")) | sub(".* ", "")' \
    "$builder_config"
)
if [[ -z "$version" ]]; then
  echo "Error: cannot determine the version of the k8s_events receiver from $builder_config." >&2
  exit 1
fi

# Run outside of any Go module, so the download does not depend on (or change) the module in the current directory.
download_dir=$(mktemp -d)
trap 'rm -rf "$download_dir"' EXIT
if ! download_json=$(cd "$download_dir" && go mod download -json "$module@$version"); then
  echo "Error: cannot download $module@$version: $(yq -p json '.Error // ""' <<< "$download_json")" >&2
  exit 1
fi
module_dir=$(yq -p json '.Dir' <<< "$download_json")
if [[ -z "$module_dir" || ! -d "$module_dir" ]]; then
  echo "Error: cannot download $module@$version, the module directory is missing." >&2
  exit 1
fi

rm -rf "$out_dir"
mkdir -p "$out_dir"
out_dir=$(cd "$out_dir" && pwd)
cp -R "$module_dir/." "$out_dir"
# Files in the Go module cache are read-only.
chmod -R u+w "$out_dir"

# The module's own replace directives use paths relative to the contrib repository. They have no effect when the module
# is used as a dependency, but they would break building and testing the module on its own.
(
  cd "$out_dir"
  go mod edit -json \
    | yq -p json '(.Replace // [])[] | .Old.Path' \
    | while IFS= read -r replaced_module; do
        go mod edit -dropreplace="$replaced_module"
      done
  go mod tidy
)

# The patch uses the paths of the contrib repository (internal/k8sinventory/...), hence -p3. Inside a git repository,
# git apply resolves paths relative to the root of that repository, so the output directory must not be treated as part
# of one (it is part of the dash0-operator repository when the script is run via the Makefile).
function apply_patch {
  (cd "$out_dir" && GIT_CEILING_DIRECTORIES="$(dirname "$out_dir")" git apply -p3 "$@" "$patch_file")
}

if apply_patch --check 2> /dev/null; then
  apply_patch
  echo "Applied the patch from $upstream_pr to $module $version in $out_dir."
elif apply_patch --reverse --check 2> /dev/null; then
  echo "Error: $module $version already contains the changes from $upstream_pr, the patch is no longer needed." >&2
  echo "Remove the patch, see $(dirname "$patch_file")/README.md." >&2
  exit 2
else
  echo "Error: the patch from $upstream_pr can neither be applied to $module $version nor is it already part of it." >&2
  apply_patch --check >&2 || true
  echo "Either upstream has changed internal/k8sinventory/watch/observer.go, or a different version of the fix has been released." >&2
  echo "If $version contains a fix for https://github.com/open-telemetry/opentelemetry-collector-contrib/issues/51982, remove the patch; otherwise update $patch_file for $version. See $(dirname "$patch_file")/README.md." >&2
  exit 2
fi
