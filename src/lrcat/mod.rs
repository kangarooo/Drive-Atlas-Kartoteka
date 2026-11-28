//! Lightroom Classic catalogs on catalogued drives: which folders they
//! manage, so plans that would move those folders warn first (Lightroom
//! would show the photos as missing).

mod sqlite;

use std::collections::{HashMap, HashSet};
use std::path::{Path, PathBuf};

use anyhow::{bail, Result};
use serde::{Deserialize, Serialize};

use crate::catalog::Store;
use crate::gotime::GoTime;
use crate::ops::{self, Plan};

/// The folders a catalog manages, as absolute paths with forward slashes
/// the way Lightroom stores them ("C:/Photos/2024/Smith").
pub fn folders(catalog: &Path) -> Result<Vec<String>> {
    let db = sqlite::Db::open(catalog)?;
    let roots: HashMap<i64, String> = db
        .rows("AgLibraryRootFolder")?
        .into_iter()
        .filter_map(|r| Some((r.get("id_local")?.int()?, r.get("absolutePath")?.text()?.to_string())))
        .collect();
    let mut seen = HashSet::new();
    let mut out = Vec::new();
    for f in db.rows("AgLibraryFolder")? {
        let root = f.get("rootFolder").and_then(|v| v.int()).unwrap_or(-1);
        let rel = f.get("pathFromRoot").and_then(|v| v.text()).unwrap_or("");
        let Some(base) = roots.get(&root) else { continue };
        let p = format!("{base}{rel}").replace('\\', "/").trim_end_matches('/').to_string();
        if !p.is_empty() && seen.insert(p.clone()) {
            out.push(p);
        }
    }
    out.sort();
    if out.is_empty() {
        let name = catalog.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
        bail!("{name} manages no folders");
    }
    Ok(out)
}

/// A Lightroom catalog found on a drive, with its folders mapped onto drives.
#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct Known {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    /// The .lrcat file on that drive.
    pub path: String,
    pub read: GoTime,
    #[serde(default)]
    pub folders: Option<Vec<Mapped>>,
    /// Folders on drives Drive Atlas doesn't know.
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub unmapped: Vec<String>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub error: String,
}

impl Known {
    pub fn folders(&self) -> &[Mapped] {
        self.folders.as_deref().unwrap_or(&[])
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
pub struct Mapped {
    #[serde(rename = "drive")]
    pub drive_id: String,
    /// Path on that drive ("" = the drive root).
    pub path: String,
}

fn known_file(store: &Store) -> PathBuf {
    store.home.join("lightroom.json")
}

pub fn load(store: &Store) -> Vec<Known> {
    std::fs::read(known_file(store)).ok().and_then(|b| serde_json::from_slice(&b).ok()).unwrap_or_default()
}

/// Reads the catalogs on connected drives again; remembers those on unplugged ones.
pub fn refresh(store: &Store, roots: &ops::Roots) -> Result<Vec<Known>> {
    let old = load(store);
    let mut out = Vec::new();
    let mut seen = HashSet::new();
    for d in store.drives() {
        let root = roots.get(&d.id);
        for e in store.entries(&d.id).unwrap_or_default().iter() {
            if e.is_dir || e.ext() != "lrcat" || e.path.contains("/.") {
                continue;
            }
            seen.insert(format!("{}|{}", d.id, e.path));
            let Some(root) = root else {
                out.extend(old.iter().filter(|k| k.drive_id == d.id && k.path == e.path).cloned()); // keep what was read before
                continue;
            };
            let mut k =
                Known { drive_id: d.id.clone(), label: d.label.clone(), path: e.path.clone(), read: GoTime::now(), ..Default::default() };
            let mut mapped = Vec::new();
            match folders(&root.join(&e.path)) {
                Ok(fs) => {
                    for f in fs {
                        match map_path(store, roots, &f) {
                            Some(m) => mapped.push(m),
                            None => k.unmapped.push(f),
                        }
                    }
                }
                Err(err) => k.error = err.to_string(),
            }
            if !mapped.is_empty() {
                k.folders = Some(mapped);
            }
            out.push(k);
        }
    }
    out.extend(old.into_iter().filter(|k| !seen.contains(&format!("{}|{}", k.drive_id, k.path)) && store.drive(&k.drive_id).is_some()));
    out.sort_by(|a, b| format!("{}{}", a.label, a.path).cmp(&format!("{}{}", b.label, b.path)));
    std::fs::write(known_file(store), serde_json::to_vec_pretty(&out)?)?;
    Ok(out)
}

fn norm(p: &str) -> String {
    let p = p.replace('\\', "/").trim_end_matches('/').to_string();
    if cfg!(target_os = "linux") {
        p
    } else {
        p.to_lowercase()
    }
}

/// The drive and path an absolute Lightroom path is on, if Drive Atlas knows the drive.
fn map_path(store: &Store, roots: &ops::Roots, abs: &str) -> Option<Mapped> {
    let a = norm(abs);
    let mut best: Option<(usize, Mapped)> = None;
    let mut consider = |id: &str, root: &str| {
        let r = norm(root);
        if r.is_empty() || !(a == r || a.starts_with(&format!("{r}/"))) || best.as_ref().is_some_and(|(l, _)| *l >= r.len()) {
            return;
        }
        let rest = abs.get(r.len()..).unwrap_or("").trim_start_matches(['/', '\\']).replace('\\', "/");
        best = Some((r.len(), Mapped { drive_id: id.into(), path: rest }));
    };
    for (id, root) in roots {
        consider(id, &root.to_string_lossy());
    }
    for d in store.drives().iter().filter(|d| !roots.contains_key(&d.id)) {
        let join = |a: &str, b: &str| if b.is_empty() { a.to_string() } else { format!("{}/{b}", a.trim_end_matches('/')) };
        if !d.last_mount.is_empty() {
            consider(&d.id, &join(&d.last_mount.replace('\\', "/"), &d.scan_root));
        }
        if !d.volume_name.is_empty() {
            consider(&d.id, &join(&format!("/Volumes/{}", d.volume_name), &d.scan_root));
            // macOS
        }
    }
    if best.is_none() && a.starts_with(&norm("/Volumes/")) {
        let rest = &abs["/Volumes/".len()..];
        let (name, sub) = rest.split_once('/').unwrap_or((rest, ""));
        for d in store.drives() {
            if d.volume_name.eq_ignore_ascii_case(name) || d.label.eq_ignore_ascii_case(name) {
                let p = sub.strip_prefix(d.scan_root.as_str()).unwrap_or(sub).trim_start_matches('/');
                return Some(Mapped { drive_id: d.id, path: p.into() });
            }
        }
    }
    best.map(|(_, m)| m)
}

/// A plan step that would move a folder a Lightroom catalog manages.
#[derive(Clone, Debug, Serialize)]
pub struct Conflict {
    pub step: usize,
    /// label:path of the .lrcat.
    pub catalog: String,
    pub folder: String,
}

pub fn conflicts(store: &Store, p: &Plan) -> Vec<Conflict> {
    let ks = load(store);
    let mut out = Vec::new();
    for (i, s) in p.steps.iter().enumerate() {
        if s.op == ops::COPY || s.op == ops::MKDIR || s.status == ops::DONE || s.status == ops::UNDONE {
            continue; // copies and new folders don't disturb Lightroom
        }
        let hit = ks.iter().find_map(|k| {
            k.folders()
                .iter()
                .find(|f| {
                    f.drive_id == s.drive
                        && (s.from == f.path
                            || s.from.starts_with(&format!("{}/", f.path))
                            || f.path.is_empty()
                            || f.path.starts_with(&format!("{}/", s.from)))
                })
                .map(|f| Conflict { step: i + 1, catalog: format!("{}:{}", k.label, k.path), folder: f.path.clone() })
        });
        out.extend(hit);
    }
    out
}

pub fn describe(cs: &[Conflict]) -> String {
    if cs.is_empty() {
        return String::new();
    }
    let folders: HashSet<&str> = cs.iter().map(|c| c.folder.as_str()).collect();
    let mut cats: Vec<&str> = cs.iter().map(|c| c.catalog.as_str()).collect::<HashSet<_>>().into_iter().collect();
    cats.sort();
    format!(
        "{} steps move files in {} folders that the Lightroom catalog {} manages. Lightroom would show those photos as missing. Move them inside Lightroom instead – or apply anyway and use Lightroom's \"Find missing folder\" afterwards.",
        cs.len(),
        folders.len(),
        cats.join(", ")
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::{Drive, Entry};
    use crate::ops::Step;

    fn data(n: &str) -> PathBuf {
        Path::new(env!("CARGO_MANIFEST_DIR")).join("src/lrcat/testdata").join(n)
    }

    #[test]
    fn big_catalog_and_wal() {
        let fs = folders(&data("big.lrcat")).unwrap();
        assert_eq!(fs.len(), 3002);
        for want in ["/Volumes/Weddings SSD/Clients", "/Volumes/Weddings SSD/Clients/Smith 0001", "C:/Users/Anna/Pictures/Smith 2998"] {
            assert!(fs.iter().any(|f| f == want), "missing {want}");
        }
        assert!(fs.iter().any(|f| f.matches("Very long name").count() == 120), "overflow pages");
        let fs = folders(&data("wal.lrcat")).unwrap();
        assert!(
            fs.contains(&"/home/anna/Photos/2023".to_string()) && fs.contains(&"/home/anna/Photos/2024/new shoot".to_string()),
            "{fs:?}"
        );
        assert!(folders(Path::new(file!())).is_err());
    }

    #[test]
    fn awareness() {
        let cat = tempfile::tempdir().unwrap();
        let root = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        let b = std::fs::read(data("big.lrcat")).unwrap();
        std::fs::create_dir_all(root.path().join("Lightroom")).unwrap();
        std::fs::write(root.path().join("Lightroom/Main.lrcat"), &b).unwrap();
        st.put_drive(Drive { id: "w".into(), label: "Weddings SSD".into(), volume_name: "Weddings SSD".into(), ..Default::default() })
            .unwrap();
        st.save_entries(
            "w",
            vec![
                Entry { path: "Lightroom/Main.lrcat".into(), size: b.len() as i64, ..Default::default() },
                Entry { path: "Clients/Smith 0001/a.CR2".into(), size: 1, ..Default::default() },
            ],
        )
        .unwrap();
        let roots: ops::Roots = HashMap::from([("w".to_string(), root.path().to_path_buf())]);
        let ks = refresh(&st, &roots).unwrap();
        assert_eq!((ks.len(), ks[0].folders().len(), ks[0].unmapped.len()), (1, 1502, 1500));
        let p = Plan {
            steps: vec![
                Step::new(ops::MOVE, "w", "Clients/Smith 0001/a.CR2", "Elsewhere/a.CR2", ""),
                Step::new(ops::MOVE, "w", "Other/x.jpg", "Other/y.jpg", ""),
                Step::new(ops::COPY, "w", "Clients/Smith 0001/a.CR2", "Backup/a.CR2", ""),
                Step::new(ops::MOVE, "w", "Clients", "Customers", ""),
            ],
            ..Default::default()
        };
        let cs = conflicts(&st, &p);
        assert_eq!(cs.iter().map(|c| c.step).collect::<Vec<_>>(), [1, 4]);
        assert!(describe(&cs).contains("Lightroom"));
        let ks = refresh(&st, &HashMap::new()).unwrap();
        assert_eq!(ks[0].folders().len(), 1502, "remembered while unplugged");
    }
}
