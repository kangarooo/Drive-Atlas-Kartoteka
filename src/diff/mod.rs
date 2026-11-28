//! Compares two versions of a file: text line by line (also Word, OpenOffice,
//! PowerPoint, PDF, EPUB, RTF and HTML), spreadsheets cell by cell, and
//! pictures pixel by pixel with a picture of what changed.

mod extract;

use std::path::Path;

use anyhow::{anyhow, bail, Result};
use serde::{Serialize, Serializer};

pub use extract::{col_name, read_sheet, text, Sheet};

use crate::{hash, media};

#[derive(Clone, Debug, Serialize, PartialEq)]
pub struct Line {
    /// b' ' same, b'-' only in A, b'+' only in B, b'~' skipped context.
    pub op: u8,
    pub text: String,
    /// Line number in A (1-based, 0 = none).
    #[serde(skip_serializing_if = "is_zero")]
    pub a: usize,
    #[serde(skip_serializing_if = "is_zero")]
    pub b: usize,
}

fn is_zero(n: &usize) -> bool {
    *n == 0
}

#[derive(Clone, Debug, Serialize)]
pub struct Cell {
    pub sheet: String,
    /// e.g. "B7".
    #[serde(rename = "ref")]
    pub reference: String,
    pub old: String,
    pub new: String,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct DiffResult {
    /// "text", "sheet", "image", "binary".
    pub kind: String,
    pub same: bool,
    pub summary: String,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub lines: Vec<Line>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub cells: Vec<Cell>,
    /// Share of pixels that differ (images).
    #[serde(skip_serializing_if = "is_zero_f")]
    pub changed: f64,
    /// PNG: changed pixels in red over B.
    #[serde(skip_serializing_if = "Vec::is_empty", serialize_with = "base64")]
    pub image: Vec<u8>,
    #[serde(rename = "sizeA")]
    pub size_a: i64,
    #[serde(rename = "sizeB")]
    pub size_b: i64,
    #[serde(skip_serializing_if = "is_zero")]
    pub added: usize,
    #[serde(skip_serializing_if = "is_zero")]
    pub removed: usize,
}

fn is_zero_f(n: &f64) -> bool {
    *n == 0.0
}

fn base64<S: Serializer>(b: &[u8], s: S) -> Result<S::Ok, S::Error> {
    use base64::Engine;
    s.serialize_str(&base64::engine::general_purpose::STANDARD.encode(b))
}

/// Text read from a file at most.
pub const MAX_TEXT: usize = 8 << 20;

pub(crate) fn ext(p: &Path) -> String {
    p.extension().map(|e| e.to_string_lossy().to_lowercase()).unwrap_or_default()
}

pub fn files(a: &Path, b: &Path) -> Result<DiffResult> {
    let (sa, sb) = (std::fs::metadata(a)?, std::fs::metadata(b)?);
    if sa.is_dir() || sb.is_dir() {
        bail!("folders can't be compared here; use `drive-atlas folders`");
    }
    let mut r = DiffResult { size_a: sa.len() as i64, size_b: sb.len() as i64, ..Default::default() };
    if sa.len() == sb.len() {
        if let (Ok(ha), Ok(hb)) = (hash::full_hash(a), hash::full_hash(b)) {
            if ha == hb {
                r.same = true;
                r.kind = kind_of(a).into();
                r.summary = "Identical files".into();
                return Ok(r);
            }
        }
    }
    let (ea, eb) = (ext(a), ext(b));
    if extract::is_sheet(&ea) && extract::is_sheet(&eb) {
        return extract::sheets(a, b, r);
    }
    if media::is_photo(&ea) && media::is_photo(&eb) {
        return images(a, b, r);
    }
    if let (Some(ta), Some(tb)) = (text(a), text(b)) {
        return Ok(texts(&ta, &tb, r));
    }
    r.kind = "binary".into();
    r.summary = format!("Different content ({} → {}); this file type can't be shown line by line", size(r.size_a), size(r.size_b));
    Ok(r)
}

fn kind_of(p: &Path) -> &'static str {
    let e = ext(p);
    if extract::is_sheet(&e) {
        "sheet"
    } else if media::is_photo(&e) {
        "image"
    } else if extract::has_extractor(&e) || extract::plain_text(&e) {
        "text"
    } else {
        "binary"
    }
}

fn size(n: i64) -> String {
    let f = n as f64;
    if n >= 1 << 30 {
        format!("{:.1} GB", f / (1u64 << 30) as f64)
    } else if n >= 1 << 20 {
        format!("{:.1} MB", f / (1u64 << 20) as f64)
    } else if n >= 1 << 10 {
        format!("{:.1} KB", f / 1024.0)
    } else {
        format!("{n} B")
    }
}

fn texts(a: &str, b: &str, mut r: DiffResult) -> DiffResult {
    r.kind = "text".into();
    let (la, lb) = (split_lines(a), split_lines(b));
    let ops = lines(&la, &lb);
    r.added = ops.iter().filter(|l| l.op == b'+').count();
    r.removed = ops.iter().filter(|l| l.op == b'-').count();
    r.lines = context(ops, 3);
    r.summary = match (r.added, r.removed) {
        (0, 0) => {
            r.same = true;
            "Same text (only formatting or hidden data differ)".into()
        }
        (n, 0) => format!("{n} lines added ({} → {} lines)", la.len(), lb.len()),
        (0, n) => format!("{n} lines removed ({} → {} lines)", la.len(), lb.len()),
        (p, m) => format!("{p} lines added, {m} removed ({} → {} lines)", la.len(), lb.len()),
    };
    r
}

fn split_lines(s: &str) -> Vec<&str> {
    let s = s.trim_end_matches(['\n', '\r']);
    if s.is_empty() {
        return Vec::new();
    }
    s.split('\n').map(|l| l.strip_suffix('\r').unwrap_or(l)).collect()
}

/// A line-by-line edit script (Myers), after taking off the common start and end.
pub fn lines(a: &[&str], b: &[&str]) -> Vec<Line> {
    let mut pre = 0;
    while pre < a.len() && pre < b.len() && a[pre] == b[pre] {
        pre += 1;
    }
    let mut suf = 0;
    while suf < a.len() - pre && suf < b.len() - pre && a[a.len() - 1 - suf] == b[b.len() - 1 - suf] {
        suf += 1;
    }
    let mut out: Vec<Line> = (0..pre).map(|i| Line { op: b' ', text: a[i].into(), a: i + 1, b: i + 1 }).collect();
    out.extend(myers(&a[pre..a.len() - suf], &b[pre..b.len() - suf], pre, pre));
    for i in 0..suf {
        let (ia, ib) = (a.len() - suf + i, b.len() - suf + i);
        out.push(Line { op: b' ', text: a[ia].into(), a: ia + 1, b: ib + 1 });
    }
    out
}

/// Beyond this many differences, show "all removed, all added" instead.
const MAX_EDITS: usize = 2000;

fn myers(a: &[&str], b: &[&str], off_a: usize, off_b: usize) -> Vec<Line> {
    let (n, m) = (a.len() as isize, b.len() as isize);
    if n == 0 && m == 0 {
        return Vec::new();
    }
    let max = n + m;
    let idx = |k: isize| (k + max + 1) as usize;
    let mut v = vec![0isize; (2 * max + 3) as usize];
    let mut trace: Vec<Vec<isize>> = Vec::new();
    let mut found = false;
    let mut d = 0;
    while d <= max && d <= MAX_EDITS as isize && !found {
        let mut k = -d;
        while k <= d {
            let mut x = if k == -d || (k != d && v[idx(k - 1)] < v[idx(k + 1)]) { v[idx(k + 1)] } else { v[idx(k - 1)] + 1 };
            let mut y = x - k;
            while x < n && y < m && a[x as usize] == b[y as usize] {
                x += 1;
                y += 1;
            }
            v[idx(k)] = x;
            if x >= n && y >= m {
                found = true;
                break;
            }
            k += 2;
        }
        // Only the diagonals -d-1..=d+1 matter for this step.
        trace.push(v[idx(-d - 1)..=idx(d + 1)].to_vec());
        d += 1;
    }
    if !found {
        let mut out: Vec<Line> =
            a.iter().enumerate().map(|(i, s)| Line { op: b'-', text: s.to_string(), a: off_a + i + 1, b: 0 }).collect();
        out.extend(b.iter().enumerate().map(|(i, s)| Line { op: b'+', text: s.to_string(), a: 0, b: off_b + i + 1 }));
        return out;
    }
    let (mut x, mut y) = (n, m);
    let mut rev = Vec::new();
    for d in (1..trace.len() as isize).rev() {
        let prev = &trace[(d - 1) as usize];
        let at = |k: isize| prev[(k + d) as usize]; // window of step d-1 starts at -d
        let k = x - y;
        let pk = if k == -d || (k != d && at(k - 1) < at(k + 1)) { k + 1 } else { k - 1 };
        let px = at(pk);
        let py = px - pk;
        while x > px && y > py {
            x -= 1;
            y -= 1;
            rev.push(Line { op: b' ', text: a[x as usize].into(), a: off_a + x as usize + 1, b: off_b + y as usize + 1 });
        }
        if x == px {
            y -= 1;
            rev.push(Line { op: b'+', text: b[y as usize].into(), a: 0, b: off_b + y as usize + 1 });
        } else {
            x -= 1;
            rev.push(Line { op: b'-', text: a[x as usize].into(), a: off_a + x as usize + 1, b: 0 });
        }
    }
    while x > 0 && y > 0 {
        x -= 1;
        y -= 1;
        rev.push(Line { op: b' ', text: a[x as usize].into(), a: off_a + x as usize + 1, b: off_b + y as usize + 1 });
    }
    rev.reverse();
    rev
}

/// Keeps `n` unchanged lines around each change and folds the rest.
pub fn context(ls: Vec<Line>, n: usize) -> Vec<Line> {
    let mut keep = vec![false; ls.len()];
    for (i, l) in ls.iter().enumerate() {
        if l.op != b' ' {
            for k in keep.iter_mut().take((i + n + 1).min(ls.len())).skip(i.saturating_sub(n)) {
                *k = true;
            }
        }
    }
    let fold = |n: usize| Line { op: b'~', text: format!("… {n} unchanged lines …"), a: 0, b: 0 };
    let mut out = Vec::new();
    let mut skipped = 0;
    for (l, k) in ls.into_iter().zip(keep) {
        if k {
            if skipped > 0 {
                out.push(fold(skipped));
                skipped = 0;
            }
            out.push(l);
        } else {
            skipped += 1;
        }
    }
    if skipped > 0 && !out.is_empty() {
        out.push(fold(skipped));
    }
    out
}

fn images(a: &Path, b: &Path, mut r: DiffResult) -> Result<DiffResult> {
    r.kind = "image".into();
    let name = |p: &Path| p.file_name().map(|n| n.to_string_lossy().into_owned()).unwrap_or_default();
    let (ia, _) = media::preview(a, &ext(a), 512).map_err(|e| anyhow!("{}: {e}", name(a)))?;
    let (ib, _) = media::preview(b, &ext(b), 512).map_err(|e| anyhow!("{}: {e}", name(b)))?;
    let (w, h) = ib.dimensions();
    let ra = media::resize_to(&ia, w, h); // compare at B's shape
    let mut out = image::RgbaImage::new(w, h);
    let mut changed = 0usize;
    for (x, y, cb) in ib.enumerate_pixels() {
        let ca = ra.get_pixel(x, y);
        let g = ((299 * cb[0] as u32 + 587 * cb[1] as u32 + 114 * cb[2] as u32) / 1000) as u8;
        if (0..3).any(|i| ca[i].abs_diff(cb[i]) > 40) {
            changed += 1;
            out.put_pixel(x, y, image::Rgba([255, g / 3, g / 3, 255]));
        } else {
            out.put_pixel(x, y, image::Rgba([g / 2, g / 2, g / 2, 255]));
        }
    }
    r.changed = changed as f64 / (w as f64 * h as f64).max(1.0);
    let mut png = std::io::Cursor::new(Vec::new());
    out.write_to(&mut png, image::ImageFormat::Png)?;
    r.image = png.into_inner();
    let aspect_a = ia.width() as f64 / ia.height().max(1) as f64;
    let aspect_b = w as f64 / h.max(1) as f64;
    let fp = media::distance(media::fingerprint(&ia), media::fingerprint(&ib));
    let pct = r.changed * 100.0;
    r.summary = if aspect_a / aspect_b > 1.05 || aspect_b / aspect_a > 1.05 {
        format!("Cropped or different shape; {pct:.0}% of the picture differs")
    } else if r.changed < 0.005 {
        "Looks the same (different file: size, quality or metadata)".into()
    } else if fp <= 10 {
        format!("Same photo, edited: {pct:.0}% of the picture changed")
    } else {
        format!("Different pictures: {pct:.0}% differs")
    };
    Ok(r)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn line_diff() {
        let a = ["one", "two", "three", "four"];
        let b = ["one", "2", "three", "four", "five"];
        let ls = lines(&a, &b);
        let ops: String = ls.iter().map(|l| l.op as char).collect();
        assert_eq!(ops, " -+  +");
        let c = context(lines(&(0..20).map(|_| "x").collect::<Vec<_>>(), &(0..19).map(|_| "x").collect::<Vec<_>>()), 3);
        assert_eq!(c[0].op, b'~');
    }

    #[test]
    fn text_files() {
        let d = tempfile::tempdir().unwrap();
        std::fs::write(d.path().join("a.txt"), "hello\nworld\n").unwrap();
        std::fs::write(d.path().join("b.txt"), "hello\nthere\nworld\n").unwrap();
        let r = files(&d.path().join("a.txt"), &d.path().join("b.txt")).unwrap();
        assert_eq!(r.summary, "1 lines added (2 → 3 lines)");
        std::fs::write(d.path().join("a.csv"), "name;sum\nAnna;5\n").unwrap();
        std::fs::write(d.path().join("b.csv"), "name;sum\nAnna;7\nBen;1\n").unwrap();
        let r = files(&d.path().join("a.csv"), &d.path().join("b.csv")).unwrap();
        assert_eq!(r.summary, "1 cells changed, 2 filled in");
        assert_eq!((r.cells[0].reference.as_str(), r.cells[0].new.as_str()), ("B2", "7"));
    }
}
