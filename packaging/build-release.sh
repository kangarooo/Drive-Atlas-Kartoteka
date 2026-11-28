#!/bin/sh
# Builds every download for a release into dist/. Everything is named
# drive-atlas:
#   drive-atlas-windows-<arch>.exe           window app (double-click)
#   drive-atlas-terminal-windows-<arch>.exe  terminal version for Windows
#   drive-atlas-macos-<arch>.zip             "Drive Atlas.app"
#   drive-atlas-macos-<arch>                 the same program for the Terminal
#   drive-atlas-linux-<arch>                 one program: terminal UI in a terminal,
#                                            window app when started from the desktop
#   drive-atlas-linux-<arch>.tar.gz          that program + menu entry + installer
#   drive-atlas_<version>_<arch>.deb         Debian / Ubuntu / Mint package
# The window app (drive-atlas-window, a real app window made with Wails) has to
# be built on each system; the CI "desktop" job does that and leaves the
# programs in desktop-dist/. Without them the window app falls back to the
# older version that opens in the web browser.
# Usage: packaging/build-release.sh <version>
set -e
VERSION="${1:-dev}"
cd "$(dirname "$0")/.."
rm -rf dist && mkdir -p dist
LD="-s -w -X main.Version=$VERSION"
export CGO_ENABLED=0

for arch in amd64 arm64; do
  # Linux and macOS: one program for both (no terminal → window app).
  GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$LD" -o "dist/drive-atlas-linux-$arch" ./cmd/drive-atlas
  GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "$LD" -o "dist/drive-atlas-macos-$arch" ./cmd/drive-atlas
  # Windows needs two: the window app must not open a console window.
  if [ -f "desktop-dist/drive-atlas-window-windows-$arch.exe" ]; then
    cp "desktop-dist/drive-atlas-window-windows-$arch.exe" "dist/drive-atlas-windows-$arch.exe"
  else
    GOOS=windows GOARCH=$arch go build -trimpath -ldflags "$LD -H=windowsgui" \
      -o "dist/drive-atlas-windows-$arch.exe" ./cmd/drive-atlas-window
  fi
  GOOS=windows GOARCH=$arch go build -trimpath -ldflags "$LD" \
    -o "dist/drive-atlas-terminal-windows-$arch.exe" ./cmd/drive-atlas
done

# macOS: a real .app bundle, zipped.
for arch in amd64 arm64; do
  tmp=$(mktemp -d); app="$tmp/Drive Atlas.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  if [ -f "desktop-dist/drive-atlas-window-darwin-$arch" ]; then
    install -m 755 "desktop-dist/drive-atlas-window-darwin-$arch" "$app/Contents/MacOS/drive-atlas"
  else
    GOOS=darwin GOARCH=$arch go build -trimpath -ldflags "$LD" -o "$app/Contents/MacOS/drive-atlas" ./cmd/drive-atlas-window
  fi
  sed "s/VERSION/${VERSION#v}/g" packaging/Info.plist > "$app/Contents/Info.plist"
  cp packaging/drive-atlas.icns "$app/Contents/Resources/drive-atlas.icns"
  printf 'APPL????' > "$app/Contents/PkgInfo"
  (cd "$tmp" && zip -qry "$OLDPWD/dist/drive-atlas-macos-$arch.zip" "Drive Atlas.app")
  rm -rf "$tmp"
done

# Linux: program + menu entry + installer.
for arch in amd64 arm64; do
  tmp=$(mktemp -d); dir="$tmp/drive-atlas-linux-$arch"; mkdir -p "$dir"
  cp "dist/drive-atlas-linux-$arch" "$dir/drive-atlas"
  [ -f "desktop-dist/drive-atlas-window-linux-$arch" ] && install -m 755 "desktop-dist/drive-atlas-window-linux-$arch" "$dir/drive-atlas-window"
  cp packaging/drive-atlas.desktop packaging/drive-atlas.png packaging/install.sh "$dir/"
  printf 'Drive Atlas %s\n\n./install.sh       adds Drive Atlas to your applications menu and drive-atlas to ~/.local/bin\n./drive-atlas      in a terminal: the terminal version\n./drive-atlas gui  the window app (drive-atlas-window; in the browser on systems older than Ubuntu 24.04)\n' "$VERSION" > "$dir/README.txt"
  tar -C "$tmp" -czf "dist/drive-atlas-linux-$arch.tar.gz" "drive-atlas-linux-$arch"
  rm -rf "$tmp"
done

# Debian / Ubuntu / Mint package: drive-atlas_<version>_<arch>.deb
if command -v dpkg-deb >/dev/null 2>&1; then
  V="${VERSION#v}"
  case "$V" in [0-9]*) ;; *) V="0.0.0-$V" ;; esac
  for arch in amd64 arm64; do
    tmp=$(mktemp -d); root="$tmp/pkg"
    mkdir -p "$root/DEBIAN" "$root/usr/bin" "$root/usr/share/applications" "$root/usr/share/icons/hicolor/256x256/apps" "$root/usr/share/doc/drive-atlas"
    install -m 755 "dist/drive-atlas-linux-$arch" "$root/usr/bin/drive-atlas"
    recommends=""
    if [ -f "desktop-dist/drive-atlas-window-linux-$arch" ]; then
      install -m 755 "desktop-dist/drive-atlas-window-linux-$arch" "$root/usr/bin/drive-atlas-window"
      mkdir -p "$root/etc/apparmor.d"
      install -m 644 packaging/apparmor-drive-atlas-window "$root/etc/apparmor.d/drive-atlas-window"
      echo /etc/apparmor.d/drive-atlas-window > "$root/DEBIAN/conffiles"
      cat > "$root/DEBIAN/postinst" <<'POST'
#!/bin/sh
# Load the AppArmor profile that lets the window's web view use its sandbox.
if [ "$1" = configure ] && command -v apparmor_parser >/dev/null 2>&1 && [ -d /sys/kernel/security/apparmor ]; then
  apparmor_parser -r -T -W /etc/apparmor.d/drive-atlas-window 2>/dev/null || true
fi
exit 0
POST
      chmod 755 "$root/DEBIAN/postinst"
      recommends="Recommends: libgtk-4-1, libwebkitgtk-6.0-4
"
    fi
    install -m 644 packaging/drive-atlas.desktop "$root/usr/share/applications/drive-atlas.desktop"
    install -m 644 packaging/drive-atlas.png "$root/usr/share/icons/hicolor/256x256/apps/drive-atlas.png"
    install -m 644 LICENSE "$root/usr/share/doc/drive-atlas/copyright"
    cat > "$root/DEBIAN/control" <<CTRL
Package: drive-atlas
Version: $V
Section: utils
Priority: optional
Architecture: $arch
Maintainer: Drive Atlas <https://github.com/kangarooo/Drive-Atlas-Kartoteka>
Homepage: https://github.com/kangarooo/Drive-Atlas-Kartoteka
Suggests: smartmontools, rclone
${recommends}Description: card index for all your drives
 Catalogues every drive you plug in – files, folders and photo previews –
 so you can browse and search them even when they are unplugged. One
 program, drive-atlas: the window app from the applications menu, the
 terminal version in a terminal.
CTRL
    chmod -R go-w "$root"
    dpkg-deb --root-owner-group --build "$root" "dist/drive-atlas_${V}_${arch}.deb" >/dev/null
    rm -rf "$tmp"
  done
fi

cd dist && sha256sum * > SHA256SUMS && ls -la
