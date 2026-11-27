#!/bin/sh
# Installs Drive Atlas for the current user (no root needed):
#   drive-atlas  – the window app (also in your applications menu)
#   kart         – the terminal version
set -e
cd "$(dirname "$0")"
BIN="$HOME/.local/bin"
APPS="$HOME/.local/share/applications"
ICONS="$HOME/.local/share/icons/hicolor/256x256/apps"
mkdir -p "$BIN" "$APPS" "$ICONS"
install -m 755 drive-atlas "$BIN/drive-atlas"
install -m 755 kart "$BIN/kart"
install -m 644 drive-atlas.png "$ICONS/drive-atlas.png"
sed "s|^Exec=.*|Exec=$BIN/drive-atlas|" drive-atlas.desktop > "$APPS/drive-atlas.desktop"
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "$APPS" >/dev/null 2>&1 || true
echo "Installed. Open \"Drive Atlas\" from your applications menu, or run: kart"
case ":$PATH:" in *":$BIN:"*) ;; *) echo "Note: add $BIN to your PATH to run kart from any terminal." ;; esac
