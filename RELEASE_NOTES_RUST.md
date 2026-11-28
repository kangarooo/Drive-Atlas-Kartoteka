**Preview of the Rust rewrite of Drive Atlas** – terminal version only so far.

It uses the same catalog as the Go version (drives, file lists, markers, hashes), so you can try it next to the Go version on the same drives.

| Download | For |
|---|---|
| `drive-atlas-rust-linux-amd64` / `-linux-arm64` | any Linux (one static program) |
| `drive-atlas-rust-macos-arm64` / `-macos-amd64` | Mac with Apple chip / Intel |
| `drive-atlas-rust-windows-amd64.exe` / `-windows-arm64.exe` | Windows |

New in alpha.2: previews, duplicates, similar photos, RAW+JPEG pairs, versions, `diff` (text, Word, OpenOffice, PowerPoint, PDF, Excel, CSV, pictures), folder merge, flatten, rename-files, sort, organize, plans with apply/undo (the same plan files as the Go version), ratings in XMP sidecars and cull sessions, Lightroom catalogs, folder stores, export with presets and watermarks, publishing to WordPress or with rclone, plugins and hooks, QR drive labels, photo words (with Ollama for `--ai`), desktop search index.

Command output is the same as the Go version's, so scripts keep working.

Not yet: drive health checks, offload/backups/before-reinstall, the terminal UI and the window app – use the Go version for those.
