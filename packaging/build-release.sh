#!/bin/sh
# Builds every download for a release into dist/:
#   terminal:  kart-<os>-<arch>[.exe]
#   window app: DriveAtlas-windows-<arch>.exe, DriveAtlas-macos-<arch>.zip,
#               DriveAtlas-linux-<arch>.tar.gz (app + terminal + menu entry)
# Usage: packaging/build-release.sh <version>
set -e
VERSION="${1:-dev}"
cd "$(dirname "$0")/.."
rm -rf dist && mkdir -p dist
LD="-s -w -X main.Version=$VERSION"
export CGO_ENABLED=0

for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os=${t%/*}; arch=${t#*/}; ext=""; [ "$os" = windows ] && ext=.exe
  GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$LD" -o "dist/kart-$os-$arch$ext" ./cmd/kart
done

# Windows: no console window.
for arch in amd64 arm64; do
  GOOS=windows GOARCH=$arch go build -trimpath -ldflags "$LD -H=windowsgui" \
    -o "dist/DriveAtlas-windows-$arch.exe" ./cmd/kart-gui
done

# macOS: a real .app bundle, zipped.
for arch in amd64 arm64; do
  tmp=$(mktemp -d); app="$tmp/Drive Atlas.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "$LD" -o "$app/Contents/MacOS/DriveAtlas" ./cmd/kart-gui
  sed "s/VERSION/${VERSION#v}/g" packaging/Info.plist > "$app/Contents/Info.plist"
  cp packaging/DriveAtlas.icns "$app/Contents/Resources/DriveAtlas.icns"
  printf 'APPL????' > "$app/Contents/PkgInfo"
  (cd "$tmp" && zip -qry "$OLDPWD/dist/DriveAtlas-macos-$arch.zip" "Drive Atlas.app")
  rm -rf "$tmp"
done

# Linux: window app + terminal version + menu entry + installer.
for arch in amd64 arm64; do
  tmp=$(mktemp -d); dir="$tmp/DriveAtlas-linux-$arch"; mkdir -p "$dir"
  GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$LD" -o "$dir/drive-atlas" ./cmd/kart-gui
  cp "dist/kart-linux-$arch" "$dir/kart"
  cp packaging/drive-atlas.desktop packaging/drive-atlas.png packaging/install.sh "$dir/"
  printf 'Drive Atlas %s\n\nWindow app:   ./drive-atlas   (or run ./install.sh to add it to your menu)\nTerminal app: ./kart\n' "$VERSION" > "$dir/README.txt"
  tar -C "$tmp" -czf "dist/DriveAtlas-linux-$arch.tar.gz" "DriveAtlas-linux-$arch"
  rm -rf "$tmp"
done

cd dist && sha256sum * > SHA256SUMS && ls -la
