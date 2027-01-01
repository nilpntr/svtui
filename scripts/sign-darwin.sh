#!/usr/bin/env bash
set -euo pipefail

# Post-build hook for GoReleaser: signs darwin binaries when running on macOS.
BIN_PATH="$1"
TARGET_OS="$2"

if [[ "$TARGET_OS" != "darwin" ]]; then
  exit 0
fi

if [[ "$(uname -s)" != "Darwin" ]] || ! command -v codesign >/dev/null 2>&1; then
  exit 0
fi

IDENTITY="${CODESIGN_IDENTITY:--}"
if [[ "$IDENTITY" == "-" ]]; then
  codesign --force --sign - "$BIN_PATH"
else
  codesign --force --options runtime --timestamp --sign "$IDENTITY" "$BIN_PATH"
fi
codesign --verify --strict --verbose=2 "$BIN_PATH"
