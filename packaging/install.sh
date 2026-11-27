#!/bin/sh
# Installs Drive Atlas for the current user (no root needed):
#   ~/.local/bin/drive-atlas   – one program: the terminal version in a terminal,
#                                the window app from the applications menu
set -e
cd "$(dirname "$0")"
BIN="$HOME/.local/bin"
APPS="$HOME/.local/share/applications"
ICONS="$HOME/.local/share/icons/hicolor/256x256/apps"
mkdir -p "$BIN" "$APPS" "$ICONS"
install -m 755 drive-atlas "$BIN/drive-atlas"
install -m 644 drive-atlas.png "$ICONS/drive-atlas.png"
sed "s|^Exec=.*|Exec=$BIN/drive-atlas gui --quit-when-closed|" drive-atlas.desktop > "$APPS/drive-atlas.desktop"
# Remove what versions before 1.4 installed under the old names.
rm -f "$BIN/kart"
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$APPS" >/dev/null 2>&1 || true
echo "Installed. Open \"Drive Atlas\" from your applications menu, or run: drive-atlas"
case ":$PATH:" in *":$BIN:"*) ;; *) echo "Note: add $BIN to your PATH to run drive-atlas from any terminal." ;; esac
