#!/usr/bin/env bash
set -euo pipefail

# Signs a compiled binary cleanly:
# - On macOS: uses codesign with CODESIGN_IDENTITY (e.g. Developer ID Application) if set,
#   otherwise applies an ad-hoc signature (codesign --force --sign -) and verifies it.
# - When SIGN_COSIGN=1 and cosign is installed: produces a Sigstore .sigstore.json bundle.

if [[ $# -lt 1 ]]; then
  echo "usage: $0 <binary> [<binary> ...]" >&2
  exit 1
fi

OS="$(uname -s)"
IDENTITY="${CODESIGN_IDENTITY:--}"

for bin in "$@"; do
  if [[ ! -f "$bin" ]]; then
    echo "sign-binary: missing file $bin" >&2
    exit 1
  fi
  if [[ "$OS" == "Darwin" ]] && command -v codesign >/dev/null 2>&1; then
    if [[ "$IDENTITY" == "-" ]]; then
      codesign --force --sign - "$bin"
    else
      codesign --force --options runtime --timestamp --sign "$IDENTITY" "$bin"
    fi
    codesign --verify --strict --verbose=2 "$bin"
  fi
  if [[ "${SIGN_COSIGN:-0}" == "1" ]] && command -v cosign >/dev/null 2>&1; then
    cosign sign-blob --yes --bundle="${bin}.sigstore.json" "$bin"
  fi
done
