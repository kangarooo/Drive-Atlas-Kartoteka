//! File kinds, photo metadata (EXIF: capture time, camera, orientation, and
//! the JPEG previews embedded in RAW files), previews, photo fingerprints and
//! colour words – ported from the Go version so that both produce the same
//! capture times and (near enough) the same fingerprints.

use std::fs::File;
use std::io::{Read, Seek, SeekFrom};
use std::path::Path;

use anyhow::{anyhow, bail, Result};
use chrono::{Local, NaiveDateTime, TimeZone};
use image::{ImageDecoder, ImageReader, RgbaImage};

// ---------- kinds ----------

/// A coarse file category, as used by `type:` in searches.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Kind {
    Image,
    Raw,
    Video,
    Audio,
    Doc,
    Archive,
    Other,
}

impl Kind {
    pub fn as_str(self) -> &'static str {
        match self {
            Kind::Image => "image",
            Kind::Raw => "raw",
            Kind::Video => "video",
            Kind::Audio => "audio",
            Kind::Doc => "doc",
            Kind::Archive => "archive",
            Kind::Other => "other",
        }
    }
}

const KINDS: &[(Kind, &str)] = &[
    (Kind::Image, "jpg jpeg jpe png gif webp heic heif avif tif tiff bmp psd psb jxl"),
    (Kind::Raw, "cr2 cr3 crw nef nrw arw srf sr2 dng raf orf rw2 pef srw x3f 3fr iiq rwl erf mef mos kdc dcr"),
    (Kind::Video, "mp4 m4v mov avi mkv mts m2ts mxf r3d braw insv 3gp webm wmv mpg mpeg"),
    (Kind::Audio, "wav mp3 flac aac m4a ogg opus aif aiff wma"),
    (Kind::Doc, "pdf doc docx odt rtf txt md xls xlsx ods csv ppt pptx odp pages numbers key epub html htm"),
    (Kind::Archive, "zip rar 7z tar gz tgz bz2 xz zst"),
];

/// The kind for an extension without the dot.
pub fn kind_of(ext: &str) -> Kind {
    let ext = ext.to_lowercase();
    KINDS.iter().find(|(_, l)| l.split(' ').any(|e| e == ext)).map(|(k, _)| *k).unwrap_or(Kind::Other)
}

/// A still image or RAW file.
pub fn is_photo(ext: &str) -> bool {
    matches!(kind_of(ext), Kind::Image | Kind::Raw)
}

/// A preview can be made: decoded directly, or from a RAW/TIFF's embedded JPEG.
pub fn decodable(ext: &str) -> bool {
    matches!(ext.to_lowercase().as_str(), "jpg" | "jpeg" | "jpe" | "png" | "gif" | "webp") || has_tiff_layout(ext)
}

fn has_tiff_layout(ext: &str) -> bool {
    matches!(
        ext.to_lowercase().as_str(),
        "cr2"
            | "nef"
            | "nrw"
            | "arw"
            | "srf"
            | "sr2"
            | "dng"
            | "pef"
            | "srw"
            | "3fr"
            | "iiq"
            | "erf"
            | "mef"
            | "mos"
            | "kdc"
            | "dcr"
            | "tif"
            | "tiff"
            | "rwl"
            | "orf"
            | "rw2"
    )
}

// ---------- EXIF ----------

#[derive(Clone, Copy, Debug, PartialEq)]
struct Span {
    off: u64,
    n: u64,
}

/// What a photo's EXIF says.
#[derive(Debug, Default, Clone)]
pub struct Meta {
    /// Capture time, unix seconds (EXIF times are local time); 0 = unknown.
    pub taken: i64,
    pub make: String,
    pub model: String,
    /// EXIF orientation 1..8 (0 = unknown).
    pub orientation: u16,
    pub width: u32,
    pub height: u32,
    previews: Vec<Span>,
}

impl Meta {
    /// "Make Model" without the maker's name twice.
    pub fn camera(&self) -> String {
        let mk = self.make.trim();
        let md = self.model.trim();
        if let Some(first) = mk.split_whitespace().next() {
            if md.to_lowercase().starts_with(&first.to_lowercase()) {
                return md.to_string();
            }
        }
        format!("{mk} {md}").trim().to_string()
    }
}

trait ReadAt {
    fn read_at(&mut self, buf: &mut [u8], off: u64) -> std::io::Result<()>;
}

impl ReadAt for File {
    fn read_at(&mut self, buf: &mut [u8], off: u64) -> std::io::Result<()> {
        self.seek(SeekFrom::Start(off))?;
        self.read_exact(buf)
    }
}

/// Reads EXIF from a JPEG or a TIFF-based RAW file.
pub fn read_meta(path: &Path) -> Option<Meta> {
    let mut f = File::open(path).ok()?;
    let size = f.metadata().ok()?.len();
    read_meta_from(&mut f, size)
}

fn read_meta_from(r: &mut File, size: u64) -> Option<Meta> {
    let mut head = [0u8; 4];
    r.read_at(&mut head, 0).ok()?;
    if head[0] == 0xFF && head[1] == 0xD8 {
        return Some(read_jpeg_meta(r, size));
    }
    if &head == b"II*\0" || &head == b"MM\0*" || &head == b"IIRO" || &head == b"IIU\0" {
        let mut m = Meta::default();
        parse_tiff(r, 0, size, &mut m);
        return Some(m);
    }
    None
}

fn read_jpeg_meta(r: &mut File, size: u64) -> Meta {
    let mut m = Meta::default();
    let mut off = 2u64;
    let mut hdr = [0u8; 4];
    for _ in 0..64 {
        if off + 4 > size || r.read_at(&mut hdr, off).is_err() || hdr[0] != 0xFF {
            break;
        }
        let marker = hdr[1];
        if marker == 0xDA || marker == 0xD9 {
            break;
        }
        let seg = u16::from_be_bytes([hdr[2], hdr[3]]) as u64;
        if marker == 0xE1 && seg > 8 {
            let mut id = [0u8; 6];
            if r.read_at(&mut id, off + 4).is_ok() && &id == b"Exif\0\0" {
                parse_tiff(r, off + 10, size, &mut m);
            }
        }
        if matches!(marker, 0xC0..=0xC2) && seg >= 7 {
            let mut sof = [0u8; 5];
            if r.read_at(&mut sof, off + 4).is_ok() {
                m.height = u16::from_be_bytes([sof[1], sof[2]]) as u32;
                m.width = u16::from_be_bytes([sof[3], sof[4]]) as u32;
            }
        }
        off += 2 + seg;
    }
    m
}

struct Tiff<'a> {
    r: &'a mut File,
    base: u64,
    le: bool,
}

impl Tiff<'_> {
    fn u16(&mut self, off: u64) -> Option<u16> {
        let mut b = [0u8; 2];
        self.r.read_at(&mut b, self.base + off).ok()?;
        Some(if self.le { u16::from_le_bytes(b) } else { u16::from_be_bytes(b) })
    }
    fn u32(&mut self, off: u64) -> Option<u32> {
        let mut b = [0u8; 4];
        self.r.read_at(&mut b, self.base + off).ok()?;
        Some(if self.le { u32::from_le_bytes(b) } else { u32::from_be_bytes(b) })
    }
    fn value(&mut self, typ: u16, count: u32, val_off: u64) -> u64 {
        if typ == 3 && count <= 2 {
            return self.u16(val_off).unwrap_or(0) as u64;
        }
        self.u32(val_off).unwrap_or(0) as u64
    }
    fn longs(&mut self, typ: u16, count: u32, val_off: u64) -> Vec<u64> {
        if count == 0 || count > 64 {
            return Vec::new();
        }
        if (typ == 4 || typ == 13) && count == 1 {
            return vec![self.value(typ, count, val_off)];
        }
        if typ == 3 && count <= 2 {
            return (0..count).filter_map(|i| self.u16(val_off + i as u64 * 2).map(|v| v as u64)).collect();
        }
        let Some(ptr) = self.u32(val_off) else { return Vec::new() };
        let mut out = Vec::new();
        for i in 0..count as u64 {
            let v = if typ == 3 { self.u16(ptr as u64 + i * 2).map(|v| v as u64) } else { self.u32(ptr as u64 + i * 4).map(|v| v as u64) };
            match v {
                Some(v) => out.push(v),
                None => break,
            }
        }
        out
    }
    fn ascii(&mut self, typ: u16, count: u32, val_off: u64) -> String {
        if typ != 2 || count == 0 || count > 256 {
            return String::new();
        }
        let off = if count > 4 {
            match self.u32(val_off) {
                Some(p) => p as u64,
                None => return String::new(),
            }
        } else {
            val_off
        };
        let mut buf = vec![0u8; count as usize];
        if self.r.read_at(&mut buf, self.base + off).is_err() {
            return String::new();
        }
        String::from_utf8_lossy(&buf).trim_end_matches(['\0', ' ']).to_string()
    }
}

fn parse_tiff(r: &mut File, base: u64, size: u64, m: &mut Meta) {
    let mut hdr = [0u8; 8];
    if r.read_at(&mut hdr, base).is_err() {
        return;
    }
    let le = match &hdr[..2] {
        b"II" => true,
        b"MM" => false,
        _ => return,
    };
    let first =
        if le { u32::from_le_bytes(hdr[4..8].try_into().unwrap()) } else { u32::from_be_bytes(hdr[4..8].try_into().unwrap()) } as u64;
    let mut t = Tiff { r, base, le };
    let mut visited = std::collections::HashSet::new();
    walk_ifd(&mut t, first, 0, true, size, m, &mut visited);
}

fn walk_ifd(
    t: &mut Tiff,
    mut off: u64,
    depth: u32,
    mut is_main: bool,
    size: u64,
    m: &mut Meta,
    visited: &mut std::collections::HashSet<u64>,
) {
    let mut hops = 0;
    while off > 0 && off < size && hops < 8 && depth < 4 {
        hops += 1;
        if !visited.insert(off) {
            return;
        }
        let Some(n) = t.u16(off) else { return };
        if n == 0 || n > 1000 {
            return;
        }
        let (mut jpeg_off, mut jpeg_len, mut compression) = (0u64, 0u64, 0u64);
        let (mut strips, mut strip_count, mut subs): (Vec<u64>, Vec<u64>, Vec<u64>) = (vec![], vec![], vec![]);
        let (mut w, mut h) = (0u32, 0u32);
        for i in 0..n as u64 {
            let eo = off + 2 + i * 12;
            let (Some(tag), Some(typ), Some(cnt)) = (t.u16(eo), t.u16(eo + 2), t.u32(eo + 4)) else { return };
            let vo = eo + 8;
            match tag {
                0x010F if m.make.is_empty() => m.make = t.ascii(typ, cnt, vo),
                0x0110 if m.model.is_empty() => m.model = t.ascii(typ, cnt, vo),
                0x0112 if m.orientation == 0 && is_main => m.orientation = t.value(typ, cnt, vo) as u16,
                0x0132 if m.taken == 0 => m.taken = parse_exif_time(&t.ascii(typ, cnt, vo)).unwrap_or(0),
                0x9003 => {
                    if let Some(tm) = parse_exif_time(&t.ascii(typ, cnt, vo)) {
                        m.taken = tm;
                    }
                }
                0x8769 => subs.push(t.value(typ, cnt, vo)),
                0x014A => subs.extend(t.longs(typ, cnt, vo)),
                0x0201 => jpeg_off = t.value(typ, cnt, vo),
                0x0202 => jpeg_len = t.value(typ, cnt, vo),
                0x0103 => compression = t.value(typ, cnt, vo),
                0x0111 => strips = t.longs(typ, cnt, vo),
                0x0117 => strip_count = t.longs(typ, cnt, vo),
                0x0100 => w = t.value(typ, cnt, vo) as u32,
                0x0101 => h = t.value(typ, cnt, vo) as u32,
                _ => {}
            }
        }
        if jpeg_off > 0 && jpeg_len > 0 && t.base + jpeg_off + jpeg_len <= size {
            m.previews.push(Span { off: t.base + jpeg_off, n: jpeg_len });
        }
        if (compression == 6 || compression == 7)
            && strips.len() == 1
            && strip_count.len() == 1
            && t.base + strips[0] + strip_count[0] <= size
        {
            m.previews.push(Span { off: t.base + strips[0], n: strip_count[0] });
        }
        if is_main && m.width == 0 && w > 0 {
            m.width = w;
            m.height = h;
        }
        for s in subs {
            walk_ifd(t, s, depth + 1, false, size, m, visited);
        }
        let Some(next) = t.u32(off + 2 + n as u64 * 12) else { return };
        off = next as u64;
        is_main = false;
    }
}

/// "2024:06:14 18:30:05" (local time) → unix seconds.
pub fn parse_exif_time(s: &str) -> Option<i64> {
    let s = s.trim().get(..19)?;
    let t = NaiveDateTime::parse_from_str(s, "%Y:%m:%d %H:%M:%S").ok()?;
    if t.and_utc().timestamp() < -2_208_988_800 {
        return None; // before 1900
    }
    Local.from_local_datetime(&t).earliest().map(|t| t.timestamp())
}

// ---------- images ----------

/// Larger than this many pixels is not decoded.
pub const MAX_DECODE_PIXELS: u64 = 120_000_000;

fn decode_bytes(buf: &[u8]) -> Result<RgbaImage> {
    let r = ImageReader::new(std::io::Cursor::new(buf)).with_guessed_format()?;
    let dec = r.into_decoder()?;
    let (w, h) = dec.dimensions();
    if w as u64 * h as u64 > MAX_DECODE_PIXELS {
        bail!("image too large ({w}x{h})");
    }
    Ok(image::DynamicImage::from_decoder(dec)?.to_rgba8())
}

/// A preview no larger than max_px on its long side, upright: from the
/// largest suitable embedded JPEG (RAW, TIFF, camera JPEGs), else the image.
pub fn preview(path: &Path, ext: &str, max_px: u32) -> Result<(RgbaImage, Meta)> {
    let ext = ext.to_lowercase();
    let mut f = File::open(path)?;
    let size = f.metadata()?.len();
    let mut meta = read_meta_from(&mut f, size).unwrap_or_default();
    let mut cands = meta.previews.clone();
    cands.sort_by_key(|c| c.n);
    let mut img = None;
    let last = cands.last().copied();
    for c in &cands {
        if c.n < 2048 || c.n > 12 << 20 {
            continue;
        }
        let mut buf = vec![0u8; c.n as usize];
        if f.read_at(&mut buf, c.off).is_err() || buf.len() < 2 || buf[0] != 0xFF || buf[1] != 0xD8 {
            continue;
        }
        let Ok(dims) = ImageReader::with_format(std::io::Cursor::new(&buf), image::ImageFormat::Jpeg).into_dimensions() else { continue };
        if dims.0 as u64 * dims.1 as u64 > MAX_DECODE_PIXELS {
            continue;
        }
        let long = dims.0.max(dims.1);
        if long * 10 < max_px * 6 && Some(*c) != last {
            continue; // too small: try a bigger one
        }
        if let Ok(i) = decode_bytes(&buf) {
            img = Some(i);
            break;
        }
    }
    let img = match img {
        Some(i) => i,
        None if matches!(ext.as_str(), "jpg" | "jpeg" | "jpe" | "png" | "gif" | "webp") => {
            let mut buf = Vec::new();
            f.seek(SeekFrom::Start(0))?;
            f.read_to_end(&mut buf)?;
            let i = decode_bytes(&buf)?;
            if meta.width == 0 {
                meta.width = i.width();
                meta.height = i.height();
            }
            i
        }
        None => bail!("no preview available"),
    };
    let small = resize(&img, max_px);
    Ok((orient(small, meta.orientation), meta))
}

/// The full image (or the largest preview of a RAW), at most max_px (0 = full size).
pub fn full(path: &Path, ext: &str, max_px: u32) -> Result<(RgbaImage, Meta)> {
    let e = ext.to_lowercase();
    if matches!(e.as_str(), "jpg" | "jpeg" | "jpe" | "png" | "gif" | "webp") {
        let buf = std::fs::read(path)?;
        let mut f = File::open(path)?;
        let size = buf.len() as u64;
        let meta = read_meta_from(&mut f, size).unwrap_or_default();
        let img = decode_bytes(&buf)?;
        let long = if max_px == 0 { img.width().max(img.height()) } else { max_px };
        return Ok((orient(resize(&img, long), meta.orientation), meta));
    }
    preview(path, ext, if max_px == 0 { 1 << 20 } else { max_px })
}

/// Shrinks to fit max_px on the long side (never enlarges).
pub fn resize(img: &RgbaImage, max_px: u32) -> RgbaImage {
    let (sw, sh) = img.dimensions();
    if sw == 0 || sh == 0 {
        return RgbaImage::new(1, 1);
    }
    let (mut dw, mut dh) = (sw, sh);
    if sw > max_px || sh > max_px {
        if sw >= sh {
            dw = max_px;
            dh = (sh as u64 * max_px as u64 / sw as u64) as u32;
        } else {
            dw = (sw as u64 * max_px as u64 / sh as u64) as u32;
            dh = max_px;
        }
    }
    resize_to(img, dw, dh)
}

/// Box-filter resize, sampling at most 4×4 source pixels per output pixel (as the Go version).
pub fn resize_to(img: &RgbaImage, dw: u32, dh: u32) -> RgbaImage {
    let (sw, sh) = img.dimensions();
    let (dw, dh) = (dw.max(1), dh.max(1));
    let mut dst = RgbaImage::new(dw, dh);
    if sw == 0 || sh == 0 {
        return dst;
    }
    for y in 0..dh {
        let sy0 = (y as u64 * sh as u64 / dh as u64) as u32;
        let mut sy1 = ((y as u64 + 1) * sh as u64 / dh as u64) as u32;
        if sy1 <= sy0 {
            sy1 = sy0 + 1;
        }
        for x in 0..dw {
            let sx0 = (x as u64 * sw as u64 / dw as u64) as u32;
            let mut sx1 = ((x as u64 + 1) * sw as u64 / dw as u64) as u32;
            if sx1 <= sx0 {
                sx1 = sx0 + 1;
            }
            let step_x = (sx1 - sx0).div_ceil(4).max(1);
            let step_y = (sy1 - sy0).div_ceil(4).max(1);
            let (mut r, mut g, mut b, mut n) = (0u32, 0u32, 0u32, 0u32);
            let mut sy = sy0;
            while sy < sy1 {
                let mut sx = sx0;
                while sx < sx1 {
                    let p = img.get_pixel(sx.min(sw - 1), sy.min(sh - 1));
                    r += p[0] as u32;
                    g += p[1] as u32;
                    b += p[2] as u32;
                    n += 1;
                    sx += step_x;
                }
                sy += step_y;
            }
            dst.put_pixel(x, y, image::Rgba([(r / n) as u8, (g / n) as u8, (b / n) as u8, 255]));
        }
    }
    dst
}

/// Turns an image upright according to EXIF orientation 1–8.
pub fn orient(src: RgbaImage, o: u16) -> RgbaImage {
    if o <= 1 || o > 8 {
        return src;
    }
    let (w, h) = src.dimensions();
    let mut dst = if o >= 5 { RgbaImage::new(h, w) } else { RgbaImage::new(w, h) };
    for y in 0..h {
        for x in 0..w {
            let (dx, dy) = match o {
                2 => (w - 1 - x, y),
                3 => (w - 1 - x, h - 1 - y),
                4 => (x, h - 1 - y),
                5 => (y, x),
                6 => (h - 1 - y, x),
                7 => (h - 1 - y, w - 1 - x),
                _ => (y, w - 1 - x),
            };
            dst.put_pixel(dx, dy, *src.get_pixel(x, y));
        }
    }
    dst
}

/// JPEG bytes of an image.
pub fn encode_jpeg(img: &RgbaImage, quality: u8) -> Result<Vec<u8>> {
    let rgb = image::DynamicImage::ImageRgba8(img.clone()).to_rgb8();
    let mut out = Vec::new();
    image::codecs::jpeg::JpegEncoder::new_with_quality(&mut out, quality).encode_image(&rgb)?;
    Ok(out)
}

/// A preview as JPEG, with its fingerprint and colour words.
pub struct Thumb {
    pub jpeg: Vec<u8>,
    pub meta: Meta,
    pub fingerprint: u64,
    pub tags: Vec<&'static str>,
}

pub fn thumbnail(path: &Path, ext: &str, max_px: u32) -> Result<Thumb> {
    let (small, meta) = preview(path, ext, max_px)?;
    Ok(Thumb { jpeg: encode_jpeg(&small, 80)?, fingerprint: fingerprint(&small), tags: colour_tags(&small), meta })
}

// ---------- fingerprints ----------

/// A 64-bit difference hash: photos that look the same have nearby hashes.
pub fn fingerprint(img: &RgbaImage) -> u64 {
    let small = resize_to(img, 9, 8);
    let grey = |x: u32, y: u32| {
        let p = small.get_pixel(x, y);
        299 * p[0] as i32 + 587 * p[1] as i32 + 114 * p[2] as i32
    };
    let mut h = 0u64;
    for y in 0..8 {
        for x in 0..8 {
            if grey(x, y) > grey(x + 1, y) {
                h |= 1 << (y * 8 + x);
            }
        }
    }
    h
}

pub fn format_fingerprint(h: u64) -> String {
    format!("{h:016x}")
}

pub fn parse_fingerprint(s: &str) -> Option<u64> {
    if s.len() != 16 {
        return None;
    }
    u64::from_str_radix(s, 16).ok()
}

pub fn distance(a: u64, b: u64) -> u32 {
    (a ^ b).count_ones()
}

// ---------- colour words ----------

fn hsv(r: f64, g: f64, b: f64) -> (f64, f64, f64) {
    let max = r.max(g.max(b));
    let min = r.min(g.min(b));
    if max == 0.0 {
        return (0.0, 0.0, 0.0);
    }
    let s = (max - min) / max;
    if max == min {
        return (0.0, s, max);
    }
    let mut h = if max == r {
        (g - b) / (max - min)
    } else if max == g {
        2.0 + (b - r) / (max - min)
    } else {
        4.0 + (r - g) / (max - min)
    };
    h *= 60.0;
    if h < 0.0 {
        h += 360.0;
    }
    (h, s, max)
}

/// Words for what the colours and light of a photo suggest: night, sunset, sky, water, greenery…
pub fn colour_tags(img: &RgbaImage) -> Vec<&'static str> {
    let (w, h) = (48u32, 36u32);
    let small = resize_to(img, w, h);
    let ps: Vec<(f64, f64, f64)> = small.pixels().map(|p| hsv(p[0] as f64 / 255.0, p[1] as f64 / 255.0, p[2] as f64 / 255.0)).collect();
    let share = |y0: u32, y1: u32, ok: &dyn Fn(&(f64, f64, f64)) -> bool| {
        let mut n = 0;
        let mut c = 0;
        for y in y0..y1 {
            for x in 0..w {
                n += 1;
                if ok(&ps[(y * w + x) as usize]) {
                    c += 1;
                }
            }
        }
        if n == 0 {
            0.0
        } else {
            c as f64 / n as f64
        }
    };
    let mean_s = ps.iter().map(|p| p.1).sum::<f64>() / ps.len() as f64;
    let mean_v = ps.iter().map(|p| p.2).sum::<f64>() / ps.len() as f64;
    let mut tags = Vec::new();
    if mean_s < 0.07 {
        tags.push("black-and-white");
    }
    let lights = share(0, h, &|p| p.2 > 0.6);
    if mean_v < 0.16 && lights > 0.005 {
        tags.push("night");
    } else if mean_v < 0.2 {
        tags.push("dark");
    } else if mean_v > 0.78 && mean_s < 0.25 {
        tags.push("bright");
    }
    let mut counts = std::collections::HashMap::new();
    for p in small.pixels() {
        *counts.entry([p[0] >> 4, p[1] >> 4, p[2] >> 4]).or_insert(0usize) += 1;
    }
    let mut top: Vec<usize> = counts.into_values().collect();
    top.sort_unstable_by(|a, b| b.cmp(a));
    if top.iter().take(3).sum::<usize>() as f64 > 0.85 * (w * h) as f64 {
        tags.push("graphic");
        return tags;
    }
    let warm = |p: &(f64, f64, f64)| (p.0 < 50.0 || p.0 > 330.0) && p.1 > 0.35 && p.2 > 0.3;
    if mean_v >= 0.16 && share(0, h / 2, &warm) > 0.3 && share(0, h, &warm) > 0.25 {
        tags.push("sunset");
    }
    if share(0, h / 3, &|p| p.0 >= 185.0 && p.0 <= 250.0 && p.1 > 0.18 && p.2 > 0.45) > 0.45 {
        tags.push("sky");
    }
    if share(h / 2, h, &|p| p.0 >= 165.0 && p.0 <= 235.0 && p.1 > 0.25 && p.2 > 0.2) > 0.4 {
        tags.push("water");
    }
    if share(0, h, &|p| p.0 >= 65.0 && p.0 <= 170.0 && p.1 > 0.25 && p.2 > 0.15) > 0.35 {
        tags.push("greenery");
        tags.push("nature");
    }
    tags
}

const COLOUR_WORDS: &[&str] =
    &["black-and-white", "night", "dark", "bright", "sunset", "sky", "water", "greenery", "nature", "graphic", "snow", "winter"];

/// Tags without the colour words (to replace them after a new analysis).
pub fn without_colour_tags<'a>(tags: impl IntoIterator<Item = &'a str>) -> Vec<&'a str> {
    tags.into_iter().filter(|t| !COLOUR_WORDS.contains(t)).collect()
}

/// Merges tag lists: lower case, no repeats, sorted, space-separated.
pub fn merge_tags<'a>(lists: impl IntoIterator<Item = Vec<&'a str>>) -> String {
    let mut out: Vec<String> = lists.into_iter().flatten().map(|t| t.trim().to_lowercase()).filter(|t| !t.is_empty()).collect();
    out.sort();
    out.dedup();
    out.join(" ")
}

// ---------- export: EXIF without GPS ----------

/// The EXIF segment (APP1 payload) of a JPEG, cleaned for sharing: GPS
/// removed (unless keep_gps), orientation reset to 1 (the pixels are
/// already turned), the embedded thumbnail wiped. None when there is none.
pub fn export_exif(path: &Path, keep_gps: bool) -> Option<Vec<u8>> {
    let mut f = File::open(path).ok()?;
    let mut hdr = [0u8; 2];
    f.read_exact(&mut hdr).ok()?;
    if hdr != [0xFF, 0xD8] {
        return None;
    }
    loop {
        let mut m = [0u8; 4];
        f.read_exact(&mut m).ok()?;
        if m[0] != 0xFF || m[1] == 0xDA || m[1] == 0xD9 {
            return None;
        }
        let n = (u16::from_be_bytes([m[2], m[3]]) as usize).checked_sub(2)?;
        let mut seg = vec![0u8; n];
        f.read_exact(&mut seg).ok()?;
        if m[1] == 0xE1 && seg.starts_with(b"Exif\0\0") {
            clean_exif(&mut seg[6..], keep_gps).ok()?;
            return Some(seg);
        }
    }
}

fn clean_exif(t: &mut [u8], keep_gps: bool) -> Result<()> {
    if t.len() < 8 {
        bail!("short");
    }
    let le = match &t[..2] {
        b"II" => true,
        b"MM" => false,
        _ => bail!("bad byte order"),
    };
    let rd16 = |t: &[u8], o: usize| if le { u16::from_le_bytes([t[o], t[o + 1]]) } else { u16::from_be_bytes([t[o], t[o + 1]]) };
    let rd32 = |t: &[u8], o: usize| {
        let b = [t[o], t[o + 1], t[o + 2], t[o + 3]];
        if le {
            u32::from_le_bytes(b)
        } else {
            u32::from_be_bytes(b)
        }
    };
    let wr16 = |t: &mut [u8], o: usize, v: u16| t[o..o + 2].copy_from_slice(&if le { v.to_le_bytes() } else { v.to_be_bytes() });
    let wr32 = |t: &mut [u8], o: usize, v: u32| t[o..o + 4].copy_from_slice(&if le { v.to_le_bytes() } else { v.to_be_bytes() });
    let ifd0 = rd32(t, 4) as usize;
    if ifd0 < 8 || ifd0 + 2 > t.len() {
        bail!("bad IFD");
    }
    let count = rd16(t, ifd0) as usize;
    let end = ifd0 + 2 + count * 12;
    if end + 4 > t.len() {
        bail!("bad IFD size");
    }
    for i in 0..count {
        let e = ifd0 + 2 + i * 12;
        match rd16(t, e) {
            0x0112 => wr16(t, e + 8, 1),
            0x8825 if !keep_gps => {
                let gps = rd32(t, e + 8) as usize;
                wipe_ifd(t, gps, le);
                wr32(t, e + 8, 0);
                wr16(t, e, 0xC6FD);
            }
            _ => {}
        }
    }
    let ifd1 = rd32(t, end) as usize;
    if ifd1 >= 8 && ifd1 + 2 <= t.len() {
        let n = rd16(t, ifd1) as usize;
        let (mut th_off, mut th_len) = (0usize, 0usize);
        for i in 0..n {
            let e = ifd1 + 2 + i * 12;
            if e + 12 > t.len() {
                break;
            }
            match rd16(t, e) {
                0x0201 => th_off = rd32(t, e + 8) as usize,
                0x0202 => th_len = rd32(t, e + 8) as usize,
                _ => {}
            }
        }
        if th_off >= 8 && th_len > 0 && th_off + th_len <= t.len() {
            t[th_off..th_off + th_len].fill(0);
        }
        wipe_ifd(t, ifd1, le);
    }
    wr32(t, end, 0);
    Ok(())
}

fn wipe_ifd(t: &mut [u8], off: usize, le: bool) {
    if off < 8 || off + 2 > t.len() {
        return;
    }
    let rd16 = |t: &[u8], o: usize| if le { u16::from_le_bytes([t[o], t[o + 1]]) } else { u16::from_be_bytes([t[o], t[o + 1]]) };
    let rd32 = |t: &[u8], o: usize| {
        let b = [t[o], t[o + 1], t[o + 2], t[o + 3]];
        if le {
            u32::from_le_bytes(b)
        } else {
            u32::from_be_bytes(b)
        }
    };
    let count = rd16(t, off) as usize;
    let size_of = |typ: u16| match typ {
        1 | 2 | 6 | 7 => 1,
        3 | 8 => 2,
        4 | 9 | 11 => 4,
        5 | 10 | 12 => 8,
        _ => 0,
    };
    for i in 0..count {
        let e = off + 2 + i * 12;
        if e + 12 > t.len() {
            return;
        }
        let size = size_of(rd16(t, e + 2)) * rd32(t, e + 4) as usize;
        if size > 4 {
            let p = rd32(t, e + 8) as usize;
            if p + size <= t.len() {
                t[p..p + size].fill(0);
            }
        }
        t[e + 8..e + 12].fill(0);
    }
}

/// Saves an image as JPEG, with an EXIF segment (from export_exif) if given.
pub fn write_jpeg_with_exif(img: &RgbaImage, quality: u8, exif: Option<&[u8]>) -> Result<Vec<u8>> {
    let jpeg = encode_jpeg(img, quality)?;
    let Some(exif) = exif else { return Ok(jpeg) };
    if exif.len() + 2 > 0xFFFF {
        return Ok(jpeg);
    }
    let mut out = Vec::with_capacity(jpeg.len() + exif.len() + 4);
    out.extend_from_slice(&jpeg[..2]);
    out.extend_from_slice(&[0xFF, 0xE1]);
    out.extend_from_slice(&((exif.len() + 2) as u16).to_be_bytes());
    out.extend_from_slice(exif);
    out.extend_from_slice(&jpeg[2..]);
    Ok(out)
}

/// Image dimensions without decoding everything.
pub fn dimensions(path: &Path) -> Result<(u32, u32)> {
    ImageReader::open(path)?.with_guessed_format()?.into_dimensions().map_err(|e| anyhow!(e))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn kinds() {
        assert_eq!(kind_of("CR3"), Kind::Raw);
        assert!(is_photo("dng") && decodable("NEF") && !decodable("cr3"));
    }

    #[test]
    fn camera_names() {
        let m = Meta { make: "Canon".into(), model: "Canon EOS R5".into(), ..Default::default() };
        assert_eq!(m.camera(), "Canon EOS R5");
        assert!(parse_exif_time("2024:06:14 18:30:05").is_some());
        assert!(parse_exif_time("0000:00:00 00:00:00").is_none());
    }

    #[test]
    fn resize_orient_fingerprint() {
        let mut img = RgbaImage::new(400, 300);
        for (x, y, p) in img.enumerate_pixels_mut() {
            let v = ((x as f64 / 30.0).sin() * 100.0 + (y as f64 / 45.0).cos() * 80.0 + 128.0) as u8;
            *p = image::Rgba([v, 255 - v, 120, 255]);
        }
        let s = resize(&img, 100);
        assert_eq!(s.dimensions(), (100, 75));
        assert_eq!(orient(s.clone(), 6).dimensions(), (75, 100));
        let a = fingerprint(&img);
        let b = fingerprint(&resize(&img, 200));
        assert!(distance(a, b) <= 4, "a resized copy looks the same");
        assert_eq!(parse_fingerprint(&format_fingerprint(a)), Some(a));
        let tags = colour_tags(&RgbaImage::from_pixel(64, 48, image::Rgba([10, 10, 12, 255])));
        assert!(tags.contains(&"dark") || tags.contains(&"graphic"));
        assert_eq!(merge_tags([vec!["Sky", "dog"], vec!["dog", "sea"]]), "dog sea sky");
    }
}
