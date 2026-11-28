//! Installed programs on this computer – system packages, Snap, Flatpak,
//! AppImage, Homebrew, Nix, macOS apps, Windows programs and Store apps,
//! developer tools, containers, virtual machines and clusters – with when
//! they were installed, how big they are and how to install them again.

mod more;
mod scripts;

use std::collections::{HashMap, HashSet};
use std::io::{BufRead, Read};
use std::path::{Path, PathBuf};
use std::sync::LazyLock;
use std::time::Duration;

use chrono::{Local, NaiveDateTime, TimeZone};
use regex::Regex;
use serde::{Deserialize, Serialize};

pub use more::*;
pub use scripts::scripts;

use crate::gotime::GoTime;

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
pub struct App {
    pub name: String,
    /// Package name, bundle id, Flatpak id…
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub version: String,
    /// apt, rpm, pacman, snap, flatpak, appimage, mac app, homebrew, windows, store…
    pub source: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub publisher: String,
    #[serde(default)]
    pub installed: GoTime,
    /// "installed" or "updated" (when only the last update is known).
    #[serde(rename = "dateKind", default, skip_serializing_if = "String::is_empty")]
    pub date_kind: String,
    /// Bytes on disk, 0 = unknown.
    #[serde(default, skip_serializing_if = "is_zero")]
    pub size: i64,
    /// Where the program itself is.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub location: String,
    /// "" (a program), runtime, tool, container, volume, image, vm, cluster.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub kind: String,
    /// Came with the system or was pulled in by another program.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub system: bool,
    /// Command that installs it again on the new system.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub reinstall: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub note: String,
    /// Its data folders (filled in by the backup).
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub data: Vec<Data>,
    /// saved, partly, not saved, outside, no data (filled in by the backup).
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub status: String,
}

fn is_zero(n: &i64) -> bool {
    *n == 0
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
pub struct Data {
    /// Relative to the home folder, or absolute when outside it.
    pub path: String,
    /// Files that matter (caches not counted).
    pub files: usize,
    pub bytes: i64,
    /// Of those, in the backup or already on another drive.
    pub saved: usize,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub outside: bool,
    /// Name of the knowledge-base entry it came from.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub known: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub advice: String,
}

/// Everything installed on this computer, sorted by name.
pub fn list() -> Vec<App> {
    let mut out = Vec::new();
    if cfg!(windows) {
        out.extend(windows_apps());
        out.extend(store_apps());
    } else if cfg!(target_os = "macos") {
        out.extend(mac_apps());
        out.extend(brew_apps());
    } else {
        out.extend(linux_packages());
        out.extend(snap_apps());
        out.extend(flatpak_apps());
        out.extend(app_images());
        out.extend(brew_apps()); // Homebrew on Linux
        out.extend(nix_apps());
        out.extend(distroboxes());
        out.extend(virtual_machines());
    }
    out.extend(dev_tools());
    out.extend(container_apps());
    out.extend(clusters());
    sort(out)
}

/// Sorted by name, exact repeats removed.
pub fn sort(mut v: Vec<App>) -> Vec<App> {
    v.sort_by(|a, b| a.name.to_lowercase().cmp(&b.name.to_lowercase()).then(a.source.cmp(&b.source)));
    v.dedup_by(|b, a| a.name == b.name && a.source == b.source && a.version == b.version);
    v
}

/// Runs a listing program (also from the usual extra bin folders); None if it isn't there or printed nothing.
pub(crate) fn run(name: &str, args: &[&str]) -> Option<Vec<u8>> {
    let prog = if crate::diskcheck::on_path(name) {
        name.to_string()
    } else {
        extra_bin().into_iter().map(|d| d.join(name)).find(|p| is_exec(p))?.to_string_lossy().into_owned()
    };
    crate::diskcheck::run_helper(Duration::from_secs(90), &prog, args)
}

pub(crate) fn home() -> PathBuf {
    dirs::home_dir().unwrap_or_default()
}

/// When a file was installed (birth time) or else last changed.
pub(crate) fn file_time(p: &Path) -> (GoTime, String) {
    let Ok(m) = std::fs::symlink_metadata(p) else { return (GoTime::default(), String::new()) };
    if let Ok(t) = m.created() {
        return (GoTime::from_system(t), "installed".into());
    }
    match m.modified() {
        Ok(t) => (GoTime::from_system(t), "updated".into()),
        Err(_) => (GoTime::default(), String::new()),
    }
}

pub(crate) fn dir_size(root: &Path) -> i64 {
    let (mut total, mut n) = (0i64, 0usize);
    let mut stack = vec![root.to_path_buf()];
    while let Some(d) = stack.pop() {
        let Ok(rd) = std::fs::read_dir(&d) else { continue };
        for e in rd.flatten() {
            n += 1;
            if n > 200_000 {
                return total;
            }
            let Ok(ft) = e.file_type() else { continue };
            if ft.is_dir() {
                stack.push(e.path());
            } else if ft.is_file() {
                total += e.metadata().map(|m| m.len() as i64).unwrap_or(0);
            }
        }
    }
    total
}

fn linux_packages() -> Vec<App> {
    if let Some(out) = run(
        "dpkg-query",
        &["-W", "-f", "${Package}\t${Version}\t${Installed-Size}\t${Maintainer}\t${db:Status-Abbrev}\t${Priority}\t${Section}\n"],
    ) {
        let manual: HashSet<String> = run("apt-mark", &["showmanual"])
            .map(|m| String::from_utf8_lossy(&m).split_whitespace().map(String::from).collect())
            .unwrap_or_default();
        return parse_dpkg(
            &out,
            &manual,
            &initial_packages(Path::new("/var/log/installer/initial-status.gz")),
            &dpkg_install_dates(Path::new("/var/log")),
            Some(Path::new("/var/lib/dpkg/info")),
        );
    }
    if let Some(out) = run("rpm", &["-qa", "--qf", "%{NAME}\t%{VERSION}-%{RELEASE}\t%{SIZE}\t%{INSTALLTIME}\t%{VENDOR}\n"]) {
        let user: HashSet<String> = run("dnf", &["repoquery", "--userinstalled", "--qf", "%{name}\n"])
            .map(|u| String::from_utf8_lossy(&u).split_whitespace().map(String::from).collect())
            .unwrap_or_default();
        return parse_rpm(&out, &user);
    }
    if let Some(out) = run("pacman", &["-Qi"]) {
        return parse_pacman(&out);
    }
    Vec::new()
}

pub fn parse_dpkg(
    out: &[u8],
    manual: &HashSet<String>,
    initial: &HashSet<String>,
    dates: &HashMap<String, GoTime>,
    info_dir: Option<&Path>,
) -> Vec<App> {
    let mut apps = Vec::new();
    for l in String::from_utf8_lossy(out).lines() {
        let f: Vec<&str> = l.split('\t').collect();
        if f.len() < 5 || !f[4].starts_with("ii") {
            continue;
        }
        let name = f[0];
        let mut system = (!manual.is_empty() && !manual.contains(name)) || initial.contains(name);
        if f.len() >= 7 {
            let (prio, sec) = (f[5].trim(), f[6].trim());
            if prio == "required"
                || prio == "important"
                || sec.ends_with("libs")
                || sec.ends_with("libdevel")
                || sec == "kernel"
                || sec.ends_with("/kernel")
                || sec.ends_with("fonts")
                || sec.ends_with("localization")
            {
                system = true;
            }
        }
        if (name.starts_with("lib") && !name.starts_with("libreoffice"))
            || name.starts_with("gir1.2-")
            || name.ends_with("-common")
            || name.ends_with("-data")
            || name.starts_with("linux-")
        {
            system = true;
        }
        let mut a = App {
            name: name.into(),
            id: name.into(),
            version: f[1].into(),
            source: "apt".into(),
            publisher: maintainer(f[3]),
            system,
            ..Default::default()
        };
        if !system {
            a.reinstall = format!("sudo apt install {name}");
        }
        if let Ok(kb) = f[2].trim().parse::<i64>() {
            a.size = kb * 1024;
        }
        if let Some(t) = dates.get(name) {
            (a.installed, a.date_kind) = (*t, "installed".into());
        } else if let Some(dir) = info_dir {
            for cand in ["", ":amd64", ":arm64", ":i386", ":all"] {
                if let Ok(m) = std::fs::metadata(dir.join(format!("{name}{cand}.list"))) {
                    if let Ok(t) = m.modified() {
                        (a.installed, a.date_kind) = (GoTime::from_system(t), "updated".into());
                    }
                    break;
                }
            }
        }
        apps.push(a);
    }
    apps
}

fn maintainer(s: &str) -> String {
    match s.find('<') {
        Some(i) if i > 0 => s[..i].trim().into(),
        _ => s.trim().into(),
    }
}

fn initial_packages(p: &Path) -> HashSet<String> {
    let Ok(f) = std::fs::File::open(p) else { return HashSet::new() };
    std::io::BufReader::new(flate2::read::GzDecoder::new(f))
        .lines()
        .map_while(Result::ok)
        .filter_map(|l| l.strip_prefix("Package: ").map(|n| n.trim().to_string()))
        .collect()
}

static DPKG_LOG: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}) install ([^ :]+)").unwrap());

fn dpkg_install_dates(dir: &Path) -> HashMap<String, GoTime> {
    let mut dates = HashMap::new();
    let Ok(rd) = std::fs::read_dir(dir) else { return dates };
    for e in rd.flatten().filter(|e| e.file_name().to_string_lossy().starts_with("dpkg.log")) {
        let Ok(f) = std::fs::File::open(e.path()) else { continue };
        let r: Box<dyn Read> =
            if e.file_name().to_string_lossy().ends_with(".gz") { Box::new(flate2::read::GzDecoder::new(f)) } else { Box::new(f) };
        parse_dpkg_log(r, &mut dates);
    }
    dates
}

/// The first install time of each package in a dpkg.log.
pub fn parse_dpkg_log(r: impl Read, dates: &mut HashMap<String, GoTime>) {
    for l in std::io::BufReader::new(r).lines().map_while(Result::ok) {
        let Some(m) = DPKG_LOG.captures(&l) else { continue };
        let Ok(nt) = NaiveDateTime::parse_from_str(&m[1], "%Y-%m-%d %H:%M:%S") else { continue };
        let Some(t) = Local.from_local_datetime(&nt).earliest() else { continue };
        let t = GoTime(Some(t.fixed_offset()));
        let e = dates.entry(m[2].to_string()).or_insert(t);
        if t < *e {
            *e = t;
        }
    }
}

pub fn parse_rpm(out: &[u8], user: &HashSet<String>) -> Vec<App> {
    let mut apps = Vec::new();
    for l in String::from_utf8_lossy(out).lines() {
        let f: Vec<&str> = l.split('\t').collect();
        if f.len() < 5 || f[0].is_empty() || f[0].starts_with("gpg-pubkey") {
            continue;
        }
        let mut a = App {
            name: f[0].into(),
            id: f[0].into(),
            version: f[1].into(),
            source: "rpm".into(),
            publisher: f[4].trim().into(),
            date_kind: "installed".into(),
            system: !user.is_empty() && !user.contains(f[0]),
            ..Default::default()
        };
        if !a.system {
            a.reinstall = format!("sudo dnf install {}", f[0]);
        }
        if a.publisher == "(none)" {
            a.publisher.clear();
        }
        a.size = f[2].parse().unwrap_or(0);
        if let Ok(sec) = f[3].parse::<i64>() {
            a.installed = GoTime::from_unix(sec);
        }
        apps.push(a);
    }
    apps
}

pub fn parse_pacman(out: &[u8]) -> Vec<App> {
    let mut apps = Vec::new();
    let mut a = App::default();
    let flush = |a: &mut App, apps: &mut Vec<App>| {
        if !a.name.is_empty() {
            a.source = "pacman".into();
            if !a.system {
                a.reinstall = format!("sudo pacman -S {}", a.name);
            }
            apps.push(std::mem::take(a));
        }
        *a = App::default();
    };
    for l in String::from_utf8_lossy(out).lines() {
        if l.trim().is_empty() {
            flush(&mut a, &mut apps);
            continue;
        }
        let Some((k, v)) = l.split_once(':') else { continue };
        let (k, v) = (k.trim(), v.trim());
        match k {
            "Name" => (a.name, a.id) = (v.into(), v.into()),
            "Version" => a.version = v.into(),
            "Packager" => a.publisher = maintainer(v),
            "Installed Size" => a.size = parse_human_size(v),
            "Install Reason" => a.system = v.contains("dependency"),
            "Install Date" => {
                let v2 = v.rsplit_once(' ').map(|(d, _)| d).unwrap_or(v); // drop the zone name
                for fmt in ["%a %d %b %Y %H:%M:%S", "%a %e %b %Y %H:%M:%S", "%a %b %e %H:%M:%S %Y"] {
                    let parsed = NaiveDateTime::parse_from_str(v2, fmt).or_else(|_| NaiveDateTime::parse_from_str(v, fmt));
                    if let Ok(nt) = parsed {
                        a.installed = GoTime(Some(chrono::Utc.from_utc_datetime(&nt).fixed_offset()));
                        a.date_kind = "installed".into();
                        break;
                    }
                }
            }
            _ => {}
        }
    }
    flush(&mut a, &mut apps);
    apps
}

pub(crate) fn parse_human_size(s: &str) -> i64 {
    let s = s.replace(',', ".");
    let s = s.trim();
    let i = s.find(|c: char| !(c.is_ascii_digit() || c == '.')).unwrap_or(s.len());
    let Ok(v) = s[..i].parse::<f64>() else { return 0 };
    let unit = s[i..].trim().to_lowercase();
    let mult = match unit.chars().next() {
        Some('k') => 1024.0,
        Some('m') => 1048576.0,
        Some('g') => 1073741824.0,
        Some('t') => 1099511627776.0,
        _ => 1.0,
    };
    (v * mult) as i64
}

fn snap_apps() -> Vec<App> {
    run("snap", &["list"]).map(|o| parse_snap_list(&o, Path::new("/var/lib/snapd/snaps"))).unwrap_or_default()
}

pub fn parse_snap_list(out: &[u8], snaps_dir: &Path) -> Vec<App> {
    let mut apps = Vec::new();
    for (i, l) in String::from_utf8_lossy(out).lines().enumerate() {
        let f: Vec<&str> = l.split_whitespace().collect();
        if i == 0 || f.len() < 4 {
            continue;
        }
        let (name, ver, rev) = (f[0], f[1], f[2]);
        let notes = f[f.len() - 1];
        let system = notes.contains("base")
            || notes.contains("snapd")
            || ["core", "gnome-", "kf5-", "kf6-", "gtk-", "mesa-"].iter().any(|p| name.starts_with(p))
            || name.ends_with("-themes")
            || [
                "snapd",
                "bare",
                "snap-store",
                "firmware-updater",
                "desktop-security-center",
                "prompting-client",
                "snapd-desktop-integration",
            ]
            .contains(&name);
        let mut a = App {
            name: name.into(),
            id: name.into(),
            version: ver.into(),
            source: "snap".into(),
            location: format!("/snap/{name}"),
            system,
            ..Default::default()
        };
        if !system {
            a.reinstall = format!("sudo snap install {name}");
            if f[3] != "-" && f[3] != "latest/stable" {
                a.reinstall += &format!(" --channel={}", f[3]);
            }
            if notes.contains("classic") {
                a.reinstall += " --classic";
            }
        }
        if f.len() >= 5 {
            a.publisher = f[4].trim_end_matches('✓').trim_end_matches("**").into();
        }
        if let Ok(m) = std::fs::metadata(snaps_dir.join(format!("{name}_{rev}.snap"))) {
            a.size = m.len() as i64;
            if let Ok(t) = m.modified() {
                (a.installed, a.date_kind) = (GoTime::from_system(t), "updated".into());
            }
        }
        apps.push(a);
    }
    apps
}

fn flatpak_apps() -> Vec<App> {
    let h = home();
    let dir = |kind: &'static str| {
        let h = h.clone();
        move |id: &str, inst: &str| {
            if inst == "user" {
                h.join(".local/share/flatpak").join(kind).join(id)
            } else {
                Path::new("/var/lib/flatpak").join(kind).join(id)
            }
        }
    };
    let cols = "--columns=application,name,version,size,installation,origin";
    let mut apps = Vec::new();
    if let Some(out) = run("flatpak", &["list", "--app", cols]) {
        apps.extend(parse_flatpak_list(&out, Some(&dir("app"))));
    }
    if let Some(out) = run("flatpak", &["list", "--runtime", cols]) {
        for mut a in parse_flatpak_list(&out, Some(&dir("runtime"))) {
            (a.system, a.kind) = (true, "runtime".into());
            a.reinstall.clear();
            apps.push(a);
        }
    }
    apps
}

/// Where a Flatpak is installed, from its ID and installation (user/system).
pub type AppDirFn = dyn Fn(&str, &str) -> PathBuf;

pub fn parse_flatpak_list(out: &[u8], app_dir: Option<&AppDirFn>) -> Vec<App> {
    let mut apps = Vec::new();
    for l in String::from_utf8_lossy(out).lines() {
        let f: Vec<&str> = l.split('\t').collect();
        if f.len() < 4 || f[0].is_empty() || f[0] == "Application ID" {
            continue;
        }
        let mut a = App {
            id: f[0].into(),
            name: f[1].into(),
            version: f[2].into(),
            size: parse_human_size(f[3]),
            source: "flatpak".into(),
            ..Default::default()
        };
        if a.name.is_empty() {
            a.name = f[0].into();
        }
        let inst = f.get(4).copied().unwrap_or("");
        let origin = f.get(5).map(|o| o.trim()).unwrap_or("");
        a.note = format!(
            "Flatpak from {origin} – what GNOME Software, Bazaar, KDE Discover and Warehouse install; settings in ~/.var/app/{}",
            a.id
        );
        a.reinstall = "flatpak install -y ".into();
        if inst == "user" {
            a.reinstall += "--user ";
        }
        if !origin.is_empty() {
            a.reinstall += &format!("{origin} ");
        }
        a.reinstall += &a.id.clone();
        if let Some(d) = app_dir {
            let p = d(f[0], inst);
            a.location = p.to_string_lossy().into();
            (a.installed, a.date_kind) = file_time(&p);
        }
        apps.push(a);
    }
    apps
}

fn app_images() -> Vec<App> {
    let h = home();
    let mut apps = Vec::new();
    for dir in ["Applications", "AppImages", ".local/bin", "Downloads", "Desktop", "bin"] {
        let Ok(rd) = std::fs::read_dir(h.join(dir)) else { continue };
        let mut ents: Vec<_> = rd.flatten().collect();
        ents.sort_by_key(|e| e.file_name());
        for e in ents {
            let n = e.file_name().to_string_lossy().into_owned();
            if e.path().is_dir() || !n.to_lowercase().ends_with(".appimage") {
                continue;
            }
            let p = e.path();
            let mut a = App {
                name: n.rsplit_once('.').map(|(s, _)| s).unwrap_or(&n).into(),
                source: "appimage".into(),
                location: p.to_string_lossy().into(),
                note: "an AppImage is one file: the backup keeps it if it is in your home folder".into(),
                ..Default::default()
            };
            a.size = e.metadata().map(|m| m.len() as i64).unwrap_or(0);
            (a.installed, a.date_kind) = file_time(&p);
            apps.push(a);
        }
    }
    apps
}

fn mac_apps() -> Vec<App> {
    let mut apps = Vec::new();
    for dir in [PathBuf::from("/Applications"), PathBuf::from("/Applications/Utilities"), home().join("Applications")] {
        let Ok(rd) = std::fs::read_dir(&dir) else { continue };
        let mut ents: Vec<_> = rd.flatten().collect();
        ents.sort_by_key(|e| e.file_name());
        for e in ents {
            let n = e.file_name().to_string_lossy().into_owned();
            let Some(name) = n.strip_suffix(".app") else { continue };
            let p = e.path();
            let mut a = App { name: name.into(), source: "mac app".into(), location: p.to_string_lossy().into(), ..Default::default() };
            let ps = p.to_string_lossy();
            if let Some(out) = run(
                "mdls",
                &[
                    "-name",
                    "kMDItemCFBundleIdentifier",
                    "-name",
                    "kMDItemVersion",
                    "-name",
                    "kMDItemDateAdded",
                    "-name",
                    "kMDItemPhysicalSize",
                    &ps,
                ],
            ) {
                apply_mdls(&mut a, &out);
            }
            if a.installed.is_zero() {
                (a.installed, a.date_kind) = file_time(&p);
            }
            if a.size == 0 {
                a.size = dir_size(&p);
            }
            apps.push(a);
        }
    }
    apps
}

pub fn apply_mdls(a: &mut App, out: &[u8]) {
    for l in String::from_utf8_lossy(out).lines() {
        let Some((k, v)) = l.split_once('=') else { continue };
        let (k, v) = (k.trim(), v.trim().trim_matches('"'));
        if v.is_empty() || v == "(null)" {
            continue;
        }
        match k {
            "kMDItemCFBundleIdentifier" => a.id = v.into(),
            "kMDItemVersion" => a.version = v.into(),
            "kMDItemDateAdded" => {
                if let Ok(t) = chrono::DateTime::parse_from_str(v, "%Y-%m-%d %H:%M:%S %z") {
                    (a.installed, a.date_kind) = (GoTime(Some(t)), "installed".into());
                }
            }
            "kMDItemPhysicalSize" => a.size = v.parse().unwrap_or(0),
            _ => {}
        }
    }
}

fn brew_apps() -> Vec<App> {
    let Some(out) = run("brew", &["info", "--json=v2", "--installed"]) else { return Vec::new() };
    let cellar = run("brew", &["--cellar"]).map(|c| String::from_utf8_lossy(&c).trim().to_string()).unwrap_or_default();
    parse_brew(&out, &cellar)
}

pub fn parse_brew(out: &[u8], cellar: &str) -> Vec<App> {
    let Ok(v) = serde_json::from_slice::<serde_json::Value>(out) else { return Vec::new() };
    let mut apps = Vec::new();
    for f in v["formulae"].as_array().into_iter().flatten() {
        let inst = &f["installed"][0];
        if !inst["installed_on_request"].as_bool().unwrap_or(false) {
            continue;
        }
        let name = f["name"].as_str().unwrap_or("");
        let mut a = App {
            name: name.into(),
            id: name.into(),
            version: inst["version"].as_str().unwrap_or("").into(),
            source: "homebrew".into(),
            reinstall: format!("brew install {name}"),
            ..Default::default()
        };
        if let Some(t) = inst["time"].as_i64().filter(|t| *t > 0) {
            (a.installed, a.date_kind) = (GoTime::from_unix(t), "installed".into());
        }
        if !cellar.is_empty() {
            let p = Path::new(cellar).join(name);
            a.size = dir_size(&p);
            a.location = p.to_string_lossy().into();
        }
        apps.push(a);
    }
    for c in v["casks"].as_array().into_iter().flatten() {
        let token = c["token"].as_str().unwrap_or("");
        let name = c["name"][0].as_str().unwrap_or(token);
        let mut a = App {
            name: name.into(),
            id: token.into(),
            version: c["installed"].as_str().unwrap_or("").into(),
            source: "homebrew cask".into(),
            reinstall: format!("brew install --cask {token}"),
            ..Default::default()
        };
        if let Some(t) = c["installed_time"].as_i64().filter(|t| *t > 0) {
            (a.installed, a.date_kind) = (GoTime::from_unix(t), "installed".into());
        }
        apps.push(a);
    }
    apps
}

const UNINSTALL_KEYS: &[&str] = &[
    r"HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall",
    r"HKLM\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall",
    r"HKCU\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall",
];

fn windows_apps() -> Vec<App> {
    UNINSTALL_KEYS.iter().filter_map(|k| run("reg", &["query", k, "/s"])).flat_map(|o| parse_reg_uninstall(&o)).collect()
}

static REG_VALUE: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"^\s{4}(\S.*?)\s{4}(REG_[A-Z_]+)(?:\s{4}(.*))?$").unwrap());

/// `reg query …\Uninstall /s` output.
pub fn parse_reg_uninstall(out: &[u8]) -> Vec<App> {
    let mut apps = Vec::new();
    let mut vals: HashMap<String, String> = HashMap::new();
    let flush = |vals: &mut HashMap<String, String>, apps: &mut Vec<App>| {
        let get = |k: &str| vals.get(k).map(|s| s.as_str()).unwrap_or("");
        let name = get("DisplayName");
        if !name.is_empty()
            && get("SystemComponent") != "0x1"
            && get("ParentKeyName").is_empty()
            && !matches!(get("ReleaseType"), "Update" | "Hotfix")
            && !name.starts_with("KB")
        {
            let mut a = App {
                name: name.into(),
                version: get("DisplayVersion").into(),
                publisher: get("Publisher").into(),
                source: "windows".into(),
                location: get("InstallLocation").trim_matches('"').into(),
                ..Default::default()
            };
            let d = get("InstallDate");
            if d.len() == 8 {
                if let Some(t) = chrono::NaiveDate::parse_from_str(d, "%Y%m%d")
                    .ok()
                    .and_then(|d| Local.from_local_datetime(&d.and_hms_opt(0, 0, 0)?).earliest())
                {
                    (a.installed, a.date_kind) = (GoTime(Some(t.fixed_offset())), "installed".into());
                }
            }
            if let Some(kb) = get("EstimatedSize").strip_prefix("0x").and_then(|s| i64::from_str_radix(s, 16).ok()) {
                a.size = kb * 1024;
            }
            if a.installed.is_zero() && !a.location.is_empty() {
                (a.installed, a.date_kind) = file_time(Path::new(&a.location));
            }
            apps.push(a);
        }
        vals.clear();
    };
    for l in String::from_utf8_lossy(out).replace('\r', "").lines() {
        if l.starts_with("HKEY_") {
            flush(&mut vals, &mut apps);
        } else if let Some(m) = REG_VALUE.captures(l) {
            vals.insert(m[1].to_string(), m.get(3).map(|v| v.as_str().trim()).unwrap_or("").into());
        }
    }
    flush(&mut vals, &mut apps);
    apps
}

fn store_apps() -> Vec<App> {
    run(
        "powershell",
        &[
            "-NoProfile",
            "-Command",
            "Get-AppxPackage | Where-Object { -not $_.IsFramework -and $_.SignatureKind -eq 'Store' } | Select-Object Name, Version, Publisher, InstallLocation, PackageFamilyName | ConvertTo-Json -Compress",
        ],
    )
    .map(|o| parse_appx(&o))
    .unwrap_or_default()
}

#[derive(Deserialize, Default)]
#[serde(default, rename_all = "PascalCase")]
struct Appx {
    name: String,
    version: String,
    publisher: String,
    install_location: String,
    package_family_name: String,
}

pub fn parse_appx(out: &[u8]) -> Vec<App> {
    let list: Vec<Appx> = match serde_json::from_slice::<Vec<Appx>>(out) {
        Ok(l) => l,
        Err(_) => match serde_json::from_slice::<Appx>(out) {
            Ok(one) if !one.name.is_empty() => vec![one],
            _ => return Vec::new(),
        },
    };
    let mut apps = Vec::new();
    for p in list {
        if p.name.starts_with("Microsoft.") && (p.name.contains("Extension") || p.name.contains("VCLibs")) {
            continue;
        }
        let mut a = App {
            name: p.name,
            id: p.package_family_name,
            version: p.version,
            source: "store".into(),
            location: p.install_location,
            ..Default::default()
        };
        let pubr = p.publisher.strip_prefix("CN=").unwrap_or(&p.publisher);
        a.publisher = pubr.split(',').next().unwrap_or("").into();
        if !a.location.is_empty() {
            (a.installed, a.date_kind) = file_time(Path::new(&a.location));
        }
        apps.push(a);
    }
    apps
}

#[cfg(test)]
mod tests;
