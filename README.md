# AstraVita.pro Drive Atlas

**A card index for all your drives.** Plug a drive in once, and Drive Atlas
remembers every file and folder on it, with photo previews. When the drive is
back on the shelf you can still browse it, search it and see which drive holds
the file you need: *search first, plug in second.*

Built for photographers and anyone with a drawer full of external drives, who
no longer remember where they saved what. It runs on **Windows, macOS and
Linux**. One program, `drive-atlas`, works in two ways and both share one
catalog:

- **Window app**: a drives overview, folders as picture cards, a preview
  panel, search with quick filters, favorites and duplicates. Since 1.8 it is a
  real app window with its own icon in the taskbar or Dock – no browser and no
  network port.
- **Terminal version** (in the spirit of [superfile](https://superfile.dev/)),
  with the same catalog plus commands for scripts.

Everything Drive Atlas creates is named `drive-atlas`, so it's always clear
where a file or setting comes from. See [Names](#names-drive-atlas-uses).

```
 Drive Atlas                                                    2 online · 3 offline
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

**Contents:** [What it does](#what-it-does-v121) ·
[Install](#install) · [Quick start](#quick-start) ·
[Search and filters](#search-and-filters) · [Commands](#commands) ·
[Keys](#keys) · [All ideas and their status](#all-ideas-and-their-status) ·
[Roadmap](#roadmap) · [Safety](#safety) · [Development](#development)

## What it does (v1.8.0)

- **Recognises every drive.** A tiny hidden `.drive-atlas-id` file at the drive root
  gives it a stable identity across drive letters, mount points and computers.
  Camera cards, client drives and read-only disks can skip the marker
  (`--no-marker`). They are then recognised by a fingerprint: volume UUID or
  serial, capacity and file system. A cloned drive is detected and gets its
  own identity.
- **Works with unplugged drives.** The full folder tree of each drive is stored
  on your computer, with every file's name, full path, extension, size,
  **creation date**, modified date and (for photos) capture date and camera.
  See [What is stored](#what-is-stored-for-every-file). Unplugged drives stay browsable and searchable (`○`) and
  show when they were last seen, how full they were and where they are kept
  ("shelf B").
- **Syncs itself.** When a catalogued drive is plugged in again, its catalog is
  updated in the background (window app, terminal UI, or `drive-atlas watch --sync`).
  You can switch this off per drive.
- **Drives overview** with status, free-space bars, last sync and favorites per
  drive.
- **Previews.** By default one cover picture per folder, taken from the middle
  of the folder because the first frame is often a test shot.
  `--thumbs all` keeps a small preview for every photo. `--thumbs large` keeps
  1024 px previews, so photos can really be looked at while the drive is in a
  drawer. EXIF thumbnails and the JPEG previews inside RAW files (CR2, NEF,
  ARW, DNG, PEF, …) are used, so scanning is fast.
- **Photo metadata.** Capture date, camera model and orientation come from EXIF.
- **Search and quick filters across all drives**, connected or not. See
  [Search and filters](#search-and-filters).
- **Favorites.** Star files and folders (with a note) so they're quick to find
  again, even on unplugged drives.
- **Duplicates across drives.** Files are compared by size, then a quick hash,
  then a full SHA-256. Hashes are saved, so copies on unplugged drives are
  found too. Nothing is deleted.
- **Open files in their usual apps**, or show them in Explorer, Finder or your
  file manager.
- **Safe by default.** Boot, EFI and recovery partitions are never shown. The
  computer's own disk (and a separate `/home` partition) is offered only as
  "This computer – home folder", plus any folder inside your home folder
  (`~/Pictures`, `~/Documents`, …). Each folder is its own catalog entry, so
  you can add several. Nothing is ever written to this disk.

## Install

Download from [Releases](https://github.com/kangarooo/Drive-Atlas-Kartoteka/releases):

| Your computer | Download | What it is |
|---|---|---|
| Windows (most PCs) | `drive-atlas-windows-amd64.exe` | window app – double-click |
| | `drive-atlas-terminal-windows-amd64.exe` | terminal version (Windows needs a separate one) |
| Windows on ARM | `drive-atlas-windows-arm64.exe`, `drive-atlas-terminal-windows-arm64.exe` | same, for ARM |
| Mac with Apple chip | `drive-atlas-macos-arm64.zip` | *Drive Atlas.app* |
| | `drive-atlas-macos-arm64` | the program for the Terminal |
| Mac with Intel chip | `drive-atlas-macos-amd64.zip`, `drive-atlas-macos-amd64` | same, for Intel |
| Linux | `drive-atlas-linux-amd64.tar.gz` | program + menu entry + installer |
| | `drive-atlas-linux-amd64` | just the program (window app or terminal) |
| Debian, Ubuntu, Mint | `drive-atlas_<version>_amd64.deb` / `_arm64.deb` | package: menu entry + `drive-atlas` command |
| Linux on ARM | `drive-atlas-linux-arm64.tar.gz`, `drive-atlas-linux-arm64` | same, for ARM |

- **Windows:** double-click `drive-atlas-windows-amd64.exe`. SmartScreen may
  warn because the app isn't code-signed yet: *More info → Run anyway*. For the
  terminal version, rename `drive-atlas-terminal-windows-amd64.exe` to
  `drive-atlas.exe` and run it in Windows Terminal.
- **Mac:** unzip, drag *Drive Atlas* to Applications, and the first time
  *right-click → Open → Open* (it isn't notarised yet). For the Terminal:
  `chmod +x drive-atlas-macos-arm64 && mv drive-atlas-macos-arm64 /usr/local/bin/drive-atlas`.
- **Linux:** unpack and run `./install.sh`. *Drive Atlas* then appears in your
  applications menu and `drive-atlas` is in `~/.local/bin`. Or
  `sudo apt install ./drive-atlas_*.deb`.
- **One program, two ways:** in a terminal, `drive-atlas` opens the terminal
  version; started from the desktop (menu, double-click), it opens the window
  app (`drive-atlas-window`). `drive-atlas gui` opens it from a terminal;
  `drive-atlas gui --browser` opens the older browser version instead.

**The window app (1.8)** uses the system's own web view – WebView2 on Windows 10/11,
WKWebView on macOS, WebKitGTK 6.0 on Linux (Ubuntu/Kubuntu 24.04 and newer, Fedora 39+,
Debian 13) – so it is about 13 MB and needs nothing extra. On older Linux systems, or
when `drive-atlas-window` isn't installed, Drive Atlas opens in your web browser as
before. On Ubuntu 24.04+ the `.deb` adds a small AppArmor profile
(`/etc/apparmor.d/drive-atlas-window`) so that WebKit's own sandbox can run; installed
from the tarball, the window runs without that extra sandbox – it only ever shows Drive
Atlas's own pages, and web links open in your normal browser.

The browser version closes by itself about a minute after you close its browser tab.
Starting it again while it's running opens the same window. `drive-atlas gui` starts
it from a terminal.

Or build it yourself (Go 1.24+):

```sh
go install github.com/kangarooo/drive-atlas-kartoteka/cmd/drive-atlas@latest
```

## Quick start

```sh
drive-atlas drives                                   # what's connected, what's catalogued
drive-atlas add /Volumes/WD_PASSPORT --label "Weddings 2024 – SSD #3" --location "shelf B"
drive-atlas add E:\ --label "Archive 2023" --thumbs all   # Windows, previews for every photo
drive-atlas add /media/janis/EOS_DIGITAL --no-marker      # camera card: don't write to it
drive-atlas add ~                                    # this computer's home folder
drive-atlas add ~/Pictures --label "Photos on laptop"     # or just one folder in it
drive-atlas                                          # open the terminal UI
drive-atlas gui                                      # open the window app
```

Then unplug the drive. It's still there:

```sh
drive-atlas search IMG_0423
drive-atlas ls "weddings:Clients/Smith"
drive-atlas dupes
```

## Search and filters

One search box searches **every drive at once**, connected and unplugged. The
same search language works everywhere:

| Where | How |
|---|---|
| Window app | Type in the search box at the top (or press `/`). Results update as you type. Click the quick filters above the results. |
| Terminal UI | Press `/`, type, press `Enter`. `Enter` on a result jumps to its folder, `o` opens it. |
| Command line | `drive-atlas search <query>` (`--limit N`, `--limit 0` for all, `--json`) |

### Search syntax

All conditions are combined with **AND**: a result must match every one.
Letter case doesn't matter.

| What you want | Type | Notes |
|---|---|---|
| Words in the name or folder path | `smith wedding` | Every word must appear somewhere in the path, in any order |
| Exclude a word | `-proof` | Paths containing *proof* are left out |
| An exact phrase | `"grey card"` | Words in quotes are matched together, spaces included |
| **Only folders** | `dir` (or `folder`) | e.g. `dir smith` → folders with *smith* in their path |
| **Only files** | `file` | e.g. `file contract` |
| One extension | `ext:jpg` | The dot is optional: `ext:.jpg` works too |
| Several extensions | `ext:cr2,nef,arw` | Any of them |
| **A file type** | `type:raw` | See the table below. Plurals work: `type:videos` |
| Photos (normal + RAW) | `type:photo` | |
| Several types | `type:video,audio` | Any of them |
| On one drive | `drive:archive` | Drive label starts with or contains *archive*, or the drive ID starts with it |
| Only connected drives | `online` | |
| Only unplugged drives | `offline` | |
| Bigger than | `size>20mb` (or `size>=20mb`) | Units: `b`, `kb`/`k`, `mb`/`m`, `gb`/`g`, `tb`/`t`; decimals allowed: `size>1.5g` |
| Smaller than | `size<500kb` (or `size<=500kb`) | Folders are left out of size searches |
| A year, month or day | `date:2024`, `date:2024-06`, `date:2024-06-14` | Uses the photo's capture date (EXIF), otherwise the file's modified date |
| From a date on | `after:2024-01-01` | Accepts `2024`, `2024-06` or `2024-06-14` |
| Before a date | `before:2025` | Before the start of that year, month or day |
| Camera model | `camera:r5` | Camera name contains *r5*, e.g. *Canon EOS R5* |
| **Created** in a year, month or day | `created:2023`, `created:2023-05` | When the file was created. Files whose file system doesn't record it (FAT camera cards, some network shares) never match |
| Created from / before a date | `created-after:2023-01-01`, `created-before:2024` | |
| **Modified** in a year, month or day | `modified:2025-01` | Only the modified date, never the capture date |
| Modified from / before a date | `modified-after:2025-01-01`, `modified-before:2025-06` | |

**File types** used by `type:`

| `type:` | Extensions |
|---|---|
| `image` | jpg jpeg jpe png gif webp heic heif avif tif tiff bmp psd psb jxl |
| `raw` | cr2 cr3 crw nef nrw arw srf sr2 dng raf orf rw2 pef srw x3f 3fr iiq rwl erf mef mos kdc dcr |
| `photo` | `image` + `raw` |
| `video` | mp4 m4v mov avi mkv mts m2ts mxf r3d braw insv 3gp webm wmv mpg mpeg |
| `audio` | wav mp3 flac aac m4a ogg opus aif aiff wma |
| `doc` | pdf doc docx odt rtf txt md xls xlsx ods csv ppt pptx odp pages numbers key epub html htm |
| `archive` | zip rar 7z tar gz tgz bz2 xz zst |
| `other` | everything else |

### Quick filters in the window app

Above the search results, and above every folder you browse, is a row of
one-click filters. Each one adds or removes a word in the search box, so you can
always see and edit the full search:

| Button | Adds | Behaviour |
|---|---|---|
| Photos · RAW · Videos · Documents | `type:photo` · `type:raw` · `type:video` · `type:doc` | Only one type at a time: clicking another replaces it |
| Folders | `dir` | |
| Connected · Unplugged | `online` · `offline` | Only one of the two at a time |
| Large > 100 MB | `size>100mb` | |

Clicking a filter while you're browsing a drive limits the search to that drive
(it adds `drive:` with the first word of the drive's label). Delete that word to
search all drives again.

The window app also has a **Grid / List** switch, for picture cards or a table
with name, drive, folder, size, date and camera. **Favorites** and
**Duplicates** have their own tabs.

### Examples for photographers

| Task | Search |
|---|---|
| Where are the Smith wedding RAWs? | `smith wedding type:raw` |
| Everything shot in June 2024 | `type:photo date:2024-06` |
| Photos from the Nikon, last year, on drives in the drawer | `type:photo camera:nikon date:2025 offline` |
| Client folders only | `dir clients` |
| Big video files taking space | `type:video size>4g` |
| Contracts, not the drafts | `contract type:doc -draft` |
| Exported JPGs from one drive | `ext:jpg export drive:archive` |
| A file whose name you remember | `IMG_0423` |

### Result limits

| Where | Shows |
|---|---|
| Window app | the first 500 results (the total is shown) |
| Terminal UI | up to 5 000 results |
| `drive-atlas search` | 200 by default; `--limit N`, or `--limit 0` for all |

### Duplicate search options

`drive-atlas dupes` and the *Duplicates* tab find identical files across all drives.

| Option | Meaning |
|---|---|
| `--min-size 1kb` | Ignore smaller files (default 1 KB) |
| `--quick` | Compare by quick hash only (size + first and last 64 KB): faster, very rarely wrong |
| `--drive <label>` | Only groups that involve this drive |
| `--limit 50` | Groups to print (`0` = all) |
| `--json` | Machine-readable output |

Copies on unplugged drives are compared using the hashes saved earlier. Copies
on backup drives are usually there on purpose, and nothing is ever deleted.

## Clean up (v0.4)

Suggestions first; files change only through a saved plan that you apply,
with a dry run and undo. Nothing is ever deleted, an existing file is never
overwritten, and steps on unplugged drives wait until they are connected.

| Command | What it does |
|---|---|
| `drive-atlas versions [--plan N] [--collect]` | Documents in several versions (`report final (2).docx`, `report_v3.docx`); older ones get clear names like `report__v2_2025-02-11_from-Desktop.docx`, in place or in `_versions/` |
| `drive-atlas diff <drive>:<path> <drive>:<path>` | What changed: lines of text, Word, ODT, PowerPoint, PDF, HTML, RTF; cells of xlsx, ods, csv; pixels of photos (`--image diff.png`) |
| `drive-atlas folders [--plan N]` | Folders that are copies of each other (identical, subset, overlapping, diverged), the best home folder, and a merge plan |
| `drive-atlas flatten [--plan N\|all]` | `Shoot/Shoot` after unzipping, `New folder (2)`; DCIM, Lightroom, `.git`, RAW/Edited/Export are never touched |
| `drive-atlas similar [--threshold 6]` | Photos that look the same (resized, re-exported, lightly edited); RAW+JPEG pairs count as one |
| `drive-atlas pairs` | RAW+JPEG pairs and files that lost their partner |
| `drive-atlas plans` · `drive-atlas plan <id>` · `drive-atlas apply <id> [--dry-run]` · `drive-atlas undo <id>` | Look at, try, apply and undo plans |

In the window app it's the **Clean up** tab: *Document versions* (tick two to
compare), *Folder copies*, *Nested folders*, *Similar photos* (side by side),
*RAW + JPEG*, and *Plans & undo* with **Dry run**, **Apply** and **Undo**
buttons. Comparisons open in a window: changed lines in red/green, changed
cells as a table, and for photos a picture with the changes in red.

## Organise (v0.5)

Rename files by a template, or sort them into folders by capture date. A
RAW, the JPEG shot with it and its `.xmp` sidecar always keep the same name.
You see a preview first; `--plan` saves it as a plan (dry run, apply, undo).

| Command | What it does |
|---|---|
| `drive-atlas organize` | Folders that need sorting: photos from many days in one folder (card dumps), camera folders like `100CANON` copied as they were, names like `New folder (3)`, `copy`, `unsorted` |
| `drive-atlas rename-files <drive>:<folder> "<template>" [--set client=Smith] [-r] [--only type:photo] [--plan]` | Rename files, e.g. `{date:YYYYMMDD}_{client}_{seq:4}` → `20240614_Smith_0001.CR2` + `.JPG` |
| `drive-atlas sort <drive>:<folder> ["<pattern>"] [--in-parent \| --to-root] [-r] [--plan]` | Move files into folders, e.g. `{date:YYYY}/{date:YYYY-MM-DD}` (default) or `{date:YYYY-MM-DD}_{folder}`; folders left empty are removed |

Template fields: `{name}` `{ext}` `{date:YYYY-MM-DD}` (capture date, else
modified; `YYYY YY MM DD hh mm ss`) `{seq}` `{seq:4}` (number in date order)
`{folder}` `{parent}` `{camera}` `{drive}`, and your own fields with
`--set name=value` (e.g. `{client}`, `{event}`). Names that would clash get
`-2`, `-3`; swaps and chains of renames are ordered safely.

In the window app: **Clean up → Organise**, with ready-made patterns, a
preview, and *Sort this folder…* next to every suggestion.

## Publish (v0.6)

Copies to share, made from the originals (which are never changed), then
uploaded.

| Command | What it does |
|---|---|
| `drive-atlas export <drive>:<folder> <new folder> [--preset web] [-r]` | Copies resized to a preset: `web` 2048 px · `wordpress` 2560 px · `instagram` 1080×1350 (4:5 crop) · `square` 1080×1080 · `email` 1280 px · `full`. Also `--size`, `--quality`, `--format png`. Never writes into a folder that isn't empty |
| `--watermark logo.png [--wm-pos br] [--wm-size 20] [--wm-opacity 70]` | Your PNG logo on every copy |
| GPS and metadata | The GPS location is removed by default (`--keep-gps` keeps it); camera and date stay; the old embedded thumbnail is wiped; `--strip-all` removes everything. Rotated photos come out upright |
| `drive-atlas publish wordpress <folder> --site https://… --user …` | Every folder becomes a post with a gallery; the folder above it becomes the category; posts are **drafts** unless `--status publish`. Uses an application password from `$DRIVE_ATLAS_WP_PASSWORD` (WordPress → Users → Profile → Application Passwords) |
| `drive-atlas publish rclone <folder> <remote>:<path>` | Copy to S3, Backblaze B2, Google Drive, Dropbox… with [rclone](https://rclone.org) (`rclone config` once) |

In the window app: the **Publish** tab (make copies → upload to WordPress, or
with rclone). The password is used once and never saved.

## Protect (v0.7)

| Command | What it does |
|---|---|
| `drive-atlas offload <card> --to <drive>:<folder> --to <other drive>:<folder>` | Copies a memory card (photos, RAW, video, sound, `.xmp`) to two drives at once, into date folders (`--pattern`, default `{date:YYYY}/{date:YYYY-MM-DD}`). Every copy is read back and checked with SHA-256; files already safely there are skipped, so an interrupted offload just runs again; a different file with the same name is never overwritten; the card is never changed. When everything is on both drives it tells you the card can be formatted |
| `drive-atlas backups [--all]` | Folders of photos and videos that exist on only one drive ("only here") or partly, with what one dead disk would take |
| `drive-atlas health` | Drives over 90 % full, unplugged for 9+ months (spin them up yearly), catalogs over a year old, and the disk's own SMART verdict and bad sectors when `smartctl` is installed |
| `drive-atlas reinstall check [--all]` | What to save before reinstalling, explained: your files that no other drive has (or, with `--all`, all your files), and the hidden places where programs keep data – browser profiles, mail, keys, Adobe/Capture One/DaVinci Resolve/Ableton/FL Studio/OBS…, game saves, dotfiles – plus an overview of the app-data folders (AppData, Library, .config) and advice: what *not* to save (system folders), and when to make a disk image instead (see [Moving to a new system](#moving-to-a-new-system-v12)) |
| `drive-atlas reinstall apps [--all] [--system] [--json\|--csv\|--script]` | Every installed program – name, version, **install date** (or last update, marked `*`), size on disk, where it came from (apt, rpm, pacman, snap, Flatpak, AppImage, Mac app, Homebrew, Windows installer, Microsoft Store) and publisher – with its data folders and a checkmark: **✓** data saved, **◐** partly, **✗** not saved, **!** outside the home folder (copy by hand), **–** no data found. Data folders are found in AppData/Library/.config *and* in places like `Documents\Adobe\Premiere Pro\<version>`, `Documents\Image-Line`, `Documents\My Games` |
| `drive-atlas reinstall backup --to <drive>:<folder> [--format …] [--all]` | Saves it, with `CHECKLIST.txt`, `INSTALLED-APPS.txt` / `installed-apps.csv` / `installed-apps.json` (the list above), `INSTALLED-PROGRAMS.txt` and a manifest of checksums. Formats: `folder` (plain copies), `tar`, `tar.gz`, `tar.zst`, `tar.bz2`, `encrypted` (encrypted) |
| `drive-atlas reinstall backup --rclone <remote>:<path>` | Encrypted, then uploaded to S3, Backblaze, Google Drive… (AES-256-GCM, key from your password with PBKDF2-SHA256, authenticated chunks) |
| `drive-atlas reinstall restore <backup> [--only Documents,.ssh] [--to <folder>] [--accept-edited]` | Puts it back – all or a part, into the home folder or elsewhere – never overwriting a file that is there; every file is checked before it is moved into place |
| `drive-atlas backup ls <backup> [folder]` · `drive-atlas backup show <backup>` | **Backup explorer**: look inside any backup (plain, tar, gz, zst, bz2, encrypted) and read its checklist |
| `drive-atlas image mount <file.img>` · `unpack` · `homes` · `import <old user folder>` | **Disk images and old disks**: open a raw image read-only (Linux udisks, macOS hdiutil, Windows .vhd/.vhdx/.iso), find the user folders on it, and copy what's missing into the new home folder |

In the window app: the **Protect** tab, which also offers connected camera
cards (drives with a DCIM folder) as offload sources.

## Understand (v0.8)

Find photos by what they show, even on unplugged drives. Everything runs on
this computer; nothing is uploaded.

| Command | What it does |
|---|---|
| `drive-atlas understand` | Tags photos by colour and light: `sunset`, `night`, `dark`, `bright`, `sky`, `water`, `greenery`, `black-and-white`, and `graphic` for logos and screenshots. New scans do this by themselves. Saved previews are used, so photos on unplugged drives are covered when they were scanned with `--thumbs all` or `large` |
| `drive-atlas understand --ai` | Also describes each photo with a **local vision model** through [Ollama](https://ollama.com) (`ollama pull moondream`, or llava): `dog`, `wedding`, `cake`, `mountains`… Photos already described are skipped; `--redo` does them again, `--limit` stops early |
| `drive-atlas search sunset` · `drive-atlas search tag:dog` | Plain search words also match what the photo shows; `tag:` / `what:` match only that. **Latvian works too:** `suns`, `kāzas`, `saulriets`, `jūra`, `mežs`… |
| `drive-atlas words` | The photo words in the catalog, most common first |
| `drive-atlas index-desktop` | Writes one small page per folder into `Documents/Drive Atlas index`. **Spotlight, Windows Search and KDE/GNOME search** index it, so typing a file name in your computer's own search tells you which unplugged drive has it. Only its own pages are ever replaced or removed |

In the window app: the **Drives** page has a *Find photos by what they show*
panel with the most common words (click one to search) and buttons for
tagging, describing with the vision model, and updating the computer's own
search. The preview panel shows what a photo shows.

## Work with other apps (v0.9)

| Feature | How |
|---|---|
| **Culling** | Window app: **Browse → Cull** shows one photo at a time. `1`–`5` stars, `X` reject, `0` clear, `6`–`9` red/yellow/green/blue, `←` `→` move, *Undo this session*. RAW+JPEG pairs count as one. Terminal: `drive-atlas rate <drive>:<photo> 4 --label green` |
| **XMP sidecars** | Ratings and labels go into `IMG_0001.xmp` next to the photo (also `IMG_0001.CR2.xmp` when that already exists, darktable-style): Lightroom, Capture One, darktable, digiKam and Bridge read them. Existing sidecars are edited in place, so their develop settings are kept. Photos are never changed |
| **Rate while unplugged** | Ratings of photos on an unplugged drive are kept in the catalog and written to the sidecars when it is connected (automatically in the window app, or `drive-atlas cull sync`). `drive-atlas cull sessions` / `drive-atlas cull undo` |
| **Reading sidecars** | Scans read ratings, labels and keywords from existing sidecars. Search: `rating>=3`, `stars:5`, `rejected`, `-rejected`, `label:green` |
| **Lightroom catalogs** | `drive-atlas lightroom` reads every `.lrcat` on the connected drives (a small built-in SQLite reader, including the recent changes in the `-wal` file; the catalog is only read) and remembers which folders it manages – also for catalogs made on a Mac, whose `/Volumes/<drive>` paths are matched to your drives. A plan that would move those folders outside Lightroom stops with an explanation; `drive-atlas apply --force` (or *Apply anyway*) does it regardless |
| **Folder stores** | `drive-atlas folder-store write <drive>:<folder> [-r]` puts a hidden `.drive-atlas.json` in each folder with the ratings, labels and photo words of its files. It travels with the folder – moved, renamed, copied to another drive – and scans read it. Files changed or deleted by another program since are reported |

## Drive health (v1.7)

Every time a catalogued drive is plugged in (window app, terminal UI or `drive-atlas watch`), Drive Atlas checks it
in a few seconds and keeps the result in the drive's history:

| Check | What it looks at |
|---|---|
| **SMART** – what the disk says about itself | pass/fail, bad sectors (replaced, pending, unreadable – and whether they **grew since last time**), transfer (cable) errors, temperature, running hours and age, SSD wear and spare, TB written, unplugged without ejecting. Read with `smartctl` (tries the usual USB bridges), else UDisks (Linux, as GNOME Disks), the Windows storage counters or `diskutil` (macOS) |
| Connection | USB 2 / USB 3 / USB4 link speed and whether it is a spinning disk or an SSD (Linux) – "USB 2: a USB 3 port could be 10× faster" |
| Mounted | read-only usually means the system found errors (NTFS not ejected on Windows → `chkdsk /f`); Windows: the file system's *dirty* flag |
| System error log | read/write errors and USB resets for that disk in the last 7 days (Linux journal) |
| Write test | 1 MB written, read back and compared, then deleted |
| Catalogued files | a random sample of 200 files is looked for; up to 5 with the same size and date are checked byte by byte against the catalog's checksum – **silent damage (bit rot)** shows up here |
| Free space, size, file system | nearly full, a different size than catalogued (another partition?), FAT32/exFAT advice |
| Speed over time | the last speed test compared with the first |

**Speed test** – the *Health* button on a drive card (or `drive-atlas health speed <drive> --size 1024`) writes a
64 MB–4 GB file, reads it back and does random 4 KB reads for 3 seconds, **bypassing the system's cache**
(O_DIRECT on Linux, F_NOCACHE on macOS, unbuffered on Windows), then deletes it: write MB/s, read MB/s and small
reads per second.

**History** – `<catalog>/health/<drive id>.jsonl`: every connection (where, on which computer, free space),
disconnection (how long it was connected), check (with the SMART values) and speed test. The Health window shows
it with read-speed and temperature curves; `drive-atlas health history <drive>` prints it.

| Command | |
|---|---|
| `drive-atlas health` | all drives: full, failing or long unplugged |
| `drive-atlas health check <drive>` | check a connected drive now |
| `drive-atlas health speed <drive> [--size 256]` | read/write speed test |
| `drive-atlas health history <drive>` | its history |

For the full SMART report install smartmontools (`sudo apt install smartmontools`, `brew install smartmontools`,
or smartmontools.org on Windows). On Linux `smartctl` needs administrator rights for most disks – without them
Drive Atlas uses UDisks, which works for most internal and many USB disks. Many cheap USB cases and memory
cards don't pass SMART on at all.

## Moving to a new system (v1.2)

**Linux: every app manager, containers and system settings (v1.6).**
`drive-atlas reinstall apps` (or *Installed programs* in the window app) lists, in three parts:

- **Programs you installed** – shown open, each with three checkmarks: **Saved** (✓ ◐ ✗ ! –),
  **Settings** (✓ its config/data folders were found) and **Again** (✓ a command to install it again is known).
- **Containers, volumes, virtual machines and clusters** – shown open.
- **System programs, libraries and runtimes** – collapsed (add `--system` in the terminal).

| Where it came from | How it is read | Where its settings are |
|---|---|---|
| apt / dpkg (Ubuntu, Debian, Mint) | `dpkg-query`, `apt-mark showmanual`, install dates from `/var/log/dpkg.log` | `~/.config/<app>`, `~/.local/share/<app>` |
| dnf / rpm, pacman | `rpm -qa`, `dnf repoquery --userinstalled`, `pacman -Qi` (explicit vs. dependency) | same |
| Snap | `snap list` (bases, snapd, themes → system) | `~/snap/<name>/` – only the newest revision is saved |
| Flatpak – also everything installed with **Bazaar**, GNOME Software, KDE Discover, Warehouse | `flatpak list --app` and `--runtime` | `~/.var/app/<id>/config` and `data` (cache left out); Flatseal permissions in `~/.local/share/flatpak/overrides` |
| AppImage | files in `~/Applications`, `~/AppImages`, `~/.local/bin`, Downloads | the file itself, `~/.config/<app>` |
| Homebrew (also on Linux), Nix | `brew info --installed`, `nix profile list` / `nix-env -q` | `~/.config/nix`, home-manager |
| pipx, npm -g, cargo install | `pipx list`, `npm ls -g`, `cargo install --list` | `~/.config/pip`, `~/.npmrc`, `~/.cargo/config.toml` |
| Docker, Podman | containers (with their compose folder), named volumes, images | `~/.docker/config.json`, `~/.config/containers`; rootless volumes in `~/.local/share/containers/storage/volumes` (images left out) |
| Distrobox / Toolbox | `distrobox list` | `~/.config/distrobox` |
| Kubernetes | `kubectl` contexts, kind, minikube, k3s, MicroK8s | `~/.kube/config`, `~/.config/helm`, `~/.minikube/profiles` |
| Virtual machines | libvirt / virt-manager / GNOME Boxes, VirtualBox, LXD / Incus, Multipass | `~/.config/libvirt`, `~/.local/share/gnome-boxes`, `~/VirtualBox VMs` |

Desktop settings are found too: GNOME extensions and dconf, KDE Plasma, user services
(`~/.config/systemd/user`), autostart, fonts, keyrings, dotfiles.

**System settings outside the home folder** (`/etc`) are copied into `system-config/` in the backup:
software sources and PPAs with their keys, `fstab`, `hosts`, GRUB, Docker/Podman/k3s settings,
services and timers you added, Samba/NFS/SSH, and **every package config file you changed**
(found by comparing with dpkg's checksums). Files only root can read (Wi-Fi passwords, crontabs)
go into `copy-system-settings-with-sudo.sh`.

Every backup also gets two scripts: **`save-before-reinstall.sh`**, which exports Docker/Podman volumes
and VMs to files, and **`reinstall-apps.sh`**, which installs your programs again (`apt install …`,
`snap install … --classic`, `flatpak install flathub …`, `pipx install …`, `docker compose up -d` …).
`drive-atlas reinstall apps --script` prints them.

**How much to back up (v1.5).** `drive-atlas reinstall check` compares the
choices with their sizes on your computer, and suggests one:

| Choice | What it holds | Typical size | When |
|---|---|---|---|
| Whole disk (image) | everything, system and programs too | the used space of the disk – often 100–500 GB | only to go back to exactly this state; programs are better installed fresh (`drive-atlas image`) |
| Whole home folder | all your files *with* caches and temporary files | several GB more than the next one | rarely – caches rebuild themselves |
| **Main folders + app data** (`--all`) | Documents, Pictures, Desktop… and the data of your programs, no caches | your real data | when other drives might be lost too |
| **Only what no other drive has** (default) | the same, minus files already on your other catalogued drives | the smallest | when your other drives are safe – suggested when they hold more than 5 % |

The window app shows the same table under **Protect → Before reinstalling**, with
a *Use this* button, and the list of installed programs with their checkmarks.

**What to save.** Most people keep their files in Documents, Pictures,
Desktop and Downloads – but programs keep data in hidden places too, and
`drive-atlas reinstall check` (or **Protect → Before reinstalling**) lists the ones
on your computer:

| | Windows | macOS | Linux |
|---|---|---|---|
| Browser profiles (needed if you don't use sync) | `AppData\Local\Google\Chrome\User Data`, `…\Microsoft\Edge\User Data`, `AppData\Roaming\Mozilla\Firefox` | `Library/Application Support/Google/Chrome`, `…/Firefox` | `.config/google-chrome`, `.mozilla/firefox` (also snap/flatpak) |
| Program data | `AppData\Roaming` (settings), `AppData\Local` (mostly caches), `AppData\LocalLow` | `Library/Application Support`, `Library/Containers`, `Library/Preferences` | `.config`, `.local/share`, `.var/app`, `snap` |
| Settings files | PowerShell profile, Windows Terminal | dotfiles (`.zshrc`, `.ssh`, `.gitconfig`…) | dotfiles (`.bashrc`, `.ssh`, `.config/…`) |

Programs with their own places include Adobe Premiere Pro (`Documents\Adobe\Premiere Pro\<version>`),
After Effects, Lightroom (catalog in `Pictures\Lightroom`, presets in `AppData\Roaming\Adobe\CameraRaw`),
Photoshop settings, Capture One, DaVinci Resolve (its project **database** – export projects first),
Final Cut Pro libraries, OBS Studio, Ableton Live, FL Studio (`Documents\Image-Line`), REAPER, Logic/GarageBand,
Native Instruments and Steinberg, Blender, Krita, Inkscape, SketchUp/AutoCAD, Office templates and dictionary,
Outlook `.pst`/signatures, Thunderbird, Apple Mail, Sticky Notes, Obsidian, Zotero, Calibre, Joplin,
Telegram/Signal desktop, game saves (`Saved Games`, `Documents\My Games`, `AppData\LocalLow`, Minecraft, Steam userdata),
VS Code and JetBrains settings, SSH/GPG keys, KeePass databases, cloud credentials (`.aws`, `.kube`…),
fonts you installed, and virtual machines. Places outside the home folder (e.g. DaVinci Resolve's database in
`C:\ProgramData`, Steam in `C:\Program Files (x86)`) are listed to copy by hand.

**What not to save.** System folders – `C:\Windows`, `C:\Program Files`, `ProgramData`; `/System`, `/Applications`;
`/usr`, `/etc`… – are installed again; copied file by file they don't work on a new system. To keep the
*whole* system exactly as it is, make a disk image instead: **Clonezilla** (most options) or **Rescuezilla**
(the same engine with a simpler window). Neither has a size slider, but Clonezilla can restore onto a smaller
disk if the used space fits: shrink the partition first with GParted (on the same live USB), then restore in
expert mode with `-icds` (skip the disk-size check) and `-k1` (resize the partition table proportionally).

**Formats – plain or packed?**

| Format | Size | If a spot gets damaged | Browse it with |
|---|---|---|---|
| `folder` (plain copies) | full | only that file is lost | any file manager |
| `tar` | full | usually only that file | 7-Zip, PeaZip, The Unarchiver, Ark, tar, **the backup explorer** |
| `tar.gz` / `tar.zst` / `tar.bz2` | smaller | everything after the damaged spot can be lost | the same, and the backup explorer |
| `encrypted` (encrypted) | smaller | the damaged part is refused | the backup explorer (with the password) |

Plain folders are the safest and readable anywhere. **Restore still works if
people look into them or even edit files**: the manifest notices which copies
changed since the backup; they are skipped by default and restored as they are
now with `--accept-edited` (or the tick box in the explorer). Packed files
can't be edited in place, so for them the explorer is the way to look inside.
For online storage use `encrypted`.

**Old disks and disk images.** `drive-atlas image mount old.img` (or *Protect → Disk
images*) opens a raw `.img`/`.dd` image read-only so its partitions appear as
drives (Linux: udisks, may ask for your password; macOS: hdiutil; Windows can
open `.vhd`/`.vhdx`/`.iso` – for raw `.img` use OSFMount or 7-Zip).
Compressed images (`.img.gz`, `.img.bz2`, `.img.zst`) are unpacked first.
Run as root (`sudo drive-atlas image mount …`), Linux uses `losetup` and read-only
mounts under `/mnt/drive-atlas-*` instead. Every release is tested on real
images: ext4 (bare and partitioned) on Linux, raw FAT32 on macOS, NTFS VHDX
on Windows.
`drive-atlas image homes` finds the user folders (`Users\<name>`, `home/<name>`),
and `drive-atlas image import` copies what's missing into the new home folder –
`AppData`, `Library` and `.config` land in the same places, where the
programs look for them. Clonezilla images (partclone format) are recognised
and explained: restore them with Clonezilla/Rescuezilla.

## 1.0

| Feature | How |
|---|---|
| **App window** | The window app opens in a window of its own – no tabs, no address bar – using Chrome, Edge, Brave or Chromium in app mode with a separate profile; without those, in your default browser. `DRIVE_ATLAS_BROWSER=default` always uses the normal browser |
| **Installers** | Linux: `drive-atlas_<version>_amd64.deb` / `_arm64.deb` (`sudo apt install ./drive-atlas_*.deb`) adds both programs and the menu entry; the `.tar.gz` with `install.sh` still works without root |
| **Signing** | `packaging/sign.sh` signs the Windows programs (Authenticode, osslsigncode) and the Mac app (Developer ID, hardened runtime, notarization with rcodesign) during the release – as soon as the certificates are added as repository secrets (`WINDOWS_CERT_PFX`, `WINDOWS_CERT_PASSWORD`, `MACOS_CERT_P12`, `MACOS_CERT_PASSWORD`, `MACOS_NOTARY_KEY_JSON`). Until then the downloads are unsigned, as before |
| **Two panels (terminal UI)** | Press `\|`: two file panels side by side, each on any drive and folder; `Tab` moves between drives, left and right. `c` copies the selected file into the other panel's folder (checked, also between drives), `m` moves it (same drive), `=` compares the two selected files, `u` undoes the last copy or move |
| **Plugins** | Any program named `drive-atlas-plugin-<name>` in `<catalog>/plugins` or on `PATH` becomes `drive-atlas <name>` (it gets `DRIVE_ATLAS_HOME`). `drive-atlas plugins` lists them |
| **Hooks** | Programs in `<catalog>/hooks/<event>/` run after `drive-connected`, `scan-done`, `offload-done` and `plan-applied`, with the details as JSON on stdin (e.g. send a phone notification when a card offload is safe). Failures go to `hooks.log` and never stop Drive Atlas |
| **QR drive labels** | `drive-atlas qr-label [drive…]` (or **Label** on a drive card in the window app) makes a printable page of 60 × 34 mm labels: QR code, label, ID, size and where the drive is kept. Any phone camera reading the code shows the drive and its place |

## Commands

| Command | What it does |
|---|---|
| `drive-atlas` | Interactive terminal UI (drives · files · preview) |
| `drive-atlas gui` | The window app (`--browser` for the browser version; `--no-browser`, `--addr` for the browser version without opening it) |
| `drive-atlas drives [--json]` | List catalogued drives (online/offline) and new connected ones |
| `drive-atlas add <path>` | Register the drive containing `<path>` and scan it. Use `--label`, `--location`, `--role`, `--no-marker`, `--thumbs none\|cover\|all\|large`, `--hash none\|quick\|full`, `--whole`, `--no-scan` |
| `drive-atlas scan [drive…]` | Rescan connected drives (all of them if none is given); `--thumbs` changes the preview setting |
| `drive-atlas ls <drive>[:folder] [-r] [-l] [--json]` | List a folder from the catalog, even offline (`-r` = everything inside, `-l` = created / modified / taken dates, `--json` = every stored field) |
| `drive-atlas search <query>` | Search every drive (`--limit N`, `--json`) |
| `drive-atlas dupes` | Duplicate files across drives (see above) |
| `drive-atlas open <drive>:<path>` | Open a file in its default app |
| `drive-atlas label <drive> <new label>` | Rename (also updates the marker on the drive) |
| `drive-atlas info <drive>` | Details; set `--location`, `--notes`, `--role`, `--auto-sync=false` |
| `drive-atlas fav [add\|rm <drive>:<path> [note]]` | List or change favorites |
| `drive-atlas watch [--sync]` | Print drives as they connect / disconnect (and sync them) |
| `drive-atlas forget <drive>` | Remove from the catalog (the drive itself is not touched) |

`<drive>` can be the label, the start of the label, or the drive ID.

If `drive-atlas add` is given a folder instead of the drive root, only that folder is
scanned. Add `--whole` to scan the entire drive.

On this computer's own disk only your home folder and folders inside it can be
added (`drive-atlas add ~`, `drive-atlas add ~/Pictures`). Each becomes its own entry,
shown as online on this computer only. `--whole` is refused there. In the
window app use *+ A folder on this computer…*.

`--hash quick` or `--hash full` when adding a drive saves hashes for every file,
so duplicates on that drive can be found later while it's unplugged.

## Keys

**Terminal UI**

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

**Window app**

| Key / action | Does |
|---|---|
| `/` | jump to the search box |
| `Esc` in the search box | clear the search |
| click | select (details in the preview panel) |
| double-click or `Enter` | open folder, or open file in its usual app |
| `Backspace` | up one folder |

## All ideas and their status

Every idea collected for this project so far, and where it stands.

### Done

| Idea | How it's done |
|---|---|
| A portable tool for organising files, made for photographers | One small program per system, nothing else to install |
| Runs on Windows, Linux and Mac | Downloads for all three, Intel/AMD and ARM |
| A terminal version, with ideas from superfile | `drive-atlas`: drive list, file panel, preview with pictures, keyboard control |
| A window version **and** a terminal version for each system | Drive Atlas window app + `drive-atlas`, sharing one catalog |
| Releases with downloads for each system | Built automatically for every version |
| Recognise which external drive is connected | Hidden `.drive-atlas-id` file, fingerprint fallback, clone detection |
| After unplugging, still see by label which drive has the files | Browse and search unplugged drives, with "last seen" and "kept at" |
| Mark the drive; keep its file structure + one thumbnail of the first picture on the main computer | Hidden `.drive-atlas-id` file; full tree in the catalog; one cover per folder (from the middle of the folder) |
| Small image previews | In both versions, also while unplugged; large 1024 px option |
| Open files in their usual apps | Plus *Show in folder* |
| Photographers forget where they saved things | Search across all drives, favorites, drives overview |
| Find duplicates | Exact duplicates across drives, unplugged ones included |
| Search for files, file types and folders | Search syntax + quick filters (see above) |
| A name for the app | Drive Atlas (`drive-atlas`) |
| Don't show system partitions (e.g. `kubuntu_boot`); offer the home folder | Boot/EFI/recovery hidden; *This computer – home folder* and folders inside it |
| Ideas from Offline Files: update when a drive is plugged in, drives overview, favorites | Auto-sync, overview with free space, favorites |
| Store names, full paths, sizes, extensions, **creation dates**, modified dates and photo capture dates (as Offline Files does) | All kept in the catalog; creation dates since 1.3 – see [What is stored](#what-is-stored-for-every-file) |
| Ideas from LightCraft: browse photos on unplugged drives | Offline covers and large previews |

### Not built yet

| Idea | What's planned |
|---|---|
| ~~Organisation suggestions~~ **done in 0.5** | Proposed structures like `2025/2025-06-14_Client-Event` from capture date, camera, place or client; flag messy folders ("New folder (3)", "copy"); dry run first, then apply with undo |
| ~~Mass renaming~~ **done in 0.5** | Templates like `{date:YYYYMMDD}_{client}_{seq:4}`, before/after preview, undo log |
| ~~Mass resizing~~ **done in 0.6** | Presets (Web 2048 px, Instagram 1080×1350, WordPress), convert, watermark, strip GPS location before publishing |
| ~~Upload to photo sites and WordPress, organised by folder names~~ **done in 0.6** | Folder → WordPress gallery post, sub-folder → category; other services (S3, Backblaze, Google Drive, Flickr, Immich…) through rclone |
| ~~Document copies with the same or changed names~~ **done in 0.4** | Group versions (`report final.docx`, `report final (2).docx`, `report_v3.docx`) by name and by content; suggest keeping the newest with clearly renamed side versions (`__v2_2025-02-11_from-Desktop`) in the same folder or `_versions/` |
| ~~Show differences between versions (diff)~~ **done in 0.4** | Text, Word, PDF, spreadsheet (cell by cell) and image comparison, with a one-line summary of what changed |
| ~~Copies spread over different folders → best restructuring into one folder~~ **done in 0.4** | Compare folders by content (identical, subset, overlapping, diverged), score the best home folder, merge plan that keeps renamed side documents; steps on unplugged drives wait until they're connected |
| ~~Merge top folders so they're less nested~~ **done in 0.4** | Collapse single-folder chains, double folders after unzipping and repeated names; keep meaningful levels (RAW/Edited/Export) and folders other programs rely on (DCIM, Lightroom, `.git`) |
| ~~Backup before reinstalling~~ **done in 0.7** (encrypted and online storage in 1.1), to a backup drive or online storage | "Before reinstall" mode: find what isn't saved anywhere else, encrypted backup (restic/kopia, rclone), checklist (installed apps, licences, browser profiles, mail, keys), restore wizard |
| ~~Near-duplicates~~ **done in 0.4** (resized or re-exported copies) | Visual fingerprints; RAW+JPEG pairs treated as one |
| ~~Offline Files: recognise what's in photos~~ **done in 0.8** (colour tags built in; objects with a local Ollama model) | On-device photo understanding ("dog", "sunset", also in Latvian), searchable while unplugged |
| ~~Offline Files: system search integration~~ **done in 0.8** (HTML index pages the system search reads) | Find unplugged-drive files from Spotlight, Windows Search, KDE/GNOME search |
| ~~LightCraft: per-folder stores~~ **done in 0.9** (XMP sidecars + .drive-atlas.json folder stores) | XMP sidecars or a hidden per-folder store, relative paths so moved folders keep their metadata, conflict detection |
| ~~superfile: side-by-side panels~~ **done in 1.0** | Two file panels with copy, move and compare in the terminal UI |

### Other suggestions on the roadmap

All done: memory-card offload to two drives with checksums, backup status,
drive health warnings (0.7) · fast culling with ratings written to XMP,
Lightroom catalog awareness (0.9) · QR labels, plugins, an app window and
installers (1.0). Code signing switches on as soon as certificates are added
(see *Signing* below).

## Roadmap

| Version | Planned |
|---|---|
| **0.4** – Clean up | Document versions with diffs, folder restructuring and flattening suggestions, near-duplicates and RAW+JPEG pairs. Every change is a dry run first, with undo |
| **0.5** – Organise | Organisation suggestions, mass renaming with templates |
| **0.6** – Publish | Mass resize/convert/watermark, GPS stripping, uploads to WordPress (folder → gallery) and via rclone |
| **0.7** – Protect | Memory-card offload, backup status, drive health, "before reinstall" backup with restore wizard |
| **0.8** – Understand | On-device photo content search; Spotlight / Windows Search / KDE / GNOME integration |
| **0.9** – Work with other apps | LightCraft-style folder stores and XMP sidecars, Lightroom catalog awareness, culling mode |
| **1.0** ✔ | App window, `.deb` package, signing ready for certificates, side-by-side panels in the terminal UI, plugins and hooks, QR drive labels |

## What is stored for every file

Everything below is kept in the catalog, so it can be seen and searched while
the drive is unplugged.

| Stored | Example | Search with | Shown in |
|---|---|---|---|
| Name | `IMG_0423.CR3` | any word: `IMG_0423` | everywhere |
| Full path on the drive | `Clients/Smith/2024-06-14/IMG_0423.CR3` | words, `dir`, `drive:` | breadcrumbs, preview, `drive-atlas ls -r` |
| Extension | `cr3` | `ext:cr3`, `type:raw` | `drive-atlas ls --json`, `drive-atlas search --json` |
| Size | `41 MB` | `size>20mb` | everywhere |
| **Creation date** | `2024-06-14 15:31` | `created:`, `created-after:`, `created-before:` | preview (*Created*), `drive-atlas ls -l`, JSON |
| Modified date | `2024-06-20 09:02` | `modified:`, `modified-after:`, `modified-before:` | preview (*Modified*), `drive-atlas ls`, JSON |
| Photo capture date (EXIF) | `2024-06-14 15:30` | `date:`, `after:`, `before:` | preview (*Taken*), `drive-atlas ls -l`, JSON |
| Camera model (EXIF) | `Canon EOS R5` | `camera:r5` | preview, JSON |
| Folders and their contents | 412 files, 9.8 GB | `dir` | folder cards, sizes |
| Hashes (when computed) | SHA-256 | – | *Copies elsewhere*, duplicates |
| Ratings, colour labels, photo words, favorites | ★★★★, Green, `dog sunset` | `rating>=3`, `label:green`, `tag:dog` | preview, culling |

Where the creation date comes from: Windows and macOS always record it. Linux
reads it with `statx` (kernel 4.11+) on file systems that record it (ext4,
btrfs, XFS, NTFS, exFAT). FAT camera cards and some network shares don't record
it; those files simply have no creation date. Drives catalogued before 1.3 get
their creation dates at the next sync or `drive-atlas scan`.

`drive-atlas ls <drive>:<folder> -l` lists size, created, modified and taken dates;
`drive-atlas ls … --json` gives every stored field.

## Names Drive Atlas uses

Everything Drive Atlas creates or reads carries the name **drive-atlas**, so
nothing mixes up with other programs.

| What | Name |
|---|---|
| The program | `drive-atlas` (Windows window app: `drive-atlas-windows-amd64.exe`) |
| Marker at the root of each catalogued drive (hidden) | `.drive-atlas-id` |
| Folder store in a folder (hidden, optional) | `.drive-atlas.json` |
| Half-written copies while copying, renaming or writing sidecars | `*.drive-atlas-part`, `*.drive-atlas-renaming` (removed when done) |
| Encrypted backup file | `*.drive-atlas-backup` (`--format encrypted`) |
| Catalog folder | `drive-atlas` in your settings folder (see below) |
| Restored backups, desktop search pages | `Drive Atlas restore – …`, `Documents/Drive Atlas index` |
| Settings from the environment | `DRIVE_ATLAS_HOME`, `DRIVE_ATLAS_BROWSER`, `DRIVE_ATLAS_BACKUP_PASSWORD`, `DRIVE_ATLAS_WP_SITE`, `DRIVE_ATLAS_WP_USER`, `DRIVE_ATLAS_WP_PASSWORD` |
| Plugin programs | `drive-atlas-plugin-<name>` |
| Linux menu entry and icon | `drive-atlas.desktop`, `drive-atlas.png`; Debian package `drive-atlas` |
| macOS app | *Drive Atlas.app* (`lv.kangarooo.driveatlas`) |

**Upgrading from before 1.4** (when the program was called `kart`): drives with
the old `.kart-id` marker and folders with the old `.kartoteka.json` store are
recognised, and the files are renamed to the new names the next time the
drive is connected (where the drive can be written to). `KART_HOME` still
works if `DRIVE_ATLAS_HOME` isn't set. Encrypted backups made before 1.4
(`.kartbak`) can still be opened and restored. On Linux, `./install.sh` removes the old `~/.local/bin/kart`.

## Where the catalog lives

| System | Folder |
|---|---|
| Windows | `%AppData%\drive-atlas` |
| macOS | `~/Library/Application Support/drive-atlas` |
| Linux | `~/.config/drive-atlas` |

Set `DRIVE_ATLAS_HOME` to use another folder. You can put it in Dropbox or Syncthing to
share one catalog between computers.

Contents: `drives.json` (labels, identities), `files/<drive>.jsonl.gz` (one line
per file, compressed), `thumbs/<drive>/` (previews), `favorites.json`.
100 000 files take about 3–5 MB of catalog. Small previews for every photo add
about 1–1.5 GB per 100 000 photos; large previews about 10 GB.

## Safety

- Drive Atlas **never changes, moves or deletes** your files. The only thing it
  writes to a drive is the small hidden `.drive-atlas-id` marker, and only when a
  drive is added (skip it with `--no-marker`). Nothing is ever written to the
  computer's own disk except the catalog in its own folder.
- Boot, EFI and recovery partitions are never shown or touched.
- Duplicate search only reports.
- The future clean-up features will always show a dry run first and keep an
  undo journal; that journal is already part of the catalog format.
- The window app opens no network port at all: its window hands requests
  straight to Drive Atlas. The browser version (`drive-atlas gui --browser`, or
  on old Linux) listens only on 127.0.0.1, on a random port, and needs a
  per-session token, so other websites and other users of the computer can't
  use it.
- On Windows, helper programs (PowerShell, chkntfs, smartctl…) run without
  flashing console windows.

## Development

```sh
go test ./...
go build -o drive-atlas ./cmd/drive-atlas
go build -o drive-atlas ./cmd/drive-atlas-window
packaging/build-release.sh <version>   # every download into dist/
```

The code uses only the Go standard library: the terminal handling, EXIF reader,
image previews and window app are built in. That keeps builds reproducible and
each program around 7 MB.

```
cmd/drive-atlas          terminal app and command-line interface
cmd/drive-atlas-window      window app launcher (no console window on Windows)
internal/web      the window app: local server + embedded page
internal/catalog  on-disk catalog (drives, file lists, thumbnails, favorites, journal)
internal/drives   volume listing per OS, .drive-atlas-id markers, fingerprints, home folders, watcher
internal/scan     walking drives, metadata, preview generation
internal/media    file kinds, EXIF/TIFF reader, embedded RAW previews, resizing
internal/dupes    staged duplicate detection across drives
internal/query    search language
internal/tui      interactive terminal UI
internal/term     raw terminal mode and key parsing (Unix + Windows)
packaging/        icons, macOS Info.plist, Linux .desktop + installer, release build script
```

## License

MIT
