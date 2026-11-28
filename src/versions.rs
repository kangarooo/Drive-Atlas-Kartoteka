//! Versions of the same document scattered around: "report.docx",
//! "report (2).docx", "Copy of report final v3.docx". Groups them, picks the
//! newest as the main one, and plans clear names for the rest.

use std::collections::{HashMap, HashSet};
use std::sync::LazyLock;

use anyhow::Result;
use regex::Regex;
use serde::Serialize;

use crate::catalog::{Entry, Store};
use crate::media::{self, Kind};
use crate::ops::{self, Plan, Step};

#[derive(Clone, Debug, Serialize)]
pub struct Member {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub path: String,
    pub size: i64,
    #[serde(rename = "mtime")]
    pub mod_time: i64,
    pub online: bool,
    /// Index of an earlier member with the same content, or -1.
    pub copy: i64,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub main: bool,
    /// A clearer name for a side version.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub suggested: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct Family {
    /// Normalised name, e.g. "report.docx".
    pub key: String,
    pub name: String,
    pub members: Vec<Member>,
    /// Distinct contents.
    pub versions: usize,
}

#[derive(Default)]
pub struct Options {
    pub online: HashMap<String, bool>,
    /// Only families with a member on this drive.
    pub drive_id: String,
    /// Also non-document files (default: documents only).
    pub all_kinds: bool,
}

const EDITABLE: &[&str] = &["psd", "psb", "ai", "indd", "afphoto", "afdesign", "sketch", "fig", "xcf", "kra", "svg"];
const GENERIC: &[&str] =
    &["index", "readme", "license", "notes", "document", "untitled", "new document", "doc", "file", "data", "test", "main", "page"];

fn re(s: &str) -> Regex {
    Regex::new(s).unwrap()
}

static COPY_OF: LazyLock<Regex> = LazyLock::new(|| re(r"^(copy of |kopija no |копия )"));
static SIDE: LazyLock<Regex> = LazyLock::new(|| re(r"__v\d+_\d{4}-\d{2}-\d{2}(_from-[^.]*)?$"));
static TRIMS: LazyLock<Vec<Regex>> = LazyLock::new(|| {
    [
        r"\s*[\(\[]\d{1,3}[\)\]]$",
        r"[\s_\-]*(-\s*)?(copy|kopija|kopie|copia|копия)(\s*\d+)?$",
        r"[\s_\-\.]*(v|ver|version|rev|r)[\s_\-\.]?\d{1,3}([\._]\d{1,3})?$",
        r"[\s_\-\.]*(\d{4}[\-_\.]?\d{2}[\-_\.]?\d{2}|\d{2}[\-_\.]\d{2}[\-_\.]\d{2,4})$",
        r"[\s_\-]*(final|finals|galīgais|galigais|gala|last|latest|new|jauns|old|vecs|edited|edit|labots|draft|melnraksts|corrected|updated|revised|fixed|ok|done|signed|parakstīts)$",
        r"[\s_\-]+\d{1,2}$",
    ]
    .iter()
    .map(|s| re(s))
    .collect()
});

/// (stem, ".ext") the way Go's path.Ext splits a name.
fn split_ext(name: &str) -> (&str, &str) {
    match name.rfind('.') {
        Some(i) => (&name[..i], &name[i..]),
        None => (name, ""),
    }
}

/// The name with copy/version/date/"final" decorations taken off.
pub fn normalize(name: &str) -> String {
    let (stem, ext) = split_ext(name);
    let ext = ext.trim_start_matches('.').to_lowercase();
    let mut base = stem.to_lowercase().trim().to_string();
    base = SIDE.replace(&base, "").into_owned();
    base = COPY_OF.replace(&base, "").into_owned();
    for _ in 0..6 {
        let before = base.clone();
        for r in TRIMS.iter() {
            base = r.replace(&base, "").trim().to_string();
        }
        if base == before {
            break;
        }
    }
    let base: String = base.chars().map(|c| if c == '_' || c == '-' || c == '.' || c.is_whitespace() { ' ' } else { c }).collect();
    let base = base.split_whitespace().collect::<Vec<_>>().join(" ");
    if base.is_empty() {
        return String::new();
    }
    format!("{base}.{ext}")
}

fn wanted(ext: &str, all: bool) -> bool {
    let k = media::kind_of(ext);
    if all {
        return !matches!(k, Kind::Image | Kind::Raw | Kind::Video | Kind::Audio);
    }
    k == Kind::Doc || EDITABLE.contains(&ext)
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
    false // unknown: treat as a different version
}

pub fn find(store: &Store, opt: &Options) -> Result<Vec<Family>> {
    let mut groups: HashMap<String, Vec<(String, Entry)>> = HashMap::new();
    let mut labels = HashMap::new();
    for d in store.drives() {
        labels.insert(d.id.clone(), d.label.clone());
        for e in store.entries(&d.id)?.iter() {
            if e.is_dir || e.size == 0 || !wanted(&e.ext(), opt.all_kinds) {
                continue;
            }
            if e.name().starts_with("~$") || e.name().starts_with(".~lock") {
                continue; // Office lock files
            }
            let k = normalize(e.name());
            if k.is_empty() || GENERIC.contains(&split_ext(&k).0) {
                continue;
            }
            groups.entry(k).or_default().push((d.id.clone(), e.clone()));
        }
    }
    let mut out = Vec::new();
    for (k, rs) in groups {
        if rs.len() < 2 || (!opt.drive_id.is_empty() && !rs.iter().any(|r| r.0 == opt.drive_id)) {
            continue;
        }
        let names: HashSet<String> = rs.iter().map(|r| r.1.name().to_lowercase()).collect();
        if names.len() < 2 {
            continue; // the same name everywhere: that's duplicates, not versions
        }
        out.push(build(k, rs, &labels, &opt.online));
    }
    out.sort_by(|a, b| b.versions.cmp(&a.versions).then(a.key.cmp(&b.key)));
    Ok(out)
}

fn build(key: String, mut rs: Vec<(String, Entry)>, labels: &HashMap<String, String>, online: &HashMap<String, bool>) -> Family {
    rs.sort_by(|a, b| b.1.mod_time.cmp(&a.1.mod_time).then(a.1.path.cmp(&b.1.path)));
    let main_name = rs[0].1.name().to_string();
    let mut members = Vec::new();
    let mut distinct = 0;
    for (i, (d, e)) in rs.iter().enumerate() {
        let copy = (0..i).find(|&j| same_content(&rs[j].1, e)).map(|j| j as i64).unwrap_or(-1);
        if copy < 0 {
            distinct += 1;
        }
        members.push(Member {
            drive_id: d.clone(),
            label: labels.get(d).cloned().unwrap_or_default(),
            path: e.path.clone(),
            size: e.size,
            mod_time: e.mod_time,
            online: online.get(d).copied().unwrap_or(false),
            copy,
            main: i == 0,
            suggested: String::new(),
        });
    }
    let mut ver = distinct;
    for (i, m) in members.iter_mut().enumerate() {
        if m.copy >= 0 {
            continue;
        }
        if i > 0 {
            let folder = parent(&m.path).rsplit('/').next().unwrap_or("");
            m.suggested = side_name(&main_name, ver, m.mod_time, folder);
        }
        ver = ver.saturating_sub(1);
    }
    Family { key, name: main_name, members, versions: distinct }
}

fn parent(p: &str) -> &str {
    p.rfind('/').map(|i| &p[..i]).unwrap_or("")
}

fn join(dir: &str, name: &str) -> String {
    if dir.is_empty() {
        name.to_string()
    } else {
        format!("{dir}/{name}")
    }
}

/// "report__v2_2026-03-01_from-Old.docx".
pub fn side_name(main_name: &str, n: usize, mtime: i64, folder: &str) -> String {
    let (base, ext) = split_ext(main_name);
    let date = chrono::DateTime::from_timestamp(mtime, 0)
        .map(|t| t.with_timezone(&chrono::Local).format("%Y-%m-%d").to_string())
        .unwrap_or_default();
    let mut s = format!("{base}__v{n}_{date}");
    if !folder.is_empty() && folder != "." && folder != "/" {
        let safe: String = folder.chars().map(|c| if "/\\:*?\"<>|".contains(c) || c.is_whitespace() { '-' } else { c }).collect();
        let mut cut = safe.len().min(40);
        while !safe.is_char_boundary(cut) {
            cut -= 1;
        }
        s += &format!("_from-{}", &safe[..cut]);
    }
    s + ext
}

/// Give side versions clear names where they are.
pub const RENAME_IN_PLACE: &str = "rename";
/// Gather them in a _versions folder next to the main one.
pub const COLLECT: &str = "collect";

pub fn plan(f: &Family, mode: &str) -> Plan {
    let mut p = Plan { kind: "versions".into(), title: format!("Versions of {}", f.name), ..Default::default() };
    let Some(main) = f.members.first() else { return p };
    for m in f.members.iter().skip(1).filter(|m| !m.suggested.is_empty()) {
        if mode == COLLECT {
            let to = join(&join(parent(&main.path), "_versions"), &m.suggested);
            let mut s = Step::new(ops::MOVE, &m.drive_id, &m.path, &to, "older version, kept next to the main one");
            if m.drive_id != main.drive_id {
                s.op = ops::COPY.into();
                s.to_drive = main.drive_id.clone();
            }
            p.steps.push(s);
        } else {
            let to = join(parent(&m.path), &m.suggested);
            p.steps.push(Step::new(ops::MOVE, &m.drive_id, &m.path, &to, "older version, renamed so it's clear which one is current"));
        }
    }
    p
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    #[test]
    fn normalizes_names() {
        for n in ["report.docx", "Report (2).docx", "Copy of report final v3.docx", "report_2026-03-01.DOCX", "report - Copy.docx"] {
            assert_eq!(normalize(n), "report.docx", "{n}");
        }
        assert_eq!(normalize("Līgums galīgais.pdf"), "līgums.pdf");
        assert_eq!(normalize(&side_name("report.docx", 2, 0, "Old stuff")), "report.docx");
    }

    #[test]
    fn families_and_plan() {
        let cat = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "A".into(), ..Default::default() }).unwrap();
        let e = |p: &str, size, t| Entry { path: p.into(), size, mod_time: t, ..Default::default() };
        st.save_entries("a", vec![e("Work/report.docx", 10, 300), e("Old/report v1.docx", 8, 100), e("report (2).docx", 9, 200)]).unwrap();
        let fs = find(&st, &Options::default()).unwrap();
        assert_eq!(fs.len(), 1);
        assert_eq!((fs[0].versions, fs[0].members[0].path.as_str()), (3, "Work/report.docx"));
        let p = plan(&fs[0], COLLECT);
        assert_eq!(p.steps.len(), 2);
        assert!(p.steps[0].to.starts_with("Work/_versions/report__v2_"));
        assert!(ops::check(&p).is_ok());
    }
}
