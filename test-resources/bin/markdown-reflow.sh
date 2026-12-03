#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Reflows markdown files to one sentence per line, using rumdl with the configuration in .rumdl.toml.
# Usage: markdown-reflow.sh [file...]
# Without arguments, all markdown files in the repository are reflowed. Files listed in the exclude list of .rumdl.toml
# are left unchanged, also when they are passed explicitly.
# The script exits with a non-zero exit code if issues remain that cannot be fixed automatically.

set -euo pipefail

files=()
for f in "$@"; do
  if [[ "$f" = /* ]]; then
    files+=("$f")
  else
    files+=("$PWD/$f")
  fi
done

cd "$(dirname "${BASH_SOURCE[0]}")"/../..

make --no-print-directory rumdl-install > /dev/null

if [[ ${#files[@]} -eq 0 ]]; then
  files=(.)
fi
bin/rumdl check --config .rumdl.toml --fix "${files[@]}"
