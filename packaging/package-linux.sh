#!/bin/sh
# Builds the Linux packages of the Rust version from the release programs:
#   drive-atlas_<version>_<arch>.deb     (installs to /usr; upgrades the Go 1.x package)
#   drive-atlas-rust-linux-<arch>.tar.gz (unpack and run ./install.sh – no root needed)
# usage: package-linux.sh <version> <amd64|arm64> <drive-atlas> <drive-atlas-window or ""> <out dir>
set -eu
ver=$1 arch=$2 term=$3 win=$4 out=$5
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# ---- .deb
root="$work/deb"
install -D -m 755 "$term" "$root/usr/bin/drive-atlas"
[ -n "$win" ] && install -D -m 755 "$win" "$root/usr/bin/drive-atlas-window"
install -D -m 644 "$here/drive-atlas.desktop" "$root/usr/share/applications/drive-atlas.desktop"
install -D -m 644 "$here/drive-atlas.png" "$root/usr/share/icons/hicolor/256x256/apps/drive-atlas.png"
install -D -m 644 "$here/apparmor-drive-atlas-window" "$root/etc/apparmor.d/drive-atlas-window"
install -D -m 644 "$here/../LICENSE" "$root/usr/share/doc/drive-atlas/copyright"
mkdir -p "$root/DEBIAN"
size=$(du -sk "$root/usr" "$root/etc" | awk '{s+=$1} END {print s}')
cat > "$root/DEBIAN/control" <<CTL
Package: drive-atlas
Version: $ver
Section: utils
Priority: optional
Architecture: $arch
Installed-Size: $size
Maintainer: Drive Atlas <https://github.com/kangarooo/Drive-Atlas-Kartoteka>
Homepage: https://github.com/kangarooo/Drive-Atlas-Kartoteka
Recommends: libwebkit2gtk-4.1-0, libgtk-3-0t64 | libgtk-3-0
Suggests: smartmontools, rclone, zstd
Description: card index for all your drives
 Catalogues every drive you plug in – files, folders and photo previews –
 so you can browse and search them even when they are unplugged.
 Open "Drive Atlas" from the applications menu for the window app, or run
 drive-atlas in a terminal (drive-atlas ui for the terminal browser).
 This is the Rust version (2.x); it uses the same catalog as the Go 1.x one.
CTL
echo "/etc/apparmor.d/drive-atlas-window" > "$root/DEBIAN/conffiles"
cat > "$root/DEBIAN/postinst" <<'PI'
#!/bin/sh
# Load the AppArmor profile that lets the window's web view use its sandbox
# (Ubuntu 24.04 and newer restrict the user namespaces it needs).
if [ "$1" = configure ] && command -v apparmor_parser >/dev/null 2>&1 && [ -d /sys/kernel/security/apparmor ]; then
  apparmor_parser -r -T -W /etc/apparmor.d/drive-atlas-window 2>/dev/null || true
fi
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q /usr/share/applications || true
exit 0
PI
chmod 755 "$root/DEBIAN/postinst"
mkdir -p "$out"
dpkg-deb --root-owner-group -Zxz --build "$root" "$out/drive-atlas_${ver}_${arch}.deb" >/dev/null

# ---- .tar.gz for a per-user install
t="$work/drive-atlas-rust-linux-$arch"
mkdir -p "$t"
install -m 755 "$term" "$t/drive-atlas"
[ -n "$win" ] && install -m 755 "$win" "$t/drive-atlas-window"
cp "$here/drive-atlas.desktop" "$here/drive-atlas.png" "$t/"
install -m 755 "$here/install.sh" "$t/install.sh"
tar -C "$work" -czf "$out/drive-atlas-rust-linux-$arch.tar.gz" "drive-atlas-rust-linux-$arch"
echo "built drive-atlas_${ver}_${arch}.deb and drive-atlas-rust-linux-$arch.tar.gz"
