//! Installed programs matched with their data folders in the home folder,
//! with checkmarks for what the backup saves; the backup size choices.

use std::collections::{BTreeMap, HashSet};
use std::path::Path;

use serde::{Deserialize, Serialize};

use super::kb::LOCATION_APPS;
use super::places::{app_data_areas, find_locations, outside, this_os};
use super::reinstall::{cache_name, Unique};
use crate::apps::{App, Data};
use crate::catalog::{Drive, Store};
use crate::format;

pub(crate) fn norm(s: &str) -> String {
    s.to_lowercase().chars().filter(|c| c.is_ascii_lowercase() || c.is_ascii_digit()).collect()
}

fn app_keys(a: &App) -> Vec<String> {
    let mut keys = Vec::new();
    let mut add = |s: &str| {
        let k = norm(s);
        if k.len() >= 3 {
            keys.push(k);
        }
    };
    let mut name = a.name.clone();
    for cut in [" (", " - ", " version ", " v", " x64", " x86"] {
        if let Some(i) = name.to_lowercase().find(cut).filter(|i| *i > 0) {
            name.truncate(i);
        }
    }
    add(name.trim_end_matches(|c: char| c.is_ascii_digit() || c == '.' || c == ' '));
    if !a.id.is_empty() {
        add(&a.id);
        let parts: Vec<&str> = a.id.split(['.', '_', '-']).filter(|p| !p.is_empty()).collect();
        if parts.len() > 1 {
            add(parts[parts.len() - 1]);
        }
    }
    keys
}

const SHARED_FOLDERS: &[&str] = &[
    "microsoft",
    "google",
    "adobe",
    "apple",
    "mozilla",
    "packages",
    "programs",
    "temp",
    "local",
    "share",
    "applications",
    "autostart",
    "fontconfig",
    "dconf",
    "systemd",
    "pulse",
    "gtk30",
    "gtk40",
    "icons",
    "recentlyused",
    "trash",
    "keyrings",
    "nvidia",
    "intel",
    "jetbrains",
    "blackmagicdesign",
    "crashpad",
    "crashreporter",
    "cache",
    "caches",
    "logs",
    "preferences",
    "containers",
];

fn shared(s: &str) -> bool {
    SHARED_FOLDERS.contains(&s)
}

#[derive(Clone, Copy, Default)]
struct Agg {
    files: usize,
    saved: usize,
    bytes: i64,
}

fn dir_of(p: &str) -> &str {
    match p.rfind('/') {
        Some(i) => &p[..i],
        None => ".",
    }
}

fn base_of(p: &str) -> &str {
    p.rsplit('/').next().unwrap_or(p)
}

fn candidate_folders(dirs: &BTreeMap<String, Agg>, goos: &str) -> Vec<String> {
    let mut areas = vec!["Documents".to_string()];
    areas.extend(app_data_areas(goos).into_iter().map(|a| a.path));
    if goos == "darwin" {
        areas.push("Library/Group Containers".into());
    }
    let mut out = Vec::new();
    for d in dirs.keys() {
        let parent = dir_of(d);
        for a in &areas {
            if parent == a || (dir_of(parent) == a && shared(&norm(base_of(parent)))) {
                out.push(d.clone()); // e.g. AppData/Roaming/Adobe/Lightroom, Documents/Adobe/Premiere Pro
            }
        }
        if goos != "windows" && parent == "." && d.starts_with('.') && ![".cache", ".local", ".config", ".var"].contains(&d.as_str()) {
            out.push(d.clone());
        }
    }
    out.sort();
    out
}

fn folder_matches(folder: &str, keys: &[String]) -> bool {
    let f = norm(base_of(folder.trim_end_matches(".plist")));
    if f.len() < 3 || shared(&f) {
        return false;
    }
    let parent = norm(base_of(dir_of(folder)));
    let with_parent = if shared(&parent) { format!("{parent}{f}") } else { String::new() };
    keys.iter().any(|k| {
        if f == *k || with_parent == *k || (!with_parent.is_empty() && k.len() >= 5 && with_parent.starts_with(k.as_str())) {
            return true;
        }
        let (short, long) = if f.len() > k.len() { (k.as_str(), f.as_str()) } else { (f.as_str(), k.as_str()) };
        short.len() >= 5 && long.starts_with(short)
    })
}

fn word_matches(a: &App, key_text: &str, w: &str) -> bool {
    if w.is_empty() {
        return false;
    }
    if w.len() >= 6 {
        return key_text.contains(w);
    }
    norm(&a.name).starts_with(w) || norm(&a.source) == w || norm(&a.id).starts_with(w)
}

/// Fills in each program's data folders and whether the backup has them.
pub fn with_apps(store: &Store, mut u: Unique, list: Vec<App>, goos: &str) -> Unique {
    let goos = if goos.is_empty() { this_os() } else { goos };
    let es = store.entries(&u.drive_id).unwrap_or_default();
    let saved: HashSet<&String> = u.paths.iter().chain(&u.covered).collect();
    let mut dirs: BTreeMap<String, Agg> = BTreeMap::new();
    let (mut files, mut sizes) = (Vec::new(), Vec::new());
    for e in es.iter() {
        if e.is_dir {
            dirs.entry(e.path.clone()).or_default();
            continue;
        }
        files.push(e.path.clone());
        sizes.push(e.size);
        if cache_name(&e.path) {
            continue;
        }
        let s = saved.contains(&e.path) as usize;
        let mut p = e.path.as_str();
        while !p.is_empty() && p != "." && p != "/" {
            let g = dirs.entry(p.to_string()).or_default();
            g.files += 1;
            g.bytes += e.size;
            g.saved += s;
            p = if p.contains('/') { dir_of(p) } else { "" };
        }
    }
    let found = find_locations(&files, &sizes, goos);
    let cands = candidate_folders(&dirs, goos);
    let home = u.folder.replace('\\', "/").trim_end_matches('/').to_string();
    let mut out = Vec::with_capacity(list.len());
    for mut a in list {
        let key_text = norm(&format!("{} {} {}", a.name, a.id, a.source));
        let mut seen: Vec<String> = Vec::new();
        let mut add = |a: &mut App, p: &str, known: &str, advice: &str, outside: bool| {
            if seen.iter().any(|q| q == p || p.starts_with(&format!("{q}/"))) {
                return;
            }
            seen.push(p.into());
            let mut d = Data { path: p.into(), known: known.into(), advice: advice.into(), outside, ..Default::default() };
            if !outside {
                let g = dirs.get(p).copied().unwrap_or_default();
                (d.files, d.bytes, d.saved) = (g.files, g.bytes, g.saved);
            }
            a.data.push(d);
        };
        if !matches!(a.kind.as_str(), "container" | "volume" | "image") {
            for l in &found {
                let words = LOCATION_APPS.iter().find(|(n, _)| *n == l.name).map(|(_, w)| *w).unwrap_or(&[]);
                if words.iter().any(|w| word_matches(&a, &key_text, &norm(w))) {
                    for p in &l.paths {
                        add(&mut a, p, &l.name, &l.advice, outside(p));
                    }
                }
            }
        }
        let keys = app_keys(&a);
        for c in &cands {
            if folder_matches(c, &keys) && dirs.get(c).is_some_and(|g| g.files > 0) {
                add(&mut a, c, "", "", false);
            }
        }
        if matches!(a.kind.as_str(), "volume" | "vm" | "cluster") && !a.location.is_empty() {
            let loc = a.location.replace('\\', "/");
            match loc.strip_prefix(&format!("{home}/")).filter(|_| !home.is_empty()) {
                Some(rel) => {
                    if dirs.get(rel).is_some_and(|g| g.files > 0) {
                        add(&mut a, rel, "", "", false);
                    }
                }
                None => {
                    let note = a.note.clone();
                    add(&mut a, &loc, "", &note, true);
                }
            }
        }
        let extra: Vec<String> = match a.source.as_str() {
            "flatpak" => vec![format!(".var/app/{}", a.id)],
            "snap" => vec![format!("snap/{}", a.id)],
            "mac app" if !a.id.is_empty() => vec![
                format!("Library/Containers/{}", a.id),
                format!("Library/Preferences/{}.plist", a.id),
                format!("Library/Application Support/{}", a.id),
            ],
            "store" if !a.id.is_empty() => vec![format!("AppData/Local/Packages/{}", a.id)],
            _ => vec![],
        };
        for p in extra {
            if dirs.get(&p).is_some_and(|g| g.files > 0) {
                add(&mut a, &p, "", "", false);
            }
        }
        a.data.sort_by(|x, y| x.path.cmp(&y.path));
        let mut kept: Vec<Data> = Vec::new();
        for d in std::mem::take(&mut a.data) {
            if let Some(last) = kept.last_mut().filter(|l| !d.outside && d.path.starts_with(&format!("{}/", l.path))) {
                if last.advice.is_empty() {
                    (last.advice, last.known) = (d.advice, d.known);
                }
                continue;
            }
            kept.push(d);
        }
        a.data = kept;
        a.status = status(&a.data).into();
        out.push(a);
    }
    u.apps = out;
    u
}

fn status(ds: &[Data]) -> &'static str {
    if ds.is_empty() {
        return "no data";
    }
    let files: usize = ds.iter().map(|d| d.files).sum();
    let saved: usize = ds.iter().map(|d| d.saved).sum();
    if ds.iter().all(|d| d.outside) {
        "copy by hand"
    } else if files == 0 {
        "no data"
    } else if saved >= files {
        "saved"
    } else if saved == 0 {
        "not saved"
    } else {
        "partly"
    }
}

pub fn mark(status: &str) -> &'static str {
    match status {
        "saved" => "✓",
        "partly" => "◐",
        "not saved" => "✗",
        "copy by hand" => "!",
        _ => "–",
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Choice {
    pub id: String,
    pub name: String,
    pub bytes: i64,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub files: usize,
    pub note: String,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub recommended: bool,
}

fn is_zero(n: &usize) -> bool {
    *n == 0
}

/// The four backup sizes: whole disk, whole home, main folders, only what no other drive has.
pub(crate) fn choices(u: &Unique, home: &Drive) -> Vec<Choice> {
    let mut cs = Vec::new();
    let vol = crate::drives::folder_volume(&home.folder);
    if vol.capacity > 0 && vol.capacity >= vol.free {
        cs.push(Choice {
            id: "disk".into(),
            name: "Whole disk (image)".into(),
            bytes: (vol.capacity - vol.free) as i64,
            note: format!("everything on {}, the system and programs too – only useful to go back to exactly this state; programs are better installed fresh", vol.display()),
            ..Default::default()
        });
    }
    cs.push(Choice {
        id: "home".into(),
        name: "Whole home folder".into(),
        bytes: u.home,
        files: u.home_n,
        note: "all your files including caches and temporary files, which rebuild themselves".into(),
        ..Default::default()
    });
    cs.push(Choice {
        id: "main".into(),
        name: "Main folders + app data (all your files, no caches)".into(),
        bytes: u.all_bytes,
        files: u.all_n,
        note: "Documents, Pictures, Desktop… and the settings and data of your programs. Safe if other drives might be lost".into(),
        ..Default::default()
    });
    cs.push(Choice {
        id: "unique".into(),
        name: "Only what no other drive has".into(),
        bytes: u.all_bytes - u.elsewhere,
        files: u.all_n.saturating_sub(u.covered.len()),
        note: "the same, minus files already safe on your other catalogued drives – the smallest backup".into(),
        ..Default::default()
    });
    let rec = if u.elsewhere > 0 && u.all_bytes > 0 && u.elsewhere as f64 / u.all_bytes as f64 > 0.05 { "unique" } else { "main" };
    for c in &mut cs {
        c.recommended = c.id == rec;
    }
    cs
}

pub fn choices_text(cs: &[Choice]) -> String {
    let main = cs.iter().find(|c| c.id == "main").map(|c| c.bytes).unwrap_or(0);
    let mut b = String::new();
    for c in cs {
        let m = if c.recommended { "→ " } else { "  " };
        let mut diff = String::new();
        if main > 0 && c.id != "main" {
            let d = c.bytes - main;
            if d > 0 {
                diff = format!(" ({} more than main folders)", format::size(d));
            } else if d < 0 {
                diff = format!(" ({} less than main folders)", format::size(-d));
            }
        }
        b += &format!("{m}{:<52} {:>10}{diff}\n     {}\n", c.name, format::size(c.bytes), c.note);
    }
    b
}

/// "user", "env" (containers, VMs, clusters) or "system".
pub fn group(a: &App) -> &'static str {
    if a.system {
        "system"
    } else if matches!(a.kind.as_str(), "container" | "volume" | "vm" | "cluster") {
        "env"
    } else {
        "user"
    }
}

pub fn group_title(g: &str) -> &'static str {
    match g {
        "user" => "Programs you installed",
        "env" => "Containers, volumes, virtual machines and clusters",
        _ => "System programs, libraries and runtimes",
    }
}

fn data_found(a: &App) -> bool {
    a.data.iter().any(|d| d.files > 0 || d.outside)
}

fn day(a: &App) -> String {
    a.installed.0.map(|t| t.with_timezone(&chrono::Local).format("%Y-%m-%d").to_string()).unwrap_or_default()
}

pub fn apps_text(apps: &[App], with_system: bool) -> String {
    let mut b = format!("Installed programs – made by Drive Atlas on {}\n", chrono::Local::now().format("%Y-%m-%d %H:%M"));
    b += "Saved: ✓ data saved  ◐ partly  ✗ not saved  ! copy by hand (outside the home folder)  – no data found\n";
    b += "Cfg: ✓ its settings/data folders were found    Again: ✓ a command to install it again is in reinstall-apps.sh\n";
    for g in ["user", "env", "system"] {
        let n = apps.iter().filter(|a| group(a) == g).count();
        if n == 0 {
            continue;
        }
        b += &format!("\n{} ({n})\n", group_title(g));
        if g == "system" && !with_system {
            b += "  (not listed – add --system; they come with the new system or with the programs above)\n";
            continue;
        }
        b +=
            &format!("Saved Cfg Again  {:<38} {:<18} {:<11} {:>9}  {:<10} {}\n", "Program", "Version", "Installed", "Size", "From", "Data");
        for a in apps.iter().filter(|a| group(a) == g) {
            let mut when = day(a);
            if !when.is_empty() && a.date_kind == "updated" {
                when.push('*');
            }
            let size = if a.size > 0 { format::size(a.size) } else { String::new() };
            let data: i64 = a.data.iter().map(|d| d.bytes).sum();
            let mut data_text = String::new();
            if let Some(first) = a.data.first() {
                data_text = format!("{} in {}", format::size(data), first.path);
                if a.data.len() > 1 {
                    data_text += &format!(" +{} more", a.data.len() - 1);
                }
            }
            let cfg = if data_found(a) { "✓" } else { "–" };
            let again = if a.reinstall.is_empty() { "–" } else { "✓" };
            b += &format!(
                "  {}    {cfg}    {again}   {:<38} {:<18} {:<11} {:>9}  {:<10} {data_text}\n",
                mark(&a.status),
                fit(&a.name, 38),
                fit(&a.version, 18),
                when,
                size,
                fit(&a.source, 10)
            );
            for d in a.data.iter().filter(|d| d.outside) {
                b += &format!("                 ! {} – outside the home folder, copy it by hand\n", d.path);
            }
        }
    }
    b + "\n* date of the last update; the first install date isn't recorded for this program.\n"
}

/// Shortens to n characters with "…", like the Go version's format.Fit.
pub(crate) fn fit(s: &str, n: usize) -> String {
    if s.chars().count() <= n {
        return s.to_string();
    }
    s.chars().take(n.saturating_sub(1)).collect::<String>() + "…"
}

pub fn apps_csv(apps: &[App]) -> String {
    let mut w = csv::Writer::from_writer(Vec::new());
    let _ = w.write_record([
        "Group",
        "Saved",
        "Status",
        "Settings found",
        "Program",
        "Version",
        "Installed",
        "Date is",
        "Size (MB)",
        "Source",
        "Kind",
        "Publisher",
        "Install again with",
        "Data folder",
        "Data files",
        "Data saved",
        "Data (MB)",
        "Note",
    ]);
    let mb = |n: i64| if n == 0 { String::new() } else { format!("{:.1}", n as f64 / 1048576.0) };
    for a in apps {
        let base = vec![
            group_title(group(a)).to_string(),
            mark(&a.status).into(),
            a.status.clone(),
            if data_found(a) { "yes" } else { "no" }.into(),
            a.name.clone(),
            a.version.clone(),
            day(a),
            a.date_kind.clone(),
            mb(a.size),
            a.source.clone(),
            a.kind.clone(),
            a.publisher.clone(),
            a.reinstall.clone(),
        ];
        if a.data.is_empty() {
            let mut r = base.clone();
            r.extend(["".into(), "".into(), "".into(), "".into(), a.note.clone()]);
            let _ = w.write_record(&r);
            continue;
        }
        for d in &a.data {
            let mut note = d.advice.clone();
            if d.outside {
                note = format!("outside the home folder – copy by hand. {note}");
            }
            if note.is_empty() {
                note = a.note.clone();
            }
            let mut r = base.clone();
            r.extend([d.path.clone(), d.files.to_string(), d.saved.to_string(), mb(d.bytes), note.trim().to_string()]);
            let _ = w.write_record(&r);
        }
    }
    String::from_utf8(w.into_inner().unwrap_or_default()).unwrap_or_default()
}

pub(crate) fn write_app_files(dir: &Path, u: &Unique) {
    if u.apps.is_empty() {
        return;
    }
    let _ = std::fs::write(dir.join("INSTALLED-APPS.txt"), apps_text(&u.apps, true));
    let _ = std::fs::write(dir.join("installed-apps.csv"), apps_csv(&u.apps));
    if let Ok(b) = serde_json::to_vec_pretty(&u.apps) {
        let _ = std::fs::write(dir.join("installed-apps.json"), b);
    }
}
