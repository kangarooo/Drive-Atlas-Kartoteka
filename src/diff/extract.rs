//! Text and cell values out of office files, PDFs, e-books and web pages.

use std::collections::{HashMap, HashSet};
use std::io::Read;
use std::path::Path;
use std::sync::LazyLock;

use anyhow::{anyhow, bail, Result};
use quick_xml::events::Event;
use regex::bytes::Regex as BRegex;
use regex::Regex;

use super::{ext, Cell, DiffResult, MAX_TEXT};

pub(crate) fn has_extractor(e: &str) -> bool {
    matches!(e, "docx" | "docm" | "odt" | "odp" | "pptx" | "epub" | "pdf" | "html" | "htm" | "rtf")
}

pub(crate) fn plain_text(e: &str) -> bool {
    matches!(
        e,
        "txt"
            | "md"
            | "markdown"
            | "csv"
            | "tsv"
            | "json"
            | "xml"
            | "yaml"
            | "yml"
            | "ini"
            | "cfg"
            | "conf"
            | "log"
            | "tex"
            | "srt"
            | "vtt"
            | "go"
            | "py"
            | "js"
            | "ts"
            | "css"
            | "sh"
            | "bat"
            | "ps1"
            | "c"
            | "h"
            | "cpp"
            | "java"
            | "rs"
            | "php"
            | "rb"
            | "sql"
            | "toml"
            | "xmp"
    )
}

/// The readable text of a file, if it has any.
pub fn text(p: &Path) -> Option<String> {
    let e = ext(p);
    let r = match e.as_str() {
        "docx" | "docm" => zip_xml_text(p, &|n| n == "word/document.xml", &["p"], "t", "tab", "br"),
        "odt" | "odp" => zip_xml_text(p, &|n| n == "content.xml", &["p", "h"], "*", "tab", "line-break"),
        "pptx" => zip_xml_text(p, &|n| SLIDE.is_match(n), &["p"], "t", "", "br"),
        "epub" => zip_html_text(p),
        "pdf" => pdf_text(p),
        "html" | "htm" => read_limited(p).map(|b| html_text(&String::from_utf8_lossy(&b))),
        "rtf" => rtf_text(p),
        _ => {
            let b = read_limited(p).ok()?;
            return (plain_text(&e) || looks_text(&b)).then(|| String::from_utf8_lossy(&b).into_owned());
        }
    };
    r.ok()
}

fn read_limited(p: &Path) -> Result<Vec<u8>> {
    let mut b = Vec::new();
    std::fs::File::open(p)?.take(MAX_TEXT as u64).read_to_end(&mut b)?;
    Ok(b)
}

fn looks_text(b: &[u8]) -> bool {
    let mut b = b;
    if b.len() > 8192 {
        b = &b[..8192];
        // Don't fail on a character cut in half at the end.
        for _ in 0..3 {
            if std::str::from_utf8(b).is_ok() || b.is_empty() {
                break;
            }
            b = &b[..b.len() - 1];
        }
    }
    !b.contains(&0) && std::str::from_utf8(b).is_ok()
}

static SLIDE: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"^ppt/slides/slide(\d+)\.xml$").unwrap());

type Zip = zip::ZipArchive<std::fs::File>;

fn open_zip(p: &Path) -> Result<Zip> {
    Ok(zip::ZipArchive::new(std::fs::File::open(p)?)?)
}

/// Member names wanted, slides in number order.
fn zip_names(z: &Zip, want: &dyn Fn(&str) -> bool) -> Vec<String> {
    let mut names: Vec<String> = z.file_names().filter(|n| want(n)).map(String::from).collect();
    let num = |n: &str| SLIDE.captures(n).and_then(|c| c[1].parse::<u32>().ok()).unwrap_or(0);
    names.sort_by(|a, b| num(a).cmp(&num(b)).then(a.cmp(b)));
    names
}

fn zip_read(z: &mut Zip, name: &str, limit: u64) -> Result<Vec<u8>> {
    let mut b = Vec::new();
    z.by_name(name)?.take(limit).read_to_end(&mut b)?;
    Ok(b)
}

/// An XML token, with empty elements given as start + end like Go does.
enum Tok {
    Start(String, Vec<(String, String)>),
    End(String),
    Text(String),
}

fn local(name: &[u8]) -> String {
    let n = String::from_utf8_lossy(name);
    n.rsplit(':').next().unwrap_or(&n).to_string()
}

fn xml_tokens(data: &[u8], mut f: impl FnMut(Tok) -> bool) {
    let mut r = quick_xml::Reader::from_reader(data);
    r.config_mut().check_end_names = false;
    let mut buf = Vec::new();
    let attrs = |e: &quick_xml::events::BytesStart| -> Vec<(String, String)> {
        e.attributes().flatten().map(|a| (local(a.key.as_ref()), a.unescape_value().map(|v| v.into_owned()).unwrap_or_default())).collect()
    };
    loop {
        let go = match r.read_event_into(&mut buf) {
            Ok(Event::Start(e)) => f(Tok::Start(local(e.name().as_ref()), attrs(&e))),
            Ok(Event::Empty(e)) => {
                let n = local(e.name().as_ref());
                f(Tok::Start(n.clone(), attrs(&e))) && f(Tok::End(n))
            }
            Ok(Event::End(e)) => f(Tok::End(local(e.name().as_ref()))),
            Ok(Event::Text(t)) => f(Tok::Text(t.decode().map(|s| s.into_owned()).unwrap_or_default())),
            Ok(Event::CData(t)) => f(Tok::Text(String::from_utf8_lossy(&t).into_owned())),
            Ok(Event::GeneralRef(g)) => {
                let s = match g.resolve_char_ref() {
                    Ok(Some(c)) => c.to_string(),
                    _ => match g.decode().as_deref() {
                        Ok("amp") => "&".into(),
                        Ok("lt") => "<".into(),
                        Ok("gt") => ">".into(),
                        Ok("quot") => "\"".into(),
                        Ok("apos") => "'".into(),
                        _ => String::new(),
                    },
                };
                f(Tok::Text(s))
            }
            Ok(Event::Eof) | Err(_) => false,
            Ok(_) => true,
        };
        if !go {
            break;
        }
        buf.clear();
    }
}

fn zip_xml_text(p: &Path, want: &dyn Fn(&str) -> bool, paras: &[&str], text_tag: &str, tab_tag: &str, br_tag: &str) -> Result<String> {
    let mut z = open_zip(p)?;
    let mut sb = String::new();
    for name in zip_names(&z, want) {
        let data = zip_read(&mut z, &name, 64 << 20)?;
        let mut in_text = 0usize;
        xml_tokens(&data, |t| {
            match t {
                Tok::Start(n, _) => {
                    if !tab_tag.is_empty() && n == tab_tag {
                        sb.push('\t');
                    } else if n == br_tag {
                        sb.push('\n');
                    } else if text_tag == "*" || n == text_tag {
                        in_text += 1;
                    }
                }
                Tok::End(n) => {
                    if (text_tag == "*" || n == text_tag) && in_text > 0 {
                        in_text -= 1;
                    }
                    if paras.contains(&n.as_str()) {
                        sb.push('\n');
                    }
                }
                Tok::Text(s) => {
                    if in_text > 0 {
                        sb.push_str(&s);
                    }
                }
            }
            sb.len() <= MAX_TEXT
        });
    }
    Ok(sb)
}

fn zip_html_text(p: &Path) -> Result<String> {
    let mut z = open_zip(p)?;
    let mut sb = String::new();
    let names = zip_names(&z, &|n| {
        let n = n.to_lowercase();
        n.ends_with(".xhtml") || n.ends_with(".html") || n.ends_with(".htm")
    });
    for name in names {
        if let Ok(b) = zip_read(&mut z, &name, MAX_TEXT as u64) {
            sb += &html_text(&String::from_utf8_lossy(&b));
            sb.push('\n');
        }
    }
    Ok(sb)
}

static SCRIPT: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"(?is)<(script|style)[^>]*>.*?</(script|style)>").unwrap());
static BLOCK: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"(?i)<(br|/p|/div|/h[1-6]|/li|/tr|/title)[^>]*>").unwrap());
static TAG: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"(?s)<[^>]*>").unwrap());
static BLANK: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"[ \t]+").unwrap());

fn html_text(s: &str) -> String {
    let s = SCRIPT.replace_all(s, "");
    let s = BLOCK.replace_all(&s, "\n");
    let s = TAG.replace_all(&s, "");
    let mut s = s.into_owned();
    for (a, b) in [("&nbsp;", " "), ("&lt;", "<"), ("&gt;", ">"), ("&quot;", "\""), ("&#39;", "'"), ("&amp;", "&")] {
        s = s.replace(a, b);
    }
    s.split('\n').map(|l| BLANK.replace_all(l, " ").trim().to_string()).filter(|l| !l.is_empty()).collect::<Vec<_>>().join("\n")
}

static RTF_GROUP: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"\{\\\*[^{}]*\}|\{\\(fonttbl|colortbl|stylesheet|info)[^{}]*(\{[^{}]*\}[^{}]*)*\}").unwrap());
static RTF_PAR: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\\(par|line)\b ?").unwrap());
static RTF_CTRL: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\\[a-zA-Z]+-?\d* ?|\\'[0-9a-fA-F]{2}|[{}]").unwrap());

fn rtf_text(p: &Path) -> Result<String> {
    let b = read_limited(p)?;
    let s = String::from_utf8_lossy(&b);
    let s = RTF_GROUP.replace_all(&s, "");
    let s = RTF_PAR.replace_all(&s, "\n");
    Ok(RTF_CTRL.replace_all(&s, "").trim().to_string())
}

static STREAM: LazyLock<BRegex> = LazyLock::new(|| BRegex::new(r"(?s)<<(.*?)>>\s*stream\r?\n").unwrap());
static TJ: LazyLock<BRegex> =
    LazyLock::new(|| BRegex::new(r"(?s-u)\((?:\\.|[^\\)])*\)\s*Tj|\[(?:[^\]]*)\]\s*TJ|T\*|(?:-?[\d.]+\s+){2}T[dD]|ET").unwrap());
static PDF_STR: LazyLock<BRegex> = LazyLock::new(|| BRegex::new(r"(?s-u)\((?:\\.|[^\\)])*\)").unwrap());

/// Text drawn with simple fonts in a PDF (no OCR, no CID fonts).
fn pdf_text(p: &Path) -> Result<String> {
    let b = read_limited(p)?;
    if !b.starts_with(b"%PDF") {
        bail!("not a PDF");
    }
    let mut sb = String::new();
    for c in STREAM.captures_iter(&b) {
        let dict = String::from_utf8_lossy(&c[1]);
        let start = c.get(0).unwrap().end();
        let Some(end) = b[start..].windows(9).position(|w| w == b"endstream") else { break };
        let mut data = b[start..start + end].to_vec();
        if dict.contains("/Image") || (dict.contains("/XObject") && !dict.contains("/Form")) {
            continue;
        }
        if dict.contains("FlateDecode") {
            let mut out = Vec::new();
            if flate2::read::ZlibDecoder::new(&data[..]).take(32 << 20).read_to_end(&mut out).is_err() && out.is_empty() {
                continue;
            }
            data = out;
        } else if dict.contains("/Filter") {
            continue; // other encodings aren't read
        }
        if !data.windows(2).any(|w| w == b"BT") {
            continue;
        }
        let mut line = false;
        for m in TJ.find_iter(&data) {
            let ms = m.as_bytes();
            if ms == b"ET" || ms == b"T*" || ms.ends_with(b"Td") || ms.ends_with(b"TD") {
                if line {
                    sb.push('\n');
                    line = false;
                }
            } else {
                for s in PDF_STR.find_iter(ms) {
                    let s = s.as_bytes();
                    sb += &pdf_string(&s[1..s.len() - 1]);
                    line = true;
                }
            }
        }
        if line {
            sb.push('\n');
        }
        if sb.len() > MAX_TEXT {
            break;
        }
    }
    if sb.trim().is_empty() {
        bail!("no readable text in this PDF");
    }
    Ok(sb)
}

fn pdf_string(s: &[u8]) -> String {
    let mut b = Vec::new();
    let mut i = 0;
    while i < s.len() {
        let c = s[i];
        if c != b'\\' || i + 1 >= s.len() {
            b.push(c);
            i += 1;
            continue;
        }
        i += 1;
        match s[i] {
            b'n' => b.push(b'\n'),
            b't' => b.push(b'\t'),
            b'r' | b'b' | b'f' => {}
            c @ (b'(' | b')' | b'\\') => b.push(c),
            b'0'..=b'7' => {
                let mut j = i;
                while j < s.len() && j < i + 3 && (b'0'..=b'7').contains(&s[j]) {
                    j += 1;
                }
                let n = u32::from_str_radix(std::str::from_utf8(&s[i..j]).unwrap(), 8).unwrap_or(0);
                b.push(n as u8);
                i = j - 1;
            }
            _ => {}
        }
        i += 1;
    }
    match String::from_utf8(b) {
        Ok(s) => s,
        Err(e) => e.into_bytes().iter().map(|&c| c as char).collect(), // Latin-1
    }
}

pub(crate) fn is_sheet(e: &str) -> bool {
    matches!(e, "xlsx" | "xlsm" | "ods" | "csv" | "tsv")
}

/// Sheet name → cell ("B7") → value.
pub type Sheet = HashMap<String, HashMap<String, String>>;

pub fn read_sheet(p: &Path) -> Result<(Sheet, Vec<String>)> {
    match ext(p).as_str() {
        "xlsx" | "xlsm" => read_xlsx(p),
        "ods" => read_ods(p),
        _ => read_csv(p),
    }
}

pub(crate) fn sheets(a: &Path, b: &Path, mut r: DiffResult) -> Result<DiffResult> {
    r.kind = "sheet".into();
    let (sa, order_a) = read_sheet(a)?;
    let (sb, order_b) = read_sheet(b)?;
    let mut order = order_a.clone();
    let seen: HashSet<&String> = order_a.iter().collect();
    order.extend(order_b.iter().filter(|n| !seen.contains(n)).cloned());
    let (mut added_sheets, mut removed_sheets) = (0, 0);
    let empty = HashMap::new();
    for name in &order {
        let ca = sa.get(name);
        let cb = sb.get(name);
        added_sheets += ca.is_none() as usize;
        removed_sheets += cb.is_none() as usize;
        let (ca, cb) = (ca.unwrap_or(&empty), cb.unwrap_or(&empty));
        let mut keys: Vec<&String> = ca.keys().chain(cb.keys()).collect::<HashSet<_>>().into_iter().collect();
        keys.sort_by_key(|k| split_ref(k));
        for k in keys {
            let (o, n) = (ca.get(k).map(|s| s.as_str()).unwrap_or(""), cb.get(k).map(|s| s.as_str()).unwrap_or(""));
            if o != n {
                r.cells.push(Cell { sheet: name.clone(), reference: k.clone(), old: o.into(), new: n.into() });
                if o.is_empty() {
                    r.added += 1;
                } else if n.is_empty() {
                    r.removed += 1;
                }
            }
        }
    }
    if r.cells.is_empty() && added_sheets == 0 && removed_sheets == 0 {
        r.same = true;
        r.summary = "Same values in every cell (formatting may differ)".into();
        return Ok(r);
    }
    let changed = r.cells.len() - r.added - r.removed;
    let mut parts = Vec::new();
    for (n, what) in [
        (changed, "cells changed"),
        (r.added, "filled in"),
        (r.removed, "emptied"),
        (added_sheets, "sheets added"),
        (removed_sheets, "sheets removed"),
    ] {
        if n > 0 {
            parts.push(format!("{n} {what}"));
        }
    }
    r.summary = parts.join(", ");
    r.cells.truncate(5000);
    Ok(r)
}

/// "B7" → (row 7, column 2).
fn split_ref(r: &str) -> (u64, u64) {
    let i = r.find(|c: char| c.is_ascii_digit()).unwrap_or(r.len());
    let (letters, digits) = r.split_at(i);
    if letters.is_empty() || !letters.bytes().all(|c| c.is_ascii_uppercase()) || digits.is_empty() {
        return (0, 0);
    }
    let col = letters.bytes().fold(0u64, |c, b| c * 26 + (b - b'A' + 1) as u64);
    (digits.parse().unwrap_or(0), col)
}

/// 1 → "A", 27 → "AA".
pub fn col_name(mut n: usize) -> String {
    let mut s = Vec::new();
    while n > 0 {
        n -= 1;
        s.push(b'A' + (n % 26) as u8);
        n /= 26;
    }
    s.reverse();
    String::from_utf8(s).unwrap()
}

fn read_csv(p: &Path) -> Result<(Sheet, Vec<String>)> {
    let b = read_limited(p)?;
    let first = b.split(|&c| c == b'\n').next().unwrap_or(&[]);
    let delim = if ext(p) == "tsv" {
        b'\t'
    } else if first.iter().filter(|&&c| c == b';').count() > first.iter().filter(|&&c| c == b',').count() {
        b';' // common in Europe
    } else {
        b','
    };
    let mut rd = csv::ReaderBuilder::new().has_headers(false).flexible(true).delimiter(delim).from_reader(&b[..]);
    let mut cells = HashMap::new();
    for (row, rec) in rd.byte_records().enumerate() {
        let Ok(rec) = rec else { break };
        for (c, v) in rec.iter().enumerate().filter(|(_, v)| !v.is_empty()) {
            cells.insert(format!("{}{}", col_name(c + 1), row + 1), String::from_utf8_lossy(v).into_owned());
        }
    }
    Ok((HashMap::from([("Sheet".to_string(), cells)]), vec!["Sheet".into()]))
}

fn read_xlsx(p: &Path) -> Result<(Sheet, Vec<String>)> {
    let mut z = open_zip(p)?;
    // Shared strings: one <si> each, of <t> or rich-text runs <r><t>.
    let mut shared = Vec::new();
    if let Ok(data) = zip_read(&mut z, "xl/sharedStrings.xml", 256 << 20) {
        let (mut cur, mut in_t, mut in_si, mut in_rph) = (String::new(), false, false, false);
        xml_tokens(&data, |t| {
            match t {
                Tok::Start(n, _) if n == "si" => (in_si, cur) = (true, String::new()),
                Tok::Start(n, _) if n == "rPh" => in_rph = true, // phonetic hints aren't text
                Tok::Start(n, _) if n == "t" => in_t = true,
                Tok::End(n) if n == "t" => in_t = false,
                Tok::End(n) if n == "rPh" => in_rph = false,
                Tok::End(n) if n == "si" => {
                    shared.push(std::mem::take(&mut cur));
                    in_si = false;
                }
                Tok::Text(s) if in_t && in_si && !in_rph => cur += &s,
                _ => {}
            }
            true
        });
    }
    let wb = zip_read(&mut z, "xl/workbook.xml", 64 << 20).map_err(|_| anyhow!("xl/workbook.xml missing"))?;
    let mut sheets: Vec<(String, String)> = Vec::new();
    xml_tokens(&wb, |t| {
        if let Tok::Start(n, a) = t {
            if n == "sheet" {
                let get = |k: &str| a.iter().find(|(n, _)| n == k).map(|(_, v)| v.clone()).unwrap_or_default();
                sheets.push((get("name"), get("id")));
            }
        }
        true
    });
    let mut target = HashMap::new();
    if let Ok(rels) = zip_read(&mut z, "xl/_rels/workbook.xml.rels", 16 << 20) {
        xml_tokens(&rels, |t| {
            if let Tok::Start(n, a) = t {
                if n == "Relationship" {
                    let get = |k: &str| a.iter().find(|(n, _)| n == k).map(|(_, v)| v.clone()).unwrap_or_default();
                    let mut t = get("Target").trim_start_matches('/').to_string();
                    if !t.starts_with("xl/") {
                        t = format!("xl/{t}");
                    }
                    target.insert(get("Id"), t);
                }
            }
            true
        });
    }
    let (mut out, mut order) = (HashMap::new(), Vec::new());
    for (i, (name, rid)) in sheets.iter().enumerate() {
        let file = target.get(rid).cloned().unwrap_or_else(|| format!("xl/worksheets/sheet{}.xml", i + 1));
        let Ok(data) = zip_read(&mut z, &file, 256 << 20) else { continue };
        let mut cells = HashMap::new();
        let (mut r, mut typ, mut v, mut f, mut is) = (String::new(), String::new(), String::new(), String::new(), String::new());
        let mut field = "";
        xml_tokens(&data, |t| {
            match t {
                Tok::Start(n, a) => match n.as_str() {
                    "c" => {
                        let get = |k: &str| a.iter().find(|(n, _)| n == k).map(|(_, v)| v.clone()).unwrap_or_default();
                        (r, typ) = (get("r"), get("t"));
                        (v, f, is) = (String::new(), String::new(), String::new());
                    }
                    "v" => field = "v",
                    "f" => field = "f",
                    "t" => field = "is",
                    _ => {}
                },
                Tok::End(n) => match n.as_str() {
                    "v" | "f" | "t" => field = "",
                    "c" => {
                        let mut val = match typ.as_str() {
                            "s" => v.parse::<usize>().ok().and_then(|i| shared.get(i).cloned()).unwrap_or_else(|| v.clone()),
                            "inlineStr" => is.clone(),
                            _ => v.clone(),
                        };
                        if !f.is_empty() {
                            val += &format!("  [={f}]");
                        }
                        if !val.is_empty() {
                            cells.insert(r.clone(), val);
                        }
                    }
                    _ => {}
                },
                Tok::Text(s) => match field {
                    "v" => v += &s,
                    "f" => f += &s,
                    "is" => is += &s,
                    _ => {}
                },
            }
            true
        });
        out.insert(name.clone(), cells);
        order.push(name.clone());
    }
    Ok((out, order))
}

fn read_ods(p: &Path) -> Result<(Sheet, Vec<String>)> {
    let mut z = open_zip(p)?;
    let data = zip_read(&mut z, "content.xml", 256 << 20).map_err(|_| anyhow!("content.xml missing"))?;
    let (mut out, mut order): (Sheet, Vec<String>) = (HashMap::new(), Vec::new());
    let mut cur: Option<String> = None;
    let (mut row, mut col, mut repeat) = (0usize, 0usize, 1usize);
    let (mut in_cell, mut in_p) = (false, false);
    let mut val = String::new();
    xml_tokens(&data, |t| {
        match t {
            Tok::Start(n, a) => {
                let get = |k: &str| a.iter().find(|(n, _)| n == k).map(|(_, v)| v.clone()).unwrap_or_default();
                match n.as_str() {
                    "table" => {
                        let name = get("name");
                        out.insert(name.clone(), HashMap::new());
                        order.push(name.clone());
                        cur = Some(name);
                        row = 0;
                    }
                    "table-row" => {
                        let n: usize = get("number-rows-repeated").parse().unwrap_or(0);
                        if n > 1 && n < 10000 {
                            row += n - 1; // empty repeated rows
                        }
                        row += 1;
                        col = 0;
                    }
                    "table-cell" | "covered-table-cell" => {
                        repeat = get("number-columns-repeated").parse().unwrap_or(1);
                        if !(1..=1000).contains(&repeat) {
                            repeat = 1;
                        }
                        in_cell = true;
                        val.clear();
                        let (v, d) = (get("value"), get("date-value"));
                        if !v.is_empty() || !d.is_empty() {
                            val += if v.is_empty() { &d } else { &v };
                            in_cell = false; // the value is in the attribute
                        }
                    }
                    "p" => {
                        if in_cell && !val.is_empty() {
                            val.push('\n');
                        }
                        in_p = true;
                    }
                    _ => {}
                }
            }
            Tok::Text(s) => {
                if in_cell && in_p {
                    val += &s;
                }
            }
            Tok::End(n) => match n.as_str() {
                "p" => in_p = false,
                "table-cell" | "covered-table-cell" => {
                    for _ in 0..repeat {
                        col += 1;
                        if let (false, Some(c)) = (val.is_empty(), cur.as_ref().and_then(|c| out.get_mut(c))) {
                            c.insert(format!("{}{}", col_name(col), row), val.clone());
                        }
                    }
                    in_cell = false;
                    val.clear();
                }
                _ => {}
            },
        }
        true
    });
    Ok((out, order))
}
