//! Culling: star ratings, rejects and colour labels, saved in the catalog
//! and written to XMP sidecars that Lightroom, Capture One and darktable
//! read. Unplugged drives get their sidecars when they are next connected.
//! Every change is logged by session, so a whole session can be undone.

use std::collections::HashMap;
use std::io::{BufRead, Write};
use std::path::{Path, PathBuf};

use anyhow::{bail, Result};
use serde::{Deserialize, Serialize};

use crate::catalog::{Entry, Store};
use crate::gotime::GoTime;
use crate::{media, xmp};

#[derive(Clone, Debug, Default)]
pub struct Change {
    /// 0 none, 1–5, -1 reject.
    pub rating: Option<i32>,
    /// "" none, or one of the labels.
    pub label: Option<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct LogRecord {
    pub time: GoTime,
    pub session: String,
    pub drive: String,
    pub path: String,
    #[serde(rename = "oldRating")]
    pub old_rating: i32,
    #[serde(rename = "oldLabel")]
    pub old_label: String,
    #[serde(rename = "oldPending", default, skip_serializing_if = "std::ops::Not::not")]
    pub old_pending: bool,
    /// Written sidecar (absolute).
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub sidecar: String,
    /// Its content before ("" = it didn't exist).
    #[serde(rename = "oldXmp", default, skip_serializing_if = "Option::is_none")]
    pub old_xmp: Option<String>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub undone: bool,
}

fn log_path(store: &Store) -> PathBuf {
    store.home.join("cull-log.jsonl")
}

#[derive(Debug, Default, Serialize)]
pub struct SetResult {
    pub rating: i32,
    pub label: String,
    /// The sidecar was written now.
    pub written: bool,
    /// The drive is unplugged: written when it is connected.
    pub pending: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub sidecar: String,
}

pub fn canon_label(l: &str) -> String {
    xmp::LABELS.iter().find(|x| x.eq_ignore_ascii_case(l)).map(|x| x.to_string()).unwrap_or_default()
}

fn stem(p: &str) -> &str {
    let name_start = p.rfind('/').map(|i| i + 1).unwrap_or(0);
    match p[name_start..].rfind('.') {
        Some(i) => &p[..name_start + i],
        None => p,
    }
}

fn write_sidecar(root: &Path, e: &Entry) -> Result<(PathBuf, String)> {
    xmp::write(&root.join(&e.path), &xmp::Meta { rating: e.rating, label: e.label.clone(), keywords: None })
}

/// Rates or labels a photo (and the RAW/JPEG shot with it). `root` is the
/// drive's folder when connected.
pub fn set(store: &Store, drive_id: &str, rel: &str, root: Option<&Path>, session: &str, c: &Change) -> Result<SetResult> {
    if c.rating.is_some_and(|r| !(-1..=5).contains(&r)) {
        bail!("a rating is 0–5, or -1 for rejected");
    }
    if c.label.as_ref().is_some_and(|l| !l.is_empty() && canon_label(l).is_empty()) {
        bail!("a label is Red, Yellow, Green, Blue or Purple");
    }
    let mut list = store.entries(drive_id)?.to_vec();
    let Some(idx) = list.iter().position(|e| e.path == rel && !e.is_dir) else { bail!("no such photo in the catalog") };
    let e = &mut list[idx];
    let mut rec = LogRecord {
        time: GoTime::now(),
        session: session.into(),
        drive: drive_id.into(),
        path: rel.into(),
        old_rating: e.rating,
        old_label: e.label.clone(),
        old_pending: e.xmp_pending,
        ..Default::default()
    };
    if let Some(r) = c.rating {
        e.rating = r;
    }
    if let Some(l) = &c.label {
        e.label = canon_label(l);
    }
    let mut res = SetResult { rating: e.rating, label: e.label.clone(), ..Default::default() };
    match root {
        Some(root) => {
            let (p, old) = write_sidecar(root, e)?;
            rec.sidecar = p.to_string_lossy().into_owned();
            rec.old_xmp = Some(old);
            e.xmp_pending = false;
            res.written = true;
            res.sidecar = rec.sidecar.clone();
        }
        None => {
            e.xmp_pending = true;
            res.pending = true;
        }
    }
    let (rating, label, pending) = (e.rating, e.label.clone(), e.xmp_pending);
    let base = stem(rel).to_string();
    for (i, o) in list.iter_mut().enumerate() {
        if i != idx && !o.is_dir && stem(&o.path) == base && media::is_photo(&o.ext()) {
            (o.rating, o.label, o.xmp_pending) = (rating, label.clone(), pending);
        }
    }
    store.save_entries(drive_id, list)?;
    append_log(store, &rec)?;
    Ok(res)
}

fn append_log(store: &Store, r: &LogRecord) -> Result<()> {
    let mut f = std::fs::OpenOptions::new().create(true).append(true).open(log_path(store))?;
    serde_json::to_writer(&mut f, r)?;
    f.write_all(b"\n")?;
    Ok(())
}

fn read_log(store: &Store) -> Result<Vec<LogRecord>> {
    let f = match std::fs::File::open(log_path(store)) {
        Ok(f) => f,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => return Err(e.into()),
    };
    Ok(std::io::BufReader::new(f).lines().map_while(Result::ok).filter_map(|l| serde_json::from_str(&l).ok()).collect())
}

#[derive(Debug, Default, Serialize)]
pub struct SyncResult {
    pub written: usize,
    /// On drives still unplugged.
    pub waiting: usize,
    pub failed: usize,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub errors: Vec<String>,
}

/// Writes the sidecars that waited for their drive.
pub fn sync(store: &Store, roots: &HashMap<String, PathBuf>) -> Result<SyncResult> {
    let mut res = SyncResult::default();
    for d in store.drives() {
        let es = store.entries(&d.id)?;
        if !es.iter().any(|e| e.xmp_pending) {
            continue;
        }
        let Some(root) = roots.get(&d.id) else {
            res.waiting += es.iter().filter(|e| e.xmp_pending).count();
            continue;
        };
        let mut list = es.to_vec();
        let mut changed = false;
        for e in list.iter_mut().filter(|e| e.xmp_pending) {
            match write_sidecar(root, e) {
                Ok(_) => {
                    e.xmp_pending = false;
                    res.written += 1;
                    changed = true;
                }
                Err(err) => {
                    res.failed += 1;
                    res.errors.push(format!("{}:{}: {err}", d.label, e.path));
                }
            }
        }
        if changed {
            store.save_entries(&d.id, list)?;
        }
    }
    Ok(res)
}

#[derive(Debug, Default, Serialize)]
pub struct UndoResult {
    pub undone: usize,
    /// Sidecars on unplugged drives, not restored yet.
    pub waiting: usize,
}

/// Puts back the ratings, labels and sidecars a session changed.
pub fn undo(store: &Store, session: &str, roots: &HashMap<String, PathBuf>) -> Result<UndoResult> {
    let mut recs = read_log(store)?;
    let mut res = UndoResult::default();
    let mut by_drive: HashMap<String, Vec<Entry>> = HashMap::new();
    for r in recs.iter_mut().rev() {
        if r.session != session || r.undone {
            continue;
        }
        if let (false, Some(old)) = (r.sidecar.is_empty(), &r.old_xmp) {
            if !roots.contains_key(&r.drive) {
                res.waiting += 1;
                continue;
            }
            if old.is_empty() {
                let _ = std::fs::remove_file(&r.sidecar);
            } else {
                std::fs::write(&r.sidecar, old)?;
            }
        }
        if !by_drive.contains_key(&r.drive) {
            by_drive.insert(r.drive.clone(), store.entries(&r.drive)?.to_vec());
        }
        let base = stem(&r.path).to_string();
        for e in by_drive.get_mut(&r.drive).unwrap().iter_mut().filter(|e| !e.is_dir && stem(&e.path) == base) {
            (e.rating, e.label, e.xmp_pending) = (r.old_rating, r.old_label.clone(), r.old_pending);
        }
        r.undone = true;
        res.undone += 1;
    }
    for (id, list) in by_drive {
        store.save_entries(&id, list)?;
    }
    let tmp = log_path(store).with_extension("jsonl.tmp");
    let mut f = std::fs::File::create(&tmp)?;
    for r in &recs {
        serde_json::to_writer(&mut f, r)?;
        f.write_all(b"\n")?;
    }
    drop(f);
    std::fs::rename(tmp, log_path(store))?;
    Ok(res)
}

#[derive(Clone, Debug, Serialize)]
pub struct SessionInfo {
    pub id: String,
    pub start: GoTime,
    pub end: GoTime,
    pub changes: usize,
    pub undone: usize,
}

/// Culling sessions, newest first.
pub fn sessions(store: &Store) -> Result<Vec<SessionInfo>> {
    let mut out: Vec<SessionInfo> = Vec::new();
    for r in read_log(store)? {
        let s = match out.iter_mut().find(|s| s.id == r.session) {
            Some(s) => s,
            None => {
                out.push(SessionInfo { id: r.session.clone(), start: r.time, end: r.time, changes: 0, undone: 0 });
                out.last_mut().unwrap()
            }
        };
        s.end = r.time;
        if r.undone {
            s.undone += 1;
        } else {
            s.changes += 1;
        }
    }
    out.reverse();
    Ok(out)
}

pub fn new_session() -> String {
    chrono::Local::now().format("%Y%m%d-%H%M%S").to_string()
}

/// Reads ratings, labels and keywords from sidecars (IMG_1.xmp or
/// IMG_1.CR2.xmp) into freshly scanned entries.
pub fn read_sidecars(root: &Path, entries: &mut [Entry]) {
    let mut side: HashMap<String, String> = HashMap::new();
    for e in entries.iter().filter(|e| !e.is_dir && e.ext() == "xmp") {
        let p = &e.path[..e.path.len() - 4];
        let inner_ext = p.rsplit_once('.').map(|(_, x)| x.to_lowercase()).filter(|x| !x.contains('/')).unwrap_or_default();
        if media::is_photo(&inner_ext) {
            side.insert(stem(p).to_lowercase(), e.path.clone()); // IMG_1.CR2.xmp
        } else {
            side.insert(p.to_lowercase(), e.path.clone()); // IMG_1.xmp
        }
    }
    if side.is_empty() {
        return;
    }
    for e in entries.iter_mut().filter(|e| !e.is_dir && !e.xmp_pending && media::is_photo(&e.ext())) {
        let Some(sp) = side.get(&stem(&e.path).to_lowercase()) else { continue };
        let Ok(b) = std::fs::read(root.join(sp)) else { continue };
        let m = xmp::parse(&String::from_utf8_lossy(&b));
        e.rating = m.rating;
        e.label = canon_label(&m.label);
        if let Some(ks) = m.keywords {
            let kw: Vec<String> = ks.iter().map(|k| k.trim().to_lowercase().replace(' ', "-")).collect();
            e.tags = media::merge_tags([e.tags.split_whitespace().collect(), kw.iter().map(|s| s.as_str()).collect()]);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    #[test]
    fn rate_offline_sync_and_undo() {
        let cat = tempfile::tempdir().unwrap();
        let disk = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "A".into(), ..Default::default() }).unwrap();
        std::fs::write(disk.path().join("IMG_1.CR3"), b"raw").unwrap();
        let e = |p: &str| Entry { path: p.into(), size: 3, ..Default::default() };
        st.save_entries("a", vec![e("IMG_1.CR3"), e("IMG_1.JPG")]).unwrap();
        let r = set(&st, "a", "IMG_1.CR3", None, "s1", &Change { rating: Some(4), label: Some("green".into()) }).unwrap();
        assert!(r.pending);
        assert_eq!(st.entries("a").unwrap()[1].rating, 4, "the JPEG of the pair too");
        let roots = HashMap::from([("a".to_string(), disk.path().to_path_buf())]);
        assert_eq!(sync(&st, &roots).unwrap().written, 2);
        let m = xmp::read(&disk.path().join("IMG_1.CR3")).unwrap();
        assert_eq!((m.rating, m.label.as_str()), (4, "Green"));
        set(&st, "a", "IMG_1.CR3", Some(disk.path()), "s2", &Change { rating: Some(-1), label: None }).unwrap();
        assert_eq!(undo(&st, "s2", &roots).unwrap().undone, 1);
        assert_eq!(xmp::read(&disk.path().join("IMG_1.CR3")).unwrap().rating, 4);
        assert_eq!(sessions(&st).unwrap()[0].id, "s2");
        let mut es = vec![e("IMG_1.CR3"), e("IMG_1.xmp")];
        read_sidecars(disk.path(), &mut es);
        assert_eq!(es[0].rating, 4);
    }
}
