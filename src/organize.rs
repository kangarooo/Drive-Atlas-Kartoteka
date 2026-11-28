//! Renaming and sorting by templates such as "{date:YYYY-MM-DD}_{name}" or
//! "{date:YYYY}/{date:MM}", always as plans (shown first, undoable).
//! RAW+JPEG pairs and sidecars (.xmp …) move together and keep one name.

use std::collections::{BTreeSet, HashMap, HashSet};
use std::sync::LazyLock;

use anyhow::{anyhow, bail, Result};
use chrono::{Local, TimeZone};
use regex::Regex;
use serde::Serialize;

use crate::catalog::{Entry, Store};
use crate::media::{self, Kind};
use crate::ops::{self, Plan, Step};
use crate::query;

/// What a template can use.
#[derive(Clone, Debug, Default)]
pub struct Context {
    pub name: String,
    pub ext: String,
    pub folder: String,
    pub parent: String,
    pub camera: String,
    pub drive: String,
    pub time: i64,
    pub seq: usize,
    pub vars: HashMap<String, String>,
}

static FIELD: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\{([a-zA-Z_]+)(?::([^}]*))?\}").unwrap());
const FIELDS: &[&str] = &["name", "ext", "date", "seq", "folder", "parent", "camera", "drive"];

pub fn check(tmpl: &str, vars: &HashMap<String, String>) -> Result<()> {
    if tmpl.trim().is_empty() {
        bail!("empty template");
    }
    if tmpl.matches('{').count() != tmpl.matches('}').count() {
        bail!("unbalanced braces in {tmpl:?}");
    }
    for c in FIELD.captures_iter(tmpl) {
        let k = &c[1];
        if !FIELDS.contains(&k) && !vars.contains_key(k) {
            bail!("{{{k}}} has no value: add --set {k}=… (fields: name ext date seq folder parent camera drive)");
        }
    }
    Ok(())
}

/// Fills in a template; `allow_slash` lets it make folders.
pub fn render(tmpl: &str, c: &Context, allow_slash: bool) -> String {
    let out = FIELD.replace_all(tmpl, |m: &regex::Captures| {
        let arg = m.get(2).map(|a| a.as_str()).unwrap_or("");
        let v = match &m[1] {
            "name" => c.name.clone(),
            "ext" => c.ext.clone(),
            "date" => format_date(c.time, if arg.is_empty() { "YYYY-MM-DD" } else { arg }),
            "seq" => format!("{:0w$}", c.seq, w = arg.parse::<usize>().unwrap_or(1)),
            "folder" => c.folder.clone(),
            "parent" => c.parent.clone(),
            "camera" => c.camera.clone(),
            "drive" => c.drive.clone(),
            k => c.vars.get(k).cloned().unwrap_or_default(),
        };
        clean(&v, false)
    });
    tidy_name(&clean(&out, allow_slash))
}

/// YYYY YY MM DD hh mm ss in local time; everything else as written.
pub fn format_date(unix: i64, f: &str) -> String {
    let Some(t) = Local.timestamp_opt(unix, 0).single() else { return String::new() };
    let mut fmt = String::new();
    let mut rest = f;
    'outer: while !rest.is_empty() {
        for (tok, spec) in [("YYYY", "%Y"), ("YY", "%y"), ("MM", "%m"), ("DD", "%d"), ("hh", "%H"), ("mm", "%M"), ("ss", "%S")] {
            if let Some(r) = rest.strip_prefix(tok) {
                fmt += spec;
                rest = r;
                continue 'outer;
            }
        }
        let ch = rest.chars().next().unwrap();
        if ch == '%' {
            fmt += "%%";
        } else {
            fmt.push(ch);
        }
        rest = &rest[ch.len_utf8()..];
    }
    t.format(&fmt).to_string()
}

fn clean(s: &str, allow_slash: bool) -> String {
    s.chars()
        .filter(|c| !c.is_control())
        .map(|c| match c {
            '\\' | ':' | '*' | '?' | '"' | '<' | '>' | '|' => '-',
            '/' if !allow_slash => '-',
            c => c,
        })
        .collect()
}

fn tidy_name(s: &str) -> String {
    let parts: Vec<String> = s
        .split('/')
        .map(|p| {
            let mut p = p.to_string();
            for d in ["__", "--", "  ", "_-", "-_", " _", "_ "] {
                while p.contains(d) {
                    p = p.replace(d, &d[..1]);
                }
            }
            let p = p.trim_matches(|c| " _-.".contains(c));
            if p.is_empty() {
                "unnamed".to_string()
            } else {
                p.to_string()
            }
        })
        .collect();
    parts.join("/")
}

#[derive(Default)]
pub struct Options {
    /// Also files in sub-folders.
    pub recursive: bool,
    /// Search words, e.g. "type:photo" or "ext:jpg,cr2".
    pub filter: String,
    /// Values for custom {fields}.
    pub vars: HashMap<String, String>,
}

struct Item {
    /// Main file first (JPEG, then RAW, other, sidecars).
    files: Vec<Entry>,
    when: i64,
    base: String,
}

fn base_of(p: &str) -> &str {
    let name = p.rsplit('/').next().unwrap_or(p);
    name.rfind('.').map(|i| &name[..i]).unwrap_or(name)
}

fn ext_of(p: &str) -> &str {
    let name = p.rsplit('/').next().unwrap_or(p);
    name.rfind('.').map(|i| &name[i..]).unwrap_or("")
}

fn rank(e: &Entry) -> u8 {
    let ext = e.ext();
    match ext.as_str() {
        "jpg" | "jpeg" => 0,
        "xmp" | "pp3" | "dop" | "on1" | "aae" => 3,
        _ if media::kind_of(&ext) == Kind::Raw => 1,
        _ => 2,
    }
}

fn collect(store: &Store, drive_id: &str, folder: &str, opt: &Options) -> Result<Vec<Item>> {
    let q = if opt.filter.trim().is_empty() { None } else { Some(query::parse(&opt.filter)?) };
    let folder = folder.trim_matches('/');
    let mut groups: HashMap<String, Item> = HashMap::new();
    let mut order = Vec::new();
    for e in store.entries(drive_id)?.iter().filter(|e| !e.is_dir) {
        let dir = e.dir();
        let inside =
            if opt.recursive { folder.is_empty() || dir == folder || dir.starts_with(&format!("{folder}/")) } else { dir == folder };
        if !inside {
            continue;
        }
        let key = format!("{dir}\0{}", base_of(&e.path).to_lowercase());
        groups
            .entry(key.clone())
            .or_insert_with(|| {
                order.push(key);
                Item { files: Vec::new(), when: 0, base: base_of(&e.path).to_string() }
            })
            .files
            .push(e.clone());
    }
    let mut out = Vec::new();
    for k in order {
        let mut g = groups.remove(&k).unwrap();
        g.files.sort_by_key(rank);
        if let Some(q) = &q {
            if !q.is_empty() && !g.files.iter().any(|f| q.match_entry(f)) {
                continue;
            }
        }
        g.when = g.files.iter().find(|f| f.taken != 0).map(|f| f.taken).unwrap_or(g.files[0].mod_time);
        out.push(g);
    }
    out.sort_by(|a, b| a.when.cmp(&b.when).then(a.files[0].path.cmp(&b.files[0].path)));
    Ok(out)
}

fn base(p: &str) -> &str {
    p.rsplit('/').next().unwrap_or(p)
}

fn parent(dir: &str) -> &str {
    dir.rfind('/').map(|i| &dir[..i]).unwrap_or("")
}

fn join(dir: &str, name: &str) -> String {
    if dir.is_empty() {
        name.to_string()
    } else {
        format!("{dir}/{name}")
    }
}

fn display_folder(f: &str) -> &str {
    match f.trim_matches('/') {
        "" => "/",
        f => f,
    }
}

fn ctx_for(it: &Item, seq: usize, label: &str, vars: &HashMap<String, String>) -> Context {
    let main = &it.files[0];
    let dir = main.dir();
    Context {
        name: it.base.clone(),
        ext: main.ext(),
        folder: if dir.is_empty() { label.to_string() } else { base(dir).to_string() },
        parent: base(parent(dir)).to_string(),
        camera: it.files.iter().find(|f| !f.camera.is_empty()).map(|f| f.camera.clone()).unwrap_or_default(),
        drive: label.to_string(),
        time: it.when,
        seq,
        vars: vars.clone(),
    }
}

fn existing(store: &Store, drive_id: &str) -> HashSet<String> {
    store.entries(drive_id).map(|es| es.iter().map(|e| e.path.to_lowercase()).collect()).unwrap_or_default()
}

/// The base name, or "base-2", "base-3" … if any file of the group would clash.
fn unique(taken: &HashSet<String>, dir: &str, b: &str, files: &[Entry]) -> String {
    let free = |b: &str| files.iter().all(|f| !taken.contains(&join(dir, &format!("{b}{}", ext_of(&f.path))).to_lowercase()));
    if free(b) {
        return b.to_string();
    }
    (2..).map(|n| format!("{b}-{n}")).find(|c| free(c)).unwrap()
}

pub fn rename_plan(store: &Store, drive_id: &str, folder: &str, tmpl: &str, opt: &Options) -> Result<Plan> {
    let d = store.drive(drive_id).ok_or_else(|| anyhow!("unknown drive"))?;
    if tmpl.contains('/') {
        bail!("a name template can't contain \"/\"; use sort to move files into folders");
    }
    check(tmpl, &opt.vars)?;
    let items = collect(store, drive_id, folder, opt)?;
    let mut p =
        Plan { kind: "rename".into(), title: format!("Rename {}:{} to {tmpl}", d.label, display_folder(folder)), ..Default::default() };
    let mut taken = existing(store, drive_id);
    for it in &items {
        for f in &it.files {
            taken.remove(&f.path.to_lowercase());
        }
    }
    let mut seq: HashMap<String, usize> = HashMap::new();
    for it in &items {
        let dir = it.files[0].dir().to_string();
        let n = seq.entry(dir.clone()).or_insert(0);
        *n += 1;
        let b = render(tmpl, &ctx_for(it, *n, &d.label, &opt.vars), false);
        let nb = unique(&taken, &dir, &b, &it.files);
        for f in &it.files {
            let to = join(&dir, &format!("{nb}{}", ext_of(&f.path)));
            taken.insert(to.to_lowercase());
            if to != f.path {
                p.steps.push(Step::new(ops::MOVE, drive_id, &f.path, &to, "renamed by template"));
            }
        }
    }
    Ok(order_steps(p))
}

/// Inside the folder being sorted (default).
pub const IN_FOLDER: &str = "folder";
/// Next to it, in its parent folder.
pub const IN_PARENT: &str = "parent";
/// From the drive root.
pub const IN_ROOT: &str = "root";

pub fn sort_plan(store: &Store, drive_id: &str, folder: &str, pattern: &str, place: &str, opt: &Options) -> Result<Plan> {
    let d = store.drive(drive_id).ok_or_else(|| anyhow!("unknown drive"))?;
    check(pattern, &opt.vars)?;
    let items = collect(store, drive_id, folder, opt)?;
    let folder_t = folder.trim_matches('/');
    let root = match place {
        IN_ROOT => "",
        IN_PARENT => parent(folder_t),
        _ => folder_t,
    };
    let mut p =
        Plan { kind: "sort".into(), title: format!("Sort {}:{} into {pattern}", d.label, display_folder(folder)), ..Default::default() };
    let mut taken = existing(store, drive_id);
    let mut seq: HashMap<String, usize> = HashMap::new();
    for it in &items {
        let dir = it.files[0].dir().to_string();
        let n = seq.entry(dir.clone()).or_insert(0);
        *n += 1;
        let target = join(root, &render(pattern, &ctx_for(it, *n, &d.label, &opt.vars), true));
        if target == dir {
            continue;
        }
        for f in &it.files {
            taken.remove(&f.path.to_lowercase());
        }
        let nb = unique(&taken, &target, &it.base, &it.files);
        for f in &it.files {
            let to = join(&target, &format!("{nb}{}", ext_of(&f.path)));
            taken.insert(to.to_lowercase());
            p.steps.push(Step::new(ops::MOVE, drive_id, &f.path, &to, &format!("sorted by {pattern}")));
        }
    }
    Ok(with_emptied_folders(store, p))
}

/// Adds steps removing the folders sorting leaves empty.
fn with_emptied_folders(store: &Store, mut p: Plan) -> Plan {
    let Some(drive) = p.steps.first().map(|s| s.drive.clone()) else { return p };
    let moved: HashSet<&str> = p.steps.iter().map(|s| s.from.as_str()).collect();
    let es = store.entries(&drive).unwrap_or_default();
    let (mut keep, mut losing) = (HashSet::new(), BTreeSet::new());
    for e in es.iter().filter(|e| !e.is_dir) {
        let mut d = e.dir();
        while !d.is_empty() {
            if moved.contains(e.path.as_str()) {
                losing.insert(d.to_string());
            } else {
                keep.insert(d.to_string());
            }
            d = parent(d);
        }
    }
    for s in &p.steps {
        let mut d = parent(&s.to);
        while !d.is_empty() {
            keep.insert(d.to_string());
            d = parent(d);
        }
    }
    for e in es.iter().filter(|e| e.is_dir && !losing.contains(&e.path)) {
        let mut d = e.dir();
        while !d.is_empty() {
            keep.insert(d.to_string());
            d = parent(d);
        }
    }
    for d in losing.iter().rev().filter(|d| !keep.contains(*d)) {
        p.steps.push(Step::new(ops::RMDIR, &drive, d, "", "empty after sorting"));
    }
    p
}

/// Orders renames so none overwrites a file that is still to be renamed;
/// a cycle (a→b, b→a) goes through a temporary name.
fn order_steps(mut p: Plan) -> Plan {
    let mut src: HashMap<String, usize> = p.steps.iter().enumerate().map(|(i, s)| (s.from.to_lowercase(), i)).collect();
    let mut done = vec![false; p.steps.len()];
    let mut out = Vec::new();
    let mut left = p.steps.len();
    while left > 0 {
        let mut progress = false;
        for i in 0..p.steps.len() {
            if done[i] {
                continue;
            }
            if src.get(&p.steps[i].to.to_lowercase()).is_some_and(|&j| !done[j] && j != i) {
                continue; // its target is still occupied
            }
            out.push(p.steps[i].clone());
            done[i] = true;
            left -= 1;
            progress = true;
        }
        if progress {
            continue;
        }
        if let Some(i) = (0..p.steps.len()).find(|&i| !done[i]) {
            let s = &p.steps[i];
            let tmp = format!("{}.drive-atlas-renaming", s.from);
            out.push(Step::new(ops::MOVE, &s.drive, &s.from, &tmp, "temporary name while renaming"));
            src.remove(&s.from.to_lowercase());
            src.insert(tmp.to_lowercase(), i);
            p.steps[i].from = tmp;
        }
    }
    p.steps = out;
    p
}

/// A folder that would be clearer sorted by date.
#[derive(Clone, Debug, Serialize)]
pub struct Finding {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub online: bool,
    pub folder: String,
    pub files: usize,
    /// Different capture days among the photos.
    pub days: usize,
    pub reason: String,
    /// Suggested sort pattern.
    pub pattern: String,
    /// Where the new folders go: folder or parent.
    #[serde(rename = "where")]
    pub place: String,
    /// Where the first file would go.
    pub example: String,
}

static MESSY: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)^(new folder|untitled folder|nauja mape|jauna mape|neuer ordner|nouveau dossier)( ?\(\d+\)| \d+)?$|(^|[ _-])(copy|kopija|kopie)( ?\(?\d+\)?)?$|^(misc|stuff|temp|tmp|unsorted|nesakārtoti|dažādi|to sort|sort me|download(s)?)$").unwrap()
});
static CAMERA_DUMP: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?i)^(dcim|\d{3}[a-z_]{5}|\d{3}canon|\d{3}nikon|\d{3}msdcf|\d{3}_fuji|\d{3}olymp|\d{3}gopro|camera|camera roll|import(ed)?|card)$").unwrap()
});

#[derive(Default)]
pub struct SuggestOptions {
    pub online: HashMap<String, bool>,
    pub drive_id: String,
    /// Photos from at least this many days in one folder (default 3).
    pub min_days: usize,
}

pub fn messy(store: &Store, opt: &SuggestOptions) -> Result<Vec<Finding>> {
    let min_days = if opt.min_days == 0 { 3 } else { opt.min_days };
    let mut out = Vec::new();
    for d in store.drives().into_iter().filter(|d| opt.drive_id.is_empty() || d.id == opt.drive_id) {
        let es = store.entries(&d.id)?;
        let mut st: std::collections::BTreeMap<&str, (usize, HashSet<String>, &Entry)> = Default::default();
        for e in es.iter().filter(|e| !e.is_dir) {
            let s = st.entry(e.dir()).or_insert_with(|| (0, HashSet::new(), e));
            s.0 += 1;
            if media::is_photo(&e.ext()) {
                s.1.insert(format_date(if e.taken != 0 { e.taken } else { e.mod_time }, "YYYY-MM-DD"));
            }
        }
        for (dir, (files, days, first)) in st {
            let name = base(dir);
            let on_card = dir.to_lowercase().contains("dcim");
            let reason = if !dir.is_empty() && MESSY.is_match(name) {
                format!("the name {name:?} doesn't say what's inside")
            } else if days.len() >= min_days && files >= 20 && !on_card {
                format!("photos from {} different days in one folder", days.len())
            } else if CAMERA_DUMP.is_match(name) && !on_card && !days.is_empty() {
                "a camera folder copied as it was".to_string()
            } else {
                continue;
            };
            let (pattern, place, root) = if days.len() <= 1 && !dir.is_empty() {
                ("{date:YYYY-MM-DD}_{folder}", IN_PARENT, parent(dir))
            } else {
                ("{date:YYYY}/{date:YYYY-MM-DD}", IN_FOLDER, dir)
            };
            let t = if first.taken != 0 { first.taken } else { first.mod_time };
            let c = Context { time: t, folder: name.to_string(), name: base_of(&first.path).to_string(), ..Default::default() };
            out.push(Finding {
                drive_id: d.id.clone(),
                label: d.label.clone(),
                online: opt.online.get(&d.id).copied().unwrap_or(false),
                folder: dir.to_string(),
                files,
                days: days.len(),
                reason,
                pattern: pattern.into(),
                place: place.into(),
                example: join(root, &format!("{}/{}", render(pattern, &c, true), first.name())),
            });
        }
    }
    out.sort_by_key(|f| std::cmp::Reverse(f.files));
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    #[test]
    fn templates() {
        let t = Local.with_ymd_and_hms(2026, 3, 9, 14, 5, 0).unwrap().timestamp();
        let c = Context { name: "IMG_1".into(), time: t, seq: 7, camera: "X-T5".into(), ..Default::default() };
        assert_eq!(render("{date:YYYY-MM-DD}_{seq:3}_{camera}", &c, false), "2026-03-09_007_X-T5");
        assert_eq!(render("{date:YYYY}/{date:MM}", &c, true), "2026/03");
        assert_eq!(render("__{name}  -", &c, false), "IMG_1");
        assert!(check("{nope}", &HashMap::new()).is_err());
    }

    #[test]
    fn rename_keeps_pairs_and_breaks_cycles() {
        let cat = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "A".into(), ..Default::default() }).unwrap();
        let e = |p: &str, t| Entry { path: p.into(), size: 1, mod_time: t, ..Default::default() };
        st.save_entries("a", vec![e("S/b.jpg", 100), e("S/b.cr2", 100), e("S/a.jpg", 200)]).unwrap();
        // Ordered by time: b → x1, a → x2 (no cycle); then a swap to check cycles.
        let p = rename_plan(&st, "a", "S", "x{seq}", &Options::default()).unwrap();
        let tos: Vec<&str> = p.steps.iter().map(|s| s.to.as_str()).collect();
        assert_eq!(tos, ["S/x1.jpg", "S/x1.cr2", "S/x2.jpg"]);
        st.save_entries("a", vec![e("S/x1.jpg", 200), e("S/x2.jpg", 100)]).unwrap();
        let p = rename_plan(&st, "a", "S", "x{seq}", &Options::default()).unwrap();
        assert_eq!(p.steps.len(), 3, "{:?}", p.steps);
        assert!(p.steps[0].to.ends_with(".drive-atlas-renaming"));
        assert!(ops::check(&p).is_ok());
    }

    #[test]
    fn sort_by_date_and_remove_empty_folders() {
        let cat = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "A".into(), ..Default::default() }).unwrap();
        let t = Local.with_ymd_and_hms(2025, 7, 1, 12, 0, 0).unwrap().timestamp();
        st.save_entries(
            "a",
            vec![
                Entry { path: "Dump".into(), is_dir: true, ..Default::default() },
                Entry { path: "Dump/New folder".into(), is_dir: true, ..Default::default() },
                Entry { path: "Dump/New folder/1.jpg".into(), size: 1, taken: t, ..Default::default() },
            ],
        )
        .unwrap();
        let o = Options { recursive: true, ..Default::default() };
        let p = sort_plan(&st, "a", "Dump", "{date:YYYY}/{date:MM}", IN_FOLDER, &o).unwrap();
        assert_eq!(p.steps[0].to, "Dump/2025/07/1.jpg");
        assert_eq!((p.steps[1].op.as_str(), p.steps[1].from.as_str()), (ops::RMDIR, "Dump/New folder"));
        let f = messy(&st, &SuggestOptions::default()).unwrap();
        assert_eq!(f[0].folder, "Dump/New folder");
    }
}
