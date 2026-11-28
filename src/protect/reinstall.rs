//! Before reinstalling a computer: the files of the home folder that no
//! other catalogued drive has (or all of them), the places programs keep
//! data, system settings and installed programs – and a backup of them.

use std::collections::{BTreeMap, HashMap, HashSet};
use std::path::{Path, PathBuf};

use anyhow::{bail, Result};
use serde::{Deserialize, Serialize};

use super::appsreport::{choices, write_app_files, Choice};
use super::offload::{add_to_catalog, copy_verified, hash_file, inside, Target};
use super::places::{app_data_overview, dot_files, education, find_locations, in_location, this_os, AppData, AppDataArea, FoundLocation};
use super::status::installed_apps;
use super::sysconfig::{system_config, system_text, write_system_files, SysFile};
use crate::apps::App;
use crate::catalog::{Drive, Entry, Store};
use crate::gotime::GoTime;

const REBUILDABLE: &[&str] = &[
    ".cache",
    "cache",
    "caches",
    "Cache",
    "Caches",
    "Code Cache",
    "GPUCache",
    "node_modules",
    ".npm",
    ".yarn",
    ".pnpm-store",
    ".cargo/registry",
    ".rustup",
    ".gradle",
    ".m2",
    "go/pkg",
    ".local/share/Trash",
    ".Trash",
    "Trash",
    "Library/Caches",
    "AppData/Local/Temp",
    "AppData/Local/Packages",
    ".steam",
    "Steam",
    ".local/share/Steam",
    ".wine",
    "VirtualBox VMs",
    ".vagrant.d",
    ".android",
    ".local/share/flatpak/repo",
    ".local/share/flatpak/app",
    ".local/share/flatpak/runtime",
    ".local/share/flatpak/appstream",
    ".docker/buildx",
    ".minikube/cache",
    ".minikube/machines",
    ".kube/cache",
    ".local/share/containers/storage/overlay",
    ".local/share/containers/storage/overlay-images",
    ".local/share/containers/storage/overlay-layers",
    ".local/share/containers/storage/vfs",
    ".local/share/containers/cache",
    ".local/share/gnome-boxes/sources",
    "__pycache__",
    ".venv",
    "venv",
    ".tox",
    ".mypy_cache",
    ".pytest_cache",
    "target/debug",
    "target/release",
];

fn rebuild(rel: &str) -> bool {
    let p = format!("/{rel}/");
    REBUILDABLE.iter().any(|r| p.contains(&format!("/{r}/")))
}

pub(crate) fn rebuild_pub(rel: &str) -> bool {
    rebuild(rel)
}

pub(crate) fn cache_name(rel: &str) -> bool {
    let p = format!("/{rel}");
    ["/Cache/", "/cache/", "/Code Cache/", "/GPUCache/", "/Service Worker/CacheStorage/", "/cache2/", "/ShaderCache/", "/GrShaderCache/"]
        .iter()
        .any(|c| p.contains(c))
}

/// What a before-reinstall backup would save.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Unique {
    #[serde(rename = "drive")]
    pub drive_id: String,
    /// The home folder.
    pub folder: String,
    /// All user files, not only those no other drive has.
    pub all: bool,
    pub files: usize,
    pub bytes: i64,
    /// Bytes in caches and other rebuildable folders.
    pub skipped: i64,
    /// Bytes left out because another drive has them.
    pub elsewhere: i64,
    /// By top-level folder.
    pub groups: Vec<UniqueGroup>,
    pub locations: Vec<FoundLocation>,
    #[serde(rename = "appData")]
    pub app_data: Vec<AppDataArea>,
    #[serde(rename = "dotFiles", default, skip_serializing_if = "Vec::is_empty")]
    pub dot_files: Vec<AppData>,
    pub education: Vec<String>,
    /// Password databases, wallets, licences.
    #[serde(rename = "keyFiles", default, skip_serializing_if = "Vec::is_empty")]
    pub key_files: Vec<String>,
    #[serde(skip)]
    pub paths: Vec<String>,
    /// Left out because another drive has them (still safe).
    #[serde(skip)]
    pub covered: Vec<String>,
    pub scanned: GoTime,
    pub choices: Vec<Choice>,
    #[serde(rename = "systemConfig", default, skip_serializing_if = "Vec::is_empty")]
    pub system: Vec<SysFile>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub apps: Vec<App>,
    /// Bytes of every user file without caches (the "main folders" choice).
    #[serde(skip)]
    pub(crate) all_bytes: i64,
    #[serde(skip)]
    pub(crate) all_n: usize,
    /// The whole catalogued home folder.
    #[serde(skip)]
    pub(crate) home: i64,
    #[serde(skip)]
    pub(crate) home_n: usize,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct UniqueGroup {
    pub folder: String,
    pub files: usize,
    pub bytes: i64,
}

const KEY_EXT: &[&str] =
    &["kdbx", "kdb", "1pif", "opvault", "wallet", "keychain", "keychain-db", "pem", "p12", "pfx", "key", "ovpn", "lic", "license"];

/// This computer's home folder as a catalogued "drive".
pub fn home_entry(store: &Store, home: &Path) -> Option<Drive> {
    let host = crate::drives::hostname();
    store
        .drives()
        .into_iter()
        .find(|d| !d.folder.is_empty() && Path::new(&d.folder) == home && (d.host.is_empty() || d.host.eq_ignore_ascii_case(&host)))
}

#[derive(Default)]
pub struct SelectOptions {
    /// Every user file (caches excepted), not only what no other drive has.
    pub all: bool,
    /// For tests; default: this computer's system.
    pub goos: String,
}

pub fn only_here(store: &Store, home: &Drive) -> Result<Unique> {
    select(store, home, &SelectOptions::default())
}

fn name_key(e: &Entry) -> String {
    format!("{}:{}", e.name().to_lowercase(), e.size)
}

pub fn select(store: &Store, home: &Drive, opt: &SelectOptions) -> Result<Unique> {
    let goos = if opt.goos.is_empty() { this_os() } else { opt.goos.as_str() };
    let es = store.entries(&home.id)?;
    let mut elsewhere: HashSet<String> = HashSet::new();
    if !opt.all {
        for d in store.drives().iter().filter(|d| d.id != home.id) {
            for e in store.entries(&d.id).unwrap_or_default().iter().filter(|e| !e.is_dir) {
                elsewhere.insert(name_key(e));
                if !e.hash.is_empty() {
                    elsewhere.insert(format!("h:{}", e.hash));
                }
            }
        }
    }
    let mut u = Unique {
        drive_id: home.id.clone(),
        folder: home.folder.clone(),
        scanned: home.last_scan,
        all: opt.all,
        education: education(goos),
        ..Default::default()
    };
    let mut groups: HashMap<String, UniqueGroup> = HashMap::new();
    let (mut files, mut sizes) = (Vec::new(), Vec::new());
    let newest = newest_snap_revisions(&es);
    for e in es.iter().filter(|e| !e.is_dir) {
        files.push(e.path.clone());
        sizes.push(e.size);
        if e.size == 0 {
            continue;
        }
        u.home += e.size;
        u.home_n += 1;
        if cache_name(&e.path) || (rebuild(&e.path) && !in_location(&e.path, goos)) || old_snap_revision(&e.path, &newest) {
            u.skipped += e.size;
            continue;
        }
        u.all_bytes += e.size;
        u.all_n += 1;
        if !opt.all && (elsewhere.contains(&name_key(e)) || (!e.hash.is_empty() && elsewhere.contains(&format!("h:{}", e.hash)))) {
            u.elsewhere += e.size;
            u.covered.push(e.path.clone());
            continue;
        }
        u.files += 1;
        u.bytes += e.size;
        u.paths.push(e.path.clone());
        let top = match e.path.find('/') {
            Some(i) => e.path[..i].to_string(),
            None => "(files in the home folder itself)".into(),
        };
        let g = groups.entry(top.clone()).or_insert_with(|| UniqueGroup { folder: top, ..Default::default() });
        g.files += 1;
        g.bytes += e.size;
        if KEY_EXT.contains(&e.ext().as_str()) {
            u.key_files.push(e.path.clone());
        }
    }
    u.groups = groups.into_values().collect();
    u.groups.sort_by(|a, b| b.bytes.cmp(&a.bytes).then(a.folder.cmp(&b.folder)));
    u.choices = choices(&u, home);
    if goos == this_os() {
        u.system = system_config(goos);
    }
    u.locations = find_locations(&files, &sizes, goos);
    u.app_data = app_data_overview(&files, &sizes, goos);
    if goos != "windows" {
        u.dot_files = dot_files(&files, &sizes);
    }
    Ok(u)
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct BackupResult {
    /// Where it went (absolute).
    pub folder: PathBuf,
    pub copied: usize,
    pub present: usize,
    pub failed: usize,
    pub bytes: i64,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub errors: Vec<String>,
}

/// The list of saved files with their SHA-256, for checking and restoring.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Manifest {
    pub made: GoTime,
    pub host: String,
    pub home: String,
    /// Relative path → sha256.
    pub files: BTreeMap<String, String>,
    pub version: i32,
}

pub type Progress<'a> = Option<&'a mut dyn FnMut(usize, usize, &str)>;

pub(crate) fn safe(s: &str) -> String {
    s.chars().map(|c| if "/\\:*?\"<>| ".contains(c) { '-' } else { c }).collect()
}

pub(crate) fn host_name() -> String {
    let h = crate::drives::hostname();
    if h.is_empty() {
        "computer".into()
    } else {
        h
    }
}

/// Copies the files into <drive>/<folder>/<host>-<date>/home, checked by SHA-256.
pub fn backup_unique(store: &Store, u: &Unique, t: &Target, mut progress: Progress) -> Result<BackupResult> {
    let host = host_name();
    let base = t.root.join(&t.folder).join(format!("{}-{}", safe(&host), chrono::Local::now().format("%Y-%m-%d")));
    if inside(&base, Path::new(&u.folder)) {
        bail!("the backup can't go inside the home folder it backs up; choose another drive");
    }
    if u.paths.is_empty() {
        bail!(super::NOTHING_TO_SAVE);
    }
    let mut res = BackupResult { folder: base.clone(), ..Default::default() };
    let mut man = Manifest { made: GoTime::now(), host, home: u.folder.clone(), version: 1, ..Default::default() };
    let mut added = Vec::new();
    for (i, rel) in u.paths.iter().enumerate() {
        let src = Path::new(&u.folder).join(rel);
        match hash_file(&src).and_then(|sum| copy_verified(&src, &base.join("home").join(rel), &sum).map(|st| (sum, st))) {
            Err(e) => {
                res.failed += 1;
                res.errors.push(format!("{rel}: {e}"));
            }
            Ok((sum, st)) if st == "already there" => {
                res.present += 1;
                man.files.insert(rel.clone(), sum);
            }
            Ok((sum, _)) => {
                res.copied += 1;
                if let Ok(m) = std::fs::metadata(&src) {
                    res.bytes += m.len() as i64;
                    let dst = base.join("home").join(rel);
                    let cat_rel = dst.strip_prefix(&t.root).unwrap_or(&dst).to_string_lossy().replace('\\', "/");
                    let mtime = m
                        .modified()
                        .ok()
                        .and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok())
                        .map(|d| d.as_secs() as i64)
                        .unwrap_or(0);
                    added.push(Entry { path: cat_rel, size: m.len() as i64, mod_time: mtime, hash: sum.clone(), ..Default::default() });
                }
                man.files.insert(rel.clone(), sum);
            }
        }
        if let Some(p) = progress.as_mut() {
            p(i + 1, u.paths.len(), rel);
        }
    }
    std::fs::create_dir_all(&base)?;
    let _ = std::fs::write(base.join("INSTALLED-PROGRAMS.txt"), installed_apps());
    write_app_files(&base, u);
    res.errors.extend(write_system_files(&base, u));
    let _ = std::fs::write(base.join("CHECKLIST.txt"), checklist(u));
    std::fs::write(base.join("manifest.json"), serde_json::to_vec_pretty(&man)?)?;
    if !added.is_empty() {
        let _ = add_to_catalog(store, &t.drive_id, added);
    }
    Ok(res)
}

pub(crate) fn checklist(u: &Unique) -> String {
    let mut b = format!(
        "Before reinstalling – made by Drive Atlas on {}\nHome folder: {}\n\n",
        chrono::Local::now().format("%Y-%m-%d %H:%M"),
        u.folder
    );
    b += &format!("Copied here: {} files that no other catalogued drive had.\n\nGood to know:\n", u.files);
    for e in &u.education {
        b += &format!("  • {e}\n");
    }
    b += "\nPlaces where programs keep data on this computer:\n";
    for l in &u.locations {
        let mark = if l.outside { "[ ] copy by hand:" } else { "[x]" };
        b += &format!("{mark} {} – {}", l.name, l.paths.join(", "));
        if !l.advice.is_empty() {
            b += &format!(" ({})", l.advice);
        }
        b.push('\n');
    }
    if !u.key_files.is_empty() {
        b += "\nKey files found (password databases, certificates, licences):\n";
        for k in &u.key_files {
            b += &format!("  ~/{k}\n");
        }
    }
    b += "
Also:
[ ] Licence keys of paid programs (Adobe, Office, Capture One, DxO…) – deactivate them first
[ ] Browser passwords: export them, or check that sync is on
[ ] Two-factor authentication: recovery codes, authenticator app on your phone
[ ] Wi-Fi passwords, VPN settings, printer drivers
[ ] Files on the desktop and in Downloads that you still need
[ ] Program list: INSTALLED-APPS.txt (✓ = its settings are saved); reinstall-apps.sh installs them again
[ ] Containers and VMs: run save-before-reinstall.sh before you reinstall (Docker/Podman volumes, VMs)
Restore later with:  drive-atlas reinstall restore \"<this folder>\"
";
    b + &system_text(&u.system)
}

fn snap_revision(rel: &str) -> Option<(&str, i64)> {
    let parts: Vec<&str> = rel.splitn(4, '/').collect();
    if parts.len() < 4 || parts[0] != "snap" {
        return None;
    }
    parts[2].trim_start_matches('x').parse().ok().map(|r| (parts[1], r))
}

fn newest_snap_revisions(es: &[Entry]) -> HashMap<String, i64> {
    let mut m: HashMap<String, i64> = HashMap::new();
    for (name, rev) in es.iter().filter_map(|e| snap_revision(&e.path)) {
        let v = m.entry(name.into()).or_insert(rev);
        *v = (*v).max(rev);
    }
    m
}

fn old_snap_revision(rel: &str, newest: &HashMap<String, i64>) -> bool {
    snap_revision(rel).is_some_and(|(n, r)| r < newest.get(n).copied().unwrap_or(0))
}
