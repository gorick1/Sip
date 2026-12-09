#!/bin/bash
# Build, sign and (optionally) publish a SipDeck release.
#
#   scripts/release.sh 1.2.0 ~/keys/sipdeck-release.key [notes.md]
#
# Builds static linux/amd64 and linux/arm64 binaries with the version and
# release key baked in, writes dist/manifest.json(.sig) and one upload bundle
# per platform, and prints the gh command that publishes them as a GitHub
# release (free). Keep the private key off the PBX.
set -euo pipefail
VERSION=${1:?version, e.g. 1.2.0}
KEY=${2:?path to the private release key}
NOTES=${3:-}
cd "$(dirname "$0")/.."
DIST=dist/$VERSION
rm -rf "$DIST"; mkdir -p "$DIST"

PUB=$(grep -o '"[A-Za-z0-9+/=]\{44\}"' internal/update/keys.go | tr -d '"' | paste -sd, -)
if [ -z "$PUB" ]; then
  echo "internal/update/keys.go has no public key yet. Run: go run ./cmd/sipdeck-release keygen -out $KEY" >&2
  exit 1
fi

for ARCH in amd64 arm64; do
  echo "==> linux/$ARCH"
  CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION" -o "$DIST/sipdeck-linux-$ARCH" ./cmd/sipdeck
done

go run ./cmd/sipdeck-release sign -key "$KEY" -version "$VERSION" ${NOTES:+-notes "$NOTES"} -out "$DIST" \
  "$DIST/sipdeck-linux-amd64" "$DIST/sipdeck-linux-arm64"
go run ./cmd/sipdeck-release verify "$DIST/manifest.json"

echo
echo "Publish with:"
echo "  gh release create v$VERSION ${NOTES:+-F $NOTES} $DIST/manifest.json $DIST/manifest.json.sig $DIST/sipdeck-linux-amd64 $DIST/sipdeck-linux-arm64 $DIST/sipdeck-$VERSION-linux-*.tar.gz"
