**Drive Atlas 2.0.0 – the Rust version.** Everything the Go version does, in one small program per system, plus the window app and the terminal UI.

It uses the same catalog as the Go version (drives, file lists, markers, hashes, plans, sidecars, health history, backups), so both can be used on the same drives.

| Download | For |
|---|---|
| `drive-atlas-rust-linux-amd64` / `-linux-arm64` | any Linux (one static program) |
| `drive-atlas-rust-macos-arm64` / `-macos-amd64` | Mac with Apple chip / Intel |
| `drive-atlas-rust-windows-amd64.exe` / `-windows-arm64.exe` | Windows |
| `drive-atlas-window-rust-…` | the window app – put it next to `drive-atlas` (Linux: needs WebKitGTK 4.1, on Ubuntu 22.04 and newer) |

New in 2.0.0:

- **A new drive is plugged in** → the window app asks for its name, whether to save previews, and offers a speed test before it lists the files. Drives whose speed was never measured are asked once; test again any time from Health.
- **Scan progress**: percent done, the folder being read, files/s and MB/s – in the window app, `drive-atlas scan` and `drive-atlas ui`.
- **Unplugged during a scan?** What was read is kept and the scan continues the next time the drive is connected; files already read aren't read again.
- **Save previews on or off any time** – a checkbox on each drive card; turning it off asks whether to delete the previews saved so far. Terminal: `drive-atlas info <drive> --thumbs none|cover|all|large [--delete-previews]`.
- Fixed: buttons that send something (Sync now, Add, Save…) didn't work in the Linux window app of alpha.3; checkboxes in dialogs were laid out wrongly.

Since the alphas: drive health and speed tests, card offload to two drives, before-reinstall backups (folder, tar, tar.gz, tar.zst, tar.bz2, encrypted – interchangeable with the Go version), disk images, the terminal UI (`drive-atlas ui`) and the window app (`drive-atlas gui`).

Command output is the same as the Go version's, so scripts keep working.
