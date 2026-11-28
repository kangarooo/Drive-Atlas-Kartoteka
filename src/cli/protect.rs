//! offload, backups, reinstall, backup (look inside), image.

use std::collections::{BTreeMap, HashMap};
use std::io::{IsTerminal, Write};
use std::path::{Path, PathBuf};

use anyhow::{anyhow, bail, Result};

use atlas::catalog::{Drive, Store};
use atlas::protect::archive::{self, RestoreOptions, FORMATS, FORMAT_VAULT, NEED_PASSWORD};
use atlas::protect::offload::{offload, OffloadOptions, Target};
use atlas::protect::reinstall::{backup_unique, home_entry, select, SelectOptions, Unique};
use atlas::protect::{appsreport, image, kb, status};
use atlas::{drives, format, ops};

use super::clean::{label_of, print_json};
use crate::{color, fire_hooks, fit, split_target};

/// Go-style flags: `--name value`, `--name=value`, `-name`; the rest are positional.
struct Flags {
    vals: HashMap<String, Vec<String>>,
    pos: Vec<String>,
}

impl Flags {
    fn parse(args: &[String], bools: &[&str], values: &[&str]) -> Result<Flags> {
        let mut f = Flags { vals: HashMap::new(), pos: Vec::new() };
        let mut it = args.iter();
        while let Some(a) = it.next() {
            let Some(name) = a.strip_prefix("--").or_else(|| a.strip_prefix('-')).filter(|n| !n.is_empty()) else {
                f.pos.push(a.clone());
                continue;
            };
            let (name, inline) = match name.split_once('=') {
                Some((n, v)) => (n, Some(v.to_string())),
                None => (name, None),
            };
            if bools.contains(&name) {
                f.vals.entry(name.into()).or_default().push(inline.unwrap_or_else(|| "true".into()));
            } else if values.contains(&name) {
                let v = match inline {
                    Some(v) => v,
                    None => it.next().cloned().ok_or_else(|| anyhow!("flag needs an argument: -{name}"))?,
                };
                f.vals.entry(name.into()).or_default().push(v);
            } else {
                bail!("flag provided but not defined: -{name}");
            }
        }
        Ok(f)
    }
    fn bool(&self, n: &str) -> bool {
        self.vals.get(n).and_then(|v| v.last()).is_some_and(|v| v != "false")
    }
    fn str(&self, n: &str, def: &str) -> String {
        self.vals.get(n).and_then(|v| v.last()).cloned().unwrap_or_else(|| def.into())
    }
    fn all(&self, n: &str) -> Vec<String> {
        self.vals.get(n).cloned().unwrap_or_default()
    }
    fn int(&self, n: &str, def: usize) -> Result<usize> {
        match self.vals.get(n).and_then(|v| v.last()) {
            Some(v) => v.parse().map_err(|_| anyhow!("invalid value {v:?} for flag -{n}")),
            None => Ok(def),
        }
    }
}

fn tty() -> bool {
    std::io::stderr().is_terminal()
}

fn width() -> usize {
    crossterm::terminal::size().map(|(w, _)| w as usize).unwrap_or(80)
}

fn progress_line() -> impl FnMut(usize, usize, &str) {
    let on = tty();
    let w = width();
    move |done, total, name| {
        if on {
            let s = if total > 0 { format!("  {done}/{total}  {name}") } else { format!("  {done}  {name}") };
            eprint!("\r{}\x1b[K", fit(&s, w.saturating_sub(1)));
        }
    }
}

fn clear_line() {
    if tty() {
        eprint!("\r\x1b[K");
    }
}

/// "<drive>:<folder>" on a connected drive.
fn target_of(st: &Store, roots: &ops::Roots, r: &str) -> Result<Target> {
    let (d, folder) = split_target(st, r)?;
    let root = roots.get(&d.id).ok_or_else(|| anyhow!("{} is not connected", d.label))?;
    Ok(Target { drive_id: d.id, root: root.clone(), folder })
}

fn display_dir(f: &str) -> &str {
    if f.is_empty() {
        "/"
    } else {
        f
    }
}

// ---------- offload ----------

pub fn offload_cmd(st: &Store, args: &[String]) -> Result<()> {
    let f = Flags::parse(args, &["all"], &["to", "pattern"])?;
    let to = f.all("to");
    if f.pos.len() != 1 || to.is_empty() {
        bail!("usage: drive-atlas offload <card or folder> --to <drive>:<folder> --to <other drive>:<folder>");
    }
    let src = drives::expand_path(&f.pos[0])?;
    let roots = ops::connected_roots(st)?;
    let ts = to.iter().map(|r| target_of(st, &roots, r)).collect::<Result<Vec<_>>>()?;
    if ts.len() == 1 {
        println!("{}", color("Only one target: if that drive fails, these photos are gone. Add a second --to.", "\x1b[33m"));
    }
    let mut p = progress_line();
    let opt = OffloadOptions { pattern: f.str("pattern", "{date:YYYY}/{date:YYYY-MM-DD}"), all: f.bool("all"), progress: Some(&mut p) };
    let rep = offload(st, &src, &ts, opt);
    clear_line();
    let rep = rep?;
    let label = label_of(st);
    for c in rep.files.iter().flatten() {
        for (i, s) in c.status.iter().enumerate() {
            if s != "copied" && s != "already there" {
                println!("  ✗ {} → {}: {s}", c.rel, label(&rep.targets[i].drive_id));
            }
        }
    }
    let safe = rep.safe_everywhere() && ts.len() >= 2;
    fire_hooks(
        st,
        "offload-done",
        serde_json::json!({"source": rep.source, "copied": rep.copied, "present": rep.present, "failed": rep.failed, "safe": safe}),
    );
    println!(
        "✔ {} copied ({}), {} already safe, {} failed · checked with SHA-256 on every drive",
        rep.copied,
        format::size(rep.bytes),
        rep.present,
        rep.failed
    );
    if safe {
        println!("{}", color("Every file is on both drives and checked: the card can be formatted (in the camera).", "\x1b[32m"));
    } else if rep.failed > 0 {
        println!("{}", color("Don't format the card yet: some files are not safely copied.", "\x1b[31m"));
    }
    Ok(())
}

// ---------- backups (which folders are on one drive only) ----------

pub fn backups_cmd(st: &Store, args: &[String]) -> Result<()> {
    let f = Flags::parse(args, &["all", "json"], &["drive", "min-files", "limit"])?;
    let drive = f.str("drive", "");
    let id = if drive.is_empty() { String::new() } else { st.find_drive(&drive)?.id };
    let limit = f.int("limit", 40)?;
    let ss = status::backup_status(st, &status::StatusOptions { drive_id: id, all: f.bool("all"), min_files: f.int("min-files", 5)? })?;
    if f.bool("json") {
        if ss.is_empty() {
            println!("null");
            return Ok(());
        }
        return print_json(&ss);
    }
    let (mut risk, mut only) = (0i64, 0);
    for (i, s) in ss.iter().enumerate() {
        if s.only_on != "backed up" {
            risk += s.bytes;
        }
        if s.only_on == "only here" {
            only += 1;
        }
        if limit > 0 && i >= limit {
            continue;
        }
        let c = match s.only_on.as_str() {
            "partly" => "\x1b[33m",
            "backed up" => "\x1b[32m",
            _ => "\x1b[31m",
        };
        let mut extra = match s.others.as_deref() {
            Some(o) if !o.is_empty() => format!(" · copies on {}", o.join(", ")),
            _ => String::new(),
        };
        if s.only_on == "partly" {
            extra = format!(" · {} of {} files only here{extra}", s.single, s.files);
        }
        println!(
            "  {} {}:{}  {} files, {}{extra}",
            color(&format!("{:<10}", s.only_on), c),
            s.label,
            display_dir(&s.folder),
            s.files,
            format::size(s.bytes)
        );
    }
    if ss.is_empty() {
        println!("Every folder of photos and videos is on at least two drives.");
        return Ok(());
    }
    if risk == 0 {
        println!("\nEvery folder shown is on at least two drives.");
        return Ok(());
    }
    println!("\n{only} folders exist on only one drive · {} would be lost with one disk", format::size(risk));
    println!("Copy them to a second drive, e.g.:  drive-atlas offload <folder> --to <backup drive>:<folder>");
    Ok(())
}

// ---------- passwords ----------

fn read_password(prompt: &str) -> Result<String> {
    if !std::io::stdin().is_terminal() {
        bail!("no terminal to ask for a password");
    }
    print!("{prompt}");
    std::io::stdout().flush()?;
    crossterm::terminal::enable_raw_mode()?;
    let r = (|| -> Result<String> {
        use crossterm::event::{read, Event, KeyCode, KeyEventKind, KeyModifiers};
        let mut pw = String::new();
        loop {
            if let Event::Key(k) = read()? {
                if k.kind == KeyEventKind::Release {
                    continue;
                }
                match k.code {
                    KeyCode::Enter => return Ok(pw),
                    KeyCode::Char('c') if k.modifiers.contains(KeyModifiers::CONTROL) => bail!("cancelled"),
                    KeyCode::Backspace => {
                        pw.pop();
                    }
                    KeyCode::Char(c) => pw.push(c),
                    _ => {}
                }
            }
        }
    })();
    let _ = crossterm::terminal::disable_raw_mode();
    print!("\r\n");
    r
}

/// From $DRIVE_ATLAS_BACKUP_PASSWORD, or asked (twice when making a backup).
fn backup_password(confirm: bool) -> Result<String> {
    if let Ok(pw) = std::env::var("DRIVE_ATLAS_BACKUP_PASSWORD") {
        if !pw.is_empty() {
            return Ok(pw);
        }
    }
    let pw = read_password("Backup password: ").map_err(|e| anyhow!("{e} (or set DRIVE_ATLAS_BACKUP_PASSWORD)"))?;
    if confirm {
        if read_password("Again, to be sure: ")? != pw {
            bail!("the two passwords differ");
        }
        println!(
            "{}",
            color("Keep this password somewhere safe (not only on this computer): without it the backup can't be opened.", "\x1b[33m")
        );
    }
    Ok(pw)
}

// ---------- reinstall ----------

const REINSTALL_USAGE: &str = "usage:
  drive-atlas reinstall check [--all]
  drive-atlas reinstall backup --to <drive>:<folder> [--all] [--format folder|tar|tar.gz|tar.zst|tar.bz2|encrypted]
  drive-atlas reinstall backup --rclone <remote>:<path> [--all]  (encrypted, then uploaded)
  drive-atlas reinstall apps [--all] [--system] [--json|--csv|--script]   installed programs, containers, VMs: when installed, size, ✓ whether their settings are saved, commands to install them again
  drive-atlas reinstall restore <backup folder or file> [--only Documents,.ssh] [--to <folder>] [--accept-edited]";

pub fn reinstall_cmd(st: &Store, args: &[String]) -> Result<()> {
    let Some(step) = args.first() else { bail!(REINSTALL_USAGE) };
    let home = drives::home_dir()?;
    match step.as_str() {
        "restore" => return reinstall_restore(&home, &args[1..]),
        "check" | "backup" | "apps" => {}
        s => bail!("unknown step {s:?}\n{REINSTALL_USAGE}"),
    }
    let f = Flags::parse(&args[1..], &["all", "encrypt", "json", "csv", "system", "script"], &["to", "format", "rclone"])?;
    let Some(hd) = home_entry(st, &home) else {
        bail!("your home folder isn't catalogued yet: run  drive-atlas add ~  first (this takes a while once)");
    };
    let u = select(st, &hd, &SelectOptions { all: f.bool("all"), ..Default::default() })?;
    if step == "check" {
        print_check(&u, &hd);
        return Ok(());
    }
    eprintln!("Listing installed programs…");
    let u = appsreport::with_apps(st, u, atlas::apps::list(), "");
    if step == "apps" {
        if f.bool("script") {
            let (before, after) = atlas::apps::scripts(&u.apps);
            if !before.is_empty() {
                println!("# ===== save-before-reinstall.sh =====");
                print!("{before}");
                println!();
            }
            println!("# ===== reinstall-apps.sh =====");
            print!("{after}");
        } else if f.bool("json") {
            println!("{}", serde_json::to_string_pretty(&u.apps)?);
        } else if f.bool("csv") {
            print!("{}", appsreport::apps_csv(&u.apps));
        } else {
            print!("{}", appsreport::apps_text(&u.apps, f.bool("system")));
            if !f.bool("all") {
                println!(
                    "Checkmarks are for the smallest backup (only what no other drive has); add --all for a backup of all your files."
                );
            }
        }
        return Ok(());
    }
    let (to, remote) = (f.str("to", ""), f.str("rclone", ""));
    if to.is_empty() && remote.is_empty() {
        bail!(REINSTALL_USAGE);
    }
    let mut fmt = f.str("format", "folder");
    if f.bool("encrypt") || (!remote.is_empty() && fmt == "folder") {
        fmt = FORMAT_VAULT.into();
    }
    if fmt == "folder" {
        let roots = ops::connected_roots(st)?;
        let t = target_of(st, &roots, &to)?;
        if t.drive_id == hd.id {
            bail!("choose another drive: a backup on the computer's own disk is lost with the reinstall");
        }
        let mut p = progress_line();
        let res = backup_unique(st, &u, &t, Some(&mut p));
        clear_line();
        let res = res?;
        print_errors(&res.errors);
        println!(
            "✔ {} files copied ({}), {} already there, {} failed → {}",
            res.copied,
            format::size(res.bytes),
            res.present,
            res.failed,
            res.folder.display()
        );
        println!("Plain copies: you can open them in any file manager. Read CHECKLIST.txt there before you reinstall.");
        println!("Restore with:  drive-atlas reinstall restore \"{}\"", res.folder.display());
        return Ok(());
    }
    reinstall_archive(st, &u, &hd.id, &to, &remote, &fmt)
}

fn print_errors(errs: &[String]) {
    for (i, e) in errs.iter().enumerate() {
        if i >= 20 {
            println!("  … {} more", errs.len() - i);
            break;
        }
        println!("  ✗ {e}");
    }
}

fn print_check(u: &Unique, hd: &Drive) {
    let what = if u.all { "Your files on this computer" } else { "Only on this computer (no other catalogued drive has them)" };
    println!("{}", color("Before you reinstall", "\x1b[1m"));
    for e in &u.education {
        println!("  • {e}");
    }
    println!("\n{}: {} files, {}", color(what, "\x1b[1m"), u.files, format::size(u.bytes));
    print!("Left out: {} of caches", format::size(u.skipped));
    if !u.all {
        print!(" · {} that other drives already have (add --all to take everything)", format::size(u.elsewhere));
    }
    println!(" · home folder catalog from {}\n", format::ago(u.scanned.0));
    println!("{}", color("How much to back up", "\x1b[1m"));
    print!("{}", appsreport::choices_text(&u.choices));
    println!("  → = suggested. Whole disk = an image (drive-atlas image); main folders = --all; smallest = the default.");
    println!("  See each program and whether its data is saved:  drive-atlas reinstall apps");
    if !u.system.is_empty() {
        let root = u.system.iter().filter(|f| !f.readable).count();
        print!(
            "\n{}: {} files from /etc (software sources, fstab, services, settings you changed) are copied to system-config/",
            color("System settings", "\x1b[1m"),
            u.system.len()
        );
        if root > 0 {
            print!("; {root} only root can read – the backup gets copy-system-settings-with-sudo.sh");
        }
        println!();
    }
    println!();
    for (i, g) in u.groups.iter().enumerate() {
        if i >= 15 {
            println!("  … {} more folders", u.groups.len() - i);
            break;
        }
        println!("  {:<36} {:>6} files  {}", fit(&g.folder, 36), g.files, format::size(g.bytes));
    }
    println!("{} (included in the backup unless marked)", color("\nWhere programs keep your data on this computer", "\x1b[1m"));
    let mut by: BTreeMap<&str, Vec<_>> = BTreeMap::new();
    for l in &u.locations {
        by.entry(l.category.as_str()).or_default().push(l);
    }
    for (id, name) in kb::CATEGORIES {
        let Some(ls) = by.get(id) else { continue };
        println!("  {name}");
        for l in ls {
            let mark = if l.outside { color("copy by hand:", "\x1b[33m") } else { "✔".into() };
            print!("    {mark} {} – {}", l.name, l.paths.join(", "));
            if !l.outside {
                print!(" ({})", format::size(l.bytes));
            }
            if !l.advice.is_empty() {
                print!("\n        {}", color(&l.advice, "\x1b[90m"));
            }
            println!();
        }
    }
    println!("{} – programs not listed above may keep data here too:", color("\nApp data folders", "\x1b[1m"));
    for a in &u.app_data {
        if a.folders.is_empty() {
            continue;
        }
        println!("  ~/{} – {}", a.path, a.note);
        for (i, f) in a.folders.iter().enumerate() {
            if i >= 12 {
                println!("      … {} more", a.folders.len() - i);
                break;
            }
            println!("      {:<34} {}", fit(&f.name, 34), format::size(f.bytes));
        }
    }
    if !u.dot_files.is_empty() {
        let names: Vec<&str> = u.dot_files.iter().map(|d| d.name.as_str()).collect();
        println!("{}: {}", color("\nSettings files (dotfiles)", "\x1b[1m"), names.join(" "));
    }
    for k in &u.key_files {
        println!("  key file: ~/{k}");
    }
    println!("{}", color("\nBack it up", "\x1b[1m"));
    for f in FORMATS {
        println!("  --format {:<8} {}", f.id, f.note);
    }
    println!("  drive-atlas reinstall backup --to <drive>:<folder> [--format …] [--all]   ·   online: --rclone <remote>:<path>");
    println!("  (rescan the home folder first for an up-to-date list: drive-atlas scan {:?})", hd.label);
}

fn reinstall_archive(st: &Store, u: &Unique, home_id: &str, to: &str, remote: &str, fmt: &str) -> Result<()> {
    let dir: PathBuf = if !to.is_empty() {
        let roots = ops::connected_roots(st)?;
        let t = target_of(st, &roots, to)?;
        if t.drive_id == home_id && remote.is_empty() {
            bail!("choose another drive: a backup on the computer's own disk is lost with the reinstall");
        }
        t.root.join(&t.folder)
    } else {
        if atlas::publish::rclone_path().is_none() {
            bail!("rclone is not installed: get it from https://rclone.org/downloads/ and run `rclone config` once");
        }
        if fmt != FORMAT_VAULT {
            println!("{}", color("Not encrypted: whoever can read your online storage can read this backup.", "\x1b[33m"));
        }
        dirs::cache_dir().ok_or_else(|| anyhow!("no cache folder"))?.join("drive-atlas").join("outgoing")
    };
    let pw = if fmt == FORMAT_VAULT { backup_password(true)? } else { String::new() };
    let mut p = progress_line();
    let res = archive::backup_archive(u, &dir, fmt, &pw, Some(&mut p));
    clear_line();
    let res = res?;
    print_errors(&res.errors);
    println!("✔ {} files ({}) into {} · {} failed", res.files, format::size(res.bytes), res.file.display(), res.failed);
    if remote.is_empty() {
        let f = res.file.display();
        println!("Look inside:  drive-atlas backup ls \"{f}\"   ·   restore after reinstalling:  drive-atlas reinstall restore \"{f}\"");
        return Ok(());
    }
    println!("Uploading with rclone to {remote} …");
    if let Err(e) = atlas::publish::rclone(&res.file, remote) {
        bail!("upload failed (the backup file is still at {}): {e}", res.file.display());
    }
    if to.is_empty() {
        let _ = std::fs::remove_file(&res.file);
    }
    let base = res.file.file_name().unwrap_or_default().to_string_lossy();
    println!("✔ Uploaded. After reinstalling, download it (rclone copy {remote}/{base} .) and run: drive-atlas reinstall restore <file>");
    Ok(())
}

fn need_password(e: &anyhow::Error) -> bool {
    e.to_string() == NEED_PASSWORD
}

fn reinstall_restore(home: &Path, args: &[String]) -> Result<()> {
    let f = Flags::parse(args, &["accept-edited"], &["only", "to"])?;
    if f.pos.len() != 1 {
        bail!(REINSTALL_USAGE);
    }
    let src = drives::expand_path(&f.pos[0])?;
    let only: Vec<String> = f.str("only", "").split(',').filter(|s| !s.is_empty()).map(String::from).collect();
    let to = match f.str("to", "") {
        t if t.is_empty() => None,
        t => Some(drives::expand_path(&t)?),
    };
    let accept = f.bool("accept-edited");
    let run = |password: String| {
        let mut p = progress_line();
        let opt = RestoreOptions { password, only: only.clone(), accept_edited: accept, to: to.clone(), progress: Some(&mut p) };
        archive::restore_any(&src, home, opt)
    };
    let mut res = run(std::env::var("DRIVE_ATLAS_BACKUP_PASSWORD").unwrap_or_default());
    if res.as_ref().err().is_some_and(need_password) {
        let pw = backup_password(false)?;
        res = run(pw);
    }
    clear_line();
    let res = res?;
    print_errors(&res.errors);
    println!(
        "✔ {} restored, {} already there, {} left alone (a different file was there), {} failed",
        res.restored, res.present, res.kept, res.failed
    );
    if res.edited > 0 && !accept {
        println!(
            "  {} copies were changed in the backup since it was made. If you edited them on purpose, run again with --accept-edited.",
            res.edited
        );
    }
    Ok(())
}

// ---------- backup ls / show ----------

pub fn backup_cmd(args: &[String]) -> Result<()> {
    if args.len() < 2 || (args[0] != "ls" && args[0] != "show") {
        bail!("usage: drive-atlas backup ls <backup> [folder] · drive-atlas backup show <backup>   (backups made by drive-atlas reinstall backup)");
    }
    let src = drives::expand_path(&args[1])?;
    let mut info = archive::inspect(&src, &std::env::var("DRIVE_ATLAS_BACKUP_PASSWORD").unwrap_or_default());
    if info.as_ref().err().is_some_and(need_password) {
        info = archive::inspect(&src, &backup_password(false)?);
    }
    let info = info?;
    let files = info.files.clone().unwrap_or_default();
    let made = info.made.0.map(|t| t.format("%Y-%m-%d %H:%M").to_string()).unwrap_or_else(|| "0001-01-01 00:00".into());
    println!(
        "{}  ·  {} backup of {} ({}) made {made}  ·  {} files, {}\n",
        color(&src.file_name().unwrap_or_default().to_string_lossy(), "\x1b[1m"),
        info.format,
        info.host,
        info.old_home,
        files.len(),
        format::size(info.bytes)
    );
    if args[0] == "show" {
        println!("{}", info.checklist);
        return Ok(());
    }
    let dir = args.get(2).map(|d| d.trim_matches('/').to_string()).unwrap_or_default();
    #[derive(Default)]
    struct Agg {
        files: usize,
        bytes: i64,
        mtime: i64,
        edit: bool,
        dir: bool,
    }
    let mut items: HashMap<String, Agg> = HashMap::new();
    for f in &files {
        let rel = if dir.is_empty() {
            f.path.as_str()
        } else {
            match f.path.strip_prefix(&format!("{dir}/")) {
                Some(r) => r,
                None => continue,
            }
        };
        let (name, rest) = rel.split_once('/').unwrap_or((rel, ""));
        let a = items.entry(name.to_string()).or_default();
        a.dir |= !rest.is_empty();
        a.files += 1;
        a.bytes += f.size;
        a.edit |= f.edited;
        a.mtime = a.mtime.max(f.mod_time);
    }
    let mut names: Vec<&String> = items.keys().collect();
    names.sort_by(|a, b| items[*b].dir.cmp(&items[*a].dir).then(a.to_lowercase().cmp(&b.to_lowercase())));
    for n in &names {
        let a = &items[*n];
        let label = if a.dir { format!("{}  ({} files)", color(&format!("{n}/"), "\x1b[36m"), a.files) } else { n.to_string() };
        let edited = if a.edit { color("  changed since the backup", "\x1b[33m") } else { String::new() };
        println!("  {:>10}  {}  {label}{edited}", format::size(a.bytes), atlas::organize::format_date(a.mtime, "YYYY-MM-DD"));
    }
    if names.is_empty() {
        println!("  (nothing here)");
    }
    let part = if dir.is_empty() { "<name>".to_string() } else { format!("{dir}/<name>") };
    println!(
        "\nRestore a part:  drive-atlas reinstall restore \"{}\" --only {part:?}   (into your home folder; files already there are left alone)",
        src.display()
    );
    Ok(())
}

// ---------- disk images ----------

const IMAGE_USAGE: &str = "usage:
  drive-atlas image mount <file.img|.dd>  open a disk image read-only; its partitions appear as drives
  drive-atlas image unmount <device>  close it again (device as printed by mount)
  drive-atlas image unpack <file.img.gz|.bz2|.zst> [--to <folder>]
  drive-atlas image homes <mounted volume>  user folders found on an old disk or image
  drive-atlas image import <old home folder> [--only Documents,.ssh] [--dry-run]
                                          copy what's missing into your home folder (never overwrites)";

pub fn image_cmd(args: &[String]) -> Result<()> {
    if args.len() < 2 {
        bail!(IMAGE_USAGE);
    }
    match args[0].as_str() {
        "mount" => {
            let m = image::mount_image(Path::new(&args[1]))?;
            println!("✔ {} opened read-only as {}", m.image.file_name().unwrap_or_default().to_string_lossy(), m.device);
            for v in &m.volumes {
                println!("  partition mounted at {v}");
                for h in image::find_homes(Path::new(v)) {
                    println!(
                        "    user folder: {} ({})  →  drive-atlas image import {:?} --dry-run",
                        h.user,
                        h.os,
                        h.path.display().to_string()
                    );
                }
            }
            println!(
                "Browse or catalogue it like any drive (drive-atlas drives, drive-atlas add <mount>). Close it with:  drive-atlas image unmount {}",
                m.device
            );
        }
        "unmount" | "umount" => {
            image::unmount_image(&image::Mounted { device: args[1].clone(), image: args[1].clone().into(), volumes: vec![] })?;
            println!("✔ closed");
        }
        "unpack" => {
            let f = Flags::parse(&args[1..], &[], &["to"]).map_err(|_| anyhow!(IMAGE_USAGE))?;
            if f.pos.len() != 1 {
                bail!(IMAGE_USAGE);
            }
            let src = PathBuf::from(&f.pos[0]);
            let dir = match f.str("to", "") {
                t if t.is_empty() => src.parent().map(Path::to_path_buf).unwrap_or_else(|| ".".into()),
                t => t.into(),
            };
            let out = image::unpack(&src, &dir)?;
            println!("✔ unpacked to {} – open it with: drive-atlas image mount \"{}\"", out.display(), out.display());
        }
        "homes" => {
            let hs = image::find_homes(Path::new(&args[1]));
            if hs.is_empty() {
                println!("No user folders found there (expected Users/<name> or home/<name>).");
            }
            for h in hs {
                println!("  {} ({}): {}", h.user, h.os, h.path.display());
            }
        }
        "import" => {
            let f = Flags::parse(&args[1..], &["dry-run"], &["only", "to"]).map_err(|_| anyhow!(IMAGE_USAGE))?;
            if f.pos.len() != 1 {
                bail!(IMAGE_USAGE);
            }
            let dst = match f.str("to", "") {
                t if t.is_empty() => drives::home_dir()?,
                t => drives::expand_path(&t)?,
            };
            let only: Vec<String> = f.str("only", "").split(',').filter(|s| !s.is_empty()).map(String::from).collect();
            let dry = f.bool("dry-run");
            let mut p = progress_line();
            let res = image::import_home(Path::new(&f.pos[0]), &dst, &only, dry, Some(&mut p));
            clear_line();
            let res = res?;
            print_errors(&res.errors);
            let verb = if dry { "would be copied" } else { "copied" };
            println!(
                "✔ {} files {verb} ({}), {} already there, {} left alone (a different file was there), {} of caches left out, {} failed",
                res.copied,
                format::size(res.bytes),
                res.present,
                res.kept,
                format::size(res.skipped),
                res.failed
            );
            println!("Programs keep data in the same places on the same system (AppData, Library, .config), so their settings land where they belong.");
        }
        _ => bail!(IMAGE_USAGE),
    }
    Ok(())
}
