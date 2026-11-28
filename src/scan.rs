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

/// Where a scan is: called now and then while it runs.
#[derive(Clone, Debug, Default)]
pub struct Progress {
    /// "walk" (listing and reading files) or "thumbs" (making previews).
    pub phase: &'static str,
    pub files: u64,
    pub bytes: u64,
    /// The file being read now.
    pub path: String,
    pub thumbs: u64,
    pub thumbs_total: u64,
    /// About how many bytes the scan will read in all (the used space of the
    /// drive, or what the last scan found), when it can be told.
    pub estimate: Option<u64>,
    pub elapsed: Duration,
}

impl Progress {
    /// Percent done, never 100 before the end.
    pub fn percent(&self) -> Option<u8> {
        if self.phase == "thumbs" {
            return (self.thumbs_total > 0).then(|| (100 * self.thumbs / self.thumbs_total).min(99) as u8);
        }
        self.estimate.filter(|e| *e > 0).map(|e| (100 * self.bytes / e).min(99) as u8)
    }
    /// Files per second and megabytes per second so far.
    pub fn speed(&self) -> (f64, f64) {
        let s = self.elapsed.as_secs_f64().max(0.001);
        (self.files as f64 / s, self.bytes as f64 / 1048576.0 / s)
    }
    /// One line for people: "45% · Photos/2024/Trip · 1 234 files, 3.2 GB · 850 files/s, 120 MB/s".
    pub fn line(&self) -> String {
        let pct = self.percent().map(|p| format!("{p}% · ")).unwrap_or_default();
        if self.phase == "thumbs" {
            return format!("{pct}previews {}/{}", self.thumbs, self.thumbs_total);
        }
        let (fps, mbs) = self.speed();
        let dir = self.path.rsplit_once('/').map(|(d, _)| d).unwrap_or("/");
        format!(
            "{pct}{dir} · {} files, {} · {:.0} files/s, {:.0} MB/s",
            crate::format::int(self.files as i64),
            crate::format::usize_fmt(self.bytes),
            fps,
            mbs
        )
    }
}

pub type ProgressFn<'a> = dyn FnMut(&Progress) + 'a;

/// Which previews are kept in the catalog.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum ThumbMode {
    /// File list only.
    None,
    /// One cover picture per folder (a few MB).
    #[default]
    Cover,
    /// A small preview of every photo (~15 KB each).
    All,
    /// A large preview of every photo (1024 px), to view photos while unplugged.
    Large,
}

impl ThumbMode {
    pub fn parse(s: &str) -> Option<ThumbMode> {
        Some(match s {
            "none" => ThumbMode::None,
            "cover" | "" => ThumbMode::Cover,
            "all" => ThumbMode::All,
            "large" => ThumbMode::Large,
            _ => return None,
        })
    }
    pub fn as_str(self) -> &'static str {
        match self {
            ThumbMode::None => "none",
            ThumbMode::Cover => "cover",
            ThumbMode::All => "all",
            ThumbMode::Large => "large",
        }
    }
}

#[derive(Default)]
pub struct Options<'a> {
    /// None: keep what the drive was added with.
    pub thumbs: Option<ThumbMode>,
    /// Long side of previews in pixels (default 256, 1024 for Large).
    pub thumb_size: u32,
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
    pub thumbs: u64,
    pub errors: u64,
    pub first_errors: Vec<String>,
    pub duration: Duration,
    pub root: PathBuf,
    /// The drive went away while previews were made: they continue next time.
    pub unfinished: bool,
    /// Files changed by another program since their folder store was written.
    pub changed: Vec<crate::folderstore::Conflict>,
}

fn unix(t: std::io::Result<SystemTime>) -> i64 {
    t.ok().and_then(|t| t.duration_since(UNIX_EPOCH).ok()).map(|d| d.as_secs() as i64).unwrap_or(0)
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
pub fn scan_drive(store: &Store, d: &Drive, mount: &Path, sub: &str, mut opt: Options) -> Result<ScanResult> {
    let start = Instant::now();
    let mode = opt.thumbs.or_else(|| ThumbMode::parse(&d.thumb_mode)).unwrap_or_default();
    let regen = !d.thumb_mode.is_empty() && d.thumb_mode != mode.as_str() && mode != ThumbMode::None;
    let thumb_size = match (opt.thumb_size, mode) {
        (0, ThumbMode::Large) => 1024,
        (0, _) => 256,
        (n, _) => n,
    };
    let sub = sub.replace('\\', "/").trim_matches('/').to_string();
    let root = if sub.is_empty() { mount.to_path_buf() } else { mount.join(&sub) };
    let meta = fs::metadata(&root)?;
    if !meta.is_dir() {
        bail!("{} is not a folder", root.display());
    }
    let mut res = ScanResult { root: root.clone(), ..Default::default() };

    let old = store.entries(&d.id)?;
    let prev: HashMap<&str, &Entry> = if d.scan_root == sub { old.iter().map(|e| (e.path.as_str(), e)).collect() } else { HashMap::new() };
    let root_dev = device_id(&meta);
    // Still the same disk at the mount point (an unplugged drive leaves an empty folder, or none).
    let still_there = || fs::metadata(&root).map(|m| device_id(&m) == root_dev).unwrap_or(false);
    let own_dir = fs::canonicalize(&store.home).unwrap_or_else(|_| store.home.clone());

    let estimate = estimate_bytes(d, mount, &sub, &old);
    // Marked until the scan has finished: an interrupted scan continues next time.
    store.update_drive(&d.id, |dd| dd.scan_unfinished = true)?;
    let mut last_save = Instant::now();
    let mut gone = false;

    let mut entries: Vec<Entry> = Vec::new();
    let mut photos_by_dir: std::collections::BTreeMap<String, Vec<usize>> = Default::default();
    // The first file is reported at once, then a few times a second.
    let mut last = Instant::now().checked_sub(Duration::from_secs(1)).unwrap_or_else(Instant::now);
    let mut stack: Vec<(PathBuf, String)> = vec![(root.clone(), String::new())];
    while let Some((dir, rel_dir)) = stack.pop() {
        let rd = match fs::read_dir(&dir) {
            Ok(rd) => rd,
            Err(e) => {
                note_error(&mut res, &dir, &e);
                if !still_there() {
                    gone = true; // the drive was unplugged
                    break;
                }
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
            let rel = if rel_dir.is_empty() { name.clone() } else { format!("{rel_dir}/{name}") };
            let mut e = Entry { path: rel.clone(), mod_time: unix(info.modified()), created: unix(info.created()), ..Default::default() };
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
            if media::decodable(&e.ext()) {
                photos_by_dir.entry(e.dir().to_string()).or_default().push(entries.len());
            }
            entries.push(e);
            if last.elapsed() > Duration::from_millis(150) {
                last = Instant::now();
                if let Some(f) = opt.progress.as_mut() {
                    let p = Progress {
                        phase: "walk",
                        files: res.files,
                        bytes: res.bytes,
                        path: rel.clone(),
                        estimate,
                        elapsed: start.elapsed(),
                        ..Default::default()
                    };
                    f(&p);
                }
            }
        }
        // Now and then keep what is known so far, so little is lost if the
        // program is closed or the drive pulled out.
        if last_save.elapsed() > Duration::from_secs(120) {
            last_save = Instant::now();
            let _ = store.save_entries(&d.id, merged(&entries, &old, d.scan_root == sub));
        }
    }
    if gone || !still_there() {
        let n = res.files;
        store.save_entries(&d.id, merged(&entries, &old, d.scan_root == sub))?;
        store.update_drive(&d.id, |dd| dd.last_seen = GoTime::now())?;
        bail!(
            "{} was disconnected during the scan: {} files read so far are kept; the scan continues the next time it is connected",
            d.label,
            crate::format::int(n as i64)
        );
    }

    // Ratings, labels and words from XMP sidecars (Lightroom & co) and from
    // folder stores that travelled with their folders.
    crate::cull::read_sidecars(&root, &mut entries);
    res.changed = crate::folderstore::import(&root, &mut entries);

    if mode != ThumbMode::None {
        if regen {
            entries.iter_mut().for_each(|e| e.thumb = false);
            let _ = fs::remove_dir_all(store.home.join("thumbs").join(&d.id));
        }
        let base = Progress { phase: "thumbs", files: res.files, bytes: res.bytes, estimate, ..Default::default() };
        res.thumbs =
            make_thumbs(store, &d.id, &root, &mut entries, &photos_by_dir, mode, thumb_size, &base, start, opt.progress.as_deref_mut());
    }
    // Pulled out while previews were made: the file list is complete, the
    // previews continue next time.
    let finished = still_there();
    // Folder store files were read above; they aren't shown as files.
    entries.retain(|e| e.is_dir || !crate::folderstore::is_store(e.name()));
    let (count, total) = entries.iter().filter(|e| !e.is_dir).fold((0i64, 0u64), |(n, b), e| (n + 1, b + e.size as u64));
    store.save_entries(&d.id, entries)?;
    store.update_drive(&d.id, |dd| {
        dd.last_scan = GoTime::now();
        dd.last_seen = GoTime::now();
        dd.file_count = count;
        dd.total_bytes = total;
        dd.scan_root = sub.clone();
        dd.thumb_mode = mode.as_str().into();
        dd.scan_unfinished = !finished;
    })?;
    res.unfinished = !finished;
    res.duration = start.elapsed();
    Ok(res)
}

/// This scan's entries, and the last scan's for what it hasn't reached.
fn merged(new: &[Entry], old: &[Entry], same_root: bool) -> Vec<Entry> {
    let mut out = new.to_vec();
    if same_root {
        let seen: std::collections::HashSet<&str> = new.iter().map(|e| e.path.as_str()).collect();
        out.extend(old.iter().filter(|e| !seen.contains(e.path.as_str())).cloned());
    }
    out.sort_by(|a, b| a.path.cmp(&b.path));
    out
}

/// About how many bytes a scan will read: what the last scan of the same
/// folder found, or for a first scan of a whole drive its used space.
pub fn estimate_bytes(d: &Drive, mount: &Path, sub: &str, old: &[Entry]) -> Option<u64> {
    let before: u64 = if d.scan_root == sub { old.iter().filter(|e| !e.is_dir).map(|e| e.size.max(0) as u64).sum() } else { 0 };
    if before > 0 {
        return Some(before);
    }
    if d.folder.is_empty() && sub.is_empty() {
        let vols = crate::drives::list().unwrap_or_default();
        // Only a drive mounted right there: a folder inside a bigger disk can't be told by its disk.
        if let Some(v) = vols.iter().find(|v| Path::new(&v.mount_point) == mount) {
            if v.capacity > v.free {
                return Some(v.capacity - v.free);
            }
        }
    }
    None
}

/// (entry index, got its own preview, (fingerprint, colour words)).
type ThumbResult = (usize, bool, Option<(String, String)>);

/// Makes the folder covers (the middle photo of each folder) and, in All
/// and Large mode, a preview of every photo, on several threads. Also fills
/// in each photo's fingerprint and colour words.
#[allow(clippy::too_many_arguments)] // private; one call site
fn make_thumbs(
    store: &Store,
    drive_id: &str,
    root: &Path,
    entries: &mut [Entry],
    photos_by_dir: &std::collections::BTreeMap<String, Vec<usize>>,
    mode: ThumbMode,
    size: u32,
    base: &Progress,
    start: Instant,
    mut progress: Option<&mut ProgressFn<'_>>,
) -> u64 {
    use crate::catalog::has_thumb;
    // (entry index, destination, is a folder cover)
    let mut jobs: Vec<(usize, PathBuf, bool)> = Vec::new();
    for (dir, idxs) in photos_by_dir {
        let mut idxs = idxs.clone();
        idxs.sort_by(|a, b| entries[*a].path.cmp(&entries[*b].path));
        let cover = idxs[idxs.len() / 2];
        let dest = store.folder_cover_path(drive_id, dir);
        if !has_thumb(&dest) {
            jobs.push((cover, dest, true));
        }
        if matches!(mode, ThumbMode::All | ThumbMode::Large) {
            for i in idxs {
                let dest = store.thumb_path(drive_id, &entries[i].path);
                if !(entries[i].thumb && has_thumb(&dest)) {
                    jobs.push((i, dest, false));
                }
            }
        }
    }
    if jobs.is_empty() || fs::create_dir_all(store.home.join("thumbs").join(drive_id)).is_err() {
        return 0;
    }
    let next = std::sync::atomic::AtomicUsize::new(0);
    let made = std::sync::atomic::AtomicU64::new(0);
    let results: std::sync::Mutex<Vec<ThumbResult>> = Default::default();
    let workers = std::thread::available_parallelism().map(|n| n.get()).unwrap_or(2).min(8);
    let snapshot: Vec<(String, String)> = entries.iter().map(|e| (e.path.clone(), e.ext())).collect();
    let total = jobs.len() as u64;
    std::thread::scope(|s| {
        for _ in 0..workers {
            s.spawn(|| loop {
                let k = next.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                let Some((i, dest, cover)) = jobs.get(k) else { break };
                let (path, ext) = &snapshot[*i];
                let src = root.join(path);
                if let Ok(t) = media::thumbnail(&src, ext, size) {
                    let ok = fs::write(dest, &t.jpeg).is_ok();
                    if ok {
                        made.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                    }
                    let info = Some((media::format_fingerprint(t.fingerprint), t.tags.join(" ")));
                    results.lock().unwrap().push((*i, ok && !*cover, info));
                }
            });
        }
        if let Some(f) = progress.as_mut() {
            while next.load(std::sync::atomic::Ordering::Relaxed) < jobs.len() {
                let p = Progress {
                    thumbs: made.load(std::sync::atomic::Ordering::Relaxed),
                    thumbs_total: total,
                    elapsed: start.elapsed(),
                    ..base.clone()
                };
                f(&p);
                std::thread::sleep(Duration::from_millis(200));
            }
        }
    });
    for (i, thumb, info) in results.into_inner().unwrap() {
        if thumb {
            entries[i].thumb = true;
        }
        if let Some((ph, tags)) = info {
            entries[i].phash = ph;
            let old = entries[i].tags.clone();
            entries[i].tags = media::merge_tags([old.split_whitespace().collect(), tags.split_whitespace().collect()]);
        }
    }
    made.into_inner()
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
        fs::write(drive.path().join("DCIM/100/IMG_1.JPG"), b"not really a jpeg").unwrap();
        fs::write(drive.path().join("notes.txt"), b"hello").unwrap();
        fs::write(drive.path().join(".DS_Store"), b"x").unwrap();
        fs::write(drive.path().join(MARKER_NAME), b"{}").unwrap();
        let d = Drive { id: "d1".into(), label: "Card".into(), ..Default::default() };
        st.put_drive(d.clone()).unwrap();
        let r = scan_drive(&st, &d, drive.path(), "", Options { hash: HashMode::Quick, ..Default::default() }).unwrap();
        assert_eq!((r.files, r.dirs), (2, 2));
        let es = st.entries("d1").unwrap();
        let paths: Vec<&str> = es.iter().map(|e| e.path.as_str()).collect();
        assert_eq!(paths, ["DCIM", "DCIM/100", "DCIM/100/IMG_1.JPG", "notes.txt"]);
        let txt = es.iter().find(|e| e.path == "notes.txt").unwrap();
        assert!(txt.quick_hash.starts_with('q') && txt.mod_time > 0);
        // A rating set earlier survives a rescan.
        let mut changed: Vec<Entry> = es.iter().cloned().collect();
        changed.iter_mut().find(|e| e.path == "notes.txt").unwrap().rating = 4;
        st.save_entries("d1", changed).unwrap();
        scan_drive(&st, &d, drive.path(), "", Options::default()).unwrap();
        assert_eq!(st.entries("d1").unwrap().iter().find(|e| e.path == "notes.txt").unwrap().rating, 4);
        let dd = st.drive("d1").unwrap();
        assert_eq!((dd.file_count, dd.total_bytes), (2, 22));
    }

    #[test]
    fn folder_store_travels_with_the_folder() {
        let cat = tempfile::tempdir().unwrap();
        let drive = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        fs::create_dir_all(drive.path().join("Shoot")).unwrap();
        fs::write(drive.path().join("Shoot/a.txt"), b"hello").unwrap();
        let mtime = fs::metadata(drive.path().join("Shoot/a.txt")).unwrap().modified().unwrap();
        let mt = mtime.duration_since(UNIX_EPOCH).unwrap().as_secs();
        let store = format!(r#"{{"tool":"Drive Atlas","version":1,"files":{{"a.txt":{{"size":5,"mtime":{mt},"rating":3}}}}}}"#);
        fs::write(drive.path().join("Shoot").join(crate::folderstore::NAME), store).unwrap();
        let d = Drive { id: "d1".into(), label: "Disk".into(), ..Default::default() };
        st.put_drive(d.clone()).unwrap();
        scan_drive(&st, &d, drive.path(), "", Options::default()).unwrap();
        let es = st.entries("d1").unwrap();
        assert!(es.iter().all(|e| !crate::folderstore::is_store(e.name())), "the store file isn't shown");
        assert_eq!(es.iter().find(|e| e.path == "Shoot/a.txt").unwrap().rating, 3);
    }

    #[test]
    fn an_interrupted_scan_keeps_what_it_had_and_continues() {
        let cat = tempfile::tempdir().unwrap();
        let drive = tempfile::tempdir().unwrap();
        let root = drive.path().join("disk");
        let st = Store::open(cat.path()).unwrap();
        for d in ["A", "B", "C"] {
            fs::create_dir_all(root.join(d)).unwrap();
            fs::write(root.join(d).join("f.txt"), d).unwrap();
        }
        let d = Drive { id: "d1".into(), label: "Disk".into(), ..Default::default() };
        st.put_drive(d.clone()).unwrap();
        scan_drive(&st, &d, &root, "", Options::default()).unwrap();
        assert!(!st.drive("d1").unwrap().scan_unfinished);
        // Unplugged right after the first file.
        let r2 = root.clone();
        let mut pulled = move |p: &Progress| {
            assert_eq!(p.phase, "walk");
            let _ = fs::remove_dir_all(&r2);
        };
        let d = st.drive("d1").unwrap();
        let err = scan_drive(&st, &d, &root, "", Options { progress: Some(&mut pulled), ..Default::default() }).unwrap_err();
        assert!(err.to_string().contains("continues the next time"), "{err}");
        let dd = st.drive("d1").unwrap();
        assert!(dd.scan_unfinished);
        assert_eq!(st.entries("d1").unwrap().iter().filter(|e| !e.is_dir).count(), 3, "nothing catalogued is lost");
        // Plugged in again: the scan finishes.
        for d in ["A", "B", "C"] {
            fs::create_dir_all(root.join(d)).unwrap();
            fs::write(root.join(d).join("f.txt"), d).unwrap();
        }
        scan_drive(&st, &dd, &root, "", Options::default()).unwrap();
        assert!(!st.drive("d1").unwrap().scan_unfinished);
    }

    #[test]
    fn progress_tells_percent_and_speed() {
        let p = Progress {
            phase: "walk",
            files: 100,
            bytes: 50_000_000,
            path: "Photos/2024/a.jpg".into(),
            estimate: Some(200_000_000),
            elapsed: Duration::from_secs(2),
            ..Default::default()
        };
        assert_eq!(p.percent(), Some(25));
        assert_eq!(p.line(), "25% · Photos/2024 · 100 files, 47.7 MB · 50 files/s, 24 MB/s");
        let t = Progress { phase: "thumbs", thumbs: 5, thumbs_total: 10, ..p };
        assert_eq!(t.line(), "50% · previews 5/10");
    }
}
