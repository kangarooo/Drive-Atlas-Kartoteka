//! `drive-atlas` – the terminal version.

use std::collections::HashMap;
use std::io::IsTerminal;
use std::path::Path;

use anyhow::{bail, Result};
use clap::{Parser, Subcommand};

mod cli;

use atlas::catalog::{default_home, Drive, Entry, Store};
use atlas::drives::{self, Volume};
use atlas::format;
use atlas::query;
use atlas::scan::{self, HashMode};

const VERSION: &str = env!("CARGO_PKG_VERSION");

#[derive(Parser)]
#[command(
    name = "drive-atlas",
    version,
    about = "Drive Atlas – a card index for all your drives (Rust version)",
    after_help = "<drive> is a label, a label prefix or a drive ID.\n\
Search syntax: words, -exclude, \"a phrase\", ext:jpg,cr2  type:raw|photo|video|doc  drive:<label>  online  offline\n\
  size>10mb  size<1g  date:2024-06  after:2024-01-01  before:2025  camera:r5  dir  file\n\
  created:2024-06  created-after:  modified:2025  modified-before:  rating>=3  rejected  label:green  tag:dog"
)]
struct Cli {
    #[command(subcommand)]
    cmd: Option<Cmd>,
}

#[derive(Subcommand)]
enum Cmd {
    /// List catalogued drives (online/offline) and new ones
    Drives {
        #[arg(long)]
        json: bool,
    },
    /// Add the drive containing <path> (or a folder on this computer) and scan it
    Add {
        path: String,
        #[arg(long)]
        label: Option<String>,
        /// Don't write the hidden .drive-atlas-id file on the drive
        #[arg(long)]
        no_marker: bool,
        #[arg(long)]
        no_scan: bool,
        /// Content hashes for finding duplicates while unplugged: none, quick, full
        #[arg(long, default_value = "none")]
        hash: String,
        /// Previews kept: none, cover (one per folder), all, large (1024 px, to view photos unplugged)
        #[arg(long, default_value = "cover")]
        thumbs: String,
    },
    /// Rescan a connected drive (all connected drives if none is given)
    Scan {
        drive: Option<String>,
        /// Only this sub-folder of the drive
        #[arg(long)]
        sub: Option<String>,
        #[arg(long, default_value = "none")]
        hash: String,
        #[arg(long)]
        no_exif: bool,
        #[arg(long)]
        skip_hidden: bool,
        /// Previews: none, cover, all, large (default: what the drive was added with)
        #[arg(long)]
        thumbs: Option<String>,
    },
    /// List a folder from the catalog (works offline): <drive>[:folder]
    Ls {
        target: String,
        /// List recursively
        #[arg(short = 'r')]
        recursive: bool,
        /// Created, modified and taken dates
        #[arg(short = 'l')]
        long: bool,
        /// Every stored field
        #[arg(long)]
        json: bool,
    },
    /// Search all drives, e.g. drive-atlas search ext:cr2 smith
    Search {
        /// Words; -word leaves out matches, ext:jpg, size:>1gb, date:2024 …; also --limit N, --json
        #[arg(required = true, trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Show details of a drive; change where it is kept and notes
    Info {
        drive: String,
        #[arg(long)]
        location: Option<String>,
        #[arg(long)]
        notes: Option<String>,
        /// backup, archive, working …
        #[arg(long)]
        role: Option<String>,
        /// true/false: rescan automatically when plugged in
        #[arg(long)]
        auto_sync: Option<String>,
        /// Previews to keep from the next scan on: none, cover, all, large
        #[arg(long)]
        thumbs: Option<String>,
        /// Delete the previews saved so far
        #[arg(long)]
        delete_previews: bool,
    },
    /// Rename a drive (also updates its .drive-atlas-id marker when connected)
    Label { drive: String, label: String },
    /// Remove a drive from the catalog (the drive itself is untouched)
    Forget {
        drive: String,
        /// Don't ask for confirmation
        #[arg(long)]
        yes: bool,
    },
    /// List favorites, or add / rm <drive>:<path>
    Fav {
        action: Option<String>,
        target: Option<String>,
        #[arg(long, default_value = "")]
        note: String,
    },
    /// Files that exist more than once, across all drives (changes nothing)
    Dupes {
        /// Ignore files smaller than this
        #[arg(long, default_value = "1kb")]
        min_size: String,
        /// Compare by quick hash only (faster)
        #[arg(long)]
        quick: bool,
        #[arg(long, default_value_t = 50)]
        limit: usize,
        /// Only groups that involve this drive
        #[arg(long, default_value = "")]
        drive: String,
        #[arg(long)]
        json: bool,
    },
    /// Photos that look the same: resized, re-exported, lightly edited
    Similar {
        /// How different photos may be (0–3 nearly identical, 6 default, 10 loose)
        #[arg(long, default_value_t = 6)]
        threshold: u32,
        #[arg(long, default_value = "")]
        drive: String,
        #[arg(long, default_value_t = 30)]
        limit: usize,
        #[arg(long)]
        json: bool,
    },
    /// RAW+JPEG pairs and files that lost their partner
    Pairs {
        #[arg(long, default_value = "")]
        drive: String,
        /// Also folders where every RAW has its JPEG
        #[arg(long)]
        all: bool,
        #[arg(long)]
        json: bool,
    },
    /// List saved plans
    Plans {
        #[arg(long)]
        json: bool,
    },
    /// Show a plan's steps, or `plan rm <id>`
    Plan { args: Vec<String> },
    /// Carry out a plan (steps on unplugged drives wait)
    Apply {
        id: String,
        /// Show what would happen, change nothing
        #[arg(long)]
        dry_run: bool,
        /// Apply even if it moves folders a Lightroom catalog manages
        #[arg(long)]
        force: bool,
    },
    /// Undo the steps of a plan that were done
    Undo { id: String },
    /// Documents kept in several versions ("report final v2.docx" …)
    Versions {
        #[arg(long, default_value = "")]
        drive: String,
        /// Not only documents: any file that isn't a photo, video or music
        #[arg(long)]
        all_types: bool,
        /// Save a plan for family N (or N,M or all) giving older versions clear names
        #[arg(long, default_value = "")]
        plan: String,
        /// With --plan: gather older versions in a _versions folder next to the newest
        #[arg(long)]
        collect: bool,
        #[arg(long, default_value_t = 30)]
        limit: usize,
        #[arg(long)]
        json: bool,
    },
    /// Folders holding the same files, and which one should stay
    Folders {
        #[arg(long, default_value = "")]
        drive: String,
        #[arg(long, default_value_t = 3)]
        min_files: usize,
        /// Save a merge plan for pair N (or N,M or all)
        #[arg(long, default_value = "")]
        plan: String,
        #[arg(long, default_value_t = 30)]
        limit: usize,
        #[arg(long)]
        json: bool,
    },
    /// Needless nesting such as Shoot/Shoot or Trip/New folder
    Flatten {
        #[arg(long, default_value = "")]
        drive: String,
        /// Save a flatten plan for suggestion N (or N,M or all)
        #[arg(long, default_value = "")]
        plan: String,
        #[arg(long, default_value_t = 50)]
        limit: usize,
        #[arg(long)]
        json: bool,
    },
    /// Rename files by a template, e.g. "{date:YYYYMMDD}_{client}_{seq:4}"
    #[command(name = "rename-files", after_help = cli::tidy::TEMPLATE_HELP)]
    RenameFiles {
        /// <drive>:<folder>
        target: String,
        template: String,
        #[command(flatten)]
        o: OrgArgs,
    },
    /// Move files into folders by date (or any template)
    #[command(after_help = cli::tidy::TEMPLATE_HELP)]
    Sort {
        /// <drive>:<folder>
        target: String,
        #[arg(default_value = "{date:YYYY}/{date:YYYY-MM-DD}")]
        pattern: String,
        /// Build the new folders from the drive root
        #[arg(long)]
        to_root: bool,
        /// Build them next to the folder (in its parent) instead of inside it
        #[arg(long)]
        in_parent: bool,
        #[command(flatten)]
        o: OrgArgs,
    },
    /// Folders that would be clearer sorted
    #[command(alias = "organise")]
    Organize {
        #[arg(long, default_value = "")]
        drive: String,
        #[arg(long, default_value_t = 3)]
        min_days: usize,
        #[arg(long)]
        json: bool,
    },
    /// Compare two versions: text, Word/OpenOffice/PDF, spreadsheets, pictures
    #[command(alias = "compare")]
    Diff {
        /// <drive>:<path> on a connected drive, or a file path
        a: String,
        b: String,
        /// Print every changed line or cell (default: the first 200)
        #[arg(long)]
        all: bool,
        /// For pictures: save the difference picture (PNG) here
        #[arg(long, default_value = "")]
        image: String,
        #[arg(long)]
        json: bool,
    },
    /// Rate or label a photo: 0–5 stars, x to reject (also writes its XMP sidecar)
    Rate {
        /// <drive>:<photo>
        target: String,
        rating: Option<String>,
        /// Colour label: red, yellow, green, blue, purple, or none
        #[arg(long)]
        label: Option<String>,
    },
    /// Ratings: `cull sync` writes waiting sidecars, `cull sessions`, `cull undo [session]`
    Cull { args: Vec<String> },
    /// Lightroom catalogs on the drives and the folders they manage
    #[command(alias = "lr")]
    Lightroom,
    /// `folder-store write <drive>:<folder> [-r]`: keep ratings and words with the folder
    #[command(name = "folder-store")]
    FolderStore {
        action: String,
        target: String,
        /// Also sub-folders
        #[arg(short = 'r')]
        recursive: bool,
    },
    /// Open a file or folder of a connected drive in its usual program
    Open {
        /// <drive>:<path>
        target: String,
    },
    /// A printable page of QR labels for drives (all drives, or the ones named)
    #[command(name = "qr-label", alias = "labels")]
    QrLabel {
        drives: Vec<String>,
        /// Where to save the page (default: drive-labels.html here)
        #[arg(long, default_value = "drive-labels.html")]
        out: String,
        /// Open the page to print it
        #[arg(long, default_value_t = true, action = clap::ArgAction::Set)]
        open: bool,
    },
    /// Words for photos: colours and light, and with --ai what is in them (local Ollama model)
    #[command(alias = "describe")]
    Understand {
        /// Also describe photos with a local vision model (Ollama)
        #[arg(long)]
        ai: bool,
        /// Ollama model (default: the first vision model installed, e.g. moondream)
        #[arg(long, default_value = "")]
        model: String,
        #[arg(long, default_value = "")]
        drive: String,
        /// Stop after this many photos (0 = all)
        #[arg(long, default_value_t = 0)]
        limit: usize,
        /// Describe photos again
        #[arg(long)]
        redo: bool,
    },
    /// The photo words in the catalog, most used first
    #[command(alias = "tags")]
    Words,
    /// Pages for the computer's own search, so it finds files on unplugged drives
    #[command(name = "index-desktop")]
    IndexDesktop {
        /// Where to put the pages (default: Documents/Drive Atlas index)
        #[arg(long, default_value = "")]
        dir: String,
    },
    /// Copies of photos for sharing: resized, cropped, watermarked, location removed
    #[command(after_help = "Presets: web, wordpress, instagram, square, email, full")]
    Export {
        /// <drive>:<folder>
        source: String,
        /// A new folder for the copies
        target: String,
        #[arg(long, default_value = "web")]
        preset: String,
        /// Long side in pixels (overrides the preset's size)
        #[arg(long, default_value_t = 0)]
        size: u32,
        /// JPEG quality 1–100 (default: the preset's)
        #[arg(long, default_value_t = 0)]
        quality: u8,
        /// jpg or png
        #[arg(long, default_value = "jpg")]
        format: String,
        /// PNG logo to put on every picture
        #[arg(long, default_value = "")]
        watermark: String,
        /// Watermark position: br, bl, tr, tl, center
        #[arg(long, default_value = "br")]
        wm_pos: String,
        /// Watermark width as % of the picture width
        #[arg(long, default_value_t = 20)]
        wm_size: u32,
        /// Watermark opacity 1–100
        #[arg(long, default_value_t = 70)]
        wm_opacity: u32,
        /// Keep the GPS location in the copies (removed by default)
        #[arg(long)]
        keep_gps: bool,
        /// No metadata at all in the copies
        #[arg(long)]
        strip_all: bool,
        /// Also photos in sub-folders (kept as sub-folders)
        #[arg(short = 'r')]
        recursive: bool,
        /// Only photos matching these search words, e.g. "date:2024-06"
        #[arg(long, default_value = "")]
        only: String,
    },
    /// Upload copies: `publish wordpress <folder> --site … --user …` or `publish rclone <folder> <remote>:<path>`
    #[command(alias = "upload")]
    Publish {
        /// wordpress (wp) or rclone
        target: String,
        args: Vec<String>,
        /// Site address, e.g. https://example.com (or $DRIVE_ATLAS_WP_SITE)
        #[arg(long, default_value = "")]
        site: String,
        /// WordPress user name (or $DRIVE_ATLAS_WP_USER)
        #[arg(long, default_value = "")]
        user: String,
        /// Application password (better: $DRIVE_ATLAS_WP_PASSWORD, so it isn't in your shell history)
        #[arg(long, default_value = "")]
        app_password: String,
        /// Post status: draft, publish, private or pending
        #[arg(long, default_value = "draft")]
        status: String,
        /// Post title (when uploading one folder)
        #[arg(long, default_value = "")]
        title: String,
        /// Category for every post (default: the folder above each gallery)
        #[arg(long, default_value = "")]
        category: String,
    },
    /// Drive health: `health`, `health check|speed|history <drive> [--size 256] [--json]`
    Health {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Copy a camera card to two drives, checked: `offload <card> --to <drive>:<folder> --to <drive>:<folder>`
    #[command(alias = "import")]
    Offload {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Folders of photos and videos that exist on one drive only
    #[command(alias = "backup-status")]
    Backups {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Before reinstalling a computer: `reinstall check|backup|apps|restore`
    Reinstall {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Look inside a backup: `backup ls <backup> [folder]`, `backup show <backup>`
    #[command(alias = "backups-ls")]
    Backup {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Disk images: `image mount|unmount|unpack|homes|import`
    Image {
        #[arg(trailing_var_arg = true, allow_hyphen_values = true)]
        args: Vec<String>,
    },
    /// Watch for drives being plugged in (checks their health; --sync rescans them)
    Watch {
        /// Rescan catalogued drives automatically when they are plugged in
        #[arg(long, short = 's')]
        sync: bool,
    },
    /// Command plugins and hooks
    #[command(alias = "hooks")]
    Plugins,
    /// Version and catalog location
    Version,
    /// The window app (in its own window, or the browser)
    #[command(aliases = ["app", "window"])]
    Gui {
        /// Don't open a window or browser, just print the address
        #[arg(long)]
        no_browser: bool,
        /// Address to listen on (keep it on 127.0.0.1)
        #[arg(long, default_value = "127.0.0.1:0")]
        addr: String,
        /// Stop about a minute after the last window is closed (used by the menu entry)
        #[arg(long)]
        quit_when_closed: bool,
        /// Show it in the web browser instead of the app window
        #[arg(long)]
        browser: bool,
    },
    /// Browse the catalog in the terminal
    #[command(alias = "tui")]
    Ui,
    #[command(external_subcommand)]
    External(Vec<String>),
}

#[derive(clap::Args)]
struct OrgArgs {
    /// Also files in sub-folders
    #[arg(short = 'r')]
    recursive: bool,
    /// Only files matching these search words, e.g. "type:photo" or "ext:jpg,cr2"
    #[arg(long, default_value = "")]
    only: String,
    /// Value for a custom field, e.g. --set client=Smith (repeatable)
    #[arg(long)]
    set: Vec<String>,
    /// Save as a plan (otherwise only a preview)
    #[arg(long)]
    plan: bool,
    #[arg(long, default_value_t = 40)]
    limit: usize,
}

impl OrgArgs {
    fn into_cli(self) -> cli::tidy::OrganizeArgs {
        cli::tidy::OrganizeArgs { recursive: self.recursive, only: self.only, set: self.set, plan: self.plan, limit: self.limit }
    }
}

/// Runs the hooks for an event and reports failures.
pub(crate) fn fire_hooks(st: &Store, event: &str, payload: serde_json::Value) {
    for r in atlas::plugins::fire(&st.home, env!("CARGO_PKG_VERSION"), event, payload) {
        if !r.ok {
            println!("  hook {event}/{} failed: {}", r.hook, r.output);
        }
    }
}

fn main() {
    // Quietly stop when the output is piped into `head` and the like.
    #[cfg(unix)]
    unsafe {
        libc::signal(libc::SIGPIPE, libc::SIG_DFL);
    }
    if let Err(e) = run() {
        eprintln!("drive-atlas: {e:#}");
        std::process::exit(1);
    }
}

pub(crate) fn color(s: &str, code: &str) -> String {
    if std::io::stdout().is_terminal() && std::env::var_os("NO_COLOR").is_none() {
        format!("{code}{s}\x1b[0m")
    } else {
        s.to_string()
    }
}

pub(crate) fn fit(s: &str, n: usize) -> String {
    if s.chars().count() <= n {
        s.to_string()
    } else {
        s.chars().take(n.saturating_sub(1)).collect::<String>() + "…"
    }
}

fn hash_mode(s: &str) -> Result<HashMode> {
    Ok(match s {
        "none" | "" => HashMode::None,
        "quick" => HashMode::Quick,
        "full" => HashMode::Full,
        _ => bail!("--hash is none, quick or full"),
    })
}

fn thumb_mode(s: &str) -> Result<scan::ThumbMode> {
    scan::ThumbMode::parse(s).ok_or_else(|| anyhow::anyhow!("--thumbs is none, cover, all or large"))
}

#[derive(Clone, Copy, Default)]
struct ScanOpts {
    hash: HashMode,
    no_exif: bool,
    skip_hidden: bool,
    thumbs: Option<scan::ThumbMode>,
}

fn open_store() -> Result<Store> {
    Store::open(default_home()?)
}

fn run() -> Result<()> {
    let cli = Cli::parse();
    let Some(cmd) = cli.cmd else {
        println!(
            "Drive Atlas {VERSION} (Rust). The terminal UI and the window app are coming to the Rust version;\n\
                  for now use the commands below.\n"
        );
        Cli::parse_from(["drive-atlas", "--help"]);
        return Ok(());
    };
    match cmd {
        Cmd::Gui { no_browser, addr, quit_when_closed, browser } => {
            if !browser && !no_browser && addr == "127.0.0.1:0" && start_window_app() {
                println!("Drive Atlas opened in its own window.");
                return Ok(());
            }
            let st = std::sync::Arc::new(open_store()?);
            let opt = atlas::web::Options {
                addr,
                open_browser: !no_browser,
                auto_quit: quit_when_closed,
                version: env!("CARGO_PKG_VERSION").into(),
                ..Default::default()
            };
            atlas::web::run(st, opt, None)
        }
        Cmd::Ui => cli::tui::run(&open_store()?),
        Cmd::Version => {
            println!("drive-atlas {VERSION} (Rust)\ncatalog: {}", default_home()?.display());
            Ok(())
        }
        Cmd::Drives { json } => cmd_drives(&open_store()?, json),
        Cmd::Add { path, label, no_marker, no_scan, hash, thumbs } => {
            let t = thumb_mode(&thumbs)?;
            cmd_add(&open_store()?, &path, label.as_deref().unwrap_or(""), no_marker, no_scan, hash_mode(&hash)?, t)
        }
        Cmd::Scan { drive, sub, hash, no_exif, skip_hidden, thumbs } => {
            let t = thumbs.as_deref().map(thumb_mode).transpose()?;
            let opts = ScanOpts { hash: hash_mode(&hash)?, no_exif, skip_hidden, thumbs: t };
            cmd_scan(&open_store()?, drive.as_deref(), sub.as_deref().unwrap_or(""), opts)
        }
        Cmd::Ls { target, recursive, long, json } => cmd_ls(&open_store()?, &target, recursive, long, json),
        Cmd::Search { args } => {
            // Flags are picked out by hand: "-word" in a query means "leave out word".
            let (mut limit, mut json, mut words) = (200usize, false, Vec::new());
            let mut it = args.into_iter();
            while let Some(a) = it.next() {
                if a == "--json" || a == "-json" {
                    json = true;
                } else if a == "--limit" || a == "-limit" {
                    let v = it.next().unwrap_or_default();
                    limit = v.parse().map_err(|_| anyhow::anyhow!("bad --limit {v:?}"))?;
                } else if let Some(v) = a.strip_prefix("--limit=") {
                    limit = v.parse().map_err(|_| anyhow::anyhow!("bad {a}"))?;
                } else {
                    words.push(a);
                }
            }
            cmd_search(&open_store()?, &words.join(" "), limit, json)
        }
        Cmd::Info { drive, location, notes, role, auto_sync, thumbs, delete_previews } => {
            let st = open_store()?;
            if thumbs.is_some() || delete_previews {
                let d = st.find_drive(&drive)?;
                if let Some(t) = &thumbs {
                    if scan::ThumbMode::parse(t).is_none() {
                        bail!("--thumbs: none, cover, all or large");
                    }
                    st.update_drive(&d.id, |dd| dd.thumb_mode = t.clone())?;
                }
                if delete_previews {
                    atlas::web::delete_previews(&st, &d.id)?;
                }
            }
            cmd_info(&st, &drive, location, notes, role, auto_sync)
        }
        Cmd::Label { drive, label } => cmd_label(&open_store()?, &drive, &label),
        Cmd::Forget { drive, yes } => {
            let st = open_store()?;
            let d = st.find_drive(&drive)?;
            if !yes {
                print!(
                    "Remove {} ({} files) from the catalog? Files on the drive are not touched. [y/N] ",
                    d.label,
                    format::int(d.file_count)
                );
                use std::io::Write;
                std::io::stdout().flush()?;
                let mut ans = String::new();
                std::io::stdin().read_line(&mut ans)?;
                if !matches!(ans.trim().to_lowercase().as_str(), "y" | "yes" | "j" | "jā") {
                    println!("Cancelled.");
                    return Ok(());
                }
            }
            st.remove_drive(&d.id)?;
            println!("Forgot {}", d.label);
            Ok(())
        }
        Cmd::Dupes { min_size, quick, limit, drive, json } => cli::clean::dupes_cmd(&open_store()?, &min_size, quick, limit, &drive, json),
        Cmd::Similar { threshold, drive, limit, json } => cli::clean::similar_cmd(&open_store()?, threshold, &drive, limit, json),
        Cmd::Pairs { drive, all, json } => cli::clean::pairs_cmd(&open_store()?, &drive, all, json),
        Cmd::Plans { json } => cli::clean::plans_cmd(&open_store()?, json),
        Cmd::Plan { args } => cli::clean::plan_cmd(&open_store()?, &args),
        Cmd::Apply { id, dry_run, force } => cli::clean::apply_cmd(&open_store()?, &id, dry_run, force),
        Cmd::Undo { id } => cli::clean::undo_cmd(&open_store()?, &id),
        Cmd::Versions { drive, all_types, plan, collect, limit, json } => {
            cli::tidy::versions_cmd(&open_store()?, &drive, all_types, &plan, collect, limit, json)
        }
        Cmd::Folders { drive, min_files, plan, limit, json } => {
            cli::tidy::folders_cmd(&open_store()?, &drive, min_files, &plan, limit, json)
        }
        Cmd::Flatten { drive, plan, limit, json } => cli::tidy::flatten_cmd(&open_store()?, &drive, &plan, limit, json),
        Cmd::RenameFiles { target, template, o } => cli::tidy::rename_cmd(&open_store()?, &target, &template, &o.into_cli()),
        Cmd::Sort { target, pattern, to_root, in_parent, o } => {
            cli::tidy::sort_cmd(&open_store()?, &target, &pattern, to_root, in_parent, &o.into_cli())
        }
        Cmd::Organize { drive, min_days, json } => cli::tidy::organize_cmd(&open_store()?, &drive, min_days, json),
        Cmd::Diff { a, b, all, image, json } => cli::clean::diff_cmd(&open_store()?, &a, &b, all, &image, json),
        Cmd::Rate { target, rating, label } => cli::photos::rate_cmd(&open_store()?, &target, rating.as_deref(), label.as_deref()),
        Cmd::Cull { args } => cli::photos::cull_cmd(&open_store()?, &args),
        Cmd::Lightroom => cli::photos::lightroom_cmd(&open_store()?),
        Cmd::FolderStore { action, target, recursive } => {
            if action != "write" {
                bail!("usage: drive-atlas folder-store write <drive>:<folder> [-r]\n(scans read the stores; files changed since are reported)");
            }
            cli::photos::folder_store_cmd(&open_store()?, &target, recursive)
        }
        Cmd::Open { target } => {
            let st = open_store()?;
            let (d, rel) = split_target(&st, &target)?;
            let online = connected(&st);
            let Some(vol) = online.get(&d.id) else {
                let mut msg = format!("{} is offline – connect it first", d.label);
                if !d.location.is_empty() {
                    msg += &format!(" (location: {})", d.location);
                }
                bail!(msg);
            };
            let mut p = Path::new(&vol.mount_point).to_path_buf();
            for part in [d.scan_root.as_str(), rel.as_str()] {
                if !part.is_empty() {
                    p = p.join(part);
                }
            }
            std::fs::metadata(&p)?;
            atlas::opener::open(&p)
        }
        Cmd::QrLabel { drives, out, open } => {
            let st = open_store()?;
            let ds = if drives.is_empty() {
                st.drives().into_iter().filter(|d| d.folder.is_empty()).collect()
            // labels are for drives, not folders
            } else {
                drives.iter().map(|r| st.find_drive(r)).collect::<Result<Vec<_>>>()?
            };
            if ds.is_empty() {
                bail!("no drives to label");
            }
            let page = atlas::qr::labels_html(&ds)?;
            let p = std::path::absolute(&out)?;
            std::fs::write(&p, page)?;
            println!("✔ {} labels in {} – print it and cut them out", ds.len(), p.display());
            if open {
                let _ = atlas::opener::open(&p);
            }
            Ok(())
        }
        Cmd::Understand { ai, model, drive, limit, redo } => {
            cli::understand::understand_cmd(&open_store()?, ai, &model, &drive, limit, redo)
        }
        Cmd::Words => cli::understand::words_cmd(&open_store()?),
        Cmd::IndexDesktop { dir } => cli::understand::index_desktop_cmd(&open_store()?, &dir),
        Cmd::Export {
            source,
            target,
            preset,
            size,
            quality,
            format,
            watermark,
            wm_pos,
            wm_size,
            wm_opacity,
            keep_gps,
            strip_all,
            recursive,
            only,
        } => {
            let a = cli::publish::ExportArgs {
                preset,
                size,
                quality,
                format,
                watermark,
                wm_pos,
                wm_size,
                wm_opacity,
                keep_gps,
                strip_all,
                recursive,
                only,
            };
            cli::publish::export_cmd(&open_store()?, &source, &target, a)
        }
        Cmd::Publish { target, args, site, user, app_password, status, title, category } => {
            cli::publish::publish_cmd(&target, &args, cli::publish::WpArgs { site, user, app_password, status, title, category })
        }
        Cmd::Health { args } => cli::health::health_cmd(&open_store()?, &args),
        Cmd::Watch { sync } => cmd_watch(&open_store()?, sync),
        Cmd::Offload { args } => cli::protect::offload_cmd(&open_store()?, &args),
        Cmd::Backups { args } => cli::protect::backups_cmd(&open_store()?, &args),
        Cmd::Reinstall { args } => cli::protect::reinstall_cmd(&open_store()?, &args),
        Cmd::Backup { args } => cli::protect::backup_cmd(&args),
        Cmd::Image { args } => cli::protect::image_cmd(&args),
        Cmd::Plugins => {
            let st = open_store()?;
            let ps = atlas::plugins::list(&st.home);
            println!("{} (programs named drive-atlas-plugin-<name>; run as drive-atlas <name>)", color("Command plugins", "\x1b[1m"));
            if ps.is_empty() {
                println!("  none – put programs in {} or on your PATH", st.home.join("plugins").display());
            }
            for p in &ps {
                println!("  drive-atlas {:<16} {}", p.name, p.path.display());
            }
            println!("{} (programs run after an event, with the details as JSON on stdin)", color("\nHooks", "\x1b[1m"));
            for ev in atlas::plugins::EVENTS {
                println!("  {ev:<16} {}", st.home.join("hooks").join(ev).display());
                for h in atlas::plugins::hooks(&st.home, ev) {
                    println!("    • {}", h.file_name().unwrap_or_default().to_string_lossy());
                }
            }
            println!("\nThe catalog itself is plain JSON (drives.json, files/<drive>.jsonl.gz) for plugins to read. Log: hooks.log");
            Ok(())
        }
        Cmd::External(args) => {
            let st = open_store()?;
            match atlas::plugins::find(&st.home, &args[0]) {
                Some(p) => std::process::exit(atlas::plugins::run(&p, &st.home, env!("CARGO_PKG_VERSION"), &args[1..])?),
                None => bail!("unknown command {:?} (see drive-atlas --help)", args[0]),
            }
        }
        Cmd::Fav { action, target, note } => cmd_fav(&open_store()?, action.as_deref(), target.as_deref(), &note),
    }
}

/// The window app (drive-atlas-window), installed next to this program or on the PATH.
fn window_app_path() -> Option<std::path::PathBuf> {
    let name = if cfg!(windows) { "drive-atlas-window.exe" } else { "drive-atlas-window" };
    if let Ok(exe) = std::env::current_exe() {
        let exe = std::fs::canonicalize(&exe).unwrap_or(exe);
        for p in [exe.with_file_name(name), Path::new("/usr/lib/drive-atlas").join(name)] {
            if p.is_file() {
                return Some(p);
            }
        }
    }
    let paths = std::env::var_os("PATH")?;
    std::env::split_paths(&paths).map(|d| d.join(name)).find(|p| p.is_file())
}

/// Starts the window app; false when it isn't installed or can't start
/// (no web view on this system), so the browser is used instead.
fn start_window_app() -> bool {
    if std::env::var_os("DRIVE_ATLAS_BROWSER").is_some() {
        return false;
    }
    let Some(p) = window_app_path() else { return false };
    let Ok(mut c) = atlas::hidecmd::command(&p.to_string_lossy()).stdin(std::process::Stdio::null()).spawn() else { return false };
    let start = std::time::Instant::now();
    while start.elapsed() < std::time::Duration::from_secs(2) {
        if let Ok(Some(st)) = c.try_wait() {
            // Ended at once: handed over to an open window (exit 0), or could not start.
            return st.success();
        }
        std::thread::sleep(std::time::Duration::from_millis(50));
    }
    true
}

fn cmd_watch(st: &Store, sync: bool) -> Result<()> {
    let mut w = drives::Watcher::default();
    w.poll()?;
    println!("Watching for drives… (Ctrl+C to stop)");
    let mut connected_at: HashMap<String, atlas::gotime::GoTime> = HashMap::new();
    loop {
        std::thread::sleep(std::time::Duration::from_secs(2));
        let (evs, _) = w.poll()?;
        if evs.is_empty() {
            continue;
        }
        let _ = st.reload();
        let (online, matches) = drives::connected(st).unwrap_or_default();
        drives::touch_connected(st, &matches);
        for e in evs {
            let mp = &e.volume.mount_point;
            let here: Vec<(Drive, &Volume)> =
                online.iter().filter(|(_, v)| &v.mount_point == mp).filter_map(|(id, v)| st.drive(id).map(|d| (d, v))).collect();
            let name = here.first().map(|(d, _)| d.label.clone()).unwrap_or_else(|| e.volume.display());
            let ts = chrono::Local::now().format("%H:%M:%S");
            if e.connected {
                let extra = if here.is_empty() { format!("  (new – add with: drive-atlas add {mp})") } else { String::new() };
                println!("{ts}  🔌 connected     {name} at {mp}{extra}");
                for (d, v) in &here {
                    connected_at.insert(d.id.clone(), atlas::gotime::GoTime::now());
                    if let Some(r) = atlas::diskcheck::on_connect(st, d, v) {
                        println!("           {} health: {}", cli::health::level_icon(&r.level), r.summary);
                    }
                }
                for (d, v) in &here {
                    if sync && (d.scan_unfinished || (!d.no_auto_sync && d.role != "system" && d.folder.is_empty())) {
                        if let Err(e) = do_scan(st, d, &v.mount_point, &d.scan_root, ScanOpts::default()) {
                            println!("           ⚠ {e}");
                        }
                    } else if d.scan_unfinished {
                        println!("           its last scan was interrupted – continue it with: drive-atlas scan {:?}", d.label);
                    }
                }
            } else {
                let mut name = name;
                for d in st.drives() {
                    if &d.last_mount == mp {
                        name = d.label.clone();
                        atlas::diskcheck::on_disconnect(st, &d.id, connected_at.remove(&d.id));
                    }
                }
                println!("{ts}  ⏏  disconnected  {name} (still searchable offline)");
            }
        }
    }
}

pub(crate) fn connected(st: &Store) -> HashMap<String, Volume> {
    match drives::connected(st) {
        Ok((online, matches)) => {
            drives::touch_connected(st, &matches);
            online
        }
        Err(e) => {
            eprintln!("warning: could not list connected drives: {e}");
            HashMap::new()
        }
    }
}

fn cmd_drives(st: &Store, json: bool) -> Result<()> {
    let (online, matches) = drives::connected(st).unwrap_or_default();
    drives::touch_connected(st, &matches);
    let mut ds = st.drives();
    if json {
        let rows: Vec<serde_json::Value> = ds
            .iter()
            .map(|d| {
                let mut v = serde_json::to_value(d).unwrap();
                v["online"] = online.contains_key(&d.id).into();
                if let Some(vol) = online.get(&d.id) {
                    v["mount"] = vol.mount_point.clone().into();
                }
                v
            })
            .collect();
        println!("{}", serde_json::to_string_pretty(&rows)?);
        return Ok(());
    }
    if ds.is_empty() {
        println!("No drives in the catalog yet.");
    } else {
        println!("{}", color("CATALOGUED DRIVES", "\x1b[1m"));
        ds.sort_by_key(|d| !online.contains_key(&d.id));
        for d in &ds {
            let status = match online.get(&d.id) {
                Some(v) => format!("{}  at {}", color("● online ", "\x1b[32m"), v.mount_point),
                None => format!("{}  seen {}", color("○ offline", "\x1b[90m"), format::ago(d.last_seen.0)),
            };
            let loc = if d.location.is_empty() { String::new() } else { format!("  📍 {}", d.location) };
            println!("  {:<28} {status}", fit(&d.label, 28));
            println!(
                "  {:<28} {} files · {} · scanned {} · id {}{loc}",
                "",
                format::int(d.file_count),
                format::usize_fmt(d.total_bytes),
                format::ago(d.last_scan.0),
                &d.id[..d.id.len().min(8)]
            );
        }
    }
    let fresh: Vec<&drives::Match> = matches.iter().filter(|m| m.drive.is_none() && !drives::own_disk(&m.volume)).collect();
    if !drives::home_catalogued(st) {
        println!("\nThis computer: catalogue your home folder with  drive-atlas add ~   (or a folder in it:  drive-atlas add ~/Pictures)");
    }
    if !fresh.is_empty() {
        println!("\n{}", color("CONNECTED, NOT ADDED YET", "\x1b[1m"));
        for m in fresh {
            let v = &m.volume;
            let mut extra = match &m.marker {
                Some(mk) => format!("  (has {} from another catalog: {:?})", drives::MARKER_NAME, mk.label),
                None => String::new(),
            };
            if m.clone {
                extra = "  ⚠ looks like a clone of another connected drive".into();
            }
            let kind = if v.system {
                " [system]"
            } else if v.removable {
                " [removable]"
            } else {
                ""
            };
            println!("  + {:<26} {}  {} {}{kind}{extra}", fit(&v.display(), 26), v.mount_point, format::usize_fmt(v.capacity), v.fs_type);
        }
        println!("\n  Add one with:  drive-atlas add <mount point> --label \"My label\"");
    }
    Ok(())
}

fn cmd_add(st: &Store, path: &str, label: &str, no_marker: bool, no_scan: bool, hash: HashMode, thumbs: scan::ThumbMode) -> Result<()> {
    let abs = drives::expand_path(path)?;
    let vol = drives::resolve_mount(&abs)?;
    let (d, mount) = if drives::own_disk(&vol) {
        // This computer's own disk: only the home folder or folders inside it.
        let d = drives::add_folder(st, path, label)?;
        let m = d.folder.clone();
        println!("Added {} (folder {}, id {}) – nothing is written there.", d.label, d.folder, &d.id[..8]);
        (d, m)
    } else {
        let (d, warning) = drives::register(st, &vol, label, no_marker)?;
        if let Some(w) = warning {
            eprintln!("note: {w}");
        }
        println!("Added {} ({} at {}, id {})", d.label, format::usize_fmt(vol.capacity), vol.mount_point, d.id);
        (d, vol.mount_point.clone())
    };
    if no_scan {
        return Ok(());
    }
    do_scan(st, &d, &mount, "", ScanOpts { hash, thumbs: Some(thumbs), ..Default::default() })
}

fn do_scan(st: &Store, d: &Drive, mount: &str, sub: &str, o: ScanOpts) -> Result<()> {
    println!("Scanning {} at {} …", d.label, mount);
    let tty = std::io::stderr().is_terminal();
    let width = crossterm::terminal::size().map(|(w, _)| w as usize).unwrap_or(100);
    let mut progress = |p: &scan::Progress| {
        if tty {
            eprint!("\r\x1b[K  {}", fit(&p.line(), width.saturating_sub(3)));
        }
    };
    let res = scan::scan_drive(
        st,
        d,
        Path::new(mount),
        sub,
        scan::Options {
            hash: o.hash,
            no_exif: o.no_exif,
            skip_hidden: o.skip_hidden,
            thumbs: o.thumbs,
            thumb_size: 0,
            progress: Some(&mut progress),
        },
    );
    if tty {
        eprint!("\r\x1b[K");
    }
    let res = res?;
    println!(
        "✔ {}: {} files, {} folders, {}, {} previews in {:.1}s",
        d.label,
        format::int(res.files as i64),
        format::int(res.dirs as i64),
        format::usize_fmt(res.bytes),
        format::int(res.thumbs as i64),
        res.duration.as_secs_f64()
    );
    if res.unfinished {
        println!("⏸ {} was disconnected while previews were made: the file list is complete, the previews continue the next time it is connected", d.label);
    }
    fire_hooks(
        st,
        "scan-done",
        serde_json::json!({"drive": d.id, "label": d.label, "files": res.files, "folders": res.dirs, "bytes": res.bytes}),
    );
    if !res.changed.is_empty() {
        println!("  {} files changed since their folder store was written (another program?), e.g.:", res.changed.len());
        for c in res.changed.iter().take(5) {
            println!("    {}: {}", c.path, c.reason);
        }
    }
    if res.errors > 0 {
        eprintln!("  {} could not be read, e.g.:", res.errors);
        for e in &res.first_errors {
            eprintln!("    {e}");
        }
    }
    Ok(())
}

fn cmd_scan(st: &Store, drive: Option<&str>, sub: &str, o: ScanOpts) -> Result<()> {
    let online = connected(st);
    let targets: Vec<Drive> = match drive {
        Some(r) => vec![st.find_drive(r)?],
        None => st.drives().into_iter().filter(|d| online.contains_key(&d.id)).collect(),
    };
    if targets.is_empty() {
        println!("No catalogued drive is connected.");
    }
    for d in targets {
        let Some(v) = online.get(&d.id) else {
            bail!("{} is not connected – plug it in first", d.label);
        };
        let mount = if d.folder.is_empty() { v.mount_point.clone() } else { d.folder.clone() };
        let sub = if sub.is_empty() { d.scan_root.clone() } else { sub.to_string() };
        do_scan(st, &d, &mount, &sub, o)?;
    }
    Ok(())
}

/// "<drive>[:folder]" → drive and folder.
pub(crate) fn split_target(st: &Store, t: &str) -> Result<(Drive, String)> {
    // A drive letter like "E:" must not be taken for "drive:folder".
    if let Ok(d) = st.find_drive(t) {
        return Ok((d, String::new()));
    }
    match t.split_once(':') {
        Some((dr, p)) => Ok((st.find_drive(dr)?, p.trim_matches('/').to_string())),
        None => Ok((st.find_drive(t)?, String::new())),
    }
}

fn cmd_ls(st: &Store, target: &str, recursive: bool, long: bool, json: bool) -> Result<()> {
    let (d, dir) = split_target(st, target)?;
    let es = st.entries(&d.id)?;
    let mut rows: Vec<&Entry> = es
        .iter()
        .filter(|e| if recursive { dir.is_empty() || e.path == dir || e.path.starts_with(&format!("{dir}/")) } else { e.dir() == dir })
        .collect();
    if rows.is_empty() {
        bail!("nothing catalogued in {}:/{}", d.label, dir);
    }
    rows.sort_by(|a, b| {
        let dirs_first = if recursive { std::cmp::Ordering::Equal } else { b.is_dir.cmp(&a.is_dir) };
        dirs_first.then(a.path.to_lowercase().cmp(&b.path.to_lowercase()))
    });
    let date = |u: i64| if u == 0 { String::new() } else { atlas::organize::format_date(u, "YYYY-MM-DD hh:mm") };
    if json {
        let iso = |u: i64| {
            chrono::DateTime::from_timestamp(u, 0)
                .filter(|_| u != 0)
                .map(|t| t.with_timezone(&chrono::Local).to_rfc3339_opts(chrono::SecondsFormat::Secs, true))
        };
        let out: Vec<serde_json::Value> = rows
            .iter()
            .map(|e| {
                let mut v = serde_json::json!({ "name": e.name(), "path": e.path });
                if e.is_dir {
                    v["dir"] = true.into();
                } else if !e.ext().is_empty() {
                    v["ext"] = e.ext().into();
                }
                v["size"] = e.size.into();
                if let Some(c) = iso(e.created) {
                    v["created"] = c.into();
                }
                v["modified"] = iso(e.mod_time).unwrap_or_default().into();
                if let Some(t) = iso(e.taken) {
                    v["taken"] = t.into();
                }
                if !e.camera.is_empty() {
                    v["camera"] = e.camera.clone().into();
                }
                v
            })
            .collect();
        println!("{}", serde_json::to_string_pretty(&out)?);
        return Ok(());
    }
    if long {
        println!("{}", color(&format!("{:>9}  {:<16}  {:<16}  {:<16}  Name", "Size", "Created", "Modified", "Taken"), "\x1b[1m"));
    }
    for e in rows {
        let mut name = if recursive { e.path.clone() } else { e.name().to_string() };
        let size = if e.is_dir {
            name = color(&format!("{name}/"), "\x1b[36m");
            String::new()
        } else {
            format::size(e.size)
        };
        if long {
            println!("{size:>9}  {:<16}  {:<16}  {:<16}  {name}", date(e.created), date(e.mod_time), date(e.taken));
        } else {
            println!("{size:>9}  {:>16}  {name}", date(e.mod_time));
        }
    }
    Ok(())
}

fn cmd_search(st: &Store, q: &str, limit: usize, json: bool) -> Result<()> {
    let parsed = query::parse(q)?;
    let online: HashMap<String, bool> = connected(st).into_keys().map(|k| (k, true)).collect();
    let (hits, total) = query::run(st, &parsed, &online, limit)?;
    if json {
        let rows: Vec<serde_json::Value> = hits
            .iter()
            .map(|h| {
                let e = &h.entry;
                let mut v =
                    serde_json::json!({"drive": h.drive.label, "driveId": h.drive.id, "online": h.online, "path": e.path, "size": e.size});
                if e.is_dir {
                    v["dir"] = true.into();
                }
                if !e.ext().is_empty() {
                    v["ext"] = e.ext().into();
                }
                if e.created != 0 {
                    v["created"] = e.created.into();
                }
                v["modTime"] = e.mod_time.into();
                if e.taken != 0 {
                    v["taken"] = e.taken.into();
                }
                if !e.camera.is_empty() {
                    v["camera"] = e.camera.clone().into();
                }
                v
            })
            .collect();
        println!("{}", serde_json::to_string_pretty(&rows)?);
        return Ok(());
    }
    for h in &hits {
        let dot = if h.online { color("●", "\x1b[32m") } else { color("○", "\x1b[90m") };
        let (p, size) =
            if h.entry.is_dir { (format!("{}/", h.entry.path), String::new()) } else { (h.entry.path.clone(), format::size(h.entry.size)) };
        println!("{dot} {}:{p}  {}", color(&h.drive.label, "\x1b[1m"), color(&size, "\x1b[90m"));
    }
    if total > hits.len() {
        println!("… {} more (use --limit 0 to show all)", format::int((total - hits.len()) as i64));
    }
    println!("{} results", format::int(total as i64));
    Ok(())
}

fn cmd_info(
    st: &Store,
    drive: &str,
    location: Option<String>,
    notes: Option<String>,
    role: Option<String>,
    auto_sync: Option<String>,
) -> Result<()> {
    let d = st.find_drive(drive)?;
    if location.is_some() || notes.is_some() || role.is_some() || auto_sync.is_some() {
        st.update_drive(&d.id, |dd| {
            if let Some(v) = location {
                dd.location = v;
            }
            if let Some(v) = notes {
                dd.notes = v;
            }
            if let Some(v) = role {
                dd.role = v;
            }
            if let Some(v) = &auto_sync {
                dd.no_auto_sync = matches!(v.as_str(), "false" | "no" | "0");
            }
        })?;
    }
    let d = st.drive(&d.id).unwrap_or(d);
    let online = connected(st);
    let kv = |k: &str, v: &str| {
        if !v.is_empty() {
            println!("  {k:<10} {v}");
        }
    };
    println!("{}", color(&d.label, "\x1b[1m"));
    match online.get(&d.id) {
        Some(v) => kv("Status", &format!("● connected at {}", v.mount_point)),
        None => kv("Status", &format!("○ offline, last seen {} at {}", format::ago(d.last_seen.0), d.last_mount)),
    }
    kv("Location", &d.location);
    kv("Role", &d.role);
    kv("Notes", &d.notes);
    kv("Files", &format!("{} ({})", format::int(d.file_count), format::usize_fmt(d.total_bytes)));
    kv("Capacity", &format::usize_fmt(d.capacity));
    kv("FS", &d.fs_type);
    kv("Scanned", &format::ago(d.last_scan.0));
    if d.scan_unfinished {
        kv("", "the last scan was interrupted: it continues the next time the drive is connected (or run drive-atlas scan)");
    }
    if !d.folder.is_empty() {
        kv("Folder", &format!("{} (on {})", d.folder, d.host));
    } else {
        kv("Folder", &d.scan_root);
    }
    kv("UUID", &d.uuid);
    kv("Hardware", &d.hardware_id);
    let ident = if !d.folder.is_empty() {
        "folder path on this computer (nothing written there)".to_string()
    } else if d.has_marker {
        format!("{} marker", drives::MARKER_NAME)
    } else {
        "fingerprint".to_string()
    };
    kv("Identity", &ident);
    kv("Previews", &d.thumb_mode);
    kv(
        "Auto-sync",
        if !d.folder.is_empty() {
            "off for folders on this computer – rescan with `drive-atlas scan`"
        } else if d.no_auto_sync {
            "off"
        } else {
            "on (when plugged in, in the app or `drive-atlas watch --sync`)"
        },
    );
    kv("ID", &d.id);
    Ok(())
}

fn cmd_label(st: &Store, drive: &str, label: &str) -> Result<()> {
    let d = st.find_drive(drive)?;
    st.update_drive(&d.id, |dd| dd.label = label.to_string())?;
    let online = connected(st);
    if let Some(v) = online.get(&d.id) {
        if d.folder.is_empty() && d.has_marker {
            let root = Path::new(&v.mount_point);
            if let Ok(mut m) = drives::read_marker(root) {
                m.label = label.to_string();
                if let Err(e) = drives::write_marker(root, m) {
                    eprintln!("note: could not update the marker on the drive: {e}");
                }
            }
        }
    }
    println!("{} is now called {label}", d.label);
    Ok(())
}

fn cmd_fav(st: &Store, action: Option<&str>, target: Option<&str>, note: &str) -> Result<()> {
    match (action, target) {
        (None, _) | (Some("ls"), _) => {
            let favs = st.favorites();
            if favs.is_empty() {
                println!("No favorites yet. Add one with: drive-atlas fav add <drive>:<path>");
            }
            for f in favs {
                let label = st.drive(&f.drive_id).map(|d| d.label).unwrap_or(f.drive_id.clone());
                println!("  ★ {label}:{}  {}", f.path, f.note);
            }
            Ok(())
        }
        (Some(a @ ("add" | "rm")), Some(t)) => {
            let (d, p) = split_target(st, t)?;
            st.set_favorite(&d.id, &p, note, a == "add")?;
            println!("{} {}:{}", if a == "add" { "★ Added" } else { "Removed" }, d.label, p);
            Ok(())
        }
        _ => bail!("usage: drive-atlas fav [add|rm <drive>:<path>]"),
    }
}
