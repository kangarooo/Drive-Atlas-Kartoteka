//! QR codes (byte mode, error correction M, versions 1–10) for printable
//! drive labels – a phone camera shows which drive it is and where it is kept.
//! The same codes as the Go version, module for module.

use anyhow::{bail, Result};

use crate::catalog::Drive;
use crate::format;

pub struct Code {
    pub size: usize,
    pub version: usize,
    /// [y][x], true = dark.
    pub modules: Vec<Vec<bool>>,
}

/// (EC codewords per block, data codewords per block) for each version.
fn table(v: usize) -> (usize, &'static [usize]) {
    match v {
        1 => (10, &[16]),
        2 => (16, &[28]),
        3 => (26, &[44]),
        4 => (18, &[32, 32]),
        5 => (24, &[43, 43]),
        6 => (16, &[27, 27, 27, 27]),
        7 => (18, &[31, 31, 31, 31]),
        8 => (22, &[38, 38, 39, 39]),
        9 => (22, &[36, 36, 36, 37, 37]),
        _ => (26, &[43, 43, 43, 43, 44]),
    }
}

fn alignment(v: usize) -> &'static [usize] {
    match v {
        2 => &[6, 18],
        3 => &[6, 22],
        4 => &[6, 26],
        5 => &[6, 30],
        6 => &[6, 34],
        7 => &[6, 22, 38],
        8 => &[6, 24, 42],
        9 => &[6, 26, 46],
        10 => &[6, 28, 50],
        _ => &[],
    }
}

fn data_cap(v: usize) -> usize {
    table(v).1.iter().sum()
}

pub fn encode(text: &str) -> Result<Code> {
    let data = text.as_bytes();
    for v in 1..=10 {
        let count_bits = if v >= 10 { 16 } else { 8 };
        if 4 + count_bits + 8 * data.len() <= 8 * data_cap(v) {
            return Ok(build(v, data, count_bits));
        }
    }
    bail!("text too long for a label QR code (at most about 210 characters)")
}

fn add(bits: &mut Vec<bool>, v: usize, n: usize) {
    for i in (0..n).rev() {
        bits.push(v >> i & 1 == 1);
    }
}

fn build(v: usize, data: &[u8], count_bits: usize) -> Code {
    let cap = 8 * data_cap(v);
    let mut bb = Vec::new();
    add(&mut bb, 0b0100, 4);
    add(&mut bb, data.len(), count_bits);
    for &c in data {
        add(&mut bb, c as usize, 8);
    }
    let term = (cap - bb.len()).min(4);
    add(&mut bb, 0, term);
    while bb.len() % 8 != 0 {
        bb.push(false);
    }
    let mut pad = 0xEC;
    while bb.len() < cap {
        add(&mut bb, pad, 8);
        pad ^= 0xEC ^ 0x11;
    }
    let codewords: Vec<u8> = bb.chunks(8).map(|c| c.iter().fold(0u8, |b, &x| b << 1 | x as u8)).collect();
    let (ec, groups) = table(v);
    let mut off = 0;
    let (mut db, mut eb) = (Vec::new(), Vec::new());
    for &n in groups {
        let d = &codewords[off..off + n];
        off += n;
        eb.push(rs_remainder(d, ec));
        db.push(d);
    }
    let mut fin = Vec::new();
    for i in 0..*groups.last().unwrap() {
        fin.extend(db.iter().filter_map(|d| d.get(i)));
    }
    for i in 0..ec {
        fin.extend(eb.iter().map(|e| e[i]));
    }
    place(v, &fin)
}

struct Gf {
    exp: [u8; 512],
    log: [u8; 256],
}

fn gf() -> Gf {
    let mut g = Gf { exp: [0; 512], log: [0; 256] };
    let mut x = 1usize;
    for i in 0..255 {
        g.exp[i] = x as u8;
        g.log[x] = i as u8;
        x <<= 1;
        if x & 0x100 != 0 {
            x ^= 0x11D;
        }
    }
    for i in 255..512 {
        g.exp[i] = g.exp[i - 255];
    }
    g
}

fn mul(g: &Gf, a: u8, b: u8) -> u8 {
    if a == 0 || b == 0 {
        0
    } else {
        g.exp[g.log[a as usize] as usize + g.log[b as usize] as usize]
    }
}

fn rs_remainder(data: &[u8], n: usize) -> Vec<u8> {
    let g = gf();
    let mut gen = vec![1u8];
    for i in 0..n {
        let mut next = vec![0u8; gen.len() + 1];
        for (j, &c) in gen.iter().enumerate() {
            next[j] ^= c;
            next[j + 1] ^= mul(&g, c, g.exp[i]);
        }
        gen = next;
    }
    let gen = &gen[1..];
    let mut rem = vec![0u8; n];
    for &d in data {
        let f = d ^ rem[0];
        rem.rotate_left(1);
        rem[n - 1] = 0;
        for (r, &c) in rem.iter_mut().zip(gen) {
            *r ^= mul(&g, c, f);
        }
    }
    rem
}

#[derive(Clone)]
struct Grid {
    n: usize,
    dark: Vec<Vec<bool>>,
    reserved: Vec<Vec<bool>>,
}

impl Grid {
    fn new(n: usize) -> Grid {
        Grid { n, dark: vec![vec![false; n]; n], reserved: vec![vec![false; n]; n] }
    }
    fn set(&mut self, x: isize, y: isize, dark: bool) {
        if x >= 0 && y >= 0 && (x as usize) < self.n && (y as usize) < self.n {
            self.dark[y as usize][x as usize] = dark;
            self.reserved[y as usize][x as usize] = true;
        }
    }
    fn finder(&mut self, cx: isize, cy: isize) {
        for dy in -4..=4isize {
            for dx in -4..=4isize {
                let d = dx.abs().max(dy.abs());
                self.set(cx + dx, cy + dy, d != 2 && d != 4);
            }
        }
    }
    fn align(&mut self, cx: isize, cy: isize) {
        for dy in -2..=2isize {
            for dx in -2..=2isize {
                self.set(cx + dx, cy + dy, dx.abs().max(dy.abs()) != 1);
            }
        }
    }
    fn mask(&mut self, m: usize) {
        for y in 0..self.n {
            for x in 0..self.n {
                if self.reserved[y][x] {
                    continue;
                }
                let inv = match m {
                    0 => (x + y) % 2 == 0,
                    1 => y % 2 == 0,
                    2 => x % 3 == 0,
                    3 => (x + y) % 3 == 0,
                    4 => (x / 3 + y / 2) % 2 == 0,
                    5 => x * y % 2 + x * y % 3 == 0,
                    6 => (x * y % 2 + x * y % 3) % 2 == 0,
                    _ => ((x + y) % 2 + x * y % 3) % 2 == 0,
                };
                if inv {
                    self.dark[y][x] = !self.dark[y][x];
                }
            }
        }
    }
    fn format_bits(&mut self, mask: usize) {
        let data = mask; // level M is 00
        let mut rem = data;
        for _ in 0..10 {
            rem = (rem << 1) ^ ((rem >> 9) * 0x537);
        }
        let bits = (data << 10 | rem) ^ 0x5412;
        let bit = |i: usize| bits >> i & 1 == 1;
        let n = self.n as isize;
        for i in 0..=5 {
            self.set(8, i as isize, bit(i));
        }
        self.set(8, 7, bit(6));
        self.set(8, 8, bit(7));
        self.set(7, 8, bit(8));
        for i in 9..15 {
            self.set(14 - i as isize, 8, bit(i));
        }
        for i in 0..8 {
            self.set(n - 1 - i as isize, 8, bit(i));
        }
        for i in 8..15 {
            self.set(8, n - 15 + i as isize, bit(i));
        }
        self.set(8, n - 8, true); // the dark module
    }
    fn version_bits(&mut self, v: usize) {
        let mut rem = v;
        for _ in 0..12 {
            rem = (rem << 1) ^ ((rem >> 11) * 0x1F25);
        }
        let bits = v << 12 | rem;
        for i in 0..18 {
            let b = bits >> i & 1 == 1;
            let (a, c) = ((self.n - 11 + i % 3) as isize, (i / 3) as isize);
            self.set(a, c, b);
            self.set(c, a, b);
        }
    }
    fn penalty(&self) -> usize {
        let n = self.n;
        let mut score = 0;
        let runs = |get: &dyn Fn(usize, usize) -> bool| {
            let mut s = 0;
            for a in 0..n {
                let mut run = 1;
                for b in 1..=n {
                    if b < n && get(a, b) == get(a, b - 1) {
                        run += 1;
                        continue;
                    }
                    if run >= 5 {
                        s += run - 2;
                    }
                    run = 1;
                }
            }
            s
        };
        score += runs(&|y, x| self.dark[y][x]);
        score += runs(&|x, y| self.dark[y][x]);
        let mut dark = 0;
        for y in 0..n {
            for x in 0..n {
                dark += self.dark[y][x] as usize;
                if x < n - 1 && y < n - 1 {
                    let c = self.dark[y][x];
                    if self.dark[y][x + 1] == c && self.dark[y + 1][x] == c && self.dark[y + 1][x + 1] == c {
                        score += 3;
                    }
                }
            }
        }
        let pct = (dark * 100 / (n * n)) as isize;
        score + ((pct - 50).unsigned_abs() / 5 * 10)
    }
}

fn place(v: usize, cw: &[u8]) -> Code {
    let n = 17 + 4 * v;
    let mut g = Grid::new(n);
    for i in 0..n as isize {
        g.set(6, i, i % 2 == 0); // timing patterns
        g.set(i, 6, i % 2 == 0);
    }
    let ni = n as isize;
    g.finder(3, 3);
    g.finder(ni - 4, 3);
    g.finder(3, ni - 4);
    let pos = alignment(v);
    if !pos.is_empty() {
        let last = pos.len() - 1;
        for (i, &a) in pos.iter().enumerate() {
            for (j, &b) in pos.iter().enumerate() {
                if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
                    continue; // overlaps a finder pattern
                }
                g.align(a as isize, b as isize);
            }
        }
    }
    g.format_bits(0); // reserve the format areas (values set later)
    if v >= 7 {
        g.version_bits(v);
    }
    let (mut i, total) = (0, cw.len() * 8);
    let mut right = n as isize - 1;
    while right >= 1 {
        if right == 6 {
            right = 5;
        }
        for vert in 0..n {
            for j in 0..2 {
                let x = (right - j) as usize;
                let upward = (right + 1) & 2 == 0;
                let y = if upward { n - 1 - vert } else { vert };
                if !g.reserved[y][x] && i < total {
                    g.dark[y][x] = cw[i >> 3] >> (7 - (i & 7)) & 1 == 1;
                    i += 1;
                }
            }
        }
        right -= 2;
    }
    let mut best: Option<(usize, Vec<Vec<bool>>)> = None;
    for m in 0..8 {
        let mut t = g.clone();
        t.mask(m);
        t.format_bits(m);
        let s = t.penalty();
        if best.as_ref().map_or(true, |(b, _)| s < *b) {
            best = Some((s, t.dark));
        }
    }
    Code { size: n, version: v, modules: best.unwrap().1 }
}

impl Code {
    /// The code as an SVG with a 4-module quiet zone.
    pub fn svg(&self, px: usize) -> String {
        let q = 4;
        let total = self.size + 2 * q;
        let mut b = format!(
            r##"<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {total} {total}" width="{px}" height="{px}" shape-rendering="crispEdges"><rect width="{total}" height="{total}" fill="#fff"/><path fill="#000" d=""##
        );
        for (y, row) in self.modules.iter().enumerate() {
            for (x, &d) in row.iter().enumerate() {
                if d {
                    b += &format!("M{} {}h1v1h-1z", x + q, y + q);
                }
            }
        }
        b + "\"/></svg>"
    }
}

/// What a drive's QR code says.
pub fn label_text(d: &Drive) -> String {
    let mut parts = vec!["Drive Atlas drive".to_string(), format!("Label: {}", d.label), format!("ID: {}", d.id)];
    if !d.location.is_empty() {
        parts.push(format!("Kept at: {}", d.location));
    }
    if d.capacity > 0 {
        parts.push(format!("Size: {}", format::usize_fmt(d.capacity)));
    }
    let s = parts.join("\n");
    if s.len() <= 200 {
        return s;
    }
    let mut cut = 200;
    while !s.is_char_boundary(cut) {
        cut -= 1;
    }
    s[..cut].to_string()
}

/// A printable page of labels to cut out.
pub fn labels_html(ds: &[Drive]) -> Result<String> {
    let esc = crate::xmp::escape;
    let mut b = String::from(
        r#"<!doctype html><html><head><meta charset="utf-8"><title>Drive labels – Drive Atlas</title><style>
body{font:12px system-ui,-apple-system,"Segoe UI",sans-serif;margin:10mm;color:#000}
.hint{color:#555;margin-bottom:6mm}@media print{.hint{display:none}body{margin:5mm}}
.sheet{display:flex;flex-wrap:wrap;gap:4mm}
.lab{width:60mm;height:34mm;border:1px dashed #999;border-radius:2mm;padding:2mm;box-sizing:border-box;display:flex;gap:2mm;align-items:center;page-break-inside:avoid}
.lab svg{width:28mm;height:28mm;flex:none}.t{font-weight:700;font-size:13px;line-height:1.15;word-break:break-word}
.s{font-size:9px;color:#333;margin-top:1mm;line-height:1.3}
</style></head><body><div class="hint">Print this page and cut the labels out (dashed lines). A phone camera reading the code shows which drive it is and where it belongs.</div><div class="sheet">"#,
    );
    let today = chrono::Local::now().format("%Y-%m-%d");
    for d in ds {
        let c = encode(&label_text(d)).map_err(|e| anyhow::anyhow!("{}: {e}", d.label))?;
        b += &format!(r#"<div class="lab">{}<div><div class="t">{}</div><div class="s">ID {}"#, c.svg(106), esc(&d.label), esc(&d.id));
        if d.capacity > 0 {
            b += &format!(" · {}", format::usize_fmt(d.capacity));
        }
        if !d.location.is_empty() {
            b += &format!("<br>Kept at: {}", esc(&d.location));
        }
        b += &format!("<br>Drive Atlas · {today}</div></div></div>");
    }
    b += "</div></body></html>";
    Ok(b)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reed_solomon_and_layout() {
        // "HELLO WORLD" example from the QR specification (version 1-M).
        let data = [32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17];
        assert_eq!(rs_remainder(&data, 10), [196, 35, 39, 119, 235, 215, 231, 226, 93, 23]);
        for (len, v) in [(2, 1), (30, 3), (150, 8), (210, 10)] {
            let c = encode(&"x".repeat(len)).unwrap();
            assert_eq!((c.version, c.size), (v, 17 + 4 * v));
            assert!(c.modules[0][0] && c.modules[c.size - 8][8], "finder corner and dark module");
        }
        assert!(encode(&"x".repeat(400)).is_err());
    }
}
