#!/bin/sh
# Install a user-local Go toolchain into ~/.local/go (no sudo required).
# Usage: sh scripts/install-go.sh [version]   (default: latest known good)
set -eu

VERSION="${1:-1.27.4}"

case "$(uname -m)" in
    x86_64) GOARCH=amd64 ;;
    aarch64 | arm64) GOARCH=arm64 ;;
    *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
case "$(uname -s)" in
    Linux) GOOS=linux ;;
    Darwin) GOOS=darwin ;;
    *) echo "unsupported OS: $(uname -s)" >&2; exit 1 ;;
esac

URL="https://go.dev/dl/go${VERSION}.${GOOS}-${GOARCH}.tar.gz"
ARCHIVE="$(mktemp "${TMPDIR:-/tmp}/go-toolchain.XXXXXX.tar.gz")"
cleanup() { rm -f "$ARCHIVE"; }
trap cleanup EXIT

curl -fsSL "$URL" -o "$ARCHIVE"

# Verify the checksum published for this exact archive before extracting.
checksums="$(curl -fsSL "https://go.dev/dl/?mode=json&include=all" 2>/dev/null || true)"
expected="$(printf '%s' "$checksums" | grep -A4 "\"filename\": \"go${VERSION}.${GOOS}-${GOARCH}.tar.gz\"" | grep '"sha256"' | head -n1 | sed 's/.*"sha256": *"\([a-f0-9]*\)".*/\1/')"
if [ -z "$expected" ]; then
    echo "warning: could not fetch the published checksum; refusing to install an unverified toolchain" >&2
    exit 1
fi
verify() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum -c >/dev/null 2>&1
    else
        shasum -a 256 -c >/dev/null 2>&1
    fi
}
printf '%s  %s\n' "$expected" "$ARCHIVE" | verify || {
    echo "checksum mismatch for $URL; aborting" >&2
    exit 1
}

# Replace any previous installation instead of merging into it.
if [ -d "$HOME/.local/go" ]; then
    rm -rf "$HOME/.local/go"
fi
mkdir -p "$HOME/.local"
tar -C "$HOME/.local" -xzf "$ARCHIVE"

echo "Go $VERSION installed at $HOME/.local/go"
case ":$PATH:" in
    *":$HOME/.local/go/bin:"*) ;;
    *) echo "Add to your shell profile: export PATH=\"$HOME/.local/go/bin:$PATH\"" ;;
esac
