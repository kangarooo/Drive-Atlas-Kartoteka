# AstraVita.pro Drive Atlas – Rust version

**A card index for all your drives.** Plug a drive in once, and Drive Atlas
remembers every file and folder on it – with dates, sizes and photo details –
so you can browse and search it even when it is unplugged.

This branch (`drive-atlas-rust`) is a **complete rewrite in Rust**. It is
under way: the parts below marked ✅ work today. Until it has caught up, the
Go version stays the one to use day to day.

| Branch | Language | Window app | Releases |
|---|---|---|---|
| `main` | Go | own app window (Wails), since 1.8.0 | `v1.8.0`… titled "· Go · app window (Wails)", extra tags `go-wails-v…` |
| `drive-atlas-go-web` | Go | in the web browser (0.1.0 – 1.7.0) | titled "· Go · browser window", extra tags `go-web-v…` |
| **`drive-atlas-rust`** | **Rust** | coming (Tauri) | **`rust-v2.0.0-alpha.1`…** titled "· Rust · …", marked as pre-releases |

## Same catalog as the Go version

The Rust version reads and writes **exactly the same catalog** as the Go version, so both
can be used on the same computer and the same drives, one after the other:

- `drives.json`, `files/<drive id>.jsonl.gz`, `favorites.json`, `thumbs/` in the same
  folder (`~/.config/drive-atlas`, `~/Library/Application Support/drive-atlas`,
  `%AppData%\drive-atlas`, or `$DRIVE_ATLAS_HOME`);
- the hidden `.drive-atlas-id` marker on drives (an old `.kart-id` is recognised and renamed);
- the same quick and full content hashes, so duplicates match across both;
- fields the Rust version doesn't know yet are kept untouched.

Tested: a folder catalogued by the Go version and rescanned by the Rust version gives a
byte-for-byte identical file list, including the photo's capture date and camera, and
the Go version reads the Rust-written catalog.

## What works so far

| | Status |
|---|---|
| Drive detection – Linux, macOS, Windows; marker or UUID/serial; boot/EFI/recovery partitions hidden | ✅ |
| Folders on this computer (home folder and folders inside it; nothing written there) | ✅ |
| Scanning: size, modified and **created** dates, **photo capture date and camera (EXIF)**, quick/full hashes; unchanged files keep previews, picture words and ratings | ✅ |
| Search language (words, `-exclude`, `ext:`, `type:`, `drive:`, `online`, `size>`, `date:`, `created:`, `modified-after:`, `camera:`, `tag:`, `rating>=`, `label:` …) | ✅ |
| Commands: `drives`, `add`, `scan`, `ls -l/-r/--json`, `search`, `info`, `label`, `forget`, `fav`, `open`, `version` – same output as the Go version | ✅ |
| Previews (thumbnails, RAW embedded previews), photo fingerprints, colour words | ✅ |
| Duplicates (`dupes`), similar photos (`similar`), RAW+JPEG pairs (`pairs`) | ✅ |
| Versions (`versions`), compare files (`diff`: text, Word, OpenOffice, PowerPoint, PDF, EPUB, Excel, ODS, CSV, pictures) | ✅ |
| Folder merge (`folders`), `flatten`, `rename-files`, `sort`, `organize` – all as plans with `apply`/`undo` (same plan files as Go) | ✅ |
| Ratings and labels in XMP sidecars (`rate`, `cull`), Lightroom catalogs (`lightroom`), folder stores | ✅ |
| `export` (presets, watermark, GPS removed), `publish wordpress` / `publish rclone` | ✅ |
| Plugins and hooks, QR drive labels (`qr-label`), photo words (`understand`, `--ai` with Ollama), `words`, `index-desktop` | ✅ |
| Drive health (SMART, speed test, history), watch | next |
| Offload, backups, before-reinstall (apps, app data, `/etc`), vault, disk images | planned |
| Terminal UI (ratatui) | planned |
| Window app (reusing the same screens: `ui/index.html`) | planned |

## Commands

```
drive-atlas drives                    catalogued drives (online/offline) and new ones
drive-atlas add <path> [--label …]    add the drive containing <path> (or ~/a folder) and scan it
drive-atlas scan [drive] [--hash quick|full]
drive-atlas ls <drive>[:folder] [-l] [--json]
drive-atlas search <query…>           e.g. drive-atlas search ext:cr3 smith date:2024-06
drive-atlas info <drive> [--location "shelf B"] [--notes …] [--role backup] [--auto-sync false]
drive-atlas label <drive> <new label>
drive-atlas forget <drive>
drive-atlas fav [add|rm <drive>:<path>]
drive-atlas version
```

## Building

```
cargo build --release      # target/release/drive-atlas (about 1.7 MB)
cargo test
```

Releases are built by GitHub for Linux (static, any distribution), macOS and Windows,
each for Intel/AMD and ARM: *Actions → Rust CI → Run workflow* with a tag such as
`rust-v2.0.0-alpha.1`.

## License

See [LICENSE](LICENSE).
