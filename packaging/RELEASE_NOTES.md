## Which file do I download?

| Your computer | Window app (click to open) | Terminal version |
|---|---|---|
| **Windows** (most PCs) | `DriveAtlas-windows-amd64.exe` | `kart-windows-amd64.exe` |
| Windows on ARM | `DriveAtlas-windows-arm64.exe` | `kart-windows-arm64.exe` |
| **Mac** with Apple chip (M1–M4) | `DriveAtlas-macos-arm64.zip` | `kart-darwin-arm64` |
| Mac with Intel chip | `DriveAtlas-macos-amd64.zip` | `kart-darwin-amd64` |
| **Linux** (most PCs) | `DriveAtlas-linux-amd64.tar.gz` (includes both) | `kart-linux-amd64` |
| Linux on ARM (Raspberry Pi etc.) | `DriveAtlas-linux-arm64.tar.gz` (includes both) | `kart-linux-arm64` |
| **Debian, Ubuntu, Mint** | `drive-atlas_*_amd64.deb` (ARM: `_arm64.deb`) – `sudo apt install ./drive-atlas_*.deb` | included |

The window app opens in your web browser, but it runs only on your own computer: nothing is uploaded.
It closes by itself a minute after you close its browser tab.

**Windows:** double-click `DriveAtlas-windows-amd64.exe`. If SmartScreen warns, choose *More info → Run anyway* (the app is not code-signed yet).

**Mac:** unzip, drag **Drive Atlas** to Applications, then the first time *right-click → Open → Open* (it is not notarised yet).

**Linux:** unpack, then run `./install.sh` to add **Drive Atlas** to your applications menu and `kart` to `~/.local/bin`. Or just run `./drive-atlas`.

**Terminal version:** run `kart` in a terminal (on macOS/Linux first `chmod +x kart-*`). `kart help` lists the commands.
