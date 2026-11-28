//! Finding the knowledge-base places in a catalogued home folder.

use std::collections::{BTreeMap, HashSet};

use serde::{Deserialize, Serialize};

use super::kb::LOCATIONS;
use super::reinstall::cache_name;

pub fn this_os() -> &'static str {
    if cfg!(windows) {
        "windows"
    } else if cfg!(target_os = "macos") {
        "darwin"
    } else {
        "linux"
    }
}

fn os_or(goos: &str) -> &str {
    if goos.is_empty() {
        this_os()
    } else {
        goos
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct FoundLocation {
    pub category: String,
    pub name: String,
    /// Matched paths, relative to home (or absolute outside it).
    pub paths: Vec<String>,
    pub files: usize,
    pub bytes: i64,
    /// Outside the home folder: copy by hand.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub outside: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub advice: String,
}

pub(crate) fn outside(p: &str) -> bool {
    p.starts_with('/') || (p.len() > 2 && p.as_bytes()[1] == b':')
}

/// Go's path.Match for one name: * and ? (no / inside a part).
pub fn name_match(pattern: &str, name: &str) -> bool {
    let (p, n): (Vec<char>, Vec<char>) = (pattern.chars().collect(), name.chars().collect());
    fn rec(p: &[char], n: &[char]) -> bool {
        match p.first() {
            None => n.is_empty(),
            Some('*') => (0..=n.len()).any(|i| rec(&p[1..], &n[i..])),
            Some('?') => !n.is_empty() && rec(&p[1..], &n[1..]),
            Some(c) => n.first() == Some(c) && rec(&p[1..], &n[1..]),
        }
    }
    rec(&p, &n)
}

/// The part of `rel` a pattern ("AppData/Roaming/Adobe/Adobe Photoshop *") matches.
pub(crate) fn path_match(pattern: &str, rel: &str) -> Option<String> {
    let pp: Vec<&str> = pattern.split('/').collect();
    let rp: Vec<&str> = rel.split('/').collect();
    if rp.len() < pp.len() || !pp.iter().zip(&rp).all(|(p, r)| name_match(p, r)) {
        return None;
    }
    Some(rp[..pp.len()].join("/"))
}

pub fn find_locations(files: &[String], sizes: &[i64], goos: &str) -> Vec<FoundLocation> {
    let goos = os_or(goos);
    let mut out = Vec::new();
    for l in LOCATIONS.iter().filter(|l| l.os.is_empty() || l.os == goos) {
        let mut f = FoundLocation { category: l.category.into(), name: l.name.into(), advice: l.advice.into(), ..Default::default() };
        let mut seen = HashSet::new();
        for p in l.paths {
            if outside(p) {
                if (goos == "windows") != p.starts_with('/') {
                    f.paths.push(p.to_string());
                    f.outside = true;
                }
                continue;
            }
            for (rel, size) in files.iter().zip(sizes) {
                if cache_name(rel) {
                    continue; // caches aren't saved, so they don't count
                }
                if let Some(m) = path_match(p, rel) {
                    if seen.insert(m.clone()) {
                        f.paths.push(m);
                    }
                    f.files += 1;
                    f.bytes += size;
                }
            }
        }
        if f.files > 0 {
            f.paths.sort();
            out.push(f);
        }
    }
    out
}

pub fn in_location(rel: &str, goos: &str) -> bool {
    let goos = os_or(goos);
    LOCATIONS
        .iter()
        .filter(|l| l.os.is_empty() || l.os == goos)
        .any(|l| l.paths.iter().any(|p| !outside(p) && path_match(p, rel).is_some()))
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct AppDataArea {
    pub path: String,
    pub folders: Vec<AppData>,
    pub note: String,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct AppData {
    pub name: String,
    pub files: usize,
    pub bytes: i64,
}

pub(crate) fn app_data_areas(goos: &str) -> Vec<AppDataArea> {
    let a = |p: &str, n: &str| AppDataArea { path: p.into(), folders: Vec::new(), note: n.into() };
    match goos {
        "windows" => vec![
            a("AppData/Roaming", "settings and data that programs expect to keep – usually worth saving"),
            a("AppData/Local", "mostly caches; some programs keep real data here (browsers, Outlook, Sticky Notes)"),
            a("AppData/LocalLow", "game saves and browser plug-ins"),
        ],
        "darwin" => vec![
            a("Library/Application Support", "the data of most Mac apps"),
            a("Library/Containers", "data of App Store apps (sandboxed)"),
            a("Library/Preferences", "settings (.plist files)"),
        ],
        _ => vec![
            a(".config", "program settings"),
            a(".local/share", "program data (mail, notes, games, keyrings)"),
            a(".var/app", "Flatpak apps' data"),
            a("snap", "Snap apps' data"),
        ],
    }
}

pub fn app_data_overview(files: &[String], sizes: &[i64], goos: &str) -> Vec<AppDataArea> {
    let mut areas = app_data_areas(os_or(goos));
    for a in &mut areas {
        let pre = format!("{}/", a.path);
        let mut per: BTreeMap<&str, AppData> = BTreeMap::new();
        for (rel, size) in files.iter().zip(sizes) {
            let Some(rest) = rel.strip_prefix(&pre) else { continue };
            let name = rest.split('/').next().unwrap_or(rest);
            let d = per.entry(name).or_insert_with(|| AppData { name: name.into(), ..Default::default() });
            d.files += 1;
            d.bytes += size;
        }
        a.folders = per.into_values().collect();
        a.folders.sort_by_key(|y| std::cmp::Reverse(y.bytes));
    }
    areas
}

pub fn dot_files(files: &[String], sizes: &[i64]) -> Vec<AppData> {
    let mut per: BTreeMap<&str, AppData> = BTreeMap::new();
    for (rel, size) in files.iter().zip(sizes) {
        let top = rel.split('/').next().unwrap_or(rel);
        if !top.starts_with('.') || top == ".cache" || top == ".Trash" || (top == ".local" && rel.starts_with(".local/share/Trash")) {
            continue;
        }
        let d = per.entry(top).or_insert_with(|| AppData { name: top.into(), ..Default::default() });
        d.files += 1;
        d.bytes += size;
    }
    per.into_values().collect()
}

pub fn education(goos: &str) -> Vec<String> {
    let sys = match os_or(goos) {
        "windows" => "C:/Windows, C:/Program Files, C:/Program Files (x86) and C:/ProgramData",
        "darwin" => "/System, /Library, /Applications and /usr",
        _ => "/usr, /bin, /lib, /boot, /etc and /var",
    };
    [
        "Most people keep their files in Documents, Pictures, Desktop and Downloads – but programs also keep data in hidden places (listed below). Look through them: they are easy to forget.".to_string(),
        "Browsers: if you don't use sync (Chrome/Edge/Brave sign-in, Firefox account), copy the whole browser profile – bookmarks, saved passwords, extensions and open tabs are in it. Close the browser first.".into(),
        format!("System folders ({sys}) don't need saving: programs are installed again, and copying them file by file doesn't make them work on a new system."),
        "To keep the whole system exactly as it is, make a disk image instead of copying files: Clonezilla (most options) or Rescuezilla (same engine, simpler window). Clonezilla can restore onto a smaller disk if the used space fits: shrink the partition first with GParted (on the same live USB), then restore in expert mode with -icds and -k1.".into(),
        "Programs with their own database (Lightroom, Capture One, DaVinci Resolve, Outlook .pst, Thunderbird) must be closed while you back them up, or the copy may be damaged.".into(),
        "Licences: deactivate paid programs (Adobe, Office, DxO, plug-ins) before reinstalling, or the new install may count as an extra computer.".into(),
    ]
    .to_vec()
}
