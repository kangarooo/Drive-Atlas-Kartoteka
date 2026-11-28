**Preview of the Rust rewrite of Drive Atlas** – now complete: terminal, terminal UI and window app.

It uses the same catalog as the Go version (drives, file lists, markers, hashes, plans, sidecars, health history, backups), so you can use it next to the Go version on the same drives.

| Download | For |
|---|---|
| `drive-atlas-rust-linux-amd64` / `-linux-arm64` | any Linux (one static program) |
| `drive-atlas-rust-macos-arm64` / `-macos-amd64` | Mac with Apple chip / Intel |
| `drive-atlas-rust-windows-amd64.exe` / `-windows-arm64.exe` | Windows |
| `drive-atlas-window-rust-…` | the window app (put it next to `drive-atlas`; Linux needs WebKitGTK 4.1) |

New in alpha.3:

- **Drive health**: `health`, `health check|speed|history <drive>` (SMART, file system, write test, speed test), checks when a drive is plugged in, `watch`.
- **Protect**: `offload` (card to two drives, every file checked), `backups` (folders on one drive only), `reinstall check|backup|apps|restore` (app data, installed programs, `/etc`, backups as folder, tar, tar.gz, tar.zst, tar.bz2 or encrypted), `backup ls|show`, `image mount|unmount|unpack|homes|import`. Backups made by the Go version restore with this one and the other way round.
- **Terminal UI**: `drive-atlas ui`.
- **Window app**: `drive-atlas gui` and `drive-atlas-window` – the same screens and API as the Go version.
- Fixed: folder stores (`.drive-atlas.json`) travelling with folders were not read by a scan.

Command output is the same as the Go version's, so scripts keep working.
