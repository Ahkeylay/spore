#!/usr/bin/env sh
# Generates Homebrew (spore.rb), Scoop (spore.json), and WinGet manifest files
# stamped with exact release version & SHA-256 hashes from dist/SHA256SUMS.txt.
set -eu

VERSION="${1:?usage: gen-packages.sh <version-tag> <dist-dir>}"
DIST_DIR="${2:-dist}"
VER_NUM="${VERSION#v}"
REPO="Ahkeylay/spore"
BASE="https://github.com/${REPO}/releases/download/${VERSION}"

sha_of() {
  awk -v f="$1" '$2 == f || $2 == "*"f {print tolower($1); exit}' "${DIST_DIR}/SHA256SUMS.txt"
}

SHA_WIN="$(sha_of spore-windows-amd64.exe)"
SHA_MAC_ARM="$(sha_of spore-darwin-arm64)"
SHA_MAC_X64="$(sha_of spore-darwin-amd64)"
SHA_LIN_X64="$(sha_of spore-linux-amd64)"
SHA_LIN_ARM="$(sha_of spore-linux-arm64)"

mkdir -p "${DIST_DIR}/packages"

# 1. Homebrew Formula (macOS & Linux: brew install Ahkeylay/tap/spore)
cat > "${DIST_DIR}/packages/spore.rb" <<EOF
class Spore < Formula
  desc "Decentralized BitTorrent v2 + Ed25519 distribution layer for open-weight GGUF LLMs"
  homepage "https://github.com/${REPO}"
  version "${VER_NUM}"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "${BASE}/spore-darwin-arm64"
      sha256 "${SHA_MAC_ARM}"
    else
      url "${BASE}/spore-darwin-amd64"
      sha256 "${SHA_MAC_X64}"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "${BASE}/spore-linux-arm64"
      sha256 "${SHA_LIN_ARM}"
    else
      url "${BASE}/spore-linux-amd64"
      sha256 "${SHA_LIN_X64}"
    end
  end

  def install
    bin.install Dir["spore-*"].first => "spore"
  end

  test do
    assert_match "${VERSION}", shell_output("#{bin}/spore version")
  end
end
EOF

# 2. Scoop Manifest (Windows: scoop install spore.json)
cat > "${DIST_DIR}/packages/spore.json" <<EOF
{
  "version": "${VER_NUM}",
  "description": "Decentralized BitTorrent v2 + Ed25519 distribution layer for open-weight GGUF LLMs",
  "homepage": "https://github.com/${REPO}",
  "license": "MIT",
  "architecture": {
    "64bit": {
      "url": "${BASE}/spore-windows-amd64.exe#/spore.exe",
      "hash": "${SHA_WIN}"
    }
  },
  "bin": "spore.exe",
  "checkver": "github",
  "autoupdate": {
    "architecture": {
      "64bit": {
        "url": "https://github.com/${REPO}/releases/download/v\$version/spore-windows-amd64.exe#/spore.exe",
        "hash": {
          "url": "\$baseurl/SHA256SUMS.txt"
        }
      }
    }
  }
}
EOF

# 3. WinGet Portable Manifest (Windows: winget install Ahkeylay.Spore)
cat > "${DIST_DIR}/packages/Ahkeylay.Spore.yaml" <<EOF
PackageIdentifier: Ahkeylay.Spore
PackageVersion: ${VER_NUM}
PackageLocale: en-US
Publisher: Ahkeylay
PackageName: Spore
License: MIT
ShortDescription: Decentralized BitTorrent v2 + Ed25519 distribution layer for open-weight GGUF LLMs
PackageUrl: https://github.com/${REPO}
Installers:
  - Architecture: x64
    InstallerType: portable
    Commands:
      - spore
    InstallerUrl: ${BASE}/spore-windows-amd64.exe
    InstallerSha256: ${SHA_WIN}
ManifestType: singleton
ManifestVersion: 1.6.0
EOF

echo "Generated Homebrew, Scoop, and WinGet manifests in ${DIST_DIR}/packages/"
