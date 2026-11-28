//! Plans: lists of file operations (make folder, move/rename, copy, remove
//! empty folder) that are shown first, carried out on request, wait for
//! unplugged drives, and can be undone. Stored as plans/<id>.json, the same
//! as the Go version. The catalog is updated as steps run, so it stays right.

use std::collections::HashMap;
use std::fs;
use std::io::Read;
use std::path::{Path, PathBuf};

use anyhow::{anyhow, bail, Result};
use serde::{Deserialize, Serialize};

use crate::catalog::{Entry, JournalRecord, Store};
use crate::gotime::GoTime;

pub const MKDIR: &str = "mkdir";
pub const MOVE: &str = "move";
pub const COPY: &str = "copy";
pub const RMDIR: &str = "rmdir";

pub const PENDING: &str = "";
pub const WAITING: &str = "waiting";
pub const DONE: &str = "done";
pub const FAILED: &str = "failed";
pub const UNDONE: &str = "undone";

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Step {
    pub op: String,
    /// Drive ID (source drive for a copy).
    pub drive: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub from: String,
    /// Target drive of a copy (default: drive).
    #[serde(default, rename = "toDrive", skip_serializing_if = "String::is_empty")]
    pub to_drive: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub to: String,
    /// Why, in plain words.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub note: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub status: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub error: String,
    /// Folders this step created (removed again on undo).
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub made: Vec<String>,
}

impl Step {
    pub fn target(&self) -> &str {
        if self.op == COPY && !self.to_drive.is_empty() {
            &self.to_drive
        } else {
            &self.drive
        }
    }
    fn folder(&self) -> &str {
        if self.to.is_empty() {
            &self.from
        } else {
            &self.to
        }
    }
    pub fn new(op: &str, drive: &str, from: &str, to: &str, note: &str) -> Step {
        Step { op: op.into(), drive: drive.into(), from: from.into(), to: to.into(), note: note.into(), ..Default::default() }
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Plan {
    pub id: String,
    /// "merge", "flatten", "versions", "rename", "sort", …
    pub kind: String,
    pub title: String,
    pub created: GoTime,
    #[serde(default)]
    pub updated: GoTime,
    #[serde(default)]
    pub steps: Vec<Step>,
}

impl Plan {
    pub fn counts(&self) -> HashMap<String, usize> {
        let mut c = HashMap::new();
        for s in &self.steps {
            *c.entry(if s.status.is_empty() { "pending".to_string() } else { s.status.clone() }).or_insert(0) += 1;
        }
        c
    }
    pub fn state(&self) -> &'static str {
        let c = self.counts();
        let n = self.steps.len();
        let get = |k: &str| c.get(k).copied().unwrap_or(0);
        match () {
            _ if n == 0 => "empty",
            _ if get(UNDONE) == n => "undone",
            _ if get(DONE) == n => "done",
            _ if get(DONE) == 0 && get(UNDONE) == 0 && get(FAILED) == 0 => "new",
            _ if get(FAILED) > 0 && get(DONE) == 0 => "failed",
            _ => "partly done",
        }
    }
}

pub fn new_id() -> String {
    let mut b = [0u8; 5];
    getrandom::fill(&mut b).expect("random numbers");
    hex::encode(b)
}

fn plans_dir(store: &Store) -> PathBuf {
    store.home.join("plans")
}

pub fn save(store: &Store, p: &mut Plan) -> Result<()> {
    if p.id.is_empty() {
        p.id = new_id();
    }
    if p.created.is_zero() {
        p.created = GoTime::now();
    }
    p.updated = GoTime::now();
    fs::create_dir_all(plans_dir(store))?;
    let tmp = plans_dir(store).join(format!("{}.json.tmp", p.id));
    fs::write(&tmp, serde_json::to_vec_pretty(p)?)?;
    fs::rename(tmp, plans_dir(store).join(format!("{}.json", p.id)))?;
    Ok(())
}

pub fn list(store: &Store) -> Result<Vec<Plan>> {
    let rd = match fs::read_dir(plans_dir(store)) {
        Ok(rd) => rd,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => return Err(e.into()),
    };
    let mut out: Vec<Plan> = rd
        .flatten()
        .filter(|e| e.file_name().to_string_lossy().ends_with(".json"))
        .filter_map(|e| fs::read(e.path()).ok())
        .filter_map(|b| serde_json::from_slice::<Plan>(&b).ok())
        .filter(|p| !p.id.is_empty())
        .collect();
    out.sort_by_key(|p| std::cmp::Reverse(p.created));
    Ok(out)
}

/// A plan by ID or a unique ID prefix (3+ characters).
pub fn load(store: &Store, id: &str) -> Result<Plan> {
    let ps = list(store)?;
    if let Some(p) = ps.iter().find(|p| p.id == id) {
        return Ok(p.clone());
    }
    let found: Vec<&Plan> = ps.iter().filter(|p| p.id.starts_with(id)).collect();
    match found.len() {
        1 if id.len() >= 3 => Ok(found[0].clone()),
        n if n > 1 => bail!("{id:?} matches {n} plans; give more of the ID"),
        _ => bail!("no plan {id:?} (see `drive-atlas plans`)"),
    }
}

pub fn remove(store: &Store, id: &str) -> Result<()> {
    let p = load(store, id)?;
    if p.counts().get(DONE).copied().unwrap_or(0) > 0 {
        bail!("this plan has applied steps; undo it first (drive-atlas undo {})", p.id);
    }
    fs::remove_file(plans_dir(store).join(format!("{}.json", p.id)))?;
    Ok(())
}

#[derive(Debug, Default, Serialize)]
pub struct ApplyResult {
    pub done: usize,
    pub waiting: usize,
    pub failed: usize,
    pub skipped: usize,
    /// One per step looked at.
    pub lines: Vec<String>,
}

/// Connected drives: drive ID → root folder (mount point + scan root).
pub type Roots = HashMap<String, PathBuf>;

/// The connected drives as plan roots.
pub fn connected_roots(store: &Store) -> Result<Roots> {
    let (online, _) = crate::drives::connected(store)?;
    Ok(online
        .into_iter()
        .filter_map(|(id, v)| {
            let d = store.drive(&id)?;
            let root = PathBuf::from(&v.mount_point);
            Some((id, if d.scan_root.is_empty() { root } else { root.join(&d.scan_root) }))
        })
        .collect())
}

fn abs(roots: &Roots, drive: &str, rel: &str) -> Result<PathBuf> {
    let root = roots.get(drive).ok_or_else(|| anyhow!("drive not connected"))?;
    let slash = rel.replace('\\', "/");
    if slash.split('/').any(|p| p == "..") {
        bail!("bad path {rel:?}");
    }
    let clean: Vec<&str> = slash.split('/').filter(|p| !p.is_empty() && *p != ".").collect();
    if clean.is_empty() {
        bail!("bad path {rel:?}");
    }
    Ok(clean.iter().fold(root.clone(), |p, c| p.join(c)))
}

/// Checks a plan is well-formed: no two steps write the same place.
pub fn check(p: &Plan) -> Result<()> {
    let mut seen: HashMap<String, usize> = HashMap::new();
    for (i, s) in p.steps.iter().enumerate() {
        match s.op.as_str() {
            MKDIR | RMDIR if s.from.is_empty() && s.to.is_empty() => bail!("step {}: no folder", i + 1),
            MKDIR | RMDIR => {}
            MOVE | COPY => {
                if s.from.is_empty() || s.to.is_empty() {
                    bail!("step {}: {} needs from and to", i + 1, s.op);
                }
                let k = format!("{}|{}", s.target(), s.to.to_lowercase());
                if let Some(j) = seen.insert(k, i) {
                    bail!("steps {} and {} both write {}", j + 1, i + 1, s.to);
                }
            }
            _ => bail!("step {}: unknown operation {:?}", i + 1, s.op),
        }
        if s.drive.is_empty() {
            bail!("step {}: no drive", i + 1);
        }
    }
    Ok(())
}

fn parent_dir(p: &str) -> &str {
    match p.rfind('/') {
        Some(i) => &p[..i],
        None => "",
    }
}

/// One line for people.
pub fn describe(s: &Step, label: &dyn Fn(&str) -> String) -> String {
    match s.op.as_str() {
        MKDIR => format!("new folder  {}:{}", label(&s.drive), s.folder()),
        RMDIR => format!("remove empty folder  {}:{}", label(&s.drive), s.folder()),
        COPY => format!("copy  {}:{}  →  {}:{}", label(&s.drive), s.from, label(s.target()), s.to),
        _ if parent_dir(&s.from) == parent_dir(&s.to) => {
            format!("rename  {}:{}  →  {}", label(&s.drive), s.from, s.to.rsplit('/').next().unwrap_or(&s.to))
        }
        _ => format!("move  {}:{}  →  {}", label(&s.drive), s.from, s.to),
    }
}

fn labeler(store: &Store) -> impl Fn(&str) -> String + '_ {
    move |id: &str| store.drive(id).map(|d| d.label).unwrap_or_else(|| id.to_string())
}

/// Carries out the steps not done yet (dry: only checks them).
pub fn apply(store: &Store, p: &mut Plan, roots: &Roots, dry: bool) -> Result<ApplyResult> {
    check(p)?;
    let mut res = ApplyResult::default();
    let label = labeler(store);
    let mut ed = Editor::new(store);
    for s in p.steps.iter_mut() {
        if s.status == DONE || s.status == UNDONE {
            continue;
        }
        let desc = describe(s, &label);
        if !roots.contains_key(&s.drive) || !roots.contains_key(s.target()) {
            if !dry {
                s.status = WAITING.into();
            }
            res.waiting += 1;
            res.lines.push(format!("⏸ {desc}  (drive not connected)"));
            continue;
        }
        if dry {
            match precheck(s, roots) {
                Ok(()) => {
                    res.done += 1;
                    res.lines.push(format!("• {desc}"));
                }
                Err(e) => {
                    res.failed += 1;
                    res.lines.push(format!("✗ {desc}  ({e})"));
                }
            }
            continue;
        }
        match run(s, roots) {
            Ok(made) => {
                s.made = made;
                s.status = DONE.into();
                s.error.clear();
                res.done += 1;
                res.lines.push(format!("✔ {desc}"));
                ed.apply(s, false);
                let _ = store.append_journal(&[JournalRecord {
                    time: GoTime::now(),
                    op: s.op.clone(),
                    drive: s.drive.clone(),
                    from: s.from.clone(),
                    to: s.to.clone(),
                    batch: p.id.clone(),
                }]);
            }
            Err(e) => {
                s.status = FAILED.into();
                s.error = e.to_string();
                res.failed += 1;
                res.lines.push(format!("✗ {desc}  ({e})"));
            }
        }
    }
    if dry {
        return Ok(res);
    }
    ed.save()?;
    save(store, p)?;
    Ok(res)
}

/// Undoes the steps that were done, last first.
pub fn undo(store: &Store, p: &mut Plan, roots: &Roots) -> Result<ApplyResult> {
    let mut res = ApplyResult::default();
    let label = labeler(store);
    let mut ed = Editor::new(store);
    for s in p.steps.iter_mut().rev() {
        if s.status != DONE {
            if s.status == WAITING || s.status == FAILED {
                s.status = PENDING.into(); // never ran: nothing to undo
            }
            continue;
        }
        let desc = describe(s, &label);
        if !roots.contains_key(&s.drive) || !roots.contains_key(s.target()) {
            res.waiting += 1;
            res.lines.push(format!("⏸ undo {desc}  (drive not connected)"));
            continue;
        }
        if let Err(e) = undo_step(s, roots) {
            res.failed += 1;
            res.lines.push(format!("✗ undo {desc}  ({e})"));
            continue;
        }
        s.status = UNDONE.into();
        res.done += 1;
        res.lines.push(format!("↶ {desc}"));
        ed.apply(s, true);
        let _ = store.append_journal(&[JournalRecord {
            time: GoTime::now(),
            op: format!("undo-{}", s.op),
            drive: s.drive.clone(),
            from: s.to.clone(),
            to: s.from.clone(),
            batch: p.id.clone(),
        }]);
    }
    ed.save()?;
    save(store, p)?;
    Ok(res)
}

fn exists(p: &Path) -> bool {
    fs::symlink_metadata(p).is_ok()
}

fn precheck(s: &Step, roots: &Roots) -> Result<()> {
    match s.op.as_str() {
        MKDIR => {
            let dst = abs(roots, &s.drive, s.folder())?;
            if fs::metadata(&dst).is_ok_and(|m| !m.is_dir()) {
                bail!("a file with that name exists");
            }
            Ok(())
        }
        RMDIR => {
            if !exists(&abs(roots, &s.drive, s.folder())?) {
                bail!("folder is gone");
            }
            Ok(())
        }
        _ => {
            let src = abs(roots, &s.drive, &s.from)?;
            let dst = abs(roots, s.target(), &s.to)?;
            if !exists(&src) {
                bail!("source is gone");
            }
            if exists(&dst) && !same_place(&src, &dst) {
                bail!("the target already exists");
            }
            if s.op == COPY && src.is_dir() {
                bail!("only files are copied");
            }
            Ok(())
        }
    }
}

/// The same file under another spelling (a case-only rename on Windows/macOS).
fn same_place(a: &Path, b: &Path) -> bool {
    if a == b {
        return true;
    }
    if !a.to_string_lossy().eq_ignore_ascii_case(&b.to_string_lossy()) {
        return false;
    }
    match (fs::canonicalize(a), fs::canonicalize(b)) {
        (Ok(x), Ok(y)) => x == y,
        _ => false,
    }
}

/// Makes a folder and its missing parents; returns those made, outermost first.
fn mkdirs(dir: &Path) -> Result<Vec<String>> {
    let mut missing = Vec::new();
    let mut d = dir.to_path_buf();
    while !exists(&d) {
        missing.push(d.to_string_lossy().into_owned());
        match d.parent() {
            Some(p) if p != d => d = p.to_path_buf(),
            _ => break,
        }
    }
    fs::create_dir_all(dir)?;
    missing.reverse();
    Ok(missing)
}

fn run(s: &Step, roots: &Roots) -> Result<Vec<String>> {
    precheck(s, roots)?;
    match s.op.as_str() {
        MKDIR => mkdirs(&abs(roots, &s.drive, s.folder())?),
        RMDIR => {
            fs::remove_dir(abs(roots, &s.drive, s.folder())?)?; // fails unless empty
            Ok(Vec::new())
        }
        _ => {
            let src = abs(roots, &s.drive, &s.from)?;
            let dst = abs(roots, s.target(), &s.to)?;
            let made = mkdirs(dst.parent().unwrap_or(&dst))?;
            if s.op == MOVE {
                if s.target() != s.drive {
                    bail!("moves stay on one drive; copy instead");
                }
                fs::rename(&src, &dst)?;
            } else {
                copy_file(&src, &dst)?;
            }
            Ok(made)
        }
    }
}

fn undo_step(s: &Step, roots: &Roots) -> Result<()> {
    match s.op.as_str() {
        MKDIR => {
            for d in s.made.iter().rev() {
                if fs::remove_dir(d).is_err() && exists(Path::new(d)) {
                    bail!("the folder is no longer empty");
                }
            }
            return Ok(());
        }
        RMDIR => {
            fs::create_dir_all(abs(roots, &s.drive, s.folder())?)?;
            return Ok(());
        }
        _ => {}
    }
    let src = abs(roots, &s.drive, &s.from)?;
    let dst = abs(roots, s.target(), &s.to)?;
    if !exists(&dst) {
        bail!("{} is no longer there", s.to);
    }
    if s.op == MOVE {
        if exists(&src) && !same_place(&src, &dst) {
            bail!("{} exists again; not overwriting it", s.from);
        }
        if let Some(p) = src.parent() {
            fs::create_dir_all(p)?;
        }
        fs::rename(&dst, &src)?;
    } else {
        if !same_content(&src, &dst)? {
            bail!("the copy was changed since; keeping it");
        }
        fs::remove_file(&dst)?;
    }
    for d in s.made.iter().rev() {
        let _ = fs::remove_dir(d); // only succeeds if empty
    }
    Ok(())
}

/// Copies a file, keeps its date, and checks the copy byte for byte.
pub fn copy_file(src: &Path, dst: &Path) -> Result<()> {
    let tmp = PathBuf::from(format!("{}.drive-atlas-part", dst.display()));
    let meta = fs::metadata(src)?;
    {
        let mut input = fs::File::open(src)?;
        let mut out = fs::OpenOptions::new().write(true).create_new(true).open(&tmp)?;
        if let Err(e) = std::io::copy(&mut input, &mut out).and_then(|_| out.sync_all()) {
            let _ = fs::remove_file(&tmp);
            return Err(e.into());
        }
    }
    if let Ok(m) = meta.modified() {
        let _ = fs::File::options().write(true).open(&tmp).and_then(|f| f.set_modified(m));
    }
    match same_content(src, &tmp) {
        Ok(true) => {}
        Ok(false) => {
            let _ = fs::remove_file(&tmp);
            bail!("the copy doesn't match the original");
        }
        Err(e) => {
            let _ = fs::remove_file(&tmp);
            return Err(e);
        }
    }
    if exists(dst) {
        let _ = fs::remove_file(&tmp);
        bail!("the target already exists");
    }
    fs::rename(&tmp, dst)?;
    Ok(())
}

pub fn same_content(a: &Path, b: &Path) -> Result<bool> {
    let (mut fa, mut fb) = (fs::File::open(a)?, fs::File::open(b)?);
    if fa.metadata()?.len() != fb.metadata()?.len() {
        return Ok(false);
    }
    let (mut ba, mut bb) = (vec![0u8; 1 << 20], vec![0u8; 1 << 20]);
    loop {
        let na = read_full(&mut fa, &mut ba)?;
        let nb = read_full(&mut fb, &mut bb)?;
        if na != nb || ba[..na] != bb[..nb] {
            return Ok(false);
        }
        if na < ba.len() {
            return Ok(true);
        }
    }
}

fn read_full(f: &mut fs::File, buf: &mut [u8]) -> std::io::Result<usize> {
    let mut n = 0;
    while n < buf.len() {
        match f.read(&mut buf[n..])? {
            0 => break,
            k => n += k,
        }
    }
    Ok(n)
}

// ---------- keeping the catalog in step ----------

struct Editor<'a> {
    store: &'a Store,
    entries: HashMap<String, Vec<Entry>>,
    dirty: std::collections::HashSet<String>,
}

fn under(p: &str, dir: &str) -> bool {
    p == dir || p.starts_with(&format!("{dir}/"))
}

impl<'a> Editor<'a> {
    fn new(store: &'a Store) -> Self {
        Editor { store, entries: HashMap::new(), dirty: Default::default() }
    }
    fn list(&mut self, drive: &str) -> &mut Vec<Entry> {
        if !self.entries.contains_key(drive) {
            let es = self.store.entries(drive).map(|e| e.to_vec()).unwrap_or_default();
            self.entries.insert(drive.to_string(), es);
        }
        self.dirty.insert(drive.to_string());
        self.entries.get_mut(drive).unwrap()
    }
    fn ensure_dirs(&mut self, drive: &str, dir: &str) {
        if dir.is_empty() || dir == "." {
            return;
        }
        let es = self.list(drive);
        let have: std::collections::HashSet<String> = es.iter().filter(|e| e.is_dir).map(|e| e.path.clone()).collect();
        let now = chrono::Utc::now().timestamp();
        let mut d = dir.to_string();
        while !d.is_empty() && d != "." {
            if !have.contains(&d) {
                es.push(Entry { path: d.clone(), is_dir: true, mod_time: now, ..Default::default() });
            }
            d = parent_dir(&d).to_string();
        }
    }
    fn apply(&mut self, s: &Step, reverse: bool) {
        let (from, to) = if reverse { (s.to.as_str(), s.from.as_str()) } else { (s.from.as_str(), s.to.as_str()) };
        match s.op.as_str() {
            MKDIR | RMDIR => {
                let dir = s.folder().to_string();
                if (s.op == MKDIR) != reverse {
                    self.ensure_dirs(&s.drive, &dir);
                } else {
                    self.list(&s.drive).retain(|x| !(x.is_dir && x.path == dir));
                }
            }
            MOVE => {
                let store = self.store;
                let es = self.list(&s.drive);
                for e in es.iter_mut().filter(|e| under(&e.path, from)) {
                    let old = e.path.clone();
                    e.path = format!("{to}{}", &old[from.len()..]);
                    if e.thumb {
                        let _ = fs::rename(store.thumb_path(&s.drive, &old), store.thumb_path(&s.drive, &e.path));
                    }
                    if e.is_dir {
                        let _ = fs::rename(store.folder_cover_path(&s.drive, &old), store.folder_cover_path(&s.drive, &e.path));
                    }
                }
                self.ensure_dirs(&s.drive, parent_dir(to));
            }
            COPY => {
                let target = s.target().to_string();
                if reverse {
                    self.list(&target).retain(|x| x.path != s.to);
                    return;
                }
                let Some(mut c) = self.list(&s.drive).iter().find(|x| x.path == s.from).cloned() else { return };
                c.path = s.to.clone();
                c.thumb = false;
                self.list(&target).push(c);
                self.ensure_dirs(&target, parent_dir(&s.to));
            }
            _ => {}
        }
    }
    fn save(self) -> Result<()> {
        for drive in &self.dirty {
            let es = self.entries[drive].clone();
            let (files, total) = es.iter().filter(|e| !e.is_dir).fold((0i64, 0u64), |(n, b), e| (n + 1, b + e.size as u64));
            self.store.save_entries(drive, es)?;
            self.store.update_drive(drive, |d| {
                d.file_count = files;
                d.total_bytes = total;
            })?;
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    #[test]
    fn apply_and_undo() {
        let cat = tempfile::tempdir().unwrap();
        let d1 = tempfile::tempdir().unwrap();
        let d2 = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        for id in ["a", "b"] {
            st.put_drive(Drive { id: id.into(), label: id.to_uppercase(), ..Default::default() }).unwrap();
        }
        fs::create_dir_all(d1.path().join("Shoot/Shoot")).unwrap();
        fs::write(d1.path().join("Shoot/Shoot/1.jpg"), b"one").unwrap();
        st.save_entries(
            "a",
            vec![
                Entry { path: "Shoot".into(), is_dir: true, ..Default::default() },
                Entry { path: "Shoot/Shoot".into(), is_dir: true, ..Default::default() },
                Entry { path: "Shoot/Shoot/1.jpg".into(), size: 3, ..Default::default() },
            ],
        )
        .unwrap();
        let roots: Roots = HashMap::from([("a".into(), d1.path().into()), ("b".into(), d2.path().into())]);
        let mut p = Plan {
            kind: "flatten".into(),
            title: "test".into(),
            steps: vec![
                Step::new(MOVE, "a", "Shoot/Shoot/1.jpg", "Shoot/1.jpg", ""),
                Step::new(RMDIR, "a", "Shoot/Shoot", "", ""),
                Step { to_drive: "b".into(), ..Step::new(COPY, "a", "Shoot/1.jpg", "Backup/1.jpg", "") },
            ],
            ..Default::default()
        };
        let dry = apply(&st, &mut p, &roots, true).unwrap();
        // The copy reads a file the move makes, so a dry run can't vouch for it yet.
        assert_eq!((dry.done, dry.failed), (2, 1));
        assert!(d1.path().join("Shoot/Shoot/1.jpg").exists(), "a dry run changes nothing");
        let r = apply(&st, &mut p, &roots, false).unwrap();
        assert_eq!((r.done, r.failed), (3, 0), "{:?}", r.lines);
        assert!(d1.path().join("Shoot/1.jpg").exists() && !d1.path().join("Shoot/Shoot").exists());
        assert_eq!(fs::read(d2.path().join("Backup/1.jpg")).unwrap(), b"one");
        assert!(st.entries("b").unwrap().iter().any(|e| e.path == "Backup/1.jpg"));
        assert_eq!(load(&st, &p.id[..4]).unwrap().state(), "done");
        let u = undo(&st, &mut p, &roots).unwrap();
        assert_eq!(u.done, 3, "{:?}", u.lines);
        assert!(d1.path().join("Shoot/Shoot/1.jpg").exists() && !d2.path().join("Backup").exists());
        assert!(st.entries("a").unwrap().iter().any(|e| e.path == "Shoot/Shoot/1.jpg"));
        assert!(remove(&st, &p.id).is_ok());
    }

    #[test]
    fn rejects_bad_plans() {
        let p = Plan { steps: vec![Step::new(MOVE, "a", "x", "y", ""), Step::new(MOVE, "a", "z", "Y", "")], ..Default::default() };
        assert!(check(&p).is_err());
        let roots: Roots = HashMap::from([("a".into(), PathBuf::from("/tmp"))]);
        assert!(abs(&roots, "a", "../etc").is_err());
    }
}
