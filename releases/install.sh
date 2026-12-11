#!/bin/sh
# Install a released go-di-compile binary.
#
#   curl -fsSL https://raw.githubusercontent.com/yireo/go-di-compile/main/releases/install.sh | sh
#
# Environment:
#   VERSION      release tag to install, e.g. v1.2.0 (default: latest)
#   INSTALL_DIR  target directory (default: /usr/local/bin if writable, else $HOME/.local/bin)
#   DOWNLOAD_URL override the release download base (for mirrors), e.g. https://example.com/go-di-compile/v1.2.0
set -eu

REPO="yireo/go-di-compile"
BINARY="go-di-compile"
VERSION="${VERSION:-latest}"

fail() {
	echo "install.sh: $*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || fail "required command not found: $1"
}

need curl
need tar
need uname

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "unsupported OS: $(uname -s)" ;;
esac

case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "unsupported architecture: $(uname -m)" ;;
esac

if [ "$VERSION" = "latest" ]; then
	# The /releases/latest page redirects to /releases/tag/<tag>.
	url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
		fail "could not resolve latest release"
	VERSION="${url##*/}"
	case "$VERSION" in
	v*) ;;
	*) fail "no release found for $REPO" ;;
	esac
fi

if [ -z "${INSTALL_DIR:-}" ]; then
	if [ -w /usr/local/bin ]; then
		INSTALL_DIR=/usr/local/bin
	else
		INSTALL_DIR="$HOME/.local/bin"
	fi
fi

archive="${BINARY}_${VERSION}_${os}_${arch}"
base="${DOWNLOAD_URL:-https://github.com/$REPO/releases/download/$VERSION}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

echo "Downloading $BINARY $VERSION ($os/$arch)"
curl -fsSL -o "$tmp/$archive.tar.gz" "$base/$archive.tar.gz" || fail "download failed: $base/$archive.tar.gz"
curl -fsSL -o "$tmp/SHA256SUMS" "$base/SHA256SUMS" || fail "download failed: $base/SHA256SUMS"

expected=$(grep " $archive.tar.gz\$" "$tmp/SHA256SUMS" | cut -d' ' -f1)
[ -n "$expected" ] || fail "no checksum for $archive.tar.gz"
if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$tmp/$archive.tar.gz" | cut -d' ' -f1)
else
	actual=$(shasum -a 256 "$tmp/$archive.tar.gz" | cut -d' ' -f1)
fi
[ "$expected" = "$actual" ] || fail "checksum mismatch for $archive.tar.gz"

tar -xzf "$tmp/$archive.tar.gz" -C "$tmp"
mkdir -p "$INSTALL_DIR"
install -m 0755 "$tmp/$archive/$BINARY" "$INSTALL_DIR/$BINARY" 2>/dev/null ||
	{ cp "$tmp/$archive/$BINARY" "$INSTALL_DIR/$BINARY" && chmod 0755 "$INSTALL_DIR/$BINARY"; }

echo "Installed $INSTALL_DIR/$BINARY"
case ":$PATH:" in
*":$INSTALL_DIR:"*) ;;
*) echo "Note: $INSTALL_DIR is not in your PATH" ;;
esac
