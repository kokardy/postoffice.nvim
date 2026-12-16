#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLUGIN_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

fallback_build() {
  local reason="$1"
  echo "Warning: ${reason} Falling back to local Go build..." >&2
  if ! command -v go >/dev/null 2>&1; then
    echo "Error: Failed to install prebuilt binary (${reason}) and 'go' command was not found." >&2
    echo "Please install Go (1.27.5+) or download a release binary manually from GitHub Releases." >&2
    exit 1
  fi
  exec "${SCRIPT_DIR}/build.sh"
}

from_source="${POSTOFFICE_FROM_SOURCE:-}"
case "${from_source}" in
  1|true|TRUE|True|yes|YES)
    echo "POSTOFFICE_FROM_SOURCE is set; building from source..."
    exec "${SCRIPT_DIR}/build.sh"
    ;;
esac

REPO="${POSTOFFICE_REPO:-kokardy/postoffice.nvim}"
if ! [[ "${REPO}" =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]]; then
  echo "Error: Invalid POSTOFFICE_REPO: ${REPO}" >&2
  exit 1
fi

OS_RAW="$(uname -s)"
case "${OS_RAW}" in
  Linux) GOOS="linux" ;;
  Darwin) GOOS="darwin" ;;
  *)
    fallback_build "Unsupported OS '${OS_RAW}' for prebuilt binary."
    ;;
esac

ARCH_RAW="$(uname -m)"
case "${ARCH_RAW}" in
  x86_64|amd64) GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  *)
    fallback_build "Unsupported architecture '${ARCH_RAW}' for prebuilt binary."
    ;;
esac

if ! command -v curl >/dev/null 2>&1; then
  fallback_build "'curl' command not found."
fi
if ! command -v tar >/dev/null 2>&1; then
  fallback_build "'tar' command not found."
fi

SHA256_CMD=""
if command -v sha256sum >/dev/null 2>&1; then
  SHA256_CMD="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
  SHA256_CMD="shasum -a 256"
else
  fallback_build "Neither 'sha256sum' nor 'shasum' was found."
fi

TAG=""
if [ -n "${POSTOFFICE_VERSION:-}" ]; then
  TAG="${POSTOFFICE_VERSION}"
elif command -v git >/dev/null 2>&1 && git_tag="$(git -C "${PLUGIN_ROOT}" describe --tags --exact-match HEAD 2>/dev/null)" && [[ "${git_tag}" == v* ]]; then
  TAG="${git_tag}"
else
  latest_url="$(curl --proto '=https' --tlsv1.2 -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest" 2>/dev/null || true)"
  if [[ "${latest_url}" =~ /releases/tag/([^/?#]+)$ ]]; then
    TAG="${BASH_REMATCH[1]}"
  else
    fallback_build "Could not resolve latest release tag from GitHub."
  fi
fi

if ! [[ "${TAG}" =~ ^v[0-9A-Za-z._-]+$ ]] || [[ "${TAG}" == *".."* ]]; then
  fallback_build "Invalid release tag format '${TAG}'."
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "${TMP_DIR}"' EXIT

ARCHIVE_NAME="postoffice-${TAG}-${GOOS}-${GOARCH}.tar.gz"
BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"

if ! curl --proto '=https' --tlsv1.2 -fsSL -o "${TMP_DIR}/${ARCHIVE_NAME}" "${BASE_URL}/${ARCHIVE_NAME}"; then
  fallback_build "Failed to download ${ARCHIVE_NAME} (${TAG})."
fi
if ! curl --proto '=https' --tlsv1.2 -fsSL -o "${TMP_DIR}/checksums.txt" "${BASE_URL}/checksums.txt"; then
  fallback_build "Failed to download checksums.txt (${TAG})."
fi

EXPECTED_HASH="$(awk -v name="${ARCHIVE_NAME}" 'NF >= 2 && $2 == name { print $1; exit }' "${TMP_DIR}/checksums.txt")"
if [ -z "${EXPECTED_HASH}" ] || ! [[ "${EXPECTED_HASH}" =~ ^[0-9a-fA-F]{64}$ ]]; then
  echo "Error: Invalid or missing SHA256 entry for ${ARCHIVE_NAME} in checksums.txt." >&2
  echo "Aborting installation. To build from source instead, run with POSTOFFICE_FROM_SOURCE=1." >&2
  exit 1
fi
EXPECTED_HASH="$(printf '%s' "${EXPECTED_HASH}" | tr '[:upper:]' '[:lower:]')"
ACTUAL_HASH="$(${SHA256_CMD} "${TMP_DIR}/${ARCHIVE_NAME}" | awk '{print tolower($1)}')"

if [ "${ACTUAL_HASH}" != "${EXPECTED_HASH}" ]; then
  echo "Error: SHA256 checksum mismatch for ${ARCHIVE_NAME}." >&2
  echo "  Expected: ${EXPECTED_HASH}" >&2
  echo "  Actual:   ${ACTUAL_HASH}" >&2
  echo "Aborting installation. To build from source instead, run with POSTOFFICE_FROM_SOURCE=1." >&2
  exit 1
fi

ENTRIES="$(tar -tzf "${TMP_DIR}/${ARCHIVE_NAME}")"
ENTRY_COUNT="$(printf '%s\n' "${ENTRIES}" | awk 'NF > 0 { c++ } END { print c + 0 }')"
FIRST_ENTRY="$(printf '%s\n' "${ENTRIES}" | awk 'NF > 0 { print; exit }')"
if [ "${ENTRY_COUNT}" -ne 1 ] || { [ "${FIRST_ENTRY}" != "postoffice" ] && [ "${FIRST_ENTRY}" != "./postoffice" ]; }; then
  echo "Error: Unexpected archive contents in ${ARCHIVE_NAME}." >&2
  echo "Aborting installation. To build from source instead, run with POSTOFFICE_FROM_SOURCE=1." >&2
  exit 1
fi

EXTRACT_DIR="${TMP_DIR}/extract"
mkdir -p "${EXTRACT_DIR}"
tar -xzf "${TMP_DIR}/${ARCHIVE_NAME}" -C "${EXTRACT_DIR}"

EXTRACTED_BIN="${EXTRACT_DIR}/postoffice"
if [ ! -f "${EXTRACTED_BIN}" ] || [ -L "${EXTRACTED_BIN}" ]; then
  echo "Error: Extracted binary is missing or is a symbolic link." >&2
  exit 1
fi

BIN_DIR="${PLUGIN_ROOT}/bin"
mkdir -p "${BIN_DIR}"
TMP_BIN="${BIN_DIR}/.postoffice.tmp.$$"
cp "${EXTRACTED_BIN}" "${TMP_BIN}"
chmod 0755 "${TMP_BIN}"
mv -f "${TMP_BIN}" "${BIN_DIR}/postoffice"

echo "Installed prebuilt binary (${TAG}): ${BIN_DIR}/postoffice"
