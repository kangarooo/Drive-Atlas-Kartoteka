//! Folder clean-up: folders that hold the same files (on one drive or
//! across drives), with a plan to merge them; and needless nesting such as
//! "Shoot/Shoot" or "Trip/New folder", with a plan to flatten it.

use std::collections::{BTreeMap, HashMap, HashSet};
use std::sync::LazyLock;

use anyhow::Result;
use regex::Regex;
use serde::Serialize;

use crate::catalog::{Entry, Store};
use crate::ops::{self, Plan, Step};

pub const IDENTICAL: &str = "identical";
pub const SUBSET: &str = "subset";
pub const OVERLAPPING: &str = "overlapping";
pub const DIVERGED: &str = "diverged";

#[derive(Clone, Debug, Default, Serialize)]
pub struct FolderRef {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub path: String,
    pub files: usize,
    pub bytes: i64,
    /// Newest file modification time.
    pub newest: i64,
    pub online: bool,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub role: String,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct Match {
    pub a: FolderRef,
    pub b: FolderRef,
    pub relation: String,
    pub common: usize,
    #[serde(rename = "onlyA")]
    pub only_a: usize,
    #[serde(rename = "onlyB")]
    pub only_b: usize,
    pub changed: usize,
    /// "a" or "b": the suggested home folder.
    pub keep: String,
    pub reason: String,
    /// Bytes held twice.
    pub wasted: i64,
    pub summary: String,
}

#[derive(Default)]
pub struct CompareOptions {
    pub online: HashMap<String, bool>,
    /// Ignore folders with fewer files (default 3).
    pub min_files: usize,
    /// Overlapping: share of the smaller folder in common (default 0.5).
    pub min_share: f64,
    pub drive_id: String,
}

struct FolderInfo {
    r: FolderRef,
    /// Path inside the folder → entry.
    files: BTreeMap<String, Entry>,
}

/// Name+size keys found in more folders say too little.
const MAX_COPIES: usize = 8;

fn parent(dir: &str) -> &str {
    dir.rfind('/').map(|i| &dir[..i]).unwrap_or("")
}

fn base(p: &str) -> &str {
    p.rsplit('/').next().unwrap_or(p)
}

fn join(dir: &str, name: &str) -> String {
    if dir.is_empty() {
        name.to_string()
    } else {
        format!("{dir}/{name}")
    }
}

fn parent_id(id: &str) -> String {
    let (drive, dir) = id.split_once('\0').unwrap_or((id, ""));
    match parent(dir) {
        "" => String::new(),
        p => format!("{drive}\0{p}"),
    }
}

fn lineage(a: &str, b: &str) -> bool {
    a.starts_with(&format!("{b}/")) || b.starts_with(&format!("{a}/"))
}

pub fn skip_file(name: &str) -> bool {
    matches!(
        name.to_lowercase().as_str(),
        "thumbs.db" | ".ds_store" | "desktop.ini" | "folder.jpg" | "albumart.jpg" | ".picasa.ini" | "picasa.ini"
    ) || name.starts_with("._")
}

fn same_content(a: &Entry, b: &Entry) -> bool {
    if a.size != b.size {
        return false;
    }
    if !a.hash.is_empty() && !b.hash.is_empty() {
        return a.hash == b.hash;
    }
    if !a.quick_hash.is_empty() && !b.quick_hash.is_empty() {
        return a.quick_hash == b.quick_hash;
    }
    true // same name and size: very likely the same
}

pub fn compare(store: &Store, opt: &CompareOptions) -> Result<Vec<Match>> {
    let min_files = if opt.min_files == 0 { 3 } else { opt.min_files };
    let min_share = if opt.min_share <= 0.0 { 0.5 } else { opt.min_share };
    let mut folders: HashMap<String, FolderInfo> = HashMap::new();
    let mut key_index: HashMap<(String, i64), Vec<String>> = HashMap::new();
    for d in store.drives() {
        for e in store.entries(&d.id)?.iter() {
            if e.is_dir || e.size < 1024 || skip_file(e.name()) {
                continue;
            }
            let mut dir = e.dir();
            while !dir.is_empty() {
                let fi = folders.entry(format!("{}\0{dir}", d.id)).or_insert_with(|| FolderInfo {
                    r: FolderRef {
                        drive_id: d.id.clone(),
                        label: d.label.clone(),
                        path: dir.to_string(),
                        online: opt.online.get(&d.id).copied().unwrap_or(false),
                        role: d.role.clone(),
                        ..Default::default()
                    },
                    files: BTreeMap::new(),
                });
                fi.files.insert(e.path[dir.len() + 1..].to_string(), e.clone());
                fi.r.files += 1;
                fi.r.bytes += e.size;
                fi.r.newest = fi.r.newest.max(e.mod_time);
                dir = parent(dir);
            }
            let locs = key_index.entry((e.name().to_lowercase(), e.size)).or_default();
            if locs.len() <= MAX_COPIES {
                locs.push(format!("{}\0{}", d.id, e.dir()));
            }
        }
    }
    let mut pairs: HashSet<(String, String)> = HashSet::new();
    for locs in key_index.values().filter(|l| l.len() >= 2 && l.len() <= MAX_COPIES) {
        for i in 0..locs.len() {
            for j in i + 1..locs.len() {
                let (mut a, mut b) = (locs[i].clone(), locs[j].clone());
                // The folders and their parents, level by level.
                while !a.is_empty() && !b.is_empty() && !a.ends_with('\0') && !b.ends_with('\0') {
                    if a != b && !lineage(&a, &b) {
                        pairs.insert(if b < a { (b.clone(), a.clone()) } else { (a.clone(), b.clone()) });
                    }
                    a = parent_id(&a);
                    b = parent_id(&b);
                }
            }
        }
    }
    let mut out = Vec::new();
    for (pa, pb) in pairs {
        let (Some(fa), Some(fb)) = (folders.get(&pa), folders.get(&pb)) else { continue };
        if fa.r.files < min_files || fb.r.files < min_files {
            continue;
        }
        if !opt.drive_id.is_empty() && fa.r.drive_id != opt.drive_id && fb.r.drive_id != opt.drive_id {
            continue;
        }
        if let Some(m) = compare_two(fa, fb, min_share) {
            out.push(m);
        }
    }
    let mut out = topmost(out);
    out.sort_by(|a, b| b.wasted.cmp(&a.wasted).then(a.a.path.cmp(&b.a.path)).then(a.b.path.cmp(&b.b.path)));
    Ok(out)
}

fn compare_two(fa: &FolderInfo, fb: &FolderInfo, min_share: f64) -> Option<Match> {
    let mut m = Match { a: fa.r.clone(), b: fb.r.clone(), ..Default::default() };
    let mut by_name: HashMap<String, Vec<&str>> = HashMap::new();
    for rel in fb.files.keys() {
        by_name.entry(base(rel).to_lowercase()).or_default().push(rel);
    }
    let mut used: HashSet<String> = HashSet::new();
    let mut bytes_common = 0;
    for (rel, ea) in &fa.files {
        let mut found = fb.files.get(rel).map(|e| (rel.as_str(), e));
        if found.is_none() {
            found =
                by_name.get(&base(rel).to_lowercase()).and_then(|c| c.iter().find(|c| !used.contains(**c)).map(|c| (*c, &fb.files[*c])));
        }
        let Some((rel_b, eb)) = found.filter(|(r, _)| !used.contains(*r)) else {
            m.only_a += 1;
            continue;
        };
        used.insert(rel_b.to_string());
        if same_content(ea, eb) {
            m.common += 1;
            bytes_common += ea.size;
        } else {
            m.changed += 1;
        }
    }
    m.only_b = fb.files.len() - used.len();
    let small = fa.files.len().min(fb.files.len());
    if m.common + m.changed == 0 {
        return None;
    } else if m.changed > 0 && m.changed * 2 >= m.common + m.changed {
        m.relation = DIVERGED.into();
    } else if m.only_a == 0 && m.only_b == 0 && m.changed == 0 {
        m.relation = IDENTICAL.into();
    } else if m.changed == 0 && (m.only_a == 0 || m.only_b == 0) {
        m.relation = SUBSET.into();
        if m.only_a > 0 {
            // A is the smaller one.
            std::mem::swap(&mut m.a, &mut m.b);
            std::mem::swap(&mut m.only_a, &mut m.only_b);
        }
    } else if (m.common + m.changed) as f64 >= min_share * small as f64 {
        m.relation = OVERLAPPING.into();
    } else {
        return None;
    }
    m.wasted = bytes_common;
    let (keep, reason) = best_home(&m);
    m.keep = keep.into();
    m.reason = reason.into();
    m.summary = match m.relation.as_str() {
        IDENTICAL => "Same files in both folders",
        SUBSET => "Every file of the first is also in the second",
        DIVERGED => "Same file names, but many were changed",
        _ => "Many files in common, each has files of its own",
    }
    .into();
    Some(m)
}

fn best_home(m: &Match) -> (&'static str, &'static str) {
    let score = |f: &FolderRef, only: usize| {
        let mut s = f.files as f64 + only as f64 * 2.0;
        s += match f.role.as_str() {
            "backup" => -1e6,
            "archive" => -1e3,
            "working" => 1e3,
            _ => 0.0,
        };
        s += f.newest as f64 / 1e10;
        if f.online {
            s += 0.5;
        }
        s
    };
    let (keep, k, other, only_keep, only_other) = if score(&m.b, m.only_b) > score(&m.a, m.only_a) {
        ("b", &m.b, &m.a, m.only_b, m.only_a)
    } else {
        ("a", &m.a, &m.b, m.only_a, m.only_b)
    };
    let reason = if other.role == "backup" && k.role != "backup" {
        "the other one is on a backup drive"
    } else if only_keep > 0 && only_other == 0 {
        "it has every file"
    } else if k.files > other.files {
        "it has more files"
    } else if k.newest > other.newest {
        "it was changed more recently"
    } else if k.online && !other.online {
        "it is connected"
    } else {
        "both are equally good"
    };
    (keep, reason)
}

/// Drops matches already covered by a match of their parent folders.
fn topmost(ms: Vec<Match>) -> Vec<Match> {
    let key = |a: &FolderRef, ap: &str, b: &FolderRef, bp: &str| {
        let (x, y) = (format!("{}\0{ap}", a.drive_id), format!("{}\0{bp}", b.drive_id));
        if y < x {
            format!("{y}|{x}")
        } else {
            format!("{x}|{y}")
        }
    };
    let have: HashMap<String, String> = ms.iter().map(|m| (key(&m.a, &m.a.path, &m.b, &m.b.path), m.relation.clone())).collect();
    ms.into_iter()
        .filter(|m| {
            let (mut pa, mut pb) = (parent(&m.a.path), parent(&m.b.path));
            while !pa.is_empty() && !pb.is_empty() {
                if let Some(r) = have.get(&key(&m.a, pa, &m.b, pb)) {
                    if *r == m.relation || r == IDENTICAL {
                        return false;
                    }
                }
                pa = parent(pa);
                pb = parent(pb);
            }
            true
        })
        .collect()
}

fn folder_files(store: &Store, drive: &str, dir: &str) -> BTreeMap<String, Entry> {
    let pre = format!("{dir}/");
    store
        .entries(drive)
        .map(|es| {
            es.iter().filter(|e| !e.is_dir && e.path.starts_with(&pre)).map(|e| (e.path[pre.len()..].to_string(), e.clone())).collect()
        })
        .unwrap_or_default()
}

fn safe_name(s: &str) -> String {
    let s: String = s.chars().map(|c| if "/\\:*?\"<>| ".contains(c) { '-' } else { c }).collect();
    let mut cut = s.len().min(40);
    while !s.is_char_boundary(cut) {
        cut -= 1;
    }
    s[..cut].to_string()
}

/// Moves (or copies, across drives) what the home folder lacks into it;
/// different versions of the same file are kept side by side.
pub fn merge_plan(store: &Store, m: &Match) -> Plan {
    let (home, other) = if m.keep == "b" { (&m.b, &m.a) } else { (&m.a, &m.b) };
    let mut p = Plan {
        kind: "merge".into(),
        title: format!("Merge {}:{} into {}:{}", other.label, other.path, home.label, home.path),
        ..Default::default()
    };
    let hf = folder_files(store, &home.drive_id, &home.path);
    let of = folder_files(store, &other.drive_id, &other.path);
    let home_names: HashMap<String, &Entry> = hf.iter().map(|(r, e)| (base(r).to_lowercase(), e)).collect();
    let mut taken: HashSet<String> = hf.keys().map(|r| r.to_lowercase()).collect();
    let cross = other.drive_id != home.drive_id;
    for (rel, e) in &of {
        if skip_file(e.name()) {
            continue;
        }
        let he = hf.get(rel).or_else(|| home_names.get(&base(rel).to_lowercase()).copied());
        if he.is_some_and(|he| same_content(he, e)) {
            continue; // already there
        }
        let mut to_rel = rel.clone();
        let mut note = "missing in the home folder";
        if he.is_some() || taken.contains(&rel.to_lowercase()) {
            let (stem, ext) = match base(rel).rfind('.') {
                Some(i) => rel.split_at(rel.len() - (base(rel).len() - i)),
                None => (rel.as_str(), ""),
            };
            let date = chrono::DateTime::from_timestamp(e.mod_time, 0)
                .map(|t| t.with_timezone(&chrono::Local).format("%Y-%m-%d").to_string())
                .unwrap_or_default();
            to_rel = format!("{stem}__from-{}_{date}{ext}", safe_name(base(&other.path)));
            note = "a different version of a file in the home folder; kept next to it";
        }
        if !taken.insert(to_rel.to_lowercase()) {
            continue; // even the side name exists: leave it for a person to decide
        }
        let mut s = Step::new(ops::MOVE, &other.drive_id, &e.path, &join(&home.path, &to_rel), note);
        if cross {
            s.op = ops::COPY.into();
            s.to_drive = home.drive_id.clone();
        }
        p.steps.push(s);
    }
    p
}

#[derive(Clone, Debug, Serialize)]
pub struct Flat {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub online: bool,
    /// The folder that stays.
    pub folder: String,
    /// The folder whose content moves up.
    pub inner: String,
    /// Folders that disappear, outermost first.
    pub levels: Vec<String>,
    /// Files and folders moved up.
    pub items: usize,
    pub reason: String,
    /// An example path after flattening.
    pub after: String,
}

const PROTECTED: &[&str] = &[
    "dcim",
    ".git",
    "node_modules",
    "raw",
    "raws",
    "edited",
    "edits",
    "export",
    "exports",
    "selects",
    "jpg",
    "jpeg",
    "originals",
    "proofs",
    "lightroom",
    "capture one",
    "previews",
    "cache",
    "src",
    "_versions",
    "private",
    "misc",
    "backup",
];
const PROTECTED_SUFFIXES: &[&str] =
    &[".lrdata", ".lrcat", ".app", ".photoslibrary", ".fcpbundle", ".cosessiondb", ".bundle", ".dvdmedia", ".aplibrary"];

fn is_protected(name: &str) -> bool {
    let n = name.to_lowercase();
    PROTECTED.contains(&n.as_str()) || n.starts_with('.') || PROTECTED_SUFFIXES.iter().any(|s| n.ends_with(s))
}

static GENERIC: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"^(new folder|untitled folder|folder|nová složka|neue[rs]? ordner|jauna mape|nauja mape|nouveau dossier|nuova cartella|nueva carpeta|новая папка|files|extracted|unzipped|unpacked|archive|contents?)( ?\(\d+\)| \d+)?$").unwrap()
});
static SUFFIX: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"([ _-](main|master|extracted|unzipped|files)|[ _-]?\(\d+\)| \d+)$").unwrap());

fn twin_name(outer: &str, inner: &str) -> bool {
    let (o, i) = (outer.trim().to_lowercase(), inner.trim().to_lowercase());
    !o.is_empty() && (i == o || SUFFIX.replace(&i, "") == SUFFIX.replace(&o, ""))
}

fn generic_name(name: &str) -> bool {
    GENERIC.is_match(&name.trim().to_lowercase())
}

#[derive(Default)]
pub struct FlattenOptions {
    pub online: HashMap<String, bool>,
    pub drive_id: String,
}

pub fn find_flatten(store: &Store, opt: &FlattenOptions) -> Result<Vec<Flat>> {
    let mut out = Vec::new();
    for d in store.drives().into_iter().filter(|d| opt.drive_id.is_empty() || d.id == opt.drive_id) {
        let es = store.entries(&d.id)?;
        let mut children: HashMap<&str, Vec<&Entry>> = HashMap::new();
        let mut dirs: Vec<&str> = Vec::new();
        for e in es.iter() {
            children.entry(e.dir()).or_default().push(e);
            if e.is_dir {
                dirs.push(&e.path);
            }
        }
        dirs.sort();
        for inner in dirs {
            let outer = parent(inner);
            let name = base(inner);
            if outer.is_empty() || is_protected(name) || is_protected(base(outer)) {
                continue;
            }
            let twin = twin_name(base(outer), name);
            if !twin && !generic_name(name) {
                continue;
            }
            let siblings: Vec<&&Entry> =
                children.get(outer).into_iter().flatten().filter(|k| k.path != inner && !skip_file(k.name())).collect();
            let alone = siblings.is_empty();
            let names: HashSet<String> = siblings.iter().map(|k| k.name().to_lowercase()).collect();
            let kids = children.get(inner).map(|v| v.as_slice()).unwrap_or(&[]);
            if kids.is_empty() || kids.iter().any(|k| names.contains(&k.name().to_lowercase())) {
                continue;
            }
            let reason = match (twin, alone) {
                (true, true) => "a folder inside a folder of the same name (often left by unzipping)".to_string(),
                (true, false) => "a folder of the same name inside it; its content can move up without name clashes".to_string(),
                (false, true) => format!("{name:?} says nothing; its content can move up"),
                (false, false) => format!("{name:?} says nothing; its content can move up without name clashes"),
            };
            out.push(Flat {
                drive_id: d.id.clone(),
                label: d.label.clone(),
                online: opt.online.get(&d.id).copied().unwrap_or(false),
                folder: outer.to_string(),
                inner: inner.to_string(),
                levels: vec![inner.to_string()],
                items: kids.len(),
                reason,
                after: join(outer, kids[0].name()),
            });
        }
    }
    // One change per folder at a time: flattening "A/A" first, "A/A/A" next run.
    let mut taken = HashSet::new();
    let mut kept: Vec<Flat> = out
        .into_iter()
        .filter(|f| {
            if taken.contains(&format!("{}\0{}", f.drive_id, f.folder)) {
                return false;
            }
            taken.insert(format!("{}\0{}", f.drive_id, f.inner));
            true
        })
        .collect();
    kept.sort_by(|a, b| a.label.cmp(&b.label).then(a.folder.cmp(&b.folder)));
    Ok(kept)
}

pub fn flatten_plan(store: &Store, f: &Flat) -> Plan {
    let mut p = Plan { kind: "flatten".into(), title: format!("Flatten {}:{}", f.label, f.folder), ..Default::default() };
    let mut kids: Vec<String> =
        store.entries(&f.drive_id).map(|es| es.iter().filter(|e| e.dir() == f.inner).map(|e| e.path.clone()).collect()).unwrap_or_default();
    kids.sort();
    for k in kids {
        p.steps.push(Step::new(ops::MOVE, &f.drive_id, &k, &join(&f.folder, base(&k)), "moved up one level"));
    }
    for l in f.levels.iter().rev() {
        p.steps.push(Step::new(ops::RMDIR, &f.drive_id, l, "", "now empty"));
    }
    p
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    fn file(p: &str, size: i64) -> Entry {
        Entry { path: p.into(), size, mod_time: 100, ..Default::default() }
    }
    fn dir(p: &str) -> Entry {
        Entry { path: p.into(), is_dir: true, ..Default::default() }
    }

    #[test]
    fn matches_folders_and_plans_a_merge() {
        let cat = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "Work".into(), ..Default::default() }).unwrap();
        st.put_drive(Drive { id: "b".into(), label: "Backup".into(), role: "backup".into(), ..Default::default() }).unwrap();
        let names = ["1.jpg", "2.jpg", "3.jpg", "4.jpg"];
        let mut a = vec![dir("Trip")];
        a.extend(names.iter().map(|n| file(&format!("Trip/{n}"), 5000)));
        a.push(file("Trip/new.jpg", 7000));
        st.save_entries("a", a).unwrap();
        let mut b = vec![dir("Old"), dir("Old/Trip copy")];
        b.extend(names.iter().map(|n| file(&format!("Old/Trip copy/{n}"), 5000)));
        st.save_entries("b", b).unwrap();
        let ms = compare(&st, &CompareOptions::default()).unwrap();
        assert_eq!(ms.len(), 1, "{ms:?}");
        let m = &ms[0];
        assert_eq!((m.relation.as_str(), m.common), (SUBSET, 4));
        assert_eq!(m.reason, "the other one is on a backup drive");
        assert!(merge_plan(&st, m).steps.is_empty(), "the home folder already has everything");
    }

    #[test]
    fn finds_nesting_to_flatten() {
        let cat = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "A".into(), ..Default::default() }).unwrap();
        st.save_entries(
            "a",
            vec![dir("Shoot"), dir("Shoot/Shoot"), file("Shoot/Shoot/1.jpg", 9), dir("DCIM"), dir("DCIM/DCIM"), file("DCIM/DCIM/x.jpg", 9)],
        )
        .unwrap();
        let fs = find_flatten(&st, &FlattenOptions::default()).unwrap();
        assert_eq!(fs.len(), 1);
        assert_eq!(fs[0].after, "Shoot/1.jpg");
        let p = flatten_plan(&st, &fs[0]);
        assert_eq!(p.steps.len(), 2);
        assert!(ops::check(&p).is_ok());
    }
}
