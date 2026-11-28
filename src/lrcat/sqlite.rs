//! A small read-only SQLite reader: enough to list the rows of a table in a
//! Lightroom catalog (including changes still in the -wal file), without
//! linking SQLite. Like the Go version's.

use std::collections::HashMap;
use std::path::Path;
use std::sync::LazyLock;

use anyhow::{anyhow, bail, Result};
use regex::Regex;

#[derive(Clone, Debug, PartialEq)]
pub enum Value {
    Null,
    Int(i64),
    Float(f64),
    Text(String),
    Blob(Vec<u8>),
}

impl Value {
    pub fn int(&self) -> Option<i64> {
        match self {
            Value::Int(i) => Some(*i),
            _ => None,
        }
    }
    pub fn text(&self) -> Option<&str> {
        match self {
            Value::Text(s) => Some(s),
            _ => None,
        }
    }
}

pub struct Db {
    data: Vec<u8>,
    page_size: usize,
    usable: usize,
    /// Page number → newest committed copy from the -wal file.
    wal: HashMap<u32, Vec<u8>>,
}

fn be16(b: &[u8]) -> usize {
    u16::from_be_bytes([b[0], b[1]]) as usize
}

fn be32(b: &[u8]) -> u32 {
    u32::from_be_bytes([b[0], b[1], b[2], b[3]])
}

impl Db {
    pub fn open(path: &Path) -> Result<Db> {
        let data = std::fs::read(path)?;
        if data.len() < 100 || &data[..16] != b"SQLite format 3\0" {
            bail!("not an SQLite database");
        }
        let mut ps = be16(&data[16..]);
        if ps == 1 {
            ps = 65536;
        }
        if ps < 512 || !ps.is_power_of_two() {
            bail!("bad page size");
        }
        if be32(&data[56..]) > 1 {
            bail!("only UTF-8 databases are supported");
        }
        let usable = ps - data[20] as usize;
        let mut wal_path = path.as_os_str().to_owned();
        wal_path.push("-wal");
        let wal = std::fs::read(&wal_path).map(|w| read_wal(&w, ps)).unwrap_or_default();
        Ok(Db { data, page_size: ps, usable, wal })
    }

    fn page(&self, n: u32) -> Result<&[u8]> {
        if let Some(p) = self.wal.get(&n) {
            return Ok(p);
        }
        let off = (n as usize).wrapping_sub(1).wrapping_mul(self.page_size);
        if n == 0 || off + self.page_size > self.data.len() {
            bail!("page {n} out of range");
        }
        Ok(&self.data[off..off + self.page_size])
    }

    /// Calls f(rowid, columns) for each row of the table b-tree at `root`;
    /// f returns false to stop.
    fn scan(&self, root: u32, f: &mut dyn FnMut(i64, Vec<Value>) -> Result<bool>) -> Result<()> {
        let mut seen = std::collections::HashSet::new();
        self.walk(root, &mut seen, f).map(|_| ())
    }

    fn walk(&self, n: u32, seen: &mut std::collections::HashSet<u32>, f: &mut dyn FnMut(i64, Vec<Value>) -> Result<bool>) -> Result<bool> {
        if !seen.insert(n) {
            bail!("loop in the database");
        }
        let p = self.page(n)?;
        let h = if n == 1 { 100 } else { 0 };
        let cells = be16(&p[h + 3..]);
        match p[h] {
            0x05 => {
                for i in 0..cells {
                    let c = be16(&p[h + 12 + 2 * i..]);
                    if !self.walk(be32(&p[c..]), seen, f)? {
                        return Ok(false);
                    }
                }
                self.walk(be32(&p[h + 8..]), seen, f)
            }
            0x0d => {
                for i in 0..cells {
                    let c = be16(&p[h + 8 + 2 * i..]);
                    let (size, k) = varint(&p[c..]);
                    let (id, k2) = varint(&p[c + k..]);
                    let payload = self.payload(p, c + k + k2, size as usize)?;
                    if !f(id as i64, record(&payload)?)? {
                        return Ok(false);
                    }
                }
                Ok(true)
            }
            t => bail!("unexpected page type {t}"),
        }
    }

    fn payload(&self, p: &[u8], at: usize, size: usize) -> Result<Vec<u8>> {
        let u = self.usable;
        let x = u - 35;
        let mut local = size;
        if size > x {
            let m = (u - 12) * 32 / 255 - 23;
            let k = m + (size - m) % (u - 4);
            local = if k <= x { k } else { m };
        }
        if at + local > p.len() {
            bail!("cell out of page");
        }
        let mut out = Vec::with_capacity(size);
        out.extend_from_slice(&p[at..at + local]);
        if local == size {
            return Ok(out);
        }
        let mut next = be32(&p[at + local..]);
        while out.len() < size && next != 0 {
            let op = self.page(next)?;
            next = be32(op);
            let take = (size - out.len()).min(u - 4);
            out.extend_from_slice(&op[4..4 + take]);
        }
        if out.len() != size {
            bail!("short overflow chain");
        }
        Ok(out)
    }

    fn table(&self, name: &str) -> Result<Table> {
        let mut found: Option<Result<Table>> = None;
        self.scan(1, &mut |_, cols| {
            if cols.len() < 5 || cols[0].text() != Some("table") || !cols[1].text().is_some_and(|n| n.eq_ignore_ascii_case(name)) {
                return Ok(true);
            }
            let root = cols[3].int().unwrap_or(0) as u32;
            let sql = cols[4].text().unwrap_or("");
            found = Some(parse_create(sql, root).ok_or_else(|| anyhow!("can't read table {name}")));
            Ok(false)
        })?;
        found.unwrap_or_else(|| Err(anyhow!("no table {name} (is this a Lightroom catalog?)")))
    }

    /// Every row of a table, by column name.
    pub fn rows(&self, name: &str) -> Result<Vec<HashMap<String, Value>>> {
        let t = self.table(name)?;
        let mut out = Vec::new();
        self.scan(t.root, &mut |id, cols| {
            let mut m = HashMap::new();
            for (i, c) in t.cols.iter().enumerate() {
                if Some(i) == t.rowid {
                    m.insert(c.clone(), Value::Int(id)); // stored as NULL: it is the rowid
                } else if let Some(v) = cols.get(i) {
                    m.insert(c.clone(), v.clone());
                }
            }
            out.push(m);
            Ok(true)
        })?;
        Ok(out)
    }
}

fn read_wal(w: &[u8], page_size: usize) -> HashMap<u32, Vec<u8>> {
    let mut committed = HashMap::new();
    if w.len() < 32 || !matches!(be32(w), 0x377f0682 | 0x377f0683) || be32(&w[8..]) as usize != page_size {
        return committed;
    }
    let (salt1, salt2) = (be32(&w[16..]), be32(&w[20..]));
    let mut pending: HashMap<u32, Vec<u8>> = HashMap::new();
    let mut off = 32;
    while off + 24 + page_size <= w.len() {
        let h = &w[off..off + 24];
        if be32(&h[8..]) != salt1 || be32(&h[12..]) != salt2 {
            break; // frames from an older WAL generation
        }
        pending.insert(be32(h), w[off + 24..off + 24 + page_size].to_vec());
        if be32(&h[4..]) != 0 {
            committed.extend(pending.drain()); // a commit frame
        }
        off += 24 + page_size;
    }
    committed
}

fn varint(b: &[u8]) -> (u64, usize) {
    let mut v = 0u64;
    for (i, &c) in b.iter().enumerate().take(9) {
        if i == 8 {
            return (v << 8 | c as u64, 9);
        }
        v = v << 7 | (c & 0x7f) as u64;
        if c < 0x80 {
            return (v, i + 1);
        }
    }
    (v, b.len())
}

fn record(b: &[u8]) -> Result<Vec<Value>> {
    let (hs, n) = varint(b);
    let hs = hs as usize;
    if hs > b.len() {
        bail!("bad record");
    }
    let mut types = Vec::new();
    let mut i = n;
    while i < hs {
        let (t, k) = varint(&b[i..]);
        types.push(t);
        i += k;
    }
    let mut pos = hs;
    let mut cols = Vec::with_capacity(types.len());
    for t in types {
        let sz = match t {
            0 | 8 | 9 => 0,
            1..=4 => t as usize,
            5 => 6,
            6 | 7 => 8,
            t if t >= 12 => (t as usize - 12) / 2,
            _ => bail!("bad serial type"),
        };
        if pos + sz > b.len() {
            bail!("record overruns");
        }
        let v = &b[pos..pos + sz];
        cols.push(match t {
            0 => Value::Null,
            8 => Value::Int(0),
            9 => Value::Int(1),
            1..=6 => {
                let x = v.iter().fold(0i64, |x, &c| x << 8 | c as i64);
                let shift = 64 - 8 * sz as u32;
                Value::Int(x << shift >> shift) // sign-extend
            }
            7 => Value::Float(f64::from_bits(u64::from_be_bytes(v.try_into().unwrap()))),
            t if t % 2 == 0 => Value::Blob(v.to_vec()),
            _ => Value::Text(String::from_utf8_lossy(v).into_owned()),
        });
        pos += sz;
    }
    Ok(cols)
}

struct Table {
    root: u32,
    cols: Vec<String>,
    /// An INTEGER PRIMARY KEY column (it is the rowid).
    rowid: Option<usize>,
}

static CREATE: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"(?is)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?[^(]*\((.*)\)\s*(WITHOUT\s+ROWID)?\s*$").unwrap());

fn parse_create(sql: &str, root: u32) -> Option<Table> {
    let c = CREATE.captures(sql)?;
    if c.get(2).is_some() {
        return None;
    }
    let mut t = Table { root, cols: Vec::new(), rowid: None };
    for def in split_top(&c[1]) {
        let Some(first) = def.split_whitespace().next() else { continue };
        if matches!(first.to_uppercase().as_str(), "PRIMARY" | "UNIQUE" | "CHECK" | "FOREIGN" | "CONSTRAINT") {
            continue;
        }
        t.cols.push(first.trim_matches(|c| "\"`[]".contains(c)).to_string());
        let u = def.to_uppercase();
        if u.contains("INTEGER") && u.contains("PRIMARY KEY") {
            t.rowid = Some(t.cols.len() - 1);
        }
    }
    Some(t)
}

fn split_top(s: &str) -> Vec<&str> {
    let (mut out, mut depth, mut start) = (Vec::new(), 0i32, 0);
    for (i, c) in s.char_indices() {
        match c {
            '(' => depth += 1,
            ')' => depth -= 1,
            ',' if depth == 0 => {
                out.push(&s[start..i]);
                start = i + 1;
            }
            _ => {}
        }
    }
    out.push(&s[start..]);
    out
}
