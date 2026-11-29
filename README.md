# AstraVita.pro Drive Atlas – Rust version

**A card index for all your drives.** Plug a drive in once, and Drive Atlas
remembers every file and folder on it – with dates, sizes and photo details –
so you can browse and search it even when it is unplugged.

This is the **Rust version** (branch `main`, also `drive-atlas-rust`), a complete rewrite of the Go version. Every part of
the Go version has been ported (the table below), plus a few new things.

| Branch | Language | Window app | Releases |
|---|---|---|---|
| `drive-atlas-go-wails` (was `main` until 2.0.0) | Go | own app window (Wails), since 1.8.0 | `v1.8.0`… titled "· Go · app window (Wails)", extra tags `go-wails-v…` |
| `drive-atlas-go-web` | Go | in the web browser (0.1.0 – 1.7.0) | titled "· Go · browser window", extra tags `go-web-v…` |
| **`main`**, `drive-atlas-rust` | **Rust** | own app window (wry: WebView2 / WKWebView / WebKitGTK) | **`rust-v2.0.0`…** titled "· Rust · terminal and app window" (the `-alpha` ones before it were previews) |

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
| Drive health (`health`, `health check/speed/history`: SMART, file system, write test, speed test, history), `watch` | ✅ |
| Card offload to two drives (`offload`), one-drive-only folders (`backups`) | ✅ |
| Before reinstalling (`reinstall check/backup/apps/restore`): app data, installed programs, `/etc`; backups as folder, tar, tar.gz, tar.zst, tar.bz2 or encrypted – **interchangeable with the Go version both ways**; `backup ls/show` | ✅ |
| Disk images (`image mount/unmount/unpack/homes/import`) | ✅ |
| Terminal UI (`ui`, ratatui): sidebar, two panels with copy/move/compare/undo, search, preview with pictures | ✅ |
| Window app (`gui`, `drive-atlas-window`): the same screens (`ui/index.html`) and the same 57 API routes as Go | ✅ |
| New drive popup with naming and speed test, scan progress (percent, folder, speed), interrupted scans continue, previews on/off any time | ✅ new in 2.0.0 |

## Install

Download from the [latest release](https://github.com/kangarooo/Drive-Atlas-Kartoteka/releases/latest):
`.deb` for Ubuntu/Kubuntu/Debian (`sudo apt install ./drive-atlas_<version>_amd64.deb`, upgrades 1.x),
`.tar.gz` with `install.sh` for other Linux, a `.zip` with the Mac app, or the `.exe` for Windows.
The release notes have a table of which file is for which computer.

## Plugging in a drive

- **A new drive** – the window app asks for its name and where it is kept, whether to save
  previews, and offers a **speed test** (a 256 MB test file, written, read back, deleted).
  Then it lists the files. You are asked once per drive; add it later from the sidebar.
- **A known drive whose speed was never measured** – asked once; test again any time from
  *Health* (or `drive-atlas health speed <drive>`).
- **While it is scanned** you see how far it is (percent of the used space, or of what the
  last scan found), the folder being read now, and how fast (files/s, MB/s) – in the window
  app's footer and drive card, in `drive-atlas scan` and in `drive-atlas ui`.
- **Unplugged in the middle of a scan?** What was read is kept, the drive is marked
  "scan interrupted", and the scan continues by itself the next time it is connected (the
  window app, `drive-atlas ui`, `drive-atlas watch --sync`), or with `drive-atlas scan`.
  Files already read aren't read again (hashes, photo details and previews are reused).
- **Previews on or off** – the *Save previews* checkbox on each drive card (or *Details*),
  any time: turning it off asks whether to keep or delete the previews saved so far;
  turning it on makes them now (or the next time the drive is connected).
  In the terminal: `drive-atlas info <drive> --thumbs none|cover|all|large [--delete-previews]`.

## Commands

All of them (`drive-atlas <command> --help` for details):

| | |
|---|---|
| **Drives** | `drives` · `add <path>` · `scan [drive]` · `info <drive> [--location …] [--notes …] [--role …] [--auto-sync …] [--thumbs …] [--delete-previews]` · `label` · `forget` · `watch [--sync]` · `open` · `qr-label` |
| **Finding** | `ls <drive>[:folder]` · `search <query…>` · `fav [add\|rm]` · `understand [--ai]` · `words` · `index-desktop` |
| **Cleaning up** | `dupes` · `similar` · `pairs` · `versions` · `folders` · `flatten` · `rename-files` · `sort` · `organize` · `diff` · `plans` · `plan` · `apply` · `undo` |
| **Photos** | `rate` · `cull sync\|sessions\|undo` · `lightroom` · `folder-store write` · `export` · `publish wordpress\|rclone` |
| **Keeping files safe** | `health [check\|speed\|history <drive>]` · `offload` · `backups` · `reinstall check\|backup\|apps\|restore` · `backup ls\|show` · `image mount\|unmount\|unpack\|homes\|import` |
| **Interfaces** | `ui` (terminal) · `gui [--browser] [--no-browser] [--addr …]` (window app; also `drive-atlas-window`) |
| **More** | `plugins` (command plugins `drive-atlas-<name>` and hooks: drive-connected, drive-checked, scan-done, offload-done, plan-applied) · `version` |

## Building

```
cargo build --release                                      # target/release/drive-atlas
cargo build --release --features window --bin drive-atlas-window   # the window app
cargo test
```

The window app needs a web view: WebView2 on Windows (built in), WKWebView on macOS,
and on Linux `libwebkit2gtk-4.1` (to build: `libwebkit2gtk-4.1-dev libgtk-3-dev`).
Without it, `drive-atlas gui` opens the same screens in the browser.

Releases are built by GitHub for Linux (static, any distribution), macOS and Windows,
each for Intel/AMD and ARM: *Actions → Rust CI → Run workflow* with a tag such as
`rust-v2.0.0`.

## License

See [LICENSE](LICENSE).
