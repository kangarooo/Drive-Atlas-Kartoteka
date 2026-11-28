//! Which photo folders exist on one drive only, and drives that need care
//! (full, failing, long unplugged).

use std::collections::{BTreeSet, HashMap, HashSet};
use std::time::Duration;

use anyhow::Result;
use serde::Serialize;

use crate::catalog::{Drive, Entry, Store};
use crate::gotime::GoTime;
use crate::media::{self, Kind};

/// A folder of photos or videos and where else its files are.
#[derive(Clone, Debug, Serialize)]
pub struct Shoot {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub folder: String,
    pub files: usize,
    pub bytes: i64,
    /// Files found on no other drive.
    pub single: usize,
    /// "only here", "partly", "backed up".
    #[serde(rename = "onlyOn")]
    pub only_on: String,
    /// Labels of drives holding copies.
    pub others: Option<Vec<String>>,
    /// A copy is on a drive marked as backup.
    pub backup: bool,
    pub newest: i64,
}

#[derive(Default)]
pub struct StatusOptions {
    /// Folders with fewer photos/videos are skipped (default 5).
    pub min_files: usize,
    pub drive_id: String,
    /// Also folders that are backed up.
    pub all: bool,
}

fn media_file(e: &Entry) -> bool {
    matches!(media::kind_of(&e.ext()), Kind::Image | Kind::Raw | Kind::Video)
}

fn keys(e: &Entry) -> [String; 2] {
    let by_name = format!("n:{}:{}", e.name().to_lowercase(), e.size);
    let k = if e.hash.is_empty() { by_name.clone() } else { format!("h:{}", e.hash) };
    [k, by_name]
}

pub fn backup_status(store: &Store, opt: &StatusOptions) -> Result<Vec<Shoot>> {
    let min = if opt.min_files == 0 { 5 } else { opt.min_files };
    let ds = store.drives();
    let mut where_: HashMap<String, HashSet<String>> = HashMap::new();
    let mut lists = HashMap::new();
    for d in &ds {
        let es = store.entries(&d.id)?;
        for e in es.iter().filter(|e| !e.is_dir && media_file(e) && e.size > 0) {
            for k in keys(e) {
                where_.entry(k).or_default().insert(d.id.clone());
            }
        }
        lists.insert(d.id.clone(), es);
    }
    let by_id: HashMap<&str, &Drive> = ds.iter().map(|d| (d.id.as_str(), d)).collect();
    let mut out = Vec::new();
    for d in ds.iter().filter(|d| opt.drive_id.is_empty() || d.id == opt.drive_id) {
        let mut by_dir: HashMap<&str, (Shoot, BTreeSet<String>)> = HashMap::new();
        for e in lists[&d.id].iter().filter(|e| !e.is_dir && media_file(e) && e.size > 0) {
            let (s, others) = by_dir.entry(e.dir()).or_insert_with(|| {
                (
                    Shoot {
                        drive_id: d.id.clone(),
                        label: d.label.clone(),
                        folder: e.dir().into(),
                        files: 0,
                        bytes: 0,
                        single: 0,
                        only_on: String::new(),
                        others: None,
                        backup: false,
                        newest: 0,
                    },
                    BTreeSet::new(),
                )
            });
            s.files += 1;
            s.bytes += e.size;
            s.newest = s.newest.max(e.mod_time);
            let mut copies = false;
            for k in keys(e) {
                for id in where_.get(&k).into_iter().flatten().filter(|id| **id != d.id) {
                    copies = true;
                    others.insert(id.clone());
                }
            }
            if !copies {
                s.single += 1;
            }
        }
        for (_, (mut s, others)) in by_dir {
            if s.files < min {
                continue;
            }
            let mut labels: Vec<String> = others.iter().filter_map(|id| by_id.get(id.as_str())).map(|o| o.label.clone()).collect();
            labels.sort();
            s.backup = others.iter().any(|id| by_id.get(id.as_str()).is_some_and(|o| o.role == "backup"));
            if !labels.is_empty() {
                s.others = Some(labels);
            }
            s.only_on = if s.single == s.files {
                "only here"
            } else if s.single > 0 {
                "partly"
            } else {
                "backed up"
            }
            .into();
            if s.only_on == "backed up" && !opt.all {
                continue;
            }
            out.push(s);
        }
    }
    out.sort_by(|a, b| {
        (b.only_on == "only here").cmp(&(a.only_on == "only here")).then(b.bytes.cmp(&a.bytes)).then(a.folder.cmp(&b.folder))
    });
    Ok(out)
}

#[derive(Clone, Debug, Serialize)]
pub struct Warning {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    /// "info", "warn", "bad".
    pub level: String,
    pub text: String,
}

#[derive(Default)]
pub struct HealthOptions {
    /// Drive ID → device (/dev/sdb1) for connected drives.
    pub online: HashMap<String, String>,
    pub now: Option<GoTime>,
    pub no_smart: bool,
}

/// Drives that need care, worst first.
pub fn health(store: &Store, opt: &HealthOptions) -> Vec<Warning> {
    let now = opt.now.and_then(|t| t.0).map(|t| t.timestamp()).unwrap_or_else(|| chrono::Utc::now().timestamp());
    let mut out = Vec::new();
    for d in store.drives() {
        let mut add =
            |level: &str, text: String| out.push(Warning { drive_id: d.id.clone(), label: d.label.clone(), level: level.into(), text });
        if d.capacity > 0 && d.free_bytes > 0 {
            let used = d.capacity.saturating_sub(d.free_bytes) as f64 / d.capacity as f64;
            if used > 0.95 {
                add("bad", format!("{:.0}% full – drives this full slow down and leave no room to copy", used * 100.0));
            } else if used > 0.9 {
                add("warn", format!("{:.0}% full", used * 100.0));
            }
        }
        let on = opt.online.contains_key(&d.id);
        if let (false, Some(t)) = (on, d.last_seen.0) {
            let months = (now - t.timestamp()) as f64 / 3600.0 / 24.0 / 30.0;
            if months >= 24.0 {
                add(
                    "bad",
                    format!("not connected for {months:.0} months – plug it in to check it still starts, and to refresh its catalog"),
                );
            } else if months >= 9.0 {
                add("warn", format!("not connected for {months:.0} months – spin it up once a year"));
            }
        }
        match d.last_scan.0 {
            None if d.folder.is_empty() => add("info", "never scanned: its files aren't in the catalog yet".into()),
            Some(t) if now - t.timestamp() > 365 * 24 * 3600 => add("info", "catalog older than a year; rescan when it's connected".into()),
            _ => {}
        }
        if let Some(dev) = opt.online.get(&d.id).filter(|d| !d.is_empty()) {
            if !opt.no_smart && d.folder.is_empty() {
                if let Some((level, text)) = quick_smart(dev) {
                    add(&level, text);
                }
            }
        }
    }
    let rank = |l: &str| match l {
        "bad" => 0,
        "warn" => 1,
        _ => 2,
    };
    out.sort_by_key(|w| rank(&w.level));
    out
}

pub fn smart_available() -> bool {
    crate::diskcheck::smartctl_installed()
}

fn quick_smart(device: &str) -> Option<(String, String)> {
    if !smart_available() {
        return None;
    }
    let mut dev = device.to_string();
    if cfg!(target_os = "linux") {
        dev = dev.trim_end_matches(|c: char| c.is_ascii_digit()).to_string(); // partition → disk (sdb1 → sdb)
        if dev.ends_with('p') && dev.contains("nvme") {
            dev.pop();
        }
    }
    let out = crate::diskcheck::run_helper(Duration::from_secs(20), "smartctl", &["-H", "-A", "-j", &dev])?;
    let v: serde_json::Value = serde_json::from_slice(&out).ok()?;
    let passed = v["smart_status"]["passed"].as_bool()?;
    if !passed {
        return Some(("bad".into(), "the disk reports it is FAILING (SMART) – copy everything off it now".into()));
    }
    for a in v["ata_smart_attributes"]["table"].as_array().into_iter().flatten() {
        let (id, raw) = (a["id"].as_i64().unwrap_or(0), a["raw"]["value"].as_i64().unwrap_or(0));
        if matches!(id, 5 | 197 | 198) && raw > 0 {
            return Some((
                "warn".into(),
                format!("the disk has bad or pending sectors (SMART {id} = {raw}) – make sure everything on it is backed up"),
            ));
        }
    }
    Some(("info".into(), "SMART health check passed".into()))
}

/// A plain list of installed programs, for the before-reinstall notes.
pub fn installed_apps() -> String {
    let cmds: Vec<Vec<&str>> = if cfg!(windows) {
        vec![
            vec!["winget", "list"],
            vec![
                "powershell",
                "-NoProfile",
                "-Command",
                "Get-ItemProperty HKLM:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\* | Select-Object DisplayName, DisplayVersion | Sort-Object DisplayName | Format-Table -AutoSize",
            ],
        ]
    } else if cfg!(target_os = "macos") {
        vec![vec!["ls", "/Applications"], vec!["brew", "list", "--versions"], vec!["mas", "list"]]
    } else {
        vec![
            vec!["sh", "-c", "apt-mark showmanual 2>/dev/null || dnf repoquery --userinstalled 2>/dev/null || pacman -Qe 2>/dev/null"],
            vec!["flatpak", "list", "--app", "--columns=application,version"],
            vec!["snap", "list"],
        ]
    };
    let mut b = String::new();
    for c in cmds {
        if !crate::diskcheck::on_path(c[0]) {
            continue;
        }
        let Some(out) = crate::diskcheck::run_helper(Duration::from_secs(60), c[0], &c[1..]) else { continue };
        b += &format!("## {}\n", c.join(" "));
        for l in String::from_utf8_lossy(&out).lines() {
            b += l;
            b.push('\n');
        }
        b.push('\n');
    }
    b
}
