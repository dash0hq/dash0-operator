#!/usr/bin/env bash

# SPDX-FileCopyrightText: Copyright 2026 Dash0 Inc.
# SPDX-License-Identifier: Apache-2.0

# Downloads the rumdl binary (https://github.com/rvben/rumdl) of the given version from its GitHub release, verifies it
# against the checksums pinned below, and installs it at the given path.
# Usage: rumdl-install.sh <version> <target-path>
# This script is called by the Makefile target rumdl-install, which sets the version.

set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "Usage: $0 <version> <target-path>" >&2
  exit 1
fi
version=$1
target_path=$2

case "$(uname -s)/$(uname -m)" in
  Darwin/arm64)
    platform=aarch64-apple-darwin
    ;;
  Darwin/x86_64)
    platform=x86_64-apple-darwin
    ;;
  Linux/aarch64 | Linux/arm64)
    platform=aarch64-unknown-linux-musl
    ;;
  Linux/x86_64)
    platform=x86_64-unknown-linux-musl
    ;;
  *)
    echo "error: there is no rumdl binary for $(uname -s)/$(uname -m), install rumdl $version manually at $target_path." >&2
    exit 1
    ;;
esac

# The SHA-256 checksums of the release archives. When updating RUMDL_VERSION in the Makefile, add the checksums of the
# new version here (they are published next to each archive on the release page, as <archive>.sha256).
case "$version/$platform" in
  0.3.4/aarch64-apple-darwin)
    expected_checksum=51f7bce0d56ea632ed65e7e42a99effb7ce7a23923fe0738ecda0e1d11bcb788
    ;;
  0.3.4/x86_64-apple-darwin)
    expected_checksum=e08cce7484b30f755b00b24d0629c2f87ab418cf1c24550e2466d2ac754dc97d
    ;;
  0.3.4/aarch64-unknown-linux-musl)
    expected_checksum=712d7b0c5413a5bc0315c939f29a9cc87dbee43fb9a119138fff1d6599a41f92
    ;;
  0.3.4/x86_64-unknown-linux-musl)
    expected_checksum=2e64c7654906f0df82218fcc73cbdded2e41f37961f5be3e876e708bdf42e367
    ;;
  *)
    echo "error: $0 has no checksum for rumdl $version on $platform, add it to the script." >&2
    exit 1
    ;;
esac

tmp_dir=$(mktemp -d)
staged_path=""
trap 'rm -rf "$tmp_dir" "$staged_path"' EXIT

archive="rumdl-v$version-$platform.tar.gz"
echo "downloading $archive"
curl -sSfL -o "$tmp_dir/$archive" "https://github.com/rvben/rumdl/releases/download/v$version/$archive"

if command -v sha256sum > /dev/null; then
  actual_checksum=$(sha256sum "$tmp_dir/$archive" | cut -d ' ' -f 1)
else
  actual_checksum=$(shasum -a 256 "$tmp_dir/$archive" | cut -d ' ' -f 1)
fi
if [[ "$actual_checksum" != "$expected_checksum" ]]; then
  echo "error: the checksum of $archive is $actual_checksum, expected $expected_checksum." >&2
  exit 1
fi

tar -xzf "$tmp_dir/$archive" -C "$tmp_dir" rumdl
mkdir -p "$(dirname "$target_path")"
# Stage the binary next to the target, so that the final mv is an atomic rename even when $tmp_dir is on another file
# system; concurrent installs (e.g. parallel hook runs) then never see a partially written binary.
staged_path=$(mktemp "$target_path.XXXXXX")
mv "$tmp_dir/rumdl" "$staged_path"
chmod +x "$staged_path"
mv -f "$staged_path" "$target_path"
