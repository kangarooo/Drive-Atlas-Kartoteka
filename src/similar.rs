//! Photos that look the same (resized, re-exported, lightly edited) by
//! their fingerprints, and RAW+JPEG pairs that lost their partner.

use std::collections::{BTreeMap, HashMap};
use std::path::PathBuf;

use anyhow::Result;
use serde::Serialize;

use crate::catalog::{Entry, Store};
use crate::media::{self, Kind};

#[derive(Clone, Debug, Serialize)]
pub struct Photo {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub path: String,
    /// The RAW or JPEG shot together with it.
    #[serde(skip_serializing_if = "String::is_empty")]
    pub pair: String,
    pub size: i64,
    #[serde(skip_serializing_if = "is_zero")]
    pub taken: i64,
    #[serde(rename = "mtime")]
    pub mod_time: i64,
    pub online: bool,
    pub thumb: bool,
    /// Bits different from the group's first photo.
    pub dist: u32,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub exact: bool,
}

fn is_zero(n: &i64) -> bool {
    *n == 0
}

#[derive(Clone, Debug, Serialize)]
pub struct Group {
    pub photos: Vec<Photo>,
    pub note: String,
}

#[derive(Default)]
pub struct Options<'a> {
    /// Bits that may differ (default 6; 0–3 nearly identical, 10 loose).
    pub threshold: u32,
    /// Connected drives: missing fingerprints are made for these.
    pub roots: HashMap<String, PathBuf>,
    /// Only groups with a photo on this drive.
    pub drive_id: String,
    pub progress: Option<&'a mut dyn FnMut(usize, usize)>,
}

/// Makes the missing fingerprints of photos on connected drives; returns how many.
pub fn fingerprints(store: &Store, roots: &HashMap<String, PathBuf>, mut progress: Option<&mut (dyn FnMut(usize, usize) + '_)>) -> usize {
    let mut lists: HashMap<String, Vec<Entry>> = HashMap::new();
    let mut jobs: Vec<(String, usize, PathBuf, String)> = Vec::new();
    for (id, root) in roots {
        let Ok(es) = store.entries(id) else { continue };
        let es = es.to_vec();
        for (i, e) in es.iter().enumerate() {
            if !e.is_dir && e.phash.is_empty() && media::decodable(&e.ext()) {
                jobs.push((id.clone(), i, root.join(&e.path), e.ext()));
            }
        }
        lists.insert(id.clone(), es);
    }
    if jobs.is_empty() {
        return 0;
    }
    let next = std::sync::atomic::AtomicUsize::new(0);
    let results = std::sync::Mutex::new(Vec::new());
    let workers = std::thread::available_parallelism().map(|n| n.get()).unwrap_or(2).min(8);
    std::thread::scope(|s| {
        for _ in 0..workers {
            s.spawn(|| loop {
                let k = next.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                let Some((d, i, p, ext)) = jobs.get(k) else { break };
                if let Ok((img, _)) = media::preview(p, ext, 64) {
                    results.lock().unwrap().push((d.clone(), *i, media::format_fingerprint(media::fingerprint(&img))));
                }
            });
        }
        // Progress from this thread while the workers run.
        if let Some(p) = progress.as_mut() {
            loop {
                let done = next.load(std::sync::atomic::Ordering::Relaxed).min(jobs.len());
                p(done, jobs.len());
                if done >= jobs.len() {
                    break;
                }
                std::thread::sleep(std::time::Duration::from_millis(200));
            }
        }
    });
    let results = results.into_inner().unwrap();
    let made = results.len();
    for (d, i, ph) in results {
        lists.get_mut(&d).unwrap()[i].phash = ph;
    }
    if made > 0 {
        for (id, es) in lists {
            let _ = store.save_entries(&id, es);
        }
    }
    made
}

fn usable(h: u64) -> bool {
    (4..=60).contains(&h.count_ones())
}

fn base(p: &str) -> String {
    let name_start = p.rfind('/').map(|i| i + 1).unwrap_or(0);
    let stem = match p[name_start..].rfind('.') {
        Some(i) => &p[..name_start + i],
        None => p,
    };
    stem.to_lowercase()
}

fn is_jpeg(ext: &str) -> bool {
    matches!(ext, "jpg" | "jpeg" | "jpe")
}

struct Unit {
    drive: String,
    idx: usize,
    pair: String,
    hash: u64,
}

pub fn find(store: &Store, mut opt: Options) -> Result<Vec<Group>> {
    let threshold = if opt.threshold == 0 { 6 } else { opt.threshold };
    if !opt.roots.is_empty() {
        fingerprints(store, &opt.roots, opt.progress.as_deref_mut());
    }
    let mut units = Vec::new();
    let mut labels = HashMap::new();
    let mut lists = HashMap::new();
    for d in store.drives() {
        labels.insert(d.id.clone(), d.label.clone());
        let es = store.entries(&d.id)?;
        let mut by_base: BTreeMap<String, Vec<usize>> = BTreeMap::new();
        for (i, e) in es.iter().enumerate() {
            if !e.is_dir && media::is_photo(&e.ext()) {
                by_base.entry(base(&e.path)).or_default().push(i);
            }
        }
        for idxs in by_base.values() {
            let (mut main, mut pair) = (None, None);
            for &i in idxs {
                let ext = es[i].ext();
                if is_jpeg(&ext) && main.is_none() {
                    main = Some(i);
                } else if media::kind_of(&ext) == Kind::Raw && pair.is_none() {
                    pair = Some(i);
                }
            }
            if main.is_none() {
                main = pair.take();
            }
            let main = main.unwrap_or(idxs[0]);
            let mut h = media::parse_fingerprint(&es[main].phash).filter(|h| usable(*h));
            if h.is_none() {
                if let Some(p) = pair {
                    h = media::parse_fingerprint(&es[p].phash).filter(|h| usable(*h));
                }
            }
            let Some(hash) = h else { continue };
            units.push(Unit { drive: d.id.clone(), idx: main, pair: pair.map(|p| es[p].path.clone()).unwrap_or_default(), hash });
        }
        lists.insert(d.id.clone(), es);
    }
    // Locality-sensitive bands: photos within `threshold` bits share at least one band.
    let bands = (threshold + 1).min(16);
    let width = 64 / bands;
    let mut parent: Vec<usize> = (0..units.len()).collect();
    fn root(parent: &mut [usize], mut i: usize) -> usize {
        while parent[i] != i {
            parent[i] = parent[parent[i]];
            i = parent[i];
        }
        i
    }
    for b in 0..bands {
        let shift = b * width;
        let mask = (1u64 << width) - 1;
        let mut buckets: HashMap<u64, Vec<usize>> = HashMap::new();
        for (i, u) in units.iter().enumerate() {
            buckets.entry((u.hash >> shift) & mask).or_default().push(i);
        }
        for bs in buckets.values().filter(|b| b.len() <= 500) {
            for i in 0..bs.len() {
                for j in i + 1..bs.len() {
                    if media::distance(units[bs[i]].hash, units[bs[j]].hash) <= threshold {
                        let (ri, rj) = (root(&mut parent, bs[i]), root(&mut parent, bs[j]));
                        if ri != rj {
                            parent[ri] = rj;
                        }
                    }
                }
            }
        }
    }
    let mut members: HashMap<usize, Vec<usize>> = HashMap::new();
    for i in 0..units.len() {
        let r = root(&mut parent, i);
        members.entry(r).or_default().push(i);
    }
    let entry = |u: &Unit| -> Entry { lists[&u.drive][u.idx].clone() };
    let mut out = Vec::new();
    for mut ms in members.into_values().filter(|m| m.len() > 1) {
        ms.sort_by(|a, b| {
            let (ea, eb) = (entry(&units[*a]), entry(&units[*b]));
            eb.size.cmp(&ea.size).then(ea.path.cmp(&eb.path)) // biggest (usually the original) first
        });
        let first = &units[ms[0]];
        let first_e = entry(first);
        let mut has_drive = opt.drive_id.is_empty();
        let mut all_exact = true;
        let mut photos = Vec::new();
        for (k, &i) in ms.iter().enumerate() {
            let u = &units[i];
            let e = entry(u);
            has_drive |= u.drive == opt.drive_id;
            let dist = media::distance(first.hash, u.hash);
            let exact = k > 0
                && e.size == first_e.size
                && dist == 0
                && (e.quick_hash.is_empty() || first_e.quick_hash.is_empty() || e.quick_hash == first_e.quick_hash);
            if k > 0 && !exact {
                all_exact = false;
            }
            photos.push(Photo {
                drive_id: u.drive.clone(),
                label: labels[&u.drive].clone(),
                path: e.path.clone(),
                pair: u.pair.clone(),
                size: e.size,
                taken: e.taken,
                mod_time: e.mod_time,
                online: opt.roots.contains_key(&u.drive),
                thumb: e.thumb,
                dist,
                exact,
            });
        }
        if !has_drive || all_exact {
            continue; // exact copies only: the duplicates view covers them
        }
        let max = photos.iter().map(|p| p.dist).max().unwrap_or(0);
        let note = match max {
            0 => "the same picture saved as different files (resized or re-exported)",
            1..=3 => "nearly identical: resized, re-compressed or lightly edited",
            _ => "very similar: edits, crops or shots taken a moment apart",
        };
        out.push(Group { photos, note: note.into() });
    }
    out.sort_by(|a, b| b.photos.len().cmp(&a.photos.len()).then(a.photos[0].path.cmp(&b.photos[0].path)));
    Ok(out)
}

/// A folder of RAW+JPEG pairs, with the files that lost their partner.
#[derive(Clone, Debug, Serialize)]
pub struct PairFolder {
    #[serde(rename = "drive")]
    pub drive_id: String,
    pub label: String,
    pub folder: String,
    pub pairs: usize,
    #[serde(rename = "loneRaw", skip_serializing_if = "Vec::is_empty")]
    pub lone_raw: Vec<String>,
    #[serde(rename = "loneJpeg", skip_serializing_if = "Vec::is_empty")]
    pub lone_jpeg: Vec<String>,
}

/// Base name (lower case, no extension) → path.
type ByBase = HashMap<String, String>;

pub fn pairs(store: &Store, drive_id: &str) -> Result<Vec<PairFolder>> {
    let mut out = Vec::new();
    for d in store.drives().into_iter().filter(|d| drive_id.is_empty() || d.id == drive_id) {
        let es = store.entries(&d.id)?;
        let mut dirs: BTreeMap<String, (ByBase, ByBase)> = BTreeMap::new();
        for e in es.iter().filter(|e| !e.is_dir) {
            let ext = e.ext();
            let raw = media::kind_of(&ext) == Kind::Raw;
            if !raw && !is_jpeg(&ext) {
                continue;
            }
            let f = dirs.entry(e.dir().to_string()).or_default();
            let b = base(e.name());
            if raw {
                f.0.insert(b, e.path.clone());
            } else {
                f.1.insert(b, e.path.clone());
            }
        }
        for (dir, (raw, jpg)) in dirs {
            let mut r =
                PairFolder { drive_id: d.id.clone(), label: d.label.clone(), folder: dir, pairs: 0, lone_raw: vec![], lone_jpeg: vec![] };
            for (b, p) in &raw {
                if jpg.contains_key(b) {
                    r.pairs += 1;
                } else {
                    r.lone_raw.push(p.clone());
                }
            }
            if r.pairs == 0 {
                continue; // a RAW-only or JPEG-only folder is fine
            }
            r.lone_jpeg = jpg.iter().filter(|(b, _)| !raw.contains_key(*b)).map(|(_, p)| p.clone()).collect();
            r.lone_raw.sort();
            r.lone_jpeg.sort();
            out.push(r);
        }
    }
    out.sort_by(|a, b| (b.lone_raw.len() + b.lone_jpeg.len()).cmp(&(a.lone_raw.len() + a.lone_jpeg.len())).then(a.folder.cmp(&b.folder)));
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::catalog::Drive;

    #[test]
    fn groups_and_pairs() {
        let cat = tempfile::tempdir().unwrap();
        let st = Store::open(cat.path()).unwrap();
        st.put_drive(Drive { id: "a".into(), label: "A".into(), ..Default::default() }).unwrap();
        let ph = |p: &str, h: u64, size: i64| Entry { path: p.into(), size, phash: media::format_fingerprint(h), ..Default::default() };
        let h = 0x0f0f_f0f0_3c3c_a5a5u64;
        st.save_entries(
            "a",
            vec![
                ph("S/IMG_1.JPG", h, 5000),
                Entry { path: "S/IMG_1.CR3".into(), size: 30000, ..Default::default() },
                ph("Web/IMG_1_small.jpg", h ^ 0b101, 800),
                ph("Other/x.jpg", !h, 900),
                Entry { path: "S/IMG_2.CR3".into(), size: 30000, ..Default::default() },
            ],
        )
        .unwrap();
        let gs = find(&st, Options::default()).unwrap();
        assert_eq!(gs.len(), 1);
        assert_eq!(gs[0].photos.len(), 2);
        assert_eq!(gs[0].photos[0].pair, "S/IMG_1.CR3");
        assert_eq!(gs[0].photos[1].dist, 2);
        let ps = pairs(&st, "").unwrap();
        assert_eq!((ps[0].pairs, ps[0].lone_raw.clone()), (1, vec!["S/IMG_2.CR3".to_string()]));
    }
}
