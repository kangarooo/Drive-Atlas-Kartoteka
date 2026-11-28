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
        /// Created, modified and taken dates
        #[arg(short = 'l')]
        long: bool,
        /// Every stored field
        #[arg(long)]
        json: bool,
    },
    /// Search all drives, e.g. drive-atlas search ext:cr2 smith
    Search {
        #[arg(required = true)]
        query: Vec<String>,
        #[arg(long, default_value_t = 200)]
        limit: usize,
        #[arg(long)]
        json: bool,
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
        #[arg(long)]
        auto_sync: Option<bool>,
    },
    /// Rename a drive (also updates its .drive-atlas-id marker when connected)
    Label { drive: String, label: String },
    /// Remove a drive from the catalog (the drive itself is untouched)
    Forget { drive: String },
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
    /// Version and catalog location
    Version,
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

fn fit(s: &str, n: usize) -> String {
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
        Cmd::Ls { target, long, json } => cmd_ls(&open_store()?, &target, long, json),
        Cmd::Search { query, limit, json } => cmd_search(&open_store()?, &query.join(" "), limit, json),
        Cmd::Info { drive, location, notes, role, auto_sync } => cmd_info(&open_store()?, &drive, location, notes, role, auto_sync),
        Cmd::Label { drive, label } => cmd_label(&open_store()?, &drive, &label),
        Cmd::Forget { drive } => {
            let st = open_store()?;
            let d = st.find_drive(&drive)?;
            st.remove_drive(&d.id)?;
            println!("Forgot {} – nothing on the drive was changed.", d.label);
            Ok(())
        }
        Cmd::Dupes { min_size, quick, limit, drive, json } => cli::clean::dupes_cmd(&open_store()?, &min_size, quick, limit, &drive, json),
        Cmd::Similar { threshold, drive, limit, json } => cli::clean::similar_cmd(&open_store()?, threshold, &drive, limit, json),
        Cmd::Pairs { drive, all, json } => cli::clean::pairs_cmd(&open_store()?, &drive, all, json),
        Cmd::Plans { json } => cli::clean::plans_cmd(&open_store()?, json),
        Cmd::Plan { args } => cli::clean::plan_cmd(&open_store()?, &args),
        Cmd::Apply { id, dry_run } => cli::clean::apply_cmd(&open_store()?, &id, dry_run),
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
        Cmd::Fav { action, target, note } => cmd_fav(&open_store()?, action.as_deref(), target.as_deref(), &note),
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
    if !fresh.is_empty() {
        println!("\n{}", color("CONNECTED, NOT ADDED YET", "\x1b[1m"));
        for m in fresh {
            let v = &m.volume;
            println!("  + {:<26} {}  {} {}", fit(&v.display(), 26), v.mount_point, format::usize_fmt(v.capacity), v.fs_type);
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
    let mut progress = |files: u64, bytes: u64, p: &str| {
        if tty {
            eprint!("\r\x1b[K  {} files, {}  {}", format::int(files as i64), format::usize_fmt(bytes), fit(p, 60));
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
    )?;
    if tty {
        eprint!("\r\x1b[K");
    }
    println!(
        "✔ {}: {} files, {} folders, {}, {} previews in {:.1}s",
        d.label,
        format::int(res.files as i64),
        format::int(res.dirs as i64),
        format::usize_fmt(res.bytes),
        format::int(res.thumbs as i64),
        res.duration.as_secs_f64()
    );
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

fn date(unix: i64) -> String {
    if unix == 0 {
        return "–".into();
    }
    chrono::DateTime::from_timestamp(unix, 0)
        .map(|t| t.with_timezone(&chrono::Local).format("%Y-%m-%d %H:%M").to_string())
        .unwrap_or_default()
}

fn cmd_ls(st: &Store, target: &str, long: bool, json: bool) -> Result<()> {
    let (d, dir) = split_target(st, target)?;
    let es = st.entries(&d.id)?;
    let mut kids: Vec<&Entry> = es.iter().filter(|e| e.dir() == dir).collect();
    if kids.is_empty() && !dir.is_empty() && !es.iter().any(|e| e.path == dir) {
        bail!("{}:{} is not in the catalog", d.label, dir);
    }
    kids.sort_by(|a, b| b.is_dir.cmp(&a.is_dir).then(a.path.to_lowercase().cmp(&b.path.to_lowercase())));
    if json {
        println!("{}", serde_json::to_string_pretty(&kids)?);
        return Ok(());
    }
    // Folder sizes from everything below them.
    let mut sizes: HashMap<&str, (i64, i64)> = HashMap::new();
    for e in es.iter().filter(|e| !e.is_dir) {
        let mut p = e.dir();
        loop {
            let s = sizes.entry(p).or_default();
            s.0 += 1;
            s.1 += e.size;
            if p.is_empty() {
                break;
            }
            p = match p.rfind('/') {
                Some(i) => &p[..i],
                None => "",
            };
        }
    }
    println!("{}:{}", d.label, if dir.is_empty() { "/".to_string() } else { format!("/{dir}") });
    for e in kids {
        let (size, extra) = if e.is_dir {
            let (n, b) = sizes.get(e.path.as_str()).copied().unwrap_or_default();
            (format::size(b), format!("{} files", format::int(n)))
        } else {
            (format::size(e.size), e.camera.clone())
        };
        let name = if e.is_dir { color(&format!("{}/", e.name()), "\x1b[34;1m") } else { e.name().to_string() };
        if long {
            println!(
                "  {:>9}  created {:<16}  modified {:<16}  taken {:<16}  {name}  {}",
                size,
                date(e.created),
                date(e.mod_time),
                date(e.taken),
                color(&extra, "\x1b[90m")
            );
        } else {
            println!("  {:>9}  {name}  {}", size, color(&extra, "\x1b[90m"));
        }
    }
    Ok(())
}

fn cmd_search(st: &Store, q: &str, limit: usize, json: bool) -> Result<()> {
    let parsed = query::parse(q)?;
    if parsed.is_empty() {
        bail!("nothing to search for");
    }
    let online: HashMap<String, bool> = connected(st).into_keys().map(|k| (k, true)).collect();
    let (hits, total) = query::run(st, &parsed, &online, limit)?;
    if json {
        let rows: Vec<serde_json::Value> = hits
            .iter()
            .map(|h| serde_json::json!({"drive": h.drive.label, "driveId": h.drive.id, "online": h.online, "entry": h.entry}))
            .collect();
        println!("{}", serde_json::to_string_pretty(&rows)?);
        return Ok(());
    }
    for h in &hits {
        let dot = if h.online { color("●", "\x1b[32m") } else { color("○", "\x1b[90m") };
        let size = if h.entry.is_dir { "folder".to_string() } else { format::size(h.entry.size) };
        println!("{dot} {:<20} {:>9}  {}", fit(&h.drive.label, 20), size, h.entry.path);
    }
    if total > hits.len() {
        println!("… {} more (use --limit)", format::int((total - hits.len()) as i64));
    }
    println!("{} found", format::int(total as i64));
    Ok(())
}

fn cmd_info(
    st: &Store,
    drive: &str,
    location: Option<String>,
    notes: Option<String>,
    role: Option<String>,
    auto_sync: Option<bool>,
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
            if let Some(v) = auto_sync {
                dd.no_auto_sync = !v;
            }
        })?;
    }
    let d = st.drive(&d.id).unwrap_or(d);
    let rows = [
        ("Label", d.label.clone()),
        ("ID", d.id.clone()),
        ("Kind", if d.is_folder() { format!("folder {} on {}", d.folder, d.host) } else { "drive".into() }),
        ("Where it is kept", d.location.clone()),
        ("Notes", d.notes.clone()),
        ("Role", d.role.clone()),
        ("Volume name", d.volume_name.clone()),
        ("File system", d.fs_type.clone()),
        ("UUID / serial", d.uuid.clone()),
        ("Disk", d.hardware_id.clone()),
        ("Size", format!("{} ({} free)", format::usize_fmt(d.capacity), format::usize_fmt(d.free_bytes))),
        ("Catalogued", format!("{} files, {}", format::int(d.file_count), format::usize_fmt(d.total_bytes))),
        ("Last mounted at", d.last_mount.clone()),
        ("Last seen", format::ago(d.last_seen.0)),
        ("Last scan", format::ago(d.last_scan.0)),
        ("Marker file", if d.has_marker { "yes".into() } else { "no (recognised by fingerprint)".into() }),
        ("Syncs when plugged in", if d.no_auto_sync { "no".into() } else { "yes".into() }),
    ];
    for (k, v) in rows {
        if !v.is_empty() {
            println!("  {:<22} {v}", k);
        }
    }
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
                println!("No favorites yet: drive-atlas fav add <drive>:<path>");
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
