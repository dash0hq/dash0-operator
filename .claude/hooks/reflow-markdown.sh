#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Claude Code PostToolUse hook (see .claude/settings.json): reflows a markdown file of this repository to one sentence
# per line after Claude has created or edited it.

set -euo pipefail

if ! command -v jq > /dev/null; then
  echo "The markdown reflow hook needs jq, reflow the file with test-resources/bin/markdown-reflow.sh instead." >&2
  exit 1
fi

file_path=$(jq -r '.tool_input.file_path // empty')
project_dir=${CLAUDE_PROJECT_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")"/../.. && pwd)}

if [[ "$file_path" != *.md || "$file_path" != "$project_dir"/* || ! -f "$file_path" ]]; then
  exit 0
fi

if ! output=$("$project_dir"/test-resources/bin/markdown-reflow.sh "$file_path" 2>&1); then
  # Exit code 2 hands the output to Claude, so that it can fix the remaining issues.
  echo "$output" >&2
  exit 2
fi
