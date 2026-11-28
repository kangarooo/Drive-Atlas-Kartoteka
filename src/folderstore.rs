//! Folder stores: a small hidden .drive-atlas.json in a folder that keeps
//! ratings, labels and words with the photos, so they travel when the folder
//! is copied to another drive or computer and come back on the next scan.

use std::collections::{BTreeMap, HashMap, HashSet};
use std::path::Path;

use anyhow::{bail, Result};
use serde::{Deserialize, Serialize};

use crate::catalog::{Entry, Store};
use crate::gotime::GoTime;
use crate::media;

pub const NAME: &str = ".drive-atlas.json";
/// The name before version 1.4.
pub const LEGACY_NAME: &str = ".kartoteka.json";

pub fn is_store(name: &str) -> bool {
    name == NAME || name == LEGACY_NAME
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct File {
    pub size: i64,
    #[serde(rename = "mtime")]
    pub mod_time: i64,
    #[serde(default, skip_serializing_if = "is_zero")]
    pub rating: i32,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub label: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub tags: String,
}

fn is_zero(n: &i32) -> bool {
    *n == 0
}

#[derive(Clone, Debug, Default, Serialize, Deserialize)]
pub struct FolderStore {
    pub tool: String,
    pub version: i32,
    pub written: GoTime,
    /// By file name.
    pub files: Option<BTreeMap<String, File>>,
}

#[derive(Debug, Default, Serialize)]
pub struct WriteResult {
    pub folders: usize,
    pub files: usize,
}

/// Writes the stores for a folder (and its sub-folders when recursive).
pub fn write(store: &Store, drive_id: &str, root: &Path, folder: &str, recursive: bool) -> Result<WriteResult> {
    let es = store.entries(drive_id)?;
    let folder = folder.trim_matches('/');
    let mut by_dir: BTreeMap<String, BTreeMap<String, File>> = BTreeMap::new();
    for e in es.iter().filter(|e| !e.is_dir && !is_store(e.name())) {
        let dir = e.dir();
        let inside = if recursive { folder.is_empty() || dir == folder || dir.starts_with(&format!("{folder}/")) } else { dir == folder };
        if !inside {
            continue;
        }
        // Words made up by the computer (~ai) stay out.
        let tags = format!(" {} ", e.tags).replace(" ~ai ", " ").trim().to_string();
        if e.rating == 0 && e.label.is_empty() && tags.is_empty() {
            continue;
        }
        by_dir
            .entry(dir.to_string())
            .or_default()
            .insert(e.name().to_string(), File { size: e.size, mod_time: e.mod_time, rating: e.rating, label: e.label.clone(), tags });
    }
    let mut res = WriteResult::default();
    for (dir, files) in by_dir {
        let n = files.len();
        let s = FolderStore { tool: "Drive Atlas".into(), version: 1, written: GoTime::now(), files: Some(files) };
        let folder_path = if dir.is_empty() { root.to_path_buf() } else { root.join(&dir) };
        let p = folder_path.join(NAME);
        let tmp = folder_path.join(format!("{NAME}.drive-atlas-part"));
        std::fs::write(&tmp, serde_json::to_vec_pretty(&s)?)?;
        if let Err(e) = std::fs::rename(&tmp, &p) {
            let _ = std::fs::remove_file(&tmp);
            return Err(e.into());
        }
        hide(&p);
        let _ = std::fs::remove_file(folder_path.join(LEGACY_NAME));
        res.folders += 1;
        res.files += n;
    }
    if res.folders == 0 {
        bail!("nothing to keep there yet: rate, label or describe some photos first");
    }
    Ok(res)
}

#[cfg(windows)]
fn hide(p: &Path) {
    use std::os::windows::ffi::OsStrExt;
    let w: Vec<u16> = p.as_os_str().encode_wide().chain([0]).collect();
    unsafe {
        windows_sys::Win32::Storage::FileSystem::SetFileAttributesW(
            w.as_ptr(),
            windows_sys::Win32::Storage::FileSystem::FILE_ATTRIBUTE_HIDDEN,
        );
    }
}

#[cfg(not(windows))]
fn hide(_: &Path) {} // the leading dot hides it

#[derive(Clone, Debug, Serialize)]
pub struct Conflict {
    pub path: String,
    pub reason: String,
}

/// Brings ratings, labels and words from folder stores into freshly scanned
/// entries; lists files changed or gone since their store was written.
pub fn import(root: &Path, entries: &mut [Entry]) -> Vec<Conflict> {
    let mut stores: HashMap<String, BTreeMap<String, File>> = HashMap::new();
    for e in entries.iter().filter(|e| !e.is_dir && is_store(e.name())) {
        let p = root.join(&e.path);
        let Ok(b) = std::fs::read(&p) else { continue };
        if e.name() == LEGACY_NAME {
            let newp = p.with_file_name(NAME);
            if !newp.exists() {
                let _ = std::fs::rename(&p, newp);
            }
        }
        if let Ok(FolderStore { files: Some(f), .. }) = serde_json::from_slice::<FolderStore>(&b) {
            stores.insert(e.dir().to_string(), f);
        }
    }
    if stores.is_empty() {
        return Vec::new();
    }
    let mut out = Vec::new();
    let mut present = HashSet::new();
    for e in entries.iter_mut().filter(|e| !e.is_dir) {
        let Some(f) = stores.get(e.dir()).and_then(|s| s.get(e.name())) else { continue };
        present.insert(e.path.clone());
        if f.size != e.size || (f.mod_time - e.mod_time).abs() > 2 {
            let when = crate::organize::format_date(e.mod_time, "YYYY-MM-DD hh:mm");
            out.push(Conflict {
                path: e.path.clone(),
                reason: format!("changed by another program ({when}) since its folder store was written"),
            });
        }
        if e.rating == 0 && f.rating != 0 && !e.xmp_pending {
            e.rating = f.rating;
        }
        if e.label.is_empty() && !f.label.is_empty() && !e.xmp_pending {
            e.label = f.label.clone();
        }
        if !f.tags.is_empty() && media::is_photo(&e.ext()) {
            e.tags = media::merge_tags([e.tags.split_whitespace().collect(), f.tags.split_whitespace().collect()]);
        }
    }
    for (dir, files) in &stores {
        for name in files.keys() {
            let p = if dir.is_empty() { name.clone() } else { format!("{dir}/{name}") };
            if !present.contains(&p) {
                out.push(Conflict {
                    path: p,
                    reason: "in the folder store, but the file is gone (deleted or renamed by another program)".into(),
                });
            }
        }
    }
    out.sort_by(|a, b| a.path.cmp(&b.path));
    out
}
