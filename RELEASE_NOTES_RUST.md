**Drive Atlas 2.0.1 – the Rust version.** Now with installers again: `.deb` for Ubuntu/Kubuntu/Debian (upgrades an installed 1.x), a Mac app, and a per-user Linux install.

## Which file do I download?

| Your computer | Download | How to open it |
|---|---|---|
| **Ubuntu, Kubuntu, Debian, Mint** (most PCs) | `drive-atlas_2.0.1_amd64.deb` | double-click it (Discover / Software installs it), or `sudo apt install ./drive-atlas_2.0.1_amd64.deb`. Replaces Drive Atlas 1.x. Then open **Drive Atlas** from the applications menu. |
| the same, on ARM (Raspberry Pi 5…) | `drive-atlas_2.0.1_arm64.deb` | the same |
| **Other Linux**, or without root | `drive-atlas-rust-linux-amd64.tar.gz` (or `-arm64`) | unpack, run `./install.sh` – installs to `~/.local/bin` and the applications menu |
| **Mac with Apple chip** (M1…M4) | `drive-atlas-rust-macos-arm64.zip` | unzip, move **Drive Atlas** to Applications. The first time: right-click → Open (or System Settings → Privacy & Security → Open Anyway), as it isn't from the App Store |
| **Mac with Intel** | `drive-atlas-rust-macos-amd64.zip` | the same |
| **Windows** | `drive-atlas-window-rust-windows-amd64.exe` | double-click. If Windows says "protected your PC": More info → Run anyway |
| Windows on ARM | `drive-atlas-window-rust-windows-arm64.exe` | the same |
| Terminal only, any system | `drive-atlas-rust-<system>` | run it in a terminal (on Linux/Mac first `chmod +x`) |

The window app needs a web view: built into Windows 10/11 and macOS; on Linux WebKitGTK 4.1 (the `.deb` pulls it in). Without it Drive Atlas opens in the web browser instead.

All versions use the same catalog (`~/.config/drive-atlas`), also the Go 1.x one: your drives, file lists and previews are kept when you upgrade.

## New in 2.0.1

- Installers: `.deb` (amd64, arm64), Linux `.tar.gz` with `install.sh`, Mac app in a `.zip`; the Linux window app for ARM too.
- The window has the Drive Atlas icon (also in the task bar).

## New in 2.0.0

- **A new drive is plugged in** → the window app asks for its name, whether to save previews, and offers a speed test before it lists the files. Drives whose speed was never measured are asked once; test again any time from Health.
- **Scan progress**: percent done, the folder being read, files/s and MB/s – in the window app, `drive-atlas scan` and `drive-atlas ui`.
- **Unplugged during a scan?** What was read is kept and the scan continues the next time the drive is connected.
- **Save previews on or off any time** – a checkbox on each drive card. Terminal: `drive-atlas info <drive> --thumbs none|cover|all|large [--delete-previews]`.
- Everything the Go version does: drive health and speed tests, card offload to two drives, before-reinstall backups, disk images, the terminal UI (`drive-atlas ui`) and the window app.

Command output is the same as the Go version's, so scripts keep working.
