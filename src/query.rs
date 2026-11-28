//! The search language (the same as the Go version):
//!
//! ```text
//! smith wedding                 all words must appear in the path
//! -proof                        word must NOT appear
//! "grey card"                   phrase
//! ext:jpg,cr2                   extension(s)
//! type:raw                      image, raw, photo, video, audio, doc, archive
//! drive:weddings                drive label/ID prefix
//! online / offline              only connected / disconnected drives
//! size>10mb  size<2g            file size
//! date:2024  date:2024-06       capture date (EXIF) or modified date
//! after:2024-01-01 before:2025  date range
//! created:2024  modified-after:2024-03 …   the file dates on their own
//! camera:r5                     camera model contains
//! tag:dog                       what the picture shows
//! rating>=4  rejected  label:red
//! dir  /  file                  only folders / only files
//! ```

use std::collections::{HashMap, HashSet};

use anyhow::{bail, Result};
use chrono::{Datelike, Local, NaiveDate, TimeZone};

use crate::catalog::{Drive, Entry, Store};
use crate::media;

/// A parsed search.
#[derive(Clone, Debug, Default)]
pub struct Query {
    pub terms: Vec<String>,
    pub not: Vec<String>,
    pub exts: HashSet<String>,
    pub types: HashSet<String>,
    pub drive: String,
    /// 0 any, 1 online only, -1 offline only.
    pub online: i8,
    pub min_size: i64,
    pub max_size: i64,
    pub after: i64,
    pub before: i64,
    pub created_after: i64,
    pub created_before: i64,
    pub modified_after: i64,
    pub modified_before: i64,
    pub camera: String,
    pub dirs_only: bool,
    pub files_only: bool,
    pub tags: Vec<String>,
    pub min_stars: i32,
    /// -2: unrated only.
    pub max_stars: i32,
    /// 1 only rejected, -1 hide rejected.
    pub rejected: i8,
    pub label: String,
}

impl Query {
    pub fn is_empty(&self) -> bool {
        self.terms.is_empty()
            && self.not.is_empty()
            && self.exts.is_empty()
            && self.types.is_empty()
            && self.drive.is_empty()
            && self.online == 0
            && self.min_size == 0
            && self.max_size == 0
            && self.after == 0
            && self.before == 0
            && self.created_after == 0
            && self.created_before == 0
            && self.modified_after == 0
            && self.modified_before == 0
            && self.camera.is_empty()
            && !self.dirs_only
            && !self.files_only
            && self.tags.is_empty()
            && self.min_stars == 0
            && self.max_stars == 0
            && self.rejected == 0
            && self.label.is_empty()
    }
}

/// Parses a query string.
pub fn parse(s: &str) -> Result<Query> {
    let mut q = Query::default();
    for tok in tokenize(s) {
        let low = tok.to_lowercase();
        let kv = cut_key(&low);
        let key = kv.map(|(k, _)| k).unwrap_or("");
        let val = kv.map(|(_, v)| v).unwrap_or("");
        match low.as_str() {
            "online" => q.online = 1,
            "offline" => q.online = -1,
            "dir" | "dirs" | "folder" | "folders" => q.dirs_only = true,
            "file" | "files" => q.files_only = true,
            "rejected" | "reject" => q.rejected = 1,
            "-rejected" => q.rejected = -1,
            _ if is_rating(&low) => parse_rating(&low, &mut q)?,
            _ if matches!(key, "label" | "color" | "colour") => q.label = val.to_string(),
            _ if low.starts_with("size>") => {
                q.min_size = parse_size(low[4..].trim_start_matches(['>', '=']))?
            }
            _ if low.starts_with("size<") => {
                q.max_size = parse_size(low[4..].trim_start_matches(['<', '=']))?
            }
            _ if key == "ext" => {
                for e in val.split(',') {
                    let e = e.trim().trim_start_matches('.');
                    if !e.is_empty() {
                        q.exts.insert(e.to_string());
                    }
                }
            }
            _ if key == "type" => {
                for t in val.split(',') {
                    let t = t.trim();
                    if t == "photo" || t == "photos" {
                        q.types.insert("image".into());
                        q.types.insert("raw".into());
                    } else {
                        q.types.insert(t.trim_end_matches('s').to_string());
                    }
                }
            }
            _ if matches!(key, "tag" | "what" | "ko") => q.tags.push(val.to_string()),
            _ if key == "drive" => q.drive = val.to_string(),
            _ if key == "camera" => q.camera = val.to_string(),
            _ if key == "date" => (q.after, q.before) = parse_date_range(val)?,
            _ if key == "created" => (q.created_after, q.created_before) = parse_date_range(val)?,
            _ if key == "modified" => {
                (q.modified_after, q.modified_before) = parse_date_range(val)?
            }
            _ if key == "created-after" => q.created_after = parse_date_range(val)?.0,
            _ if key == "created-before" => q.created_before = parse_date_range(val)?.0,
            _ if key == "modified-after" => q.modified_after = parse_date_range(val)?.0,
            _ if key == "modified-before" => q.modified_before = parse_date_range(val)?.0,
            _ if key == "after" => q.after = parse_date_range(val)?.0,
            _ if key == "before" => q.before = parse_date_range(val)?.0,
            _ if low.starts_with('-') && low.len() > 1 => q.not.push(low[1..].to_string()),
            _ => q.terms.push(low),
        }
    }
    Ok(q)
}

fn is_rating(s: &str) -> bool {
    let rest = s.strip_prefix("rating").or_else(|| s.strip_prefix("stars"));
    let Some(rest) = rest else { return false };
    let rest = [">=", "<=", ":", ">", "<", "="]
        .iter()
        .find_map(|o| rest.strip_prefix(o));
    matches!(rest, Some(d) if d.len() == 1 && d.as_bytes()[0].is_ascii_digit())
}

fn parse_rating(low: &str, q: &mut Query) -> Result<()> {
    let v = low
        .trim_start_matches("rating")
        .trim_start_matches("stars")
        .trim_start_matches(':');
    let (op, num) = [">=", "<=", ">", "<", "="]
        .iter()
        .find_map(|o| v.strip_prefix(o).map(|n| (*o, n)))
        .unwrap_or(("", v));
    let n: i32 = num
        .parse()
        .map_err(|_| anyhow::anyhow!("rating: use rating>=3, rating:5 or stars<=2 (0–5)"))?;
    if !(0..=5).contains(&n) {
        bail!("rating: use rating>=3, rating:5 or stars<=2 (0–5)");
    }
    match op {
        ">=" => q.min_stars = n,
        ">" => q.min_stars = n + 1,
        "<=" => q.max_stars = if n == 0 { -2 } else { n },
        "<" => q.max_stars = if n - 1 <= 0 { -2 } else { n - 1 },
        _ => {
            if n == 0 {
                (q.min_stars, q.max_stars) = (0, -2)
            } else {
                (q.min_stars, q.max_stars) = (n, n)
            }
        }
    }
    Ok(())
}

fn cut_key(tok: &str) -> Option<(&str, &str)> {
    let i = tok.find(':')?;
    if i == 0 || i == tok.len() - 1 {
        return None;
    }
    Some((&tok[..i], &tok[i + 1..]))
}

fn tokenize(s: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut cur = String::new();
    let mut quoted = false;
    for c in s.chars() {
        if c == '"' {
            quoted = !quoted;
        } else if c.is_whitespace() && !quoted {
            if !cur.is_empty() {
                out.push(std::mem::take(&mut cur));
            }
        } else {
            cur.push(c);
        }
    }
    if !cur.is_empty() {
        out.push(cur);
    }
    out
}

/// "10mb", "1.5G", "500k", "123" → bytes.
pub fn parse_size(s: &str) -> Result<i64> {
    let mut s = s.trim().to_lowercase();
    if s.ends_with('b') {
        s.pop();
    }
    let mut mult = 1f64;
    if let Some(c) = s.chars().last() {
        let m = match c {
            'k' => Some(1024f64),
            'm' => Some(1024f64.powi(2)),
            'g' => Some(1024f64.powi(3)),
            't' => Some(1024f64.powi(4)),
            _ => None,
        };
        if let Some(m) = m {
            mult = m;
            s.pop();
        }
    }
    let f: f64 = s
        .trim()
        .parse()
        .map_err(|_| anyhow::anyhow!("bad size {s:?}"))?;
    Ok((f * mult) as i64)
}

/// "2024", "2024-06" or "2024-06-14" → [start, end) in local time, unix seconds.
pub fn parse_date_range(s: &str) -> Result<(i64, i64)> {
    let local = |d: NaiveDate| {
        Local
            .from_local_datetime(&d.and_hms_opt(0, 0, 0).unwrap())
            .earliest()
            .map(|t| t.timestamp())
    };
    let parts: Vec<&str> = s.split('-').collect();
    let num = |p: &str| p.parse::<u32>().ok();
    let r = match parts.as_slice() {
        [y, m, d] if y.len() == 4 => {
            let d0 = NaiveDate::from_ymd_opt(
                num(y).unwrap_or(0) as i32,
                num(m).unwrap_or(0),
                num(d).unwrap_or(0),
            );
            d0.and_then(|d0| Some((local(d0)?, local(d0.succ_opt()?)?)))
        }
        [y, m] if y.len() == 4 => {
            let d0 = NaiveDate::from_ymd_opt(num(y).unwrap_or(0) as i32, num(m).unwrap_or(0), 1);
            d0.and_then(|d0| {
                let next = if d0.month() == 12 {
                    NaiveDate::from_ymd_opt(d0.year() + 1, 1, 1)?
                } else {
                    NaiveDate::from_ymd_opt(d0.year(), d0.month() + 1, 1)?
                };
                Some((local(d0)?, local(next)?))
            })
        }
        [y] if y.len() == 4 => {
            let y = num(y).map(|y| y as i32);
            y.and_then(|y| {
                Some((
                    local(NaiveDate::from_ymd_opt(y, 1, 1)?)?,
                    local(NaiveDate::from_ymd_opt(y + 1, 1, 1)?)?,
                ))
            })
        }
        _ => None,
    };
    r.ok_or_else(|| anyhow::anyhow!("bad date {s:?} (use 2024, 2024-06 or 2024-06-14)"))
}

impl Query {
    /// Drive-level conditions.
    pub fn match_drive(&self, d: &Drive, online: bool) -> bool {
        if self.online == 1 && !online || self.online == -1 && online {
            return false;
        }
        if !self.drive.is_empty() {
            let l = d.label.to_lowercase();
            if !l.contains(&self.drive) && !d.id.starts_with(&self.drive) {
                return false;
            }
        }
        true
    }

    /// Entry-level conditions.
    pub fn match_entry(&self, e: &Entry) -> bool {
        if self.dirs_only && !e.is_dir || self.files_only && e.is_dir {
            return false;
        }
        let p = e.path.to_lowercase();
        if self
            .terms
            .iter()
            .any(|t| !p.contains(t.as_str()) && !has_tag(&e.tags, t))
        {
            return false;
        }
        if self
            .not
            .iter()
            .any(|t| p.contains(t.as_str()) || has_tag(&e.tags, t))
        {
            return false;
        }
        if self.tags.iter().any(|t| !has_tag(&e.tags, t)) {
            return false;
        }
        if self.rejected == 1 && e.rating != -1 || self.rejected == -1 && e.rating == -1 {
            return false;
        }
        if self.min_stars > 0 && e.rating < self.min_stars {
            return false;
        }
        if self.max_stars == -2 && e.rating > 0 || self.max_stars > 0 && e.rating > self.max_stars {
            return false;
        }
        if !self.label.is_empty() && !e.label.eq_ignore_ascii_case(&self.label) {
            return false;
        }
        if !self.exts.is_empty() && !self.exts.contains(&e.ext()) {
            return false;
        }
        if !self.types.is_empty()
            && (e.is_dir || !self.types.contains(media::kind_of(&e.ext()).as_str()))
        {
            return false;
        }
        if self.min_size > 0 && e.size < self.min_size {
            return false;
        }
        if self.max_size > 0 && (e.is_dir || e.size > self.max_size) {
            return false;
        }
        if !self.camera.is_empty() && !e.camera.to_lowercase().contains(&self.camera) {
            return false;
        }
        if !in_range(e.created, self.created_after, self.created_before)
            || !in_range(e.mod_time, self.modified_after, self.modified_before)
        {
            return false;
        }
        if self.after != 0 || self.before != 0 {
            let ts = if e.taken != 0 { e.taken } else { e.mod_time };
            if self.after != 0 && ts < self.after || self.before != 0 && ts >= self.before {
                return false;
            }
        }
        true
    }
}

/// An unknown time (0) matches no range; with no range everything matches.
fn in_range(unix: i64, after: i64, before: i64) -> bool {
    if after == 0 && before == 0 {
        return true;
    }
    unix != 0 && (after == 0 || unix >= after) && (before == 0 || unix < before)
}

/// Whether a picture's tags hold the word; "sun" also finds "sunset".
fn has_tag(tags: &str, word: &str) -> bool {
    !tags.is_empty()
        && tags
            .split_whitespace()
            .any(|t| t == word || word.len() >= 3 && t.starts_with(word))
}

/// A search result.
pub struct Hit {
    pub drive: Drive,
    pub entry: Entry,
    pub online: bool,
}

/// Searches every drive. limit 0 = no limit. Returns the hits and how many matched in all.
pub fn run(
    store: &Store,
    q: &Query,
    online: &HashMap<String, bool>,
    limit: usize,
) -> Result<(Vec<Hit>, usize)> {
    let mut hits = Vec::new();
    let mut total = 0;
    for d in store.drives() {
        let on = online.get(&d.id).copied().unwrap_or(false);
        if !q.match_drive(&d, on) {
            continue;
        }
        for e in store.entries(&d.id)?.iter() {
            if q.match_entry(e) {
                total += 1;
                if limit == 0 || hits.len() < limit {
                    hits.push(Hit {
                        drive: d.clone(),
                        entry: e.clone(),
                        online: on,
                    });
                }
            }
        }
    }
    Ok((hits, total))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn e(path: &str, size: i64) -> Entry {
        Entry {
            path: path.into(),
            size,
            ..Default::default()
        }
    }

    #[test]
    fn words_exts_types_sizes() {
        let q = parse("smith -proof ext:cr3,jpg size>1mb").unwrap();
        assert!(q.match_entry(&e("Weddings/Smith/IMG_1.CR3", 30 << 20)));
        assert!(!q.match_entry(&e("Weddings/Smith/proof/IMG_1.CR3", 30 << 20)));
        assert!(!q.match_entry(&e("Weddings/Smith/IMG_1.CR3", 10)));
        let q = parse("type:photo").unwrap();
        assert!(
            q.match_entry(&e("a.NEF", 1))
                && q.match_entry(&e("a.heic", 1))
                && !q.match_entry(&e("a.mov", 1))
        );
        let q = parse("\"grey card\"").unwrap();
        assert_eq!(q.terms, vec!["grey card"]);
    }

    #[test]
    fn dates_and_ratings() {
        let (a, b) = parse_date_range("2024-06").unwrap();
        assert_eq!(b - a, 30 * 86400);
        let (a, b) = parse_date_range("2024").unwrap();
        assert_eq!(b - a, 366 * 86400);
        let q = parse("date:2024").unwrap();
        let mut x = e("a.jpg", 1);
        x.taken = a + 100;
        assert!(q.match_entry(&x));
        x.taken = b + 100;
        assert!(!q.match_entry(&x));
        let q = parse("rating>=4 -rejected").unwrap();
        let mut r = e("a.jpg", 1);
        r.rating = 5;
        assert!(q.match_entry(&r));
        r.rating = 3;
        assert!(!q.match_entry(&r));
        assert!(parse("rating:9").is_err());
        let q = parse("created:2024").unwrap();
        assert!(
            !q.match_entry(&e("a.jpg", 1)),
            "unknown creation date matches no range"
        );
    }

    #[test]
    fn sizes() {
        assert_eq!(parse_size("10mb").unwrap(), 10 << 20);
        assert_eq!(
            parse_size("1.5G").unwrap(),
            (1.5 * (1u64 << 30) as f64) as i64
        );
    }
}
