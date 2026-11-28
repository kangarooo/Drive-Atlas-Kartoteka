//! Duplicate files across all drives: same size, then the same quick hash,
//! then the same full hash. Files on unplugged drives take part with the
//! hashes stored in the catalog; hashes computed here are saved for next time.

use std::collections::HashMap;
use std::path::PathBuf;

use anyhow::Result;

use crate::catalog::{Entry, Store};
use crate::hash;

#[derive(Clone, Debug)]
pub struct Member {
    pub drive_id: String,
    /// Relative to the drive's scan root.
    pub path: String,
    pub online: bool,
    pub mod_time: i64,
}

#[derive(Clone, Debug)]
pub struct Group {
    pub size: i64,
    pub hash: String,
    /// Every member checked with a full hash.
    pub exact: bool,
    pub members: Vec<Member>,
}

impl Group {
    /// Space the extra copies take.
    pub fn wasted(&self) -> i64 {
        self.size * (self.members.len() as i64 - 1)
    }
}

#[derive(Default)]
pub struct Options<'a> {
    /// Ignore files smaller than this (default 1 byte).
    pub min_size: i64,
    /// Connected drives: drive ID → mount point (or folder).
    pub online: HashMap<String, PathBuf>,
    /// Stop at the quick hash (faster, a little less certain).
    pub quick_only: bool,
    pub progress: Option<&'a mut dyn FnMut(usize, usize)>,
}

type Ref = (String, usize);

pub fn find(store: &Store, mut opt: Options) -> Result<Vec<Group>> {
    let min = opt.min_size.max(1);
    let mut all: HashMap<String, Vec<Entry>> = HashMap::new();
    let mut roots: HashMap<String, PathBuf> = HashMap::new();
    for d in store.drives() {
        all.insert(d.id.clone(), store.entries(&d.id)?.to_vec());
        if let Some(mp) = opt.online.get(&d.id) {
            roots.insert(d.id.clone(), if d.scan_root.is_empty() { mp.clone() } else { mp.join(&d.scan_root) });
        }
    }
    let mut by_size: HashMap<i64, Vec<Ref>> = HashMap::new();
    for (id, es) in &all {
        for (i, e) in es.iter().enumerate() {
            if !e.is_dir && e.size >= min {
                by_size.entry(e.size).or_default().push((id.clone(), i));
            }
        }
    }
    let total: usize = by_size.values().filter(|r| r.len() > 1).map(|r| r.len()).sum();
    let mut done = 0;
    let mut changed: std::collections::HashSet<String> = Default::default();
    let mut groups = Vec::new();
    for (size, rs) in by_size.iter().filter(|(_, r)| r.len() > 1) {
        let mut by_quick: HashMap<String, Vec<Ref>> = HashMap::new();
        for r in rs {
            let root = roots.get(&r.0).cloned();
            let e = &mut all.get_mut(&r.0).unwrap()[r.1];
            if e.quick_hash.is_empty() {
                if let Some(root) = root {
                    if let Ok(h) = hash::quick_hash(&root.join(&e.path), *size as u64) {
                        e.quick_hash = h;
                        changed.insert(r.0.clone());
                    }
                }
            }
            done += 1;
            if done % 50 == 0 {
                if let Some(p) = opt.progress.as_mut() {
                    p(done, total);
                }
            }
            if !e.quick_hash.is_empty() {
                by_quick.entry(e.quick_hash.clone()).or_default().push(r.clone());
            }
        }
        for (qh, qrs) in by_quick.into_iter().filter(|(_, r)| r.len() > 1) {
            if opt.quick_only {
                groups.push(make_group(*size, &qh, false, &qrs, &all, &roots));
                continue;
            }
            let mut by_full: HashMap<String, Vec<Ref>> = HashMap::new();
            let mut unverified = Vec::new();
            for r in &qrs {
                let root = roots.get(&r.0).cloned();
                let e = &mut all.get_mut(&r.0).unwrap()[r.1];
                if e.hash.is_empty() {
                    if let Some(root) = root {
                        if let Ok(h) = hash::full_hash(&root.join(&e.path)) {
                            e.hash = h;
                            changed.insert(r.0.clone());
                        }
                    }
                }
                if e.hash.is_empty() {
                    unverified.push(r.clone());
                } else {
                    by_full.entry(e.hash.clone()).or_default().push(r.clone());
                }
            }
            let best = by_full.iter().max_by_key(|(_, v)| v.len()).map(|(h, _)| h.clone());
            for (h, frs) in &by_full {
                let mut members = frs.clone();
                let mut exact = true;
                if Some(h) == best.as_ref() && !unverified.is_empty() {
                    members.extend(unverified.iter().cloned());
                    exact = false;
                }
                if members.len() > 1 {
                    groups.push(make_group(*size, h, exact, &members, &all, &roots));
                }
            }
            if by_full.is_empty() && unverified.len() > 1 {
                groups.push(make_group(*size, &qh, false, &unverified, &all, &roots));
            }
        }
    }
    if let Some(p) = opt.progress.as_mut() {
        p(total, total);
    }
    for id in changed {
        store.save_entries(&id, all.remove(&id).unwrap_or_default())?;
    }
    groups.sort_by(|a, b| b.wasted().cmp(&a.wasted()).then(a.members[0].path.cmp(&b.members[0].path)));
    Ok(groups)
}

fn make_group(
    size: i64,
    hash: &str,
    exact: bool,
    rs: &[Ref],
    all: &HashMap<String, Vec<Entry>>,
    roots: &HashMap<String, PathBuf>,
) -> Group {
    let mut members: Vec<Member> = rs
        .iter()
        .map(|(d, i)| {
            let e = &all[d][*i];
            Member { drive_id: d.clone(), path: e.path.clone(), online: roots.contains_key(d), mod_time: e.mod_time }
        })
        .collect();
    members.sort_by(|a, b| a.drive_id.cmp(&b.drive_id).then(a.path.cmp(&b.path)));
    Group { size, hash: hash.into(), exact, members }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    #[test]
    fn finds_copies_on_and_offline() {
        let cat = tempfile::tempdir().unwrap();
        let a = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        std::fs::write(a.path().join("x.jpg"), b"same content").unwrap();
        std::fs::write(a.path().join("y.jpg"), b"same content").unwrap();
        std::fs::write(a.path().join("z.jpg"), b"diff content").unwrap();
        for id in ["a", "b"] {
            st.put_drive(Drive { id: id.into(), label: id.into(), ..Default::default() }).unwrap();
        }
        let e = |p: &str| Entry { path: p.into(), size: 12, ..Default::default() };
        st.save_entries("a", vec![e("x.jpg"), e("y.jpg"), e("z.jpg")]).unwrap();
        let qh = crate::hash::quick_hash(&a.path().join("x.jpg"), 12).unwrap();
        // Drive b is unplugged but was hashed when it was catalogued.
        st.save_entries("b", vec![Entry { quick_hash: qh, ..e("copy.jpg") }]).unwrap();
        let online = HashMap::from([("a".to_string(), a.path().to_path_buf())]);
        let gs = find(&st, Options { online, ..Default::default() }).unwrap();
        assert_eq!(gs.len(), 1);
        assert_eq!(gs[0].members.len(), 3);
        assert!(!gs[0].exact, "the unplugged copy is matched by its quick hash only");
        assert!(!st.entries("a").unwrap()[0].hash.is_empty(), "hashes are kept for next time");
    }
}
