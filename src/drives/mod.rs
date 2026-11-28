//! Finding drives: what is mounted, which catalogued drive it is (the hidden
//! `.drive-atlas-id` marker, or the volume's UUID/serial), adding drives and
//! folders on this computer – all as the Go version does it.

use std::collections::HashMap;
use std::path::{Path, PathBuf};

use anyhow::{anyhow, bail, Result};
use serde::{Deserialize, Serialize};

use crate::catalog::{Drive, Store};
use crate::gotime::GoTime;

#[cfg(target_os = "linux")]
mod linux;
#[cfg(target_os = "linux")]
use linux as sys;
#[cfg(target_os = "macos")]
mod macos;
#[cfg(target_os = "macos")]
use macos as sys;
#[cfg(windows)]
mod windows;
#[cfg(windows)]
use self::windows as sys;
#[cfg(not(any(target_os = "linux", target_os = "macos", windows)))]
mod other;
#[cfg(not(any(target_os = "linux", target_os = "macos", windows)))]
use other as sys;

/// A mounted file system as reported by the system.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct Volume {
    /// "/media/janis/WD", "/Volumes/WD", "E:\"
    pub mount_point: String,
    /// "/dev/sdb1", "disk4s1", "E:"
    pub device: String,
    pub label: String,
    /// Volume UUID or serial number.
    pub uuid: String,
    /// Disk model + serial when known.
    pub hardware_id: String,
    pub fs_type: String,
    pub capacity: u64,
    pub free: u64,
    pub removable: bool,
    /// The system / boot volume.
    pub system: bool,
}

impl Volume {
    /// A short name for people.
    pub fn display(&self) -> String {
        if !self.label.is_empty() {
            return self.label.clone();
        }
        let base = self.mount_point.trim_end_matches(['/', '\\']).rsplit(['/', '\\']).next().unwrap_or("");
        if base.is_empty() || base == "." {
            self.mount_point.clone()
        } else {
            base.to_string()
        }
    }
}

/// The mounted volumes worth showing (boot, EFI and recovery partitions,
/// pseudo file systems, snaps and container layers left out).
pub fn list() -> Result<Vec<Volume>> {
    let host = hostname();
    Ok(sys::list_volumes()?
        .into_iter()
        .filter(|v| !is_os_partition(v))
        .map(|mut v| {
            // The computer's own disk often has no usable UUID in VMs and containers.
            if v.system && v.hardware_id.is_empty() && !host.is_empty() {
                v.hardware_id = format!("host:{host}");
            }
            v
        })
        .collect())
}

/// Partitions of the system's start-up machinery, never shown or touched.
pub fn is_os_partition(v: &Volume) -> bool {
    let l = v.label.to_lowercase();
    let mp = v.mount_point.replace('\\', "/").to_lowercase();
    for p in ["/boot", "/efi", "/recovery", "/system/volumes/", "/private/var/vm"] {
        if mp == p || mp.starts_with(&format!("{p}/")) || (p.ends_with('/') && mp.starts_with(p)) {
            return true;
        }
    }
    if v.removable {
        return false;
    }
    for w in ["boot", "efi", "esp", "recovery", "system reserved", "swap", "msr", "winre", "preboot", "vm"] {
        if l == w
            || l.ends_with(&format!("_{w}"))
            || l.ends_with(&format!("-{w}"))
            || l.ends_with(&format!(" {w}"))
            || l.starts_with(&format!("{w}_"))
            || l.starts_with(&format!("{w} "))
        {
            return true;
        }
    }
    let fs = v.fs_type.to_lowercase();
    !v.system && matches!(fs.as_str(), "vfat" | "fat" | "msdos" | "fat32") && v.capacity > 0 && v.capacity < 2 << 30
}

/// The file written at the root of catalogued drives.
pub const MARKER_NAME: &str = ".drive-atlas-id";
/// Its name before 1.4; recognised and renamed.
pub const LEGACY_MARKER_NAME: &str = ".kart-id";

/// The content of the marker file.
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Marker {
    pub id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub label: String,
    #[serde(default)]
    pub created: GoTime,
    #[serde(default)]
    pub tool: String,
}

pub fn read_marker(root: &Path) -> Result<Marker> {
    let p = root.join(MARKER_NAME);
    let b = match std::fs::read(&p) {
        Ok(b) => b,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
            let old = root.join(LEGACY_MARKER_NAME);
            let b = std::fs::read(&old)?;
            let _ = std::fs::rename(&old, &p); // switch to the new name where the drive is writable
            b
        }
        Err(e) => return Err(e.into()),
    };
    let m: Marker = serde_json::from_slice(&b).map_err(|e| anyhow!("invalid {MARKER_NAME}: {e}"))?;
    if m.id.is_empty() {
        bail!("invalid {MARKER_NAME}: missing id");
    }
    Ok(m)
}

pub fn write_marker(root: &Path, mut m: Marker) -> Result<()> {
    if m.tool.is_empty() {
        m.tool = "Drive Atlas".into();
    }
    if m.created.is_zero() {
        m.created = GoTime::now();
    }
    let mut b = serde_json::to_vec_pretty(&m)?;
    b.push(b'\n');
    let p = root.join(MARKER_NAME);
    std::fs::write(&p, b)?;
    sys::hide_file(&p);
    Ok(())
}

/// A random 16-hex-digit ID.
pub fn new_id() -> String {
    let mut b = [0u8; 8];
    getrandom::fill(&mut b).expect("random numbers");
    hex::encode(b)
}

/// How a connected volume relates to the catalog.
#[derive(Clone, Debug)]
pub struct Match {
    pub volume: Volume,
    pub drive: Option<Drive>,
    /// "marker", "fingerprint", "folder" or "".
    pub by: &'static str,
    pub marker: Option<Marker>,
    /// The marker's ID is already used by another connected volume (a cloned drive).
    pub clone: bool,
}

/// Matches connected volumes against the catalogued drives.
pub fn identify(vols: &[Volume], known: &[Drive]) -> Vec<Match> {
    let volume_drives: Vec<&Drive> = known.iter().filter(|d| d.folder.is_empty()).collect();
    let mut seen = std::collections::HashSet::new();
    vols.iter()
        .map(|v| {
            let mut m = Match { volume: v.clone(), drive: None, by: "", marker: None, clone: false };
            if let Ok(mk) = read_marker(Path::new(&v.mount_point)) {
                m.clone = !seen.insert(mk.id.clone());
                if !m.clone {
                    if let Some(d) = volume_drives.iter().find(|d| d.id == mk.id) {
                        m.drive = Some((*d).clone());
                        m.by = "marker";
                    }
                }
                m.marker = Some(mk);
            }
            if m.drive.is_none() && !m.clone {
                if let Some(d) = match_fingerprint(v, &volume_drives) {
                    m.drive = Some(d.clone());
                    m.by = "fingerprint";
                }
            }
            m
        })
        .collect()
}

/// A drive whose recorded identity matches: same UUID and a similar size, or
/// same disk, volume name and file system.
fn match_fingerprint<'a>(v: &Volume, known: &[&'a Drive]) -> Option<&'a Drive> {
    known
        .iter()
        .find(|d| !d.uuid.is_empty() && !v.uuid.is_empty() && d.uuid.eq_ignore_ascii_case(&v.uuid) && similar_size(d.capacity, v.capacity))
        .or_else(|| {
            known.iter().find(|d| {
                !d.hardware_id.is_empty()
                    && d.hardware_id == v.hardware_id
                    && d.volume_name == v.label
                    && d.fs_type == v.fs_type
                    && similar_size(d.capacity, v.capacity)
            })
        })
        .copied()
}

fn similar_size(a: u64, b: u64) -> bool {
    if a == 0 || b == 0 {
        return true;
    }
    let (a, b) = if a > b { (b, a) } else { (a, b) };
    ((b - a) as f64) / (b as f64) < 0.02
}

/// Copies what the system reports now into the catalog.
pub fn apply_volume(d: &mut Drive, v: &Volume) {
    d.volume_name = v.label.clone();
    d.fs_type = v.fs_type.clone();
    if !v.uuid.is_empty() {
        d.uuid = v.uuid.clone();
    }
    if !v.hardware_id.is_empty() {
        d.hardware_id = v.hardware_id.clone();
    }
    if v.capacity != 0 {
        d.capacity = v.capacity;
    }
    if v.free != 0 || v.capacity != 0 {
        d.free_bytes = v.free;
    }
    d.last_mount = v.mount_point.clone();
    d.last_seen = GoTime::now();
}

/// Adds a connected volume to the catalog (or refreshes it) and, unless
/// no_marker is set, writes the marker. Returns the drive and a warning.
pub fn register(store: &Store, v: &Volume, label: &str, no_marker: bool) -> Result<(Drive, Option<String>)> {
    let mut vols: Vec<Volume> = list().unwrap_or_default().into_iter().filter(|o| o.mount_point != v.mount_point).collect();
    vols.push(v.clone());
    let m = identify(&vols, &store.drives()).pop().expect("one match per volume");
    let mut d = match &m.drive {
        Some(d) => d.clone(),
        None => {
            let id = match &m.marker {
                Some(mk) if !m.clone => mk.id.clone(), // catalogued on another computer
                _ => new_id(),
            };
            Drive { id, created_at: GoTime::now(), ..Default::default() }
        }
    };
    if !label.is_empty() {
        d.label = label.to_string();
    }
    if d.label.is_empty() {
        d.label = m.marker.as_ref().map(|mk| mk.label.clone()).filter(|l| !l.is_empty()).unwrap_or_else(|| v.display());
    }
    apply_volume(&mut d, v);
    if v.system && d.role.is_empty() {
        d.role = "system".into();
    }
    let no_marker = no_marker || own_disk(v); // never write to the system disk or the home partition
    let mut warning = None;
    let marker_ok = m.marker.as_ref().is_some_and(|mk| mk.id == d.id && !m.clone);
    if !no_marker && (!marker_ok || (!label.is_empty() && m.marker.as_ref().is_some_and(|mk| mk.label != label))) {
        let created = m.marker.as_ref().filter(|mk| mk.id == d.id).map(|mk| mk.created).unwrap_or_else(GoTime::now);
        match write_marker(Path::new(&v.mount_point), Marker { id: d.id.clone(), label: d.label.clone(), created, tool: String::new() }) {
            Ok(()) => d.has_marker = true,
            Err(e) => {
                warning = Some(format!("could not write {MARKER_NAME} ({e}); the drive will be recognised by its fingerprint instead"))
            }
        }
    } else if marker_ok {
        d.has_marker = true;
    }
    store.put_drive(d.clone())?;
    Ok((d, warning))
}

/// The catalogued drives connected now (ID → volume), and every match.
pub fn connected(store: &Store) -> Result<(HashMap<String, Volume>, Vec<Match>)> {
    let vols = list()?;
    let mut matches = identify(&vols, &store.drives());
    let mut online = HashMap::new();
    for m in &matches {
        if let Some(d) = &m.drive {
            online.insert(d.id.clone(), m.volume.clone());
        }
    }
    // Folders on this computer's own disk are online whenever they exist.
    let host = hostname();
    for d in store.drives() {
        if d.folder.is_empty() || !on_this_computer(&d, &host) || !Path::new(&d.folder).is_dir() {
            continue;
        }
        let v = folder_volume_in(&vols, &d.folder);
        online.insert(d.id.clone(), v.clone());
        matches.push(Match { volume: v, drive: Some(d), by: "folder", marker: None, clone: false });
    }
    Ok((online, matches))
}

/// Updates when and where each connected drive was last seen.
pub fn touch_connected(store: &Store, matches: &[Match]) {
    for m in matches {
        if let Some(d) = &m.drive {
            let _ = store.update_drive(&d.id, |dd| apply_volume(dd, &m.volume));
        }
    }
}

/// The connected volume whose mount point contains p (longest wins).
pub fn resolve_mount(p: &Path) -> Result<Volume> {
    let abs = std::path::absolute(p)?;
    let abs = abs.to_string_lossy();
    list()?
        .into_iter()
        .filter(|v| path_has_prefix(&abs, &v.mount_point))
        .max_by_key(|v| v.mount_point.len())
        .ok_or_else(|| anyhow!("no mounted volume contains {abs}"))
}

pub fn path_has_prefix(p: &str, prefix: &str) -> bool {
    let (p, prefix) = if sys::CASE_INSENSITIVE { (p.to_lowercase(), prefix.to_lowercase()) } else { (p.to_string(), prefix.to_string()) };
    if p == prefix {
        return true;
    }
    let sep = std::path::MAIN_SEPARATOR;
    let prefix = if prefix.ends_with(sep) { prefix } else { format!("{prefix}{sep}") };
    p.starts_with(&prefix)
}

// ---------- folders on this computer ----------

/// The computer's name.
pub fn hostname() -> String {
    sys::hostname()
}

/// The home folder, with links resolved.
pub fn home_dir() -> Result<PathBuf> {
    let h = dirs::home_dir().ok_or_else(|| anyhow!("the home folder is not known"))?;
    Ok(std::fs::canonicalize(&h).map(strip_verbatim).unwrap_or(h))
}

/// Windows' canonicalize returns \\?\C:\…; keep paths as people write them.
fn strip_verbatim(p: PathBuf) -> PathBuf {
    let s = p.to_string_lossy();
    match s.strip_prefix(r"\\?\") {
        Some(rest) if !rest.starts_with("UNC") => PathBuf::from(rest),
        _ => p,
    }
}

/// Expands "~" and makes the path absolute.
pub fn expand_path(p: &str) -> Result<PathBuf> {
    let p = p.trim();
    if p.is_empty() {
        bail!("no folder given");
    }
    let p = if p == "~" || p.starts_with("~/") || p.starts_with("~\\") {
        dirs::home_dir().ok_or_else(|| anyhow!("no home folder"))?.join(&p[p.len().min(2)..])
    } else {
        PathBuf::from(p)
    };
    Ok(std::path::absolute(p)?)
}

/// A folder that may be catalogued from this computer's own disk: the home
/// folder or a folder inside it.
pub fn safe_folder(p: &str) -> Result<PathBuf> {
    let abs = expand_path(p)?;
    let abs = strip_verbatim(std::fs::canonicalize(&abs)?);
    if !abs.is_dir() {
        bail!("{} is not a folder", abs.display());
    }
    let home = home_dir()?;
    if !path_has_prefix(&abs.to_string_lossy(), &home.to_string_lossy()) {
        bail!(
            "{} is on this computer's own disk but outside your home folder ({}); only the home folder and folders inside it can be catalogued there",
            abs.display(),
            home.display()
        );
    }
    Ok(abs)
}

/// Part of this computer itself: the system volume, or the one holding the home folder.
pub fn own_disk(v: &Volume) -> bool {
    if v.system {
        return true;
    }
    if v.removable || v.mount_point.is_empty() {
        return false;
    }
    home_dir().is_ok_and(|h| path_has_prefix(&h.to_string_lossy(), &v.mount_point))
}

/// The home folder of this computer is catalogued (as a folder "drive").
pub fn home_catalogued(store: &Store) -> bool {
    let Ok(home) = home_dir() else { return true }; // nothing to offer
    let host = hostname();
    let same = |a: &Path, b: &Path| {
        if cfg!(any(windows, target_os = "macos")) {
            a.to_string_lossy().eq_ignore_ascii_case(&b.to_string_lossy())
        } else {
            a == b
        }
    };
    store.drives().iter().any(|d| !d.folder.is_empty() && on_this_computer(d, &host) && same(Path::new(&d.folder), &home))
}

fn on_this_computer(d: &Drive, host: &str) -> bool {
    d.host.is_empty() || host.is_empty() || d.host.eq_ignore_ascii_case(host)
}

/// The volume a folder is on, named after the folder.
pub fn folder_volume(folder: &str) -> Volume {
    folder_volume_in(&list().unwrap_or_default(), folder)
}

fn folder_volume_in(vols: &[Volume], folder: &str) -> Volume {
    let mut v = vols
        .iter()
        .filter(|v| path_has_prefix(folder, &v.mount_point))
        .max_by_key(|v| v.mount_point.len())
        .cloned()
        .unwrap_or(Volume { system: true, ..Default::default() });
    v.mount_point = folder.to_string();
    v.label = Path::new(folder).file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
    v
}

fn same_path(a: &str, b: &str) -> bool {
    let (a, b) = (a.trim_end_matches(['/', '\\']), b.trim_end_matches(['/', '\\']));
    if sys::CASE_INSENSITIVE {
        a.eq_ignore_ascii_case(b)
    } else {
        a == b
    }
}

/// "This computer (host)" for the home folder, else the folder's name (host).
pub fn default_folder_label(folder: &Path) -> String {
    let host = hostname();
    let is_home = home_dir().is_ok_and(|h| same_path(&h.to_string_lossy(), &folder.to_string_lossy()));
    let mut name = if is_home {
        "This computer".to_string()
    } else {
        folder.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default()
    };
    if !host.is_empty() {
        name += &format!(" ({host})");
    }
    name
}

/// Catalogues a folder on this computer's own disk; nothing is written there.
pub fn add_folder(store: &Store, p: &str, label: &str) -> Result<Drive> {
    let abs = safe_folder(p)?;
    let abs_s = abs.to_string_lossy().into_owned();
    let host = hostname();
    let mut d = store
        .drives()
        .into_iter()
        .find(|k| !k.folder.is_empty() && on_this_computer(k, &host) && same_path(&k.folder, &abs_s))
        .unwrap_or_else(|| Drive { id: new_id(), created_at: GoTime::now(), ..Default::default() });
    d.folder = abs_s.clone();
    d.host = host;
    if !label.trim().is_empty() {
        d.label = label.trim().to_string();
    }
    if d.label.is_empty() {
        d.label = default_folder_label(&abs);
    }
    let vols = list().unwrap_or_default();
    apply_volume(&mut d, &folder_volume_in(&vols, &abs_s));
    d.has_marker = false;
    store.put_drive(d.clone())?;
    Ok(d)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn os_partitions_are_hidden() {
        let v = |mp: &str, label: &str, fs: &str, cap: u64, removable: bool| Volume {
            mount_point: mp.into(),
            label: label.into(),
            fs_type: fs.into(),
            capacity: cap,
            removable,
            ..Default::default()
        };
        assert!(is_os_partition(&v("/boot/efi", "", "vfat", 1 << 29, false)));
        assert!(is_os_partition(&v("/media/x/kubuntu_boot", "kubuntu_boot", "ext4", 1 << 30, false)));
        assert!(is_os_partition(&v("/media/x/ESP", "", "vfat", 300 << 20, false)));
        assert!(!is_os_partition(&v("/media/x/CARD", "CARD", "vfat", 300 << 20, true)));
        assert!(!is_os_partition(&v("/media/x/Photos", "Photos", "exfat", 2 << 40, false)));
    }

    #[test]
    fn marker_and_fingerprint() {
        let dir = tempfile::tempdir().unwrap();
        write_marker(
            dir.path(),
            Marker { id: "abcd1234abcd1234".into(), label: "WD".into(), created: GoTime::default(), tool: String::new() },
        )
        .unwrap();
        let m = read_marker(dir.path()).unwrap();
        assert_eq!(m.id, "abcd1234abcd1234");
        assert_eq!(m.tool, "Drive Atlas");
        let vol =
            Volume { mount_point: dir.path().to_string_lossy().into(), uuid: "1234-ABCD".into(), capacity: 1000, ..Default::default() };
        let d = Drive { id: "abcd1234abcd1234".into(), label: "WD".into(), ..Default::default() };
        let other = Drive { id: "ffff".into(), uuid: "1234-abcd".into(), capacity: 1005, ..Default::default() };
        let ms = identify(std::slice::from_ref(&vol), &[d.clone(), other.clone()]);
        assert_eq!(ms[0].by, "marker");
        std::fs::remove_file(dir.path().join(MARKER_NAME)).unwrap();
        let ms = identify(&[vol], &[d, other]);
        assert_eq!((ms[0].by, ms[0].drive.as_ref().unwrap().id.as_str()), ("fingerprint", "ffff"));
    }

    #[test]
    fn legacy_marker_is_renamed() {
        let dir = tempfile::tempdir().unwrap();
        std::fs::write(dir.path().join(LEGACY_MARKER_NAME), r#"{"id":"0123456789abcdef","created":"2025-01-01T00:00:00Z","tool":"kart"}"#)
            .unwrap();
        assert_eq!(read_marker(dir.path()).unwrap().id, "0123456789abcdef");
        assert!(dir.path().join(MARKER_NAME).exists());
    }
}

/// A change in the set of connected volumes.
#[derive(Clone, Debug)]
pub struct Event {
    pub connected: bool,
    pub volume: Volume,
}

/// Notices drives being plugged in and out by comparing lists.
#[derive(Default)]
pub struct Watcher {
    prev: Option<HashMap<String, Volume>>,
}

impl Watcher {
    /// The events since the previous call (the first call only records the state).
    pub fn poll(&mut self) -> Result<(Vec<Event>, Vec<Volume>)> {
        let vols = list()?;
        let cur: HashMap<String, Volume> = vols.iter().map(|v| (format!("{}|{}", v.mount_point, v.uuid), v.clone())).collect();
        let mut evs = Vec::new();
        if let Some(prev) = &self.prev {
            evs.extend(cur.iter().filter(|(k, _)| !prev.contains_key(*k)).map(|(_, v)| Event { connected: true, volume: v.clone() }));
            evs.extend(prev.iter().filter(|(k, _)| !cur.contains_key(*k)).map(|(_, v)| Event { connected: false, volume: v.clone() }));
        }
        self.prev = Some(cur);
        Ok((evs, vols))
    }
}
