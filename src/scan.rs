//! Scanning a drive: every file and folder with size, modified and created
//! dates, and for photos the capture date and camera. Unchanged files keep
//! what an earlier scan learned (hashes, previews, picture words, ratings).

use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use anyhow::{bail, Result};

use crate::catalog::{Drive, Entry, Store};
use crate::drives::{LEGACY_MARKER_NAME, MARKER_NAME};
use crate::gotime::GoTime;
use crate::{hash, media};

/// Names that are never catalogued: system bookkeeping, trash, our own files.
const SKIP_NAMES: &[&str] = &[
    MARKER_NAME,
    LEGACY_MARKER_NAME,
    ".drive-atlas.json",
    ".kartoteka.json",
    "$RECYCLE.BIN",
    "System Volume Information",
    ".Trashes",
    ".Spotlight-V100",
    ".fseventsd",
    ".TemporaryItems",
    ".DocumentRevisions-V100",
    "lost+found",
    ".DS_Store",
    "Thumbs.db",
    "desktop.ini",
    "$Extend",
    "pagefile.sys",
    "hiberfil.sys",
    "swapfile.sys",
    ".AppleDouble",
    ".apdisk",
    ".drive-atlas-writetest.tmp",
    ".drive-atlas-speedtest.tmp",
];

pub fn skip_name(name: &str) -> bool {
    SKIP_NAMES.contains(&name) || name.starts_with(".Trash-") || name.starts_with("._")
}

/// Content hashes to compute while scanning.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum HashMode {
    #[default]
    None,
    Quick,
    Full,
}

/// Called with (files, bytes, current path).
pub type ProgressFn<'a> = dyn FnMut(u64, u64, &str) + 'a;

#[derive(Default)]
pub struct Options<'a> {
    pub no_exif: bool,
    pub skip_hidden: bool,
    pub hash: HashMode,
    /// Called now and then with (files, bytes, current path).
    pub progress: Option<&'a mut ProgressFn<'a>>,
}

#[derive(Debug, Default)]
pub struct ScanResult {
    pub files: u64,
    pub dirs: u64,
    pub bytes: u64,
    pub errors: u64,
    pub first_errors: Vec<String>,
    pub duration: Duration,
    pub root: PathBuf,
}

fn unix(t: std::io::Result<SystemTime>) -> i64 {
    t.ok()
        .and_then(|t| t.duration_since(UNIX_EPOCH).ok())
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

#[cfg(unix)]
fn device_id(m: &fs::Metadata) -> Option<u64> {
    use std::os::unix::fs::MetadataExt;
    Some(m.dev())
}
#[cfg(not(unix))]
fn device_id(_: &fs::Metadata) -> Option<u64> {
    None
}

/// Scans a catalogued drive mounted at `mount` (or the folder itself for a
/// folder entry). `sub` limits the scan to a sub-folder ("" = all).
pub fn scan_drive(
    store: &Store,
    d: &Drive,
    mount: &Path,
    sub: &str,
    mut opt: Options,
) -> Result<ScanResult> {
    let start = Instant::now();
    let sub = sub.replace('\\', "/").trim_matches('/').to_string();
    let root = if sub.is_empty() {
        mount.to_path_buf()
    } else {
        mount.join(&sub)
    };
    let meta = fs::metadata(&root)?;
    if !meta.is_dir() {
        bail!("{} is not a folder", root.display());
    }
    let mut res = ScanResult {
        root: root.clone(),
        ..Default::default()
    };

    let old = store.entries(&d.id)?;
    let prev: HashMap<&str, &Entry> = if d.scan_root == sub {
        old.iter().map(|e| (e.path.as_str(), e)).collect()
    } else {
        HashMap::new()
    };
    let root_dev = device_id(&meta);
    let own_dir = fs::canonicalize(&store.home).unwrap_or_else(|_| store.home.clone());

    let mut entries: Vec<Entry> = Vec::new();
    let mut last = Instant::now();
    let mut stack: Vec<(PathBuf, String)> = vec![(root.clone(), String::new())];
    while let Some((dir, rel_dir)) = stack.pop() {
        let rd = match fs::read_dir(&dir) {
            Ok(rd) => rd,
            Err(e) => {
                note_error(&mut res, &dir, &e);
                continue;
            }
        };
        for de in rd {
            let de = match de {
                Ok(de) => de,
                Err(e) => {
                    note_error(&mut res, &dir, &e);
                    continue;
                }
            };
            let name = de.file_name().to_string_lossy().into_owned();
            if skip_name(&name) || (opt.skip_hidden && name.starts_with('.')) {
                continue;
            }
            let ft = match de.file_type() {
                Ok(t) => t,
                Err(_) => continue,
            };
            if ft.is_symlink() {
                continue; // links may point off the drive
            }
            let p = de.path();
            let info = match de.metadata() {
                Ok(m) => m,
                Err(e) => {
                    note_error(&mut res, &p, &e);
                    continue;
                }
            };
            let rel = if rel_dir.is_empty() {
                name.clone()
            } else {
                format!("{rel_dir}/{name}")
            };
            let mut e = Entry {
                path: rel.clone(),
                mod_time: unix(info.modified()),
                created: unix(info.created()),
                ..Default::default()
            };
            if ft.is_dir() {
                if fs::canonicalize(&p).is_ok_and(|c| c == own_dir) {
                    continue; // the catalog itself
                }
                if let (Some(a), Some(b)) = (root_dev, device_id(&info)) {
                    if a != b {
                        continue; // another file system mounted inside this one
                    }
                }
                e.is_dir = true;
                res.dirs += 1;
                entries.push(e);
                stack.push((p, rel));
                continue;
            }
            if !ft.is_file() {
                continue;
            }
            e.size = info.len() as i64;
            if let Some(pe) = prev.get(rel.as_str()) {
                if pe.size == e.size && pe.mod_time == e.mod_time {
                    e.quick_hash = pe.quick_hash.clone();
                    e.hash = pe.hash.clone();
                    e.taken = pe.taken;
                    e.camera = pe.camera.clone();
                    e.thumb = pe.thumb;
                    e.phash = pe.phash.clone();
                    e.tags = pe.tags.clone();
                }
                // Ratings come from XMP sidecars, which this version doesn't read
                // yet: keep the ones already in the catalog.
                e.rating = pe.rating;
                e.label = pe.label.clone();
                e.xmp_pending = pe.xmp_pending;
            }
            if opt.hash != HashMode::None && e.quick_hash.is_empty() && e.size > 0 {
                if let Ok(h) = hash::quick_hash(&p, e.size as u64) {
                    e.quick_hash = h;
                }
            }
            if opt.hash == HashMode::Full && e.hash.is_empty() && e.size > 0 {
                if let Ok(h) = hash::full_hash(&p) {
                    e.hash = h;
                }
            }
            if !opt.no_exif && e.taken == 0 && e.camera.is_empty() && media::is_photo(&e.ext()) {
                if let Some(m) = media::read_meta(&p) {
                    e.taken = m.taken;
                    e.camera = m.camera();
                }
            }
            res.files += 1;
            res.bytes += e.size as u64;
            entries.push(e);
            if last.elapsed() > Duration::from_millis(150) {
                last = Instant::now();
                if let Some(f) = opt.progress.as_mut() {
                    f(res.files, res.bytes, &rel);
                }
            }
        }
    }

    let (count, total) = entries
        .iter()
        .filter(|e| !e.is_dir)
        .fold((0i64, 0u64), |(n, b), e| (n + 1, b + e.size as u64));
    store.save_entries(&d.id, entries)?;
    store.update_drive(&d.id, |dd| {
        dd.last_scan = GoTime::now();
        dd.last_seen = GoTime::now();
        dd.file_count = count;
        dd.total_bytes = total;
        dd.scan_root = sub.clone();
        if dd.thumb_mode.is_empty() {
            dd.thumb_mode = "cover".into();
        }
    })?;
    res.duration = start.elapsed();
    Ok(res)
}

fn note_error(res: &mut ScanResult, p: &Path, e: &std::io::Error) {
    res.errors += 1;
    if res.first_errors.len() < 10 {
        res.first_errors.push(format!("{}: {e}", p.display()));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn scans_and_keeps_known_details() {
        let cat = tempfile::tempdir().unwrap();
        let drive = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        fs::create_dir_all(drive.path().join("DCIM/100")).unwrap();
        fs::write(
            drive.path().join("DCIM/100/IMG_1.JPG"),
            b"not really a jpeg",
        )
        .unwrap();
        fs::write(drive.path().join("notes.txt"), b"hello").unwrap();
        fs::write(drive.path().join(".DS_Store"), b"x").unwrap();
        fs::write(drive.path().join(MARKER_NAME), b"{}").unwrap();
        let d = Drive {
            id: "d1".into(),
            label: "Card".into(),
            ..Default::default()
        };
        st.put_drive(d.clone()).unwrap();
        let r = scan_drive(
            &st,
            &d,
            drive.path(),
            "",
            Options {
                hash: HashMode::Quick,
                ..Default::default()
            },
        )
        .unwrap();
        assert_eq!((r.files, r.dirs), (2, 2));
        let es = st.entries("d1").unwrap();
        let paths: Vec<&str> = es.iter().map(|e| e.path.as_str()).collect();
        assert_eq!(
            paths,
            ["DCIM", "DCIM/100", "DCIM/100/IMG_1.JPG", "notes.txt"]
        );
        let txt = es.iter().find(|e| e.path == "notes.txt").unwrap();
        assert!(txt.quick_hash.starts_with('q') && txt.mod_time > 0);
        // A rating set earlier survives a rescan.
        let mut changed: Vec<Entry> = es.iter().cloned().collect();
        changed
            .iter_mut()
            .find(|e| e.path == "notes.txt")
            .unwrap()
            .rating = 4;
        st.save_entries("d1", changed).unwrap();
        scan_drive(&st, &d, drive.path(), "", Options::default()).unwrap();
        assert_eq!(
            st.entries("d1")
                .unwrap()
                .iter()
                .find(|e| e.path == "notes.txt")
                .unwrap()
                .rating,
            4
        );
        let dd = st.drive("d1").unwrap();
        assert_eq!((dd.file_count, dd.total_bytes), (2, 22));
    }
}
