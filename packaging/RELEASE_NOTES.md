## Which file do I download?

| Your computer | Download | What it is |
|---|---|---|
| **Windows** (most PCs) | `drive-atlas-windows-amd64.exe` | window app – double-click |
| | `drive-atlas-terminal-windows-amd64.exe` | terminal version |
| Windows on ARM | `drive-atlas-windows-arm64.exe`, `drive-atlas-terminal-windows-arm64.exe` | same, for ARM |
| **Mac** with Apple chip (M1–M4) | `drive-atlas-macos-arm64.zip` | *Drive Atlas.app* |
| | `drive-atlas-macos-arm64` | the program for the Terminal |
| Mac with Intel chip | `drive-atlas-macos-amd64.zip`, `drive-atlas-macos-amd64` | same, for Intel |
| **Linux** (most PCs) | `drive-atlas-linux-amd64.tar.gz` | program + menu entry + installer |
| | `drive-atlas-linux-amd64` | just the program |
| **Debian, Ubuntu, Mint** | `drive-atlas_*_amd64.deb` (ARM: `_arm64.deb`) – `sudo apt install ./drive-atlas_*.deb` | menu entry + `drive-atlas` command |
| Linux on ARM (Raspberry Pi etc.) | `drive-atlas-linux-arm64.tar.gz`, `drive-atlas-linux-arm64` | same, for ARM |

The window app opens in a window of its own (no browser, no network port) and runs only on your own computer: nothing is uploaded.
On Linux it needs WebKitGTK 6.0 (Ubuntu/Kubuntu 24.04+, Fedora 39+, Debian 13); on older systems it opens in your web browser instead.

**Windows:** double-click `drive-atlas-windows-amd64.exe`. If SmartScreen warns, choose *More info → Run anyway* (the app is not code-signed yet).

**Mac:** unzip, drag **Drive Atlas** to Applications, then the first time *right-click → Open → Open* (it is not notarised yet).

**Linux:** unpack, then run `./install.sh` to add **Drive Atlas** to your applications menu and `drive-atlas` to `~/.local/bin`.

**Terminal version:** run `drive-atlas` in a terminal (on macOS/Linux first `chmod +x drive-atlas-*`). `drive-atlas help` lists the commands. On Linux and macOS it is the same program as the window app: from the desktop it opens the window, in a terminal the terminal version.
