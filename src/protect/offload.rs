//! Copying a memory card to one or two drives, each file checked by SHA-256
//! before it counts as safe; a report per offload.

use std::path::{Component, Path, PathBuf};

use anyhow::{anyhow, bail, Result};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};

use crate::catalog::{Entry, Store};
use crate::gotime::GoTime;
use crate::media::{self, Kind};

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Target {
    #[serde(rename = "drive")]
    pub drive_id: String,
    /// Where the drive's catalog paths start.
    #[serde(skip)]
    pub root: PathBuf,
    /// Folder on the drive, e.g. "Imports".
    pub folder: String,
}

#[derive(Default)]
pub struct OffloadOptions<'a> {
    /// Sub-folders by capture date, e.g. "{date:YYYY}/{date:YYYY-MM-DD}" ("" = keep the card's layout).
    pub pattern: String,
    /// All files, not only photos and videos.
    pub all: bool,
    pub progress: super::reinstall::Progress<'a>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Copied {
    pub source: String,
    /// Path inside each target folder.
    pub rel: String,
    pub size: i64,
    pub sha256: String,
    /// Per target: "copied", "already there", or an error.
    pub status: Vec<String>,
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Report {
    pub id: String,
    pub time: GoTime,
    pub source: String,
    pub targets: Vec<Target>,
    #[serde(default)]
    pub files: Option<Vec<Copied>>,
    pub copied: usize,
    /// Already safely there.
    pub present: usize,
    pub failed: usize,
    pub bytes: i64,
}

impl Report {
    pub fn safe_everywhere(&self) -> bool {
        self.failed == 0 && self.files.as_ref().is_some_and(|f| !f.is_empty())
    }
}

fn card_junk(name: &str) -> bool {
    let n = name.to_lowercase();
    n.starts_with('.') || n == "thumbs.db" || n == "misc" || [".thm", ".ctg", ".lrv", ".bin", ".dat"].iter().any(|s| n.ends_with(s))
}

fn wanted(name: &str, all: bool) -> bool {
    if all {
        return true;
    }
    let ext = name.rsplit_once('.').map(|(_, e)| e.to_lowercase()).unwrap_or_default();
    matches!(media::kind_of(&ext), Kind::Image | Kind::Raw | Kind::Video | Kind::Audio) || ext == "xmp"
}

/// The path without "." and "..", like Go's filepath.Clean, for comparisons.
fn clean(p: &Path) -> PathBuf {
    let mut out = PathBuf::new();
    for c in p.components() {
        match c {
            Component::CurDir => {}
            Component::ParentDir => {
                out.pop();
            }
            c => out.push(c),
        }
    }
    out
}

pub(crate) fn inside(p: &Path, dir: &Path) -> bool {
    clean(&std::path::absolute(p).unwrap_or(p.into())).starts_with(clean(&std::path::absolute(dir).unwrap_or(dir.into())))
}

pub(crate) fn hash_file(p: &Path) -> Result<String> {
    let mut f = std::fs::File::open(p)?;
    let mut h = Sha256::new();
    std::io::copy(&mut f, &mut h)?;
    Ok(hex::encode(h.finalize()))
}

/// Copies src to dst (never overwriting) and checks the copy's SHA-256;
/// returns "copied" or "already there".
pub(crate) fn copy_verified(src: &Path, dst: &Path, sum: &str) -> Result<String> {
    if let Ok(m) = std::fs::metadata(dst) {
        if m.is_dir() {
            bail!("a folder has that name");
        }
        if hash_file(dst).is_ok_and(|g| g == sum) {
            return Ok("already there".into());
        }
        bail!("a different file with this name is already there; not overwritten");
    }
    std::fs::create_dir_all(dst.parent().ok_or_else(|| anyhow!("bad target"))?)?;
    let tmp = PathBuf::from(format!("{}.drive-atlas-part", dst.display()));
    let r = (|| -> Result<()> {
        let mut input = std::fs::File::open(src)?;
        let mut out = std::fs::OpenOptions::new().write(true).create_new(true).open(&tmp)?;
        std::io::copy(&mut input, &mut out)?;
        out.sync_all()?;
        drop(out);
        if hash_file(&tmp).ok().as_deref() != Some(sum) {
            bail!("the copy doesn't match the original (checksum differs)");
        }
        Ok(())
    })();
    if let Err(e) = r {
        let _ = std::fs::remove_file(&tmp);
        return Err(e);
    }
    if let Ok(t) = std::fs::metadata(src).and_then(|m| m.modified()) {
        let _ = std::fs::File::options().write(true).open(&tmp).and_then(|f| f.set_modified(t));
    }
    if dst.exists() {
        let _ = std::fs::remove_file(&tmp);
        bail!("the target appeared while copying; not overwritten");
    }
    if let Err(e) = std::fs::rename(&tmp, dst) {
        let _ = std::fs::remove_file(&tmp);
        return Err(e.into());
    }
    Ok("copied".into())
}

/// Adds copied files (and their folders) to a drive's catalog.
pub(crate) fn add_to_catalog(store: &Store, drive_id: &str, add: Vec<Entry>) -> Result<()> {
    let mut out = store.entries(drive_id)?.to_vec();
    let mut have: std::collections::HashSet<String> = out.iter().map(|e| e.path.clone()).collect();
    let now = chrono::Utc::now().timestamp();
    for e in add {
        let mut d = e.path.as_str();
        while let Some(i) = d.rfind('/') {
            d = &d[..i];
            if have.insert(d.to_string()) {
                out.push(Entry { path: d.into(), is_dir: true, mod_time: now, ..Default::default() });
            }
        }
        if have.insert(e.path.clone()) {
            out.push(e);
        }
    }
    let (files, total) = out.iter().filter(|e| !e.is_dir).fold((0i64, 0u64), |(n, b), e| (n + 1, b + e.size as u64));
    store.save_entries(drive_id, out)?;
    store.update_drive(drive_id, |d| {
        d.file_count = files;
        d.total_bytes = total;
    })?;
    Ok(())
}

struct SrcFile {
    path: PathBuf,
    rel: String,
    size: i64,
    when: i64,
}

fn walk(dir: &Path, base: &Path, all: bool, out: &mut Vec<SrcFile>) {
    let Ok(rd) = std::fs::read_dir(dir) else { return };
    for e in rd.flatten() {
        let name = e.file_name().to_string_lossy().into_owned();
        let Ok(ft) = e.file_type() else { continue };
        if card_junk(&name) {
            continue;
        }
        let p = e.path();
        if ft.is_dir() {
            walk(&p, base, all, out);
        } else if ft.is_file() && wanted(&name, all) {
            let Ok(m) = e.metadata() else { continue };
            let mut when =
                m.modified().ok().and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok()).map(|d| d.as_secs() as i64).unwrap_or(0);
            if let Some(meta) = media::read_meta(&p).filter(|m| m.taken != 0) {
                when = meta.taken;
            }
            let rel = p.strip_prefix(base).unwrap_or(&p).to_string_lossy().replace('\\', "/");
            out.push(SrcFile { path: p, rel, size: m.len() as i64, when });
        }
    }
}

pub fn offload(store: &Store, src: &Path, targets: &[Target], mut opt: OffloadOptions) -> Result<Report> {
    if targets.is_empty() {
        bail!("give at least one target (two drives are safer)");
    }
    let src = std::path::absolute(src)?;
    if !src.is_dir() {
        bail!("{} is not a folder", src.display());
    }
    for (i, t) in targets.iter().enumerate() {
        let dst = t.root.join(&t.folder);
        if inside(&dst, &src) || inside(&src, &dst) {
            bail!("a target can't be on the card itself");
        }
        if targets[..i].iter().any(|o| o.drive_id == t.drive_id) {
            bail!("the two targets are on the same drive; use two different drives so one can fail");
        }
    }
    let mut files = Vec::new();
    walk(&src, &src, opt.all, &mut files);
    if files.is_empty() {
        bail!("no pictures or videos found on {}", src.display());
    }
    files.sort_by(|a, b| a.rel.cmp(&b.rel));
    let now = chrono::Local::now();
    let mut rep = Report {
        id: now.format("%Y%m%d-%H%M%S").to_string(),
        time: GoTime::now(),
        source: src.to_string_lossy().into(),
        targets: targets.to_vec(),
        files: Some(Vec::new()),
        ..Default::default()
    };
    let mut added: Vec<Vec<Entry>> = vec![Vec::new(); targets.len()];
    let total = files.len();
    for (i, f) in files.iter().enumerate() {
        let mut rel = f.rel.clone();
        if !opt.pattern.is_empty() {
            let name = rel.rsplit('/').next().unwrap_or(&rel).to_string();
            let (stem, ext) = name.rsplit_once('.').map(|(s, e)| (s.to_string(), e.to_string())).unwrap_or((name.clone(), String::new()));
            let parent = rel.rsplit_once('/').map(|(d, _)| d.rsplit('/').next().unwrap_or(d)).unwrap_or("").to_string();
            let ctx = crate::organize::Context { time: f.when, name: stem, ext, folder: parent, ..Default::default() };
            rel = format!("{}/{name}", crate::organize::render(&opt.pattern, &ctx, true));
        }
        let mut c = Copied { source: f.path.to_string_lossy().into(), rel: rel.clone(), size: f.size, ..Default::default() };
        let sum = match hash_file(&f.path) {
            Ok(s) => s,
            Err(e) => {
                c.status = vec![format!("can't read the card: {e}")];
                rep.failed += 1;
                rep.files.as_mut().unwrap().push(c);
                continue;
            }
        };
        c.sha256 = sum.clone();
        let mut ok = true;
        for (ti, t) in targets.iter().enumerate() {
            let dst = t.root.join(&t.folder).join(&rel);
            let st = match copy_verified(&f.path, &dst, &sum) {
                Ok(st) => {
                    if st == "copied" {
                        let cat_rel =
                            [t.folder.trim_matches('/'), &rel].iter().filter(|s| !s.is_empty()).copied().collect::<Vec<_>>().join("/");
                        added[ti].push(Entry { path: cat_rel, size: f.size, mod_time: f.when, hash: sum.clone(), ..Default::default() });
                    }
                    st
                }
                Err(e) => {
                    ok = false;
                    format!("failed: {e}")
                }
            };
            c.status.push(st);
        }
        if !ok {
            rep.failed += 1;
        } else if c.status.iter().all(|s| s == "already there") {
            rep.present += 1;
        } else {
            rep.copied += 1;
            rep.bytes += f.size;
        }
        rep.files.as_mut().unwrap().push(c);
        if let Some(p) = opt.progress.as_mut() {
            p(i + 1, total, &rel);
        }
    }
    for (t, add) in targets.iter().zip(added) {
        if !add.is_empty() {
            let _ = add_to_catalog(store, &t.drive_id, add);
        }
    }
    let dir = store.home.join("offloads");
    std::fs::create_dir_all(&dir)?;
    std::fs::write(dir.join(format!("{}.json", rep.id)), serde_json::to_vec_pretty(&rep)?)?;
    Ok(rep)
}

/// Earlier offloads, newest first (summaries only).
pub fn reports(store: &Store) -> Vec<Report> {
    let Ok(rd) = std::fs::read_dir(store.home.join("offloads")) else { return Vec::new() };
    let mut out: Vec<Report> = rd
        .flatten()
        .filter_map(|e| std::fs::read(e.path()).ok())
        .filter_map(|b| serde_json::from_slice::<Report>(&b).ok())
        .map(|mut r| {
            r.files = None;
            r
        })
        .collect();
    out.sort_by_key(|r| std::cmp::Reverse(r.time));
    out
}
