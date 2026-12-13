#!/usr/bin/env sh
# Install spore on Linux or macOS with SHA-256 checksum verification.
# Usage: curl -fsSL https://raw.githubusercontent.com/Ahkeylay/spore/main/scripts/install.sh | sh
set -eu

REPO="Ahkeylay/spore"
VERSION="${SPORE_VERSION:-latest}"
INSTALL_DIR="${SPORE_INSTALL_DIR:-$HOME/.local/bin}"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"

case "$OS" in
  linux)  OS_TAG="linux" ;;
  darwin) OS_TAG="darwin" ;;
  *)
    echo "error: unsupported OS '$OS' (use scripts/install.ps1 on Windows)" >&2
    exit 1
    ;;
esac

case "$ARCH" in
  x86_64|amd64)  ARCH_TAG="amd64" ;;
  arm64|aarch64) ARCH_TAG="arm64" ;;
  *)
    echo "error: unsupported architecture '$ARCH'" >&2
    exit 1
    ;;
esac

ASSET="spore-${OS_TAG}-${ARCH_TAG}"
if [ "$VERSION" = "latest" ]; then
  BASE_URL="https://github.com/${REPO}/releases/latest/download"
else
  BASE_URL="https://github.com/${REPO}/releases/download/${VERSION}"
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "[spore] Downloading ${ASSET} (${VERSION})..."
curl -fsSL "${BASE_URL}/${ASSET}" -o "${TMP_DIR}/${ASSET}"
curl -fsSL "${BASE_URL}/SHA256SUMS.txt" -o "${TMP_DIR}/SHA256SUMS.txt"

EXPECTED="$(awk -v f="$ASSET" '$2 == f || $2 == "*"f {print tolower($1); exit}' "${TMP_DIR}/SHA256SUMS.txt")"
if [ -z "$EXPECTED" ]; then
  echo "error: could not find ${ASSET} in SHA256SUMS.txt" >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  ACTUAL="$(sha256sum "${TMP_DIR}/${ASSET}" | awk '{print tolower($1)}')"
elif command -v shasum >/dev/null 2>&1; then
  ACTUAL="$(shasum -a 256 "${TMP_DIR}/${ASSET}" | awk '{print tolower($1)}')"
else
  echo "error: neither sha256sum nor shasum found to verify download" >&2
  exit 1
fi

if [ "$ACTUAL" != "$EXPECTED" ]; then
  echo "error: SHA-256 mismatch! expected ${EXPECTED}, got ${ACTUAL}" >&2
  exit 1
fi
echo "[spore] SHA-256 verified (${ACTUAL})"

mkdir -p "$INSTALL_DIR"
chmod +x "${TMP_DIR}/${ASSET}"
mv "${TMP_DIR}/${ASSET}" "${INSTALL_DIR}/spore"

echo ""
echo "Installed spore -> ${INSTALL_DIR}/spore"
case ":$PATH:" in
  *":${INSTALL_DIR}:"*)
    echo ""
    echo "Get started:"
    echo "  spore                                   # open interactive TUI"
    echo "  spore chat unsloth/Qwen3-4B-GGUF:auto   # pull & chat with auto GPU fit"
    echo "  spore share <model.gguf>                # 1-command LAN P2P share"
    ;;
  *)
    echo ""
    echo "Add ${INSTALL_DIR} to your PATH to run 'spore' from anywhere:"
    echo "  export PATH=\"${INSTALL_DIR}:\$PATH\""
    echo ""
    echo "Or launch right now:"
    echo "  ${INSTALL_DIR}/spore"
    ;;
esac
