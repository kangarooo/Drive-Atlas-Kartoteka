**Preview of the Rust rewrite of Drive Atlas** – terminal version only so far.

It uses the same catalog as the Go version (drives, file lists, markers, hashes), so you can try it next to the Go version on the same drives.

| Download | For |
|---|---|
| `drive-atlas-rust-linux-amd64` / `-linux-arm64` | any Linux (one static program) |
| `drive-atlas-rust-macos-arm64` / `-macos-amd64` | Mac with Apple chip / Intel |
| `drive-atlas-rust-windows-amd64.exe` / `-windows-arm64.exe` | Windows |

Works: `drives`, `add`, `scan` (with created dates, photo capture date and camera, hashes), `ls`, `search`, `info`, `label`, `forget`, `fav`.
Not yet: previews, duplicates, the terminal UI, the window app, backups, health checks – use the Go version for those.
