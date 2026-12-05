#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLUGIN_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

if ! command -v go >/dev/null 2>&1; then
  echo "Error: 'go' command not found. Please install Go (1.23+)." >&2
  exit 1
fi

TARGET_OS="${GOOS:-$(go env GOOS)}"
EXT=""
if [ "${TARGET_OS}" = "windows" ]; then
  EXT=".exe"
else
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*)
      EXT=".exe"
      ;;
  esac
fi

BIN_DIR="${PLUGIN_ROOT}/bin"
OUT_PATH="${BIN_DIR}/postoffice${EXT}"

mkdir -p "${BIN_DIR}"
(
  cd "${PLUGIN_ROOT}/cli"
  go build -o "${OUT_PATH}" ./cmd/postoffice
)

echo "Built: ${OUT_PATH}"
