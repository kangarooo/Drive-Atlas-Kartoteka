# Drive Atlas · Kartoteka

**A card index for all your drives.** Plug a drive in once, and Drive Atlas
remembers every file and folder on it, with photo previews. When the drive is
back on the shelf you can still browse it, search it and see which drive holds
the file you need.

Built for photographers and anyone with a drawer full of external drives.
It runs on **Windows, macOS and Linux** in two forms that share one catalog:

- **Drive Atlas** – the window app: drives on the left, folders as picture
  cards, a preview panel, search and duplicates. It opens in your browser but
  runs only on your computer.
- **`kart`** – the terminal version (like superfile), with the same features
  plus commands for scripts.

> *Kartotēka* is Latvian for "card index". The name is pronounced *kar-to-TEH-ka*.

```
 Drive Atlas · Kartoteka                                                    2 online · 3 offline
 DRIVES                    │ Weddings SSD:/Clients/Smith/2024-06-14 │ IMG_0002.JPG
 ● Weddings SSD            │ ◩ IMG_0001.JPG        23 MB 2024-06-14 │ ● Weddings SSD
 ● Archive 2023            │ ◩ IMG_0002.JPG        24 MB 2024-06-14 │
 ○ Backup HDD #1           │ ◪ IMG_0002.CR3        41 MB 2024-06-14 │ Size       24 MB
 ○ Client – Jones          │                                        │ Taken      2024-06-14 15:30
 CONNECTED, NOT ADDED      │                                        │ Camera     Canon EOS R5
 + EOS_DIGITAL             │                                        │ Copies elsewhere: 1
                           │                                        │   Backup HDD #1: Smith/IMG_0002.JPG
                           │                                        │ ▀▀▀▀▀▀▀▀ (photo preview) ▀▀▀▀▀▀▀
```

## What it does (v0.1)

- **Recognises every drive.** A tiny hidden `.kart-id` file at the drive root
  gives it a stable identity across drive letters, mount points and computers.
  Camera cards, client drives and read-only disks can skip the marker
  (`--no-marker`); they are then recognised by a fingerprint (volume UUID or
  serial, capacity and file system). If a drive has been cloned, the copy is
  detected and gets its own identity.
- **Works offline – search first, plug in second.** The full folder tree of
  each drive is stored on your computer. Unplugged drives stay browsable (`○`)
  and show when they were last seen, how full they were and where they are
  kept ("shelf B").
- **Syncs itself.** When a catalogued drive is plugged in again, its catalog
  is brought up to date in the background (window app, terminal UI, or
  `kart watch --sync`). It can be switched off per drive.
- **Drives overview** with status, free space bars, last sync and favorites
  per drive.
- **Favorites.** Star files and folders (with a note) so they're quick to find
  again, even on unplugged drives.
- **Safe by default.** Boot, EFI and recovery partitions are never shown. The
  computer's own disk (and a separate `/home` partition) is offered only as
  "This computer – home folder", plus any folder inside your home folder
  (`~/Pictures`, `~/Documents`, …). Each folder is its own catalog entry, so
  you can add several. Nothing is ever written to this disk.
- **Previews.** One cover picture per folder by default (a frame from the
  middle of the folder, since the first is often a test shot), or a small
  preview for every photo with `--thumbs all`, or **large previews** (1024 px)
  with `--thumbs large` so photos can really be looked at while the drive is
  in a drawer. Previews are drawn right in the
  terminal and remain available while the drive is unplugged. EXIF thumbnails
  and the JPEG previews embedded in RAW files (CR2, NEF, ARW, DNG, PEF, …) are
  used, so scanning is fast.
- **Photo metadata.** Capture date, camera model and orientation are read from
  EXIF.
- **Search across all drives**, connected or not:
  `kart search smith ext:cr2,jpg date:2024-06 drive:weddings size>20mb`
- **Duplicates across drives.** Files are compared by size, then a quick hash,
  then a full SHA-256. Hashes are saved, so copies on offline drives are found
  too. Nothing is deleted.
- **Open files in their usual apps**, or show them in Explorer, Finder or
  your file manager.
- **Connect/disconnect detection**: the UI and `kart watch` notice drives
  being plugged in and unplugged.

## Install

Download from [Releases](https://github.com/kangarooo/Drive-Atlas-Kartoteka/releases):

| Your computer | Window app | Terminal version |
|---|---|---|
| Windows (most PCs) | `DriveAtlas-windows-amd64.exe` | `kart-windows-amd64.exe` |
| Windows on ARM | `DriveAtlas-windows-arm64.exe` | `kart-windows-arm64.exe` |
| Mac with Apple chip | `DriveAtlas-macos-arm64.zip` | `kart-darwin-arm64` |
| Mac with Intel chip | `DriveAtlas-macos-amd64.zip` | `kart-darwin-amd64` |
| Linux | `DriveAtlas-linux-amd64.tar.gz` (both included) | `kart-linux-amd64` |
| Linux on ARM | `DriveAtlas-linux-arm64.tar.gz` (both included) | `kart-linux-arm64` |

- **Windows:** double-click `DriveAtlas-windows-amd64.exe`. SmartScreen may
  warn because the app isn't code-signed yet: *More info → Run anyway*. Use
  Windows Terminal for the terminal version.
- **Mac:** unzip, drag *Drive Atlas* to Applications, and the first time
  *right-click → Open → Open* (it isn't notarised yet).
- **Linux:** unpack and run `./install.sh`. *Drive Atlas* then appears in your
  applications menu, and `kart` is in `~/.local/bin`.
- **Terminal version:** `chmod +x kart-*` on macOS/Linux, then run it in a
  terminal. Started without a terminal (double-clicked), `kart` opens the
  window app instead.

The window app closes by itself about a minute after you close its browser
tab. Starting it again while it's running just opens the same window. `kart gui`
starts it from a terminal.

Or build it yourself (Go 1.24+):

```sh
go install github.com/kangarooo/drive-atlas-kartoteka/cmd/kart@latest
```

## Quick start

```sh
kart drives                                   # what's connected, what's catalogued
kart add /Volumes/WD_PASSPORT --label "Weddings 2024 – SSD #3" --location "shelf B"
kart add E:\ --label "Archive 2023" --thumbs all   # Windows, previews for every photo
kart add /media/janis/EOS_DIGITAL --no-marker      # camera card: don't write to it
kart add ~                                    # this computer's home folder
kart add ~/Pictures --label "Photos on laptop"     # or just one folder in it
kart                                          # open the interactive UI
```

Then unplug the drive. It's still there:

```sh
kart search IMG_0423
kart ls "weddings:Clients/Smith"
kart dupes
```

## Commands

| Command | What it does |
|---|---|
| `kart` | Interactive terminal UI (drives · files · preview) |
| `kart gui` | The window app in your browser (`--no-browser`, `--addr`) |
| `kart drives [--json]` | List catalogued drives (online/offline) and new connected ones |
| `kart add <path>` | Register the drive containing `<path>` and scan it. Use `--label`, `--location`, `--role`, `--no-marker`, `--thumbs none\|cover\|all`, `--hash none\|quick\|full`, `--whole`, `--no-scan` |
| `kart scan [drive…]` | Rescan connected drives (all of them if none is given) |
| `kart ls <drive>[:folder] [-r]` | List a folder from the catalog, even offline |
| `kart search <query>` | Search every drive (`--limit N`, `--json`) |
| `kart dupes` | Duplicate files across drives (`--min-size`, `--quick`, `--drive`, `--json`) |
| `kart open <drive>:<path>` | Open a file in its default app |
| `kart label <drive> <new label>` | Rename (also updates the marker on the drive) |
| `kart info <drive>` | Details; set `--location`, `--notes`, `--role`, `--auto-sync=false` |
| `kart fav [add\|rm <drive>:<path> [note]]` | List or change favorites |
| `kart watch [--sync]` | Print drives as they connect / disconnect (and sync them) |
| `kart forget <drive>` | Remove from the catalog (the drive itself is not touched) |

`<drive>` can be the label, the start of the label, or the drive ID.

If `kart add` is given a folder instead of the drive root, only that folder is
scanned. Add `--whole` to scan the entire drive.

On this computer's own disk only your home folder and folders inside it can be
added (`kart add ~`, `kart add ~/Pictures`); each becomes its own entry,
shown as online on this computer only. `--whole` is refused there. In the
window app use *+ A folder on this computer…*.

### Search syntax

| Example | Meaning |
|---|---|
| `smith wedding` | all words appear in the path |
| `-proof` | word must not appear |
| `"grey card"` | exact phrase |
| `ext:jpg,cr2` | extensions |
| `type:raw` | `image`, `raw`, `photo` (image + raw), `video`, `audio`, `doc`, `archive` |
| `drive:archive` | drive label contains |
| `online` / `offline` | only connected / disconnected drives |
| `size>100mb` `size<2g` | file size |
| `date:2024` `date:2024-06` `date:2024-06-14` | capture date (EXIF), else modified date |
| `after:2024-01-01` `before:2025` | date range |
| `camera:r5` | camera model contains |
| `dir` / `file` | only folders / only files |

### Keys in the UI

| Key | Action |
|---|---|
| `↑ ↓` / `j k`, `PgUp PgDn`, `g G` | move |
| `Enter` / `→` | open folder · open file in its app · add a new drive |
| `←` / `Backspace` | up one folder |
| `Tab` | switch between drives and files |
| `/` | search all drives |
| `o` / `O` | open / show in file manager |
| `r` | rescan the drive |
| `L` / `W` | change label / where the drive is kept |
| `p` | toggle the preview panel |
| `R` | refresh the drive list |
| `?` | help · `q` quit |

## Where the catalog lives

| System | Folder |
|---|---|
| Windows | `%AppData%\drive-atlas` |
| macOS | `~/Library/Application Support/drive-atlas` |
| Linux | `~/.config/drive-atlas` |

Set `KART_HOME` to use another folder. You can put it in Dropbox or Syncthing
to share one catalog between computers.

Contents: `drives.json` (labels, identities), `files/<drive>.jsonl.gz` (one line
per file, compressed), and `thumbs/<drive>/` (previews of about 4–15 KB each).
100 000 files take about 3–5 MB of catalog. Previews for every photo add about
1–1.5 GB per 100 000 photos.

## Safety

- v0.1 **never changes, moves or deletes** your files. The only thing it
  writes to a drive is the small hidden `.kart-id` marker, and only when a
  drive is added (skip it with `--no-marker`). No marker is ever written to
  the system disk.
- Duplicate search only reports.
- A journal for undoing file operations is already part of the catalog format,
  ready for the reorganisation features below.

## Roadmap

- **v0.2** · Bulk renaming with templates (`{date}_{client}_{seq}`) with a
  preview and an undo log
- **v0.3** · Near-duplicates (visual fingerprints), RAW+JPEG pairs, document
  version families with diffs, and folder merge / flatten suggestions
  (dry run and undo)
- **v0.4** · Bulk resize/convert/watermark, GPS stripping, and uploads to
  WordPress (folder → gallery) and via rclone (S3, B2, Drive, …)
- **v0.5** · Memory-card offload to two drives with checksums, backup status
  ("this shoot exists on only one drive"), and drive health warnings
- **v0.6** · "Before reinstall" backup to a drive or the cloud (restic/kopia),
  with a restore wizard
- **v0.7** · On-device photo understanding ("dog", "sunset", "suns" – in
  Latvian and English too), so content is searchable offline; desktop search
  integration (macOS Spotlight, Windows Search, KDE/GNOME search) for
  unplugged drives
- **v0.8** · Folder stores in the style of LightCraft: XMP sidecars or a hidden
  per-folder store, relative paths so moved folders keep their metadata, and
  conflict detection when another program changed a file
- **v1.0** · Native desktop window (Wails) and signed installers, plugins, culling mode with XMP ratings,
  Lightroom catalog awareness, QR labels for drives, local AI search

## Development

```sh
go test ./...
go build -o kart ./cmd/kart
```

The code uses only the Go standard library: the terminal handling, EXIF
reader, image previews and window app are built in. That keeps builds
reproducible and each program around 7 MB. `packaging/build-release.sh <version>`
builds every download into `dist/`.

The window app listens only on 127.0.0.1, on a random port, and needs a
per-session token, so other websites and other users of the computer can't
use it.

```
cmd/kart          terminal app and command-line interface
cmd/kart-gui      window app launcher (no console window on Windows)
internal/web      the window app: local server + embedded page
packaging/        icons, macOS Info.plist, Linux .desktop + installer, release build script
internal/catalog  on-disk catalog (drives, file lists, thumbnails, journal)
internal/drives   volume listing per OS, .kart-id markers, fingerprints, watcher
internal/scan     walking drives, metadata, preview generation
internal/media    file kinds, EXIF/TIFF reader, embedded RAW previews, resizing
internal/dupes    staged duplicate detection across drives
internal/query    search language
internal/tui      interactive terminal UI
internal/term     raw terminal mode and key parsing (Unix + Windows)
```

## License

MIT
